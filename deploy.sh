#!/bin/bash
set -e

# SSH target is a Host alias from ~/.ssh/config (which supplies the
# HostName, User, IdentityFile, etc.). Configure it once, reuse
# everywhere — see §2.2 of docs/server-setup.md.
# Override with CHECKDIFF_SERVER=foo ./deploy.sh if you have multiple.
SERVER="${CHECKDIFF_SERVER:-luiscup}"
SSH="ssh $SERVER"
SCP="scp"

# Where things live on the server. The systemd user service runs as
# the SSH user, so ~-prefixed paths expand on the remote to their
# home (luiscup's deploy.sh uses the same trick).
REMOTE_BIN='~/bin/checkdiff'
REMOTE_CONFIG='~/.config/checkdiff/config.toml'
REMOTE_SERVICE='~/.config/systemd/user/checkdiff.service'

# Local paths. The config is intentionally not deployed from here —
# manage it directly on the server (e.g. via the web UI / API, or
# by hand). This script builds the Blood Linux binary and ships it
# with the systemd unit, then restarts the service.
LOCAL_BIN="bin/checkdiff"
LOCAL_SERVICE="contrib/checkdiff.service"

if [ ! -x "$LOCAL_BIN" ]; then
  echo "error: $LOCAL_BIN not found or not executable; run 'make build' first" >&2
  exit 1
fi

if [ ! -f "$LOCAL_SERVICE" ]; then
  echo "error: $LOCAL_SERVICE not found" >&2
  exit 1
fi

echo "Building Blood binary for linux/amd64..."
if [ ! -x blood/build-linux.sh ]; then
  echo "error: blood/build-linux.sh not found or not executable" >&2
  exit 1
fi
mkdir -p bin
(cd blood && ./build-linux.sh "../$LOCAL_BIN")

# Compute local SHA-256 (always 64 hex chars).
LOCAL_BIN_SHA=$(shasum -a 256 "$LOCAL_BIN" | awk '{print $1}')
LOCAL_SERVICE_SHA=$(shasum -a 256 "$LOCAL_SERVICE" | awk '{print $1}')

# get_remote_sha <remote-path> echoes the remote SHA-256, or an empty
# string if the file doesn't exist. A genuine SSH failure still aborts
# the script (set -e) — only "no such file" is treated as a valid
# empty result, which means "first deploy, treat as different".
#
# Note: $1 is intentionally passed UNQUOTED to the remote shell so
# that '~' gets tilde-expanded to the remote user's home. (Single
# quotes would prevent expansion and '[ -f "~/bin/checkdiff" ]'
# would always fail because no file is literally named '~'.) This
# is safe for the paths this script uses — the deploy target paths
# (~/bin/checkdiff, ~/.config/checkdiff/config.toml) contain no
# spaces. If you ever point this at a path with spaces, quote it
# here and pre-expand ~ on the remote side instead.
get_remote_sha() {
  $SSH "if [ -f $1 ]; then sha256sum $1 | awk '{print \$1}'; else echo ''; fi" 2>/dev/null
}

REMOTE_BIN_SHA=$(get_remote_sha "$REMOTE_BIN")
REMOTE_SERVICE_SHA=$(get_remote_sha "$REMOTE_SERVICE")

# Decide which files to deploy. Anything whose local hash differs from
# the remote hash (including a missing remote file) is on the list.
bin_action="unchanged"
service_action="unchanged"
[ "$LOCAL_BIN_SHA"     != "$REMOTE_BIN_SHA"     ] && bin_action="will deploy"
[ "$LOCAL_SERVICE_SHA" != "$REMOTE_SERVICE_SHA" ] && service_action="will deploy"

short_sha() { echo "${1:0:8}"; }

echo
echo "Comparing:"
if [ -n "$REMOTE_BIN_SHA" ]; then
  printf "  %-7s  local %s  remote %s  → %s\n" \
    "bin"    "$(short_sha "$LOCAL_BIN_SHA")"    "$(short_sha "$REMOTE_BIN_SHA")"    "$bin_action"
else
  printf "  %-7s  local %s  remote (absent)     → %s\n" \
    "bin"    "$(short_sha "$LOCAL_BIN_SHA")"    "$bin_action"
fi
if [ -n "$REMOTE_SERVICE_SHA" ]; then
  printf "  %-7s  local %s  remote %s  → %s\n" \
    "service" "$(short_sha "$LOCAL_SERVICE_SHA")" "$(short_sha "$REMOTE_SERVICE_SHA")" "$service_action"
else
  printf "  %-7s  local %s  remote (absent)     → %s\n" \
    "service" "$(short_sha "$LOCAL_SERVICE_SHA")" "$service_action"
fi
echo

# Short-circuit: nothing to do, so don't restart the service either.
if [ "$bin_action" = "unchanged" ] && [ "$service_action" = "unchanged" ]; then
  echo "Nothing to deploy: bin and service are identical on the server."
  exit 0
fi

# Upload only the files that changed.
[ "$bin_action" = "will deploy" ] && {
  echo "Uploading binary..."
  $SCP "$LOCAL_BIN" "$SERVER:/tmp/checkdiff"
}
[ "$service_action" = "will deploy" ] && {
  echo "Uploading service..."
  $SCP "$LOCAL_SERVICE" "$SERVER:/tmp/checkdiff.service"
}

# Compose the remote install command. The prelude is always run; the
# per-file install steps are only included for changed files. The
# postlude is always run (we restarted the service, so the new
# binary/config is picked up). The service file is patched on the
# remote to use the user's actual binary and config paths (the
# checked-in service file uses /usr/local/bin and /etc paths).
PRELUDE="systemctl --user stop checkdiff.service 2>/dev/null || true; \
  mkdir -p ~/bin ~/.config/checkdiff ~/.local/share/checkdiff ~/.config/systemd/user"

INSTALL=""
[ "$bin_action"    = "will deploy" ] && INSTALL="${INSTALL:+${INSTALL} && }install -m 0755 /tmp/checkdiff $REMOTE_BIN"
[ "$service_action" = "will deploy" ] && INSTALL="${INSTALL:+${INSTALL} && }sed -e 's|/usr/local/bin/checkdiff|$REMOTE_BIN|g' -e 's|/etc/checkdiff/config.toml|$REMOTE_CONFIG|g' /tmp/checkdiff.service > $REMOTE_SERVICE && chmod 0644 $REMOTE_SERVICE"

POSTLUDE="systemctl --user daemon-reload; \
  systemctl --user enable --now checkdiff.service"

echo "Deploying..."
# Join with ';' when one side is empty (e.g. only one file changed)
# so we don't pass an empty `&& ` to the shell.
if [ -z "$INSTALL" ]; then
  $SSH "$PRELUDE; $POSTLUDE"
else
  $SSH "$PRELUDE; $INSTALL; $POSTLUDE"
fi

echo "Done! Status:"
$SSH "systemctl --user status checkdiff.service --no-pager | head -10 && \
  echo '--- last 10 log lines ---' && \
  journalctl --user -u checkdiff.service -n 10 --no-pager || true"
