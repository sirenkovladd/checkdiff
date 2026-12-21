# Operating the deployed checkdiff instance

Referenced from [`AGENTS.md`](../AGENTS.md). Everything here is
about the **running daemon on the server**, not about changing
the code.

## The instance

- **URL**: `https://checkdiff.sirenko.ca/`
- **Reverse proxy**: Traefik (`/etc/traefik/dynamic/checkdiff.yml`
  on the server) forwards to `127.0.0.1:8765` (the daemon's
  `[web] listen`).
- **Access restriction**: Tailscale CGNAT range +
  `216.180.67.170/32` (the user's home/office). You cannot reach
  the URL from arbitrary networks.

## Authentication

Every request carries the bearer token from the server-side
config. Get it without printing it (it is a credential):

```sh
TOKEN=$(scripts/checkdiff-api token)
```

The raw form is `grep`ping `token` out of
`~/.config/checkdiff/config.toml` over SSH; the script does that
for you and honours `CHECKDIFF_TOKEN` when already set.

Rotate with `POST /api/rotate-token`, which returns the new
token and updates the config in one step. Afterwards, update the
browser's `localStorage` key `checkdiff.token` to match.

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
scripts/checkdiff-api probe <id|url>     # can this be fetched? (see below)
scripts/checkdiff-api run <id>           # trigger an immediate check
scripts/checkdiff-api logs -n 100 <pat>  # server journal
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
`{"<id>": {"items_seen": {...}, "items_count": N, "last_run": "...", "last_error": "", ...}}`.
`last_error` is the first thing to read when a source misbehaves.

`GET /api/sources/<id>/content` shapes by type:

- `json_value` / `amazon` / `page_llm`: `{"type": ..., "value": "<current text>"}`
- `html` / `json` / `track17`: `{"type": ..., "items": [{"id": ..., "title": ...}]}`
- `github_file`: the same as `html`/`json` plus a `commit` object

`GET /api/overview` returns `{"sources": [...], "state": {...},
"config": {...}}` in one round-trip — the same payload the web UI
polls every 5s. `config.web.token` is masked to `"****"`.

`GET /api/sources` is the source of truth for configuration; the
TOML on the server is just its serialised form.

## Adding a source

`POST /api/sources` with the source JSON. Validation runs first,
so a malformed source returns 400 and the config is untouched.

```sh
cat > /tmp/src.json <<'EOF'
{"id":"my-new-source","name":"My new source","type":"json",
 "url":"https://example.com/api","check_interval":"30m","enabled":true}
EOF
scripts/checkdiff-api create /tmp/src.json
```

The `id` is the lookup key — a stable, URL-safe slug. The daemon
rejects duplicates with 400.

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
source's `items_seen` baseline is pruned too, so re-adding the
same id starts clean instead of flooding "new item" notifications.

## Triggering an immediate check

`POST /api/sources/<id>/run` → 202. Non-blocking; a request while
a check is in flight is coalesced silently.

It is safe to call immediately after a create or update: the
runner is spawned by the config reload that follows the write,
and the endpoint waits for it (up to 2s) rather than returning a
spurious 404.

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

`web.token` and `web.listen` apply immediately; other changes
apply on the next config reload. Omit `web.token` to leave it
alone; set it to `""` to disable the web UI entirely.

The API and the TOML stay in sync: API call → in-memory update →
`config.WriteFile` → fsnotify → `config.Load` → `daemon.Reload`.
Editing `~/.config/checkdiff/config.toml` by hand works the same
way, except it skips per-source validation — a bad edit makes the
whole config fail to load, and the daemon keeps the previous one.

## Troubleshooting: a source returns 403, or the page looks wrong

Bot protection is the single most common cause of a dead source,
and header tweaks do not fix it. Run the probe first — it fetches
with the same plain Go client the fetchers use and runs the real
extractor:

```sh
scripts/checkdiff-api probe openprinter          # resolve id → url/type/selector
scripts/checkdiff-api probe https://example.com/page
```

Read the verdict:

| probe says                                   | meaning / next step                                                                                   |
| -------------------------------------------- | ----------------------------------------------------------------------------------------------------- |
| `NOT pollable as-is` + a challenge vendor    | The site cannot be polled. Find a URL that serves the same signal without the challenge.                |
| `reachable, but the extractor found nothing` | The fetch works and the selector is wrong (or the markup changed). Fix `selector`.                     |
| `pollable`                                   | Good; the source should fetch. If the daemon still errors, compare its config (`source <id>`).          |

An Amazon source reporting `availability not found` on a ~4 KB body is
not a captcha and needs no cookies: it is the "continue shopping" bot
check, which the `amazon` fetcher now clears on its own (see
`source/amazon.go`). Real captchas and sign-in redirects still need
`cookies`.

A challenge fingerprint (`Cloudflare`, `AWS WAF`, `Kasada`,
`DataDome`, `Akamai`, …) means JavaScript is required and no
`User-Agent`, `Accept`, or `Referer` combination will get past it.
The scraping fetchers say so themselves: a blocked `GET` names the
vendor instead of returning a bare `403 Forbidden` (see
`source/challenge.go`).
Real precedents in this repo: `amazon` needs session cookies,
`nfvl` POSTs a form behind AWS WAF, `costco` uses a typeahead API
behind Kasada, and a Crowd Supply campaign page is behind a
Cloudflare managed challenge.

**Swapping in a replacement URL.** When the original page is
blocked, prefer the vendor's own site or another feed carrying
the same signal (e.g. a campaign page behind Cloudflare →
`opentools.studio`, which mirrors the campaign state).

Then **`delete` and `create`** rather than `update`. A different
URL means a different page body, so `PUT` would diff two
unrelated documents and fire a "content changed" notification;
delete drops the old baseline, and the recreated source records a
quiet first baseline. Verify with `scripts/checkdiff-api state <id>`
— `items_count: 1`, no `last_error`.

Large pages: never pull an MB-scale page into agent context —
`curl -sS -L --compressed -o /tmp/page.html <url>`, then grep or
script the needle out of the saved file.

## Source types reference

| type              | key fields                                                                                     |
| ----------------- | ---------------------------------------------------------------------------------------------- |
| `github_file`     | `owner`, `repo`, `ref` (default "HEAD"), `path` — uses `gh api`                                |
| `html`            | `selector` (default "h3") — `tag` or `tag.class1.class2`                                       |
| `json`            | `items_path` (default "data"), `id_field` (default "id"), `title_field` (default "name"), `link_field` |
| `json_value`      | `path` — dot-separated JSON path to a scalar                                                   |
| `amazon`          | `cookies` (required for a live session), `referer` (default: order history on the same host)   |
| `costco`          | search URL with a `keyword` param — watches the typeahead suggestions                          |
| `github_trending` | `url` is the trending page; `forget_after` (default 720h) bounds the seen-cache                |
| `nfvl`            | `league_id`, `team_id`, `client_id` (default 2768) — esportsdesk schedule                      |
| `track17`         | 17TRACK buyer account watcher; `cookies` (required, logged-in admin.17track.net Cookie header), `url` defaults to the buyer shipment page, `link` optional — every attached parcel's events/status/memo notify |
| `page_llm`        | `selector` (default "main"), `prompt`, `llm_model` — one LLM summary per content change        |

All types accept `url`, `check_interval` (Go duration ≥ 15s or a
5-field cron), `enabled`, `link`, `topic`, `ignore_removals`,
`hide_source`. Full schema: `source/source.go`.

## Notification shape

Every diff produces a `source.Notification`
(`source/source.go`): `Title`, `Body`, `Priority` (`default`, or
`high` for a 5+ item diff), `Tags` (e.g. `loudspeaker`), `Click`.
`notify` maps these to ntfy headers. Keep `Body` readable as both
plain text and Markdown — a link in it is tappable in the ntfy UI.

An empty `Notification` (no title, no body) means **suppress**:
`check.One` still advances the baseline but publishes nothing.
That is how `page_llm` swallows boilerplate churn the LLM judged
meaningless.
