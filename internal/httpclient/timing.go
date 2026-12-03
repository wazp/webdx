package httpclient

import (
	"crypto/tls"
	"net/http/httptrace"
	"net/textproto"
	"sync"
	"time"
)

// Timing holds request timings. Phase durations are individual; Cumulative
// values are offsets from the start of the request (like curl's time_*
// variables). A nil phase pointer means the phase did not occur, e.g. DNS
// for an IP literal or TLS on a reused connection.
type Timing struct {
	DNS      *time.Duration
	Connect  *time.Duration
	TLS      *time.Duration
	Wait     *time.Duration // request written -> first response byte
	Transfer *time.Duration // first response byte -> body done
	Total    time.Duration

	Cumulative Cumulative
}

// Cumulative holds curl-style offsets from request start.
type Cumulative struct {
	NameLookup    *time.Duration
	Connect       *time.Duration
	AppConnect    *time.Duration
	StartTransfer *time.Duration
	Total         time.Duration
}

type recorder struct {
	mu                  sync.Mutex
	start, end          time.Time
	dnsStart, dnsDone   time.Time
	connStart, connDone time.Time
	tlsStart, tlsDone   time.Time
	wrote, firstByte    time.Time
	reused              bool
	remote              string
	info                []int
}

func (r *recorder) set(t *time.Time) {
	r.mu.Lock()
	if t.IsZero() {
		*t = time.Now()
	}
	r.mu.Unlock()
}

func (r *recorder) trace() *httptrace.ClientTrace {
	return &httptrace.ClientTrace{
		DNSStart: func(httptrace.DNSStartInfo) { r.set(&r.dnsStart) },
		DNSDone:  func(httptrace.DNSDoneInfo) { r.set(&r.dnsDone) },
		ConnectStart: func(_, _ string) {
			r.set(&r.connStart)
		},
		ConnectDone: func(_, _ string, err error) {
			if err == nil {
				r.set(&r.connDone)
			}
		},
		TLSHandshakeStart: func() { r.set(&r.tlsStart) },
		TLSHandshakeDone: func(_ tls.ConnectionState, err error) {
			if err == nil {
				r.set(&r.tlsDone)
			}
		},
		GotConn: func(info httptrace.GotConnInfo) {
			r.mu.Lock()
			r.reused = info.Reused
			if info.Conn != nil {
				r.remote = info.Conn.RemoteAddr().String()
			}
			r.mu.Unlock()
		},
		WroteRequest:         func(httptrace.WroteRequestInfo) { r.set(&r.wrote) },
		GotFirstResponseByte: func() { r.set(&r.firstByte) },
		Got1xxResponse: func(code int, _ textproto.MIMEHeader) error {
			r.mu.Lock()
			r.info = append(r.info, code)
			r.mu.Unlock()
			return nil
		},
	}
}

func (r *recorder) finish() { r.set(&r.end) }

func (r *recorder) connInfo() (bool, string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.reused, r.remote
}

func (r *recorder) informational() []int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]int(nil), r.info...)
}

func span(a, b time.Time) *time.Duration {
	if a.IsZero() || b.IsZero() || b.Before(a) {
		return nil
	}
	d := b.Sub(a)
	return &d
}

func (r *recorder) timing() Timing {
	r.mu.Lock()
	defer r.mu.Unlock()
	t := Timing{
		DNS:     span(r.dnsStart, r.dnsDone),
		Connect: span(r.connStart, r.connDone),
		TLS:     span(r.tlsStart, r.tlsDone),
		Total:   r.end.Sub(r.start),
	}
	if !r.firstByte.IsZero() {
		from := r.wrote
		if from.IsZero() {
			from = r.start
		}
		t.Wait = span(from, r.firstByte)
		t.Transfer = span(r.firstByte, r.end)
	}
	t.Cumulative = Cumulative{
		NameLookup:    span(r.start, r.dnsDone),
		Connect:       span(r.start, r.connDone),
		AppConnect:    span(r.start, r.tlsDone),
		StartTransfer: span(r.start, r.firstByte),
		Total:         t.Total,
	}
	return t
}
