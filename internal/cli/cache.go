package cli

import (
	"bytes"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/wazp/webdx/internal/exitcode"
	"github.com/wazp/webdx/internal/headerset"
	"github.com/wazp/webdx/internal/htmlassets"
	"github.com/wazp/webdx/internal/httpclient"
	"github.com/wazp/webdx/internal/output"
	"github.com/wazp/webdx/internal/target"
)

// MaxRequests bounds repeated-request commands.
const MaxRequests = 20

type cacheRequestJSON struct {
	Index int `json:"index"`
	responseJSON
	CacheStatus       string `json:"cache_status,omitempty"`
	CacheStatusHeader string `json:"cache_status_header,omitempty"`
}

type cacheResult struct {
	meta
	PageURL     string             `json:"page_url,omitempty"` // --asset: the page the asset was found on
	URL         string             `json:"url"`
	CDN         string             `json:"cdn,omitempty"`
	Requests    []cacheRequestJSON `json:"requests"`
	Differences []string           `json:"differences"`
	Conclusion  string             `json:"conclusion"`
	Notes       []string           `json:"notes"`
}

func (a *app) cacheCmd() *cobra.Command {
	var (
		n        netFlags
		requests int
		interval time.Duration
		asset    bool
	)
	cmd := &cobra.Command{
		Use:   "cache <url>",
		Short: "Investigate browser, origin and CDN caching behavior",
		Long: `Make consecutive GET requests to the same URL (two by default) and compare the
caching headers of each response. Bodies are read and discarded, never stored.
No cache-busting parameters are added, and each request uses a fresh connection
unless --reuse is given.

--asset fetches the given HTML page, picks a same-origin static asset
(preferring fingerprinted CSS and JS such as app.3f9a1c2b.css), prints its URL
and tests that instead. Useful for confirming that HTML stays fresh while
versioned assets are cached by the CDN.

Conclusions are drawn only from observed headers. If the CDN does not expose a
cache status header, the result says caching could not be determined.`,
		Example: `  webdx cache https://example.com/assets/main.css
  webdx cache https://example.com --requests 3 --interval 2s
  webdx cache https://example.com/image.webp --json
  webdx cache https://example.com --asset`,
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

			var page *url.URL
			if asset {
				doc, code, err := fetchDocument(cmd.Context(), c, u, 10, maxDocument)
				if err != nil {
					return &codeError{code: code, err: err}
				}
				a.warnDocument(doc, true)
				list, err := htmlassets.Extract(bytes.NewReader(doc.Body), doc.URL)
				if err != nil {
					return &codeError{code: exitcode.Internal, err: fmt.Errorf("parsing HTML: %w", err)}
				}
				picked := pickCacheAsset(doc.URL, list)
				if picked == nil {
					return &codeError{code: exitcode.CheckFailed, err: fmt.Errorf("no same-origin static asset found on %s", target.Display(doc.URL))}
				}
				page, u = doc.URL, picked
				switch a.p.Mode {
				case output.Human:
					a.p.Printf("%s %s\n%s %s\n", a.p.Bold("Page:"), target.Display(page), a.p.Bold("Asset:"), target.Display(u))
				case output.Plain:
					a.p.Println("asset\t" + target.Display(u))
				}
			}

			var resps []*httpclient.Response
			for i := 0; i < requests; i++ {
				if i > 0 && interval > 0 {
					select {
					case <-time.After(interval):
					case <-cmd.Context().Done():
						return exit(exitcode.Transport)
					}
				}
				r := c.Do(cmd.Context(), httpclient.Request{URL: u, Body: httpclient.BodyCount})
				a.verboseResponse(r)
				resps = append(resps, r)
			}
			an := analyzeCache(resps)

			code := exitcode.OK
			for _, r := range resps {
				code = exitcode.Worst(code, responseCode(r))
			}
			if a.p.Mode == output.JSON {
				res := cacheResult{meta: a.meta("cache", &n), URL: target.Display(u), CDN: an.cdn,
					Differences: an.differences, Conclusion: an.conclusion, Notes: an.notes}
				if page != nil {
					res.PageURL = target.Display(page)
				}
				if res.Differences == nil {
					res.Differences = []string{}
				}
				if res.Notes == nil {
					res.Notes = []string{}
				}
				for i, r := range resps {
					cs := headerset.ReadCacheStatus(r.Header)
					res.Requests = append(res.Requests, cacheRequestJSON{
						Index: i + 1, responseJSON: toResponseJSON(r, an.rows, n.showSensitive),
						CacheStatus: string(cs.State), CacheStatusHeader: cs.Header,
					})
				}
				if err := a.p.JSON(res); err != nil {
					return err
				}
				return exit(code)
			}
			for _, r := range resps {
				a.reportTransport(r)
			}
			a.printCache(u, page != nil, resps, an, n.showSensitive)
			return exit(code)
		},
	}
	n.register(cmd)
	n.registerReuse(cmd)
	cmd.Flags().IntVarP(&requests, "requests", "n", 2, fmt.Sprintf("number of requests (1-%d)", MaxRequests))
	cmd.Flags().DurationVar(&interval, "interval", 0, "pause between requests (max 1m)")
	cmd.Flags().BoolVar(&asset, "asset", false, "find a same-origin static asset on the HTML page and test that instead")
	return cmd
}

type cacheAnalysis struct {
	rows        []string // header names shown, in order
	differences []string // header names whose values differ between requests
	conclusion  string
	notes       []string
	cdn         string
}

// ignoredForDiff are headers expected to differ between requests.
var ignoredForDiff = map[string]bool{"Age": true, "Date": true, "Set-Cookie": true, "CF-Ray": true, "X-Amz-Cf-Id": true, "X-Served-By": true, "X-Timer": true}

func analyzeCache(resps []*httpclient.Response) cacheAnalysis {
	var an cacheAnalysis
	var ok []*httpclient.Response
	var headers []http.Header
	for _, r := range resps {
		if r.Err == nil {
			ok = append(ok, r)
			headers = append(headers, r.Header)
			if an.cdn == "" {
				an.cdn = headerset.DetectCDN(r.Header)
			}
		}
	}
	an.rows = headerset.Present(headerset.Cache, headers...)
	if len(ok) == 0 {
		an.conclusion = "No responses received; caching could not be assessed."
		return an
	}
	if len(ok) > 1 {
		if differ(ok, func(r *httpclient.Response) string { return strconv.Itoa(r.Status) }) {
			an.differences = append(an.differences, "Status")
		}
		for _, name := range an.rows {
			if ignoredForDiff[name] {
				continue
			}
			if differ(ok, func(r *httpclient.Response) string { return headerset.Join(r.Header, name) }) {
				an.differences = append(an.differences, name)
			}
		}
	}

	first, last := ok[0], ok[len(ok)-1]
	if httpclient.IsRedirect(first.Status) {
		an.notes = append(an.notes, fmt.Sprintf("The URL responds with %d; the redirect response itself was measured. Run against the final URL to test the target resource.", first.Status))
	}
	cc := strings.ToLower(headerset.Join(last.Header, "Cache-Control"))
	switch {
	case strings.Contains(cc, "no-store"):
		an.notes = append(an.notes, "Cache-Control: no-store forbids caching anywhere.")
	case strings.Contains(cc, "private"):
		an.notes = append(an.notes, "Cache-Control: private forbids shared (CDN) caches; browsers may still cache.")
	case strings.Contains(cc, "no-cache"):
		an.notes = append(an.notes, "Cache-Control: no-cache allows storing but requires revalidation before every reuse.")
	case cc == "":
		an.notes = append(an.notes, "No Cache-Control header; caches fall back to heuristics or CDN defaults.")
	}
	if len(last.Header.Values("Set-Cookie")) > 0 {
		an.notes = append(an.notes, "Response sets cookies; many CDNs do not cache such responses by default.")
	}
	if slices.Contains(an.differences, "ETag") {
		an.notes = append(an.notes, "ETag differs between requests: possibly different origin servers or regenerated content. Not necessarily a problem.")
	}

	var states []headerset.CacheState
	var src string
	for _, r := range ok {
		cs := headerset.ReadCacheStatus(r.Header)
		states = append(states, cs.State)
		if cs.Header != "" {
			src = cs.Header
		}
	}
	lastState := states[len(states)-1]
	all := func(s headerset.CacheState) bool {
		for _, x := range states {
			if x != s {
				return false
			}
		}
		return true
	}
	switch {
	case src == "":
		an.conclusion = ageConclusion(ok)
	case len(states) > 1 && states[0] != headerset.CacheHit && lastState == headerset.CacheHit:
		an.conclusion = fmt.Sprintf("CDN cache hit on subsequent request (%s: %s then %s).", src, upper(states[0]), upper(lastState))
	case all(headerset.CacheHit):
		an.conclusion = fmt.Sprintf("Served from CDN cache on every request (%s: HIT).", src)
	case lastState == headerset.CacheBypass || lastState == headerset.CacheDynamic:
		an.conclusion = fmt.Sprintf("CDN reports %s (%s): the response is not being cached under the current configuration.", upper(lastState), src)
	case all(headerset.CacheMiss) && len(states) > 1:
		an.conclusion = fmt.Sprintf("No cache hit observed: %s reported MISS on all %d requests.", src, len(states))
	case lastState == headerset.CacheUnknown:
		an.conclusion = fmt.Sprintf("Cache status header %s present but not recognized; caching behavior could not be conclusively determined.", src)
	default:
		an.conclusion = fmt.Sprintf("%s on the last request: %s.", src, upper(lastState))
	}
	if src == "" && an.cdn != "" {
		an.notes = append(an.notes, an.cdn+" detected but no cache status header is exposed.")
	}
	return an
}

func ageConclusion(ok []*httpclient.Response) string {
	maxAge := -1
	for _, r := range ok {
		if v, err := strconv.Atoi(strings.TrimSpace(r.Header.Get("Age"))); err == nil && v > maxAge {
			maxAge = v
		}
	}
	if maxAge > 0 {
		return fmt.Sprintf("No cache status header, but Age reached %ds: a shared cache likely served the response. Not conclusive.", maxAge)
	}
	return "The server does not expose a cache status header; caching behavior could not be conclusively determined."
}

func differ(rs []*httpclient.Response, f func(*httpclient.Response) string) bool {
	for _, r := range rs[1:] {
		if f(r) != f(rs[0]) {
			return true
		}
	}
	return false
}

func upper(s headerset.CacheState) string {
	if s == headerset.CacheUnknown {
		return "UNKNOWN"
	}
	return strings.ToUpper(string(s))
}

func (a *app) printCache(u *url.URL, headerShown bool, resps []*httpclient.Response, an cacheAnalysis, show bool) {
	header := []string{"Header"}
	for i := range resps {
		header = append(header, fmt.Sprintf("Request %d", i+1))
	}
	statusRow := []string{"Status"}
	for _, r := range resps {
		statusRow = append(statusRow, statusLabelShort(r))
	}
	rows := [][]string{statusRow}
	for _, name := range an.rows {
		row := []string{displayName(name)}
		for _, r := range resps {
			v := ""
			if r.Err == nil {
				v = headerset.JoinRedacted(r.Header, name, show)
			}
			if a.p.Mode == output.Plain {
				row = append(row, v)
			} else {
				row = append(row, output.Or(v))
			}
		}
		rows = append(rows, row)
	}

	if a.p.Mode == output.Plain {
		for _, r := range rows {
			mark := "same"
			if slices.Contains(an.differences, r[0]) {
				mark = "differs"
			}
			a.p.Println(strings.Join(append(r, mark), "\t"))
		}
		a.p.Println("conclusion\t" + an.conclusion)
		for _, n := range an.notes {
			a.p.Println("note\t" + n)
		}
		return
	}

	if !headerShown {
		a.p.Printf("%s %s\n", a.p.Bold("URL:"), target.Display(u))
	}
	if an.cdn != "" {
		a.p.Printf("%s %s\n", a.p.Bold("CDN:"), an.cdn)
	}
	a.p.Println()
	a.p.Render(output.Table{
		Header:   header,
		Rows:     rows,
		MaxWidth: 40,
		Style: func(row, col int, s string) string {
			name := rows[row][0]
			switch {
			case col == 0 && slices.Contains(an.differences, name):
				return a.p.Yellow(s)
			case col > 0 && row == 0:
				return a.p.Status(s, resps[col-1].Status)
			case col > 0 && isCacheStatusHeader(name):
				return a.cacheColor(s)
			}
			return s
		},
	})
	a.p.Println()
	a.p.Printf("%s %s\n", a.p.Bold("Result:"), an.conclusion)
	for _, n := range an.notes {
		a.p.Printf("%s %s\n", a.p.Dim("Note:"), n)
	}
	if len(an.differences) > 0 {
		a.p.Println(a.p.Dim("Highlighted headers changed between requests."))
	}
}

func statusLabelShort(r *httpclient.Response) string {
	if r.Err != nil {
		return "ERR " + string(r.Err.Kind)
	}
	return strconv.Itoa(r.Status)
}

func isCacheStatusHeader(name string) bool {
	switch name {
	case "CF-Cache-Status", "X-Vercel-Cache", "Cache-Status", "X-Cache", "X-Cache-Status", "X-Proxy-Cache", "Akamai-Cache-Status", "CDN-Cache":
		return true
	}
	return false
}

func (a *app) cacheColor(s string) string {
	h := http.Header{}
	h.Set("X-Cache", strings.TrimSpace(s))
	switch headerset.ReadCacheStatus(h).State {
	case headerset.CacheHit:
		return a.p.Green(s)
	case headerset.CacheMiss, headerset.CacheExpired:
		return a.p.Yellow(s)
	case headerset.CacheBypass, headerset.CacheDynamic:
		return a.p.Red(s)
	}
	return s
}

var fingerprintSegment = regexp.MustCompile(`^(?:[0-9a-f]{8,}|[A-Za-z0-9_]{8,})$`)

// pickCacheAsset chooses the best same-origin static asset for a cache test:
// fingerprinted CSS/JS first, then other CSS/JS, fonts, images and icons.
func pickCacheAsset(page *url.URL, list []htmlassets.Asset) *url.URL {
	var best *url.URL
	bestScore := 0
	for _, as := range list {
		if !target.SameOrigin(page, as.URL) {
			continue
		}
		score := 0
		switch as.Kind {
		case htmlassets.CSS:
			score = 30
		case htmlassets.JS:
			score = 25
		case htmlassets.Font:
			score = 20
		case htmlassets.Image, htmlassets.Icon:
			score = 10
		default:
			continue
		}
		if isFingerprinted(as.URL) {
			score += 100
		}
		if score > bestScore {
			best, bestScore = as.URL, score
		}
	}
	return best
}

// isFingerprinted reports whether a URL looks content-hashed or versioned.
func isFingerprinted(u *url.URL) bool {
	segs := strings.Split(u.Path, "/")
	name := segs[len(segs)-1]
	parts := strings.FieldsFunc(name, func(r rune) bool { return r == '.' || r == '-' || r == '_' })
	for _, p := range parts[:max(len(parts)-1, 0)] { // ignore the extension
		if fingerprintSegment.MatchString(p) && strings.ContainsAny(p, "0123456789") {
			return true
		}
	}
	q := u.Query()
	return q.Get("v") != "" || q.Get("ver") != "" || q.Get("version") != "" || q.Get("hash") != ""
}
