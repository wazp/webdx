// Package output renders results as human-readable text, plain text or JSON.
// Plain and JSON output never contain ANSI escape sequences.
package output

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"strings"
	"time"
	"unicode/utf8"
)

// Mode selects the output format.
type Mode int

const (
	Human Mode = iota
	Plain
	JSON
)

// Printer writes results to Out and diagnostics to Err.
type Printer struct {
	Out, Err io.Writer
	Mode     Mode
	Color    bool
	Verbose  bool
}

const (
	ansiReset  = "\x1b[0m"
	ansiBold   = "\x1b[1m"
	ansiDim    = "\x1b[2m"
	ansiRed    = "\x1b[31m"
	ansiGreen  = "\x1b[32m"
	ansiYellow = "\x1b[33m"
	ansiCyan   = "\x1b[36m"
)

func (p *Printer) wrap(code, s string) string {
	if !p.Color || s == "" {
		return s
	}
	return code + s + ansiReset
}

func (p *Printer) Bold(s string) string   { return p.wrap(ansiBold, s) }
func (p *Printer) Dim(s string) string    { return p.wrap(ansiDim, s) }
func (p *Printer) Red(s string) string    { return p.wrap(ansiRed, s) }
func (p *Printer) Green(s string) string  { return p.wrap(ansiGreen, s) }
func (p *Printer) Yellow(s string) string { return p.wrap(ansiYellow, s) }
func (p *Printer) Cyan(s string) string   { return p.wrap(ansiCyan, s) }

// Status colors an HTTP status code by class.
func (p *Printer) Status(s string, code int) string {
	switch {
	case code >= 500:
		return p.Red(s)
	case code >= 400:
		return p.Yellow(s)
	case code >= 300:
		return p.Cyan(s)
	case code >= 200:
		return p.Green(s)
	}
	return s
}

// Printf writes formatted text to Out.
func (p *Printer) Printf(format string, a ...any) { fmt.Fprintf(p.Out, format, a...) }

// Println writes a line to Out.
func (p *Printer) Println(a ...any) { fmt.Fprintln(p.Out, a...) }

// Warnf writes a warning line to Err.
func (p *Printer) Warnf(format string, a ...any) {
	fmt.Fprintf(p.Err, "%s "+format+"\n", append([]any{p.errPrefix("warning:")}, a...)...)
}

// Errorf writes an error line to Err.
func (p *Printer) Errorf(format string, a ...any) {
	fmt.Fprintf(p.Err, "%s "+format+"\n", append([]any{p.errPrefix("error:")}, a...)...)
}

// Verbosef writes a diagnostic line to Err when verbose is enabled.
func (p *Printer) Verbosef(format string, a ...any) {
	if p.Verbose {
		fmt.Fprintf(p.Err, "* "+format+"\n", a...)
	}
}

func (p *Printer) errPrefix(s string) string {
	// Err may be a terminal even when Out is not; color stays off for simplicity
	// unless Out is colored too.
	if strings.HasPrefix(s, "error") {
		return p.Red(s)
	}
	return p.Yellow(s)
}

// JSON writes v as indented JSON followed by a newline.
func (p *Printer) JSON(v any) error {
	enc := json.NewEncoder(p.Out)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

// Placeholder is shown for absent values in human tables.
const Placeholder = "-"

// Or returns s, or the placeholder when s is empty.
func Or(s string) string {
	if s == "" {
		return Placeholder
	}
	return s
}

// Ms converts a duration to milliseconds rounded to microsecond precision.
func Ms(d time.Duration) float64 {
	return math.Round(float64(d)/float64(time.Microsecond)) / 1000
}

// MsPtr is Ms for optional durations.
func MsPtr(d *time.Duration) *float64 {
	if d == nil {
		return nil
	}
	v := Ms(*d)
	return &v
}

// FormatMs renders a duration as "123.4 ms".
func FormatMs(d time.Duration) string {
	return fmt.Sprintf("%.1f ms", float64(d)/float64(time.Millisecond))
}

// Bytes renders a byte count compactly.
func Bytes(n int64) string {
	switch {
	case n < 0:
		return Placeholder
	case n < 1024:
		return fmt.Sprintf("%d B", n)
	case n < 1024*1024:
		return fmt.Sprintf("%.1f KiB", float64(n)/1024)
	default:
		return fmt.Sprintf("%.1f MiB", float64(n)/(1024*1024))
	}
}

// Truncate shortens s to max runes, adding an ellipsis.
func Truncate(s string, max int) string {
	if max <= 0 || utf8.RuneCountInString(s) <= max {
		return s
	}
	r := []rune(s)
	return string(r[:max-1]) + "…"
}
