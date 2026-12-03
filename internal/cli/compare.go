package cli

import (
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/spf13/cobra"

	"github.com/wazp/webdx/internal/exitcode"
	"github.com/wazp/webdx/internal/headerset"
	"github.com/wazp/webdx/internal/httpclient"
	"github.com/wazp/webdx/internal/output"
	"github.com/wazp/webdx/internal/target"
)

// Row categories for comparison.
const (
	diffSignificant = "significant" // differences usually worth explaining
	diffExpected    = "expected"    // often differs between environments without a problem
)

type compareRowJSON struct {
	Field    string `json:"field"`
	A        string `json:"a"`
	B        string `json:"b"`
	Same     bool   `json:"same"`
	Category string `json:"category"`
}

type compareSummary struct {
	SignificantDifferences int `json:"significant_differences"`
	OtherDifferences       int `json:"other_differences"`
}

type compareResult struct {
	meta
	A       responseJSON     `json:"a"`
	B       responseJSON     `json:"b"`
	Rows    []compareRowJSON `json:"rows"`
	Summary compareSummary   `json:"summary"`
}

type compareSide struct {
	chain *httpclient.Chain
	final *httpclient.Response
	first *httpclient.Response
}

func (a *app) compareCmd() *cobra.Command {
	var (
		n            netFlags
		follow       bool
		maxRedirects int
	)
	cmd := &cobra.Command{
		Use:   "compare <url-a> <url-b>",
		Short: "Compare two URLs, e.g. staging and production",
		Long: `Request two URLs and compare status, redirect destination, Content-Type,
Content-Encoding, caching and CDN headers, security headers, validators,
response size and timing side by side.

Rows are split into significant differences (status, redirects, content type,
encoding, caching and security policy) and differences that are often expected
between environments (ETag, Last-Modified, size, timing, CDN identifiers).
Neither is automatically a problem, so differences never change the exit code.

Redirect locations on each URL's own origin are compared as paths. Use --follow
to compare the final responses after redirects.`,
		Example: `  webdx compare https://staging.example.com https://example.com
  webdx compare https://staging.example.com/about https://example.com/about -L --json`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			ua, err := parseURL(args[0])
			if err != nil {
				return err
			}
			ub, err := parseURL(args[1])
			if err != nil {
				return err
			}
			if err := checkMaxRedirects(maxRedirects); err != nil {
				return err
			}
			c, err := a.client(&n)
			if err != nil {
				return err
			}
			defer c.Close()

			limit := 0
			if follow {
				limit = maxRedirects
			}
			fetch := func(u *url.URL) compareSide {
				ch := c.Follow(cmd.Context(), httpclient.Request{URL: u, Method: http.MethodGet, Body: httpclient.BodyCount}, limit)
				for _, h := range ch.Hops {
					a.verboseResponse(h.Response)
				}
				return compareSide{chain: ch, final: ch.Final().Response, first: ch.Hops[0].Response}
			}
			sa, sb := fetch(ua), fetch(ub)
			code := exitcode.Worst(responseCode(sa.final), responseCode(sb.final))
			rows := compareRows(sa, sb, follow, n.showSensitive)
			var sum compareSummary
			for _, r := range rows {
				if !r.Same {
					if r.Category == diffSignificant {
						sum.SignificantDifferences++
					} else {
						sum.OtherDifferences++
					}
				}
			}

			if a.p.Mode == output.JSON {
				res := compareResult{meta: a.meta("compare", &n), Rows: rows, Summary: sum,
					A: toResponseJSON(sa.final, nil, n.showSensitive), B: toResponseJSON(sb.final, nil, n.showSensitive)}
				if err := a.p.JSON(res); err != nil {
					return err
				}
				return exit(code)
			}
			a.reportTransport(sa.final)
			a.reportTransport(sb.final)
			a.printCompare(ua, ub, rows, sum)
			return exit(code)
		},
	}
	n.register(cmd)
	cmd.Flags().BoolVarP(&follow, "follow", "L", false, "follow redirects and compare the final responses")
	cmd.Flags().IntVar(&maxRedirects, "max-redirects", 10, "maximum redirects to follow with --follow")
	return cmd
}

func compareRows(a, b compareSide, follow, show bool) []compareRowJSON {
	var rows []compareRowJSON
	add := func(field, va, vb, cat string) {
		rows = append(rows, compareRowJSON{Field: field, A: va, B: vb, Same: va == vb, Category: cat})
	}
	status := func(r *httpclient.Response) string {
		if r.Err != nil {
			return "ERR " + string(r.Err.Kind)
		}
		return strconv.Itoa(r.Status)
	}
	add("Status", status(a.final), status(b.final), diffSignificant)

	location := func(s compareSide) string {
		h := s.chain.Final()
		if h.Next == nil {
			return ""
		}
		return target.Relative(h.URL, h.Next)
	}
	if location(a) != "" || location(b) != "" {
		add("Location", location(a), location(b), diffSignificant)
	}
	if follow {
		finalPath := func(s compareSide) string {
			return target.Relative(s.first.URL, s.final.URL) + " (" + plural(s.chain.Redirects(), "redirect") + ")"
		}
		add("Final URL", finalPath(a), finalPath(b), diffSignificant)
	}
	if a.final.Err != nil || b.final.Err != nil {
		return rows
	}
	ha, hb := a.final.Header, b.final.Header
	add("Protocol", protoName(a.final.Proto), protoName(b.final.Proto), diffExpected)

	header := func(name, cat string) {
		va, vb := headerset.JoinRedacted(ha, name, show), headerset.JoinRedacted(hb, name, show)
		if va == "" && vb == "" {
			return
		}
		add(displayName(name), va, vb, cat)
	}
	for _, name := range []string{"Content-Type", "Content-Encoding", "Cache-Control", "Vary", "Expires"} {
		header(name, diffSignificant)
	}
	cdnA, cdnB := headerset.DetectCDN(ha), headerset.DetectCDN(hb)
	if cdnA != "" || cdnB != "" {
		add("CDN", cdnA, cdnB, diffSignificant)
	}
	csA, csB := headerset.ReadCacheStatus(ha), headerset.ReadCacheStatus(hb)
	if csA.Header != "" || csB.Header != "" {
		add("Cache status", csA.Raw, csB.Raw, diffExpected)
	}
	for _, name := range []string{"CDN-Cache-Control", "Cloudflare-CDN-Cache-Control", "Surrogate-Control"} {
		header(name, diffSignificant)
	}
	for _, name := range SecurityHeaders {
		header(name, diffSignificant)
	}
	for _, name := range []string{"ETag", "Last-Modified", "Age", "Server", "Via"} {
		header(name, diffExpected)
	}
	size := func(r *httpclient.Response) string {
		if r.BodySize < 0 {
			return ""
		}
		return output.Bytes(r.BodySize)
	}
	add("Body size", size(a.final), size(b.final), diffExpected)
	ttfb := func(r *httpclient.Response) string {
		if r.Timing.Cumulative.StartTransfer == nil {
			return ""
		}
		return roundMs(*r.Timing.Cumulative.StartTransfer)
	}
	add("TTFB", ttfb(a.final), ttfb(b.final), diffExpected)
	add("Total time", roundMs(a.final.Timing.Total), roundMs(b.final.Timing.Total), diffExpected)
	return rows
}

func roundMs(d time.Duration) string {
	return strconv.FormatInt(d.Round(time.Millisecond).Milliseconds(), 10) + " ms"
}

func (a *app) printCompare(ua, ub *url.URL, rows []compareRowJSON, sum compareSummary) {
	if a.p.Mode == output.Plain {
		for _, r := range rows {
			state := "same"
			if !r.Same {
				state = "differs"
			}
			a.p.Printf("%s\t%s\t%s\t%s\t%s\n", r.Field, r.A, r.B, state, r.Category)
		}
		return
	}
	a.p.Printf("%s %s\n%s %s\n\n", a.p.Bold("A:"), target.Display(ua), a.p.Bold("B:"), target.Display(ub))
	cells := make([][]string, len(rows))
	for i, r := range rows {
		mark := ""
		if !r.Same {
			mark = "≠"
		}
		cells[i] = []string{r.Field, output.Or(r.A), output.Or(r.B), mark}
	}
	a.p.Render(output.Table{Header: []string{"Field", "A", "B", ""}, Rows: cells, MaxWidth: 45, Style: func(row, col int, s string) string {
		r := rows[row]
		if r.Same {
			if col == 0 {
				return a.p.Dim(s)
			}
			return s
		}
		if r.Category == diffSignificant {
			return a.p.Yellow(s)
		}
		if col == 0 || col == 3 {
			return a.p.Cyan(s)
		}
		return s
	}})
	a.p.Println()
	a.p.Printf("%s %d significant, %d often-expected differences.\n", a.p.Bold("Summary:"), sum.SignificantDifferences, sum.OtherDifferences)
	a.p.Println(a.p.Dim("ETag, Last-Modified, size and timing commonly differ between environments; that alone is not a problem."))
}
