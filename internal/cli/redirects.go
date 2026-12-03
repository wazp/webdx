package cli

import (
	"fmt"
	"net/http"
	"strconv"

	"github.com/spf13/cobra"

	"github.com/wazp/webdx/internal/exitcode"
	"github.com/wazp/webdx/internal/httpclient"
	"github.com/wazp/webdx/internal/output"
	"github.com/wazp/webdx/internal/target"
)

type hopJSON struct {
	responseJSON
	Location string `json:"location,omitempty"`
	Next     string `json:"next,omitempty"`
}

type redirectsResult struct {
	meta
	URL           string    `json:"url"`
	Hops          []hopJSON `json:"hops"`
	FinalURL      string    `json:"final_url"`
	FinalStatus   *int      `json:"final_status"`
	RedirectCount int       `json:"redirect_count"`
	Loop          bool      `json:"loop"`
	MaxExceeded   bool      `json:"max_redirects_exceeded"`
	Warnings      []string  `json:"warnings"`
}

func (a *app) redirectsCmd() *cobra.Command {
	var (
		n            netFlags
		maxRedirects int
	)
	cmd := &cobra.Command{
		Use:   "redirects <url>",
		Short: "Show every hop of a redirect chain",
		Long: `Follow redirects one request at a time and show every hop: status, Location
and the resolved next URL. Relative Location headers are resolved against the
hop's URL. Informational (1xx) responses are never treated as redirects.

Exits with code 1 when a redirect loop is detected or --max-redirects is reached.`,
		Example: `  webdx redirects http://example.com
  webdx redirects https://example.com/old-page --json`,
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

			chain := c.Follow(cmd.Context(), httpclient.Request{URL: u, Method: http.MethodGet}, maxRedirects)
			for _, h := range chain.Hops {
				a.verboseResponse(h.Response)
			}
			final := chain.Final()
			warnings := redirectWarnings(chain, maxRedirects)

			code := responseCode(final.Response)
			if chain.Loop || chain.Exceeded {
				code = exitcode.Worst(code, exitcode.CheckFailed)
			}

			if a.p.Mode == output.JSON {
				res := redirectsResult{
					meta: a.meta("redirects", &n), URL: target.Display(u),
					FinalURL: target.Display(final.URL), RedirectCount: chain.Redirects(),
					Loop: chain.Loop, MaxExceeded: chain.Exceeded, Warnings: warnings,
				}
				if res.Warnings == nil {
					res.Warnings = []string{}
				}
				if final.Err == nil {
					st := final.Status
					res.FinalStatus = &st
				}
				for _, h := range chain.Hops {
					hj := hopJSON{responseJSON: toResponseJSON(h.Response, []string{}, n.showSensitive), Location: h.Location}
					hj.Headers = nil
					if h.Next != nil {
						hj.Next = target.Display(h.Next)
					}
					res.Hops = append(res.Hops, hj)
				}
				if err := a.p.JSON(res); err != nil {
					return err
				}
				return exit(code)
			}
			a.reportTransport(final.Response)
			a.printRedirects(u.String(), chain, warnings)
			return exit(code)
		},
	}
	n.register(cmd)
	cmd.Flags().IntVar(&maxRedirects, "max-redirects", 10, fmt.Sprintf("maximum redirects to follow (0-%d)", httpclient.HardMaxRedirects))
	return cmd
}

func redirectWarnings(chain *httpclient.Chain, maxRedirects int) []string {
	var w []string
	for _, h := range chain.Hops {
		if h.Err != nil {
			continue
		}
		if httpclient.IsRedirect(h.Status) && h.Location == "" {
			w = append(w, fmt.Sprintf("%d response from %s has no Location header", h.Status, target.Display(h.URL)))
		}
		if h.LocationErr != nil {
			w = append(w, fmt.Sprintf("invalid Location %q from %s: %v", h.Location, target.Display(h.URL), h.LocationErr))
		}
		if h.Next != nil && h.URL.Scheme == "https" && h.Next.Scheme == "http" {
			w = append(w, fmt.Sprintf("redirect downgrades from HTTPS to HTTP: %s", target.Display(h.Next)))
		}
	}
	if chain.Loop {
		w = append(w, "redirect loop detected: "+target.Display(chain.Final().Next)+" was already visited")
	}
	if chain.Exceeded {
		w = append(w, fmt.Sprintf("stopped after %d redirects (--max-redirects)", maxRedirects))
	}
	return w
}

func (a *app) printRedirects(start string, chain *httpclient.Chain, warnings []string) {
	final := chain.Final()
	if a.p.Mode == output.Plain {
		for i, h := range chain.Hops {
			next := ""
			if h.Next != nil {
				next = target.Display(h.Next)
			}
			a.p.Printf("%d\t%s\t%s\t%s\n", i+1, statusLabelShort(h.Response), target.Display(h.URL), next)
		}
		for _, w := range warnings {
			a.p.Println("warning\t" + w)
		}
		return
	}
	a.p.Printf("%s %s\n\n", a.p.Bold("URL:"), start)
	width := len(strconv.Itoa(len(chain.Hops)))
	for i, h := range chain.Hops {
		num := fmt.Sprintf("%*d", width, i+1)
		st := fmt.Sprintf("%-7s", statusLabelShort(h.Response))
		a.p.Printf("%s  %s  %s", a.p.Dim(num), a.p.Status(st, h.Status), target.Display(h.URL))
		if h.Err == nil && h.Next == nil {
			a.p.Printf("  %s", a.p.Dim(protoName(h.Proto)))
		}
		a.p.Println()
		if h.Next != nil {
			pad := fmt.Sprintf("%*s  %7s  ", width, "", "")
			line := pad + a.p.Cyan("→ ") + target.Display(h.Next)
			if h.Location != target.Display(h.Next) {
				line += a.p.Dim(fmt.Sprintf("  (Location: %s)", h.Location))
			}
			a.p.Println(line)
		}
	}
	a.p.Println()
	for _, w := range warnings {
		a.p.Printf("%s %s\n", a.p.Yellow("Warning:"), w)
	}
	switch {
	case final.Err != nil:
		a.p.Printf("%s request failed at hop %d (%s).\n", a.p.Bold("Result:"), len(chain.Hops), final.Err.Kind)
	case chain.Loop || chain.Exceeded:
		a.p.Printf("%s redirect chain did not complete.\n", a.p.Bold("Result:"))
	default:
		a.p.Printf("%s %s to %s (%s).\n", a.p.Bold("Result:"), plural(chain.Redirects(), "redirect"),
			target.Display(final.URL), a.p.Status(strconv.Itoa(final.Status), final.Status))
	}
}
