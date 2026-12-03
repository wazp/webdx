package certinfo_test

import (
	"context"
	"crypto/x509"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/wazp/webdx/internal/certinfo"
	"github.com/wazp/webdx/internal/testutil"
)

func pool(t *testing.T, file string) *x509.CertPool {
	t.Helper()
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	p := x509.NewCertPool()
	p.AppendCertsFromPEM(b)
	return p
}

func hostPort(t *testing.T, addr string) (string, string) {
	t.Helper()
	h, p, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatal(err)
	}
	return h, p
}

func TestInspectValid(t *testing.T) {
	now := time.Now()
	cert, file := testutil.SelfSigned(t, testutil.CertSpec{CommonName: "example.test", DNSNames: []string{"example.test", "www.example.test"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(90 * 24 * time.Hour)})
	srv := testutil.TLSServerWithCert(t, cert)
	_, port := hostPort(t, srv.Listener.Addr().String())

	r, err := certinfo.Inspect(context.Background(), certinfo.Options{Host: "127.0.0.1", Port: port, ServerName: "example.test", Roots: pool(t, file)})
	if err != nil {
		t.Fatal(err)
	}
	if !r.Verified {
		t.Fatalf("not verified: %v", r.VerifyErr)
	}
	leaf := r.Leaf()
	if leaf.Subject.CommonName != "example.test" || certinfo.DaysRemaining(leaf, now) != 89 {
		t.Errorf("leaf %s days %d", leaf.Subject.CommonName, certinfo.DaysRemaining(leaf, now))
	}
	if got := strings.Join(certinfo.SANs(leaf), ","); got != "example.test,www.example.test,127.0.0.1" {
		t.Errorf("SANs %s", got)
	}
	if certinfo.KeyDescription(leaf) != "ECDSA P-256" || len(certinfo.Fingerprint(leaf)) != 95 {
		t.Errorf("key %s fp %s", certinfo.KeyDescription(leaf), certinfo.Fingerprint(leaf))
	}
}

func TestInspectFailures(t *testing.T) {
	now := time.Now()
	expired, file := testutil.SelfSigned(t, testutil.CertSpec{CommonName: "old.test", DNSNames: []string{"old.test"},
		NotBefore: now.Add(-48 * time.Hour), NotAfter: now.Add(-24 * time.Hour)})
	srv := testutil.TLSServerWithCert(t, expired)
	_, port := hostPort(t, srv.Listener.Addr().String())

	r, err := certinfo.Inspect(context.Background(), certinfo.Options{Host: "127.0.0.1", Port: port, ServerName: "old.test", Roots: pool(t, file)})
	if err != nil {
		t.Fatal(err)
	}
	if r.Verified || !strings.Contains(r.VerifyErr.Error(), "expired") {
		t.Errorf("expired cert verified=%v err=%v", r.Verified, r.VerifyErr)
	}
	if certinfo.DaysRemaining(r.Leaf(), now) >= 0 {
		t.Error("days remaining should be negative")
	}

	// Wrong name: certificate is still captured, verification fails.
	r, err = certinfo.Inspect(context.Background(), certinfo.Options{Host: "127.0.0.1", Port: port, ServerName: "other.test", Roots: pool(t, file)})
	if err != nil || r.Verified {
		t.Errorf("wrong name: %v %v", err, r)
	}
	// Untrusted: system roots do not include the test cert.
	r, err = certinfo.Inspect(context.Background(), certinfo.Options{Host: "127.0.0.1", Port: port, ServerName: "old.test"})
	if err != nil || r.Verified {
		t.Errorf("untrusted: %v %v", err, r)
	}
	// Nothing listening.
	h, p := hostPort(t, testutil.ClosedPort(t))
	if _, err := certinfo.Inspect(context.Background(), certinfo.Options{Host: h, Port: p}); err == nil {
		t.Error("expected dial error")
	}
}
