// Package sitemap parses XML sitemaps, sitemap indexes, plain-text sitemaps
// and robots.txt Sitemap directives. Parsing is namespace-agnostic and uses
// encoding/xml; nothing is fetched here.
package sitemap

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"strings"
)

// Kind is the type of a sitemap document.
type Kind string

const (
	URLSet  Kind = "urlset"
	Index   Kind = "sitemapindex"
	Text    Kind = "text"
	Unknown Kind = "unknown"
)

// MaxEntries is the protocol limit of entries per sitemap file. Parsing stops
// collecting beyond it and sets Document.Truncated.
const MaxEntries = 50000

// Entry is a <url> or <sitemap> entry.
type Entry struct {
	Loc     string `json:"loc"`
	LastMod string `json:"lastmod,omitempty"`
}

// Document is a parsed sitemap.
type Document struct {
	Kind      Kind
	Root      string  // root element name, for unknown documents
	Entries   []Entry // URLs for urlset/text, child sitemaps for an index
	Count     int     // entries seen, including any beyond MaxEntries
	Truncated bool
}

// ErrNotSitemap is returned when the content is neither XML nor a text sitemap.
var ErrNotSitemap = errors.New("not a sitemap")

// Gunzip transparently decompresses b when it starts with the gzip magic
// bytes (for .xml.gz files served without Content-Encoding), capped at limit.
func Gunzip(b []byte, limit int64) ([]byte, bool, error) {
	if len(b) < 2 || b[0] != 0x1f || b[1] != 0x8b {
		return b, false, nil
	}
	zr, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		return nil, true, fmt.Errorf("gzip: %w", err)
	}
	defer zr.Close()
	out, err := io.ReadAll(io.LimitReader(zr, limit))
	if err != nil {
		return nil, true, fmt.Errorf("gzip: %w", err)
	}
	return out, true, nil
}

// Parse detects and parses an XML or plain-text sitemap.
func Parse(b []byte) (*Document, error) {
	trimmed := bytes.TrimLeft(bytes.TrimPrefix(b, []byte("\xef\xbb\xbf")), " \t\r\n")
	if len(trimmed) == 0 {
		return nil, fmt.Errorf("%w: empty document", ErrNotSitemap)
	}
	if trimmed[0] == '<' {
		return parseXML(trimmed)
	}
	return parseText(trimmed)
}

func parseXML(b []byte) (*Document, error) {
	dec := xml.NewDecoder(bytes.NewReader(b))
	dec.CharsetReader = func(charset string, input io.Reader) (io.Reader, error) {
		switch strings.ToLower(charset) {
		case "utf-8", "utf8", "us-ascii", "ascii":
			return input, nil
		}
		return nil, fmt.Errorf("unsupported XML charset %q", charset)
	}
	doc := &Document{Kind: Unknown}
	var (
		depth   int
		inEntry bool
		field   string
		cur     Entry
		text    strings.Builder
	)
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			if doc.Root == "" {
				return nil, fmt.Errorf("%w: %v", ErrNotSitemap, err)
			}
			return doc, fmt.Errorf("XML parse error: %w", err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			name := t.Name.Local
			if depth == 1 {
				doc.Root = name
				switch name {
				case "urlset":
					doc.Kind = URLSet
				case "sitemapindex":
					doc.Kind = Index
				default:
					return doc, nil
				}
				continue
			}
			entryName := "url"
			if doc.Kind == Index {
				entryName = "sitemap"
			}
			switch {
			case depth == 2 && name == entryName:
				inEntry, cur = true, Entry{}
			case depth == 3 && inEntry && (name == "loc" || name == "lastmod"):
				field = name
				text.Reset()
			}
		case xml.CharData:
			if field != "" {
				text.Write(t)
			}
		case xml.EndElement:
			switch {
			case depth == 3 && field != "":
				v := strings.TrimSpace(text.String())
				if field == "loc" {
					cur.Loc = v
				} else {
					cur.LastMod = v
				}
				field = ""
			case depth == 2 && inEntry:
				inEntry = false
				if cur.Loc != "" {
					doc.add(cur)
				}
			}
			depth--
		}
	}
	return doc, nil
}

func parseText(b []byte) (*Document, error) {
	doc := &Document{Kind: Text}
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(make([]byte, 64*1024), 1<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		if !strings.HasPrefix(line, "http://") && !strings.HasPrefix(line, "https://") {
			return nil, fmt.Errorf("%w: line %q is not a URL", ErrNotSitemap, truncate(line, 60))
		}
		doc.add(Entry{Loc: line})
	}
	return doc, sc.Err()
}

func (d *Document) add(e Entry) {
	d.Count++
	if len(d.Entries) >= MaxEntries {
		d.Truncated = true
		return
	}
	d.Entries = append(d.Entries, e)
}

// RobotsSitemaps returns the Sitemap directive values from a robots.txt body,
// in order and deduplicated. Directive names are case-insensitive.
func RobotsSitemaps(b []byte) []string {
	var out []string
	seen := map[string]bool{}
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(make([]byte, 64*1024), 1<<20)
	for sc.Scan() {
		line := sc.Text()
		if i := strings.IndexByte(line, '#'); i >= 0 {
			line = line[:i]
		}
		k, v, ok := strings.Cut(line, ":")
		if !ok || !strings.EqualFold(strings.TrimSpace(k), "sitemap") {
			continue
		}
		v = strings.TrimSpace(v)
		if v != "" && !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	return out
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}
