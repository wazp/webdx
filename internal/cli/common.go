package cli

import (
	"crypto/tls"
	"net/http"
	"strconv"
	"strings"

	"github.com/wazp/webdx/internal/exitcode"
	"github.com/wazp/webdx/internal/headerset"
	"github.com/wazp/webdx/internal/httpclient"
	"github.com/wazp/webdx/internal/output"
	"github.com/wazp/webdx/internal/target"
)

// errorJSON describes a transport failure in JSON output.
type errorJSON struct {
	Kind    string `json:"kind"`
	Message string `json:"message"`
}

func toErrorJSON(e *httpclient.TransportError) *errorJSON {
	if e == nil {
		return nil
	}
	return &errorJSON{Kind: string(e.Kind), Message: e.Message}
}

// timingJSON holds phase durations (null when the phase did not occur) and
// curl-style cumulative offsets, all in milliseconds.
type timingJSON struct {
	DNSMs      *float64       `json:"dns_ms"`
	ConnectMs  *float64       `json:"connect_ms"`
	TLSMs      *float64       `json:"tls_ms"`
	WaitMs     *float64       `json:"wait_ms"`
	TransferMs *float64       `json:"transfer_ms"`
	TotalMs    float64        `json:"total_ms"`
	Cumulative cumulativeJSON `json:"cumulative"`
}

type cumulativeJSON struct {
	NameLookupMs    *float64 `json:"namelookup_ms"`
	ConnectMs       *float64 `json:"connect_ms"`
	AppConnectMs    *float64 `json:"appconnect_ms"`
	StartTransferMs *float64 `json:"starttransfer_ms"`
	TotalMs         float64  `json:"total_ms"`
}

func toTimingJSON(t httpclient.Timing) *timingJSON {
	return &timingJSON{
		DNSMs:      output.MsPtr(t.DNS),
		ConnectMs:  output.MsPtr(t.Connect),
		TLSMs:      output.MsPtr(t.TLS),
		WaitMs:     output.MsPtr(t.Wait),
		TransferMs: output.MsPtr(t.Transfer),
		TotalMs:    output.Ms(t.Total),
		Cumulative: cumulativeJSON{
			NameLookupMs:    output.MsPtr(t.Cumulative.NameLookup),
			ConnectMs:       output.MsPtr(t.Cumulative.Connect),
			AppConnectMs:    output.MsPtr(t.Cumulative.AppConnect),
			StartTransferMs: output.MsPtr(t.Cumulative.StartTransfer),
			TotalMs:         output.Ms(t.Cumulative.Total),
		},
	}
}

// responseJSON is the common JSON shape of one HTTP exchange.
type responseJSON struct {
	URL              string              `json:"url"`
	Method           string              `json:"method"`
	Status           *int                `json:"status"`
	StatusText       string              `json:"status_text,omitempty"`
	Protocol         string              `json:"protocol,omitempty"`
	Headers          map[string][]string `json:"headers,omitempty"`
	BodyBytes        *int64              `json:"body_bytes,omitempty"`
	BodyTruncated    bool                `json:"body_truncated,omitempty"`
	CDN              string              `json:"cdn,omitempty"`
	RemoteAddr       string              `json:"remote_addr,omitempty"`
	ConnectionReused bool                `json:"connection_reused"`
	Proxy            string              `json:"proxy,omitempty"`
	Informational    []int               `json:"informational,omitempty"`
	Timing           *timingJSON         `json:"timing,omitempty"`
	Error            *errorJSON          `json:"error"`
}

// toResponseJSON converts a response; names selects headers (nil = all).
func toResponseJSON(r *httpclient.Response, names []string, show bool) responseJSON {
	out := responseJSON{
		URL:              target.Display(r.URL),
		Method:           r.Method,
		Protocol:         protoName(r.Proto),
		RemoteAddr:       r.RemoteAddr,
		ConnectionReused: r.Reused,
		Proxy:            r.Proxy,
		Informational:    r.Informational,
		Error:            toErrorJSON(r.Err),
	}
	if r.Status != 0 {
		st := r.Status
		out.Status = &st
		out.StatusText = r.StatusText
		out.Headers = headerset.Map(r.Header, names, show)
		out.CDN = headerset.DetectCDN(r.Header)
		out.Timing = toTimingJSON(r.Timing)
	}
	if r.BodySize >= 0 && r.Status != 0 {
		n := r.BodySize
		out.BodyBytes = &n
		out.BodyTruncated = r.BodyTruncated
	}
	return out
}

// protoName renders Go's "HTTP/2.0" as "HTTP/2".
func protoName(p string) string {
	return strings.TrimSuffix(p, ".0")
}

// displayNames maps canonical header keys to their conventional spelling.
var displayNames = func() map[string]string {
	m := map[string]string{}
	for _, list := range [][]string{headerset.Common, headerset.CDN, headerset.Cache} {
		for _, n := range list {
			m[http.CanonicalHeaderKey(n)] = n
		}
	}
	for _, n := range []string{"WWW-Authenticate", "Content-Security-Policy", "Strict-Transport-Security", "X-XSS-Protection", "X-Content-Type-Options", "X-Frame-Options"} {
		m[http.CanonicalHeaderKey(n)] = n
	}
	return m
}()

func displayName(name string) string {
	if d, ok := displayNames[http.CanonicalHeaderKey(name)]; ok {
		return d
	}
	return http.CanonicalHeaderKey(name)
}

// reportTransport prints a transport failure to stderr in human/plain modes.
func (a *app) reportTransport(r *httpclient.Response) {
	if r.Err == nil || a.p.Mode == output.JSON {
		return
	}
	a.p.Errorf("%s: %s (%s)", target.Display(r.URL), r.Err.Message, r.Err.Kind)
}

// verboseResponse prints connection details to stderr when --verbose is set.
func (a *app) verboseResponse(r *httpclient.Response) {
	if !a.p.Verbose {
		return
	}
	a.p.Verbosef("%s %s", r.Method, target.Display(r.URL))
	if r.Proxy != "" {
		a.p.Verbosef("via proxy %s", r.Proxy)
	}
	if r.RemoteAddr != "" {
		reuse := "new connection"
		if r.Reused {
			reuse = "reused connection"
		}
		a.p.Verbosef("connected to %s (%s)", r.RemoteAddr, reuse)
	}
	if r.TLS != nil {
		a.p.Verbosef("%s, ALPN %q", tls.VersionName(r.TLS.Version), r.TLS.NegotiatedProtocol)
	}
	for _, c := range r.Informational {
		a.p.Verbosef("received informational response %d", c)
	}
	if r.Err == nil {
		a.p.Verbosef("%s %d in %s", protoName(r.Proto), r.Status, output.FormatMs(r.Timing.Total))
	}
}

// responseCode maps a response to an exit code.
func responseCode(r *httpclient.Response) int {
	if r.Err != nil {
		return exitcode.Transport
	}
	return exitcode.OK
}

// statusLabel renders "200 OK" or the error kind.
func statusLabel(r *httpclient.Response) string {
	if r.Err != nil {
		return "ERR " + string(r.Err.Kind)
	}
	return strings.TrimSpace(strconv.Itoa(r.Status) + " " + r.StatusText)
}
