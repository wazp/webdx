// Package httpclient wraps net/http with the behavior webdx diagnostics need:
// no automatic redirects, no transparent decompression, fresh connections by
// default, per-phase timing, and classified transport errors.
package httpclient

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

// DefaultAcceptEncoding mirrors what current browsers send, so CDN cache
// keys and Vary behavior match real traffic. Bodies are never decoded.
const DefaultAcceptEncoding = "gzip, deflate, br, zstd"

// DefaultMaxBody bounds how much of a body is read when counting its size.
const DefaultMaxBody int64 = 256 << 20

// Options configures a Client.
type Options struct {
	Timeout        time.Duration // whole request, including body
	ConnectTimeout time.Duration // TCP connect and TLS handshake
	Insecure       bool
	CACertFile     string
	Headers        http.Header // extra request headers
	UserAgent      string
	Resolve        []ResolveRule
	NoProxy        bool
	HTTP1          bool
	Reuse          bool // keep connections alive between requests

	// Resolver overrides DNS resolution (tests).
	Resolver *net.Resolver
}

// ResolveRule pins host:port to a specific address, like curl --resolve.
type ResolveRule struct {
	Host, Port, Addr string
}

// ParseResolve parses "host:port:addr". IPv6 addresses may be bracketed.
func ParseResolve(s string) (ResolveRule, error) {
	host, rest, ok := strings.Cut(s, ":")
	if !ok {
		return ResolveRule{}, fmt.Errorf("invalid --resolve %q (want host:port:addr)", s)
	}
	port, addr, ok := strings.Cut(rest, ":")
	if !ok || host == "" || port == "" || addr == "" {
		return ResolveRule{}, fmt.Errorf("invalid --resolve %q (want host:port:addr)", s)
	}
	addr = strings.TrimSuffix(strings.TrimPrefix(addr, "["), "]")
	if net.ParseIP(addr) == nil {
		return ResolveRule{}, fmt.Errorf("invalid --resolve %q: %q is not an IP address", s, addr)
	}
	return ResolveRule{Host: strings.ToLower(host), Port: port, Addr: addr}, nil
}

// Client performs diagnostic requests.
type Client struct {
	opts   Options
	roots  *x509.CertPool
	shared *http.Transport
	mu     sync.Mutex
}

// New builds a Client, loading any custom CA bundle.
func New(opts Options) (*Client, error) {
	if opts.Timeout <= 0 {
		opts.Timeout = 30 * time.Second
	}
	if opts.ConnectTimeout <= 0 {
		opts.ConnectTimeout = 10 * time.Second
	}
	c := &Client{opts: opts}
	if opts.CACertFile != "" {
		pem, err := os.ReadFile(opts.CACertFile)
		if err != nil {
			return nil, fmt.Errorf("reading --ca-cert: %w", err)
		}
		pool, err := x509.SystemCertPool()
		if err != nil || pool == nil {
			pool = x509.NewCertPool()
		}
		if !pool.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("--ca-cert %s: no PEM certificates found", opts.CACertFile)
		}
		c.roots = pool
	}
	return c, nil
}

// Options returns the client's configuration.
func (c *Client) Options() Options { return c.opts }

// RootCAs returns the custom root pool from --ca-cert, or nil for the system roots.
func (c *Client) RootCAs() *x509.CertPool { return c.roots }

// TLSConfig returns the TLS configuration used for connections to serverName.
func (c *Client) TLSConfig(serverName string) *tls.Config {
	cfg := &tls.Config{
		ServerName:         serverName,
		RootCAs:            c.roots,
		InsecureSkipVerify: c.opts.Insecure, //nolint:gosec // explicit --insecure, always announced
	}
	if c.opts.HTTP1 {
		cfg.NextProtos = []string{"http/1.1"}
	}
	return cfg
}

// Dial opens a TCP connection honoring --resolve and the connect timeout.
func (c *Client) Dial(ctx context.Context, network, addr string) (net.Conn, error) {
	d := &net.Dialer{Timeout: c.opts.ConnectTimeout, KeepAlive: 30 * time.Second, Resolver: c.opts.Resolver}
	return d.DialContext(ctx, network, c.pinned(addr))
}

func (c *Client) pinned(addr string) string {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return addr
	}
	for _, r := range c.opts.Resolve {
		if strings.EqualFold(r.Host, host) && r.Port == port {
			return net.JoinHostPort(r.Addr, port)
		}
	}
	return addr
}

func (c *Client) proxyFunc(req *http.Request) (*url.URL, error) {
	if c.opts.NoProxy {
		return nil, nil
	}
	if c.pinned(hostPort(req.URL)) != hostPort(req.URL) {
		return nil, nil // --resolve targets are always dialed directly
	}
	return http.ProxyFromEnvironment(req)
}

func (c *Client) newTransport() *http.Transport {
	tr := &http.Transport{
		Proxy:                  c.proxyFunc,
		DialContext:            c.Dial,
		TLSClientConfig:        c.TLSConfig(""),
		TLSHandshakeTimeout:    c.opts.ConnectTimeout,
		DisableCompression:     true,
		DisableKeepAlives:      !c.opts.Reuse,
		MaxResponseHeaderBytes: 1 << 20,
		IdleConnTimeout:        30 * time.Second,
	}
	var p http.Protocols
	p.SetHTTP1(true)
	p.SetHTTP2(!c.opts.HTTP1)
	tr.Protocols = &p
	return tr
}

func (c *Client) transport() (*http.Transport, func()) {
	if !c.opts.Reuse {
		tr := c.newTransport()
		return tr, tr.CloseIdleConnections
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.shared == nil {
		c.shared = c.newTransport()
	}
	return c.shared, func() {}
}

// Close releases pooled connections.
func (c *Client) Close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.shared != nil {
		c.shared.CloseIdleConnections()
	}
}

// BodyMode controls how a response body is consumed.
type BodyMode int

const (
	// BodyDiscard closes the body after headers; size is unknown.
	BodyDiscard BodyMode = iota
	// BodyCount reads and discards the body, recording its encoded size.
	BodyCount
	// BodyKeep reads the (encoded) body into memory, up to MaxBody.
	BodyKeep
)

// Request describes one diagnostic request.
type Request struct {
	Method         string
	URL            *url.URL
	Header         http.Header // per-request headers, applied after client headers
	AcceptEncoding string      // "" means DefaultAcceptEncoding; "-" sends none
	Body           BodyMode
	MaxBody        int64
}

// Response is the result of one request. When Err is non-nil no HTTP
// response was received (transport failure).
type Response struct {
	URL           *url.URL
	Method        string
	Status        int
	StatusText    string
	Proto         string
	Header        http.Header
	BodySize      int64 // encoded bytes read; -1 when not measured
	BodyTruncated bool
	Body          []byte
	Timing        Timing
	Reused        bool
	RemoteAddr    string
	Proxy         string
	TLS           *tls.ConnectionState
	Informational []int // 1xx status codes received before the final response
	Err           *TransportError
}

// Do performs a single request without following redirects.
func (c *Client) Do(ctx context.Context, r Request) *Response {
	method := r.Method
	if method == "" {
		method = http.MethodGet
	}
	out := &Response{URL: r.URL, Method: method, BodySize: -1}

	ctx, cancel := context.WithTimeout(ctx, c.opts.Timeout)
	defer cancel()

	rec := &recorder{}
	ctx = httptrace.WithClientTrace(ctx, rec.trace())

	req, err := http.NewRequestWithContext(ctx, method, r.URL.String(), nil)
	if err != nil {
		out.Err = &TransportError{Kind: KindOther, Message: err.Error(), Err: err}
		return out
	}
	req.Header.Set("User-Agent", c.opts.UserAgent)
	req.Header.Set("Accept", "*/*")
	switch r.AcceptEncoding {
	case "":
		req.Header.Set("Accept-Encoding", DefaultAcceptEncoding)
	case "-":
	default:
		req.Header.Set("Accept-Encoding", r.AcceptEncoding)
	}
	applyHeaders(req, c.opts.Headers)
	applyHeaders(req, r.Header)

	tr, done := c.transport()
	defer done()
	if p, _ := c.proxyFunc(req); p != nil {
		out.Proxy = p.Redacted()
	}
	hc := &http.Client{
		Transport:     tr,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}

	rec.start = time.Now()
	resp, err := hc.Do(req)
	if err != nil {
		rec.finish()
		out.Timing = rec.timing()
		out.Reused, out.RemoteAddr = rec.connInfo()
		out.Err = Classify(err)
		return out
	}
	defer resp.Body.Close()

	out.Status = resp.StatusCode
	out.StatusText = http.StatusText(resp.StatusCode)
	out.Proto = resp.Proto
	out.Header = resp.Header
	out.TLS = resp.TLS
	out.Informational = rec.informational()

	limit := r.MaxBody
	if limit <= 0 {
		limit = DefaultMaxBody
	}
	if method != http.MethodHead {
		switch r.Body {
		case BodyCount:
			n, err := io.Copy(io.Discard, io.LimitReader(resp.Body, limit+1))
			out.BodySize, out.BodyTruncated = min(n, limit), n > limit
			if err != nil {
				out.Err = Classify(err)
			}
		case BodyKeep:
			b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
			if int64(len(b)) > limit {
				b, out.BodyTruncated = b[:limit], true
			}
			out.Body, out.BodySize = b, int64(len(b))
			if err != nil {
				out.Err = Classify(err)
			}
		}
	} else {
		out.BodySize = 0
	}
	rec.finish()
	out.Timing = rec.timing()
	out.Reused, out.RemoteAddr = rec.connInfo()
	return out
}

func applyHeaders(req *http.Request, h http.Header) {
	for k, vs := range h {
		if strings.EqualFold(k, "Host") {
			if len(vs) > 0 {
				req.Host = vs[0]
			}
			continue
		}
		req.Header.Del(k)
		for _, v := range vs {
			req.Header.Add(k, v)
		}
	}
}

func hostPort(u *url.URL) string {
	if p := u.Port(); p != "" {
		return u.Host
	}
	if u.Scheme == "http" {
		return net.JoinHostPort(u.Hostname(), "80")
	}
	return net.JoinHostPort(u.Hostname(), "443")
}
