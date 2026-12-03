package httpclient_test

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"testing"
	"time"

	"github.com/wazp/webdx/internal/httpclient"
	"github.com/wazp/webdx/internal/target"
	"github.com/wazp/webdx/internal/testutil"
)

func newClient(t *testing.T, opts httpclient.Options) *httpclient.Client {
	t.Helper()
	if opts.UserAgent == "" {
		opts.UserAgent = "webdx/test"
	}
	c, err := httpclient.New(opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	return c
}

func mustURL(t *testing.T, s string) *url.URL {
	t.Helper()
	u, err := target.Normalize(s)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func TestDoBasics(t *testing.T) {
	srv := testutil.Server(t)
	c := newClient(t, httpclient.Options{})
	r := c.Do(context.Background(), httpclient.Request{URL: mustURL(t, srv.URL+"/echo?a=1&b=x%20y"), Body: httpclient.BodyCount})
	if r.Err != nil {
		t.Fatal(r.Err)
	}
	if r.Status != 200 || r.Method != "GET" {
		t.Fatalf("status %d method %s", r.Status, r.Method)
	}
	if got := r.Header.Get("X-Echo-User-Agent"); got != "webdx/test" {
		t.Errorf("User-Agent = %q", got)
	}
	if got := r.Header.Get("X-Echo-Accept-Encoding"); got != httpclient.DefaultAcceptEncoding {
		t.Errorf("Accept-Encoding = %q", got)
	}
	if got := r.Header.Get("X-Echo-Query"); got != "a=1&b=x%20y" {
		t.Errorf("query not preserved: %q", got)
	}
	if r.BodySize != 4 {
		t.Errorf("BodySize = %d", r.BodySize)
	}
	// Total may be 0 on Windows (coarse clock); presence of phases is what matters.
	if r.Timing.Total < 0 || r.Timing.Connect == nil || r.Timing.Wait == nil {
		t.Errorf("timing missing: %+v", r.Timing)
	}
	if r.Timing.DNS != nil {
		t.Errorf("DNS phase should not occur for an IP literal")
	}
	if r.Timing.TLS != nil {
		t.Errorf("TLS phase should not occur over http")
	}
}

func TestHTTPErrorsAreResults(t *testing.T) {
	srv := testutil.Server(t)
	c := newClient(t, httpclient.Options{})
	for _, code := range []int{404, 500, 503} {
		r := c.Do(context.Background(), httpclient.Request{URL: mustURL(t, srv.URL+"/status/"+strconv.Itoa(code))})
		if r.Err != nil || r.Status != code {
			t.Errorf("code %d: status %d err %v", code, r.Status, r.Err)
		}
	}
}

func TestEncodedSizeNotDecoded(t *testing.T) {
	srv := testutil.Server(t)
	c := newClient(t, httpclient.Options{})
	gz := c.Do(context.Background(), httpclient.Request{URL: mustURL(t, srv.URL+"/gzip"), AcceptEncoding: "gzip", Body: httpclient.BodyCount})
	id := c.Do(context.Background(), httpclient.Request{URL: mustURL(t, srv.URL+"/gzip"), AcceptEncoding: "identity", Body: httpclient.BodyCount})
	if gz.Header.Get("Content-Encoding") != "gzip" {
		t.Fatalf("expected gzip encoding, got %q", gz.Header.Get("Content-Encoding"))
	}
	if id.BodySize != int64(len(testutil.Body)) {
		t.Errorf("identity size = %d, want %d", id.BodySize, len(testutil.Body))
	}
	if gz.BodySize <= 0 || gz.BodySize >= id.BodySize/10 {
		t.Errorf("gzip size %d should be the encoded size, much smaller than %d", gz.BodySize, id.BodySize)
	}
}

func TestBodyLimit(t *testing.T) {
	srv := testutil.Server(t)
	c := newClient(t, httpclient.Options{})
	r := c.Do(context.Background(), httpclient.Request{URL: mustURL(t, srv.URL+"/gzip"), AcceptEncoding: "-", Body: httpclient.BodyKeep, MaxBody: 100})
	if !r.BodyTruncated || len(r.Body) != 100 || r.BodySize != 100 {
		t.Errorf("truncation: truncated=%v len=%d size=%d", r.BodyTruncated, len(r.Body), r.BodySize)
	}
}

func TestHead(t *testing.T) {
	srv := testutil.Server(t)
	c := newClient(t, httpclient.Options{})
	r := c.Do(context.Background(), httpclient.Request{URL: mustURL(t, srv.URL+"/echo"), Method: http.MethodHead})
	if r.Err != nil || r.Header.Get("X-Echo-Method") != "HEAD" {
		t.Errorf("HEAD: %v %q", r.Err, r.Header.Get("X-Echo-Method"))
	}
}

func TestExtraHeadersAndHost(t *testing.T) {
	srv := testutil.Server(t)
	h := http.Header{}
	h.Set("Authorization", "Bearer token")
	h.Set("User-Agent", "custom/1")
	c := newClient(t, httpclient.Options{Headers: h})
	r := c.Do(context.Background(), httpclient.Request{URL: mustURL(t, srv.URL+"/echo")})
	if r.Header.Get("X-Echo-Authorization") != "Bearer token" || r.Header.Get("X-Echo-User-Agent") != "custom/1" {
		t.Errorf("headers not applied: %v", r.Header)
	}
}

func TestEarlyHintsNotARedirectOrFinal(t *testing.T) {
	srv := testutil.Server(t)
	c := newClient(t, httpclient.Options{})
	r := c.Do(context.Background(), httpclient.Request{URL: mustURL(t, srv.URL+"/early-hints")})
	if r.Err != nil || r.Status != 200 {
		t.Fatalf("status %d err %v", r.Status, r.Err)
	}
	if len(r.Informational) != 1 || r.Informational[0] != 103 {
		t.Errorf("informational = %v", r.Informational)
	}
}

func TestConnectionRefused(t *testing.T) {
	c := newClient(t, httpclient.Options{})
	r := c.Do(context.Background(), httpclient.Request{URL: mustURL(t, "http://"+testutil.ClosedPort(t)+"/")})
	if r.Err == nil || r.Err.Kind != httpclient.KindConnect {
		t.Fatalf("want connect error, got %+v", r.Err)
	}
	if r.Status != 0 {
		t.Errorf("status should be 0 on transport failure")
	}
}

func TestTimeout(t *testing.T) {
	srv := testutil.Server(t)
	c := newClient(t, httpclient.Options{Timeout: 150 * time.Millisecond})
	start := time.Now()
	r := c.Do(context.Background(), httpclient.Request{URL: mustURL(t, srv.URL+"/slow")})
	if r.Err == nil || r.Err.Kind != httpclient.KindTimeout {
		t.Fatalf("want timeout, got %+v", r.Err)
	}
	if time.Since(start) > 2*time.Second {
		t.Errorf("timeout not enforced")
	}
}

func TestDNSFailure(t *testing.T) {
	res := &net.Resolver{PreferGo: true, Dial: func(context.Context, string, string) (net.Conn, error) {
		return nil, errors.New("no DNS in tests")
	}}
	c := newClient(t, httpclient.Options{Resolver: res})
	r := c.Do(context.Background(), httpclient.Request{URL: mustURL(t, "https://does-not-exist.invalid/")})
	if r.Err == nil || r.Err.Kind != httpclient.KindDNS {
		t.Fatalf("want dns error, got %+v", r.Err)
	}
}

func TestTLSVerification(t *testing.T) {
	srv, ca := testutil.TLSServer(t)

	r := newClient(t, httpclient.Options{}).Do(context.Background(), httpclient.Request{URL: mustURL(t, srv.URL+"/ok")})
	if r.Err == nil || r.Err.Kind != httpclient.KindTLS {
		t.Fatalf("self-signed cert must fail verification by default, got %+v", r.Err)
	}

	r = newClient(t, httpclient.Options{CACertFile: ca}).Do(context.Background(), httpclient.Request{URL: mustURL(t, srv.URL+"/ok")})
	if r.Err != nil || r.Status != 200 {
		t.Fatalf("with --ca-cert: %+v", r.Err)
	}
	if r.Proto != "HTTP/2.0" {
		t.Errorf("expected HTTP/2, got %s", r.Proto)
	}
	if r.Timing.TLS == nil {
		t.Errorf("TLS phase missing")
	}

	r = newClient(t, httpclient.Options{CACertFile: ca, HTTP1: true}).Do(context.Background(), httpclient.Request{URL: mustURL(t, srv.URL+"/ok")})
	if r.Err != nil || r.Proto != "HTTP/1.1" {
		t.Errorf("--http1.1: proto %s err %v", r.Proto, r.Err)
	}

	r = newClient(t, httpclient.Options{Insecure: true}).Do(context.Background(), httpclient.Request{URL: mustURL(t, srv.URL+"/ok")})
	if r.Err != nil {
		t.Errorf("--insecure should succeed: %v", r.Err)
	}
}

func TestResolveOverride(t *testing.T) {
	srv, ca := testutil.TLSServer(t)
	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	// httptest certificates are valid for example.com.
	rule, err := httpclient.ParseResolve("example.com:" + port + ":127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	c := newClient(t, httpclient.Options{CACertFile: ca, Resolve: []httpclient.ResolveRule{rule}})
	r := c.Do(context.Background(), httpclient.Request{URL: mustURL(t, "https://example.com:"+port+"/ok")})
	if r.Err != nil || r.Status != 200 {
		t.Fatalf("resolve override: %+v", r.Err)
	}
	for _, bad := range []string{"example.com", "example.com:443", "example.com:443:notanip", ":443:1.2.3.4"} {
		if _, err := httpclient.ParseResolve(bad); err == nil {
			t.Errorf("ParseResolve(%q) should fail", bad)
		}
	}
	if r, err := httpclient.ParseResolve("example.com:443:[::1]"); err != nil || r.Addr != "::1" {
		t.Errorf("IPv6 resolve: %+v %v", r, err)
	}
}

func TestFreshConnectionsByDefault(t *testing.T) {
	srv := testutil.Server(t)
	c := newClient(t, httpclient.Options{})
	u := mustURL(t, srv.URL+"/ok")
	c.Do(context.Background(), httpclient.Request{URL: u, Body: httpclient.BodyCount})
	if r := c.Do(context.Background(), httpclient.Request{URL: u, Body: httpclient.BodyCount}); r.Reused {
		t.Error("connection reused without --reuse")
	}
	rc := newClient(t, httpclient.Options{Reuse: true})
	rc.Do(context.Background(), httpclient.Request{URL: u, Body: httpclient.BodyCount})
	r := rc.Do(context.Background(), httpclient.Request{URL: u, Body: httpclient.BodyCount})
	if !r.Reused {
		t.Error("connection not reused with --reuse")
	}
	if r.Timing.Connect != nil || r.Timing.DNS != nil {
		t.Error("connect phase should be absent on a reused connection")
	}
}
