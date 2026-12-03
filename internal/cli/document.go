package cli

import (
	"context"
	"fmt"
	"mime"
	"net/http"
	"net/url"

	"github.com/wazp/webdx/internal/exitcode"
	"github.com/wazp/webdx/internal/httpclient"
	"github.com/wazp/webdx/internal/target"
)

// maxDocument bounds how much of an HTML or XML document is read.
const maxDocument int64 = 10 << 20

// document is a fetched page, decoded and ready to parse.
type document struct {
	URL         *url.URL // final URL after redirects
	Status      int
	ContentType string // media type without parameters
	Body        []byte
	Truncated   bool
	Chain       *httpclient.Chain
}

// fetchDocument GETs u, following redirects, and decodes the body. It
// returns an exit code and a message on failure.
func fetchDocument(ctx context.Context, c *httpclient.Client, u *url.URL, maxRedirects int, limit int64) (*document, int, error) {
	chain := c.Follow(ctx, httpclient.Request{URL: u, Method: http.MethodGet, AcceptEncoding: "gzip", Body: httpclient.BodyKeep, MaxBody: limit}, maxRedirects)
	final := chain.Final()
	if final.Err != nil {
		return nil, exitcode.Transport, fmt.Errorf("%s: %s (%s)", target.Display(final.URL), final.Err.Message, final.Err.Kind)
	}
	if chain.Loop || chain.Exceeded {
		return nil, exitcode.CheckFailed, fmt.Errorf("redirect chain from %s did not complete (loop or limit)", target.Display(u))
	}
	doc := &document{URL: final.URL, Status: final.Status, Chain: chain, Truncated: final.BodyTruncated}
	doc.ContentType, _, _ = mime.ParseMediaType(final.Header.Get("Content-Type"))
	body, err := httpclient.DecodeBody(final.Response, limit)
	if err != nil {
		return nil, exitcode.CheckFailed, err
	}
	doc.Body = body
	return doc, exitcode.OK, nil
}

func isHTML(ct string) bool {
	return ct == "" || ct == "text/html" || ct == "application/xhtml+xml"
}

// warnDocument reports non-2xx statuses, unexpected content types and truncation on stderr.
func (a *app) warnDocument(d *document, wantHTML bool) {
	if d.Status < 200 || d.Status > 299 {
		a.p.Warnf("%s returned HTTP %d; results come from that response", target.Display(d.URL), d.Status)
	}
	if wantHTML && !isHTML(d.ContentType) {
		a.p.Warnf("Content-Type is %q, not HTML", d.ContentType)
	}
	if d.Truncated {
		a.p.Warnf("document larger than %d MiB; only the first part was parsed", maxDocument>>20)
	}
}
