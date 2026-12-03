# webdx

Read-only web diagnostics from the command line: response headers, CDN caching, redirect chains, multi-path deployment checks, environment comparison, asset discovery, request timing, security headers and compression. One native binary for Linux, macOS and Windows that works the same in Bash, Zsh, Fish and PowerShell, with stable JSON output and predictable exit codes for scripts, CI and coding agents.

> **Status:** Phase 2 of 3. `headers`, `cache`, `redirects`, `check`, `assets`, `compare`, `timing`, `security` and `compression` are implemented. `sitemap`, `conditional` and `cert` are planned.

Every request webdx makes is a diagnostic GET (or HEAD when asked). It never submits forms, modifies remote resources, stores response bodies or runs security scans.

## Installation

webdx is a single static binary with no runtime dependencies (no curl, OpenSSL, jq, Python or Node.js).

### From source (any OS with Go 1.27+)

```bash
go install github.com/wazp/webdx/cmd/webdx@latest
```

This installs into `$(go env GOPATH)/bin`, which needs to be on your `PATH`.

### Local build from a checkout

```bash
go build -o ~/.local/bin/webdx ./cmd/webdx
```

```powershell
go build -o "$env:LOCALAPPDATA\Programs\webdx\webdx.exe" ./cmd/webdx
```

Prebuilt release binaries, `install.sh` and `install.ps1` arrive with the first tagged release (Phase 3). None of the install methods require administrator rights or modify your shell profile.

### Uninstall

Delete the binary: `rm ~/.local/bin/webdx` (or `$(go env GOPATH)/bin/webdx`), or on Windows `Remove-Item "$env:LOCALAPPDATA\Programs\webdx\webdx.exe"`. webdx writes no other files.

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
| 1 | Completed, but an explicit check failed: `check` expectation or compare mismatch, redirect loop, redirect limit reached. |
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

**In CI.** `webdx check "$DEPLOY_URL" -f smoke-paths.txt --plain` fails the job on any expectation mismatch (exit 1) or unreachable host (exit 3).

## Shell quoting

Always quote URLs that contain `?` or `&`. Single quotes work in both Bash and PowerShell:

```bash
webdx headers 'https://example.com/search?q=a&page=2'
```

In Bash an unquoted `&` backgrounds the command and `?` may glob; in PowerShell an unquoted `&` is a parse error.

## Known limitations

- Header order and original header-name casing are not preserved (Go's HTTP client canonicalizes names; HTTP/2 lowercases them). `--all` sorts by name.
- HTTP/3 is not supported; `Alt-Svc` is reported but requests use HTTP/2 or HTTP/1.1.
- Body sizes are the encoded (on-the-wire, de-chunked) body bytes, not including TLS or HTTP framing.
- `assets` parses static HTML only: no JavaScript execution, no CSS parsing.
- `compression` cannot verify that br or zstd bodies are valid; it measures what was sent.
- Cookies are not carried between redirect hops (same as curl without a cookie jar), so cookie-dependent redirect flows can look like loops.
- With a proxy configured, connect and TLS timings describe the connection to the proxy.

## Development

See [AGENTS.md](AGENTS.md) for conventions. In short:

```bash
go test -race ./...
go vet ./...
go -C tools build -o ../.bin/ honnef.co/go/tools/cmd/staticcheck golang.org/x/vuln/cmd/govulncheck
./.bin/staticcheck ./...
./.bin/govulncheck ./...
```
