package cli

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"

	"github.com/spf13/cobra"

	"github.com/wazp/webdx/internal/exitcode"
	"github.com/wazp/webdx/internal/httpclient"
	"github.com/wazp/webdx/internal/output"
	"github.com/wazp/webdx/internal/target"
)

const (
	maxCheckPaths     = 10000
	maxConcurrency    = 16
	defaultConcurrent = 4
)

// checkItem is one path to check, optionally with expectations.
type checkItem struct {
	Path           string
	ExpectStatus   int
	ExpectLocation string
}

type sideJSON struct {
	URL      string     `json:"url"`
	Status   *int       `json:"status"`
	Location string     `json:"location,omitempty"`
	Error    *errorJSON `json:"error"`
}

type checkRowJSON struct {
	Path             string    `json:"path"`
	Result           sideJSON  `json:"result"`
	Compare          *sideJSON `json:"compare,omitempty"`
	ExpectedStatus   *int      `json:"expected_status,omitempty"`
	ExpectedLocation string    `json:"expected_location,omitempty"`
	OK               *bool     `json:"ok,omitempty"`    // expectations met (only when set)
	Match            *bool     `json:"match,omitempty"` // compare mode: status and location match
}

type checkSummary struct {
	Total      int `json:"total"`
	Failed     int `json:"failed"`
	Mismatched int `json:"mismatched"`
	Errors     int `json:"errors"`
}

type checkResult struct {
	meta
	Base        string         `json:"base"`
	CompareBase string         `json:"compare_base,omitempty"`
	Results     []checkRowJSON `json:"results"`
	Summary     checkSummary   `json:"summary"`
}

type checkSide struct {
	resp     *httpclient.Response
	location *url.URL
}

type checkRow struct {
	item    checkItem
	a, b    *checkSide
	ok      *bool
	match   *bool
	relLocA string
	relLocB string
}

func (a *app) checkCmd() *cobra.Command {
	var (
		n           netFlags
		file        string
		compare     string
		concurrency int
		head        bool
	)
	cmd := &cobra.Command{
		Use:   "check <base-url> [path...]",
		Short: "Check status codes and redirects for many paths",
		Long: `Request each path against a base URL (without following redirects) and show
a compact table of status codes and redirect destinations.

Paths come from arguments and/or --file. Each line in the file is:

  <path> [expected-status] [expected-location]

Blank lines and lines starting with # are ignored. When expectations are given,
mismatches make the command exit with code 1. --compare checks the same paths
against a second base URL and shows both side by side; status or redirect
mismatches also exit with code 1. Same-origin redirect locations are compared
as paths, so staging and production redirects to their own hosts match.`,
		Example: `  webdx check https://example.com / /rss/ /sitemap.xml /robots.txt
  webdx check https://example.com --file paths.txt
  webdx check https://example.com --compare https://staging.example.com --file paths.txt`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			base, err := parseURL(args[0])
			if err != nil {
				return err
			}
			var cmpBase *url.URL
			if compare != "" {
				if cmpBase, err = parseURL(compare); err != nil {
					return err
				}
			}
			if concurrency < 1 || concurrency > maxConcurrency {
				return usageErr("--concurrency must be between 1 and %d", maxConcurrency)
			}
			var items []checkItem
			for _, p := range args[1:] {
				items = append(items, checkItem{Path: p})
			}
			if file != "" {
				fi, err := readPathsFile(file)
				if err != nil {
					return err
				}
				items = append(items, fi...)
			}
			if len(items) == 0 {
				return usageErr("no paths given (pass paths as arguments or use --file)")
			}
			if len(items) > maxCheckPaths {
				return usageErr("too many paths (%d); the limit is %d", len(items), maxCheckPaths)
			}
			c, err := a.client(&n)
			if err != nil {
				return err
			}
			defer c.Close()

			method := http.MethodGet
			if head {
				method = http.MethodHead
			}
			rows, err := runChecks(cmd.Context(), c, method, base, cmpBase, items, concurrency)
			if err != nil {
				return err
			}

			var sum checkSummary
			sum.Total = len(rows)
			code := exitcode.OK
			for _, r := range rows {
				for _, s := range []*checkSide{r.a, r.b} {
					if s != nil && s.resp.Err != nil {
						sum.Errors++
						code = exitcode.Worst(code, exitcode.Transport)
					}
				}
				if r.ok != nil && !*r.ok {
					sum.Failed++
					code = exitcode.Worst(code, exitcode.CheckFailed)
				}
				if r.match != nil && !*r.match {
					sum.Mismatched++
					code = exitcode.Worst(code, exitcode.CheckFailed)
				}
			}

			if a.p.Mode == output.JSON {
				res := checkResult{meta: a.meta("check", &n), Base: target.Display(base), Summary: sum}
				if cmpBase != nil {
					res.CompareBase = target.Display(cmpBase)
				}
				for _, r := range rows {
					res.Results = append(res.Results, r.toJSON())
				}
				if err := a.p.JSON(res); err != nil {
					return err
				}
				return exit(code)
			}
			a.printCheck(base, cmpBase, rows, sum)
			return exit(code)
		},
	}
	n.register(cmd)
	cmd.Flags().StringVarP(&file, "file", "f", "", "read paths (and optional expectations) from a file, - for stdin")
	cmd.Flags().StringVar(&compare, "compare", "", "second base URL to compare against")
	cmd.Flags().IntVar(&concurrency, "concurrency", defaultConcurrent, fmt.Sprintf("parallel requests (1-%d)", maxConcurrency))
	cmd.Flags().BoolVar(&head, "head", false, "send HEAD instead of GET")
	return cmd
}

func readPathsFile(name string) ([]checkItem, error) {
	var r io.Reader
	if name == "-" {
		r = os.Stdin
	} else {
		f, err := os.Open(name)
		if err != nil {
			return nil, usageErr("%v", err)
		}
		defer f.Close()
		r = f
	}
	return parsePaths(r, name)
}

func parsePaths(r io.Reader, name string) ([]checkItem, error) {
	var items []checkItem
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 1<<20)
	line := 0
	for sc.Scan() {
		line++
		text := strings.TrimSpace(strings.TrimPrefix(sc.Text(), "\uFEFF"))
		if text == "" || strings.HasPrefix(text, "#") {
			continue
		}
		fields := strings.Fields(text)
		if len(fields) > 3 {
			return nil, usageErr("%s:%d: too many fields (want: path [status] [location])", name, line)
		}
		it := checkItem{Path: fields[0]}
		if len(fields) >= 2 {
			st, err := strconv.Atoi(fields[1])
			if err != nil || st < 100 || st > 599 {
				return nil, usageErr("%s:%d: invalid expected status %q", name, line, fields[1])
			}
			it.ExpectStatus = st
		}
		if len(fields) == 3 {
			it.ExpectLocation = fields[2]
		}
		items = append(items, it)
	}
	if err := sc.Err(); err != nil {
		return nil, usageErr("%s: %v", name, err)
	}
	return items, nil
}

func runChecks(ctx context.Context, c *httpclient.Client, method string, base, cmpBase *url.URL, items []checkItem, concurrency int) ([]*checkRow, error) {
	rows := make([]*checkRow, len(items))
	for i, it := range items {
		rows[i] = &checkRow{item: it}
	}
	type job struct {
		row  *checkRow
		base *url.URL
		dst  **checkSide
	}
	var jobs []job
	for _, r := range rows {
		jobs = append(jobs, job{r, base, &r.a})
		if cmpBase != nil {
			jobs = append(jobs, job{r, cmpBase, &r.b})
		}
	}
	// Validate every path before sending anything.
	for _, j := range jobs {
		if _, err := target.JoinPath(j.base, j.row.item.Path); err != nil {
			return nil, usageErr("invalid path %q: %v", j.row.item.Path, err)
		}
	}
	ch := make(chan job)
	var wg sync.WaitGroup
	for w := 0; w < concurrency; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range ch {
				u, _ := target.JoinPath(j.base, j.row.item.Path)
				resp := c.Do(ctx, httpclient.Request{URL: u, Method: method})
				side := &checkSide{resp: resp}
				if resp.Err == nil && resp.Header.Get("Location") != "" {
					side.location, _ = target.Resolve(u, resp.Header.Get("Location"))
				}
				*j.dst = side
			}
		}()
	}
	for _, j := range jobs {
		ch <- j
	}
	close(ch)
	wg.Wait()

	for _, r := range rows {
		r.relLocA = relLocation(r.a)
		if r.b != nil {
			r.relLocB = relLocation(r.b)
			if r.a.resp.Err == nil && r.b.resp.Err == nil {
				m := r.a.resp.Status == r.b.resp.Status && r.relLocA == r.relLocB
				r.match = &m
			}
		}
		if r.item.ExpectStatus != 0 || r.item.ExpectLocation != "" {
			ok := expectationsMet(r.item, r.a)
			r.ok = &ok
		}
	}
	return rows, nil
}

func relLocation(s *checkSide) string {
	if s == nil || s.location == nil {
		return ""
	}
	return target.Relative(s.resp.URL, s.location)
}

func expectationsMet(it checkItem, s *checkSide) bool {
	if s.resp.Err != nil {
		return false
	}
	if it.ExpectStatus != 0 && s.resp.Status != it.ExpectStatus {
		return false
	}
	if it.ExpectLocation != "" {
		if s.location == nil {
			return false
		}
		want, err := target.Resolve(s.resp.URL, it.ExpectLocation)
		if err != nil || want.String() != s.location.String() {
			return false
		}
	}
	return true
}

func (r *checkRow) toJSON() checkRowJSON {
	side := func(s *checkSide) sideJSON {
		out := sideJSON{URL: target.Display(s.resp.URL), Error: toErrorJSON(s.resp.Err)}
		if s.resp.Err == nil {
			st := s.resp.Status
			out.Status = &st
			if s.location != nil {
				out.Location = target.Display(s.location)
			}
		}
		return out
	}
	out := checkRowJSON{Path: r.item.Path, Result: side(r.a), ExpectedLocation: r.item.ExpectLocation, OK: r.ok, Match: r.match}
	if r.b != nil {
		b := side(r.b)
		out.Compare = &b
	}
	if r.item.ExpectStatus != 0 {
		st := r.item.ExpectStatus
		out.ExpectedStatus = &st
	}
	return out
}

func (a *app) printCheck(base, cmpBase *url.URL, rows []*checkRow, sum checkSummary) {
	hasExpect := false
	for _, r := range rows {
		if r.ok != nil {
			hasExpect = true
		}
	}
	var header []string
	var cells [][]string
	for _, r := range rows {
		row := []string{r.item.Path, statusLabelShort(r.a.resp), r.relLocA}
		if cmpBase != nil {
			row = append(row, statusLabelShort(r.b.resp), r.relLocB, matchLabel(r.match))
		}
		if hasExpect {
			row = append(row, expectLabel(r.item), okLabel(r.ok))
		}
		cells = append(cells, row)
	}
	if a.p.Mode == output.Plain {
		a.p.Render(output.Table{Rows: cells})
		return
	}
	if cmpBase != nil {
		header = []string{"Path", "A", "Location A", "B", "Location B", "Match"}
		a.p.Printf("%s %s\n%s %s\n\n", a.p.Bold("A:"), target.Display(base), a.p.Bold("B:"), target.Display(cmpBase))
	} else {
		header = []string{"Path", "Status", "Location"}
		a.p.Printf("%s %s\n\n", a.p.Bold("Base:"), target.Display(base))
	}
	if hasExpect {
		header = append(header, "Expected", "Result")
	}
	for _, row := range cells {
		for i := range row {
			if row[i] == "" {
				row[i] = output.Placeholder
			}
		}
	}
	a.p.Render(output.Table{
		Header:   header,
		Rows:     cells,
		MaxWidth: 60,
		Style: func(ri, ci int, s string) string {
			r := rows[ri]
			switch {
			case ci == 1:
				return a.p.Status(s, r.a.resp.Status)
			case cmpBase != nil && ci == 3:
				return a.p.Status(s, r.b.resp.Status)
			case header[ci] == "Match" && r.match != nil && !*r.match:
				return a.p.Yellow(s)
			case header[ci] == "Result" && r.ok != nil:
				if *r.ok {
					return a.p.Green(s)
				}
				return a.p.Red(s)
			}
			return s
		},
	})
	for _, r := range rows {
		for _, s := range []*checkSide{r.a, r.b} {
			if s != nil {
				a.reportTransport(s.resp)
			}
		}
	}
	parts := []string{plural(sum.Total, "path")}
	if hasExpect {
		parts = append(parts, fmt.Sprintf("%d failed", sum.Failed))
	}
	if cmpBase != nil {
		parts = append(parts, fmt.Sprintf("%d mismatched", sum.Mismatched))
	}
	parts = append(parts, plural(sum.Errors, "error"))
	a.p.Printf("\n%s %s\n", a.p.Bold("Summary:"), strings.Join(parts, ", "))
}

func matchLabel(m *bool) string {
	switch {
	case m == nil:
		return "?"
	case *m:
		return "="
	}
	return "≠"
}

func okLabel(ok *bool) string {
	switch {
	case ok == nil:
		return ""
	case *ok:
		return "OK"
	}
	return "FAIL"
}

func expectLabel(it checkItem) string {
	var parts []string
	if it.ExpectStatus != 0 {
		parts = append(parts, strconv.Itoa(it.ExpectStatus))
	}
	if it.ExpectLocation != "" {
		parts = append(parts, "→ "+it.ExpectLocation)
	}
	return strings.Join(parts, " ")
}
