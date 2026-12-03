package cli

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/wazp/webdx/internal/certinfo"
	"github.com/wazp/webdx/internal/exitcode"
	"github.com/wazp/webdx/internal/httpclient"
	"github.com/wazp/webdx/internal/output"
	"github.com/wazp/webdx/internal/target"
)

const certEdgeNote = "This is the certificate presented at the address you connected to. Behind a CDN or reverse proxy it belongs to the edge, not the origin; use --resolve host:port:<origin-ip> to inspect the origin's certificate."

type certJSON struct {
	Subject            string   `json:"subject"`
	Issuer             string   `json:"issuer"`
	SANs               []string `json:"sans"`
	NotBefore          string   `json:"not_before"`
	NotAfter           string   `json:"not_after"`
	DaysRemaining      int      `json:"days_remaining"`
	Serial             string   `json:"serial"`
	SHA256Fingerprint  string   `json:"sha256_fingerprint"`
	Key                string   `json:"key"`
	SignatureAlgorithm string   `json:"signature_algorithm"`
	IsCA               bool     `json:"is_ca"`
}

type certResult struct {
	meta
	Host         string     `json:"host"`
	Port         string     `json:"port"`
	ServerName   string     `json:"server_name"`
	RemoteAddr   string     `json:"remote_addr,omitempty"`
	TLSVersion   string     `json:"tls_version,omitempty"`
	ALPN         string     `json:"alpn,omitempty"`
	CipherSuite  string     `json:"cipher_suite,omitempty"`
	Certificate  *certJSON  `json:"certificate"`
	Chain        []certJSON `json:"chain"`
	Verified     bool       `json:"verified"`
	VerifyError  string     `json:"verify_error,omitempty"`
	WarnDays     int        `json:"warn_days"`
	ExpiringSoon bool       `json:"expiring_soon"`
	Note         string     `json:"note"`
	Error        *errorJSON `json:"error"`
}

func (a *app) certCmd() *cobra.Command {
	var (
		n        netFlags
		sni      string
		warnDays int
	)
	cmd := &cobra.Command{
		Use:   "cert <host[:port] | url>",
		Short: "Inspect the TLS certificate a server presents",
		Long: `Connect to a TLS server and show the certificate it presents: subject, issuer,
subject alternative names, validity dates, days until expiry, key and chain,
plus the result of verifying it against the system roots (or --ca-cert) for
the requested name. The chain is shown even when verification fails.

SNI is the hostname from the argument, or --sni. Non-default ports work as
host:port or in a URL. Behind a CDN or reverse proxy you see the edge
certificate; use --resolve to connect to the origin's IP while keeping the
hostname for SNI and verification:

  webdx cert example.com --resolve example.com:443:203.0.113.10

Exits with code 1 when verification fails or the certificate expires within
--warn-days. HTTP proxy environment variables are not used: the connection is
always direct.`,
		Example: `  webdx cert example.com
  webdx cert https://example.com
  webdx cert example.com:8443 --warn-days 30
  webdx cert 203.0.113.10 --sni example.com --json`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			host, port, err := target.HostPort(args[0])
			if err != nil {
				return usageErr("%v", err)
			}
			if warnDays < 0 || warnDays > 3650 {
				return usageErr("--warn-days must be between 0 and 3650")
			}
			name := host
			if sni != "" {
				name = strings.ToLower(strings.TrimSpace(sni))
			}
			c, err := a.client(&n)
			if err != nil {
				return err
			}
			defer c.Close()
			if a.verbose && (os.Getenv("HTTPS_PROXY") != "" || os.Getenv("https_proxy") != "") {
				a.p.Verbosef("proxy environment variables are ignored; connecting directly")
			}

			ctx, cancel := context.WithTimeout(cmd.Context(), n.timeout)
			defer cancel()
			r, ierr := certinfo.Inspect(ctx, certinfo.Options{Host: host, Port: port, ServerName: name, Roots: c.RootCAs(), Dial: c.Dial})

			res := certResult{meta: a.meta("cert", &n), Host: host, Port: port, ServerName: name, WarnDays: warnDays, Note: certEdgeNote, Chain: []certJSON{}}
			code := exitcode.OK
			if ierr != nil {
				te := httpclient.Classify(ierr)
				res.Error = toErrorJSON(te)
				code = exitcode.Transport
			} else {
				now := time.Now()
				res.RemoteAddr = r.RemoteAddr
				res.TLSVersion = tls.VersionName(r.TLSVersion)
				res.ALPN = r.ALPN
				res.CipherSuite = tls.CipherSuiteName(r.CipherSuite)
				leaf := describeCert(r.Leaf(), now)
				res.Certificate = &leaf
				for _, ch := range r.Chain {
					res.Chain = append(res.Chain, describeCert(ch, now))
				}
				res.Verified = r.Verified
				if r.VerifyErr != nil {
					res.VerifyError = r.VerifyErr.Error()
					code = exitcode.CheckFailed
				}
				if warnDays > 0 && leaf.DaysRemaining < warnDays {
					res.ExpiringSoon = true
					code = exitcode.CheckFailed
				}
			}

			if a.p.Mode == output.JSON {
				if err := a.p.JSON(res); err != nil {
					return err
				}
				return exit(code)
			}
			if res.Error != nil {
				a.p.Errorf("%s: %s (%s)", net.JoinHostPort(host, port), res.Error.Message, res.Error.Kind)
				return exit(code)
			}
			a.printCert(res)
			return exit(code)
		},
	}
	n.registerTLS(cmd)
	cmd.Flags().StringVar(&sni, "sni", "", "server name for SNI and verification (default: the host)")
	cmd.Flags().IntVar(&warnDays, "warn-days", 0, "exit 1 if the certificate expires within this many days (0 = off)")
	return cmd
}

func describeCert(c *x509.Certificate, now time.Time) certJSON {
	sans := certinfo.SANs(c)
	if sans == nil {
		sans = []string{}
	}
	return certJSON{
		Subject:            certinfo.Name(c.Subject),
		Issuer:             certinfo.Name(c.Issuer),
		SANs:               sans,
		NotBefore:          c.NotBefore.UTC().Format(time.RFC3339),
		NotAfter:           c.NotAfter.UTC().Format(time.RFC3339),
		DaysRemaining:      certinfo.DaysRemaining(c, now),
		Serial:             strings.ToUpper(c.SerialNumber.Text(16)),
		SHA256Fingerprint:  certinfo.Fingerprint(c),
		Key:                certinfo.KeyDescription(c),
		SignatureAlgorithm: c.SignatureAlgorithm.String(),
		IsCA:               c.IsCA,
	}
}

func (a *app) printCert(res certResult) {
	cert := res.Certificate
	if a.p.Mode == output.Plain {
		kv := [][2]string{
			{"host", net.JoinHostPort(res.Host, res.Port)}, {"server_name", res.ServerName}, {"remote_addr", res.RemoteAddr},
			{"tls_version", res.TLSVersion}, {"alpn", res.ALPN}, {"verified", strconv.FormatBool(res.Verified)},
			{"verify_error", res.VerifyError}, {"subject", cert.Subject}, {"issuer", cert.Issuer},
			{"sans", strings.Join(cert.SANs, ",")}, {"not_before", cert.NotBefore}, {"not_after", cert.NotAfter},
			{"days_remaining", strconv.Itoa(cert.DaysRemaining)}, {"key", cert.Key}, {"sha256", cert.SHA256Fingerprint},
		}
		for _, p := range kv {
			a.p.Printf("%s\t%s\n", p[0], p[1])
		}
		return
	}
	label := func(s string) string { return a.p.Bold(fmt.Sprintf("%-13s", s+":")) }
	a.p.Printf("%s %s %s\n", label("Host"), net.JoinHostPort(res.Host, res.Port), a.p.Dim("(SNI "+res.ServerName+")"))
	conn := strings.TrimSpace(strings.Join([]string{res.TLSVersion, res.ALPN, res.CipherSuite}, "  "))
	a.p.Printf("%s %s  %s\n", label("Connected"), res.RemoteAddr, a.p.Dim(conn))
	if res.Verified {
		a.p.Printf("%s %s\n", label("Verified"), a.p.Green("yes"))
	} else {
		a.p.Printf("%s %s %s\n", label("Verified"), a.p.Red("no"), res.VerifyError)
	}
	a.p.Println()
	a.p.Printf("%s %s\n", label("Subject"), cert.Subject)
	a.p.Printf("%s %s\n", label("Issuer"), cert.Issuer)
	a.p.Printf("%s %s\n", label("SANs"), output.Or(strings.Join(cert.SANs, ", ")))
	a.p.Printf("%s %s\n", label("Valid from"), humanTime(cert.NotBefore))
	days := cert.DaysRemaining
	left := plural(days, "day") + " left"
	switch {
	case days < 0:
		left = a.p.Red("expired")
		if t, err := time.Parse(time.RFC3339, cert.NotAfter); err == nil {
			if ago := int(time.Since(t).Hours() / 24); ago > 0 {
				left = a.p.Red(fmt.Sprintf("expired %s ago", plural(ago, "day")))
			} else {
				left = a.p.Red("expired less than a day ago")
			}
		}
	case res.ExpiringSoon || days < 14:
		left = a.p.Yellow(left)
	default:
		left = a.p.Green(left)
	}
	a.p.Printf("%s %s (%s)\n", label("Expires"), humanTime(cert.NotAfter), left)
	a.p.Printf("%s %s, %s\n", label("Key"), cert.Key, cert.SignatureAlgorithm)
	a.p.Printf("%s %s\n", label("SHA-256"), a.p.Dim(cert.SHA256Fingerprint))
	if len(res.Chain) > 1 {
		a.p.Printf("%s\n", label("Chain"))
		for i, ch := range res.Chain {
			a.p.Printf("  %d. %s %s\n", i+1, ch.Subject, a.p.Dim("(expires "+humanTime(ch.NotAfter)+")"))
		}
	}
	a.p.Println()
	a.p.Println(a.p.Dim(certEdgeNote))
}

func humanTime(rfc string) string {
	t, err := time.Parse(time.RFC3339, rfc)
	if err != nil {
		return rfc
	}
	return t.Format("2006-01-02 15:04 MST")
}
