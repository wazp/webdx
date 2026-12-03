// Package cli implements the webdx command tree.
package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/wazp/webdx/internal/exitcode"
	"github.com/wazp/webdx/internal/httpclient"
	"github.com/wazp/webdx/internal/output"
	"github.com/wazp/webdx/internal/target"
	"github.com/wazp/webdx/internal/version"
)

// SchemaVersion is the version of the JSON output schema. Bump it on any
// breaking change to a command's JSON structure.
const SchemaVersion = 1

// clientHook lets tests adjust client options (e.g. a failing resolver).
var clientHook func(*httpclient.Options)

// codeError carries an exit code out of a command. A nil err means the
// command already reported everything it needed to.
type codeError struct {
	code int
	err  error
}

func (e *codeError) Error() string {
	if e.err == nil {
		return fmt.Sprintf("exit %d", e.code)
	}
	return e.err.Error()
}

func exit(code int) error {
	if code == exitcode.OK {
		return nil
	}
	return &codeError{code: code}
}

func usageErr(format string, a ...any) error {
	return &codeError{code: exitcode.Usage, err: fmt.Errorf(format, a...)}
}

type app struct {
	out, errw io.Writer
	jsonOut   bool
	plain     bool
	noColor   bool
	verbose   bool
	p         *output.Printer
}

// Execute runs webdx with args and returns the process exit code.
func Execute(args []string, stdout, stderr io.Writer) int {
	a := &app{out: stdout, errw: stderr}
	root := a.root()
	root.SetArgs(args)
	root.SetOut(stdout)
	root.SetErr(stderr)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	err := root.ExecuteContext(ctx)
	if err == nil {
		return exitcode.OK
	}
	var ce *codeError
	if errors.As(err, &ce) {
		if ce.err != nil {
			fmt.Fprintf(stderr, "error: %v\n", ce.err)
			if ce.code == exitcode.Usage {
				fmt.Fprintln(stderr, "Run 'webdx --help' for usage.")
			}
		}
		return ce.code
	}
	// Anything else comes from cobra's argument or flag parsing.
	fmt.Fprintf(stderr, "error: %v\nRun 'webdx --help' for usage.\n", err)
	return exitcode.Usage
}

func (a *app) root() *cobra.Command {
	root := &cobra.Command{
		Use:   "webdx",
		Short: "Read-only web diagnostics: headers, caching, redirects and more",
		Long: `webdx inspects websites from the command line: response headers, CDN caching,
redirects, multi-path checks, environment comparison, assets, timing, security
headers, compression, sitemaps, conditional requests and TLS certificates.
Every request is read-only.

Output: human-readable by default, --plain for tab-separated text, --json for
a stable JSON document. Colors are disabled when piped or when NO_COLOR is set.

Exit codes: 0 completed (any HTTP status), 1 a check failed, 2 usage error,
3 transport failure (DNS, connect, TLS, timeout), 4 internal error.`,
		Version:       version.String(),
		SilenceErrors: true,
		SilenceUsage:  true,
		PersistentPreRunE: func(cmd *cobra.Command, _ []string) error {
			return a.setup()
		},
	}
	root.SetVersionTemplate("webdx {{.Version}}\n")
	pf := root.PersistentFlags()
	pf.BoolVar(&a.jsonOut, "json", false, "write machine-readable JSON to stdout")
	pf.BoolVar(&a.plain, "plain", false, "write plain, tab-separated output without colors or decoration")
	pf.BoolVar(&a.noColor, "no-color", false, "disable ANSI colors (also honors NO_COLOR)")
	pf.BoolVarP(&a.verbose, "verbose", "v", false, "print request details and diagnostics to stderr")

	root.AddCommand(
		a.versionCmd(),
		a.headersCmd(),
		a.cacheCmd(),
		a.redirectsCmd(),
		a.checkCmd(),
		a.assetsCmd(),
		a.compareCmd(),
		a.timingCmd(),
		a.securityCmd(),
		a.compressionCmd(),
		a.sitemapCmd(),
		a.conditionalCmd(),
		a.certCmd(),
	)
	return root
}

func (a *app) setup() error {
	if a.jsonOut && a.plain {
		return usageErr("--json and --plain cannot be combined")
	}
	mode := output.Human
	switch {
	case a.jsonOut:
		mode = output.JSON
	case a.plain:
		mode = output.Plain
	}
	a.p = &output.Printer{
		Out:     a.out,
		Err:     a.errw,
		Mode:    mode,
		Color:   mode == output.Human && !a.noColor && output.ColorSupported(a.out),
		Verbose: a.verbose,
	}
	return nil
}

func (a *app) versionCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print version information",
		Args:  cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			if a.p.Mode == output.JSON {
				return a.p.JSON(struct {
					Tool    string `json:"tool"`
					Version string `json:"version"`
					Commit  string `json:"commit,omitempty"`
					Date    string `json:"date,omitempty"`
				}{"webdx", version.String(), version.Commit, version.Date})
			}
			a.p.Println("webdx " + version.String())
			return nil
		},
	}
}

// meta is embedded in every JSON result.
type meta struct {
	SchemaVersion int    `json:"schema_version"`
	Tool          string `json:"tool"`
	Version       string `json:"version"`
	Command       string `json:"command"`
	Insecure      bool   `json:"insecure"`
}

func (a *app) meta(cmd string, n *netFlags) meta {
	return meta{SchemaVersion: SchemaVersion, Tool: "webdx", Version: version.String(), Command: cmd, Insecure: n != nil && n.insecure}
}

// netFlags are the network options shared by HTTP commands.
type netFlags struct {
	timeout        time.Duration
	connectTimeout time.Duration
	insecure       bool
	caCert         string
	headers        []string
	userAgent      string
	resolve        []string
	noProxy        bool
	http1          bool
	showSensitive  bool
	reuse          bool
}

func (n *netFlags) register(cmd *cobra.Command) {
	f := cmd.Flags()
	f.DurationVar(&n.timeout, "timeout", 30*time.Second, "maximum time per request, including the body")
	f.DurationVar(&n.connectTimeout, "connect-timeout", 10*time.Second, "maximum time for TCP connect and TLS handshake")
	f.BoolVarP(&n.insecure, "insecure", "k", false, "skip TLS certificate verification (always reported)")
	f.StringVar(&n.caCert, "ca-cert", "", "PEM file with additional trusted CA certificates")
	f.StringArrayVarP(&n.headers, "header", "H", nil, `extra request header "Name: value" (repeatable)`)
	f.StringVar(&n.userAgent, "user-agent", "", "User-Agent header (default webdx/<version>)")
	f.StringArrayVar(&n.resolve, "resolve", nil, "connect to addr for host:port, e.g. example.com:443:203.0.113.10 (repeatable)")
	f.BoolVar(&n.noProxy, "no-proxy", false, "ignore HTTP_PROXY/HTTPS_PROXY environment variables")
	f.BoolVar(&n.http1, "http1.1", false, "disable HTTP/2 and use HTTP/1.1 only")
	f.BoolVar(&n.showSensitive, "show-sensitive", false, "show cookie values instead of redacting them")
}

// registerTLS adds only the flags that apply to raw TLS connections.
func (n *netFlags) registerTLS(cmd *cobra.Command) {
	f := cmd.Flags()
	f.DurationVar(&n.timeout, "timeout", 30*time.Second, "maximum time for the whole inspection")
	f.DurationVar(&n.connectTimeout, "connect-timeout", 10*time.Second, "maximum time for the TCP connect")
	f.StringVar(&n.caCert, "ca-cert", "", "PEM file with additional trusted CA certificates")
	f.StringArrayVar(&n.resolve, "resolve", nil, "connect to addr for host:port, e.g. example.com:443:203.0.113.10 (repeatable)")
}

func (n *netFlags) registerReuse(cmd *cobra.Command) {
	cmd.Flags().BoolVar(&n.reuse, "reuse", false, "reuse connections between requests (default: fresh connection each time)")
}

// client builds an HTTP client from the flags, announcing insecure mode.
func (a *app) client(n *netFlags) (*httpclient.Client, error) {
	if n.timeout <= 0 || n.connectTimeout <= 0 {
		return nil, usageErr("--timeout and --connect-timeout must be positive")
	}
	opts := httpclient.Options{
		Timeout:        n.timeout,
		ConnectTimeout: n.connectTimeout,
		Insecure:       n.insecure,
		CACertFile:     n.caCert,
		UserAgent:      n.userAgent,
		NoProxy:        n.noProxy,
		HTTP1:          n.http1,
		Reuse:          n.reuse,
		Headers:        http.Header{},
	}
	if opts.UserAgent == "" {
		opts.UserAgent = "webdx/" + version.String()
	}
	for _, h := range n.headers {
		name, value, ok := strings.Cut(h, ":")
		name = strings.TrimSpace(name)
		if !ok || name == "" || strings.ContainsAny(name, " \t\r\n") || strings.ContainsAny(value, "\r\n") {
			return nil, usageErr("invalid --header %q (want \"Name: value\")", h)
		}
		opts.Headers.Add(name, strings.TrimSpace(value))
	}
	for _, r := range n.resolve {
		rule, err := httpclient.ParseResolve(r)
		if err != nil {
			return nil, usageErr("%v", err)
		}
		opts.Resolve = append(opts.Resolve, rule)
	}
	if clientHook != nil {
		clientHook(&opts)
	}
	c, err := httpclient.New(opts)
	if err != nil {
		return nil, usageErr("%v", err)
	}
	if n.insecure {
		a.p.Warnf("TLS certificate verification is disabled (--insecure)")
	}
	if a.verbose {
		for name := range opts.Headers {
			a.p.Verbosef("request header %s: %s", name, redactRequestHeader(name, opts.Headers.Get(name), n.showSensitive))
		}
	}
	return c, nil
}

func redactRequestHeader(name, value string, show bool) string {
	switch http.CanonicalHeaderKey(name) {
	case "Authorization", "Proxy-Authorization":
		return "[redacted]" // never shown, even with --show-sensitive
	case "Cookie":
		if !show {
			return "[redacted]"
		}
	}
	return value
}

func parseURL(raw string) (*url.URL, error) {
	u, err := target.Normalize(raw)
	if err != nil {
		return nil, usageErr("%v", err)
	}
	return u, nil
}
