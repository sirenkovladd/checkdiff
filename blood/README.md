# checkdiff in Blood (experimental branch)

A rewrite of the checkdiff daemon and HTTP server in
[Blood](https://blood-lang.org/) 0.0.27. It lives on the
`blood-rewrite` branch only; **do not merge or deploy it yet**.
See [`COMPARISON.md`](COMPARISON.md) for measurements and parity.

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
The resulting static binary has been smoke-tested on `luiscup`
(Linux 5.15 x86-64): API/UI, source checks, trigger, and ntfy
notification all pass.

`PoolTasks` width defaults to the CPU count; set `BLOOD_THREADS=N` when
checking more sources concurrently than CPUs.

## What is ported

- TOML config load/write, defaults, and first-run generation (0600
  file with a random 32-byte base64url token, logged to stderr like Go).
- JSON state load/write (v2), v1 migration, legacy html-id dropping,
  startup + hot-reload orphan pruning, top-level `last_run` update on
  shutdown, and `github_trending` sliding-TTL seen cache.
- Schedule parsing (durations and 5-field cron via the `schedule`
  package), URL templates.
- HTTP API: `/api/overview`, `/api/state`, `/api/config`, sources CRUD,
  source content, trigger run, settings, token rotation; static UI
  assets; bearer/`?token=` auth.
- ntfy publishing and diff notifications (list, value-change, page,
  GitHub file, trending, Amazon, parcel).
- Source types: `json`, `json_value`, `html`, `page_llm` (LLM
  summarizer via OpenAI chat / OpenAI Responses / Anthropic, env or
  file API key, per-source model/prompt, `NO_MEANINGFUL_CHANGE`
  suppression, static fallback), `github_file` (via `gh`, with `-gh` /
  `--gh` override), `github_trending`, `costco`, `parcel`, `amazon`
  (browser headers, cookies, interstitial clearance, milestone parser,
  availability/title fallback), `nfvl`, and `track17` (cookie-auth list
  + detail APIs, newest-first event sort, fallback to list row).
- Hot reload: 1 s polling watcher applies source and settings changes
  live, prunes removed-source state, and gracefully drains/rebinds
  `web.listen` (via file edits or Settings API).
- CLI: `-config`, `-state`, `-gh`, `-v` (fetch/result/error logs).
- Linux cross-compile via `build-linux.sh`.

## Real deployment validation

Validated against copies of the live `luiscup` config and state on
2026-12-30 (17 sources, 10 enabled): all sources loaded and all enabled
sources triggered with zero errors, saving state v2 with an updated
`last_run` while production config/state stayed untouched. This caught
and fixed missing redirect-following on HTTP fetches; see
[`COMPARISON.md`](COMPARISON.md) for details.

## Known gaps / differences from Go

- **Concurrency model:** a background scheduler task dispatches due
  sources on `PoolTasks` worker threads (`scope`/`fork`), so checks run
  in parallel and HTTP stays responsive. Unlike Go's one goroutine per
  source, checks run in batches bounded by `PoolTasks` width
  (`BLOOD_THREADS`, default CPU count), and the dispatcher waits for its
  batch before the next round. State is flushed once per batch instead
  of per source.
- **Parsers:** Amazon and HTML scanning use heuristic scanners rather
  than Go's `golang.org/x/net/html` DOM parser; current fixtures and
  live-shaped markup match, but future markup changes could parse
  differently. `track17` detail failures still fall back to the list
  row.
- **Config hot reload:** uses 1 s polling instead of fsnotify;
  `web.listen` changes drain and rebind after up to ~0.2 s tick +
  0.5 s drain.
- **Clearing the web token at runtime** stops Go's HTTP server; Blood's
  listener stays up and denies auth until the token is set again
  (config reload re-enables access).
- **LLM env vars:** the process environment is captured at startup, so
  the snapshot includes every variable present then (matching what a
  running process can see; Go also cannot observe variables exported
  into a shell after the process started).
- **Blood caveats:** pre-alpha 0.0.27 with unaudited TLS/crypto; not
  deployed or merged.

## Benchmarks

`bench_compare.py` runs both binaries against the same local fixture
(12 sources) and writes JSON; `bench_startup.py` measures startup/first
check medians over alternating trials; `bench_slow.py` measures startup
and API latency while 8 slow sources check. Results are in
[`COMPARISON.md`](COMPARISON.md).
