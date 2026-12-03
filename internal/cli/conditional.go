package cli

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/wazp/webdx/internal/exitcode"
	"github.com/wazp/webdx/internal/httpclient"
	"github.com/wazp/webdx/internal/output"
	"github.com/wazp/webdx/internal/target"
)

const conditionalExplanation = "A 200 is not automatically wrong: the resource may have changed, or the server may not support that validator. 304 responses save bandwidth, not necessarily server work."

// Conditional test outcomes.
const (
	condNotModified = "not_modified"
	condFull        = "full_response"
	condOther       = "other"
	condSkipped     = "skipped"
	condError       = "error"
)

type conditionalTestJSON struct {
	Header    string     `json:"header"`
	Value     string     `json:"value,omitempty"`
	Status    *int       `json:"status"`
	Result    string     `json:"result"`
	ETag      string     `json:"etag,omitempty"`
	BodyBytes *int64     `json:"body_bytes,omitempty"`
	Notes     []string   `json:"notes"`
	Error     *errorJSON `json:"error"`
}

type conditionalResult struct {
	meta
	URL           string                `json:"url"`
	FinalURL      string                `json:"final_url"`
	InitialStatus int                   `json:"initial_status"`
	ETag          string                `json:"etag,omitempty"`
	WeakETag      bool                  `json:"weak_etag"`
	LastModified  string                `json:"last_modified,omitempty"`
	CacheControl  string                `json:"cache_control,omitempty"`
	Tests         []conditionalTestJSON `json:"tests"`
	Notes         []string              `json:"notes"`
	Explanation   string                `json:"explanation"`
}

func (a *app) conditionalCmd() *cobra.Command {
	var (
		n        netFlags
		noFollow bool
	)
	cmd := &cobra.Command{
		Use:   "conditional <url>",
		Short: "Test If-None-Match and If-Modified-Since handling",
		Long: `Fetch a URL, read its ETag and Last-Modified validators, then send two separate
conditional GET requests: one with If-None-Match (the ETag exactly as received,
including any W/ weak prefix and quotes) and one with If-Modified-Since (the
Last-Modified value as received). Each result is reported as 304 Not Modified,
a full 200 response, or another status.

Redirects are followed for the initial request unless --no-follow is given, and
the conditional requests go to the final URL. All requests send the same Accept-Encoding so they
address the same cached variant.

` + conditionalExplanation,
		Example: `  webdx conditional https://example.com/
  webdx conditional https://example.com/assets/app.css --json`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			u, err := parseURL(args[0])
			if err != nil {
				return err
			}
			c, err := a.client(&n)
			if err != nil {
				return err
			}
			defer c.Close()

			limit := 10
			if noFollow {
				limit = 0
			}
			chain := c.Follow(cmd.Context(), httpclient.Request{URL: u, Body: httpclient.BodyCount}, limit)
			for _, h := range chain.Hops {
				a.verboseResponse(h.Response)
			}
			initial := chain.Final().Response
			if initial.Err != nil {
				if a.p.Mode == output.JSON {
					if err := a.p.JSON(struct {
						meta
						URL   string     `json:"url"`
						Error *errorJSON `json:"error"`
					}{a.meta("conditional", &n), target.Display(u), toErrorJSON(initial.Err)}); err != nil {
						return err
					}
					return exit(exitcode.Transport)
				}
				a.reportTransport(initial)
				return exit(exitcode.Transport)
			}
			res, code := runConditional(cmd.Context(), c, initial, a)
			res.meta = a.meta("conditional", &n)
			res.URL = target.Display(u)
			if chain.Loop || chain.Exceeded {
				res.Notes = append(res.Notes, "The redirect chain did not complete; results are for the last redirect response.")
			}
			if a.p.Mode == output.JSON {
				if err := a.p.JSON(res); err != nil {
					return err
				}
				return exit(code)
			}
			a.printConditional(res)
			return exit(code)
		},
	}
	n.register(cmd)
	cmd.Flags().BoolVar(&noFollow, "no-follow", false, "test the given URL without following redirects")
	return cmd
}

func runConditional(ctx context.Context, c *httpclient.Client, initial *httpclient.Response, a *app) (conditionalResult, int) {
	h := initial.Header
	res := conditionalResult{
		FinalURL:      target.Display(initial.URL),
		InitialStatus: initial.Status,
		ETag:          h.Get("ETag"),
		LastModified:  h.Get("Last-Modified"),
		CacheControl:  strings.Join(h.Values("Cache-Control"), ", "),
		Tests:         []conditionalTestJSON{},
		Notes:         []string{},
		Explanation:   conditionalExplanation,
	}
	res.WeakETag = strings.HasPrefix(res.ETag, "W/")
	note := func(format string, args ...any) { res.Notes = append(res.Notes, fmt.Sprintf(format, args...)) }

	if initial.Status < 200 || initial.Status > 299 {
		note("The initial response was HTTP %d; conditional results may not be meaningful.", initial.Status)
	}
	if res.ETag != "" {
		if !validETag(res.ETag) {
			note("The ETag is not a quoted string as RFC 9110 requires; some caches and clients ignore it.")
		}
		if res.WeakETag {
			note("Weak ETag (W/): If-None-Match uses weak comparison, so a 304 is still expected for an unchanged resource.")
		}
	}
	if res.LastModified != "" {
		if lm, err := http.ParseTime(res.LastModified); err != nil {
			note("Last-Modified %q is not a valid HTTP date.", res.LastModified)
		} else if lm.After(time.Now().Add(time.Minute)) {
			note("Last-Modified is in the future.")
		}
	}
	if res.ETag == "" && res.LastModified == "" {
		note("No ETag or Last-Modified: clients cannot revalidate and must download the full response again.")
	}

	code := exitcode.OK
	do := func(header, value string) conditionalTestJSON {
		t := conditionalTestJSON{Header: header, Value: value, Notes: []string{}}
		if value == "" {
			t.Result = condSkipped
			src := "ETag"
			if header == "If-Modified-Since" {
				src = "Last-Modified"
			}
			t.Notes = append(t.Notes, "Not tested: the response has no "+src+".")
			return t
		}
		hdr := http.Header{}
		hdr.Set(header, value)
		r := c.Do(ctx, httpclient.Request{URL: initial.URL, Header: hdr, Body: httpclient.BodyCount})
		a.verboseResponse(r)
		if r.Err != nil {
			t.Result, t.Error = condError, toErrorJSON(r.Err)
			code = exitcode.Worst(code, exitcode.Transport)
			a.reportTransport(r)
			return t
		}
		st, size := r.Status, r.BodySize
		t.Status, t.BodyBytes, t.ETag = &st, &size, r.Header.Get("ETag")
		changed := t.ETag != "" && res.ETag != "" && t.ETag != res.ETag
		switch {
		case st == http.StatusNotModified:
			t.Result = condNotModified
			if changed {
				t.Notes = append(t.Notes, "The 304 carries a different ETag than the initial response.")
			}
		case st >= 200 && st <= 299:
			t.Result = condFull
			switch {
			case changed:
				t.Notes = append(t.Notes, "The ETag changed between requests: the content changed, or servers behind a load balancer generate different ETags.")
			case header == "If-None-Match":
				t.Notes = append(t.Notes, "Full response although the ETag still matches: If-None-Match appears unsupported here (origin or CDN).")
			default:
				t.Notes = append(t.Notes, "Full response although Last-Modified is unchanged: If-Modified-Since appears unsupported here.")
			}
		default:
			t.Result = condOther
			t.Notes = append(t.Notes, fmt.Sprintf("Unexpected status %d for a conditional GET.", st))
		}
		return t
	}
	res.Tests = append(res.Tests, do("If-None-Match", res.ETag), do("If-Modified-Since", res.LastModified))
	return res, code
}

// validETag reports whether v is a (possibly weak) quoted entity tag.
func validETag(v string) bool {
	v = strings.TrimPrefix(v, "W/")
	return len(v) >= 2 && v[0] == '"' && v[len(v)-1] == '"' && !strings.Contains(v[1:len(v)-1], `"`)
}

func condLabel(r string) string {
	switch r {
	case condNotModified:
		return "304 Not Modified"
	case condFull:
		return "full response"
	case condSkipped:
		return "skipped"
	case condError:
		return "error"
	}
	return "other"
}

func (a *app) printConditional(res conditionalResult) {
	if a.p.Mode == output.Plain {
		a.p.Printf("initial\t%d\t%s\t%s\n", res.InitialStatus, res.ETag, res.LastModified)
		for _, t := range res.Tests {
			a.p.Printf("%s\t%s\t%s\t%s\n", t.Header, t.Value, statusOr(t.Status, t.Error), t.Result)
		}
		for _, n := range res.Notes {
			a.p.Println("note\t" + n)
		}
		return
	}
	a.p.Printf("%s %s\n", a.p.Bold("URL:"), res.FinalURL)
	if res.FinalURL != res.URL {
		a.p.Println(a.p.Dim("(redirected from " + res.URL + ")"))
	}
	a.p.Printf("%s %s  %s %s  %s %s\n\n", a.p.Bold("Initial:"), a.p.Status(strconv.Itoa(res.InitialStatus), res.InitialStatus),
		a.p.Bold("ETag:"), output.Or(res.ETag), a.p.Bold("Last-Modified:"), output.Or(res.LastModified))

	rows := [][]string{}
	for _, t := range res.Tests {
		rows = append(rows, []string{t.Header, output.Or(t.Value), statusOr(t.Status, t.Error), condLabel(t.Result)})
	}
	a.p.Render(output.Table{Header: []string{"Request", "Sent", "Status", "Result"}, Rows: rows, MaxWidth: 50, Style: func(row, col int, s string) string {
		t := res.Tests[row]
		switch {
		case col == 3 && t.Result == condNotModified:
			return a.p.Green(s)
		case col == 3 && (t.Result == condFull || t.Result == condOther):
			return a.p.Yellow(s)
		case col == 3:
			return a.p.Dim(s)
		}
		return s
	}})
	a.p.Println()
	for _, t := range res.Tests {
		for _, n := range t.Notes {
			a.p.Printf("%s %s\n", a.p.Bold(t.Header+":"), n)
		}
	}
	for _, n := range res.Notes {
		a.p.Printf("%s %s\n", a.p.Dim("Note:"), n)
	}
	a.p.Println()
	a.p.Println(a.p.Dim(conditionalExplanation))
}
