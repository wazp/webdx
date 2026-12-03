package cli

import (
	"net"
	"strings"
	"testing"
	"time"

	"github.com/wazp/webdx/internal/testutil"
)

// TestAllCommandsConsistency runs every command in JSON and plain mode and
// checks the shared contract: valid JSON with matching meta, no ANSI escapes,
// nothing but diagnostics on stderr.
func TestAllCommandsConsistency(t *testing.T) {
	srv := testutil.Server(t)
	site := testutil.SitemapServer(t)
	now := time.Now()
	cert, ca := testutil.SelfSigned(t, testutil.CertSpec{CommonName: "example.test", DNSNames: []string{"example.test"}, NotBefore: now.Add(-time.Hour), NotAfter: now.Add(48 * time.Hour)})
	tlsSrv := testutil.TLSServerWithCert(t, cert)
	_, port, _ := net.SplitHostPort(tlsSrv.Listener.Addr().String())

	cmds := map[string][]string{
		"headers":     {srv.URL + "/ok"},
		"cache":       {srv.URL + "/cdn"},
		"redirects":   {srv.URL + "/redirect/chain"},
		"check":       {srv.URL, "/ok", "/status/404"},
		"assets":      {srv.URL + "/page"},
		"compare":     {srv.URL + "/ok", srv.URL + "/secure-headers"},
		"timing":      {srv.URL + "/ok"},
		"security":    {srv.URL + "/secure-headers"},
		"compression": {srv.URL + "/multi"},
		"sitemap":     {site.URL},
		"conditional": {srv.URL + "/conditional/strong"},
		"cert":        {"127.0.0.1:" + port, "--sni", "example.test", "--ca-cert", ca},
	}
	for name, args := range cmds {
		t.Run(name, func(t *testing.T) {
			j := run(t, append(append([]string{name}, args...), "--json")...).wantCode(t, 0)
			m := j.json(t)
			if m["command"] != name || m["insecure"] != false {
				t.Errorf("meta: command=%v insecure=%v", m["command"], m["insecure"])
			}
			if j.stderr != "" {
				t.Errorf("unexpected stderr: %q", j.stderr)
			}
			p := run(t, append(append([]string{name}, args...), "--plain")...).wantCode(t, 0)
			if strings.Contains(p.stdout, "\x1b") || p.stdout == "" {
				t.Errorf("plain output empty or has ANSI: %q", p.stdout)
			}
			h := run(t, append([]string{name}, args...)...).wantCode(t, 0)
			if strings.Contains(h.stdout, "\x1b") {
				t.Error("human output has ANSI when stdout is not a terminal")
			}
			help := run(t, name, "--help").wantCode(t, 0)
			for _, want := range []string{"Usage:", "Examples:", "--json", "--plain"} {
				if !strings.Contains(help.stdout, want) {
					t.Errorf("--help missing %q", want)
				}
			}
		})
	}
}
