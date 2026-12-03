// Package testutil provides local HTTP fixture servers for tests. Nothing here
// talks to external networks.
package testutil

import (
	"bytes"
	"compress/gzip"
	"encoding/pem"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

var discardLog = log.New(io.Discard, "", 0)

// Body is the uncompressed body served by /gzip and /big.
var Body = bytes.Repeat([]byte("webdx fixture body, highly compressible. "), 500)

// Handler returns the fixture routes. Every server gets its own counters.
func Handler() http.Handler {
	var cdnHits atomic.Int64
	mux := http.NewServeMux()

	mux.HandleFunc("/ok", func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Type", "text/html; charset=utf-8")
		h.Set("Cache-Control", "public, max-age=60")
		h.Set("ETag", `W/"abc123"`)
		h.Set("Last-Modified", "Wed, 01 Jan 2025 00:00:00 GMT")
		h.Set("X-Custom", "custom-value")
		fmt.Fprint(w, "<html><body>ok</body></html>")
	})
	mux.HandleFunc("/cdn", func(w http.ResponseWriter, r *http.Request) {
		n := cdnHits.Add(1)
		h := w.Header()
		h.Set("Content-Type", "text/css")
		h.Set("Cache-Control", "public, max-age=31536000, immutable")
		h.Set("ETag", `"css-v1"`)
		h.Set("CF-Ray", fmt.Sprintf("8f%04d-ARN", n))
		if n == 1 {
			h.Set("CF-Cache-Status", "MISS")
		} else {
			h.Set("CF-Cache-Status", "HIT")
			h.Set("Age", strconv.FormatInt(n-1, 10))
		}
		fmt.Fprint(w, "body{}")
	})
	mux.HandleFunc("/nocdn", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "max-age=0")
		fmt.Fprint(w, "plain")
	})
	mux.HandleFunc("/private", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "private, no-cache")
		w.Header().Add("Set-Cookie", "session=supersecret; Path=/; HttpOnly")
		fmt.Fprint(w, "private")
	})
	mux.HandleFunc("/redirect/chain", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/redirect/two", http.StatusMovedPermanently)
	})
	mux.HandleFunc("/redirect/two", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", "two-b") // relative to /redirect/
		w.WriteHeader(http.StatusFound)
	})
	mux.HandleFunc("/redirect/two-b", func(w http.ResponseWriter, r *http.Request) {
		scheme := "http"
		if r.TLS != nil {
			scheme = "https"
		}
		w.Header().Set("Location", scheme+"://"+r.Host+"/ok?from=chain")
		w.WriteHeader(http.StatusTemporaryRedirect)
	})
	mux.HandleFunc("/redirect/loop-a", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/redirect/loop-b", http.StatusFound)
	})
	mux.HandleFunc("/redirect/loop-b", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/redirect/loop-a", http.StatusFound)
	})
	mux.HandleFunc("/redirect/many", func(w http.ResponseWriter, r *http.Request) {
		n, _ := strconv.Atoi(r.URL.Query().Get("n"))
		if n <= 0 {
			fmt.Fprint(w, "done")
			return
		}
		http.Redirect(w, r, "/redirect/many?n="+strconv.Itoa(n-1), http.StatusFound)
	})
	mux.HandleFunc("/redirect/query", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", "/ok?"+r.URL.RawQuery)
		w.WriteHeader(http.StatusMovedPermanently)
	})
	mux.HandleFunc("/redirect/nolocation", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusFound)
	})
	mux.HandleFunc("/status/", func(w http.ResponseWriter, r *http.Request) {
		code, err := strconv.Atoi(strings.TrimPrefix(r.URL.Path, "/status/"))
		if err != nil || code < 200 || code > 599 {
			code = http.StatusBadRequest
		}
		w.WriteHeader(code)
		fmt.Fprintf(w, "status %d", code)
	})
	mux.HandleFunc("/slow", func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(3 * time.Second):
		case <-r.Context().Done():
		}
		fmt.Fprint(w, "slow")
	})
	mux.HandleFunc("/gzip", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		w.Header().Set("Vary", "Accept-Encoding")
		if strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
			w.Header().Set("Content-Encoding", "gzip")
			gz := gzip.NewWriter(w)
			_, _ = gz.Write(Body)
			_ = gz.Close()
			return
		}
		_, _ = w.Write(Body)
	})
	mux.HandleFunc("/early-hints", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Link", "</style.css>; rel=preload; as=style")
		w.WriteHeader(http.StatusEarlyHints)
		w.WriteHeader(http.StatusOK)
		fmt.Fprint(w, "hinted")
	})
	mux.HandleFunc("/echo", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Echo-User-Agent", r.UserAgent())
		w.Header().Set("X-Echo-Accept-Encoding", r.Header.Get("Accept-Encoding"))
		w.Header().Set("X-Echo-Authorization", r.Header.Get("Authorization"))
		w.Header().Set("X-Echo-Method", r.Method)
		w.Header().Set("X-Echo-Query", r.URL.RawQuery)
		fmt.Fprint(w, "echo")
	})
	var assetHits atomic.Int64
	mux.HandleFunc("/page", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		writeMaybeGzip(w, r, []byte(PageHTML))
	})
	mux.HandleFunc("/sub/page-base", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, `<html><head><base href="/static/"><link rel="stylesheet" href="b.css"></head><body><img src="logo.png"></body></html>`)
	})
	mux.HandleFunc("/no-assets", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, `<html><body><script src="https://cdn.example.org/lib.js"></script></body></html>`)
	})
	mux.HandleFunc("/assets/", func(w http.ResponseWriter, r *http.Request) {
		n := assetHits.Add(1)
		w.Header().Set("Content-Type", "text/css")
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		if n == 1 {
			w.Header().Set("X-Cache", "MISS")
		} else {
			w.Header().Set("X-Cache", "HIT")
		}
		fmt.Fprint(w, "body{}")
	})
	mux.HandleFunc("/secure-headers", func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'self'; script-src 'self' 'nonce-abc'; frame-ancestors 'none'")
		h.Set("Strict-Transport-Security", "max-age=63072000; includeSubDomains; preload")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "strict-origin-when-cross-origin")
		h.Set("Permissions-Policy", "camera=()")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Add("Set-Cookie", "sid=topsecret; Path=/; Secure; HttpOnly; SameSite=Lax")
		fmt.Fprint(w, "secure")
	})
	mux.HandleFunc("/weak-headers", func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'self'; script-src 'self' 'unsafe-inline' 'unsafe-eval' https:")
		h.Set("Strict-Transport-Security", "max-age=300")
		h.Set("X-Frame-Options", "ALLOW-FROM https://example.org")
		h.Set("X-Content-Type-Options", "yes")
		h.Set("Referrer-Policy", "unsafe-url")
		h.Set("Server", "Apache/2.4.1")
		h.Set("X-XSS-Protection", "1; mode=block")
		h.Add("Set-Cookie", "tracking=abc123; Path=/")
		fmt.Fprint(w, "weak")
	})
	mux.HandleFunc("/multi", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.Header().Set("Vary", "Accept-Encoding")
		ae := r.Header.Get("Accept-Encoding")
		switch {
		case strings.Contains(ae, "br"):
			// Bodies are never decoded by webdx, so placeholder bytes suffice.
			w.Header().Set("Content-Encoding", "br")
			_, _ = w.Write(bytes.Repeat([]byte{0x1b}, 200))
		case strings.Contains(ae, "gzip"):
			w.Header().Set("Content-Encoding", "gzip")
			gz := gzip.NewWriter(w)
			_, _ = gz.Write(Body)
			_ = gz.Close()
		default:
			_, _ = w.Write(Body)
		}
	})
	mux.HandleFunc("/novary", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/css")
		writeMaybeGzip(w, r, Body)
	})
	mux.HandleFunc("/always-gzip", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		w.Header().Set("Vary", "Accept-Encoding")
		w.Header().Set("Content-Encoding", "gzip")
		gz := gzip.NewWriter(w)
		_, _ = gz.Write(Body)
		_ = gz.Close()
	})
	mux.HandleFunc("/image.png", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(bytes.Repeat([]byte{0x89, 0x50}, 3000))
	})
	modTime := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	serve := func(etag string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if etag != "" {
				w.Header().Set("ETag", etag)
			}
			w.Header().Set("Content-Type", "text/plain")
			http.ServeContent(w, r, "", modTime, bytes.NewReader(Body))
		}
	}
	mux.HandleFunc("/conditional/strong", serve(`"v1"`))
	mux.HandleFunc("/conditional/weak", serve(`W/"v1"`))
	mux.HandleFunc("/conditional/lastmod-only", serve(""))
	mux.HandleFunc("/conditional/ignores", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", `"v1"`)
		w.Header().Set("Last-Modified", modTime.Format(http.TimeFormat))
		_, _ = w.Write(Body)
	})
	var changing atomic.Int64
	mux.HandleFunc("/conditional/changing", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", fmt.Sprintf(`"rev-%d"`, changing.Add(1)))
		_, _ = w.Write(Body)
	})
	mux.HandleFunc("/conditional/unquoted", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", "v1")
		w.Header().Set("Last-Modified", "not a date")
		_, _ = w.Write(Body)
	})
	mux.HandleFunc("/conditional/none", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(Body)
	})
	mux.HandleFunc("/uncompressed.js", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/javascript")
		_, _ = w.Write(Body)
	})
	return mux
}

// PageHTML is served by /page.
const PageHTML = `<!doctype html>
<html><head>
<link rel="stylesheet" href="/assets/app.3f9a1c2b.css">
<link rel="stylesheet" href="css/site.css">
<link rel="stylesheet" href="https://fonts.example.net/css?family=X">
<link rel="preload" href="/fonts/inter.woff2" as="font" crossorigin>
<link rel="preload" as="image" href="/img/hero.jpg" imagesrcset="/img/hero-1x.jpg 1x, /img/hero-2x.jpg 2x">
<link rel="modulepreload" href="/js/module.mjs">
<link rel="icon" href="/favicon.ico">
<link rel="preconnect" href="https://cdn.example.org">
<script src="/js/main.js?v=12"></script>
<script src="//cdn.example.org/lib.js"></script>
<script>inline()</script>
</head><body>
<img src="/img/a.png" srcset="/img/a-480.png 480w, /img/a-960.png 960w">
<img src="data:image/gif;base64,R0lGODlhAQABAAAAACw=">
<picture><source srcset="/img/b.avif" type="image/avif"><img src="/img/b.jpg"></picture>
<video poster="/img/poster.jpg"><source src="/media/clip.mp4" type="video/mp4"></video>
<script src="/js/main.js?v=12"></script>
<a href="/not-an-asset">link</a>
</body></html>`

func writeMaybeGzip(w http.ResponseWriter, r *http.Request, body []byte) {
	if strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
		w.Header().Set("Content-Encoding", "gzip")
		gz := gzip.NewWriter(w)
		_, _ = gz.Write(body)
		_ = gz.Close()
		return
	}
	_, _ = w.Write(body)
}

// Server starts a plain HTTP fixture server.
func Server(t testing.TB) *httptest.Server {
	t.Helper()
	s := httptest.NewServer(Handler())
	t.Cleanup(s.Close)
	return s
}

// TLSServer starts an HTTPS fixture server (HTTP/2 enabled) and writes its
// certificate to a PEM file usable with --ca-cert.
func TLSServer(t testing.TB) (srv *httptest.Server, caFile string) {
	t.Helper()
	s := httptest.NewUnstartedServer(Handler())
	s.EnableHTTP2 = true
	s.Config.ErrorLog = discardLog // expected handshake failures in tests
	s.StartTLS()
	t.Cleanup(s.Close)
	caFile = filepath.Join(t.TempDir(), "ca.pem")
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: s.Certificate().Raw})
	if err := os.WriteFile(caFile, pemBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	return s, caFile
}

// ClosedPort returns a loopback address with nothing listening on it.
func ClosedPort(t testing.TB) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	_ = l.Close()
	return addr
}
