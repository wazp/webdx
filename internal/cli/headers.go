package cli

import (
	"net/http"
	"strconv"

	"github.com/spf13/cobra"

	"github.com/wazp/webdx/internal/exitcode"
	"github.com/wazp/webdx/internal/headerset"
	"github.com/wazp/webdx/internal/httpclient"
	"github.com/wazp/webdx/internal/output"
	"github.com/wazp/webdx/internal/target"
)

type headersResult struct {
	meta
	Response  responseJSON   `json:"response"`
	Redirects []responseJSON `json:"redirects,omitempty"` // hops before the final response (--follow)
}

func (a *app) headersCmd() *cobra.Command {
	var (
		n            netFlags
		all, head    bool
		follow       bool
		maxRedirects int
	)
	cmd := &cobra.Command{
		Use:   "headers <url>",
		Short: "Show HTTP response headers",
		Long: `Show the response headers for a URL. By default only commonly useful headers
and any CDN headers are shown; --all shows every header (sorted by name; HTTP
does not preserve header order through Go's client).

Uses GET by default because HEAD can behave differently; --head sends HEAD.
Redirects are not followed unless --follow is given.`,
		Example: `  webdx headers https://example.com
  webdx headers example.com --all
  webdx headers https://example.com/old --follow --json`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			u, err := parseURL(args[0])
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

			req := httpclient.Request{URL: u, Method: http.MethodGet}
			if head {
				req.Method = http.MethodHead
			}
			var hops []httpclient.Hop
			code := exitcode.OK
			if follow {
				chain := c.Follow(cmd.Context(), req, maxRedirects)
				hops = chain.Hops
				if chain.Loop || chain.Exceeded {
					code = exitcode.CheckFailed
				}
			} else {
				hops = []httpclient.Hop{{Response: c.Do(cmd.Context(), req)}}
			}
			final := hops[len(hops)-1].Response
			for _, h := range hops {
				a.verboseResponse(h.Response)
			}
			code = exitcode.Worst(code, responseCode(final))

			var names []string
			if !all {
				names = append(append([]string{}, headerset.Common...), headerset.Present(headerset.CDN, final.Header)...)
				names = headerset.Present(names, final.Header)
			}

			switch a.p.Mode {
			case output.JSON:
				res := headersResult{meta: a.meta("headers", &n), Response: toResponseJSON(final, names, n.showSensitive)}
				for _, h := range hops[:len(hops)-1] {
					res.Redirects = append(res.Redirects, toResponseJSON(h.Response, []string{"Location"}, n.showSensitive))
				}
				if err := a.p.JSON(res); err != nil {
					return err
				}
			default:
				a.reportTransport(final)
				if final.Err == nil {
					a.printHeaders(final, hops, names, n.showSensitive)
				}
				if follow && code == exitcode.CheckFailed {
					a.p.Warnf("redirect chain did not complete (loop or --max-redirects reached); run 'webdx redirects' for details")
				}
			}
			return exit(code)
		},
	}
	n.register(cmd)
	cmd.Flags().BoolVar(&all, "all", false, "show all response headers")
	cmd.Flags().BoolVar(&head, "head", false, "send HEAD instead of GET")
	cmd.Flags().BoolVarP(&follow, "follow", "L", false, "follow redirects and show the final response")
	cmd.Flags().IntVar(&maxRedirects, "max-redirects", 10, "maximum redirects to follow with --follow")
	return cmd
}

func (a *app) printHeaders(r *httpclient.Response, hops []httpclient.Hop, names []string, show bool) {
	if names == nil {
		names = headerset.Names(r.Header)
	}
	if a.p.Mode == output.Plain {
		a.p.Printf("%s %d\n", protoName(r.Proto), r.Status)
		for _, name := range names {
			for _, v := range headerset.Values(r.Header, name, show) {
				a.p.Printf("%s: %s\n", displayName(name), v)
			}
		}
		return
	}

	a.p.Printf("%s %s\n", a.p.Bold("URL:"), target.Display(r.URL))
	if len(hops) > 1 {
		a.p.Printf("%s %s from %s\n", a.p.Dim("via"), plural(len(hops)-1, "redirect"), target.Display(hops[0].URL))
	}
	a.p.Printf("%s %s  %s\n", a.p.Bold("Status:"), a.p.Status(statusLabel(r), r.Status), a.p.Dim(protoName(r.Proto)))
	if cdn := headerset.DetectCDN(r.Header); cdn != "" {
		a.p.Printf("%s %s\n", a.p.Bold("CDN:"), cdn)
	}
	a.p.Println()
	rows := [][]string{}
	for _, name := range names {
		for _, v := range headerset.Values(r.Header, name, show) {
			rows = append(rows, []string{displayName(name), v})
		}
	}
	if len(rows) == 0 {
		a.p.Println(a.p.Dim("(no matching headers; use --all)"))
		return
	}
	a.p.Render(output.Table{Rows: rows, Style: func(_, col int, s string) string {
		if col == 0 {
			return a.p.Cyan(s)
		}
		return s
	}})
}

func checkMaxRedirects(n int) error {
	if n < 0 || n > httpclient.HardMaxRedirects {
		return usageErr("--max-redirects must be between 0 and %d", httpclient.HardMaxRedirects)
	}
	return nil
}

func plural(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return strconv.Itoa(n) + " " + word + "s"
}
