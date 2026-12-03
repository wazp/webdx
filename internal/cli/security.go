package cli

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/wazp/webdx/internal/headerset"
	"github.com/wazp/webdx/internal/httpclient"
	"github.com/wazp/webdx/internal/output"
	"github.com/wazp/webdx/internal/target"
)

const securityDisclaimer = "Passive header review, not a vulnerability scan. Missing headers are not necessarily vulnerabilities; appropriate policies depend on the application."

// Finding levels. There is deliberately no score.
const (
	levelOK      = "ok"      // present and unremarkable
	levelInfo    = "info"    // optional, or informational only
	levelMissing = "missing" // commonly recommended and absent
	levelReview  = "review"  // present but worth a second look
)

type securityFinding struct {
	Header string   `json:"header"`
	Level  string   `json:"level"`
	Value  []string `json:"value"`
	Notes  []string `json:"notes"`
}

type securityResult struct {
	meta
	URL          string            `json:"url"`
	FinalURL     string            `json:"final_url"`
	Status       *int              `json:"status"`
	Headers      []securityFinding `json:"headers"`
	Observations []securityFinding `json:"observations"`
	Note         string            `json:"note"`
	Error        *errorJSON        `json:"error"`
}

// SecurityHeaders are reviewed in this order.
var SecurityHeaders = []string{
	"Content-Security-Policy", "Content-Security-Policy-Report-Only", "Strict-Transport-Security",
	"X-Content-Type-Options", "X-Frame-Options", "Referrer-Policy", "Permissions-Policy",
	"Cross-Origin-Opener-Policy", "Cross-Origin-Embedder-Policy", "Cross-Origin-Resource-Policy",
}

func (a *app) securityCmd() *cobra.Command {
	var (
		n        netFlags
		noFollow bool
	)
	cmd := &cobra.Command{
		Use:   "security <url>",
		Short: "Review security-related response headers",
		Long: `Review security-related response headers: CSP (and Report-Only), HSTS,
X-Content-Type-Options, X-Frame-Options, Referrer-Policy, Permissions-Policy and
the Cross-Origin-*-Policy headers, plus a few related observations (cookie
flags, version disclosure, deprecated headers, risky CORS).

Each header is marked ok, info, missing or review with a short explanation.
There is no score. Redirects are followed and the final response is reviewed
unless --no-follow is given.

` + securityDisclaimer,
		Example: `  webdx security https://example.com
  webdx security https://example.com --json`,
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
			chain := c.Follow(cmd.Context(), httpclient.Request{URL: u, Method: http.MethodGet}, limit)
			for _, h := range chain.Hops {
				a.verboseResponse(h.Response)
			}
			final := chain.Final().Response
			code := responseCode(final)
			var headers, obs []securityFinding
			if final.Err == nil {
				headers = reviewSecurityHeaders(final, n.showSensitive)
				obs = securityObservations(final)
			}

			if a.p.Mode == output.JSON {
				res := securityResult{meta: a.meta("security", &n), URL: target.Display(u), FinalURL: target.Display(final.URL),
					Headers: headers, Observations: obs, Note: securityDisclaimer, Error: toErrorJSON(final.Err)}
				if res.Headers == nil {
					res.Headers = []securityFinding{}
				}
				if res.Observations == nil {
					res.Observations = []securityFinding{}
				}
				if final.Err == nil {
					st := final.Status
					res.Status = &st
				}
				if err := a.p.JSON(res); err != nil {
					return err
				}
				return exit(code)
			}
			a.reportTransport(final)
			if final.Err != nil {
				return exit(code)
			}
			a.printSecurity(final, chain.Redirects(), headers, obs)
			return exit(code)
		},
	}
	n.register(cmd)
	cmd.Flags().BoolVar(&noFollow, "no-follow", false, "review the given URL's response without following redirects")
	return cmd
}

func reviewSecurityHeaders(r *httpclient.Response, show bool) []securityFinding {
	h := r.Header
	https := r.URL.Scheme == "https"
	csp := parseCSP(headerset.Join(h, "Content-Security-Policy"))
	var out []securityFinding
	for _, name := range SecurityHeaders {
		f := securityFinding{Header: name, Value: headerset.Values(h, name, show), Notes: []string{}}
		if f.Value == nil {
			f.Value = []string{}
		}
		v := strings.TrimSpace(headerset.Join(h, name))
		lv := strings.ToLower(v)
		present := v != ""
		switch name {
		case "Content-Security-Policy":
			if !present {
				f.Level = levelMissing
				f.Notes = append(f.Notes, "No CSP. A policy limits where scripts and other resources can load from; whether one is practical depends on the site.")
				break
			}
			f.Level = levelOK
			f.Notes = append(f.Notes, cspNotes(csp)...)
			if len(f.Notes) > 0 {
				f.Level = levelReview
			}
		case "Content-Security-Policy-Report-Only":
			f.Level = levelInfo
			if present {
				f.Notes = append(f.Notes, "Report-only: violations are reported but nothing is blocked.")
			} else {
				f.Notes = append(f.Notes, "Not set (optional; useful for testing a policy before enforcing it).")
			}
		case "Strict-Transport-Security":
			switch {
			case !https && present:
				f.Level = levelInfo
				f.Notes = append(f.Notes, "Browsers ignore HSTS received over plain HTTP.")
			case !https:
				f.Level = levelInfo
				f.Notes = append(f.Notes, "Not applicable over plain HTTP.")
			case !present:
				f.Level = levelMissing
				f.Notes = append(f.Notes, "No HSTS: browsers may still try plain HTTP first on later visits.")
			default:
				f.Level = levelOK
				age, ok := hstsMaxAge(lv)
				switch {
				case !ok:
					f.Level = levelReview
					f.Notes = append(f.Notes, "No valid max-age directive; browsers ignore the header.")
				case age == 0:
					f.Level = levelReview
					f.Notes = append(f.Notes, "max-age=0 removes any existing HSTS policy.")
				case age < 15552000:
					f.Level = levelReview
					f.Notes = append(f.Notes, fmt.Sprintf("max-age is %d days; 6 months or more is typical once HTTPS is stable.", age/86400))
				}
				if strings.Contains(lv, "preload") && !strings.Contains(lv, "includesubdomains") {
					f.Level = levelReview
					f.Notes = append(f.Notes, "preload requires includeSubDomains to be accepted by the preload list.")
				}
			}
		case "X-Content-Type-Options":
			switch {
			case !present:
				f.Level = levelMissing
				f.Notes = append(f.Notes, "Without nosniff, browsers may guess content types (MIME sniffing).")
			case lv != "nosniff":
				f.Level = levelReview
				f.Notes = append(f.Notes, `The only valid value is "nosniff".`)
			default:
				f.Level = levelOK
			}
		case "X-Frame-Options":
			_, hasFA := csp["frame-ancestors"]
			switch {
			case !present && hasFA:
				f.Level = levelOK
				f.Notes = append(f.Notes, "Not set, but CSP frame-ancestors controls framing (it takes precedence in modern browsers).")
			case !present:
				f.Level = levelMissing
				f.Notes = append(f.Notes, "No framing control (X-Frame-Options or CSP frame-ancestors); the page can be embedded by any site.")
			case strings.HasPrefix(lv, "allow-from"):
				f.Level = levelReview
				f.Notes = append(f.Notes, "ALLOW-FROM is obsolete and ignored by modern browsers; use CSP frame-ancestors.")
			case lv == "deny" || lv == "sameorigin":
				f.Level = levelOK
			default:
				f.Level = levelReview
				f.Notes = append(f.Notes, "Unrecognized value; valid values are DENY and SAMEORIGIN.")
			}
		case "Referrer-Policy":
			last := lastToken(lv)
			switch {
			case !present:
				f.Level = levelInfo
				f.Notes = append(f.Notes, "Not set; browsers default to strict-origin-when-cross-origin.")
			case last == "unsafe-url":
				f.Level = levelReview
				f.Notes = append(f.Notes, "unsafe-url sends the full URL, including path and query, to every site.")
			case last == "no-referrer-when-downgrade":
				f.Level = levelReview
				f.Notes = append(f.Notes, "Sends full URLs to other HTTPS sites; stricter than needed is usually fine.")
			default:
				f.Level = levelOK
			}
		case "Permissions-Policy":
			f.Level = levelOK
			if !present {
				f.Level = levelInfo
				f.Notes = append(f.Notes, "Not set (optional; restricts browser features such as camera or geolocation).")
			}
		case "Cross-Origin-Opener-Policy":
			f.Level = levelOK
			if !present {
				f.Level = levelInfo
				f.Notes = append(f.Notes, "Not set (optional; isolates the browsing context, and with COEP enables cross-origin isolation).")
			}
		case "Cross-Origin-Embedder-Policy":
			f.Level = levelOK
			if !present {
				f.Level = levelInfo
				f.Notes = append(f.Notes, "Not set (optional; only needed for cross-origin isolation).")
			}
		case "Cross-Origin-Resource-Policy":
			f.Level = levelOK
			if !present {
				f.Level = levelInfo
				f.Notes = append(f.Notes, "Not set (optional; mostly relevant for assets and APIs).")
			}
		}
		out = append(out, f)
	}
	return out
}

func lastToken(v string) string {
	parts := strings.Split(v, ",")
	return strings.TrimSpace(parts[len(parts)-1])
}

func hstsMaxAge(v string) (int, bool) {
	for _, d := range strings.Split(v, ";") {
		k, val, ok := strings.Cut(strings.TrimSpace(d), "=")
		if ok && strings.TrimSpace(k) == "max-age" {
			n, err := strconv.Atoi(strings.Trim(strings.TrimSpace(val), `"`))
			return n, err == nil && n >= 0
		}
	}
	return 0, false
}

// parseCSP returns directive name -> source list (lowercased) of the first policy.
func parseCSP(v string) map[string][]string {
	out := map[string][]string{}
	for _, d := range strings.Split(v, ";") {
		f := strings.Fields(strings.ToLower(strings.TrimSpace(d)))
		if len(f) == 0 {
			continue
		}
		if _, dup := out[f[0]]; !dup {
			out[f[0]] = f[1:]
		}
	}
	return out
}

func cspNotes(csp map[string][]string) []string {
	var notes []string
	scripts, ok := csp["script-src"]
	src := "script-src"
	if !ok {
		scripts, ok = csp["default-src"]
		src = "default-src"
	}
	if !ok {
		notes = append(notes, "No script-src or default-src, so scripts are not restricted.")
	} else {
		has := func(t string) bool {
			for _, s := range scripts {
				if s == t {
					return true
				}
			}
			return false
		}
		hasNonceOrHash := false
		for _, s := range scripts {
			if strings.HasPrefix(s, "'nonce-") || strings.HasPrefix(s, "'sha256-") || strings.HasPrefix(s, "'sha384-") || strings.HasPrefix(s, "'sha512-") {
				hasNonceOrHash = true
			}
		}
		if has("'unsafe-inline'") && !hasNonceOrHash && !has("'strict-dynamic'") {
			notes = append(notes, src+" allows 'unsafe-inline', which removes most XSS protection.")
		}
		if has("'unsafe-eval'") {
			notes = append(notes, src+" allows 'unsafe-eval'.")
		}
		for _, s := range scripts {
			if s == "*" || s == "http:" || s == "https:" || s == "data:" {
				notes = append(notes, fmt.Sprintf("%s allows %s, which permits scripts from almost anywhere.", src, s))
				break
			}
		}
	}
	return notes
}

func securityObservations(r *httpclient.Response) []securityFinding {
	h := r.Header
	var out []securityFinding
	add := func(header, level, note string, value ...string) {
		if value == nil {
			value = []string{}
		}
		out = append(out, securityFinding{Header: header, Level: level, Value: value, Notes: []string{note}})
	}
	for _, name := range []string{"Server", "X-Powered-By", "X-AspNet-Version", "X-AspNetMvc-Version"} {
		v := h.Get(name)
		if v != "" && strings.ContainsAny(v, "0123456789") {
			add(name, levelInfo, "Discloses software version details.", v)
		}
	}
	if v := h.Get("X-XSS-Protection"); v != "" {
		add("X-XSS-Protection", levelInfo, "Deprecated; modern browsers ignore it. CSP is the replacement.", v)
	}
	if v := h.Get("Feature-Policy"); v != "" {
		add("Feature-Policy", levelInfo, "Superseded by Permissions-Policy.", v)
	}
	if h.Get("Access-Control-Allow-Origin") == "*" && strings.EqualFold(h.Get("Access-Control-Allow-Credentials"), "true") {
		add("Access-Control-Allow-Origin", levelReview, "Wildcard origin with credentials is rejected by browsers and suggests a misconfiguration.", "*")
	}
	for _, c := range h.Values("Set-Cookie") {
		parts := strings.Split(c, ";")
		name, _, _ := strings.Cut(parts[0], "=")
		attrs := map[string]bool{}
		for _, p := range parts[1:] {
			k, _, _ := strings.Cut(strings.TrimSpace(p), "=")
			attrs[strings.ToLower(strings.TrimSpace(k))] = true
		}
		var missing []string
		if r.URL.Scheme == "https" && !attrs["secure"] {
			missing = append(missing, "Secure")
		}
		if !attrs["httponly"] {
			missing = append(missing, "HttpOnly")
		}
		if !attrs["samesite"] {
			missing = append(missing, "SameSite")
		}
		if len(missing) > 0 {
			add("Set-Cookie", levelReview, fmt.Sprintf("Cookie %q lacks %s. HttpOnly may be intentional for cookies read by scripts.", strings.TrimSpace(name), strings.Join(missing, ", ")))
		}
	}
	return out
}

func (a *app) levelLabel(level string) string {
	switch level {
	case levelOK:
		return a.p.Green(level)
	case levelMissing:
		return a.p.Yellow(level)
	case levelReview:
		return a.p.Red(level)
	}
	return a.p.Dim(level)
}

func (a *app) printSecurity(r *httpclient.Response, redirects int, headers, obs []securityFinding) {
	if a.p.Mode == output.Plain {
		for _, f := range append(headers, obs...) {
			a.p.Printf("%s\t%s\t%s\t%s\n", f.Header, f.Level, strings.Join(f.Value, " | "), strings.Join(f.Notes, " "))
		}
		return
	}
	a.p.Printf("%s %s\n", a.p.Bold("URL:"), target.Display(r.URL))
	if redirects > 0 {
		a.p.Printf("%s\n", a.p.Dim("(after "+plural(redirects, "redirect")+")"))
	}
	a.p.Printf("%s %s\n\n", a.p.Bold("Status:"), a.p.Status(statusLabel(r), r.Status))
	rows := [][]string{}
	for _, f := range headers {
		rows = append(rows, []string{f.Header, f.Level, output.Or(strings.Join(f.Value, " | "))})
	}
	a.p.Render(output.Table{Header: []string{"Header", "Level", "Value"}, Rows: rows, MaxWidth: 60, Style: func(_, col int, s string) string {
		if col == 1 {
			return a.levelLabel(strings.TrimSpace(s)) + s[len(strings.TrimSpace(s)):]
		}
		return s
	}})
	// Explain missing and review findings, plus observations. Notes for
	// optional headers that are simply absent are shown with --verbose.
	var notes []securityFinding
	for _, f := range headers {
		if len(f.Notes) > 0 && (f.Level == levelMissing || f.Level == levelReview || a.p.Verbose || len(f.Value) > 0) {
			notes = append(notes, f)
		}
	}
	notes = append(notes, obs...)
	if len(notes) > 0 {
		a.p.Println()
		for _, f := range notes {
			for _, note := range f.Notes {
				a.p.Printf("%s %s %s\n", a.levelLabel(f.Level), a.p.Bold(f.Header+":"), note)
			}
		}
	}
	a.p.Println()
	a.p.Println(a.p.Dim(securityDisclaimer))
}
