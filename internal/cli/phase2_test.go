package cli

import (
	"net/url"
	"strings"
	"testing"

	"github.com/wazp/webdx/internal/exitcode"
	"github.com/wazp/webdx/internal/htmlassets"
	"github.com/wazp/webdx/internal/testutil"
)

func TestAssets(t *testing.T) {
	srv := testutil.Server(t)
	r := run(t, "assets", srv.URL+"/page").wantCode(t, 0)
	contains(t, r.stdout, "css", "/assets/app.3f9a1c2b.css", "http://cdn.example.org/lib.js", "Found:", "static HTML only")

	p := run(t, "assets", srv.URL+"/page", "--type", "css,js", "--same-origin", "--plain").wantCode(t, 0)
	lines := strings.Split(strings.TrimSpace(p.stdout), "\n")
	want := []string{
		srv.URL + "/assets/app.3f9a1c2b.css",
		srv.URL + "/css/site.css",
		srv.URL + "/js/module.mjs",
		srv.URL + "/js/main.js?v=12",
	}
	if strings.Join(lines, "\n") != strings.Join(want, "\n") {
		t.Errorf("plain output:\n%s\nwant:\n%s", p.stdout, strings.Join(want, "\n"))
	}

	m := run(t, "assets", srv.URL+"/sub/page-base", "--json").wantCode(t, 0).json(t)
	if m["count"] != float64(2) {
		t.Errorf("count = %v", m["count"])
	}
	first := m["assets"].([]any)[0].(map[string]any)
	if first["url"] != srv.URL+"/static/b.css" || first["same_origin"] != true {
		t.Errorf("first asset: %v", first)
	}

	run(t, "assets", srv.URL+"/page", "--type", "bogus").wantCode(t, exitcode.Usage)
	run(t, "assets", "http://"+testutil.ClosedPort(t)).wantCode(t, exitcode.Transport)
	contains(t, run(t, "assets", srv.URL+"/gzip").stderr, "not HTML")
}

func TestCacheAsset(t *testing.T) {
	srv := testutil.Server(t)
	r := run(t, "cache", srv.URL+"/page", "--asset").wantCode(t, 0)
	contains(t, r.stdout, "Page: "+srv.URL+"/page", "Asset: "+srv.URL+"/assets/app.3f9a1c2b.css", "X-Cache", "cache hit on subsequent request")

	m := run(t, "cache", srv.URL+"/page", "--asset", "--json").wantCode(t, 0).json(t)
	if m["page_url"] != srv.URL+"/page" || m["url"] != srv.URL+"/assets/app.3f9a1c2b.css" {
		t.Errorf("json: page_url=%v url=%v", m["page_url"], m["url"])
	}
	contains(t, run(t, "cache", srv.URL+"/no-assets", "--asset").wantCode(t, exitcode.CheckFailed).stderr, "no same-origin static asset")
}

func TestPickCacheAsset(t *testing.T) {
	page, _ := url.Parse("https://example.com/")
	mk := func(s string, k htmlassets.Kind) htmlassets.Asset {
		u, _ := url.Parse(s)
		return htmlassets.Asset{URL: u, Kind: k}
	}
	list := []htmlassets.Asset{
		mk("https://cdn.other.com/app.abcdef12.css", htmlassets.CSS),
		mk("https://example.com/img/logo.png", htmlassets.Image),
		mk("https://example.com/css/site.css", htmlassets.CSS),
		mk("https://example.com/js/chunk-9f8e7d6c.js", htmlassets.JS),
	}
	if got := pickCacheAsset(page, list); got.String() != "https://example.com/js/chunk-9f8e7d6c.js" {
		t.Errorf("picked %s", got)
	}
	for _, tc := range []struct {
		u    string
		want bool
	}{
		{"/app.3f9a1c2b.css", true},
		{"/main-BkZ3x9Qa.js", true},
		{"/jquery-3.7.1.min.js", false},
		{"/site.css", false},
		{"/site.css?v=42", true},
		{"/application.css", false},
	} {
		u, _ := url.Parse(tc.u)
		if got := isFingerprinted(u); got != tc.want {
			t.Errorf("isFingerprinted(%s) = %v", tc.u, got)
		}
	}
}

func TestTiming(t *testing.T) {
	srv := testutil.Server(t)
	r := run(t, "timing", srv.URL+"/ok").wantCode(t, 0)
	contains(t, r.stdout, "DNS lookup", "TCP connect", "TLS handshake", "Server wait (TTFB)", "Content transfer", "Total", "Cumulative", "Core Web Vitals")

	m := run(t, "timing", srv.URL+"/ok", "--requests", "4", "--json").wantCode(t, 0).json(t)
	reqs := m["requests"].([]any)
	if len(reqs) != 4 {
		t.Fatalf("requests = %d", len(reqs))
	}
	tm := reqs[0].(map[string]any)["timing"].(map[string]any)
	if tm["dns_ms"] != nil || tm["tls_ms"] != nil {
		t.Errorf("DNS/TLS should be null for http to an IP: %v", tm)
	}
	// Phases must be present; durations may be 0 on Windows, whose clock
	// resolution is coarser than a loopback request.
	if tm["connect_ms"] == nil || tm["total_ms"] == nil || tm["total_ms"].(float64) < 0 {
		t.Errorf("connect/total missing: %v", tm)
	}
	st := m["total"].(map[string]any)
	if st["min_ms"].(float64) > st["median_ms"].(float64) || st["median_ms"].(float64) > st["max_ms"].(float64) {
		t.Errorf("stats out of order: %v", st)
	}
	multi := run(t, "timing", srv.URL+"/ok", "-n", "3", "--reuse").wantCode(t, 0)
	contains(t, multi.stdout, "Median", "yes")

	srvTLS, ca := testutil.TLSServer(t)
	m = run(t, "timing", srvTLS.URL+"/ok", "--ca-cert", ca, "--json").wantCode(t, 0).json(t)
	tm = m["requests"].([]any)[0].(map[string]any)["timing"].(map[string]any)
	if tm["tls_ms"] == nil {
		t.Errorf("TLS phase missing over https")
	}
	run(t, "timing", srv.URL, "--requests", "50").wantCode(t, exitcode.Usage)
	run(t, "timing", "http://"+testutil.ClosedPort(t)).wantCode(t, exitcode.Transport)
}

func TestSecurity(t *testing.T) {
	srv, ca := testutil.TLSServer(t)
	good := run(t, "security", srv.URL+"/secure-headers", "--ca-cert", ca, "--json").wantCode(t, 0).json(t)
	levels := map[string]string{}
	for _, h := range good["headers"].([]any) {
		f := h.(map[string]any)
		levels[f["header"].(string)] = f["level"].(string)
	}
	for _, name := range []string{"Content-Security-Policy", "Strict-Transport-Security", "X-Content-Type-Options", "X-Frame-Options"} {
		if levels[name] != "ok" {
			t.Errorf("%s level %q on a well-configured response", name, levels[name])
		}
	}
	if len(good["observations"].([]any)) != 0 {
		t.Errorf("unexpected observations: %v", good["observations"])
	}
	if strings.Contains(run(t, "security", srv.URL+"/secure-headers", "--ca-cert", ca).stdout, "topsecret") {
		t.Error("cookie value leaked")
	}

	weak := run(t, "security", srv.URL+"/weak-headers", "--ca-cert", ca).wantCode(t, 0)
	contains(t, weak.stdout, "'unsafe-inline'", "'unsafe-eval'", "allows https:", "max-age is 0 days", "ALLOW-FROM is obsolete",
		`only valid value is "nosniff"`, "unsafe-url", "Discloses software version", "X-XSS-Protection", `Cookie "tracking" lacks Secure, HttpOnly, SameSite`,
		"not a vulnerability scan")
	if strings.Contains(strings.ToLower(weak.stdout), "score") {
		t.Error("security output must not contain a score")
	}

	plain := testutil.Server(t)
	m := run(t, "security", plain.URL+"/ok", "--json").wantCode(t, 0).json(t)
	for _, h := range m["headers"].([]any) {
		f := h.(map[string]any)
		if f["header"] == "Strict-Transport-Security" && f["level"] != "info" {
			t.Errorf("HSTS over http should be info, got %v", f["level"])
		}
	}
	r := run(t, "security", plain.URL+"/redirect/chain", "--plain").wantCode(t, 0)
	if !strings.Contains(r.stdout, "Content-Security-Policy\tmissing") {
		t.Errorf("plain output: %s", r.stdout)
	}
}

func TestCompression(t *testing.T) {
	srv := testutil.Server(t)
	r := run(t, "compression", srv.URL+"/multi").wantCode(t, 0)
	contains(t, r.stdout, "identity", "gzip", "br", "zstd", "baseline", "not supported", "zstd not supported")

	m := run(t, "compression", srv.URL+"/multi", "--json").wantCode(t, 0).json(t)
	vars := m["variants"].([]any)
	if len(vars) != 4 {
		t.Fatalf("variants = %d", len(vars))
	}
	id, gz, br := vars[0].(map[string]any), vars[1].(map[string]any), vars[2].(map[string]any)
	if id["transferred_bytes"] != float64(len(testutil.Body)) || m["uncompressed_bytes"] != float64(len(testutil.Body)) {
		t.Errorf("identity size: %v", id["transferred_bytes"])
	}
	if gz["content_encoding"] != "gzip" || gz["transferred_bytes"].(float64) >= id["transferred_bytes"].(float64)/10 {
		t.Errorf("gzip must report encoded size: %v", gz)
	}
	if br["transferred_bytes"] != float64(200) || br["savings_percent"].(float64) < 98 {
		t.Errorf("br: %v", br)
	}
	if z := vars[3].(map[string]any); z["supported"] != false || z["savings_percent"] != float64(0) {
		t.Errorf("zstd: %v", z)
	}

	contains(t, run(t, "compression", srv.URL+"/image.png").stdout, "already a compressed format")
	contains(t, run(t, "compression", srv.URL+"/uncompressed.js").stdout, "text-based but was never compressed")
	contains(t, run(t, "compression", srv.URL+"/novary").stdout, "no Vary: Accept-Encoding")
	ag := run(t, "compression", srv.URL+"/always-gzip", "--json").wantCode(t, 0).json(t)
	if ag["uncompressed_bytes"] != nil {
		t.Errorf("baseline should be null when identity is ignored: %v", ag["uncompressed_bytes"])
	}
	run(t, "compression", "http://"+testutil.ClosedPort(t)).wantCode(t, exitcode.Transport)
}

func TestCompare(t *testing.T) {
	a := testutil.Server(t)
	b := testutil.Server(t)
	r := run(t, "compare", a.URL+"/ok", b.URL+"/ok").wantCode(t, 0)
	contains(t, r.stdout, "A: "+a.URL+"/ok", "Status", "Content-Type", "Summary: 0 significant")

	m := run(t, "compare", a.URL+"/ok", b.URL+"/secure-headers", "--json").wantCode(t, 0).json(t)
	if m["summary"].(map[string]any)["significant_differences"].(float64) < 3 {
		t.Errorf("expected significant differences: %v", m["summary"])
	}
	found := false
	for _, row := range m["rows"].([]any) {
		rw := row.(map[string]any)
		if rw["field"] == "Content-Security-Policy" && rw["same"] == false && rw["category"] == "significant" {
			found = true
		}
	}
	if !found {
		t.Error("CSP difference not reported")
	}

	red := run(t, "compare", a.URL+"/redirect/chain", b.URL+"/redirect/chain", "--plain").wantCode(t, 0)
	contains(t, red.stdout, "Location\t/redirect/two\t/redirect/two\tsame")
	fl := run(t, "compare", a.URL+"/redirect/chain", b.URL+"/redirect/chain", "-L").wantCode(t, 0)
	contains(t, fl.stdout, "Final URL", "/ok?from=chain (3 redirects)")

	run(t, "compare", a.URL).wantCode(t, exitcode.Usage)
	run(t, "compare", a.URL+"/ok", "http://"+testutil.ClosedPort(t)).wantCode(t, exitcode.Transport)
}
