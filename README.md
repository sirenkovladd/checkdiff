# checkdiff

> **Production note (2026-12-30):** the deployed daemon is now the
> [Blood](https://blood-lang.org/) rewrite in [`blood/`](blood/);
> `deploy.sh` builds the static Linux binary from `blood/` via
> `blood/build-linux.sh`. The Go implementation and tests remain in
> this tree for reference. See [`blood/COMPARISON.md`](blood/COMPARISON.md)
> for parity and benchmarks.

A long-running Go daemon that polls a handful of URLs/files and
pushes a notification to [ntfy.sh](https://ntfy.sh) whenever
something has changed. The daemon manages its own per-source
timers internally (no external cronjob required) and exposes a
web UI for managing everything.

## What it watches

Each entry in `~/.config/checkdiff/config.toml` is a "source":

| type          | what it tracks                                                                 |
| ------------- | ------------------------------------------------------------------------------ |
| `github_file` | A file in a GitHub repo, fetched with `gh api`. The git blob SHA is the diff key — a notification fires when the file content changes. |
| `html`        | A web page; elements matching a CSS-ish selector (`h1`..`h4`, `title`, or `tag.class` like `li.attachedfile`) are diffed. Items are tracked by their text content, so **additions and removals of individual entries are detected** (not just "the page changed"). |
| `json`        | A JSON API. A configurable path (`items_path`, default `data`) locates the array of items; `id_field` (default `id`) and `title_field` (default `name`) pick the stable identifier and display name. Optional `link_field` attaches a per-item URL (e.g. a package tracking link) — the notification's Click header opens that URL instead of the source's URL, and the item is rendered as a markdown link in the body. Optional source-level `link` is a static URL for sources where every entry points at the same page (e.g. a single-package tracking source); it wins over the source's `url` when no per-item `Link` is available. Items are tracked by ID, so additions and removals are detected. Useful for sites that are client-rendered (React/Next.js) where the HTML is empty — the public API is the canonical source. |
| `json_value`  | A JSON API whose current state is a single field. The `path` is a dot-separated JSON path (e.g. `body.button_status.notification`) to the scalar value to watch. The value is treated as the entire signal; a change fires a notification ("from X to Y"). |
| `amazon`      | An Amazon shipment tracking page (e.g. `https://www.amazon.ca/gp/your-account/ship-track?itemId=...&orderId=...&shipmentId=...`) or a product page (e.g. `https://www.amazon.ca/dp/B0D5M6NB2Z`). Tracking pages: the fetcher parses the `pt-status-milestones` div, extracts the current step (the `data-last-reached="true"` milestone's label), the in-progress percent (the next milestone's `data-percent-complete`), and the "Step X of Y" segment from the aria-label. The formatted status string (`"Out for delivery; Step 3 of 4 (51%)"`) is the Item's ID; a change fires a notification. Product pages: the fetcher extracts the buy-box availability text from the div with id `availability` (e.g. `"Only 8 left in stock."`); a change fires a notification. Tracking pages require session cookies, so the source config must include the `cookies` field (paste the `Cookie` header value from your browser's dev tools); product pages are visible anonymously. When Amazon answers a suspected client with its "Click the button below to continue shopping" bot-check page (a 200 with ~4 KB of HTML, common on datacenter IPs), the fetcher submits that page's clearance form and retries once, so throttling does not surface as a failure. |
| `costco`      | A Costco Canada catalog watch. The `url` is a Costco search URL — the fetcher polls the typeahead suggestions for its `keyword` param (the results page itself is a JS shell, so plain HTML scraping sees nothing). An empty suggestion list is the normal "nothing in the catalog" state: the first run records a quiet baseline and new suggestions notify as additions. |
| `page_llm`    | A web page whose main content is summarized by an LLM. The `selector` (default `main`) extracts the page body text; any change fires a notification whose body is a 2-3 sentence LLM summary of old-vs-new (not a raw diff). When the LLM judges the change boilerplate-only it replies `NO_MEANINGFUL_CHANGE` and no notification is sent (the baseline still advances, so the same churn doesn't re-fire). Needs the global `[llm]` block (`provider` `openai`/`anthropic`/`responses` — match the model's endpoint table, e.g. `responses` for Muse Spark/Grok/GPT Luna; `server`, `model`, key via `api_key_env`/`api_key_file` + optional `api_key_path`) — e.g. an opencode Go subscription at `https://opencode.ai/zen/go/v1` with the key in `OPENCODE_API_KEY`. The client sends `x-opencode-session` (required) derived per-source. Optional per-source `prompt` (extra instruction) and `llm_model` (model override). With no model configured (or when the LLM call fails), the notification falls back to a truncated from/to diff so the change still notifies. |
| `nfvl` | An NFVL (esportsdesk) team schedule, fetched with the form POST the page requires (`monthID=0` + team filter — plain GETs only return a partial page). One item per game with a stable ID (boxscore gameID, else date+teams); newly posted games notify as additions with date, matchup, and venue. Needs `league_id` + `team_id` (from `stats_1team.cfm` links); `client_id` defaults to `2768` (nfvl.ca). Pair with `ignore_removals = true` so only new postings notify. Note: esportsdesk sits behind an AWS WAF JS challenge that blocks some datacenter IPs — from a challenged network fetches fail loudly (no silent empty baseline). |
| `parcel` | A shipment's tracking events, one Item per scan, from eTower's aggregator API (the back office behind UBI Smart Parcel, YunExpress-style forwarders, and their Canada Post handoffs). `tracking_no` holds the number(s) — comma or newline separated; `server_name` is the forwarder's shipper host and defaults to `shipper.ubismartparcel.com` (UBI). The public front door (17track) sits behind a Cloudflare challenge and the shipper portal is a JS shell, but the portal's own lookup call (`POST /api/aggregator/v1/track/trackParcel`) needs no session or token. Item IDs are `parcel:<number>:<eventTime>|<eventCode>|<location>`, so a new scan, customs release, or delivery notifies once while rewording of an existing event stays quiet; `link` is where the notification clicks through (e.g. `https://t.17track.net/en#nums=<number>`). An unknown number is a loud error, never an empty baseline. |
| `track17` | Every parcel attached to a 17TRACK buyer account (`admin.17track.net/buyer/dashboard`), with each parcel's full event history. The official Tracking API is a separate business product and does not see buyer-dashboard parcels, so this source uses the account's own cookie-authenticated endpoints (`buyer.17track.net/orderapi/call` for the parcel list, `t.17track.net/track/restapi` for per-provider events). `cookies` must be the logged-in `.17track.net` Cookie header (`uid`, `_yq_rc_`, `csrf_token`); the `~/ai` helper `scripts/track17 --refresh` syncs it from Brave. Item IDs are `track17:<number>:event|<time_utc>|<sub_status>|<location>`, plus `:status|`, `:meta|` (memo/tag), and `:parcel|` markers, so new scans, customs releases, status changes, delivered notices, memo/category edits, and newly attached parcels notify once while wording edits stay quiet. Removals are ignored. |
| `github_trending` | GitHub trending digest: fetches the daily, weekly, and monthly windows (`?since=`) in one check and notifies once per new `owner/repo` as markdown links grouped by window. The seen-cache is global across windows with a sliding TTL (`forget_after`, default `"720h"`): re-sighting a repo resets its timer, and repos absent longer than the TTL are forgotten and may notify again. Append `?language=go` to `url` to filter by language. Best paired with a daily cron (`check_interval = "0 9 * * *"`). |

Each source can set its own `check_interval` — either a Go
duration string (`"30m"`, `"1h"`) **or** a standard 5-field cron
expression (`"0 */6 * * *"`). The format is auto-detected by
the presence of whitespace. Per-source intervals are useful
when a fast-moving changelog should be checked more often than
a slow-moving package tracker. Durations must be at least 15
seconds (fixed-interval polling of the same URL more often
than that would hammer the target).

Each source can also override the ntfy topic with a per-source
`topic` field (blank or missing = the global `[ntfy] topic`).
This routes a single source's notifications to its own ntfy
channel — e.g. a fast-polling registration watch gets a
channel of its own so its messages don't drown out the rest.
The ntfy server is always the global one; only the channel
differs.

`html` / `json` sources can also set `ignore_removals = true`
(blank or missing = `false`). Removals then don't notify: a
removal-only diff is silently recorded, and a mixed diff
notifies about the additions only. Useful for rolling-window
pages (e.g. a changelog where old entries dropping off the
page isn't change-worthy). Single-value sources (`amazon`,
`json_value`, `page_llm`) keep their old → new pair on a value
change; only a pure removal is suppressed.

Any source can set `hide_source = true` (blank or missing =
`false`) to omit the `Source: <url>` trailer line from the
notification body. The URL still travels in the notification's
click target, so this only drops the in-body repeat — useful
for long or noisy API URLs (e.g. the OpenRouter models
endpoint) where the trailer adds noise.

Source URLs can include `{{...}}` placeholders for cache-busting
or timestamp injection. Supported placeholders:

| Placeholder       | Replaced with                                  |
| ----------------- | ---------------------------------------------- |
| `{{.UnixMilli}}`  | `time.Now().UnixMilli()`                        |
| `{{.Unix}}`       | `time.Now().Unix()`                             |
| `{{.ISO}}`        | `time.Now().UTC().Format(time.RFC3339)`         |
| `{{.Date}}`       | `time.Now().UTC().Format("2006-01-02")`         |
| `{{.UUID}}`       | a fresh UUID v4 (different on every request)    |

For example: `https://example.com/api?cb={{.UnixMilli}}` will
include the current millisecond timestamp on every request.

## Web UI

The daemon exposes a web UI and JSON API on the address
configured in `[web] listen` (default `127.0.0.1:8080`). The UI
requires the token from `[web] token` in the config:

- On first visit, paste the token into the sign-in form. The
  browser stores it in `localStorage` so subsequent visits don't
  re-prompt.
- To rotate the token, open the **Settings** dialog and enter
  a new value (or call `PUT /api/settings` directly with
  `{"web": {"token": "..."}}`).

The UI shows, per source:

- ID, name, type, URL, interval, enabled/disabled
- Last run / next run timestamps
- Current item count and a `sha256:` hash fingerprint of the
  current set
- The last diff (added / removed counts)
- **Run now** to trigger an immediate check
- **Edit** / **Delete** / **Add** buttons

The Settings dialog exposes the ntfy server/topic, the global
interval, the web listen address, and the web token. A **Rotate
token** button generates a new random token, writes it to
`config.toml`, updates the browser's `localStorage`, and shows
the new value once so the user can copy it elsewhere.

All UI changes are persisted to `config.toml` and the daemon
hot-reloads — no restart required.

## First-run experience

If `config.toml` doesn't exist when the daemon starts, the
daemon generates a default with a random token, prints the
token to the log, and starts normally. The user pastes the
token into the sign-in form and is signed in for subsequent
visits (the token is stored in `localStorage`).

## Installation

```sh
# Build
make build

# First run: auto-generates config.toml with a random token,
# prints the token to stdout. Paste it into the web UI.
make run

# Or, on Linux, install as a systemd service:
make service
systemctl --user status checkdiff.service
```

`make service` installs `contrib/checkdiff.service` into
`~/.config/systemd/user/`, patches the binary and config paths,
and enables the daemon. Logs go to
`journalctl --user -u checkdiff.service`.

To uninstall: `make uninstall`.

## Configuration

`~/.config/checkdiff/config.toml`:

```toml
[ntfy]
server = "https://ntfy.sh"
topic  = "my-topic"

[web]
listen = "127.0.0.1:8080"
token  = "..."           # empty = web UI disabled; non-empty = required for all access

[check]
check_interval = "1h"    # global default; sources can override

[[sources]]
id             = "openrouter-models"
name           = "OpenRouter Models"
type           = "json"
url            = "https://openrouter.ai/api/v1/models"
enabled        = true
check_interval = "30m"   # overrides [check].check_interval
topic          = "my-own-channel"  # optional; blank = global [ntfy] topic
items_path     = "data"
id_field       = "id"
title_field    = "name"
hide_source    = true   # omit the "Source: <url>" trailer from the notification body

# Amazon package tracking. The `cookies` field is the
# Cookie header value from your browser's dev tools
# (Network tab → request → Request Headers). Without it
# the tracking page redirects to sign-in. The fetcher
# defaults the Referer to the order history page on the
# same host; override `referer` if your region uses a
# different landing page.
[[sources]]
id             = "amazon-pkg-1"
name           = "Amazon package 1"
type           = "amazon"
url            = "https://www.amazon.ca/gp/your-account/ship-track?itemId=...&orderId=...&shipmentId=..."
enabled        = true
check_interval = "30m"
# cookies = "session-id=...; ubid-acbca=...; at-acbca=..."
# referer = "https://www.amazon.ca/gp/css/order-history/"

# Amazon product stock watch. Tracks the buy-box availability
# text (e.g. "Only 8 left in stock."); no cookies needed.
# [[sources]]
# id             = "amazon-beelink-ser8"
# name           = "Beelink SER8 stock"
# type           = "amazon"
# url            = "https://www.amazon.ca/dp/B0D5M6NB2Z"
# enabled        = true
# check_interval = "15m"

# Costco Canada catalog watch. The fetcher polls the
# typeahead suggestions for the search URL's keyword
# (the results page is a JS shell, so html sources can't
# see it). Empty today records a quiet baseline; new
# suggestions notify as additions.
[[sources]]
id             = "costco-ca-leatherman"
name           = "Costco Canada — Leatherman"
type           = "costco"
url            = "https://www.costco.ca/s?keyword=leatherman"
enabled        = true
check_interval = "1h"

# Daily GitHub trending digest (9am server time). One
# notification per new owner/repo across the daily, weekly,
# and monthly windows; quiet days stay silent. A repo
# absent from all windows for longer than forget_after is
# forgotten and may notify again if it re-trends.
[[sources]]
id             = "gh-trending"
name           = "GitHub trending"
type           = "github_trending"
url            = "https://github.com/trending"
enabled        = true
check_interval = "0 9 * * *"
forget_after   = "720h"

# LLM summarizer for page_llm sources. The key itself is never
# stored here — only where to find it. An opencode Go
# subscription (https://opencode.ai/auth) exposes both protocols:
# provider "openai" hits {server}/chat/completions, "anthropic"
# hits {server}/messages. With no model set, page_llm still
# works but sends a static from/to diff.
# [llm]
# provider     = "openai"
# server       = "https://opencode.ai/zen/go/v1"
# model        = "glm-5.3-flash"
# api_key_env  = "OPENCODE_API_KEY"
# api_key_file = "/path/to/key"   # raw key or {"api_key": "..."} JSON
# api_key_path = "opencode-go.key" # dot path into a JSON store (e.g. ~/.pi/agent/auth.json)
# max_tokens   = 300

# Campaign page watched by main content + LLM summary. The
# selector extracts the body text; any change triggers the LLM
# to summarize old-vs-new into a 2-3 sentence notification.
# [[sources]]
# id             = "openprinter"
# name           = "Openprinter campaign"
# type           = "page_llm"
# url            = "https://www.crowdsupply.com/open-tools/openprinter"
# enabled        = true
# check_interval = "30m"
# selector       = "main"   # default; whole main content
# prompt         = "Focus on launch status, pricing, dates, and new updates; ignore press links."
# llm_model      = ""       # blank = global [llm].model

# NFVL team schedule. The fetcher POSTs the esportsdesk form
# (plain GETs return a partial page), so league_id + team_id
# are required; client_id defaults to 2768 (nfvl.ca).
# [[sources]]
# id              = "el-fuego-oct21"
# name            = "El Fuego Oct 21 game"
# type            = "nfvl"
# league_id       = 6972
# team_id         = 677054
# enabled         = true
# check_interval  = "1h"
# ignore_removals = true   # only newly posted games notify
```

To disable a source temporarily, set `enabled = false`. To
remove it entirely, delete the `[[sources]]` block. To add a
new source, use the web UI's **Add** button (which writes the
TOML for you and the daemon hot-reloads).

## Notification behavior

- First run for a source → record baseline, no notification.
- Subsequent run, no diff → no notification.
- `github_file`: content changed → one notification with the
  new file path, size, and a content excerpt.
- `html` / `json`: items added and/or removed → one
  notification with separate **Added:** and **Removed:**
  sections listing the affected entries by their stable
  identifier. High-priority when there are 6+ changes.
  With `ignore_removals = true`, removal-only diffs notify
  nothing and mixed diffs list additions only.
- `page_llm`: main content changed → one notification whose
  body is the LLM's 2-3 sentence summary (or a truncated
  from/to diff when no model is configured / the LLM call
  fails). When the LLM reports no meaningful change (it
  replies `NO_MEANINGFUL_CHANGE` — boilerplate, timestamps,
  or rewording with the same facts), no notification is sent
  and the new baseline is recorded silently.
- `github_trending`: new repos across the three windows → one digest notification with Daily:/Weekly:/Monthly: sections of markdown links. High-priority with 6+ new repos. No truncation: oversized bodies arrive as an attachment file.
- Source fetch fails → one **high-priority warning**
  notification on the first failure, repeats of the identical
  error suppressed (dedup by exact message), a changed error
  or an error after a successful check notifies again.
  The error stays in state (`last_error`) so the web UI
  keeps showing it while suppressed.

## Layout

```
checkdiff/
├── main.go                       # daemon entry point
├── config.go                     # TOML config types + loader
├── source.go                     # Source interface, github_file, html, json
├── notify.go                     # ntfy.sh publisher
├── state.go                      # persistent state (item IDs per source)
├── template.go                   # URL {{...}} substitution
├── schedule.go                   # interval parsing (Go duration + cron)
├── daemon.go                     # per-source goroutine supervisor
├── web.go                        # HTTP server + JSON API
├── firstrun.go                   # auto-generate config on first run
├── configwatch.go                # fsnotify hot-reload
├── web/                          # embedded web UI assets
│   ├── index.html
│   ├── app.js
│   └── style.css
├── contrib/checkdiff.service     # systemd user unit
├── Makefile
└── README.md
```

## Notes / design choices

- **Single binary, no external scheduler.** Per-source goroutines
  own their own schedules. No `launchd` plist, no `systemd`
  timer, no `cron` job. Each source can have its own interval
  (Go duration or cron expression) and they all run in parallel
  inside the daemon.
- **Token auth, always.** The web UI and JSON API require the
  `[web] token` on every request. There is no localhost bypass.
  If the token is empty, the HTTP server does not start (the
  daemon still runs sources; only the HTTP surface is disabled).
- **Hot-reload.** The config file is watched via `fsnotify`.
  Edits are debounced 200ms and trigger a reconcile: new
  sources start, removed sources are cancelled, changed
  sources restart. The in-memory state is preserved so editing
  a URL doesn't fire a flood of "new" notifications. Web UI
  changes (add / edit / delete / settings) write the TOML
  directly; the watcher picks up the change and reloads
  automatically.
- **Token storage in the browser.** The web UI stores the
  token in `localStorage` after the first successful sign-in.
  A 401 response clears it and re-prompts. This means the
  user signs in once per browser; clearing the browser's
  storage signs them out.
- **State migration on upgrade.** Earlier versions stored
  per-source state as `map[string]map[string]bool` (item IDs).
  The current code stores it as `map[string]*SourceState`
  (which includes the same item IDs plus per-source runtime
  fields like `last_run`, `next_run`, `items_hash`, etc.). The
  on-disk format is versioned (v1 → v2) and migrated
  transparently on load — no data loss.
- **No retries, no backoff.** A failure on one tick just means
  we miss changes until the next tick. The first failure notifies
  via ntfy as a high-priority warning; the identical error
  repeating on later ticks is recorded in state but not
  re-notified, so ntfy isn't spammed.
- **Topic URL is the password.** Don't share it.
