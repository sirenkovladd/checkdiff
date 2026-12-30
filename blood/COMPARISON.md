# Go vs Blood comparison

Measured 2026-12-30 on macOS 26.6.2 (arm64), Go 1.27.5, Blood 0.0.27.
Both binaries were built from the `blood-rewrite` branch and run
against the same local fixture.

## Method

`bench_compare.py`: 12 enabled sources (5 × `json`, 3 × `html`,
2 × `json_value`, 2 × `page_llm`) against a local HTTP upstream,
15 s interval, empty state, local ntfy endpoint. Measurements:

- binary size of the release build
- startup until `/api/state` answers, and until the first 12-source
  check round has recorded items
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
| Binary size (macOS arm64) | 12,172,338 B (11.61 MiB) | 2,890,652 B (2.76 MiB) | **−76.3%** (4.2× smaller) |
| Idle RSS | 19,376 KB | 5,712 KB | **−70.5%** |
| Peak RSS under API/static load | 28,448 KB | 6,096 KB | **−78.6%** |
| Startup to first API response | 202.2 ms | 272.8 ms | +34.9% |
| Ready (all 12 first checks done) | 310.5 ms | 370.8 ms | +19.4% |
| `/api/overview` throughput (3k req, c=32) | 17,601 req/s | 21,975 req/s | +24.9% |
| `/api/overview` p95 / p99 | 4 / 5 ms | 2 / 3 ms | lower |
| `/app.js` throughput (1.5k req, c=32) | 64,516 req/s | 107,074 req/s | +66.0% |
| Server CPU time (load + 15 s run) | 1.05 s | 0.18 s | **−82.9%** |
| CPU in scheduler wait | 0.02 s | 0.01 s | lower |

Startup/load numbers vary a few percent between runs on the same
machine; the memory, size and slow-source gaps were stable across runs.
After moving the scheduler to a background task with `PoolTasks`
workers, Blood's memory footprint rose from ~3.6 MB idle to ~5.6 MB
idle (still ~3.4× smaller than Go), while API latency is unaffected by
checks.

Local sequential fixture caveat: both implementations made the same
24 upstream requests in the measured window and completed the second
scheduled round.

### Slow-source / concurrency test

| Metric | Go | Blood |
| --- | ---: | ---: |
| Time until all 8 sources baselined | 317.3 ms | 326.6 ms |
| Max `/api/overview` latency during checks | 1.6 ms | 3.2 ms |
| Stalls >100 ms | 0 | 0 |

After the scheduler fix, Blood dispatches due sources concurrently on
`PoolTasks` workers and the HTTP server is no longer blocked: the
slow-source startup time dropped from ~2.1 s to ~0.33 s (within 3% of
Go) and peak API latency during checks dropped from ~1.6 s to ~3 ms.
The task pool is bounded by CPU worker width, so a batch larger than
the pool queues; Go's goroutines are unbounded for I/O.

## Functional parity

| Area | Go | Blood |
| --- | --- | --- |
| Config TOML load/write, defaults | yes | yes |
| State JSON load/save (v2) | yes | yes |
| API endpoints + auth + token rotation | yes | yes |
| Web UI assets | embedded | embedded (generated `assets.blood`) |
| ntfy diff/error notifications | yes | yes (formats ported) |
| `json`, `json_value`, `html`, `github_file`, `github_trending`, `costco`, `parcel` | yes | yes (small HTML parser) |
| `amazon` | full parser + bot interstitial | simplified availability/aria-label only |
| `page_llm` | LLM summarizer + fallback | fallback only (no LLM call) |
| `nfvl` | yes | yes (table/form parser) |
| `track17` | yes | yes (cookie-auth list + detail APIs; fallback to list row) |
| Concurrent source checking | goroutine per source | background task + `PoolTasks` `scope`/`fork` per due source |
| Background checks keep HTTP responsive | yes | yes |
| Config file watcher / hot reload | fsnotify | restart only |
| Runtime `web.listen` change | restarts server | ignored until restart |
| First-run config generation | yes | no |
| Tests | 344 Go tests | 7 Blood tests + browser integration script |

## Verdict

The Blood rewrite is **substantially smaller, lighter and faster on
local HTTP workloads**, and it passes the browser integration flow
(login, overview rendering, content modal, edit, pause/resume, add,
delete/undo, settings, run trigger). The scheduler now uses Blood's
structured tasks (`scope`/`fork` on `PoolTasks`) like a bounded
goroutine pool, so HTTP stays responsive and slow sources check in
parallel. All 11 source types now have implementations (`page_llm`
still uses the static fallback without an LLM call; `amazon` is
simplified). Remaining gaps before merging: no config file watcher /
hot reload, `web.listen` changes require a restart, no first-run
config generation, no LLM summarizer, and Linux cross-compilation was
not available on this host. It should stay on `blood-rewrite` until
those are addressed and it is tested against the real deployment
(especially the unresolved Linux build and Blood's pre-alpha TLS/crypto
caveats).

## Reproduce

```sh
cd ~/code/checkdiff
go build -trimpath -o bin/checkdiff .
export PATH="$HOME/.local/blood:$PATH"
(cd blood && blood build --release -o /tmp/checkdiff-blood-release)
python3 blood/bench_compare.py
python3 blood/bench_slow.py bin/checkdiff /tmp/checkdiff-blood-release
```
