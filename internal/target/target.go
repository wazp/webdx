// Package target normalizes user-supplied URLs and host specifications.
package target

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// ErrEmpty is returned for empty input.
var ErrEmpty = errors.New("empty URL")

var schemeLike = regexp.MustCompile(`^([A-Za-z][A-Za-z0-9+.-]*):(?:[^0-9]|$)`)

// Normalize parses a user-supplied URL. Complete http and https URLs are
// accepted as-is; bare hostnames (optionally with a port or path) default to
// https. Other schemes are rejected. Query strings are preserved exactly and
// fragments are dropped, since they are never sent to the server.
func Normalize(raw string) (*url.URL, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, ErrEmpty
	}
	if strings.HasPrefix(s, "//") {
		s = "https:" + s
	} else if !strings.Contains(s, "://") {
		// Reject "mailto:x", "javascript:x" etc. instead of reading the scheme
		// as a hostname; "example.com:8443" (digit after the colon) is a port.
		if m := schemeLike.FindStringSubmatch(s); m != nil {
			return nil, fmt.Errorf("unsupported protocol %q (only http and https are supported)", strings.ToLower(m[1]))
		}
		s = "https://" + s
	}
	u, err := url.Parse(s)
	if err != nil {
		return nil, fmt.Errorf("invalid URL %q: %w", raw, unwrapURLError(err))
	}
	u.Scheme = strings.ToLower(u.Scheme)
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, fmt.Errorf("unsupported protocol %q (only http and https are supported)", u.Scheme)
	}
	if u.Hostname() == "" {
		return nil, fmt.Errorf("invalid URL %q: missing host", raw)
	}
	if p := u.Port(); p != "" {
		if n, err := strconv.Atoi(p); err != nil || n < 1 || n > 65535 {
			return nil, fmt.Errorf("invalid URL %q: bad port %q", raw, p)
		}
	}
	u.Host = strings.ToLower(u.Host)
	u.Fragment = ""
	u.RawFragment = ""
	if u.Path == "" && u.Opaque == "" {
		u.Path = "/"
	}
	return u, nil
}

// HostPort parses a certificate target such as "example.com",
// "example.com:8443" or "https://example.com/path" and returns the host
// (used for SNI) and port (default 443).
func HostPort(raw string) (host, port string, err error) {
	u, err := Normalize(raw)
	if err != nil {
		return "", "", err
	}
	host = u.Hostname()
	port = u.Port()
	if port == "" {
		if u.Scheme == "http" && strings.Contains(raw, "://") {
			return "", "", fmt.Errorf("%q uses http; certificates require https", raw)
		}
		port = "443"
	}
	return host, port, nil
}

// Resolve resolves ref (a Location header value, href, ...) against base.
func Resolve(base *url.URL, ref string) (*url.URL, error) {
	r, err := url.Parse(strings.TrimSpace(ref))
	if err != nil {
		return nil, unwrapURLError(err)
	}
	out := base.ResolveReference(r)
	out.Fragment = ""
	out.RawFragment = ""
	return out, nil
}

// JoinPath builds the URL for a path checked against base. Absolute paths
// replace the base path; full URLs are rebased onto base's origin.
func JoinPath(base *url.URL, p string) (*url.URL, error) {
	p = strings.TrimSpace(p)
	if p == "" {
		return nil, ErrEmpty
	}
	if strings.Contains(p, "://") || strings.HasPrefix(p, "//") {
		u, err := Normalize(p)
		if err != nil {
			return nil, err
		}
		p = PathQuery(u)
	} else if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return Resolve(base, p)
}

// PathQuery returns the escaped path plus query of u.
func PathQuery(u *url.URL) string {
	s := u.EscapedPath()
	if s == "" {
		s = "/"
	}
	if u.RawQuery != "" || u.ForceQuery {
		s += "?" + u.RawQuery
	}
	return s
}

// SameOrigin reports whether a and b share scheme, host and effective port.
func SameOrigin(a, b *url.URL) bool {
	return a.Scheme == b.Scheme && strings.EqualFold(a.Hostname(), b.Hostname()) && effPort(a) == effPort(b)
}

// Relative renders u as path+query when it shares an origin with base,
// otherwise as a full (credential-redacted) URL.
func Relative(base, u *url.URL) string {
	if SameOrigin(base, u) {
		return PathQuery(u)
	}
	return Display(u)
}

// Display returns u as a string with any password redacted.
func Display(u *url.URL) string {
	return u.Redacted()
}

func effPort(u *url.URL) string {
	if p := u.Port(); p != "" {
		return p
	}
	if u.Scheme == "http" {
		return "80"
	}
	return "443"
}

func unwrapURLError(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Err
	}
	return err
}
