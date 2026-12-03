package httpclient

import (
	"context"
	"net/http"
	"net/url"

	"github.com/wazp/webdx/internal/target"
)

// HardMaxRedirects is the upper bound accepted for --max-redirects.
const HardMaxRedirects = 50

// IsRedirect reports whether status is a redirect that browsers follow.
func IsRedirect(status int) bool {
	switch status {
	case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther,
		http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
		return true
	}
	return false
}

// Hop is one response in a redirect chain.
type Hop struct {
	*Response
	Location    string   // raw Location header
	Next        *url.URL // Location resolved against the hop URL
	LocationErr error
}

// Chain is the outcome of following redirects.
type Chain struct {
	Hops     []Hop
	Loop     bool // a URL was visited twice
	Exceeded bool // stopped at the redirect limit
}

// Final returns the last hop.
func (c *Chain) Final() *Hop {
	if len(c.Hops) == 0 {
		return nil
	}
	return &c.Hops[len(c.Hops)-1]
}

// Redirects is the number of redirect responses in the chain.
func (c *Chain) Redirects() int {
	n := 0
	for _, h := range c.Hops {
		if h.Next != nil {
			n++
		}
	}
	return n
}

// Follow performs r and follows redirects one hop at a time, recording every
// response. 1xx responses are handled by net/http and never appear as hops.
func (c *Client) Follow(ctx context.Context, r Request, maxRedirects int) *Chain {
	chain := &Chain{}
	seen := map[string]bool{}
	cur := r
	for {
		seen[cur.URL.String()] = true
		resp := c.Do(ctx, cur)
		hop := Hop{Response: resp}
		if resp.Err == nil && IsRedirect(resp.Status) {
			hop.Location = resp.Header.Get("Location")
			if hop.Location != "" {
				next, err := target.Resolve(cur.URL, hop.Location)
				if err != nil {
					hop.LocationErr = err
				} else if next.Scheme != "http" && next.Scheme != "https" {
					hop.LocationErr = &url.Error{Op: "redirect", URL: next.Redacted(), Err: errUnsupportedScheme}
				} else {
					hop.Next = next
				}
			}
		}
		chain.Hops = append(chain.Hops, hop)
		if hop.Next == nil {
			return chain
		}
		if seen[hop.Next.String()] {
			chain.Loop = true
			return chain
		}
		if chain.Redirects()-1 >= maxRedirects { // redirects already followed
			chain.Exceeded = true
			return chain
		}
		next := cur
		next.URL = hop.Next
		if resp.Status == http.StatusSeeOther && cur.Method != http.MethodHead {
			next.Method = http.MethodGet
		}
		cur = next
	}
}

type constErr string

func (e constErr) Error() string { return string(e) }

const errUnsupportedScheme = constErr("unsupported redirect scheme")
