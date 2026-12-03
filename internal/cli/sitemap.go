package cli

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"sync"

	"github.com/spf13/cobra"

	"github.com/wazp/webdx/internal/exitcode"
	"github.com/wazp/webdx/internal/httpclient"
	"github.com/wazp/webdx/internal/output"
	"github.com/wazp/webdx/internal/sitemap"
	"github.com/wazp/webdx/internal/target"
)

const (
	maxSitemapBytes      int64 = 50 << 20 // protocol limit for an uncompressed sitemap
	defaultMaxSitemaps         = 50
	hardMaxSitemaps            = 500
	defaultURLCheckLimit       = 20
	hardURLCheckLimit          = 1000
	maxTrackedURLs             = 200000
)

// conventionalSitemaps are probed when discovering from a site root.
var conventionalSitemaps = []string{"/sitemap.xml", "/sitemap_index.xml"}

type sitemapFileJSON struct {
	URL          string     `json:"url"`
	Source       string     `json:"source"` // robots.txt, conventional, index, argument
	Parent       string     `json:"parent,omitempty"`
	Status       *int       `json:"status"`
	Available    bool       `json:"available"`
	Type         string     `json:"type,omitempty"`
	URLCount     int        `json:"url_count"`
	SitemapCount int        `json:"sitemap_count"`
	Gzipped      bool       `json:"gzipped,omitempty"`
	Truncated    bool       `json:"truncated,omitempty"`
	ParseError   string     `json:"parse_error,omitempty"`
	Error        *errorJSON `json:"error"`
}

type robotsJSON struct {
	URL      string     `json:"url"`
	Status   *int       `json:"status"`
	Sitemaps []string   `json:"sitemaps"`
	Error    *errorJSON `json:"error"`
}

type urlCheckJSON struct {
	URL      string     `json:"url"`
	Status   *int       `json:"status"`
	Location string     `json:"location,omitempty"`
	OK       bool       `json:"ok"`
	Error    *errorJSON `json:"error"`
}

type sitemapResult struct {
	meta
	URL        string            `json:"url"`
	Robots     *robotsJSON       `json:"robots"`
	Sitemaps   []sitemapFileJSON `json:"sitemaps"`
	Available  int               `json:"available_sitemaps"`
	UniqueURLs int               `json:"unique_urls"`
	URLChecks  []urlCheckJSON    `json:"url_checks"`
	Notes      []string          `json:"notes"`
}

func (a *app) sitemapCmd() *cobra.Command {
	var (
		n           netFlags
		checkURLs   bool
		limit       int
		maxSitemaps int
		concurrency int
	)
	cmd := &cobra.Command{
		Use:   "sitemap <url>",
		Short: "Discover and inspect XML sitemaps",
		Long: `Discover sitemaps from robots.txt Sitemap directives and the conventional
/sitemap.xml and /sitemap_index.xml locations, then fetch each one and report
availability, type (urlset or sitemapindex) and entry counts. Child sitemaps of
an index are fetched too, up to --max-sitemaps. Pass a sitemap URL instead of a
site root to inspect that file directly.

Plain-text sitemaps and gzipped .xml.gz files are supported. XML is parsed with
encoding/xml (namespace-agnostic, UTF-8 only); only <loc> and <lastmod> are read.

The site is never crawled. Listed URLs are requested only with --check-urls, and
then at most --limit of them (GET, redirects not followed); any non-200 result
exits with code 1. If no sitemap is available the command also exits with 1.`,
		Example: `  webdx sitemap https://example.com
  webdx sitemap https://example.com --check-urls --limit 20
  webdx sitemap https://example.com/sitemap-posts.xml --json`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			u, err := parseURL(args[0])
			if err != nil {
				return err
			}
			if limit < 1 || limit > hardURLCheckLimit {
				return usageErr("--limit must be between 1 and %d", hardURLCheckLimit)
			}
			if maxSitemaps < 1 || maxSitemaps > hardMaxSitemaps {
				return usageErr("--max-sitemaps must be between 1 and %d", hardMaxSitemaps)
			}
			if concurrency < 1 || concurrency > maxConcurrency {
				return usageErr("--concurrency must be between 1 and %d", maxConcurrency)
			}
			if cmd.Flags().Changed("limit") && !checkURLs {
				return usageErr("--limit only applies with --check-urls")
			}
			c, err := a.client(&n)
			if err != nil {
				return err
			}
			defer c.Close()

			res, urls, code := a.inspectSitemaps(cmd.Context(), c, u, maxSitemaps)
			res.meta = a.meta("sitemap", &n)
			if checkURLs && len(urls) > 0 {
				checks, ccode := checkSitemapURLs(cmd.Context(), c, urls, limit, concurrency)
				res.URLChecks = checks
				code = exitcode.Worst(code, ccode)
			}
			if a.p.Mode == output.JSON {
				if err := a.p.JSON(res); err != nil {
					return err
				}
				return exit(code)
			}
			a.printSitemap(res, checkURLs)
			return exit(code)
		},
	}
	n.register(cmd)
	cmd.Flags().BoolVar(&checkURLs, "check-urls", false, "request listed URLs (bounded by --limit) and report their status")
	cmd.Flags().IntVar(&limit, "limit", defaultURLCheckLimit, fmt.Sprintf("maximum URLs to check with --check-urls (1-%d)", hardURLCheckLimit))
	cmd.Flags().IntVar(&maxSitemaps, "max-sitemaps", defaultMaxSitemaps, fmt.Sprintf("maximum sitemap files to fetch (1-%d)", hardMaxSitemaps))
	cmd.Flags().IntVar(&concurrency, "concurrency", defaultConcurrent, fmt.Sprintf("parallel requests for --check-urls (1-%d)", maxConcurrency))
	return cmd
}

type sitemapCandidate struct {
	u      *url.URL
	source string
	parent string
	depth  int
}

// inspectSitemaps discovers and fetches sitemaps. It returns the result, the
// unique page URLs in discovery order (capped) and an exit code.
func (a *app) inspectSitemaps(ctx context.Context, c *httpclient.Client, u *url.URL, maxSitemaps int) (sitemapResult, []string, int) {
	res := sitemapResult{URL: target.Display(u), Sitemaps: []sitemapFileJSON{}, URLChecks: []urlCheckJSON{}, Notes: []string{}}
	code := exitcode.OK
	note := func(format string, args ...any) { res.Notes = append(res.Notes, fmt.Sprintf(format, args...)) }

	var queue []sitemapCandidate
	queued := map[string]bool{}
	enqueue := func(c sitemapCandidate) {
		if !queued[c.u.String()] {
			queued[c.u.String()] = true
			queue = append(queue, c)
		}
	}

	if u.Path != "/" || u.RawQuery != "" {
		enqueue(sitemapCandidate{u: u, source: "argument"})
	} else {
		robotsURL, _ := target.Resolve(u, "/robots.txt")
		rj := &robotsJSON{URL: target.Display(robotsURL), Sitemaps: []string{}}
		res.Robots = rj
		doc, rcode, err := fetchDocument(ctx, c, robotsURL, 5, 512<<10)
		switch {
		case err != nil && rcode == exitcode.Transport:
			rj.Error = transportErrorJSON(err)
			code = exitcode.Worst(code, rcode)
			if a.p.Mode != output.JSON {
				a.p.Errorf("%v", err)
			}
		case err != nil:
			note("robots.txt could not be read: %v", err)
		default:
			st := doc.Status
			rj.Status = &st
			if doc.Status == http.StatusOK {
				for _, s := range sitemap.RobotsSitemaps(doc.Body) {
					rj.Sitemaps = append(rj.Sitemaps, s)
					su, err := target.Resolve(doc.URL, s)
					if err != nil || (su.Scheme != "http" && su.Scheme != "https") {
						note("robots.txt Sitemap %q is not a valid http(s) URL", s)
						continue
					}
					enqueue(sitemapCandidate{u: su, source: "robots.txt"})
				}
				if len(rj.Sitemaps) == 0 {
					note("robots.txt has no Sitemap directive; search engines rely on manual submission or conventional locations.")
				}
			} else {
				note("robots.txt returned HTTP %d.", doc.Status)
			}
		}
		if code == exitcode.OK {
			for _, p := range conventionalSitemaps {
				cu, _ := target.Resolve(u, p)
				enqueue(sitemapCandidate{u: cu, source: "conventional"})
			}
		}
	}

	seenURLs := map[string]bool{}
	var urls []string
	crossOrigin, skipped := 0, 0
	for i := 0; i < len(queue); i++ {
		cand := queue[i]
		if len(res.Sitemaps) >= maxSitemaps {
			skipped = len(queue) - i
			break
		}
		f := sitemapFileJSON{URL: target.Display(cand.u), Source: cand.source, Parent: cand.parent}
		doc, fcode, err := fetchDocument(ctx, c, cand.u, 5, maxSitemapBytes)
		if err != nil {
			if fcode == exitcode.Transport {
				f.Error = transportErrorJSON(err)
				code = exitcode.Worst(code, exitcode.Transport)
				if a.p.Mode != output.JSON {
					a.p.Errorf("%v", err)
				}
			} else {
				f.ParseError = err.Error()
			}
			res.Sitemaps = append(res.Sitemaps, f)
			continue
		}
		st := doc.Status
		f.Status = &st
		if doc.Status != http.StatusOK {
			if cand.source != "conventional" {
				note("%s (%s) returned HTTP %d.", target.Display(cand.u), cand.source, doc.Status)
			}
			res.Sitemaps = append(res.Sitemaps, f)
			continue
		}
		body, gz, err := sitemap.Gunzip(doc.Body, maxSitemapBytes)
		f.Gzipped = gz
		if err != nil {
			f.ParseError = err.Error()
			res.Sitemaps = append(res.Sitemaps, f)
			continue
		}
		sm, err := sitemap.Parse(body)
		if err != nil && sm == nil {
			f.ParseError = err.Error()
			if errors.Is(err, sitemap.ErrNotSitemap) && isHTML(doc.ContentType) {
				f.ParseError = "returned an HTML page, not a sitemap"
			}
			res.Sitemaps = append(res.Sitemaps, f)
			continue
		}
		if err != nil {
			f.ParseError = err.Error()
		}
		f.Type = string(sm.Kind)
		f.Truncated = sm.Truncated || doc.Truncated
		switch sm.Kind {
		case sitemap.Unknown:
			f.ParseError = fmt.Sprintf("root element <%s> is not urlset or sitemapindex", sm.Root)
			if sm.Root == "html" {
				f.ParseError = "returned an HTML page, not a sitemap"
			}
		case sitemap.Index:
			f.Available = true
			f.SitemapCount = sm.Count
			for _, e := range sm.Entries {
				child, err := target.Resolve(doc.URL, e.Loc)
				if err != nil || (child.Scheme != "http" && child.Scheme != "https") {
					continue
				}
				if cand.depth >= 1 {
					note("Nested sitemap index in %s is not followed further.", target.Display(cand.u))
					break
				}
				enqueue(sitemapCandidate{u: child, source: "index", parent: target.Display(cand.u), depth: cand.depth + 1})
			}
		default:
			f.Available = true
			f.URLCount = sm.Count
			for _, e := range sm.Entries {
				pu, err := target.Resolve(doc.URL, e.Loc)
				if err != nil {
					continue
				}
				if !target.SameOrigin(doc.URL, pu) {
					crossOrigin++
				}
				s := pu.String()
				if !seenURLs[s] && len(seenURLs) < maxTrackedURLs {
					seenURLs[s] = true
					urls = append(urls, s)
				}
			}
		}
		if sm.Truncated {
			note("%s lists %d entries, above the protocol limit of %d.", target.Display(cand.u), sm.Count, sitemap.MaxEntries)
		}
		if doc.Truncated {
			note("%s exceeds 50 MiB uncompressed (protocol limit); only the first part was read.", target.Display(cand.u))
		}
		res.Sitemaps = append(res.Sitemaps, f)
	}
	for _, f := range res.Sitemaps {
		if f.Available {
			res.Available++
		}
	}
	res.UniqueURLs = len(seenURLs)
	if skipped > 0 {
		note("%d more sitemap files not fetched (--max-sitemaps %d).", skipped, maxSitemaps)
	}
	if crossOrigin > 0 {
		note("%d listed URLs are on a different origin than their sitemap; the sitemaps protocol only allows same-host URLs unless cross-submission is verified.", crossOrigin)
	}
	if len(seenURLs) >= maxTrackedURLs {
		note("Unique URL counting stopped at %d.", maxTrackedURLs)
	}
	if res.Robots != nil && len(res.Robots.Sitemaps) == 0 && res.Available > 0 {
		note("Sitemaps were found at conventional locations but are not referenced from robots.txt.")
	}
	if res.Available == 0 {
		note("No sitemap is available.")
		code = exitcode.Worst(code, exitcode.CheckFailed)
	}
	return res, urls, code
}

func checkSitemapURLs(ctx context.Context, c *httpclient.Client, urls []string, limit, concurrency int) ([]urlCheckJSON, int) {
	if len(urls) > limit {
		urls = urls[:limit]
	}
	out := make([]urlCheckJSON, len(urls))
	idx := make(chan int)
	var wg sync.WaitGroup
	for w := 0; w < concurrency; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range idx {
				u, _ := url.Parse(urls[i])
				r := c.Do(ctx, httpclient.Request{URL: u, Method: http.MethodGet})
				chk := urlCheckJSON{URL: target.Display(u), Error: toErrorJSON(r.Err)}
				if r.Err == nil {
					st := r.Status
					chk.Status = &st
					chk.OK = st == http.StatusOK
					if loc := r.Header.Get("Location"); loc != "" {
						if lu, err := target.Resolve(u, loc); err == nil {
							chk.Location = target.Relative(u, lu)
						}
					}
				}
				out[i] = chk
			}
		}()
	}
	for i := range urls {
		idx <- i
	}
	close(idx)
	wg.Wait()

	code := exitcode.OK
	for _, chk := range out {
		switch {
		case chk.Error != nil:
			code = exitcode.Worst(code, exitcode.Transport)
		case !chk.OK:
			code = exitcode.Worst(code, exitcode.CheckFailed)
		}
	}
	return out, code
}

func (a *app) printSitemap(res sitemapResult, checked bool) {
	if a.p.Mode == output.Plain {
		for _, f := range res.Sitemaps {
			a.p.Printf("sitemap\t%s\t%s\t%s\t%s\t%d\t%d\n", f.URL, f.Source, statusOr(f.Status, f.Error), f.Type, f.URLCount, f.SitemapCount)
		}
		for _, chk := range res.URLChecks {
			a.p.Printf("url\t%s\t%s\t%s\n", chk.URL, statusOr(chk.Status, chk.Error), chk.Location)
		}
		for _, n := range res.Notes {
			a.p.Println("note\t" + n)
		}
		return
	}
	base, _ := url.Parse(res.URL)
	a.p.Printf("%s %s\n", a.p.Bold("URL:"), res.URL)
	if r := res.Robots; r != nil {
		desc := statusOr(r.Status, r.Error)
		if r.Status != nil && *r.Status == http.StatusOK {
			desc += ", " + plural(len(r.Sitemaps), "Sitemap directive")
		}
		a.p.Printf("%s %s\n", a.p.Bold("robots.txt:"), desc)
	}
	a.p.Println()
	rows := [][]string{}
	for _, f := range res.Sitemaps {
		fu, _ := url.Parse(f.URL)
		name := f.URL
		if base != nil && fu != nil {
			name = target.Relative(base, fu)
		}
		entries := ""
		switch {
		case f.ParseError != "":
			entries = f.ParseError
		case f.Type == string(sitemap.Index):
			entries = plural(f.SitemapCount, "sitemap")
		case f.Available:
			entries = plural(f.URLCount, "URL")
		}
		if f.Gzipped {
			name += " (gz)"
		}
		rows = append(rows, []string{name, f.Source, statusOr(f.Status, f.Error), output.Or(f.Type), output.Or(entries)})
	}
	a.p.Render(output.Table{Header: []string{"Sitemap", "Source", "Status", "Type", "Entries"}, Rows: rows, MaxWidth: 60,
		Style: func(row, col int, s string) string {
			f := res.Sitemaps[row]
			switch {
			case col == 2 && f.Status != nil:
				return a.p.Status(s, *f.Status)
			case col == 4 && f.ParseError != "":
				return a.p.Yellow(s)
			}
			return s
		}})
	a.p.Println()
	a.p.Printf("%s %s available, %s.\n", a.p.Bold("Total:"), plural(res.Available, "sitemap"), plural(res.UniqueURLs, "unique URL"))
	for _, n := range res.Notes {
		a.p.Printf("%s %s\n", a.p.Dim("Note:"), n)
	}
	if !checked {
		return
	}
	a.p.Println()
	if len(res.URLChecks) == 0 {
		a.p.Println(a.p.Dim("No URLs to check."))
		return
	}
	crows := [][]string{}
	bad := 0
	for _, chk := range res.URLChecks {
		crows = append(crows, []string{chk.URL, statusOr(chk.Status, chk.Error), output.Or(chk.Location)})
		if !chk.OK {
			bad++
		}
	}
	a.p.Render(output.Table{Header: []string{"URL", "Status", "Location"}, Rows: crows, MaxWidth: 70, Style: func(row, col int, s string) string {
		if col == 1 && res.URLChecks[row].Status != nil {
			return a.p.Status(s, *res.URLChecks[row].Status)
		}
		return s
	}})
	a.p.Printf("\n%s %s checked (first %d of %d), %d not 200.\n", a.p.Bold("Checked:"), plural(len(res.URLChecks), "URL"), len(res.URLChecks), res.UniqueURLs, bad)
	if bad > 0 {
		a.p.Println(a.p.Dim("Sitemaps should list canonical URLs that return 200, not redirects or errors."))
	}
}

func statusOr(st *int, e *errorJSON) string {
	switch {
	case e != nil:
		return "ERR"
	case st == nil:
		return output.Placeholder
	}
	return strconv.Itoa(*st)
}

// transportErrorJSON extracts the classified transport error from err.
func transportErrorJSON(err error) *errorJSON {
	var te *httpclient.TransportError
	if errors.As(err, &te) {
		return &errorJSON{Kind: string(te.Kind), Message: te.Message}
	}
	return &errorJSON{Kind: string(httpclient.KindOther), Message: err.Error()}
}
