#!/usr/bin/env bash
# Cross-compile the Blood checkdiff server for Linux x86-64.
# Needs: blood 0.0.27 and zig 0.17.x (zig cc provides the Linux
# libc/sysroot). Defaults to a static musl binary; set
# ZIG_TARGET=x86_64-linux-gnu for a glibc build.
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
out="${1:-$ROOT/bin/checkdiff}"
case "$out" in
  /*) ;;
  *) out="$PWD/$out" ;;
esac
mkdir -p "$(dirname "$out")"
zig_target="${ZIG_TARGET:-x86_64-linux-musl}"

zig="${ZIG:-}"
if [ -z "$zig" ]; then
  if command -v zig >/dev/null 2>&1; then
    zig="$(command -v zig)"
  else
    for cand in "$HOME"/.local/share/mise/installs/zig/*/bin/zig; do
      [ -x "$cand" ] && zig="$cand"
    done
  fi
fi
if [ -z "$zig" ]; then
  echo "build-linux.sh: zig not found; install zig 0.17.x or set ZIG=/path/to/zig" >&2
  exit 1
fi
blood_bin="${BLOOD:-}"
if [ -z "$blood_bin" ]; then
  # Prefer the local release install over a mise shim, which may not
  # have a global version selected.
  if [ -x "$HOME/.local/blood/blood" ]; then
    blood_bin="$HOME/.local/blood/blood"
  elif command -v blood >/dev/null 2>&1; then
    blood_bin="$(command -v blood)"
  fi
fi
if [ -z "$blood_bin" ]; then
  echo "build-linux.sh: blood not found on PATH or at ~/.local/blood/blood" >&2
  exit 1
fi

tmpdir="$(mktemp -d "${TMPDIR:-/tmp}/blood-cc.XXXXXX")"
trap 'rm -rf "$tmpdir"' EXIT
wrapper="$tmpdir/x86_64-unknown-linux-gnu-clang"
cat > "$wrapper" <<WRAP
#!/usr/bin/env bash
args=()
for a in "\$@"; do
  case "\$a" in
    "--"|"--target=x86_64-unknown-linux-gnu"|"-target"|"x86_64-unknown-linux-gnu") continue ;;
    "-march=x86-64-v3") args+=("-march=x86_64_v3"); continue ;;
    "-march=x86-64-v2") args+=("-march=x86_64_v2"); continue ;;
    "-march=x86-64-v4") args+=("-march=x86_64_v4"); continue ;;
    "-march=x86-64") args+=("-march=x86_64"); continue ;;
    "-Wl,--push-state"|"-Wl,--pop-state"|"-Wl,-z,nopack-relative-relocs") continue ;;
  esac
  args+=("\$a")
done
exec "$zig" cc -target $zig_target "\${args[@]}"
WRAP
chmod +x "$wrapper"

cd "$ROOT/src"
BLOOD_CC="$wrapper" "$blood_bin" build --release --opt s --lto full --target linux-x64 -o "$out"
echo "built $out:"
file "$out"
