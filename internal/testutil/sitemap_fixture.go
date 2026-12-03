package testutil

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

// SitemapHandler serves a small site with robots.txt, a sitemap index, a
// gzipped child sitemap, a missing child and pages with various statuses.
func SitemapHandler() http.Handler {
	mux := http.NewServeMux()
	origin := func(r *http.Request) string { return "http://" + r.Host }
	mux.HandleFunc("/robots.txt", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "User-agent: *\nDisallow: /admin\n\nSitemap: %s/sitemap_index.xml\n", origin(r))
	})
	mux.HandleFunc("/sitemap_index.xml", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/xml")
		fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?>
<sitemapindex xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">
<sitemap><loc>%[1]s/sitemaps/posts.xml</loc></sitemap>
<sitemap><loc>/sitemaps/pages.xml.gz</loc></sitemap>
<sitemap><loc>%[1]s/sitemaps/missing.xml</loc></sitemap>
</sitemapindex>`, origin(r))
	})
	mux.HandleFunc("/sitemaps/posts.xml", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/xml")
		fmt.Fprintf(w, `<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">
<url><loc>%[1]s/page/ok</loc><lastmod>2025-01-01</lastmod></url>
<url><loc>%[1]s/page/old</loc></url>
<url><loc>%[1]s/page/gone</loc></url>
<url><loc>https://other.example.org/elsewhere</loc></url>
</urlset>`, origin(r))
	})
	mux.HandleFunc("/sitemaps/pages.xml.gz", func(w http.ResponseWriter, r *http.Request) {
		var buf bytes.Buffer
		zw := gzip.NewWriter(&buf)
		fmt.Fprintf(zw, `<urlset><url><loc>%[1]s/page/ok</loc></url><url><loc>%[1]s/page/about</loc></url></urlset>`, origin(r))
		_ = zw.Close()
		w.Header().Set("Content-Type", "application/gzip")
		_, _ = w.Write(buf.Bytes())
	})
	mux.HandleFunc("/sitemap.xml", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, "<html><body>Page not found</body></html>") // soft 404
	})
	mux.HandleFunc("/page/ok", func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "ok") })
	mux.HandleFunc("/page/about", func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "about") })
	mux.HandleFunc("/page/old", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/page/ok", http.StatusMovedPermanently)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) })
	return mux
}

// SitemapServer starts a server with SitemapHandler.
func SitemapServer(t testing.TB) *httptest.Server {
	t.Helper()
	s := httptest.NewServer(SitemapHandler())
	t.Cleanup(s.Close)
	return s
}
