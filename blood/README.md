# checkdiff in Blood (experimental branch)

A partial rewrite of the checkdiff daemon and HTTP server in
[Blood](https://blood-lang.org/) 0.0.27. It lives on the
`blood-rewrite` branch only; **do not merge or deploy it yet**.
See [`COMPARISON.md`](COMPARISON.md) for measurements and gaps.

## Build, test, run

```sh
export PATH="$HOME/.local/blood:$PATH"
cd blood
blood check
blood test
blood lint
blood build --release -o ../bin/checkdiff-blood
../bin/checkdiff-blood -config /tmp/checkdiff/config.toml -state /tmp/checkdiff/state.json
```

The web UI assets are generated into `assets.blood` from `../webui/web`
by `gen_assets.py`; rerun it after changing the UI:

```sh
python3 blood/gen_assets.py
```

## What is ported

- TOML config load/write, JSON state load/write (v2 shape), schedule
  parsing (durations and 5-field cron via the `schedule` package),
  URL templates.
- HTTP API: `/api/overview`, `/api/state`, `/api/config`, sources CRUD,
  source content, trigger run, settings, token rotation; static UI
  assets; bearer/`?token=` auth.
- ntfy publishing and diff notifications (list, value-change, page,
  GitHub file, trending, Amazon, parcel).
- Source types: `json`, `json_value`, `html` (small HTML scanner),
  `page_llm` (static from/to fallback; no LLM call), `github_file`
  (via `gh api`), `github_trending`, `costco`, `parcel`, and a
  simplified `amazon`.

## Known gaps / differences from Go

- **Concurrency model:** a background scheduler task sleeps until a
  source is due, then forks one Blood task per due source on
  `PoolTasks` worker threads (via `scope`/`fork` and `std.tasks`), so
  checks run in parallel and HTTP stays responsive. Unlike Go's one
  goroutine per source, checks run in batches bounded by `PoolTasks`
  width and the dispatcher waits for its batch before taking the next
  round.
- **`page_llm`** has no LLM summarizer; it always sends the truncated
  old → new fallback. `amazon` is simplified (availability/aria-label
  extraction; no interstitial bot-check handshake or detailed
  milestone parser). `track17` detail-endpoint failures fall back to
  the list row; event sorting is not implemented.

- **Config hot reload:** edits made through the API take effect
  immediately, but manual changes to `config.toml` while running are
  not watched (Go uses fsnotify). Changing `web.listen` via settings
  does not rebind the listener.
- **First-run generation:** missing `config.toml` is an error instead
  of auto-generating a starter config/token.
- **State handling:** no v1 migration, orphan-state pruning on config
  load, or `last_run` top-level update; the trending seen-cache is
  replaced by a plain current-set baseline (no sliding TTL).
- **CLI:** supports `-config`, `-state`, `-v` (verbose parsed but no
  per-fetch logs); no `-gh` path flag or auto-discovery beyond `PATH`.
- **Build:** Linux cross-compilation failed on the macOS host at the
  linker step (no Linux `clang`/sysroot configured), so only the macOS
  arm64 binary was measured. Blood's TLS/crypto is pre-alpha and
  unaudited.

## Benchmarks

`bench_compare.py` runs both binaries against the same local fixture
(12 sources) and writes JSON; `bench_slow.py` measures startup and API
latency while 8 slow sources check. Results are in
[`COMPARISON.md`](COMPARISON.md).
