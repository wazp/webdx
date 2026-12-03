package cli

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/wazp/webdx/internal/exitcode"
	"github.com/wazp/webdx/internal/testutil"
)

func TestSitemapDiscovery(t *testing.T) {
	srv := testutil.SitemapServer(t)
	r := run(t, "sitemap", srv.URL).wantCode(t, 0)
	contains(t, r.stdout, "robots.txt: 200, 1 Sitemap directive", "/sitemap_index.xml", "sitemapindex", "3 sitemaps",
		"/sitemaps/posts.xml", "4 URLs", "/sitemaps/pages.xml.gz (gz)", "2 URLs", "404", "HTML page, not a sitemap",
		"Total: 3 sitemaps available, 5 unique URLs", "different origin")
	if strings.Contains(r.stdout, "Checked:") {
		t.Error("URLs must not be requested without --check-urls")
	}

	m := run(t, "sitemap", srv.URL, "--json").wantCode(t, 0).json(t)
	if m["available_sitemaps"] != float64(3) || m["unique_urls"] != float64(5) {
		t.Errorf("counts: %v %v", m["available_sitemaps"], m["unique_urls"])
	}
	robots := m["robots"].(map[string]any)
	if robots["status"] != float64(200) || len(robots["sitemaps"].([]any)) != 1 {
		t.Errorf("robots: %v", robots)
	}
	if len(m["url_checks"].([]any)) != 0 {
		t.Error("no URL checks expected")
	}
}

func TestSitemapCheckURLs(t *testing.T) {
	srv := testutil.SitemapServer(t)
	r := run(t, "sitemap", srv.URL, "--check-urls", "--limit", "3").wantCode(t, exitcode.CheckFailed)
	contains(t, r.stdout, "/page/ok", "/page/old", "301", "/page/gone", "404", "3 URLs checked (first 3 of 5), 2 not 200")
	if strings.Contains(r.stdout, "/page/about") {
		t.Error("--limit 3 should not reach the fifth URL")
	}
	m := run(t, "sitemap", srv.URL+"/sitemaps/posts.xml", "--check-urls", "--limit", "1", "--json").wantCode(t, 0).json(t)
	checks := m["url_checks"].([]any)
	if len(checks) != 1 || checks[0].(map[string]any)["ok"] != true {
		t.Errorf("checks: %v", checks)
	}
	if m["robots"] != nil {
		t.Error("direct sitemap mode should not fetch robots.txt")
	}
	run(t, "sitemap", srv.URL, "--limit", "5").wantCode(t, exitcode.Usage)
	run(t, "sitemap", srv.URL, "--check-urls", "--limit", "5000").wantCode(t, exitcode.Usage)
}

func TestSitemapNoneAndErrors(t *testing.T) {
	empty := httptest.NewServer(http.NotFoundHandler())
	defer empty.Close()
	r := run(t, "sitemap", empty.URL).wantCode(t, exitcode.CheckFailed)
	contains(t, r.stdout, "robots.txt: 404", "No sitemap is available")

	srv := testutil.SitemapServer(t)
	run(t, "sitemap", srv.URL, "--max-sitemaps", "2", "--json").wantCode(t, 0)
	contains(t, run(t, "sitemap", srv.URL, "--max-sitemaps", "2").stdout, "not fetched (--max-sitemaps 2)")

	m := run(t, "sitemap", "http://"+testutil.ClosedPort(t), "--json").wantCode(t, exitcode.Transport).json(t)
	if m["robots"].(map[string]any)["error"].(map[string]any)["kind"] != "connect" {
		t.Errorf("robots error: %v", m["robots"])
	}
}
