# Operating the deployed checkdiff instance

Referenced from [`AGENTS.md`](../AGENTS.md). Everything here is
about the **running daemon on the server**, not about changing
the code.

## The instance

- **URL**: `https://checkdiff.sirenko.ca/`
- **Host**: `luiscup` (`66.42.73.12`, Linux x86-64). The deployed
  daemon is the static Blood binary at `~/bin/checkdiff`, run by the
  systemd user service `checkdiff.service` with
  `Environment=BLOOD_THREADS=32`.
- **Reverse proxy**: Traefik (`/etc/traefik/dynamic/checkdiff.yml`
  on the server) forwards to `127.0.0.1:8765` (the daemon's
  `[web] listen`).
- **Access restriction**: Tailscale CGNAT range +
  `216.180.67.170/32` (the user's home/office). You cannot reach
  the URL from arbitrary networks.
- **Files**: settings+sources `~/.config/checkdiff/config.bin` (mode
  `0600`); state `~/.local/share/checkdiff/state.bin`. Both are compact
  binary files (magic/version headers), not hand-editable; manage them
  through the web UI/API. Legacy `config.toml`/`state.json` are
  auto-imported on first start when the `.bin` files are absent and
  left untouched for rollback.

## Authentication

Every `/api/*` request carries the bearer token from the server-side
config. Static UI assets are served without auth so the sign-in page
can load. Get the token without printing it (it is a credential):

```sh
TOKEN=$(scripts/checkdiff-api token)
```

The script reads the token over SSH with
`~/bin/checkdiff -print-token` (or greps the legacy `config.toml` if
the `.bin` config does not exist yet); it honours `CHECKDIFF_TOKEN`
when already set.

Rotate with `POST /api/rotate-token`, which returns the new
token and updates the config in one step. Afterwards, update the
browser's `localStorage` key `checkdiff.token` to match (or sign in
again with the new token).

## Use the script, not curl

`scripts/checkdiff-api` wraps the whole API and does the token
lookup. Run `scripts/checkdiff-api --help` for the command list;
the common ones:

```sh
scripts/checkdiff-api sources            # id, type, interval, enabled
scripts/checkdiff-api source <id>        # one source's config as JSON
scripts/checkdiff-api state [id]         # runtime state (truncated)
scripts/checkdiff-api overview           # errors first, then all sources
scripts/checkdiff-api content <id>       # what the "View" dialog shows
scripts/checkdiff-api run <id>           # trigger an immediate check
scripts/checkdiff-api logs -n 100 <pat>  # server journal
scripts/checkdiff-api status             # systemd status
```

`--json` passes the raw API body through; `--full` stops `state`
from truncating long item IDs.

Raw curl is still fine for external consumers; the endpoints are
`GET /api/sources`, `GET /api/state`, `GET /api/overview`,
`GET /api/sources/<id>/content`, `POST|PUT|DELETE /api/sources[/<id>]`,
`POST /api/sources/<id>/run`, `PUT /api/settings`,
`POST /api/rotate-token`. There is deliberately **no**
`GET /api/sources/<id>` — use `scripts/checkdiff-api source <id>`.

## Inspecting state

`GET /api/state` is a flat object keyed by source id:
`{"<id>": {"items_seen": {...}, "items_count": N, "last_run": "...", "next_run": "...", "last_error": "", ...}}`.
`last_error` is the first thing to read when a source misbehaves.

`GET /api/sources/<id>/content` shapes by type:

- `json_value` / `amazon` / `page_llm`: `{"type": ..., "value": "<current text>"}`
- `html` / `json` / `track17`: `{"type": ..., "items": [{"id": ..., "title": ...}]}`
- `github_file`: the same as `html`/`json` plus a `commit` object

`GET /api/overview` returns `{"sources": [...], "state": {...},
"config": {...}}` in one round-trip — the same payload the web UI
polls every 5s. `config.web.token` is masked to `"****"`.

`GET /api/sources` is the source of truth for configuration; the
binary `config.bin` on the server is its persisted form. The daemon also
maintains state: checks update in memory and flush to disk once per
scheduler batch; shutdown writes the top-level `last_run`.

## Adding a source

`POST /api/sources` with the source JSON. Validation runs first,
so a malformed source returns 400 and the config is untouched.

```sh
cat > /tmp/src.json <<'JSON'
{"id":"my-new-source","name":"My new source","type":"json",
 "url":"https://example.com/api","check_interval":"30m","enabled":true}
JSON
scripts/checkdiff-api create /tmp/src.json
```

The `id` is the lookup key — a stable, URL-safe slug. The daemon
rejects duplicates with 400. The in-memory config is updated
immediately; the scheduler picks up the source on its next tick
(≤250 ms).

## Updating a source

`PUT /api/sources/<id>` is a **full replace**: any field you omit
resets to its default. Re-send everything you want to keep. The
`id` in the URL wins; a differing body `id` is ignored.

Long values (Amazon cookies) break shell quoting — build the body
in Python instead:

```python
import json, urllib.request

req = urllib.request.Request(
    "https://checkdiff.sirenko.ca/api/sources/<id>",
    data=json.dumps({
        "id": "<id>", "name": "...", "type": "amazon",
        "url": "https://www.amazon.ca/...",
        "check_interval": "15m", "enabled": True,
        "cookies": "session-id=...; ubid-acbca=...",
    }).encode("utf-8"),
    method="PUT",
    headers={"Authorization": f"Bearer {TOKEN}",
             "Content-Type": "application/json"},
)
urllib.request.urlopen(req).read()
```

## Removing a source

`DELETE /api/sources/<id>` → 204, or 404 for an unknown id. The
source's state is pruned too, so re-adding the same id starts clean
instead of flooding "new item" notifications (the same pruning runs
on config reload/startup for orphan state entries).

## Triggering an immediate check

`POST /api/sources/<id>/run` → 202 for an enabled source. It sets a
pending flag; the background scheduler dispatches the check on its
next tick (≤250 ms). A request while a check is in flight is coalesced
silently. The source must exist in the current in-memory config
(create/update applies immediately).

## Settings and the on-disk config

`PUT /api/settings` takes a partial body — only supplied blocks
override:

```sh
curl -sS -X PUT -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"ntfy":{"topic":"new-topic"},"check":{"interval":"1h"},
       "web":{"listen":"127.0.0.1:8765"}}' \
  https://checkdiff.sirenko.ca/api/settings
```

`web.token` applies immediately. `web.listen` changes trigger a
graceful drain and rebind of the HTTP listener (≤1 s tick + 0.5 s
drain). Omitting `web.token` leaves it unchanged; setting it to `""`
makes subsequent API requests return 401 (the listener stays bound;
restore a non-empty token to regain access).

API calls update in memory and write `config.bin`; the 1-second
polling watcher stats the file, decodes the binary config, and applies
source/settings changes live without a restart (removed-source state
is pruned; invalid writes are ignored and the previous config stays
active). Because the file is binary, make configuration changes
through the web UI or API rather than hand-editing it.

## Troubleshooting: a source fails or returns 403

Start with the state and recent logs:

```sh
scripts/checkdiff-api state <id>
scripts/checkdiff-api logs -n 100 <id>
```

`last_error` and the `-v` journal lines show the actual fetch result:
HTTP status, `no matching elements for selector`, missing cookies, or
a parser failure. Trigger a fresh check and re-read state:

```sh
scripts/checkdiff-api run <id>
scripts/checkdiff-api state <id>
```

Bot protection is the most common cause of a dead source, and header
tweaks do not fix it. Blood fetchers report the HTTP status/error (it
does not currently fingerprint challenge vendors); a `403`, sign-in
redirect, or empty extracted content usually means the page is behind
a JavaScript challenge or requires session cookies. Check whether the
URL still yields the signal in a normal browser; if it requires JS or
a captcha, look for a JSON API or a replacement URL that carries the
same signal. Use `scripts/checkdiff-api content <id>` to see what the
extractor currently sees.

An Amazon source reporting `availability not found` on a ~4 KB body is
usually the "continue shopping" bot-check, which the `amazon` fetcher
clears on its own (`src/amazon.blood`). Real captchas and sign-in
redirects still need `cookies`.

Known cases in this deployment: `amazon` needs session cookies;
`nfvl` POSTs a form behind AWS WAF; `costco` uses a typeahead API
behind Kasada; `17track` needs the logged-in `.17track.net` Cookie
header; a Crowd Supply campaign page was behind a Cloudflare managed
challenge, so the source was pointed at `opentools.studio`, which
mirrors the campaign state.

**Swapping in a replacement URL.** When the original page is
blocked, prefer the vendor's own site or another feed carrying
the same signal. Then **`delete` and `create`** rather than `update`:
a different URL means a different page body, so `PUT` would diff two
unrelated documents and fire a "content changed" notification; delete
drops the old baseline, and the recreated source records a quiet first
baseline. Verify with `scripts/checkdiff-api state <id>` —
`items_count` ≥ 1, no `last_error`.

Large pages: never pull an MB-scale page into agent context —
`curl -sS -L --compressed -o /tmp/page.html <url>`, then grep or
script the needle out of the saved file.

## Source types reference

| type | key fields |
| --- | --- |
| `github_file` | `owner`, `repo`, `ref` (default `HEAD`), `path` — uses `gh api`; optional `-gh` binary on the CLI |
| `html` | `selector` (default `h3`) — `tag` or `tag.class1.class2` |
| `json` | `items_path` (default `data`), `id_field` (default `id`), `title_field` (default `name`), `link_field` |
| `json_value` | `path` — dot-separated JSON path to a scalar |
| `amazon` | `cookies` (required for a live tracking session), `referer` (default: order history on the same host); product pages work without cookies |
| `costco` | search URL with a `keyword` param — watches typeahead suggestions |
| `github_trending` | `url` is the trending page; `forget_after` (default `720h`) bounds the sliding seen-cache |
| `nfvl` | `league_id`, `team_id`, `client_id` (default `2768`) — esportsdesk schedule |
| `parcel` | `tracking_no` (comma/newline separated), `server_name` (default `shipper.ubismartparcel.com`) |
| `track17` | 17TRACK buyer account watcher; `cookies` (required, logged-in admin.17track.net Cookie header), `url` defaults to the buyer shipment page, `link` optional — events, status, memo, and parcel-added markers |
| `page_llm` | `selector` (default `main`), `prompt`, `llm_model` — one LLM summary per meaningful content change |

All types accept `url`, `check_interval` (duration ≥ 15s or a 5-field
cron expression), `enabled`, `link`, `topic`, `ignore_removals`,
`hide_source`. Schema lives in `src/types.blood` and
`src/config.blood`.

## Notification shape

Every diff produces a `Notification` (`src/types.blood`, formatted
in `src/format.blood`): `title`, `body`, `priority` (`default`, or
`high` for a 5+ item diff), `tags` (e.g. `loudspeaker`), and `click`.
`src/notify.blood` maps these to ntfy headers. Keep `body` readable
as both plain text and Markdown — a link in it is tappable in the ntfy
UI.

An empty notification (no title and no body) means **suppress**: the
baseline still advances but nothing is published. That is how
`page_llm` swallows boilerplate churn the LLM judged meaningless.
