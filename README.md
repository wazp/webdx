# webdx

Read-only web diagnostics from the command line: response headers, CDN caching, redirect chains and multi-path deployment checks. One native binary for Linux, macOS and Windows that works the same in Bash, Zsh, Fish and PowerShell, with stable JSON output and predictable exit codes for scripts, CI and coding agents.

> **Status:** Phase 1 of 3. `headers`, `cache`, `redirects` and `check` are implemented. `assets`, `compare`, `timing`, `security`, `compression`, `sitemap`, `conditional` and `cert` are planned.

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

**Unexpected CDN caching.** Run `webdx cache <url> --requests 3`. A MISS that never turns into HIT plus a `private`, `no-store` or `Set-Cookie` note usually explains it. To test the origin directly, bypass the CDN with `--resolve example.com:443:<origin-ip>`.

**Staging vs production.** `webdx check https://example.com --compare https://staging.example.com --file paths.txt` lists every status or redirect difference; add `-H "Authorization: Basic ..."` if staging is protected.

**Website migration.** Keep a `paths.txt` of legacy URLs with expected statuses and targets, then run `webdx check https://new.example.com -f paths.txt` before and after DNS cutover. Before cutover, point at the new server with `--resolve`.

**Legacy redirects.** `webdx redirects http://old.example.com/page` shows every hop, so you can spot chains (http → https → www → final) that should be a single 301.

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
