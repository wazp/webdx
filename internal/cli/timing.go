package cli

import (
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/spf13/cobra"

	"github.com/wazp/webdx/internal/exitcode"
	"github.com/wazp/webdx/internal/httpclient"
	"github.com/wazp/webdx/internal/output"
	"github.com/wazp/webdx/internal/target"
)

const timingDisclaimer = "Network timing from this machine only; not a substitute for browser performance testing or Core Web Vitals."

type statsJSON struct {
	MinMs    float64 `json:"min_ms"`
	AvgMs    float64 `json:"avg_ms"`
	MedianMs float64 `json:"median_ms"`
	MaxMs    float64 `json:"max_ms"`
}

type timingRequestJSON struct {
	Index int `json:"index"`
	responseJSON
}

type timingResult struct {
	meta
	URL      string              `json:"url"`
	Requests []timingRequestJSON `json:"requests"`
	Total    *statsJSON          `json:"total,omitempty"`
	TTFB     *statsJSON          `json:"ttfb,omitempty"`
	Note     string              `json:"note"`
}

func (a *app) timingCmd() *cobra.Command {
	var (
		n        netFlags
		requests int
		interval time.Duration
	)
	cmd := &cobra.Command{
		Use:   "timing <url>",
		Short: "Show request timing: DNS, connect, TLS, TTFB and transfer",
		Long: `Measure request phases with Go's httptrace: DNS lookup, TCP connect, TLS
handshake, server wait (time to first byte) and content transfer.

Two views are shown. Phase durations are individual steps. Cumulative values
are offsets from the start of the request, like curl's time_namelookup,
time_connect, time_appconnect, time_starttransfer and time_total. A phase shown
as "-" did not happen: no DNS for IP addresses or --resolve, no TCP/TLS on a
reused connection, no TLS over plain HTTP.

Each request uses a fresh connection unless --reuse is given. The body is read
and discarded; sizes are the encoded bytes received. With several requests,
min/avg/median/max of total time and TTFB are reported.

` + timingDisclaimer,
		Example: `  webdx timing https://example.com
  webdx timing https://example.com --requests 5
  webdx timing https://example.com --requests 5 --reuse --json`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			u, err := parseURL(args[0])
			if err != nil {
				return err
			}
			if requests < 1 || requests > MaxRequests {
				return usageErr("--requests must be between 1 and %d", MaxRequests)
			}
			if interval < 0 || interval > time.Minute {
				return usageErr("--interval must be between 0s and 1m")
			}
			c, err := a.client(&n)
			if err != nil {
				return err
			}
			defer c.Close()

			var resps []*httpclient.Response
			code := exitcode.OK
			for i := 0; i < requests; i++ {
				if i > 0 && interval > 0 {
					select {
					case <-time.After(interval):
					case <-cmd.Context().Done():
					}
				}
				r := c.Do(cmd.Context(), httpclient.Request{URL: u, Body: httpclient.BodyCount})
				a.verboseResponse(r)
				resps = append(resps, r)
				code = exitcode.Worst(code, responseCode(r))
			}
			totals, ttfbs := collectTimes(resps)

			if a.p.Mode == output.JSON {
				res := timingResult{meta: a.meta("timing", &n), URL: target.Display(u), Note: timingDisclaimer,
					Total: stats(totals), TTFB: stats(ttfbs)}
				for i, r := range resps {
					rj := toResponseJSON(r, []string{}, n.showSensitive)
					rj.Headers = nil
					res.Requests = append(res.Requests, timingRequestJSON{Index: i + 1, responseJSON: rj})
				}
				if err := a.p.JSON(res); err != nil {
					return err
				}
				return exit(code)
			}
			for _, r := range resps {
				a.reportTransport(r)
			}
			if len(resps) == 1 {
				a.printTimingSingle(resps[0])
			} else {
				a.printTimingMulti(u.String(), resps, totals, ttfbs)
			}
			return exit(code)
		},
	}
	n.register(cmd)
	n.registerReuse(cmd)
	cmd.Flags().IntVarP(&requests, "requests", "n", 1, fmt.Sprintf("number of requests (1-%d)", MaxRequests))
	cmd.Flags().DurationVar(&interval, "interval", 0, "pause between requests (max 1m)")
	return cmd
}

func collectTimes(resps []*httpclient.Response) (totals, ttfbs []time.Duration) {
	for _, r := range resps {
		if r.Err != nil {
			continue
		}
		totals = append(totals, r.Timing.Total)
		if r.Timing.Cumulative.StartTransfer != nil {
			ttfbs = append(ttfbs, *r.Timing.Cumulative.StartTransfer)
		}
	}
	return totals, ttfbs
}

type durStats struct{ min, avg, median, max time.Duration }

func computeStats(ds []time.Duration) (durStats, bool) {
	if len(ds) == 0 {
		return durStats{}, false
	}
	s := slices.Clone(ds)
	slices.Sort(s)
	var sum time.Duration
	for _, d := range s {
		sum += d
	}
	med := s[len(s)/2]
	if len(s)%2 == 0 {
		med = (s[len(s)/2-1] + s[len(s)/2]) / 2
	}
	return durStats{min: s[0], avg: sum / time.Duration(len(s)), median: med, max: s[len(s)-1]}, true
}

func stats(ds []time.Duration) *statsJSON {
	st, ok := computeStats(ds)
	if !ok {
		return nil
	}
	return &statsJSON{MinMs: output.Ms(st.min), AvgMs: output.Ms(st.avg), MedianMs: output.Ms(st.median), MaxMs: output.Ms(st.max)}
}

func fmtDur(d *time.Duration) string {
	if d == nil {
		return output.Placeholder
	}
	return output.FormatMs(*d)
}

func (a *app) printTimingSingle(r *httpclient.Response) {
	t := r.Timing
	if a.p.Mode == output.Plain {
		rows := [][3]any{
			{"dns", t.DNS, t.Cumulative.NameLookup},
			{"connect", t.Connect, t.Cumulative.Connect},
			{"tls", t.TLS, t.Cumulative.AppConnect},
			{"wait", t.Wait, t.Cumulative.StartTransfer},
			{"transfer", t.Transfer, &t.Total},
		}
		for _, row := range rows {
			a.p.Printf("%s\t%s\t%s\n", row[0], plainMs(row[1].(*time.Duration)), plainMs(row[2].(*time.Duration)))
		}
		a.p.Printf("total\t\t%s\n", plainMs(&t.Total))
		if r.Err == nil {
			a.p.Printf("status\t%d\nprotocol\t%s\nbody_bytes\t%d\nreused\t%t\n", r.Status, protoName(r.Proto), r.BodySize, r.Reused)
		}
		return
	}
	a.p.Printf("%s %s\n", a.p.Bold("URL:"), target.Display(r.URL))
	if r.Err == nil {
		conn := "new connection"
		if r.Reused {
			conn = "reused connection"
		}
		a.p.Printf("%s %s  %s  %s  %s\n", a.p.Bold("Response:"), a.p.Status(strconv.Itoa(r.Status), r.Status),
			protoName(r.Proto), output.Bytes(r.BodySize)+" received", a.p.Dim(conn))
		if r.RemoteAddr != "" {
			a.p.Printf("%s %s\n", a.p.Bold("Remote:"), r.RemoteAddr)
		}
		if r.Proxy != "" {
			a.p.Printf("%s %s %s\n", a.p.Bold("Proxy:"), r.Proxy, a.p.Dim("(connect/TLS timings are to the proxy)"))
		}
	}
	a.p.Println()
	rows := [][]string{
		{"DNS lookup", fmtDur(t.DNS), fmtDur(t.Cumulative.NameLookup)},
		{"TCP connect", fmtDur(t.Connect), fmtDur(t.Cumulative.Connect)},
		{"TLS handshake", fmtDur(t.TLS), fmtDur(t.Cumulative.AppConnect)},
		{"Server wait (TTFB)", fmtDur(t.Wait), fmtDur(t.Cumulative.StartTransfer)},
		{"Content transfer", fmtDur(t.Transfer), fmtDur(&t.Total)},
		{"Total", "", output.FormatMs(t.Total)},
	}
	a.p.Render(output.Table{Header: []string{"Phase", "Duration", "Cumulative"}, Rows: rows, Style: func(row, col int, s string) string {
		if row == len(rows)-1 {
			return a.p.Bold(s)
		}
		return s
	}})
	a.p.Println()
	a.p.Println(a.p.Dim("Duration = individual phase. Cumulative = time since request start (curl time_* style); TTFB is cumulative."))
	a.p.Println(a.p.Dim(timingDisclaimer))
}

func plainMs(d *time.Duration) string {
	if d == nil {
		return ""
	}
	return strconv.FormatFloat(output.Ms(*d), 'f', 3, 64)
}

func (a *app) printTimingMulti(u string, resps []*httpclient.Response, totals, ttfbs []time.Duration) {
	rows := [][]string{}
	for i, r := range resps {
		t := r.Timing
		reused := "no"
		if r.Reused {
			reused = "yes"
		}
		if r.Err != nil {
			rows = append(rows, []string{strconv.Itoa(i + 1), statusLabelShort(r), "", "", "", "", "", "", ""})
			continue
		}
		if a.p.Mode == output.Plain {
			rows = append(rows, []string{strconv.Itoa(i + 1), strconv.Itoa(r.Status), plainMs(t.DNS), plainMs(t.Connect), plainMs(t.TLS),
				plainMs(t.Cumulative.StartTransfer), plainMs(t.Transfer), plainMs(&t.Total), reused})
			continue
		}
		rows = append(rows, []string{strconv.Itoa(i + 1), strconv.Itoa(r.Status), fmtDur(t.DNS), fmtDur(t.Connect), fmtDur(t.TLS),
			fmtDur(t.Cumulative.StartTransfer), fmtDur(t.Transfer), output.FormatMs(t.Total), reused})
	}
	if a.p.Mode == output.Plain {
		a.p.Render(output.Table{Rows: rows})
		for _, s := range []struct {
			name string
			ds   []time.Duration
		}{{"total", totals}, {"ttfb", ttfbs}} {
			if st, ok := computeStats(s.ds); ok {
				a.p.Printf("%s\t%s\t%s\t%s\t%s\n", s.name, plainMs(&st.min), plainMs(&st.avg), plainMs(&st.median), plainMs(&st.max))
			}
		}
		return
	}
	a.p.Printf("%s %s\n\n", a.p.Bold("URL:"), u)
	a.p.Render(output.Table{
		Header: []string{"#", "Status", "DNS", "Connect", "TLS", "TTFB", "Transfer", "Total", "Reused"},
		Rows:   rows,
		Style: func(row, col int, s string) string {
			if col == 1 {
				return a.p.Status(s, resps[row].Status)
			}
			return s
		},
	})
	a.p.Println()
	var srows [][]string
	if st, ok := computeStats(totals); ok {
		srows = append(srows, []string{"Total", output.FormatMs(st.min), output.FormatMs(st.avg), output.FormatMs(st.median), output.FormatMs(st.max)})
	}
	if st, ok := computeStats(ttfbs); ok {
		srows = append(srows, []string{"TTFB", output.FormatMs(st.min), output.FormatMs(st.avg), output.FormatMs(st.median), output.FormatMs(st.max)})
	}
	if len(srows) > 0 {
		a.p.Render(output.Table{Header: []string{"", "Min", "Avg", "Median", "Max"}, Rows: srows})
		a.p.Println()
	}
	a.p.Println(a.p.Dim("DNS, Connect, TLS and Transfer are individual phases; TTFB and Total are cumulative from request start."))
	a.p.Println(a.p.Dim(timingDisclaimer))
}
