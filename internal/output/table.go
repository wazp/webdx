package output

import (
	"strings"
	"unicode/utf8"
)

// Table is a simple column-aligned table.
type Table struct {
	Header []string
	Rows   [][]string
	// MaxWidth truncates cells in human mode (0 = unlimited).
	MaxWidth int
	// Style optionally colors a cell after padding (human mode only).
	Style func(row, col int, padded string) string
	// Indent prefixes every line.
	Indent string
}

// Render writes the table. Human mode aligns columns and draws a rule under
// the header; plain mode writes tab-separated rows with no header.
func (p *Printer) Render(t Table) {
	if p.Mode == Plain {
		for _, r := range t.Rows {
			p.Println(strings.Join(r, "\t"))
		}
		return
	}
	cells := make([][]string, len(t.Rows))
	cols := len(t.Header)
	for _, r := range t.Rows {
		cols = max(cols, len(r))
	}
	widths := make([]int, cols)
	for i, h := range t.Header {
		widths[i] = utf8.RuneCountInString(h)
	}
	for ri, r := range t.Rows {
		cells[ri] = make([]string, len(r))
		for ci, c := range r {
			c = Truncate(c, t.MaxWidth)
			cells[ri][ci] = c
			if ci < len(widths) {
				widths[ci] = max(widths[ci], utf8.RuneCountInString(c))
			}
		}
	}
	line := func(cols []string, style func(int, string) string) {
		var b strings.Builder
		b.WriteString(t.Indent)
		for i, c := range cols {
			padded := c
			if i < len(cols)-1 && i < len(widths) {
				padded = c + strings.Repeat(" ", widths[i]-utf8.RuneCountInString(c)+2)
			}
			if style != nil {
				padded = style(i, padded)
			}
			b.WriteString(padded)
		}
		p.Println(strings.TrimRight(b.String(), " "))
	}
	if len(t.Header) > 0 {
		line(t.Header, func(_ int, s string) string { return p.Bold(s) })
		total := 0
		for _, w := range widths {
			total += w + 2
		}
		p.Println(t.Indent + p.Dim(strings.Repeat("─", max(total-2, 0))))
	}
	for ri, r := range cells {
		var st func(int, string) string
		if t.Style != nil {
			st = func(ci int, s string) string { return t.Style(ri, ci, s) }
		}
		line(r, st)
	}
}
