# checkdiff

`checkdiff` polls URLs and files on a schedule and sends an
[ntfy](https://ntfy.sh) notification when something changes. The
daemon is written in [Blood](https://blood-lang.org/) 0.0.27 (the Go
implementation was removed after the Blood rewrite was validated and
deployed; see [`docs/comparison.md`](docs/comparison.md) for the
historical benchmark). It is a static single binary with an embedded
web UI and a token-protected JSON API.

## Quick start

Requirements: [Blood](https://blood-lang.org/) 0.0.27
(`~/.local/blood/blood` or on `PATH`), and `zig` 0.17.x for the Linux
cross-build (`scripts/build-linux.sh` wraps `zig cc` because Blood's
`linux-x64` target expects a Linux clang/sysroot). `gh` is required
only for `github_file` sources.

```sh
export PATH="$HOME/.local/blood:$PATH"

# Native optimized build for this machine (or use make build)
make build

# Check, test, lint
make check
make test
make lint

# First run: auto-generates ~/.config/checkdiff/config.bin with a
# random token and prints it. Paste it into the web UI sign-in form.
# (Default paths also live in ~/.config/checkdiff/config.bin and
# ~/.local/share/checkdiff/state.bin; flags are optional.)
../bin/checkdiff -config ~/.config/checkdiff/config.bin \
  -state ~/.local/share/checkdiff/state.bin
```

A native release binary must be built on the target OS; `make build`
builds for the host, while `make linux` (or `scripts/build-linux.sh
bin/checkdiff`) produces the static Linux x86-64 binary used in
production. Both use Blood's `--opt s --lto full` release flags (small
binary without slowing the hot API path).

CLI flags: `-config PATH`, `-state PATH`, `-gh PATH` (explicit `gh`
binary for `github_file`), `-v` (fetch/result/error logs),
`-print-token` (print the web token from the config and exit; used by
`scripts/checkdiff-api`). Both `-flag` and `--flag` forms work.

## Deploying

```sh
./deploy.sh
```

`deploy.sh` builds the static Blood Linux binary with
`scripts/build-linux.sh`, uploads it and
[`deploy/checkdiff.service`](deploy/checkdiff.service) to the
`luiscup` SSH target, installs the binary to `~/bin/checkdiff`, and
restarts the systemd user service. It does **not** touch the server's
config or state. The service sets `Environment=BLOOD_THREADS=32`
because the host has one CPU but checkdiff is I/O-bound; when running
by hand, set `BLOOD_THREADS=N` if there are more due sources than CPUs.

Production:
[`https://checkdiff.sirenko.ca/`](https://checkdiff.sirenko.ca/) —
operate it with [`scripts/checkdiff-api`](scripts/checkdiff-api); see
[`docs/operating.md`](docs/operating.md).

## What it watches

Sources are stored in `~/.config/checkdiff/config.bin` and managed
through the web UI/API. All sources share the notification path but
have type-specific fields.

| type | what it tracks |
| --- | --- |
| `github_file` | A file in a GitHub repo, fetched with `gh api`. The git blob SHA is the diff key; a content change notifies with path, size, and excerpt. |
| `html` | Page elements matching a selector (`h1`..`h4`, `title`, or `tag.class`, e.g. `li.attachedfile`); items are diffed by text content so individual additions/removals are detected. |
| `json` | A JSON API. `items_path` (default `data`) locates an array; `id_field` (default `id`), `title_field` (default `name`), optional `link_field`; items are diffed by ID. `link` gives a static per-source link when entries have no per-item link. |
| `json_value` | A JSON API whose state is one scalar value at a dot-separated `path`; changes notify from → to. |
| `amazon` | Amazon shipment tracking pages (`pt-status-milestones`/`data-last-reached` → e.g. `Out for delivery; Step 3 of 4 (51%)`) or product pages (`#availability` text). Sends browser headers, carries session `cookies` (required for tracking), handles the `validateCaptcha` "continue shopping" interstitial by clearing its form and retrying once, and defaults the tracking `referer` to order history. Product pages need no cookies. |
| `costco` | Costco Canada catalog watch: polls typeahead suggestions for the URL's `keyword` param (the HTML results page is a JS shell). Empty results are a quiet state. |
| `page_llm` | Page main content (`selector`, default `main`) summarized by an LLM on change. Sends a 2–3 sentence summary; if the model replies `NO_MEANINGFUL_CHANGE` (boilerplate/timestamps) no notification is sent but the baseline advances. Configure `[llm]` (`provider` `openai`/`anthropic`/`responses`, `server`, `model`, key via `api_key_env`/`api_key_file` + optional `api_key_path`). Optional per-source `prompt` and `llm_model`. Falls back to a truncated old→new diff if no model is configured or the call fails. |
| `nfvl` | NFVL (esportsdesk) team schedule via the required form POST (`monthID=0` + team filter); one item per game with boxscore gameID (or date+teams) as ID. Requires `league_id` + `team_id`; `client_id` defaults to `2768`; pair with `ignore_removals = true`. |
| `parcel` | Shipment tracking events (one item per scan) from eTower's aggregator API (`tracking_no` comma/newline-separated; `server_name` defaults to `shipper.ubismartparcel.com`). New scans/customs/delivery notify once; wording edits stay quiet; unknown numbers error loudly. |
| `track17` | Every parcel on a 17TRACK buyer account using the cookie-authenticated buyer endpoints (list + detail batch; falls back to the list row if detail is unavailable). `cookies` is the logged-in `.17track.net` Cookie header (`uid`, `_yq_rc_`, `csrf_token`; refresh with `~/ai/scripts/track17 --refresh`). Events are stably sorted newest-first; item IDs cover events, status, memo/tag, and parcel-added markers. |
| `github_trending` | GitHub trending digest across daily/weekly/monthly windows (`?language=go` etc. via URL). Notifies once per new `owner/repo`, grouped by window; seen-cache uses a sliding TTL (`forget_after`, default `720h`) and re-sightings reset the timer. Best on a daily cron (`0 9 * * *`). |

### Scheduling and placeholders

Each source can set `check_interval` as a duration (`"30m"`, `"1h"`)
or a 5-field cron expression (`"0 */6 * * *"`); whitespace selects
cron. Durations must be at least 15 seconds. A source can override the
global ntfy topic with `topic` (the server stays global).

`{{...}}` placeholders in URLs: `{{.UnixMilli}}`, `{{.Unix}}`,
`{{.ISO}}`, `{{.Date}}`, `{{.UUID}}` (fresh UUID v4 per request).

`html`/`json` sources can set `ignore_removals = true` to suppress
removal-only diffs and report additions only; single-value sources
(`amazon`, `json_value`, `page_llm`) keep their old→new pair. Any
source can set `hide_source = true` to omit the `Source: <url>` trailer
from notification bodies.

## Web UI and API

The daemon serves the UI and JSON API at `[web] listen` (default
`127.0.0.1:8080`) and requires `[web] token` on every `/api/*`
request. Static UI assets are served unauthenticated so the login form
can load. Paste the token into the sign-in form; it is stored in
browser `localStorage`. On first run, a missing config is generated
with a random 32-byte base64url token (file mode `0600`) and the token
is printed to stderr once.

The UI shows per-source id/name/type/URL/interval/enabled state, last
and next run times, item count, hash fingerprint, last diff counts,
and **Run now** / **Edit** / **Delete** / **Add**. Click a source row
to open a centered modal with the current value/content and settings.
The Settings dialog covers ntfy, global interval, web listen address,
and web token rotation (`POST /api/rotate-token`).

All UI/API changes are written to `config.bin` and hot-reloaded. API
endpoints: `GET /api/overview`, `/api/state`, `/api/config`,
`/api/sources`, `/api/sources/{id}/content`; `POST /api/sources`,
`PUT /api/sources/{id}`, `DELETE /api/sources/{id}`,
`POST /api/sources/{id}/run`, `PUT /api/settings`,
`POST /api/rotate-token`. There is deliberately no `GET
/api/sources/{id}`; use `/api/sources` (or `scripts/checkdiff-api source
<id>`).

## Configuration and storage

Runtime data is kept in two separate binary files (compact,
length-prefixed format with magic + version headers; **not intended
for hand editing** — use the web UI or JSON API):

| file | contents |
| --- | --- |
| `~/.config/checkdiff/config.bin` | global settings + sources (magic `CDFG`, format v1, mode `0600`) |
| `~/.local/share/checkdiff/state.bin` | per-source baselines/state (magic `CDST`, format v1) |

Legacy `config.toml` / `state.json` files are imported automatically
on first start if the `.bin` file is missing; the old files are left
untouched so you can verify and remove them later. `-config`/`-state`
flags can still point elsewhere (a sibling `.toml`/`.json` is imported
the same way).

Sources are created/updated with JSON:

```sh
# POST /api/sources (or scripts/checkdiff-api create file.json)
{
  "id": "openrouter-models",
  "name": "OpenRouter Models",
  "type": "json",
  "url": "https://openrouter.ai/api/v1/models",
  "enabled": true,
  "check_interval": "30m",
  "items_path": "data",
  "id_field": "id",
  "title_field": "name",
  "hide_source": true
}
```

Other examples: `amazon` (`url`, `cookies`, optional `referer`),
`page_llm` (`url`, `selector` default `main`, `prompt`, `llm_model`),
`costco` (search URL with `keyword`), `github_trending` (`url`,
`forget_after`), `track17` (`cookies`), `nfvl` (`league_id`, `team_id`,
optional `client_id`), `parcel` (`tracking_no`, `server_name`).
Global settings are updated with `PUT /api/settings`:

```json
{"ntfy":{"server":"https://ntfy.sh","topic":"my-topic"},
 "web":{"listen":"127.0.0.1:8080","token":"..."},
 "check":{"interval":"1h"},
 "llm":{"provider":"openai","server":"https://opencode.ai/zen/go/v1",
        "model":"glm-5.3-flash","api_key_env":"OPENCODE_API_KEY",
        "api_key_file":"/path/to/key","api_key_path":"",
        "max_tokens":300}}
```

Disable a source with `enabled: false` in the UI/API; remove it with
`DELETE /api/sources/<id>` (or the UI). API/UI writes update
`config.bin`; the 1-second polling watcher stats the file, parses the
binary config, applies source/settings changes live, prunes removed
source state, and gracefully drains/rebinds the listener on
`web.listen` changes. Invalid config updates are ignored and the
previous config stays active. State flushes to `state.bin` once per
scheduler batch and on shutdown (which also updates top-level
`last_run`).

`schema`: source fields live in `src/types.blood`; validation/defaults
in `src/config.blood`; binary encoding/decoding in `src/binfmt.blood`,
`src/config.blood`, and `src/state.blood`.

## Notification behavior

- First run for a source records a baseline quietly.
- No diff → no notification.
- `github_file`: content changed → file path, size, and excerpt.
- `html`/`json`: additions/removals list by stable ID; high priority
  at 6+ changes; `ignore_removals` behavior as above.
- `page_llm`: LLM summary (or truncated old→new fallback); the
  `NO_MEANINGFUL_CHANGE` sentinel suppresses notification while
  advancing the baseline.
- `github_trending`: digest grouped by Daily/Weekly/Monthly; high
  priority at 6+ new repos; no truncation (ntfy delivers oversized
  bodies as an attachment).
- Fetch failures notify once with high priority; identical repeated
  errors are recorded in state but suppressed until the error changes
  or recovers.

## Layout

```
checkdiff/
├── src/                      # Blood package
│   ├── package.blood         # package/entry definition + deps
│   ├── package.lock          # locked dependencies
│   ├── main.blood            # entry point, wiring, listener loop
│   ├── store.blood           # shared state, API backend, check execution, flush
│   ├── scheduler.blood       # background scheduler + PoolTasks dispatch
│   ├── fetchers.blood        # source fetchers + dispatch
│   ├── amazon.blood          # Amazon interstitial/milestone/product parsing
│   ├── llm.blood             # page_llm clients + sentinel detection
│   ├── state.blood           # binary state codec, legacy JSON import, v1 migration, trending TTL
│   ├── config.blood          # config codecs (binary + legacy TOML), defaults, validation
│   ├── binfmt.blood          # binary reader/writer primitives
│   ├── types.blood           # shared structs
│   ├── api.blood             # HTTP routes + static UI serving
│   ├── serialize.blood       # JSON serializers
│   ├── parse_req.blood       # source/settings request parsing
│   ├── format.blood          # notification formatting
│   ├── html_parse.blood      # HTML selector/text extraction
│   ├── jsonutil.blood        # JSON path helpers
│   ├── http_util.blood       # shared HTTP helpers (redirect-following)
│   ├── notify.blood          # ntfy publishing
│   ├── schedule.blood        # duration + cron next-run parsing
│   ├── assets.blood          # generated embedded UI assets
│   └── core_tests.blood      # unit tests
├── web/                      # index.html, app.js, style.css, favicons
├── scripts/
│   ├── build-linux.sh        # static musl Linux x86-64 build via zig cc
│   ├── checkdiff-api         # SSH/API wrapper for the deployed daemon
│   └── gen_assets.py         # web/ -> src/assets.blood
├── deploy/
│   └── checkdiff.service     # systemd user unit (BLOOD_THREADS=32)
├── docs/
│   ├── operating.md          # runbook for the deployed instance
│   └── comparison.md         # historical Go-vs-Blood benchmark
├── deploy.sh                 # build + deploy to luiscup
├── Makefile
└── README.md
```

Edit `web/*` and run `python3 scripts/gen_assets.py` to regenerate
`src/assets.blood`; run Blood commands from `src/` (or use `make`).
## Design notes and limits

- **Single static binary, no external scheduler.** A background
  scheduler task dispatches due sources onto `PoolTasks` workers
  (`scope`/`fork`); HTTP stays responsive while checks run. Pool width
  defaults to CPU count (`BLOOD_THREADS` overrides it).
- **Token auth, always.** `/api/*` requires the bearer token (header or
  `?token=`); static UI assets are public so the login page loads. An
  empty `[web] token` leaves the listener up returning 401 until a
  token is restored via config hot reload.
- **Hot reload.** Config polling every 1s handles source/settings
  changes and `web.listen` rebind (graceful drain up to 500ms) without
  a restart.
- **Storage.** Separate binary files for config+sources (`config.bin`)
  and state (`state.bin`); legacy TOML/JSON imported automatically.
  State includes v1 migration, legacy `txt:` html IDs dropped, startup
  and reload orphan pruning, and trending seen-cache with sliding TTL.
- **Networking and polling.** HTTP fetches use `Client.Reactor` with
  keep-alive pooling (multiple requests to one origin reuse a
  connection); the config watcher stats the file instead of
  re-reading/hashing it every second; scheduler ticks at 250 ms and the
  server's rebind check at 1 s to cut idle wakeups.
- **No retries/backoff for failed fetches.** The next scheduled tick
  tries again; identical errors are deduplicated for notifications.
- **Known caveats.** Blood 0.0.27 is pre-alpha with unaudited TLS/crypto;
  HTML/Amazon parsing uses heuristic scanners (not a full DOM parser)
  so future markup changes may need fetcher updates. `track17` detail
  failures fall back to the list row. `PoolTasks` is bounded; state is
  flushed per batch rather than per source.
- **Historical benchmark.** The Go implementation was benchmarked
  against Blood before removal; see
  [`docs/comparison.md`](docs/comparison.md).
