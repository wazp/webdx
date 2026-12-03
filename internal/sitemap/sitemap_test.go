package sitemap

import (
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func TestParseURLSet(t *testing.T) {
	doc, err := Parse([]byte(`<?xml version="1.0" encoding="UTF-8"?>
<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9" xmlns:image="http://www.google.com/schemas/sitemap-image/1.1">
  <url><loc> https://example.com/ </loc><lastmod>2025-01-01</lastmod></url>
  <url>
    <loc>https://example.com/a?x=1&amp;y=2</loc>
    <image:image><image:loc>https://example.com/img.png</image:loc></image:image>
  </url>
  <url><lastmod>2025-01-02</lastmod></url>
</urlset>`))
	if err != nil {
		t.Fatal(err)
	}
	if doc.Kind != URLSet || doc.Count != 2 {
		t.Fatalf("kind=%s count=%d", doc.Kind, doc.Count)
	}
	want := []Entry{{Loc: "https://example.com/", LastMod: "2025-01-01"}, {Loc: "https://example.com/a?x=1&y=2"}}
	if !reflect.DeepEqual(doc.Entries, want) {
		t.Errorf("entries = %+v", doc.Entries)
	}
}

func TestParseIndex(t *testing.T) {
	doc, err := Parse([]byte(`<sitemapindex xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">
<sitemap><loc>https://example.com/sitemap-posts.xml</loc></sitemap>
<sitemap><loc>https://example.com/sitemap-pages.xml.gz</loc><lastmod>2025-02-02T10:00:00Z</lastmod></sitemap>
</sitemapindex>`))
	if err != nil || doc.Kind != Index || len(doc.Entries) != 2 {
		t.Fatalf("doc=%+v err=%v", doc, err)
	}
	if doc.Entries[1].LastMod != "2025-02-02T10:00:00Z" {
		t.Errorf("lastmod %q", doc.Entries[1].LastMod)
	}
}

func TestParseOtherXMLAndErrors(t *testing.T) {
	doc, err := Parse([]byte(`<rss version="2.0"><channel></channel></rss>`))
	if err != nil || doc.Kind != Unknown || doc.Root != "rss" {
		t.Errorf("rss: %+v %v", doc, err)
	}
	if _, err := Parse([]byte("<html><body>Not found</p></body>")); err != nil {
		// html root is "unknown", not an error
		t.Errorf("html: %v", err)
	}
	if _, err := Parse([]byte("")); !errors.Is(err, ErrNotSitemap) {
		t.Errorf("empty: %v", err)
	}
	if _, err := Parse([]byte("User-agent: *\nDisallow: /")); !errors.Is(err, ErrNotSitemap) {
		t.Errorf("non-URL text: %v", err)
	}
	doc, err = Parse([]byte(`<urlset><url><loc>https://example.com/</loc></url><url><loc>broken`))
	if err == nil || doc == nil || doc.Count != 1 {
		t.Errorf("truncated XML should return partial doc and error: %+v %v", doc, err)
	}
	if _, err := Parse([]byte(`<?xml version="1.0" encoding="ISO-8859-1"?><urlset></urlset>`)); err == nil {
		t.Error("unsupported charset should error")
	}
}

func TestParseText(t *testing.T) {
	doc, err := Parse([]byte("https://example.com/\r\n\r\nhttps://example.com/b\n"))
	if err != nil || doc.Kind != Text || doc.Count != 2 {
		t.Errorf("text: %+v %v", doc, err)
	}
}

func TestMaxEntries(t *testing.T) {
	var b strings.Builder
	b.WriteString("<urlset>")
	for i := 0; i < MaxEntries+5; i++ {
		fmt.Fprintf(&b, "<url><loc>https://example.com/%d</loc></url>", i)
	}
	b.WriteString("</urlset>")
	doc, err := Parse([]byte(b.String()))
	if err != nil || !doc.Truncated || doc.Count != MaxEntries+5 || len(doc.Entries) != MaxEntries {
		t.Errorf("truncated=%v count=%d entries=%d err=%v", doc.Truncated, doc.Count, len(doc.Entries), err)
	}
}

func TestGunzip(t *testing.T) {
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	_, _ = zw.Write([]byte("<urlset></urlset>"))
	_ = zw.Close()
	out, was, err := Gunzip(buf.Bytes(), 1<<20)
	if err != nil || !was || string(out) != "<urlset></urlset>" {
		t.Errorf("gunzip: %q %v %v", out, was, err)
	}
	plain, was, _ := Gunzip([]byte("<urlset/>"), 10)
	if was || string(plain) != "<urlset/>" {
		t.Error("plain input should pass through")
	}
}

func TestRobotsSitemaps(t *testing.T) {
	got := RobotsSitemaps([]byte("User-agent: *\nDisallow: /admin\n\nSitemap: https://example.com/sitemap.xml\nsitemap:https://example.com/news.xml # news\nSITEMAP: https://example.com/sitemap.xml\nSitemap:\n"))
	want := []string{"https://example.com/sitemap.xml", "https://example.com/news.xml"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v", got)
	}
}
