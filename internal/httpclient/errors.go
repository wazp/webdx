package httpclient

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"net/url"
	"strings"
)

// ErrorKind classifies transport failures.
type ErrorKind string

const (
	KindDNS      ErrorKind = "dns"
	KindConnect  ErrorKind = "connect"
	KindTLS      ErrorKind = "tls"
	KindTimeout  ErrorKind = "timeout"
	KindProxy    ErrorKind = "proxy"
	KindCanceled ErrorKind = "canceled"
	KindOther    ErrorKind = "other"
)

// TransportError is a failure that happened before (or while) receiving an HTTP response.
type TransportError struct {
	Kind    ErrorKind
	Message string
	Err     error
}

func (e *TransportError) Error() string { return string(e.Kind) + ": " + e.Message }

func (e *TransportError) Unwrap() error { return e.Err }

// Classify converts an error from net/http into a TransportError.
func Classify(err error) *TransportError {
	inner := err
	var ue *url.Error
	if errors.As(err, &ue) {
		inner = ue.Err // drop the URL, which may contain credentials
	}
	te := &TransportError{Kind: KindOther, Message: inner.Error(), Err: err}

	var dnsErr *net.DNSError
	var opErr *net.OpError
	var certInvalid x509.CertificateInvalidError
	var unknownAuth x509.UnknownAuthorityError
	var hostErr x509.HostnameError
	var verifyErr *tls.CertificateVerificationError
	var recErr tls.RecordHeaderError
	var alertErr tls.AlertError
	var netErr net.Error

	switch {
	case errors.As(err, &dnsErr):
		te.Kind = KindDNS
	case errors.As(err, &verifyErr), errors.As(err, &certInvalid), errors.As(err, &unknownAuth),
		errors.As(err, &hostErr), errors.As(err, &recErr), errors.As(err, &alertErr):
		te.Kind = KindTLS
	case errors.Is(err, context.Canceled):
		te.Kind = KindCanceled
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &netErr) && netErr.Timeout():
		te.Kind = KindTimeout
		te.Message = "request timed out"
		if strings.Contains(inner.Error(), "TLS handshake timeout") {
			te.Message = "TLS handshake timed out"
		}
	case errors.As(err, &opErr) && opErr.Op == "proxyconnect":
		te.Kind = KindProxy
	case errors.As(err, &opErr) && opErr.Op == "dial":
		te.Kind = KindConnect
	case strings.Contains(inner.Error(), "tls:"):
		te.Kind = KindTLS
	}
	return te
}
