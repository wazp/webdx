package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wazp/webdx/internal/exitcode"
	"github.com/wazp/webdx/internal/httpclient"
	"github.com/wazp/webdx/internal/testutil"
)

type result struct {
	code           int
	stdout, stderr string
}

func run(t *testing.T, args ...string) result {
	t.Helper()
	var out, errb bytes.Buffer
	code := Execute(args, &out, &errb)
	return result{code, out.String(), errb.String()}
}

func (r result) wantCode(t *testing.T, code int) result {
	t.Helper()
	if r.code != code {
		t.Fatalf("exit code %d, want %d\nstdout:\n%s\nstderr:\n%s", r.code, code, r.stdout, r.stderr)
	}
	return r
}

func (r result) json(t *testing.T) map[string]any {
	t.Helper()
	if strings.Contains(r.stdout, "\x1b") {
		t.Fatalf("JSON output contains ANSI escapes")
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(r.stdout), &m); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, r.stdout)
	}
	if m["schema_version"] != float64(SchemaVersion) || m["tool"] != "webdx" {
		t.Fatalf("missing meta fields: %v", m)
	}
	return m
}

func contains(t *testing.T, s string, subs ...string) {
	t.Helper()
	for _, sub := range subs {
		if !strings.Contains(s, sub) {
			t.Errorf("output missing %q:\n%s", sub, s)
		}
	}
}

func TestVersion(t *testing.T) {
	contains(t, run(t, "version").wantCode(t, 0).stdout, "webdx ")
	contains(t, run(t, "--version").wantCode(t, 0).stdout, "webdx ")
	m := run(t, "version", "--json").wantCode(t, 0)
	var v map[string]any
	if err := json.Unmarshal([]byte(m.stdout), &v); err != nil || v["tool"] != "webdx" {
		t.Errorf("version --json: %v %s", err, m.stdout)
	}
}

func TestUsageErrors(t *testing.T) {
	srv := testutil.Server(t)
	cases := [][]string{
		{"headers"},
		{"headers", "a", "b"},
		{"headers", "ftp://example.com"},
		{"headers", "mailto:someone@example.com"},
		{"headers", srv.URL, "--json", "--plain"},
		{"headers", srv.URL, "--bogus"},
		{"headers", srv.URL, "-H", "no colon"},
		{"headers", srv.URL, "--resolve", "bad"},
		{"headers", srv.URL, "--timeout", "0s"},
		{"headers", srv.URL, "--max-redirects", "99"},
		{"headers", srv.URL, "--ca-cert", "/nonexistent/ca.pem"},
		{"cache", srv.URL, "--requests", "0"},
		{"cache", srv.URL, "--requests", "21"},
		{"check", srv.URL},
		{"check", srv.URL, "--file", "/nonexistent/paths.txt"},
		{"check", srv.URL, "/", "--concurrency", "0"},
		{"nosuchcommand"},
	}
	for _, args := range cases {
		r := run(t, args...)
		if r.code != exitcode.Usage {
			t.Errorf("%v: exit %d, want 2 (stderr %q)", args, r.code, r.stderr)
		}
		if r.stdout != "" && !strings.Contains(strings.Join(args, " "), "nosuchcommand") {
			t.Errorf("%v: usage error wrote to stdout: %q", args, r.stdout)
		}
	}
}

func TestHeadersHuman(t *testing.T) {
	srv := testutil.Server(t)
	r := run(t, "headers", srv.URL+"/ok").wantCode(t, 0)
	contains(t, r.stdout, "Status:", "200 OK", "HTTP/1.1", "Cache-Control", "public, max-age=60", "ETag", `W/"abc123"`)
	if strings.Contains(r.stdout, "X-Custom") {
		t.Error("default output should not include unrelated headers")
	}
	if strings.Contains(r.stdout, "\x1b") {
		t.Error("colors must be off when stdout is not a terminal")
	}
	contains(t, run(t, "headers", srv.URL+"/ok", "--all").stdout, "X-Custom", "custom-value")
}

func TestHeadersPlainAndJSON(t *testing.T) {
	srv := testutil.Server(t)
	p := run(t, "headers", srv.URL+"/ok", "--plain").wantCode(t, 0)
	if !strings.HasPrefix(p.stdout, "HTTP/1.1 200\n") {
		t.Errorf("plain first line: %q", p.stdout)
	}
	contains(t, p.stdout, "ETag: W/\"abc123\"\n")

	m := run(t, "headers", srv.URL+"/ok?x=1&y=a%20b", "--json").wantCode(t, 0).json(t)
	resp := m["response"].(map[string]any)
	if resp["status"] != float64(200) || resp["url"] != srv.URL+"/ok?x=1&y=a%20b" {
		t.Errorf("json response: %v", resp)
	}
	if resp["error"] != nil {
		t.Errorf("error should be null: %v", resp["error"])
	}
	h := resp["headers"].(map[string]any)
	if _, ok := h["etag"]; !ok {
		t.Errorf("headers should use lowercase keys: %v", h)
	}
}

func TestHeadersHTTPErrorIsNotFailure(t *testing.T) {
	srv := testutil.Server(t)
	contains(t, run(t, "headers", srv.URL+"/status/404").wantCode(t, 0).stdout, "404")
	contains(t, run(t, "headers", srv.URL+"/status/503").wantCode(t, 0).stdout, "503")
}

func TestHeadersRedactsCookies(t *testing.T) {
	srv := testutil.Server(t)
	r := run(t, "headers", srv.URL+"/private", "--all")
	if strings.Contains(r.stdout, "supersecret") {
		t.Error("cookie value leaked")
	}
	contains(t, r.stdout, "session=[redacted]; Path=/; HttpOnly")
	contains(t, run(t, "headers", srv.URL+"/private", "--all", "--show-sensitive").stdout, "supersecret")
	v := run(t, "headers", srv.URL+"/ok", "-v", "-H", "Authorization: Bearer topsecret")
	if strings.Contains(v.stderr, "topsecret") {
		t.Error("Authorization leaked in verbose output")
	}
}

func TestHeadersFollow(t *testing.T) {
	srv := testutil.Server(t)
	r := run(t, "headers", srv.URL+"/redirect/chain", "--follow").wantCode(t, 0)
	contains(t, r.stdout, "/ok?from=chain", "3 redirects")
	run(t, "headers", srv.URL+"/redirect/loop-a", "-L").wantCode(t, exitcode.CheckFailed)
	m := run(t, "headers", srv.URL+"/redirect/chain", "-L", "--json").wantCode(t, 0).json(t)
	if n := len(m["redirects"].([]any)); n != 3 {
		t.Errorf("redirects in json: %d", n)
	}
}

func TestTransportFailures(t *testing.T) {
	closed := "http://" + testutil.ClosedPort(t) + "/"
	r := run(t, "headers", closed).wantCode(t, exitcode.Transport)
	contains(t, r.stderr, "connect")
	if r.stdout != "" {
		t.Errorf("no stdout expected on failure in human mode: %q", r.stdout)
	}
	m := run(t, "headers", closed, "--json").wantCode(t, exitcode.Transport).json(t)
	e := m["response"].(map[string]any)["error"].(map[string]any)
	if e["kind"] != "connect" || m["response"].(map[string]any)["status"] != nil {
		t.Errorf("json error: %v", m)
	}

	srv := testutil.Server(t)
	run(t, "headers", srv.URL+"/slow", "--timeout", "100ms").wantCode(t, exitcode.Transport)

	clientHook = func(o *httpclient.Options) {
		o.Resolver = &net.Resolver{PreferGo: true, Dial: func(context.Context, string, string) (net.Conn, error) {
			return nil, errors.New("offline")
		}}
	}
	defer func() { clientHook = nil }()
	m = run(t, "headers", "nonexistent.invalid", "--json").wantCode(t, exitcode.Transport).json(t)
	if k := m["response"].(map[string]any)["error"].(map[string]any)["kind"]; k != "dns" {
		t.Errorf("kind = %v", k)
	}
}

func TestTLSAndInsecure(t *testing.T) {
	srv, ca := testutil.TLSServer(t)
	r := run(t, "headers", srv.URL+"/ok").wantCode(t, exitcode.Transport)
	contains(t, r.stderr, "tls")
	run(t, "headers", srv.URL+"/ok", "--ca-cert", ca).wantCode(t, 0)

	ins := run(t, "headers", srv.URL+"/ok", "--insecure", "--json").wantCode(t, 0)
	contains(t, ins.stderr, "TLS certificate verification is disabled")
	if m := ins.json(t); m["insecure"] != true {
		t.Error("JSON must report insecure mode")
	}
	contains(t, run(t, "headers", srv.URL+"/ok", "--ca-cert", ca).stdout, "HTTP/2")
}

func TestCacheHit(t *testing.T) {
	srv := testutil.Server(t)
	r := run(t, "cache", srv.URL+"/cdn").wantCode(t, 0)
	contains(t, r.stdout, "Request 1", "Request 2", "CF-Cache-Status", "MISS", "HIT",
		"CDN: Cloudflare", "Result: CDN cache hit on subsequent request")

	m := run(t, "cache", srv.URL+"/cdn", "--requests", "3", "--json").wantCode(t, 0).json(t)
	reqs := m["requests"].([]any)
	if len(reqs) != 3 {
		t.Fatalf("requests = %d", len(reqs))
	}
	if reqs[0].(map[string]any)["cache_status"] != "hit" { // server counter continues from the first run
		t.Errorf("cache_status: %v", reqs[0])
	}
	if !strings.Contains(m["conclusion"].(string), "every request") {
		t.Errorf("conclusion: %v", m["conclusion"])
	}

	fresh := testutil.Server(t)
	m = run(t, "cache", fresh.URL+"/cdn", "--json").json(t)
	diffs := m["differences"].([]any)
	if len(diffs) != 1 || diffs[0] != "CF-Cache-Status" {
		t.Errorf("differences = %v", diffs)
	}
}

func TestCacheUnknownAndNotes(t *testing.T) {
	srv := testutil.Server(t)
	contains(t, run(t, "cache", srv.URL+"/nocdn").wantCode(t, 0).stdout, "could not be conclusively determined")
	r := run(t, "cache", srv.URL+"/private").wantCode(t, 0)
	contains(t, r.stdout, "private forbids shared", "sets cookies")
	if strings.Contains(r.stdout, "supersecret") {
		t.Error("cookie leaked")
	}
	p := run(t, "cache", srv.URL+"/cdn", "--plain").wantCode(t, 0)
	contains(t, p.stdout, "conclusion\t", "Status\t200\t200\tsame")
}

func TestRedirects(t *testing.T) {
	srv := testutil.Server(t)
	r := run(t, "redirects", srv.URL+"/redirect/chain").wantCode(t, 0)
	contains(t, r.stdout, "301", "302", "307", "200", "→ "+srv.URL+"/redirect/two-b", "(Location: two-b)", "3 redirects to "+srv.URL+"/ok?from=chain")

	m := run(t, "redirects", srv.URL+"/redirect/chain", "--json").wantCode(t, 0).json(t)
	if m["redirect_count"] != float64(3) || m["final_url"] != srv.URL+"/ok?from=chain" || m["final_status"] != float64(200) {
		t.Errorf("json: %v", m)
	}

	loop := run(t, "redirects", srv.URL+"/redirect/loop-a").wantCode(t, exitcode.CheckFailed)
	contains(t, loop.stdout, "redirect loop detected")
	run(t, "redirects", srv.URL+"/redirect/many?n=5", "--max-redirects", "2").wantCode(t, exitcode.CheckFailed)
	run(t, "redirects", srv.URL+"/redirect/many?n=2", "--max-redirects", "2").wantCode(t, 0)

	q := run(t, "redirects", srv.URL+"/redirect/query?a=1&b=%26&c", "--plain").wantCode(t, 0)
	contains(t, q.stdout, srv.URL+"/ok?a=1&b=%26&c")

	run(t, "redirects", srv.URL+"/status/500").wantCode(t, 0)
	run(t, "redirects", "http://"+testutil.ClosedPort(t)).wantCode(t, exitcode.Transport)
}

func TestCheckPaths(t *testing.T) {
	srv := testutil.Server(t)
	r := run(t, "check", srv.URL, "/ok", "/status/404", "/redirect/chain", "/echo?q=a%20b").wantCode(t, 0)
	contains(t, r.stdout, "/ok", "200", "404", "301", "/redirect/two", "Summary: 4 paths, 0 errors")

	m := run(t, "check", srv.URL, "/redirect/chain", "--json").wantCode(t, 0).json(t)
	res := m["results"].([]any)[0].(map[string]any)["result"].(map[string]any)
	if res["location"] != srv.URL+"/redirect/two" || res["status"] != float64(301) {
		t.Errorf("result: %v", res)
	}
}

func TestCheckFileExpectations(t *testing.T) {
	srv := testutil.Server(t)
	dir := t.TempDir()
	good := filepath.Join(dir, "good.txt")
	writeFile(t, good, "# legacy URLs\r\n/ok 200\r\n\r\n/redirect/chain 301 /redirect/two\r\n/redirect/query?id=7 301 /ok?id=7\r\n")
	r := run(t, "check", srv.URL, "--file", good).wantCode(t, 0)
	contains(t, r.stdout, "Expected", "OK", "3 paths, 0 failed")

	bad := filepath.Join(dir, "bad.txt")
	writeFile(t, bad, "/ok 301\n/redirect/chain 301 /elsewhere\n/status/404 404\n")
	b := run(t, "check", srv.URL, "-f", bad).wantCode(t, exitcode.CheckFailed)
	contains(t, b.stdout, "FAIL", "2 failed")

	invalid := filepath.Join(dir, "invalid.txt")
	writeFile(t, invalid, "/ok notastatus\n")
	contains(t, run(t, "check", srv.URL, "-f", invalid).wantCode(t, exitcode.Usage).stderr, "invalid.txt:1")

	closed := "http://" + testutil.ClosedPort(t)
	run(t, "check", closed, "/a").wantCode(t, exitcode.Transport)
}

func TestCheckCompare(t *testing.T) {
	a := testutil.Server(t)
	b := testutil.Server(t)
	r := run(t, "check", a.URL, "/ok", "/redirect/chain", "/status/404", "--compare", b.URL).wantCode(t, 0)
	contains(t, r.stdout, "Location A", "Location B", "0 mismatched")

	different := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirect/chain" {
			http.Redirect(w, r, "/new-home", http.StatusFound)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer different.Close()
	m := run(t, "check", a.URL, "/redirect/chain", "/status/404", "--compare", different.URL, "--json").wantCode(t, exitcode.CheckFailed).json(t)
	if m["summary"].(map[string]any)["mismatched"] != float64(1) {
		t.Errorf("summary: %v", m["summary"])
	}
}

func TestNoANSIInPlainOrJSON(t *testing.T) {
	srv := testutil.Server(t)
	t.Setenv("NO_COLOR", "")
	for _, args := range [][]string{
		{"headers", srv.URL + "/ok", "--plain"},
		{"cache", srv.URL + "/cdn", "--plain"},
		{"redirects", srv.URL + "/redirect/chain", "--plain"},
		{"check", srv.URL, "/ok", "--plain"},
	} {
		if r := run(t, args...); strings.Contains(r.stdout, "\x1b") {
			t.Errorf("%v: ANSI in plain output", args)
		}
	}
}

func writeFile(t *testing.T, name, content string) {
	t.Helper()
	if err := os.WriteFile(name, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}
