// Package htmlassets extracts statically referenced resources from an HTML
// document using a real HTML parser. It does not execute JavaScript or parse
// CSS, so resources loaded dynamically or referenced from stylesheets (most
// web fonts, CSS background images) are not discovered.
package htmlassets

import (
	"io"
	"net/url"
	"path"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// Kind is an asset category.
type Kind string

const (
	CSS   Kind = "css"
	JS    Kind = "js"
	Image Kind = "image"
	Font  Kind = "font"
	Icon  Kind = "icon"
	Media Kind = "media"
	Other Kind = "other"
)

// Kinds lists every kind, in display order.
var Kinds = []Kind{CSS, JS, Image, Font, Icon, Media, Other}

// Asset is one discovered resource.
type Asset struct {
	URL    *url.URL
	Kind   Kind
	Source string // e.g. "link[rel=stylesheet]", "img[srcset]"
}

// Extract parses an HTML document and returns its directly referenced assets,
// resolved against pageURL (or <base href>), deduplicated in document order.
func Extract(r io.Reader, pageURL *url.URL) ([]Asset, error) {
	doc, err := html.Parse(r)
	if err != nil {
		return nil, err
	}
	base := findBase(doc, pageURL)

	var out []Asset
	seen := map[string]bool{}
	add := func(raw string, kind Kind, source string) {
		raw = strings.TrimSpace(raw)
		if raw == "" || strings.HasPrefix(raw, "#") {
			return
		}
		u, err := base.Parse(raw)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
			return // data:, blob:, javascript:, mailto: ...
		}
		u.Fragment, u.RawFragment = "", ""
		if seen[u.String()] {
			return
		}
		seen[u.String()] = true
		out = append(out, Asset{URL: u, Kind: refine(kind, u), Source: source})
	}

	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode {
			visit(n, add)
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
	return out, nil
}

func visit(n *html.Node, add func(string, Kind, string)) {
	switch n.DataAtom {
	case atom.Link:
		rels := strings.Fields(strings.ToLower(attr(n, "rel")))
		href := attr(n, "href")
		for _, rel := range rels {
			switch rel {
			case "stylesheet":
				add(href, CSS, "link[rel=stylesheet]")
			case "icon", "apple-touch-icon", "apple-touch-icon-precomposed", "mask-icon":
				add(href, Icon, "link[rel="+rel+"]")
			case "modulepreload":
				add(href, JS, "link[rel=modulepreload]")
			case "manifest":
				add(href, Other, "link[rel=manifest]")
			case "preload":
				kind := preloadKind(attr(n, "as"))
				add(href, kind, "link[rel=preload]")
				for _, c := range srcset(attr(n, "imagesrcset")) {
					add(c, Image, "link[rel=preload][imagesrcset]")
				}
			}
		}
	case atom.Script:
		add(attr(n, "src"), JS, "script[src]")
	case atom.Img:
		add(attr(n, "src"), Image, "img[src]")
		for _, c := range srcset(attr(n, "srcset")) {
			add(c, Image, "img[srcset]")
		}
	case atom.Source:
		parent := ""
		if n.Parent != nil {
			parent = n.Parent.Data
		}
		if parent == "video" || parent == "audio" {
			add(attr(n, "src"), Media, parent+">source[src]")
		}
		for _, c := range srcset(attr(n, "srcset")) {
			add(c, Image, "source[srcset]")
		}
	case atom.Video:
		add(attr(n, "poster"), Image, "video[poster]")
		add(attr(n, "src"), Media, "video[src]")
	case atom.Audio:
		add(attr(n, "src"), Media, "audio[src]")
	case atom.Input:
		if strings.EqualFold(attr(n, "type"), "image") {
			add(attr(n, "src"), Image, "input[type=image]")
		}
	}
}

func preloadKind(as string) Kind {
	switch strings.ToLower(strings.TrimSpace(as)) {
	case "style":
		return CSS
	case "script":
		return JS
	case "font":
		return Font
	case "image":
		return Image
	case "audio", "video", "track":
		return Media
	}
	return Other
}

// refine adjusts the kind using the file extension where the element is ambiguous.
func refine(k Kind, u *url.URL) Kind {
	if k != Other && k != Icon {
		return k
	}
	switch strings.ToLower(path.Ext(u.Path)) {
	case ".woff", ".woff2", ".ttf", ".otf", ".eot":
		return Font
	case ".css":
		return CSS
	case ".js", ".mjs":
		return JS
	}
	return k
}

// srcset returns the candidate URLs of a srcset attribute.
func srcset(s string) []string {
	var out []string
	for _, cand := range strings.Split(s, ",") {
		if f := strings.Fields(cand); len(f) > 0 {
			out = append(out, f[0])
		}
	}
	return out
}

func findBase(doc *html.Node, page *url.URL) *url.URL {
	var found *url.URL
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if found != nil {
			return
		}
		if n.Type == html.ElementNode && n.DataAtom == atom.Base {
			if href := strings.TrimSpace(attr(n, "href")); href != "" {
				if u, err := page.Parse(href); err == nil {
					found = u
					return
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
	if found != nil {
		return found
	}
	return page
}

func attr(n *html.Node, name string) string {
	for _, a := range n.Attr {
		if a.Namespace == "" && a.Key == name {
			return a.Val
		}
	}
	return ""
}
