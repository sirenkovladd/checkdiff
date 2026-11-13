# AGENTS.md

`checkdiff` polls URLs and files on a schedule and publishes to
[ntfy.sh](https://ntfy.sh) when something changes. One Go binary,
per-source goroutines, hot-reloadable TOML, small embedded web UI.

- User-facing docs: [`README.md`](README.md)
- **Operating the deployed instance** (server URL, API, source
  swaps, troubleshooting): [`docs/operating.md`](docs/operating.md)

## Layout

```
main.go       entry point (flags, signals, wiring)
source/       Fetcher interface + one file per type
check/        fetch → diff → notify decision
state/        diff baseline per source
daemon/       per-source goroutine supervisor, Reload, TriggerNow
config/       TOML load/write, first-run generator, fsnotify watcher
webapi/       HTTP server: JSON API + web UI
notify/       ntfy publisher
schedule/     Go duration + 5-field cron parser
template/     URL {{...}} substitution
webui/        embedded static UI (index.html, app.js, style.css)
cmd/probe/    URL/fetcher probe CLI (see docs/operating.md)
scripts/      checkdiff-api — operate the deployed daemon
```

## Task routing

- **Config, ops, or "why is this source failing"?** Stop here.
  Read [`docs/operating.md`](docs/operating.md). Do not read
  `source/*.go`; nothing under `source/` needs to change for a
  configuration fix.
- **Adding or changing a fetcher?** Read the section below, then
  `source/amazon.go` as the canonical example (session cookies,
  referer plumbing, single-value HTML).

## Adding a new source type

Each type is one file in `source/` implementing `Fetcher`
(`Type`, `Fetch`, `Validate`, `Format`). Then:

1. One-line entry in the `registry` map, `source/source.go`.
2. Type-specific fields on `Source` (`source/source.go`), with
   `omitempty` so existing configs keep loading.
3. `renderTypeFields` in `webui/web/app.js` and the `<select>` in
   `webui/web/index.html`.
4. A `case` in `handleSourceContent`, `webapi/webapi.go`.
5. A row in the source-type table in `README.md` plus a worked
   TOML example, and the same row in `docs/operating.md`.
6. `source/<name>_test.go` — follow `source/format_test.go` and
   `source/source_test.go` (httptest, `t.Run`, table-driven).

Fetchers that scrape a page should check whether the response is a
bot-protection page before reporting "no matching elements" — see
the fingerprints in `cmd/probe/main.go`.

## Building, testing, linting

```sh
make build           # ./bin/checkdiff
go test ./...        # ~300 tests, ~1s
go vet ./...         # must be clean
gofmt -l .           # no output = nothing to reformat
```

CI (`.github/workflows/ci.yml`) runs the same four on every push
and PR. Run them before delivering.

## Commits

- Imperative subject ("Add X", not "Added X").
- Body explains the why; the diff shows the what.
- New source type PRs include the `README.md` + `docs/operating.md`
  table rows in the same commit.

## Deploying

```sh
./deploy.sh
```

Builds for `linux/amd64`, scp's to the `luiscup` SSH alias, and
restarts the systemd user service. It does **not** touch the
server's config — manage that through the API
([`docs/operating.md`](docs/operating.md)).
