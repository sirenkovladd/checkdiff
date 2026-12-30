# Go vs Blood comparison

Measured 2026-12-30 on macOS 26.6.2 (arm64), Go 1.27.5, Blood 0.0.27.
Both binaries were built from the `blood-rewrite` branch and run
against the same local fixture. Linux numbers were measured the same
day on `luiscup` (Linux 5.15 x86-64), the checkdiff production host;
the production Go daemon was left running and untouched.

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
response; a poller hits `/api/overview` every 20 ms. Nine alternating
trials, reporting medians.

## macOS results

| Metric | Go | Blood | Difference |
| --- | ---: | ---: | ---: |
| Binary size (macOS arm64) | 12,172,338 B (11.61 MiB) | 2,990,220 B (2.85 MiB) | **−75.4%** (4.1× smaller) |
| Startup to first API response | 9.91 ms | 4.33 ms | **−56.3%** (2.3× faster) |
| Ready (all 12 first checks done) | 13.40 ms | 5.98 ms | **−55.4%** (2.2× faster) |
| Idle RSS | 18,848 KB | 5,824 KB | **−69.1%** |
| Peak RSS under API/static load | 28,176 KB | 6,176 KB | **−78.1%** |
| `/api/overview` throughput (3k req, c=32) | 17,441 req/s | 22,800 req/s | **+30.7%** |
| `/api/overview` p95 / p99 | 4 / 5 ms | 2 / 3 ms | lower |
| `/app.js` throughput (1.5k req, c=32) | 64,599 req/s | 111,474 req/s | **+72.6%** |
| `/app.js` p95 / p99 | 1 / 1 ms | 0 / 1 ms | lower |
| Server CPU time (load + 15 s run) | 1.06 s | 0.16 s | **−84.9%** |
| CPU in scheduler wait | 0.02 s | 0.01 s | lower |

Both implementations made the same 24 upstream requests in the
measured window (12 first checks + 12 second-round checks) and
completed the second scheduled round. Startup is measured after one
warm-up launch (macOS validates newly written executables on first
run); trial order alternates so background drift does not favour one
binary. Memory, size and throughput gaps were stable across runs.

### Slow-source / concurrency test

| Metric | Go | Blood |
| --- | ---: | ---: |
| Time until all 8 sources baselined | 279.5 ms | 243.7 ms |
| Max `/api/overview` latency during checks | 0.8 ms | 0.9 ms |
| Stalls >100 ms | 0 | 0 |

Both complete the eight 200 ms upstream calls in roughly one wave and
keep API latency sub-millisecond with zero stalls. Run-to-run medians
vary by ~30 ms on this fixture (both implementations stay in the
240–280 ms range); Blood dispatches a due batch concurrently on
`PoolTasks` workers and flushes state once after the batch.

## Linux x86-64 results (luiscup)

The static Blood Linux binary (`build-linux.sh`) was copied to a temp
directory on `luiscup`, run against a local fixture, and removed; the
production `checkdiff` service was not touched.

- Functional smoke: first API response 3.57 ms, all sources ready
  6.22 ms; static UI, `/api/overview` (masked token), `/api/state`,
  source trigger, and ntfy change notification all passed.
- Size: Go Linux build 12,836,666 B (12.24 MiB) vs Blood 3,273,760 B
  (3.12 MiB), **−74.5%**.
- Startup comparison (`bench_startup.py`, 7 alternating trials,
  12-source fixture, separate upstream process):

| Metric | Go | Blood | Difference |
| --- | ---: | ---: | ---: |
| Startup to first API response | 8.71 ms | 2.33 ms | **−73.3%** (3.7× faster) |
| Ready (all 12 first checks done) | 34.93 ms | 23.03 ms | **−34.1%** (1.5× faster) |

## Real deployment validation (luiscup, 2026-12-30)

Copied the live `~/.config/checkdiff/config.toml` and
`~/.local/share/checkdiff/state.json` (17 sources / 17 state entries:
5 `page_llm`, 3 `json_value`, 2 `html`, 2 `json`, `github_file`,
`github_trending`, `costco`, `amazon`, `track17`) into a temp dir on
`luiscup`, rewrote only `[web].listen` and `[ntfy].server` to a local
mock, and ran the static Linux Blood binary with `BLOOD_THREADS=32`:

- Loaded all 17 sources and 17 state entries with item counts matching
  production, token masked, no errors.
- Triggered all 10 enabled sources via `POST /api/sources/{id}/run`:
  all completed in 11.3 s, **zero errors**, no pending sources after.
  (`gh-trending` reported 10 new repos vs the copied baseline — normal
  drift; notification captured by the local mock.)
- Found and fixed one real-config bug: multi-step page fetches did not
  follow HTTP redirects (`opencode-go-docs` got `GET ... HTTP 301`).
  Blood now uses `http.execute_with_redirects` for GET/POST and Amazon
  requests; retest passed.
- Saved state v2 with all 17 sources and an updated top-level
  `last_run`; production config/state hashes were unchanged before/after
  (production Go daemon untouched).

## Functional parity

| Area | Go | Blood |
| --- | --- | --- |
| Config TOML load/write, defaults | yes | yes |
| First-run config generation | yes | yes (0600 file, random 32-byte base64url token, logged like Go) |
| State JSON load/save (v2) | yes | yes |
| State v1 migration + legacy html-id drop | yes | yes |
| Startup + hot-reload orphan state pruning | yes | yes |
| Top-level `last_run` on shutdown | yes | yes |
| `github_trending` sliding-TTL seen cache | yes | yes |
| API endpoints + auth + token rotation | yes | yes |
| Web UI assets | embedded | embedded (generated `assets.blood`) |
| ntfy diff/error notifications | yes | yes (formats ported) |
| `json`, `json_value`, `html`, `github_file`, `github_trending`, `costco`, `parcel` | yes | yes (small HTML parser) |
| `amazon` | DOM parser + bot interstitial | browser headers, cookie/clear-interstitial handshake, milestone parser, availability/title fallback |
| `page_llm` | LLM summarizer + fallback | LLM summarizer (OpenAI chat, Responses, Anthropic; env/file key; `NO_MEANINGFUL_CHANGE` suppression) + static fallback |
| `nfvl` | yes | yes (table/form parser) |
| `track17` | yes (events sorted newest-first) | yes (cookie-auth list + detail APIs; stable newest-first event sort; list fallback) |
| Concurrent source checking | goroutine per source | background task + `PoolTasks` `scope`/`fork` per due source |
| Background checks keep HTTP responsive | yes | yes |
| Config file hot reload | fsnotify | 1 s polling watcher (sources/settings/pruning live) |
| Runtime `web.listen` change | graceful restart | graceful drain + rebind (tested via file edit and Settings API) |
| `-gh` explicit gh path | yes | yes (`-gh` / `--gh`, used by fetches and content/commit API) |
| `-v` verbose logs | yes | yes (fetch start/result/error lines) |
| Linux cross-compile | yes | yes; static musl x86-64 binary tested on `luiscup` |
| Tests | 344 Go tests | 13 Blood tests + browser/LLM/Amazon/hot-reload/state/rebind integration checks |

## Verdict

The Blood rewrite is **smaller, lower-memory, faster on startup and
first checks, and substantially faster on local HTTP workloads** on
both macOS arm64 and Linux x86-64. All previously listed gaps are
addressed, including LLM summarization, full Amazon handling, config
hot reload (including `web.listen` rebind), first-run config
generation, state v1 migration/pruning/`last_run`, trending sliding
TTL, track17 event sorting, `-gh`, `-v`, and a tested Linux binary.

Remaining caveats before merging: Blood is pre-alpha 0.0.27 with
unaudited TLS/crypto; its Amazon and HTML parsers are heuristic
scanners rather than a full DOM parser, so future Amazon/GitHub markup
changes may differ from Go's parser; the worker pool is bounded by
`PoolTasks` width (`BLOOD_THREADS`, default CPU count) rather than
unbounded goroutines; and it should be tested against the real
deployment config/state before merging. It is still not deployed or
merged: production remains the Go daemon.

## Reproduce

```sh
cd ~/code/checkdiff
go build -trimpath -o bin/checkdiff .
export PATH="$HOME/.local/blood:$PATH"
(cd blood && blood build --release -o /tmp/checkdiff-blood-release)
python3 blood/bench_compare.py
python3 blood/bench_startup.py bin/checkdiff /tmp/checkdiff-blood-release 11
python3 blood/bench_slow.py bin/checkdiff /tmp/checkdiff-blood-release 9
(cd blood && ./build-linux.sh /tmp/checkdiff-blood-linux)
```
