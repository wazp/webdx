package headerset

import (
	"net/http"
	"strings"
)

// DetectCDN guesses the CDN or edge platform from response headers.
// It returns "" when nothing identifiable is present.
func DetectCDN(h http.Header) string {
	server := strings.ToLower(h.Get("Server"))
	has := func(n string) bool { return h.Get(n) != "" }
	switch {
	case has("CF-Ray") || has("CF-Cache-Status") || server == "cloudflare":
		return "Cloudflare"
	case has("X-Vercel-Id") || has("X-Vercel-Cache"):
		return "Vercel"
	case has("X-Amz-Cf-Id") || has("X-Amz-Cf-Pop") || strings.Contains(strings.ToLower(h.Get("Via")), "cloudfront"):
		return "Amazon CloudFront"
	case has("X-Azure-Ref"):
		return "Azure Front Door"
	case has("X-Nf-Request-Id") || server == "netlify":
		return "Netlify"
	case strings.HasPrefix(server, "akamai") || has("Akamai-Cache-Status") || has("X-Akamai-Transformed") || has("Akamai-Grn"):
		return "Akamai"
	case has("X-Fastly-Request-Id") || (has("X-Served-By") && strings.HasPrefix(h.Get("X-Served-By"), "cache-")) || has("Fastly-Debug-Digest"):
		return "Fastly"
	case strings.HasPrefix(server, "bunnycdn") || has("CDN-Pullzone"):
		return "Bunny CDN"
	case has("X-Varnish"):
		return "Varnish"
	}
	return ""
}

// CacheState is a normalized cache outcome.
type CacheState string

const (
	CacheHit         CacheState = "hit"
	CacheMiss        CacheState = "miss"
	CacheStale       CacheState = "stale"
	CacheExpired     CacheState = "expired"
	CacheRevalidated CacheState = "revalidated"
	CacheBypass      CacheState = "bypass"
	CacheDynamic     CacheState = "dynamic"
	CacheUnknown     CacheState = ""
)

// CacheStatus is a cache outcome together with the header it came from.
type CacheStatus struct {
	State  CacheState
	Header string
	Raw    string
}

// ReadCacheStatus interprets the most specific cache status header present.
func ReadCacheStatus(h http.Header) CacheStatus {
	for _, name := range []string{"CF-Cache-Status", "X-Vercel-Cache", "Cache-Status", "X-Cache", "X-Cache-Status", "X-Proxy-Cache", "Akamai-Cache-Status", "CDN-Cache"} {
		raw := Join(h, name)
		if raw == "" {
			continue
		}
		var st CacheState
		if name == "Cache-Status" {
			st = parseRFC9211(raw)
		} else {
			st = parseToken(raw)
		}
		if st != CacheUnknown {
			return CacheStatus{State: st, Header: name, Raw: raw}
		}
	}
	return CacheStatus{}
}

// parseToken handles CF-Cache-Status, X-Vercel-Cache, X-Cache and friends.
// Multi-layer values ("MISS, HIT" from Fastly shielding) use the last entry,
// which is the cache closest to the client.
func parseToken(raw string) CacheState {
	parts := strings.Split(raw, ",")
	v := strings.ToUpper(strings.TrimSpace(parts[len(parts)-1]))
	switch {
	case v == "":
		return CacheUnknown
	case strings.HasPrefix(v, "REFRESHHIT"), strings.HasPrefix(v, "REVALIDATED"), v == "TCP_REFRESH_HIT":
		return CacheRevalidated
	case strings.Contains(v, "STALE"), v == "UPDATING":
		return CacheStale
	case strings.Contains(v, "HIT"):
		return CacheHit
	case v == "EXPIRED":
		return CacheExpired
	case strings.Contains(v, "MISS"), v == "PRERENDER":
		return CacheMiss
	case v == "BYPASS", strings.Contains(v, "NOCACHE"), strings.Contains(v, "UNCACHEABLE"), strings.HasPrefix(v, "PASS"):
		return CacheBypass
	case v == "DYNAMIC":
		return CacheDynamic
	}
	return CacheUnknown
}

// parseRFC9211 reads the last (closest to client) member of a Cache-Status header.
func parseRFC9211(raw string) CacheState {
	members := strings.Split(raw, ",")
	m := strings.ToLower(strings.TrimSpace(members[len(members)-1]))
	params := strings.Split(m, ";")
	st := CacheUnknown
	for _, p := range params[1:] {
		k, v, _ := strings.Cut(strings.TrimSpace(p), "=")
		v = strings.Trim(v, `"`)
		switch k {
		case "hit":
			return CacheHit
		case "fwd":
			switch v {
			case "stale":
				st = CacheStale
			case "bypass", "method", "request":
				st = CacheBypass
			default: // uri-miss, vary-miss, miss
				st = CacheMiss
			}
		}
	}
	return st
}
