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

Linux cross-compile (needs zig 0.17.x, installed by mise or on PATH;
defaults to a static musl x86-64 binary):

```sh
cd blood
./build-linux.sh /tmp/checkdiff-blood-linux
```

`build-linux.sh` wraps `zig cc` as the cross-linker because Blood's
`linux-x64` target otherwise invokes a host Linux clang/sysroot that does
not exist on macOS. Set `ZIG_TARGET=x86_64-linux-gnu` for a glibc build.

`PoolTasks` width defaults to the CPU count; set `BLOOD_THREADS=N` when
checking more sources concurrently than CPUs.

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
  `page_llm` (LLM summarizer via OpenAI chat / OpenAI Responses /
  Anthropic with env or file API key, per-source prompt/model override,
  `NO_MEANINGFUL_CHANGE` suppression, and static from/to fallback),
  `github_file` (via `gh api`), `github_trending`, `costco`, `parcel`,
  `amazon` (browser headers, session cookies, interstitial clearance
  handshake, delivery milestone parser, product availability/title
  fallback), `nfvl`, and `track17` (cookie-auth list + detail APIs).
- Config hot reload: a background poll checks `config.toml` every
  second and applies source/setting changes live, pruning state for
  removed sources. API writes take effect immediately.
- State changes from checks are batched and flushed once per scheduler
  batch; API mutations (add/update/delete/settings) persist immediately.

## Known gaps / differences from Go

- **Concurrency model:** a background scheduler task sleeps until a
  source is due, then forks one Blood task per due source on
  `PoolTasks` worker threads (via `scope`/`fork` and `std.tasks`), so
  checks run in parallel and HTTP stays responsive. Unlike Go's one
  goroutine per source, checks run in batches bounded by `PoolTasks`
  width (`BLOOD_THREADS`, default CPU count) and the dispatcher waits
  for its batch before taking the next round. State is flushed once per
  batch rather than per source.
- **`amazon`** matches the Go parser for product availability/title
  and delivery milestones, and clears the `validateCaptcha`
  interstitial with cookies/query inputs; edge cases in Amazon markup
  changes may still differ from Go's full DOM walker.
- **`track17`** detail-endpoint failures fall back to the list row;
  event sorting is not implemented.
- **Config hot reload:** manual edits to `config.toml` are picked up by
  1 s polling (not fsnotify). Changing `web.listen` via settings or
  editing it in the file does not rebind the listener until restart.
- **First-run generation:** missing `config.toml` is an error instead
  of auto-generating a starter config/token.
- **State handling:** no v1 migration or orphan-state pruning on config
  load (hot reload prunes removed sources); `last_run` top-level update
  is not written; the trending seen-cache is replaced by a plain
  current-set baseline (no sliding TTL).
- **Config/LLM env snapshots:** environment variables for LLM keys are
  captured at startup, so exporting a new key env var requires a
  restart; config-file changes (including an API key file path) reload
  live.
- **CLI:** supports `-config`, `-state`, `-v` (verbose parsed but no
  per-fetch logs); no `-gh` path flag or auto-discovery beyond `PATH`.
- **Linux build:** cross-compiles to a static musl x86-64 ELF with
  `build-linux.sh`, but has not been run on a Linux machine on this
  host. Blood's TLS/crypto is pre-alpha and unaudited.

## Benchmarks

`bench_compare.py` runs both binaries against the same local fixture
(12 sources) and writes JSON; `bench_startup.py` measures startup/first
check medians over alternating trials; `bench_slow.py` measures startup
and API latency while 8 slow sources check. Results are in
[`COMPARISON.md`](COMPARISON.md).
