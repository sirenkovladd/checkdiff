# AGENTS.md

`checkdiff` polls URLs/files on a schedule and sends an ntfy
notification when something changes. It is implemented in
[Blood](https://blood-lang.org/) 0.0.27 (`src/`), with a small
embedded web UI (`web/`) and a token-protected JSON API. The
old Go implementation was removed; its history remains in git and the
benchmark snapshot is in [`docs/comparison.md`](docs/comparison.md).

- User-facing docs: [`README.md`](README.md)
- **Operating the deployed instance** (server URL, API, source
  swaps, troubleshooting): [`docs/operating.md`](docs/operating.md)

## Layout

```
src/                 Blood package (package.blood + package.lock)
  main.blood         entry point, flags, layer wiring, listener loop
  store.blood        shared state, API backend, check execution, state flush
  scheduler.blood    background scheduler dispatching due sources via PoolTasks
  fetchers.blood     source fetchers + type dispatch (HTML parser here too)
  amazon.blood       Amazon headers/interstitial/milestone/product parsing
  llm.blood          page_llm OpenAI/Responses/Anthropic clients + sentinel
  state.blood        binary state codec, legacy JSON import, v1 migration, trending TTL
  config.blood       binary config codec, legacy TOML import, defaults, validation
  binfmt.blood       binary reader/writer primitives
  types.blood        Source/Config/State/Notification/Data structs
  api.blood          HTTP routes + static UI asset responses
  serialize.blood / parse_req.blood / format.blood
  html_parse.blood / jsonutil.blood / http_util.blood / notify.blood / schedule.blood
  assets.blood       generated embedded UI assets (from web/)
  core_tests.blood   unit tests
web/                 index.html, app.js, style.css, favicons
scripts/
  build-linux.sh     static musl Linux x86-64 build via zig cc
  checkdiff-api      SSH/API wrapper for the deployed daemon
  gen_assets.py      web/ -> src/assets.blood
deploy/checkdiff.service  systemd user unit (BLOOD_THREADS=32)
deploy.sh            build + deploy to luiscup
docs/operating.md    runbook for the live instance
docs/comparison.md   historical Go-vs-Blood benchmark
```

## Task routing

- **Config, ops, or "why is this source failing"?** Stop here. Read
  [`docs/operating.md`](docs/operating.md). Do not change fetchers for
  a configuration issue.
- **Adding/changing a fetcher or server behavior?** Read the relevant
  `src/*.blood` files; `src/amazon.blood` is a good example of a
  type-specific parser, `src/fetchers.blood` holds dispatch and HTTP
  fetchers.

## Adding a new source type

1. Add type-specific fields to `Source` in `src/types.blood`
   (`new_source`, `clone_source`).
2. Parse/validate/default fields in `src/config.blood`
   (`parse_source_toml` legacy import, `put_source_binary` /
   `read_source_binary` binary codec, `validate_source`,
   `apply_source_defaults`), and the JSON source body in
   `src/parse_req.blood` + `src/serialize.blood`.
3. Implement the fetcher in `src/fetchers.blood` (or its own
   `.blood` file in the same package), and add a dispatch arm to
   `fetch_source`. Use the shared HTTP helpers in `src/http_util.blood`
   (redirects are followed there) and `src/html_parse.blood`.
4. Update formatting/content handling in `src/format.blood` /
   `src/store.blood` if it is a single-value or special type.
5. Add fields/UI in `web/index.html` + `app.js`, then run
   `python3 scripts/gen_assets.py` to regenerate `src/assets.blood`.
6. Add unit tests to `src/core_tests.blood`.
7. Update the source-type tables in `README.md` and
   `docs/operating.md`.

## Building, testing, linting

Use Blood 0.0.27 at `~/.local/blood/blood` (or on `PATH`). Run from
repo root:

```sh
make check          # blood check
make test           # blood test
make lint           # blood lint (must exit 0; warnings are noisy)
make build          # native release bin/checkdiff
make linux          # static Linux x86-64 bin/checkdiff via zig cc
```

Direct commands:

```sh
export PATH="$HOME/.local/blood:$PATH"
(cd src && blood check && blood test && blood lint)
scripts/build-linux.sh bin/checkdiff
```

`scripts/build-linux.sh` needs zig 0.17.x (from mise or `PATH`) and wraps
`zig cc` for `x86_64-linux-musl`; override `ZIG_TARGET=x86_64-linux-gnu`
for glibc. Run `python3 scripts/gen_assets.py` after any `web/`
change (it regenerates `src/assets.blood`).

CI is not configured after the Go removal; run the checks above before
committing.

## Commits

- Imperative subject ("Add X", not "Added X").
- Body explains the why; the diff shows the what.
- Source-type PRs include `README.md` + `docs/operating.md` table rows
  and regenerated `assets.blood`.

## Deploying

```sh
./deploy.sh
```

Builds the static Blood Linux binary with `scripts/build-linux.sh`,
uploads the binary + `deploy/checkdiff.service` to the `luiscup` SSH
alias, installs to `~/bin/checkdiff`, and restarts the systemd user
service. It does **not** touch the server's config/state — manage
those through the API/UI ([`docs/operating.md`](docs/operating.md)).
The service sets `BLOOD_THREADS=32` because the host has one CPU but
checkdiff is I/O-bound.
