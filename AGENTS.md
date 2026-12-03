# AGENTS.md

Guidance for coding agents and contributors working on webdx.

## What this is

A single Go binary (`webdx`) with one subcommand per diagnostic. Every network operation is read-only: GET by default, HEAD only when the user asks. Never add anything that submits forms, sends request bodies, writes remote state, crawls a site unbounded or performs intrusive scanning.

## Layout

```
cmd/webdx/              main: os.Exit(cli.Execute(...))
internal/cli/           cobra commands, one file per command (+ cli_test.go)
internal/httpclient/    Client.Do (one request), Client.Follow (redirect chain), timing, error classification
internal/target/        URL normalization, resolution, display/redaction
internal/headerset/     header groups, CDN detection, cache-status parsing, redaction
internal/htmlassets/    HTML asset extraction (golang.org/x/net/html, never regex)
internal/sitemap/       sitemap, sitemap index, text sitemap and robots.txt parsing (encoding/xml)
internal/certinfo/      TLS handshake, chain capture and separate verification for `cert`
internal/output/        Printer (human/plain/JSON), tables, color detection (Windows VT isolated in color_windows.go)
internal/exitcode/      exit code constants and precedence
internal/testutil/      httptest fixture routes used by all tests
internal/cmd/fixture/   dev-only fixture server for smoke-testing the built binary
tools/                  separate module pinning staticcheck, govulncheck, goreleaser
install.sh, install.ps1 release installers (checksum-verified, no admin, no PATH edits)
.github/workflows/      ci.yml (lint, tests on 3 OSes, cross-build, installer tests), release.yml (tags)
```

## Rules that keep the tool trustworthy

- **Never use `http.DefaultClient` or `http.Get`.** Go through `httpclient.Client`; it disables automatic redirects and transparent decompression, so sizes and hops are what the server actually sent.
- **HTTP 4xx/5xx are results, not errors.** Only transport failures (`Response.Err != nil`) map to exit code 3.
- **Draw conclusions only from observed headers.** If something cannot be determined, say so. Do not treat different ETags, sizes or timings as problems.
- **Redact by default.** Use `headerset.Redact`/`Values`/`JoinRedacted` for anything printed. Never print `Authorization` or `Proxy-Authorization`. Use `target.Display` for URLs (it hides passwords).
- **Bound everything.** Repeated requests (`MaxRequests`), redirects (`HardMaxRedirects`), paths, concurrency and body reads all have caps. New loops over the network need one too.
- **No persistent writes.** Bodies stay in memory and are discarded.
- **TLS is verified by default.** `--insecure` must always produce the stderr warning (done in `app.client`) and `"insecure": true` in JSON.

## Adding a command

1. Create `internal/cli/<name>.go` with `func (a *app) <name>Cmd() *cobra.Command` and register it in `root()`.
2. Declare a `netFlags` value and call `n.register(cmd)` (plus `n.registerReuse(cmd)` if repeated requests make sense, or `n.registerTLS(cmd)` for raw TLS commands like `cert`). Only add flags that make sense for the command. Reuse existing flag names: `--requests/-n`, `--interval`, `--max-redirects`, `-L/--follow` (opt in) or `--no-follow` (opt out, when following is the sensible default), `--limit`, `--concurrency`.
3. Validate input first; return `usageErr(...)` for anything invalid **before** sending a request.
4. Build a typed result struct that embeds `meta` (`a.meta("<name>", &n)`) with snake_case JSON tags. Use pointers for values that may be absent so they serialize as `null`, and initialize slices to empty, not nil, so they serialize as `[]`.
5. Render three ways from that struct: `a.p.JSON(res)` for `--json`, tab-separated lines for `--plain`, and the human view. Renderers contain no analysis logic.
6. Compute the exit code with `exitcode.Worst(...)` and return `exit(code)`.
7. Commands that parse a page (HTML now, XML later) use `fetchDocument` in `internal/cli/document.go`: it follows redirects, requests gzip only, decodes with a size cap and returns the final URL to resolve against. Use `encoding/xml` or `x/net/html`, never regular expressions.
8. Diagnostics and warnings go to stderr (`a.p.Warnf`, `a.p.Errorf`, `a.p.Verbosef`, `a.reportTransport`), never to stdout.
9. Write a helpful `Long` description and `Example` block; they are the command reference.

## Output conventions

- Human: compact, aligned (`output.Table`), restrained color via `Printer` helpers (`Status`, `Green`, `Yellow`, `Red`, `Dim`, `Bold`, `Cyan`). No banners. `-` for absent values.
- Plain: no color, no box drawing, tab-separated, stable column order, one record per line.
- JSON: one document per invocation, lowercase header names, milliseconds for durations. Bump `SchemaVersion` in `root.go` on breaking changes.
- Colors are decided once in `app.setup()`; never write raw ANSI codes.

## Tests

- Tests must never touch external networks. Use `testutil.Server`, `testutil.TLSServer` (returns a CA file for `--ca-cert`) and `testutil.ClosedPort`; add new routes to `testutil.Handler()`.
- CLI tests run in-process with `run(t, args...)` and assert on exit code, stdout and stderr. Cover: usage errors (exit 2), HTTP error statuses (exit 0), transport failures (exit 3), JSON validity, and absence of ANSI in plain/JSON output.
- Use `clientHook` in `internal/cli` to inject a failing DNS resolver or similar; reset it with `defer`.
- Run before committing: `scripts/check.sh` (CI's lint and test steps with pinned tools; `--fast` for a quick pass). Enable the pre-push hook with `git config core.hooksPath .githooks`.
- CI (`ci.yml`) runs on pull requests and `main` only, skips docs-only changes and cancels superseded PR runs. `installers.yml` runs only when installation files change, and on `main`. Keep new jobs inside these triggers so public-repo Actions usage stays modest.

## Installers

`install.sh` (POSIX sh, must pass `shellcheck -s sh`) and `install.ps1` (PowerShell 5.1 and 7) must stay behaviorally identical: checksum verification against `checksums.txt`, refusal to overwrite or remove a file that does not report `webdx <version>` from `webdx version`, no sudo or admin, no PATH or profile edits. `WEBDX_DOWNLOAD_BASE` plus an explicit version points them at a local mirror; the `installers` CI job uses that with GoReleaser snapshot archives. Keep the archive name template in `.goreleaser.yaml` in sync with both scripts.

## Releasing

Push a `vX.Y.Z` tag. `release.yml` runs the tests and GoReleaser, which creates a **draft** release; review and publish it by hand. Installers resolve "latest" from published releases only.

## Dependencies

Runtime: Go standard library, `spf13/cobra`, `golang.org/x/net` (HTML parsing), `golang.org/x/term`, `golang.org/x/sys`. Justify any new runtime dependency; prefer the standard library. Dev tools live in `tools/go.mod` so they never enter the main module graph.

## Documentation

Update README.md (command reference, workflows, limitations) in the same change as any user-visible behavior. American English spelling, and no em dashes anywhere.

## Commits

Conventional Commits (`feat:`, `fix:`, `docs:`, `test:`, `chore:`), or the ticket key when there is one. No `Co-Authored-By` trailers.
