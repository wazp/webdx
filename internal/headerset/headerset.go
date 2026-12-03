// Package headerset knows which response headers matter for which diagnostic,
// how to recognize CDNs, how to interpret cache status headers and how to
// redact sensitive values.
package headerset

import (
	"net/http"
	"sort"
	"strings"
)

// Common is the default header selection for `webdx headers`.
var Common = []string{
	"Content-Type", "Content-Length", "Content-Encoding", "Cache-Control",
	"ETag", "Last-Modified", "Expires", "Age", "Vary", "Location", "Server", "Via", "Alt-Svc",
}

// CDN lists CDN and cache-layer headers worth showing whenever present.
var CDN = []string{
	"CF-Cache-Status", "CF-Ray", "CDN-Cache-Control", "Cloudflare-CDN-Cache-Control",
	"X-Vercel-Cache", "X-Vercel-Id",
	"X-Cache", "X-Cache-Hits", "X-Cache-Status", "X-Proxy-Cache", "Cache-Status",
	"X-Served-By", "X-Timer", "Surrogate-Control", "Surrogate-Key",
	"X-Amz-Cf-Pop", "X-Amz-Cf-Id",
	"X-Azure-Ref", "X-Fd-Int-Roxy-Purgeid",
	"X-Akamai-Cache-Status", "X-Check-Cacheable", "Akamai-Cache-Status",
	"X-Nf-Request-Id", "Netlify-Vary", "CDN-Cache", "CDN-Pullzone",
	"X-Varnish", "X-Fastly-Request-Id", "X-Edge-Location",
}

// Cache is the header selection for `webdx cache`, in display order.
var Cache = []string{
	"Cache-Control", "Age", "ETag", "Last-Modified", "Expires", "Vary", "Pragma",
	"CF-Cache-Status", "X-Vercel-Cache", "Cache-Status", "X-Cache", "X-Cache-Hits",
	"X-Cache-Status", "X-Proxy-Cache", "Akamai-Cache-Status", "X-Akamai-Cache-Status",
	"CDN-Cache", "CDN-Cache-Control", "Cloudflare-CDN-Cache-Control", "Surrogate-Control",
	"X-Served-By", "X-Amz-Cf-Pop", "Via", "Set-Cookie",
}

// Present returns the names from list that appear in any of hs, in list order.
func Present(list []string, hs ...http.Header) []string {
	var out []string
	seen := map[string]bool{}
	for _, name := range list {
		k := http.CanonicalHeaderKey(name)
		if seen[k] {
			continue
		}
		for _, h := range hs {
			if h != nil && len(h.Values(k)) > 0 {
				out = append(out, name)
				seen[k] = true
				break
			}
		}
	}
	return out
}

// Names returns all header names in h, sorted.
func Names(h http.Header) []string {
	out := make([]string, 0, len(h))
	for k := range h {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Join returns all values of name joined with ", " (Set-Cookie with " | ").
func Join(h http.Header, name string) string {
	vs := h.Values(name)
	if strings.EqualFold(name, "Set-Cookie") {
		return strings.Join(vs, " | ")
	}
	return strings.Join(vs, ", ")
}

// sensitiveRequest are request headers never echoed in output.
var sensitiveRequest = map[string]bool{"Authorization": true, "Proxy-Authorization": true, "Cookie": true}

// IsSensitiveRequestHeader reports whether a request header must not be displayed.
func IsSensitiveRequestHeader(name string) bool {
	return sensitiveRequest[http.CanonicalHeaderKey(name)]
}

// Redact returns value with secrets removed when show is false. Set-Cookie
// keeps the cookie name and attributes; other sensitive headers are replaced.
func Redact(name, value string, show bool) string {
	if show {
		return value
	}
	switch http.CanonicalHeaderKey(name) {
	case "Set-Cookie":
		first, rest, hasRest := strings.Cut(value, ";")
		cname, _, _ := strings.Cut(first, "=")
		out := strings.TrimSpace(cname) + "=[redacted]"
		if hasRest {
			out += ";" + rest
		}
		return out
	case "Authorization", "Proxy-Authorization", "Cookie":
		return "[redacted]"
	}
	return value
}

// Values returns redacted values of name.
func Values(h http.Header, name string, show bool) []string {
	vs := h.Values(name)
	out := make([]string, len(vs))
	for i, v := range vs {
		out[i] = Redact(name, v, show)
	}
	return out
}

// JoinRedacted is Join with redaction applied.
func JoinRedacted(h http.Header, name string, show bool) string {
	vs := Values(h, name, show)
	if strings.EqualFold(name, "Set-Cookie") {
		return strings.Join(vs, " | ")
	}
	return strings.Join(vs, ", ")
}

// Map returns the selected headers as a lowercase-keyed map (JSON output).
// A nil names slice selects every header.
func Map(h http.Header, names []string, show bool) map[string][]string {
	if names == nil {
		names = Names(h)
	}
	out := make(map[string][]string, len(names))
	for _, n := range names {
		if vs := Values(h, n, show); len(vs) > 0 {
			out[strings.ToLower(n)] = vs
		}
	}
	return out
}
