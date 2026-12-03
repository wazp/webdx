package htmlassets

import (
	"net/url"
	"strings"
	"testing"

	"github.com/wazp/webdx/internal/testutil"
)

func TestExtract(t *testing.T) {
	page, _ := url.Parse("https://www.example.com/en/page?x=1")
	got, err := Extract(strings.NewReader(testutil.PageHTML), page)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]Kind{
		"https://www.example.com/assets/app.3f9a1c2b.css": CSS,
		"https://www.example.com/en/css/site.css":         CSS,
		"https://fonts.example.net/css?family=X":          CSS,
		"https://www.example.com/fonts/inter.woff2":       Font,
		"https://www.example.com/img/hero.jpg":            Image,
		"https://www.example.com/img/hero-1x.jpg":         Image,
		"https://www.example.com/img/hero-2x.jpg":         Image,
		"https://www.example.com/js/module.mjs":           JS,
		"https://www.example.com/favicon.ico":             Icon,
		"https://www.example.com/js/main.js?v=12":         JS,
		"https://cdn.example.org/lib.js":                  JS,
		"https://www.example.com/img/a.png":               Image,
		"https://www.example.com/img/a-480.png":           Image,
		"https://www.example.com/img/a-960.png":           Image,
		"https://www.example.com/img/b.avif":              Image,
		"https://www.example.com/img/b.jpg":               Image,
		"https://www.example.com/img/poster.jpg":          Image,
		"https://www.example.com/media/clip.mp4":          Media,
	}
	seen := map[string]bool{}
	for _, a := range got {
		s := a.URL.String()
		if seen[s] {
			t.Errorf("duplicate %s", s)
		}
		seen[s] = true
		k, ok := want[s]
		if !ok {
			t.Errorf("unexpected asset %s (%s)", s, a.Kind)
			continue
		}
		if k != a.Kind {
			t.Errorf("%s: kind %s, want %s", s, a.Kind, k)
		}
	}
	for s := range want {
		if !seen[s] {
			t.Errorf("missing %s", s)
		}
	}
	if got[0].URL.String() != "https://www.example.com/assets/app.3f9a1c2b.css" {
		t.Errorf("document order not preserved: %s first", got[0].URL)
	}
}

func TestExtractBaseHref(t *testing.T) {
	page, _ := url.Parse("http://example.com/sub/page")
	got, err := Extract(strings.NewReader(`<html><head><base href="/static/"><link rel=stylesheet href="b.css"></head><body><img src="logo.png"></body></html>`), page)
	if err != nil || len(got) != 2 {
		t.Fatalf("got %v %v", got, err)
	}
	if got[0].URL.String() != "http://example.com/static/b.css" || got[1].URL.String() != "http://example.com/static/logo.png" {
		t.Errorf("base not applied: %s %s", got[0].URL, got[1].URL)
	}
}

func TestExtractMalformed(t *testing.T) {
	page, _ := url.Parse("https://example.com/")
	got, err := Extract(strings.NewReader(`<img src="/a.png"<script src=/b.js><link rel="STYLESHEET icon" href=/c.css`), page)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) == 0 {
		t.Error("parser should recover from malformed HTML")
	}
}
