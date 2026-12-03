package headerset

import (
	"net/http"
	"reflect"
	"testing"
)

func TestReadCacheStatus(t *testing.T) {
	tests := []struct {
		name, header, value string
		want                CacheState
	}{
		{"cloudflare hit", "CF-Cache-Status", "HIT", CacheHit},
		{"cloudflare miss", "CF-Cache-Status", "MISS", CacheMiss},
		{"cloudflare dynamic", "CF-Cache-Status", "DYNAMIC", CacheDynamic},
		{"cloudflare expired", "CF-Cache-Status", "EXPIRED", CacheExpired},
		{"cloudflare revalidated", "CF-Cache-Status", "REVALIDATED", CacheRevalidated},
		{"cloudflare updating", "CF-Cache-Status", "UPDATING", CacheStale},
		{"vercel stale", "X-Vercel-Cache", "STALE", CacheStale},
		{"vercel prerender", "X-Vercel-Cache", "PRERENDER", CacheMiss},
		{"fastly shield miss edge hit", "X-Cache", "MISS, HIT", CacheHit},
		{"fastly edge miss", "X-Cache", "HIT, MISS", CacheMiss},
		{"cloudfront hit", "X-Cache", "Hit from cloudfront", CacheHit},
		{"cloudfront refresh", "X-Cache", "RefreshHit from cloudfront", CacheRevalidated},
		{"cloudfront miss", "X-Cache", "Miss from cloudfront", CacheMiss},
		{"azure", "X-Cache", "TCP_HIT", CacheHit},
		{"azure nocache", "X-Cache", "CONFIG_NOCACHE", CacheBypass},
		{"rfc9211 hit", "Cache-Status", "ExampleCache; hit; ttl=30", CacheHit},
		{"rfc9211 fwd", "Cache-Status", `Origin; fwd=uri-miss, Edge; fwd=miss; stored`, CacheMiss},
		{"rfc9211 last member wins", "Cache-Status", "Origin; fwd=miss, Edge; hit", CacheHit},
		{"rfc9211 bypass", "Cache-Status", "Edge; fwd=bypass", CacheBypass},
		{"nginx", "X-Cache-Status", "BYPASS", CacheBypass},
		{"unknown value", "X-Cache", "weird", CacheUnknown},
	}
	for _, tt := range tests {
		h := http.Header{}
		h.Set(tt.header, tt.value)
		if got := ReadCacheStatus(h).State; got != tt.want {
			t.Errorf("%s: got %q, want %q", tt.name, got, tt.want)
		}
	}
	if s := ReadCacheStatus(http.Header{}); s.State != CacheUnknown || s.Header != "" {
		t.Errorf("empty headers: %+v", s)
	}
	// Precedence: CF-Cache-Status beats X-Cache.
	h := http.Header{}
	h.Set("X-Cache", "MISS")
	h.Set("CF-Cache-Status", "HIT")
	if s := ReadCacheStatus(h); s.State != CacheHit || s.Header != "CF-Cache-Status" {
		t.Errorf("precedence: %+v", s)
	}
}

func TestDetectCDN(t *testing.T) {
	tests := []struct {
		h    map[string]string
		want string
	}{
		{map[string]string{"CF-Ray": "abc-ARN"}, "Cloudflare"},
		{map[string]string{"Server": "cloudflare"}, "Cloudflare"},
		{map[string]string{"X-Vercel-Id": "arn1::x"}, "Vercel"},
		{map[string]string{"X-Amz-Cf-Pop": "ARN56-C1"}, "Amazon CloudFront"},
		{map[string]string{"X-Azure-Ref": "0abc"}, "Azure Front Door"},
		{map[string]string{"X-Served-By": "cache-arn-123"}, "Fastly"},
		{map[string]string{"Server": "AkamaiGHost"}, "Akamai"},
		{map[string]string{"Server": "Netlify"}, "Netlify"},
		{map[string]string{"Server": "nginx"}, ""},
	}
	for _, tt := range tests {
		h := http.Header{}
		for k, v := range tt.h {
			h.Set(k, v)
		}
		if got := DetectCDN(h); got != tt.want {
			t.Errorf("DetectCDN(%v) = %q, want %q", tt.h, got, tt.want)
		}
	}
}

func TestRedact(t *testing.T) {
	tests := []struct{ name, in, want string }{
		{"Set-Cookie", "session=abc123; Path=/; HttpOnly", "session=[redacted]; Path=/; HttpOnly"},
		{"Set-Cookie", "flag=1", "flag=[redacted]"},
		{"Authorization", "Bearer xyz", "[redacted]"},
		{"Cookie", "a=b", "[redacted]"},
		{"Content-Type", "text/html", "text/html"},
	}
	for _, tt := range tests {
		if got := Redact(tt.name, tt.in, false); got != tt.want {
			t.Errorf("Redact(%s, %q) = %q, want %q", tt.name, tt.in, got, tt.want)
		}
		if got := Redact(tt.name, tt.in, true); got != tt.in {
			t.Errorf("Redact(show) changed value: %q", got)
		}
	}
}

func TestPresentAndMap(t *testing.T) {
	h := http.Header{}
	h.Set("Etag", `"x"`)
	h.Add("Set-Cookie", "a=1")
	h.Add("Set-Cookie", "b=2; Secure")
	h.Set("Content-Type", "text/plain")
	got := Present([]string{"Content-Type", "ETag", "Age", "Set-Cookie"}, h)
	if want := []string{"Content-Type", "ETag", "Set-Cookie"}; !reflect.DeepEqual(got, want) {
		t.Errorf("Present = %v, want %v", got, want)
	}
	m := Map(h, nil, false)
	if want := []string{"a=[redacted]", "b=[redacted]; Secure"}; !reflect.DeepEqual(m["set-cookie"], want) {
		t.Errorf("Map set-cookie = %v", m["set-cookie"])
	}
	if _, ok := m["etag"]; !ok {
		t.Errorf("Map keys not lowercase: %v", m)
	}
}
