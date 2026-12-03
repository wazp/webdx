package output

import (
	"io"
	"os"

	"golang.org/x/term"
)

// ColorSupported reports whether w is an interactive terminal that can show
// ANSI colors. NO_COLOR (any non-empty value) and TERM=dumb disable color.
func ColorSupported(w io.Writer) bool {
	if os.Getenv("NO_COLOR") != "" || os.Getenv("TERM") == "dumb" {
		return false
	}
	f, ok := w.(*os.File)
	if !ok || !term.IsTerminal(int(f.Fd())) {
		return false
	}
	return enableVirtualTerminal(f)
}
