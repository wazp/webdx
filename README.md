# webdx

Read-only web diagnostics from the command line: response headers, CDN caching, redirect chains, multi-path deployment checks, environment comparison, asset discovery, request timing, security headers, compression, sitemaps, conditional requests and TLS certificates. One native binary for Linux, macOS and Windows that works the same in Bash, Zsh, Fish and PowerShell, with stable JSON output and predictable exit codes for scripts, CI and coding agents.

Every request webdx makes is a diagnostic GET (or HEAD when asked). It never submits forms, modifies remote resources, stores response bodies or runs security scans.

## Installation

webdx is a single static binary with no runtime dependencies (no curl, OpenSSL, jq, Python or Node.js).

### Linux and macOS

```bash
curl -fsSL https://raw.githubusercontent.com/wazp/webdx/main/install.sh | sh
```

Installs the latest release into `~/.local/bin`. Options: `--version v0.1.0`, `--dir DIR`, `--force` (replace an existing file that is not webdx). Prefer to read scripts before piping them to a shell? Download `install.sh`, review it, then run `sh install.sh`.

### Windows (PowerShell)

```powershell
irm https://raw.githubusercontent.com/wazp/webdx/main/install.ps1 | iex
```

Installs into `%LOCALAPPDATA%\Programs\webdx`. To pass options, download the script first: `.\install.ps1 -Version v0.1.0 -InstallDir "$HOME\bin"`. Works in Windows PowerShell 5.1 and PowerShell 7. If execution policy blocks the downloaded file, run `Unblock-File .\install.ps1` or use `powershell -ExecutionPolicy Bypass -File .\install.ps1`.

Both scripts download from GitHub Releases, verify the archive against `checksums.txt` (SHA-256), never require administrator rights, and never change your PATH or shell profile. If the install directory is not on PATH, they print the line to add.

### Manual installation

Download the archive for your platform from [Releases](https://github.com/wazp/webdx/releases) (`webdx_<version>_<os>_<arch>.tar.gz`, or `.zip` on Windows; `linux`, `darwin`, `windows` x `amd64`, `arm64`), check it against `checksums.txt` (`sha256sum -c --ignore-missing checksums.txt`, or `Get-FileHash` in PowerShell), and put the `webdx` binary anywhere on your PATH. On macOS, a binary downloaded with a browser may need `xattr -d com.apple.quarantine webdx`; the install script avoids this.

### From source (any OS with Go 1.27+)

```bash
go install github.com/wazp/webdx/cmd/webdx@latest
```

This installs into `$(go env GOPATH)/bin`. From a checkout: `go build -o ~/.local/bin/webdx ./cmd/webdx`.

### Updating

Rerun the install script (or `go install ...@latest`). It replaces the binary in place.

### Uninstall

```bash
sh install.sh --uninstall            # or: rm ~/.local/bin/webdx
```

```powershell
.\install.ps1 -Uninstall             # or: Remove-Item "$env:LOCALAPPDATA\Programs\webdx\webdx.exe"
```

The scripts only remove the file if it is webdx. webdx writes no other files, caches or settings.

### Shell completion

```bash
webdx completion bash > ~/.local/share/bash-completion/completions/webdx
webdx completion zsh > "${fpath[1]}/_webdx"
webdx completion fish > ~/.config/fish/completions/webdx.fish
```

```powershell
webdx completion powershell | Out-String | Invoke-Expression   # add to $PROFILE to persist
```

## Quick start

```bash
webdx headers https://example.com
webdx cache https://example.com/assets/main.css
webdx redirects http://example.com
webdx check https://example.com / /rss/ /sitemap.xml /robots.txt
webdx compare https://staging.example.com https://example.com
webdx timing https://example.com --requests 5
webdx security https://example.com
webdx compression https://example.com
webdx assets https://example.com --type css --plain
webdx sitemap https://example.com
webdx conditional https://example.com/assets/app.css
webdx cert example.com
```

## Commands

### `webdx headers <url>`

Shows the response status and useful headers (content type and length, caching, validators, Location, Server, Alt-Svc) plus any CDN headers present.

| Flag | |
|---|---|
| `--all` | show every response header, sorted by name |
| `--head` | send HEAD instead of GET |
| `-L`, `--follow` | follow redirects and show the final response |
| `--max-redirects N` | redirect limit with `--follow` (default 10, max 50) |

### `webdx cache <url>`

Makes consecutive GET requests (2 by default) and compares caching headers side by side: Cache-Control, Age, ETag, Last-Modified, Expires, Vary, CF-Cache-Status, X-Vercel-Cache, Cache-Status (RFC 9211), X-Cache, X-Cache-Hits, Via and other CDN headers. Changed headers are highlighted and a conclusion is drawn only from what the headers show. If the CDN exposes no cache status, webdx says caching could not be determined.

```text
$ webdx cache https://example.com/assets/main.css
URL: https://example.com/assets/main.css
CDN: Cloudflare

Header           Request 1                            Request 2
──────────────────────────────────────────────────────────────────────
Status           200                                  200
Cache-Control    public, max-age=31536000, immutable  public, max-age=31536000, immutable
Age              -                                    1
ETag             "css-v1"                             "css-v1"
CF-Cache-Status  MISS                                 HIT

Result: CDN cache hit on subsequent request (CF-Cache-Status: MISS then HIT).
```

| Flag | |
|---|---|
| `-n`, `--requests N` | number of requests, 1 to 20 (default 2) |
| `--interval D` | pause between requests, e.g. `2s` (max `1m`) |
| `--reuse` | reuse the connection (default is a fresh connection per request) |
| `--asset` | fetch the HTML page, pick a same-origin static asset (fingerprinted CSS/JS preferred), print its URL and test that instead |

No cache-busting parameters are ever added. Requests send a browser-like `Accept-Encoding: gzip, deflate, br, zstd` so CDN cache keys match real traffic; override with `-H "Accept-Encoding: identity"`.

### `webdx redirects <url>`

Follows a redirect chain one request at a time and shows each hop, its status, the raw Location and the resolved next URL. Relative Locations are resolved per RFC 3986. Loops and over-long chains stop cleanly with exit code 1, and HTTPS to HTTP downgrades are flagged. Informational 1xx responses (such as 103 Early Hints) are never treated as hops.

### `webdx check <base-url> [path...]`

Checks many paths against a base URL without following redirects and prints a compact status and Location table.

```bash
webdx check https://example.com --file paths.txt
webdx check https://example.com --compare https://staging.example.com --file paths.txt
```

`paths.txt` holds one path per line with optional expectations; mismatches exit 1:

```text
# path               expected-status  expected-location
/                    200
/old-blog/           301              /blog/
/products?id=7       301              /products/widget
/robots.txt
```

With `--compare`, both environments are shown side by side. Same-origin redirect locations are compared as paths, so `staging → /new` and `production → /new` match. Status or Location mismatches exit 1. Full URLs in a paths file are rebased onto each base URL.

| Flag | |
|---|---|
| `-f`, `--file F` | read paths from a file (`-` for stdin) |
| `--compare URL` | second base URL |
| `--concurrency N` | parallel requests, 1 to 16 (default 4) |
| `--head` | send HEAD instead of GET |

### `webdx compare <url-a> <url-b>`

Compares two URLs side by side: status, redirect Location, Content-Type, Content-Encoding, Cache-Control, Vary, CDN and cache status, CDN cache-control headers, all security headers, ETag, Last-Modified, body size, TTFB and total time. Differences are split into **significant** (status, redirects, content type, encoding, caching and security policy) and **often expected** (validators, size, timing, CDN identifiers). Differences never change the exit code. `-L` compares final responses after redirects.

### `webdx assets <url>`

Parses the page with a real HTML parser and lists directly referenced stylesheets, scripts, images (including `srcset` and `<picture>` candidates), icons, media, video posters, preloads and modulepreloads. URLs are resolved against the final URL or `<base href>` and deduplicated in document order.

| Flag | |
|---|---|
| `-t`, `--type T` | filter: `css`, `js`, `image`, `font`, `icon`, `media`, `other` (repeatable or comma-separated) |
| `--same-origin` | only assets on the page's origin |

`--plain` prints one URL per line. JavaScript is not executed and CSS is not parsed, so dynamically loaded resources, CSS backgrounds and most fonts are not found (fonts appear only when preloaded).

### `webdx timing <url>`

Measures DNS lookup, TCP connect, TLS handshake, server wait (TTFB) and content transfer with Go's `httptrace`. Both individual phase durations and curl-style cumulative offsets (`time_namelookup` through `time_total`) are shown. Phases that did not occur (DNS for IP addresses, TLS over HTTP, connect and TLS on a reused connection) show as `-` and as `null` in JSON. With `-n N` (max 20), min, average, median and max of total time and TTFB are reported. This is network timing from your machine, not a substitute for browser performance testing or Core Web Vitals.

| Flag | |
|---|---|
| `-n`, `--requests N` | number of requests, 1 to 20 (default 1) |
| `--interval D` | pause between requests |
| `--reuse` | reuse the connection, to see warm-connection timings |

### `webdx security <url>`

Reviews Content-Security-Policy (and Report-Only), Strict-Transport-Security, X-Content-Type-Options, X-Frame-Options, Referrer-Policy, Permissions-Policy and the Cross-Origin-Opener/Embedder/Resource-Policy headers. Each is marked `ok`, `info`, `missing` or `review` with a one-line explanation, for example CSP `'unsafe-inline'` without nonces, short HSTS `max-age`, obsolete `ALLOW-FROM`, or cookies missing `Secure`/`HttpOnly`/`SameSite`. There is no score: missing headers are not necessarily vulnerabilities. Redirects are followed unless `--no-follow` is given. This is a passive review of response headers, not a vulnerability scanner.

### `webdx compression <url>`

Requests the URL with `Accept-Encoding` set to `identity`, `gzip`, `br` and `zstd` in turn and reports the Content-Encoding actually returned, the transferred (encoded) body size and savings against the identity response. Bodies are never decoded, so sizes are what went over the wire. Notes flag unsupported encodings, servers that compress even for `identity`, a missing `Vary: Accept-Encoding`, text content that is never compressed, and already-compressed formats (images, video, WOFF2, archives) where compression is not expected.

### `webdx sitemap <url>`

Discovers sitemaps from `robots.txt` `Sitemap:` lines and the conventional `/sitemap.xml` and `/sitemap_index.xml`, fetches each, and reports availability, type (`urlset` or `sitemapindex`) and entry counts. Child sitemaps of an index are fetched too, up to `--max-sitemaps` (default 50, max 500). Gzipped `.xml.gz` files and plain-text sitemaps are supported; an HTML page served at a sitemap URL (a soft 404) is reported as such. Pass a sitemap URL instead of the site root to inspect one file.

The site is never crawled. Listed URLs are requested only with `--check-urls`, and only the first `--limit` of them (default 20, max 1000), without following redirects; anything other than 200 exits with code 1. If no sitemap is available, the exit code is also 1.

XML is parsed with `encoding/xml`, namespace-agnostic and UTF-8 only; only `<loc>` and `<lastmod>` are read. Image, video and news extensions are ignored.

### `webdx conditional <url>`

Fetches the URL, then sends two separate conditional GETs: `If-None-Match` with the ETag exactly as received (weak `W/` prefix and quotes preserved) and `If-Modified-Since` with the Last-Modified value. Each result is shown as 304 Not Modified, a full response or another status, with an explanation: an ETag that changes between requests (different servers or changed content), a validator the origin or CDN ignores, unquoted ETags or invalid dates. A 200 is not automatically wrong: the resource may have changed or the server may not support that validator. Redirects are followed for the initial request unless `--no-follow` is given.

### `webdx cert <host[:port] | url>`

Connects with TLS and shows the certificate presented for the hostname: subject, issuer, SANs, validity, days until expiry, key, SHA-256 fingerprint and chain, plus whether it verifies against the system roots (or `--ca-cert`). The chain is shown even when verification fails. Accepts `example.com`, `example.com:8443` or a URL.

| Flag | |
|---|---|
| `--sni NAME` | server name for SNI and verification (e.g. when the target is an IP) |
| `--resolve host:port:addr` | connect to a specific IP, typically the origin behind a CDN |
| `--warn-days N` | exit 1 if the certificate expires within N days |
| `--ca-cert FILE` | trust an extra CA |

Behind a CDN or reverse proxy you see the edge certificate, not the origin's. `webdx cert example.com --resolve example.com:443:<origin-ip>` shows the origin's certificate while keeping SNI and verification for `example.com`. `cert` always connects directly and ignores proxy environment variables.

### Common flags

| Flag | |
|---|---|
| `--json` | machine-readable JSON on stdout |
| `--plain` | tab-separated output, no colors or decoration |
| `--no-color` | disable colors (also `NO_COLOR=1`; colors are off automatically when piped) |
| `-v`, `--verbose` | connection details on stderr |
| `--timeout D` | whole-request timeout (default `30s`) |
| `--connect-timeout D` | TCP connect and TLS handshake timeout (default `10s`) |
| `-k`, `--insecure` | skip TLS verification, always announced on stderr and in JSON |
| `--ca-cert FILE` | trust an extra CA bundle (internal or staging CAs) |
| `-H`, `--header "Name: value"` | extra request header, repeatable (e.g. basic auth for a protected staging site) |
| `--user-agent UA` | override the default `webdx/<version>` |
| `--resolve host:port:addr` | connect to a specific IP while keeping Host and SNI, like curl `--resolve` |
| `--no-proxy` | ignore `HTTP_PROXY`/`HTTPS_PROXY` |
| `--http1.1` | disable HTTP/2 |
| `--show-sensitive` | show cookie values instead of `[redacted]` |

`Authorization` and `Proxy-Authorization` values are never printed. `Set-Cookie` values are redacted by default, and passwords in URLs are shown as `xxxxx`.

## Exit codes

| Code | Meaning |
|---|---|
| 0 | Completed. Any HTTP status, including 4xx and 5xx, is a valid result. |
| 1 | Completed, but an explicit check failed: `check` expectation or compare mismatch, redirect loop or limit reached, `cert` verification failure or `--warn-days`, no sitemap available, a `sitemap --check-urls` URL not returning 200, `cache --asset` finding no asset. |
| 2 | Usage error: bad flags, invalid or unsupported URL, unreadable input file. |
| 3 | Transport failure on at least one request (DNS, connect, TLS, timeout, proxy). |
| 4 | Internal error. |

When several apply, the most severe wins (2 > 4 > 3 > 1 > 0).

## JSON output

Every `--json` document is a single object with `schema_version`, `tool`, `version`, `command` and `insecure`, followed by command-specific fields. Header names are lowercase, durations are milliseconds, and absent values are `null` rather than missing. Transport failures appear as `"error": {"kind": "dns|connect|tls|timeout|proxy|canceled|other", "message": "..."}` with `"status": null`. Breaking schema changes bump `schema_version`.

```bash
webdx redirects http://example.com --json | jq -r .final_url
```

## Workflows

**Unexpected CDN caching.** Run `webdx cache <url> --requests 3`. A MISS that never turns into HIT plus a `private`, `no-store` or `Set-Cookie` note usually explains it. `webdx cache <page> --asset` checks that fingerprinted assets are cached while `webdx cache <page>` confirms the HTML stays fresh. To test the origin directly, bypass the CDN with `--resolve example.com:443:<origin-ip>`.

**Staging vs production.** `webdx compare https://staging.example.com/ https://example.com/` shows header, caching and security policy differences for one page; `webdx check https://example.com --compare https://staging.example.com --file paths.txt` lists every status or redirect difference; add `-H "Authorization: Basic ..."` if staging is protected.

**Website migration.** Keep a `paths.txt` of legacy URLs with expected statuses and targets, then run `webdx check https://new.example.com -f paths.txt` before and after DNS cutover. Before cutover, point at the new server with `--resolve`.

**Legacy redirects.** `webdx redirects http://old.example.com/page` shows every hop, so you can spot chains (http → https → www → final) that should be a single 301.

**Compression problems.** `webdx compression <url>` shows which encodings the server actually honors and the real transferred sizes. If HTML or JS shows "never compressed", check the origin or CDN compression settings for that content type; a missing `Vary: Accept-Encoding` explains caches serving the wrong encoding.

**Security headers.** `webdx security <url>` before and after a header change, or `webdx compare` across environments to confirm the CSP and HSTS deployed to staging match production.

**Slow responses.** `webdx timing <url> -n 5` separates DNS, connect, TLS and server time. A large server wait points at the origin or a cache miss; compare `--reuse` runs to see the cost of new connections.

**Conditional requests.** `webdx conditional <url>` on HTML and on a fingerprinted asset. If `If-None-Match` gets a 200 with a changed ETag on every run, servers behind a load balancer are likely generating different ETags (a common IIS and multi-instance issue); if the ETag matches but the response is still 200, the origin or CDN ignores the validator.

**Certificates.** `webdx cert example.com --warn-days 21` in a scheduled CI job warns before expiry. Compare `webdx cert example.com` with `webdx cert example.com --resolve example.com:443:<origin-ip>` to check the origin certificate behind a CDN, which matters for Full (strict) TLS modes.

**Sitemaps after a migration.** `webdx sitemap https://example.com --check-urls --limit 100` confirms the sitemap is reachable and that listed URLs return 200 rather than redirects to the new structure.

**In CI.** `webdx check "$DEPLOY_URL" -f smoke-paths.txt --plain` fails the job on any expectation mismatch (exit 1) or unreachable host (exit 3).

```yaml
- name: Verify deployment
  run: |
    curl -fsSL https://raw.githubusercontent.com/wazp/webdx/main/install.sh | sh -s -- --version v0.1.0
    ~/.local/bin/webdx check "$DEPLOY_URL" -f smoke-paths.txt
    ~/.local/bin/webdx cert "$DEPLOY_HOST" --warn-days 14
```

## Shell quoting

Always quote URLs that contain `?` or `&`. Single quotes work in both Bash and PowerShell:

```bash
webdx headers 'https://example.com/search?q=a&page=2'
```

In Bash an unquoted `&` backgrounds the command and `?` may glob; in PowerShell an unquoted `&` is a parse error. In PowerShell, use single quotes when a URL contains `$` so it is not expanded as a variable, and note that cmd.exe needs double quotes instead (`"https://example.com/?a=1&b=2"`). Header values with spaces need quoting in every shell: `-H 'Authorization: Basic dXNlcjpwYXNz'`.

## Known limitations

- Header order and original header-name casing are not preserved (Go's HTTP client canonicalizes names; HTTP/2 lowercases them). `--all` sorts by name.
- HTTP/3 is not supported; `Alt-Svc` is reported but requests use HTTP/2 or HTTP/1.1.
- Body sizes are the encoded (on-the-wire, de-chunked) body bytes, not including TLS or HTTP framing.
- On Windows, Go's clock has coarser resolution (around 0.5 to 1 ms or worse), so very fast phases in `timing` and `compare` can show as 0 ms.
- `sitemap` reads UTF-8 XML only and does not validate against the sitemap schema.
- `cert` shows the presented chain; it does not check revocation (OCSP/CRL) or Certificate Transparency.
- `assets` parses static HTML only: no JavaScript execution, no CSS parsing.
- `compression` cannot verify that br or zstd bodies are valid; it measures what was sent.
- Cookies are not carried between redirect hops (same as curl without a cookie jar), so cookie-dependent redirect flows can look like loops.
- With a proxy configured, connect and TLS timings describe the connection to the proxy.

## Development

See [AGENTS.md](AGENTS.md) for conventions. Before pushing, run the same checks CI runs:

```bash
scripts/check.sh          # gofmt, vet, staticcheck, govulncheck, shellcheck, race tests
scripts/check.sh --fast   # skip govulncheck and the race detector
```

To run it automatically on every `git push` (skip once with `--no-verify`):

```bash
git config core.hooksPath .githooks
```

The script needs bash (Git Bash on Windows) and Go; shellcheck is optional locally. CI then runs lint, tests on Linux, macOS and Windows, and a cross-build for every pull request and push to `main` (docs-only changes are skipped). Installer tests run only when the install scripts, GoReleaser config or their workflow change, and on `main`.

## License

[MIT](LICENSE)
