// Package certinfo connects to a TLS server, captures the certificate chain
// it presents for a given SNI name and verifies it separately, so the chain
// can be reported even when verification fails.
package certinfo

import (
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"fmt"
	"math"
	"net"
	"strings"
	"time"
)

// Options configures Inspect.
type Options struct {
	Host       string // hostname or IP to connect to
	Port       string
	ServerName string // SNI and verification name; defaults to Host
	Roots      *x509.CertPool
	Dial       func(ctx context.Context, network, addr string) (net.Conn, error)
	Now        func() time.Time
}

// Result is what the server presented.
type Result struct {
	RemoteAddr  string
	ServerName  string
	TLSVersion  uint16
	ALPN        string
	CipherSuite uint16
	Chain       []*x509.Certificate // as presented, leaf first
	Verified    bool
	VerifyErr   error
}

// Leaf returns the server certificate.
func (r *Result) Leaf() *x509.Certificate { return r.Chain[0] }

// Inspect performs a TLS handshake without trusting the result, then verifies
// the presented chain against Roots (system roots when nil) and ServerName.
func Inspect(ctx context.Context, o Options) (*Result, error) {
	if o.ServerName == "" {
		o.ServerName = o.Host
	}
	if o.Dial == nil {
		o.Dial = (&net.Dialer{}).DialContext
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	conn, err := o.Dial(ctx, "tcp", net.JoinHostPort(o.Host, o.Port))
	if err != nil {
		return nil, err
	}
	defer conn.Close()

	sni := o.ServerName
	if net.ParseIP(sni) != nil {
		sni = "" // SNI must not carry an IP address
	}
	tc := tls.Client(conn, &tls.Config{
		ServerName:         sni,
		InsecureSkipVerify: true, //nolint:gosec // verified explicitly below so failures can be reported
		NextProtos:         []string{"h2", "http/1.1"},
	})
	if err := tc.HandshakeContext(ctx); err != nil {
		return nil, err
	}
	st := tc.ConnectionState()
	if len(st.PeerCertificates) == 0 {
		return nil, fmt.Errorf("server presented no certificate")
	}
	r := &Result{
		RemoteAddr:  conn.RemoteAddr().String(),
		ServerName:  o.ServerName,
		TLSVersion:  st.Version,
		ALPN:        st.NegotiatedProtocol,
		CipherSuite: st.CipherSuite,
		Chain:       st.PeerCertificates,
	}
	inter := x509.NewCertPool()
	for _, c := range st.PeerCertificates[1:] {
		inter.AddCert(c)
	}
	_, r.VerifyErr = st.PeerCertificates[0].Verify(x509.VerifyOptions{
		DNSName:       o.ServerName,
		Roots:         o.Roots,
		Intermediates: inter,
		CurrentTime:   o.Now(),
	})
	r.Verified = r.VerifyErr == nil
	return r, nil
}

// DaysRemaining returns whole days until notAfter (negative once expired).
func DaysRemaining(c *x509.Certificate, now time.Time) int {
	return int(math.Floor(c.NotAfter.Sub(now).Hours() / 24))
}

// Fingerprint returns the colon-separated SHA-256 fingerprint.
func Fingerprint(c *x509.Certificate) string {
	sum := sha256.Sum256(c.Raw)
	parts := make([]string, len(sum))
	for i, b := range sum {
		parts[i] = fmt.Sprintf("%02X", b)
	}
	return strings.Join(parts, ":")
}

// KeyDescription describes the public key, e.g. "RSA 2048" or "ECDSA P-256".
func KeyDescription(c *x509.Certificate) string {
	switch k := c.PublicKey.(type) {
	case *rsa.PublicKey:
		return fmt.Sprintf("RSA %d", k.N.BitLen())
	case *ecdsa.PublicKey:
		return "ECDSA " + k.Curve.Params().Name
	case ed25519.PublicKey:
		return "Ed25519"
	}
	return c.PublicKeyAlgorithm.String()
}

// Name renders a distinguished name compactly: CN first, then O.
func Name(n pkix.Name) string {
	var parts []string
	if n.CommonName != "" {
		parts = append(parts, "CN="+n.CommonName)
	}
	if len(n.Organization) > 0 {
		parts = append(parts, "O="+strings.Join(n.Organization, ", "))
	}
	if len(parts) == 0 {
		return n.String()
	}
	return strings.Join(parts, ", ")
}

// SANs returns DNS names and IP addresses from the subject alternative names.
func SANs(c *x509.Certificate) []string {
	out := append([]string{}, c.DNSNames...)
	for _, ip := range c.IPAddresses {
		out = append(out, ip.String())
	}
	return out
}
