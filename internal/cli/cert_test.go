package cli

import (
	"net"
	"strings"
	"testing"
	"time"

	"github.com/wazp/webdx/internal/exitcode"
	"github.com/wazp/webdx/internal/testutil"
)

func TestCert(t *testing.T) {
	now := time.Now()
	cert, ca := testutil.SelfSigned(t, testutil.CertSpec{CommonName: "example.test", DNSNames: []string{"example.test"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(30*24*time.Hour + time.Hour)})
	srv := testutil.TLSServerWithCert(t, cert)
	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	resolve := "example.test:" + port + ":127.0.0.1"

	r := run(t, "cert", "example.test:"+port, "--resolve", resolve, "--ca-cert", ca).wantCode(t, 0)
	contains(t, r.stdout, "Host:", "example.test:"+port, "Verified:     yes", "CN=example.test, O=webdx test", "example.test, 127.0.0.1",
		"30 days left", "ECDSA P-256", "Behind a CDN or reverse proxy")

	m := run(t, "cert", "https://example.test:"+port+"/path", "--resolve", resolve, "--ca-cert", ca, "--json").wantCode(t, 0).json(t)
	c := m["certificate"].(map[string]any)
	if m["verified"] != true || c["days_remaining"] != float64(30) || m["server_name"] != "example.test" || m["tls_version"] != "TLS 1.3" {
		t.Errorf("json: %v", m)
	}

	// Without the CA the certificate is still shown, but verification fails.
	u := run(t, "cert", "example.test:"+port, "--resolve", resolve).wantCode(t, exitcode.CheckFailed)
	contains(t, u.stdout, "Verified:     no", "CN=example.test")

	// --sni with an IP target, and a name mismatch.
	run(t, "cert", "127.0.0.1:"+port, "--sni", "example.test", "--ca-cert", ca).wantCode(t, 0)
	run(t, "cert", "127.0.0.1:"+port, "--sni", "wrong.test", "--ca-cert", ca).wantCode(t, exitcode.CheckFailed)

	// --warn-days threshold.
	run(t, "cert", "127.0.0.1:"+port, "--sni", "example.test", "--ca-cert", ca, "--warn-days", "20").wantCode(t, 0)
	w := run(t, "cert", "127.0.0.1:"+port, "--sni", "example.test", "--ca-cert", ca, "--warn-days", "60", "--json").wantCode(t, exitcode.CheckFailed).json(t)
	if w["expiring_soon"] != true {
		t.Error("expiring_soon should be true")
	}
}

func TestCertExpiredAndErrors(t *testing.T) {
	now := time.Now()
	cert, ca := testutil.SelfSigned(t, testutil.CertSpec{CommonName: "old.test", DNSNames: []string{"old.test"},
		NotBefore: now.Add(-72 * time.Hour), NotAfter: now.Add(-25 * time.Hour)})
	srv := testutil.TLSServerWithCert(t, cert)
	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	r := run(t, "cert", "127.0.0.1:"+port, "--sni", "old.test", "--ca-cert", ca).wantCode(t, exitcode.CheckFailed)
	contains(t, r.stdout, "expired 1 day ago", "Verified:     no")

	m := run(t, "cert", testutil.ClosedPort(t), "--json").wantCode(t, exitcode.Transport).json(t)
	if m["error"].(map[string]any)["kind"] != "connect" || m["certificate"] != nil {
		t.Errorf("json: %v", m)
	}
	run(t, "cert", "http://example.test").wantCode(t, exitcode.Usage)
	run(t, "cert", "example.test", "--warn-days", "-1").wantCode(t, exitcode.Usage)

	// Plain HTTP server: the TLS handshake fails.
	plain := testutil.Server(t)
	e := run(t, "cert", strings.TrimPrefix(plain.URL, "http://"), "--timeout", "2s").wantCode(t, exitcode.Transport)
	contains(t, e.stderr, "tls")
}
