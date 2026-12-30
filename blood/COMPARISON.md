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
| Binary size (macOS arm64) | 12,172,338 B (11.61 MiB) | 2,774,556 B (2.65 MiB) | **−77.2%** (4.4× smaller) |
| Idle RSS | 19,104 KB | 3,632 KB | **−81.0%** |
| Peak RSS under API/static load | 28,208 KB | 3,952 KB | **−86.0%** |
| Startup to first API response | 204.6 ms | 169.0 ms | −17.4% |
| Ready (all 12 first checks done) | 272.2 ms | 424.8 ms | +56.1% |
| `/api/overview` throughput (3k req, c=32) | 17,373 req/s | 22,411 req/s | +29.0% |
| `/api/overview` p95 / p99 | 4 / 5 ms | 2 / 3 ms | lower |
| `/app.js` throughput (1.5k req, c=32) | 65,096 req/s | 110,278 req/s | +69.4% |
| Server CPU time (load + 15 s run) | 1.06 s | 0.17 s | **−84.0%** |
| CPU in scheduler wait | 0.01 s | 0.01 s | ~same (below 10 ms resolution) |

Startup/load numbers vary a few percent between runs on the same
machine; the memory, size and slow-source gaps were stable across runs.

Local sequential fixture caveat: both implementations made the same
24 upstream requests in the measured window and completed the second
scheduled round.

### Slow-source / concurrency test

| Metric | Go | Blood |
| --- | ---: | ---: |
| Time until all 8 sources baselined | 345.7 ms | **2,142.1 ms** |
| Max `/api/overview` latency during checks | 1.1 ms | **1,636.7 ms** |
| Stalls >100 ms | 0 | 1 |

This is the main architectural regression: Blood's scheduler runs
synchronously in the HTTP server's `on_tick`, so slow sources stall
API requests and no checks overlap. Go's per-source goroutines hide
the 200 ms upstream latency.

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
| `nfvl` | yes | **not implemented** |
| `track17` | yes | **not implemented** |
| Concurrent per-source scheduling | goroutine per source | **single-threaded, blocks HTTP** |
| Config file watcher / hot reload | fsnotify | restart only |
| Runtime `web.listen` change | restarts server | ignored until restart |
| First-run config generation | yes | no |
| Tests | 344 Go tests | 6 Blood tests + browser integration script |

## Verdict

The Blood rewrite is **substantially smaller, lighter and faster on
local HTTP workloads**, and it passes the browser integration flow
(login, overview rendering, content modal, edit, pause/resume, add,
delete/undo, settings, run trigger). However it is **not a drop-in
replacement yet**: the synchronous scheduler causes 1.6 s API stalls
with 200 ms sources and makes checks serial; `nfvl`/`track17` and LLM
summarization are missing; hot reload and Linux cross-build are absent.
It should stay on `blood-rewrite` until those are addressed and tested
against the real deployment (especially the unresolved Linux build and
Blood's pre-alpha TLS/audited caveats).

## Reproduce

```sh
cd ~/code/checkdiff
go build -trimpath -o bin/checkdiff .
export PATH="$HOME/.local/blood:$PATH"
(cd blood && blood build --release -o /tmp/checkdiff-blood-release)
python3 blood/bench_compare.py
python3 blood/bench_slow.py bin/checkdiff /tmp/checkdiff-blood-release
```
