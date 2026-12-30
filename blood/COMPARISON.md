# Go vs Blood comparison

Measured 2026-12-30 on macOS 26.6.2 (arm64), Go 1.27.5, Blood 0.0.27.
Both binaries were built from the `blood-rewrite` branch and run
against the same local fixture.

## Method

`bench_compare.py`: 12 enabled sources (5 × `json`, 3 × `html`,
2 × `json_value`, 2 × `page_llm`) against a local HTTP upstream,
15 s interval, empty state, local ntfy endpoint. Measurements:

- binary size of the release build
- startup until `/api/state` first answers, and until the first
  12-source check round has recorded items (medians from
  `bench_startup.py`: 12 sources, 7 alternating-order trials per
  binary, fresh port and state each trial, upstream in a separate
  process, one discarded warm-up launch per binary)
- idle RSS after the first round
- peak RSS while serving `ab -n 3000 -c 32` on `/api/overview` and
  `ab -n 1500 -c 32` on `/app.js`
- server CPU time from `ps -o time=` (user+sys)
- waiting for the second scheduled round (15 s interval)

`bench_slow.py`: 8 `json` sources whose upstream sleeps 200 ms per
response; a poller hits `/api/overview` every 20 ms.

## Results

| Metric | Go | Blood | Difference |
| --- | ---: | ---: | ---: |
| Binary size (macOS arm64) | 12,172,338 B (11.61 MiB) | 2,956,892 B (2.82 MiB) | **−75.7%** (4.1× smaller) |
| Startup to first API response | 12.35 ms | 6.81 ms | **−44.9%** (1.8× faster) |
| Ready (all 12 first checks done) | 15.85 ms | 8.48 ms | **−46.5%** (1.9× faster) |
| Idle RSS | 19,024 KB | 5,680 KB | **−70.1%** |
| Peak RSS under API/static load | 27,696 KB | 6,064 KB | **−78.1%** |
| `/api/overview` throughput (3k req, c=32) | 17,169 req/s | 21,839 req/s | **+27.2%** |
| `/api/overview` p95 / p99 | 4 / 5 ms | 2 / 3 ms | lower |
| `/app.js` throughput (1.5k req, c=32) | 57,619 req/s | 109,946 req/s | **+90.8%** |
| `/app.js` p95 / p99 | 1 / 1 ms | 0 / 1 ms | lower |
| Server CPU time (load + 15 s run) | 1.05 s | 0.17 s | **−83.8%** |
| CPU in scheduler wait | 0.02 s | 0.01 s | lower |

Both implementations made the same 24 upstream requests in the
measured window (12 first checks + 12 second-round checks) and
completed the second scheduled round.

Startup is measured after one warm-up launch: macOS validates a newly
written executable on its first run (~0.2–0.4 s, noisy), which would
otherwise dominate a single-digit-millisecond server startup. Trial
order alternates so background drift does not favour one binary.
Startup/load numbers still vary a few percent between runs; the
memory, size and slow-source gaps were stable.

The Blood scheduler dispatches a due batch concurrently on
`PoolTasks` workers and flushes state once after the batch. Earlier
per-source atomic state writes serialized the first baseline round and
cost ~6 ms across 12 sources; batching removed that from the first
12 checks.

### Slow-source / concurrency test

| Metric | Go | Blood |
| --- | ---: | ---: |
| Time until all 8 sources baselined | 281.8 ms | 245.5 ms |
| Max `/api/overview` latency during checks | 0.5 ms | 0.7 ms |
| Stalls >100 ms | 0 | 0 |

Blood dispatches due sources concurrently on `PoolTasks` workers and
the HTTP server stays responsive: all 8 slow sources complete in
roughly one 200 ms upstream round, and API latency stays sub-millisecond.
The task pool is bounded by CPU worker width (`BLOOD_THREADS` can raise
it), so a batch larger than the pool queues extra fetch work; Go's
goroutines are unbounded for I/O.

## Functional parity

| Area | Go | Blood |
| --- | --- | --- |
| Config TOML load/write, defaults | yes | yes |
| State JSON load/save (v2) | yes | yes |
| API endpoints + auth + token rotation | yes | yes |
| Web UI assets | embedded | embedded (generated `assets.blood`) |
| ntfy diff/error notifications | yes | yes (formats ported) |
| `json`, `json_value`, `html`, `github_file`, `github_trending`, `costco`, `parcel` | yes | yes (small HTML parser) |
| `amazon` | full parser + bot interstitial | full browser-header fetch, cookie/clear-interstitial handshake, milestone parser, availability/title fallback |
| `page_llm` | LLM summarizer + fallback | LLM summarizer (OpenAI chat, Responses, Anthropic; env/file key; `NO_MEANINGFUL_CHANGE` suppression) + static fallback |
| `nfvl` | yes | yes (table/form parser) |
| `track17` | yes | yes (cookie-auth list + detail APIs; fallback to list row) |
| Concurrent source checking | goroutine per source | background task + `PoolTasks` `scope`/`fork` per due source |
| Background checks keep HTTP responsive | yes | yes |
| Config file watcher / hot reload | fsnotify | 1 s polling watcher (sources/settings apply live; removed-source state pruned) |
| Runtime `web.listen` change | restarts server | ignored until restart |
| First-run config generation | yes | no |
| Linux cross-compile | yes (Go toolchain) | yes via `build-linux.sh` + zig cc → static musl x86-64 ELF (3.24 MB; not yet executed on Linux) |
| Tests | 344 Go tests | 9 Blood tests + browser/LLM/Amazon/hot-reload integration checks |

## Verdict

The Blood rewrite is **smaller, lower-memory, faster on startup and
first checks, and substantially faster on local HTTP workloads**. All
11 source types have implementations; the four requested parity items
are addressed:

- `page_llm` calls a real LLM (OpenAI chat, OpenAI Responses, or
  Anthropic, configurable key env/file, per-source model/prompt, with
  the `NO_MEANINGFUL_CHANGE` suppression heuristic and static fallback).
- `amazon` handles product pages, tracking milestones, browser headers,
  session cookies, and the `validateCaptcha` interstitial clearance
  retry.
- Config hot reload polls `config.toml` every second and applies source
  and setting changes live (with state pruning for removed sources), so
  the UI's saved edits and manual file edits take effect without a
  restart.
- `blood/build-linux.sh` cross-compiles a static Linux x86-64 binary
  using zig's Linux sysroot/musl. Only ELF inspection was possible on
  this macOS host; it has not been run on a Linux machine yet.

Remaining gaps before merging: first-run config generation, state v1
migration/orphan pruning at startup, `track17` event sorting, `-gh`
path flag, runtime `web.listen` rebind, and actually running/testing
the Linux binary on a Linux host. Blood is pre-alpha 0.0.27 and its
TLS/crypto are unaudited, so the rewrite should stay on
`blood-rewrite`, not be deployed, and be checked against the real
deployment data before any merge.

## Reproduce

```sh
cd ~/code/checkdiff
go build -trimpath -o bin/checkdiff .
export PATH="$HOME/.local/blood:$PATH"
(cd blood && blood build --release -o /tmp/checkdiff-blood-release)
python3 blood/bench_compare.py
python3 blood/bench_startup.py bin/checkdiff /tmp/checkdiff-blood-release 11
python3 blood/bench_slow.py bin/checkdiff /tmp/checkdiff-blood-release
(cd blood && ./build-linux.sh /tmp/checkdiff-blood-linux)
```
