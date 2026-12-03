package cli

import (
	"fmt"
	"math"
	"mime"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/wazp/webdx/internal/exitcode"
	"github.com/wazp/webdx/internal/httpclient"
	"github.com/wazp/webdx/internal/output"
	"github.com/wazp/webdx/internal/target"
)

// compressionEncodings are tested in this order; identity is the baseline.
var compressionEncodings = []string{"identity", "gzip", "br", "zstd"}

type compressionVariantJSON struct {
	AcceptEncoding  string     `json:"accept_encoding"`
	Status          *int       `json:"status"`
	ContentEncoding string     `json:"content_encoding"`
	ContentType     string     `json:"content_type,omitempty"`
	ContentLength   *int64     `json:"content_length_header"`
	BodyBytes       *int64     `json:"transferred_bytes"`
	BodyTruncated   bool       `json:"body_truncated,omitempty"`
	Supported       bool       `json:"supported"`
	SavingsPercent  *float64   `json:"savings_percent"`
	Vary            string     `json:"vary,omitempty"`
	Error           *errorJSON `json:"error"`
}

type compressionResult struct {
	meta
	URL               string                   `json:"url"`
	ContentType       string                   `json:"content_type,omitempty"`
	UncompressedBytes *int64                   `json:"uncompressed_bytes"`
	AlreadyCompressed bool                     `json:"already_compressed_format"`
	Variants          []compressionVariantJSON `json:"variants"`
	Notes             []string                 `json:"notes"`
}

type compressionVariant struct {
	ae      string
	resp    *httpclient.Response
	enc     string
	ok      bool // server used the requested encoding
	savings *float64
}

func (a *app) compressionCmd() *cobra.Command {
	var n netFlags
	cmd := &cobra.Command{
		Use:   "compression <url>",
		Short: "Compare response sizes for identity, gzip, br and zstd",
		Long: `Request the URL once per Accept-Encoding (identity, gzip, br, zstd) and report
the Content-Encoding the server actually returned, the transferred (encoded)
body size, and the savings compared with the identity response.

Sizes are encoded body bytes as received, never the decoded size. Responses are
not decompressed. Redirects are not followed; point at the final URL. Formats
that are already compressed (most images, video, audio, WOFF2, archives) gain
little from HTTP compression, so their absence is expected.`,
		Example: `  webdx compression https://example.com
  webdx compression https://example.com/assets/app.js --json`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			u, err := parseURL(args[0])
			if err != nil {
				return err
			}
			c, err := a.client(&n)
			if err != nil {
				return err
			}
			defer c.Close()

			var vs []*compressionVariant
			code := exitcode.OK
			for _, ae := range compressionEncodings {
				r := c.Do(cmd.Context(), httpclient.Request{URL: u, AcceptEncoding: ae, Body: httpclient.BodyCount})
				a.verboseResponse(r)
				code = exitcode.Worst(code, responseCode(r))
				v := &compressionVariant{ae: ae, resp: r}
				if r.Err == nil {
					v.enc = strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Encoding")))
					v.ok = v.enc == ae || (ae == "identity" && (v.enc == "" || v.enc == "identity"))
				}
				vs = append(vs, v)
			}
			ct, baseline, notes := analyzeCompression(vs)

			if a.p.Mode == output.JSON {
				res := compressionResult{meta: a.meta("compression", &n), URL: target.Display(u), ContentType: ct,
					AlreadyCompressed: alreadyCompressed(ct), Notes: notes}
				if baseline >= 0 {
					b := baseline
					res.UncompressedBytes = &b
				}
				if res.Notes == nil {
					res.Notes = []string{}
				}
				for _, v := range vs {
					res.Variants = append(res.Variants, v.toJSON())
				}
				if err := a.p.JSON(res); err != nil {
					return err
				}
				return exit(code)
			}
			for _, v := range vs {
				a.reportTransport(v.resp)
			}
			a.printCompression(u.String(), ct, vs, notes)
			return exit(code)
		},
	}
	n.register(cmd)
	return cmd
}

// analyzeCompression fills in savings and returns the content type, the
// identity baseline size (-1 if unavailable) and notes.
func analyzeCompression(vs []*compressionVariant) (string, int64, []string) {
	var notes []string
	var ct string
	baseline := int64(-1)
	id := vs[0]
	for _, v := range vs {
		if v.resp.Err == nil && ct == "" {
			ct, _, _ = mime.ParseMediaType(v.resp.Header.Get("Content-Type"))
		}
	}
	switch {
	case id.resp.Err != nil:
	case !id.ok:
		notes = append(notes, fmt.Sprintf("The server returned %s even when asked for identity, so the uncompressed size is unknown and savings cannot be calculated.", id.enc))
	case id.resp.BodyTruncated:
		notes = append(notes, "The uncompressed body exceeded the read limit; savings are not calculated.")
	default:
		baseline = id.resp.BodySize
	}
	statuses := map[int]bool{}
	anyCompressed := false
	for _, v := range vs {
		if v.resp.Err != nil {
			continue
		}
		statuses[v.resp.Status] = true
		if v.enc != "" && v.enc != "identity" {
			anyCompressed = true
		}
		if v.ae != "identity" && !v.ok {
			if v.enc == "" || v.enc == "identity" {
				notes = append(notes, fmt.Sprintf("%s not supported: the server responded uncompressed.", v.ae))
			} else {
				notes = append(notes, fmt.Sprintf("%s not supported: the server responded with %s instead.", v.ae, v.enc))
			}
		}
		if baseline > 0 && !v.resp.BodyTruncated {
			s := (1 - float64(v.resp.BodySize)/float64(baseline)) * 100
			s = math.Round(s*10) / 10
			v.savings = &s
		}
	}
	if len(statuses) > 1 {
		notes = append(notes, "Status codes differ between encodings; compare the rows carefully.")
	}
	if anyCompressed {
		vary := false
		for _, v := range vs {
			if v.resp.Err == nil && strings.Contains(strings.ToLower(strings.Join(v.resp.Header.Values("Vary"), ",")), "accept-encoding") {
				vary = true
			}
		}
		if !vary {
			notes = append(notes, "Encoding varies by request but no Vary: Accept-Encoding header is sent; shared caches may serve the wrong encoding.")
		}
	}
	switch {
	case alreadyCompressed(ct):
		notes = append(notes, fmt.Sprintf("%s is already a compressed format; HTTP compression adds little, so its absence is expected.", ct))
	case !anyCompressed && compressible(ct) && baseline > 1024:
		notes = append(notes, fmt.Sprintf("%s is text-based but was never compressed.", ct))
	}
	return ct, baseline, notes
}

func alreadyCompressed(ct string) bool {
	switch {
	case strings.HasPrefix(ct, "image/") && ct != "image/svg+xml" && ct != "image/x-icon" && ct != "image/vnd.microsoft.icon" && ct != "image/bmp":
		return true
	case strings.HasPrefix(ct, "video/"), strings.HasPrefix(ct, "audio/"):
		return true
	}
	switch ct {
	case "font/woff", "font/woff2", "application/font-woff", "application/font-woff2", "application/zip", "application/gzip",
		"application/x-gzip", "application/x-7z-compressed", "application/x-rar-compressed", "application/pdf", "application/zstd", "application/x-bzip2":
		return true
	}
	return false
}

func compressible(ct string) bool {
	return strings.HasPrefix(ct, "text/") || strings.HasSuffix(ct, "+xml") || strings.HasSuffix(ct, "+json") ||
		ct == "application/javascript" || ct == "application/json" || ct == "application/xml" ||
		ct == "image/svg+xml" || ct == "application/wasm" || ct == "font/ttf" || ct == "font/otf"
}

func (v *compressionVariant) toJSON() compressionVariantJSON {
	out := compressionVariantJSON{AcceptEncoding: v.ae, ContentEncoding: v.enc, Supported: v.ok, SavingsPercent: v.savings, Error: toErrorJSON(v.resp.Err)}
	if v.resp.Err == nil {
		st := v.resp.Status
		out.Status = &st
		out.ContentType = v.resp.Header.Get("Content-Type")
		out.Vary = strings.Join(v.resp.Header.Values("Vary"), ", ")
		n := v.resp.BodySize
		out.BodyBytes = &n
		out.BodyTruncated = v.resp.BodyTruncated
		if cl, err := strconv.ParseInt(v.resp.Header.Get("Content-Length"), 10, 64); err == nil {
			out.ContentLength = &cl
		}
	}
	return out
}

func (a *app) printCompression(u, ct string, vs []*compressionVariant, notes []string) {
	var rows [][]string
	for _, v := range vs {
		if v.resp.Err != nil {
			rows = append(rows, []string{v.ae, statusLabelShort(v.resp), "", "", ""})
			continue
		}
		enc := v.enc
		size := strconv.FormatInt(v.resp.BodySize, 10)
		savings := ""
		if v.savings != nil {
			savings = strconv.FormatFloat(*v.savings, 'f', 1, 64) + "%"
		}
		if a.p.Mode != output.Plain {
			enc = output.Or(enc)
			size = output.Bytes(v.resp.BodySize)
			if v.resp.BodyTruncated {
				size += " (truncated)"
			}
			if v.ae != "identity" && !v.ok {
				savings = "not supported"
			} else if v.ae == "identity" {
				savings = "baseline"
			}
			savings = output.Or(savings)
		}
		rows = append(rows, []string{v.ae, strconv.Itoa(v.resp.Status), enc, size, savings})
	}
	if a.p.Mode == output.Plain {
		a.p.Render(output.Table{Rows: rows})
		for _, n := range notes {
			a.p.Println("note\t" + n)
		}
		return
	}
	a.p.Printf("%s %s\n", a.p.Bold("URL:"), u)
	if ct != "" {
		a.p.Printf("%s %s\n", a.p.Bold("Content-Type:"), ct)
	}
	a.p.Println()
	a.p.Render(output.Table{
		Header: []string{"Accept-Encoding", "Status", "Content-Encoding", "Transferred", "Savings"},
		Rows:   rows,
		Style: func(row, col int, s string) string {
			v := vs[row]
			switch {
			case col == 1:
				return a.p.Status(s, v.resp.Status)
			case col == 4 && strings.HasPrefix(s, "not supported"):
				return a.p.Dim(s)
			case col == 4 && v.savings != nil && *v.savings > 0 && v.ae != "identity":
				return a.p.Green(s)
			}
			return s
		},
	})
	if len(notes) > 0 {
		a.p.Println()
		for _, n := range notes {
			a.p.Printf("%s %s\n", a.p.Dim("Note:"), n)
		}
	}
	a.p.Println()
	a.p.Println(a.p.Dim("Transferred = encoded body bytes received (not decoded size, excluding headers and TLS framing)."))
}
