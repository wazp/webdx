package cli

import (
	"bytes"
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/wazp/webdx/internal/exitcode"
	"github.com/wazp/webdx/internal/htmlassets"
	"github.com/wazp/webdx/internal/output"
	"github.com/wazp/webdx/internal/target"
)

type assetJSON struct {
	URL        string `json:"url"`
	Type       string `json:"type"`
	Source     string `json:"source"`
	SameOrigin bool   `json:"same_origin"`
}

type assetsResult struct {
	meta
	URL      string      `json:"url"`
	FinalURL string      `json:"final_url"`
	Status   int         `json:"status"`
	Count    int         `json:"count"`
	Assets   []assetJSON `json:"assets"`
}

func (a *app) assetsCmd() *cobra.Command {
	var (
		n          netFlags
		types      []string
		sameOrigin bool
	)
	cmd := &cobra.Command{
		Use:   "assets <url>",
		Short: "List assets referenced by an HTML page",
		Long: `Fetch an HTML page (following redirects) and list the resources it references
directly: stylesheets, scripts, images (including srcset candidates), icons,
media, preloads and modulepreloads. URLs are resolved against the final page
URL or <base href> and deduplicated.

Limitations: HTML is parsed without a browser. JavaScript is not executed and
CSS is not parsed, so dynamically loaded resources, CSS background images and
most web fonts (referenced from stylesheets) are not found. Fonts appear only
when preloaded. data:, blob: and javascript: URLs are skipped.

--plain prints one URL per line for piping into other commands.`,
		Example: `  webdx assets https://example.com
  webdx assets https://example.com --type css --type js --same-origin
  webdx assets https://example.com --type image --plain | head`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			u, err := parseURL(args[0])
			if err != nil {
				return err
			}
			kinds, err := parseKinds(types)
			if err != nil {
				return err
			}
			c, err := a.client(&n)
			if err != nil {
				return err
			}
			defer c.Close()

			doc, code, err := fetchDocument(cmd.Context(), c, u, 10, maxDocument)
			if err != nil {
				return &codeError{code: code, err: err}
			}
			a.warnDocument(doc, true)
			all, err := htmlassets.Extract(bytes.NewReader(doc.Body), doc.URL)
			if err != nil {
				return &codeError{code: exitcode.Internal, err: fmt.Errorf("parsing HTML: %w", err)}
			}
			var list []htmlassets.Asset
			for _, as := range all {
				if len(kinds) > 0 && !slices.Contains(kinds, as.Kind) {
					continue
				}
				if sameOrigin && !target.SameOrigin(doc.URL, as.URL) {
					continue
				}
				list = append(list, as)
			}

			switch a.p.Mode {
			case output.JSON:
				res := assetsResult{meta: a.meta("assets", &n), URL: target.Display(u), FinalURL: target.Display(doc.URL),
					Status: doc.Status, Count: len(list), Assets: []assetJSON{}}
				for _, as := range list {
					res.Assets = append(res.Assets, assetJSON{URL: target.Display(as.URL), Type: string(as.Kind), Source: as.Source, SameOrigin: target.SameOrigin(doc.URL, as.URL)})
				}
				return a.p.JSON(res)
			case output.Plain:
				for _, as := range list {
					a.p.Println(target.Display(as.URL))
				}
			default:
				a.p.Printf("%s %s\n\n", a.p.Bold("URL:"), target.Display(doc.URL))
				rows := make([][]string, 0, len(list))
				for _, as := range list {
					rows = append(rows, []string{string(as.Kind), target.Relative(doc.URL, as.URL)})
				}
				if len(rows) > 0 {
					a.p.Render(output.Table{Header: []string{"Type", "URL"}, Rows: rows, Style: func(_, col int, s string) string {
						if col == 0 {
							return a.p.Cyan(s)
						}
						return s
					}})
					a.p.Println()
				}
				a.p.Printf("%s %s %s\n", a.p.Bold("Found:"), plural(len(list), "asset"),
					a.p.Dim("(static HTML only; JavaScript-loaded and CSS-referenced resources are not included)"))
			}
			return nil
		},
	}
	n.register(cmd)
	cmd.Flags().StringSliceVarP(&types, "type", "t", nil, "filter by type: css, js, image, font, icon, media, other (repeatable or comma-separated)")
	cmd.Flags().BoolVar(&sameOrigin, "same-origin", false, "only assets on the page's origin")
	return cmd
}

func parseKinds(in []string) ([]htmlassets.Kind, error) {
	var out []htmlassets.Kind
	for _, t := range in {
		k := htmlassets.Kind(strings.ToLower(strings.TrimSpace(t)))
		if k == "img" || k == "images" {
			k = htmlassets.Image
		}
		if !slices.Contains(htmlassets.Kinds, k) {
			return nil, usageErr("unknown --type %q (want css, js, image, font, icon, media or other)", t)
		}
		out = append(out, k)
	}
	return out, nil
}
