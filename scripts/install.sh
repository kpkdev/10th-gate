#!/usr/bin/env bash
# Install tgate from a GitHub release.
#
#   curl -fsSL https://raw.githubusercontent.com/kpkdev/10th-gate/main/scripts/install.sh | sh
#
# Env overrides:
#   TGATE_VERSION       release to install (default: 0.0.1)
#   TGATE_INSTALL_DIR   where to put the binary (default: /usr/local/bin if
#                       writable, else ~/.local/bin)
#   TGATE_BASE_URL      download base (default: GitHub releases; used by tests)
set -euo pipefail

REPO="kpkdev/10th-gate"
VERSION="${TGATE_VERSION:-0.0.1}"
BASE="${TGATE_BASE_URL:-https://github.com/${REPO}/releases/download/v${VERSION}}"

say() { printf '\033[1m== %s\033[0m\n' "$*"; }
die() { printf 'error: %s\n' "$*" >&2; exit 1; }

# --- platform -------------------------------------------------------------
os="$(uname -s)"
arch="$(uname -m)"
case "$os" in
  Darwin) os=darwin ;;
  Linux)  os=linux ;;
  *) die "unsupported OS $os — download a tarball from the releases page manually (windows included)" ;;
esac
case "$arch" in
  x86_64|amd64) arch=amd64 ;;
  arm64|aarch64) arch=arm64 ;;
  *) die "unsupported arch $arch" ;;
esac
pkg="tgate_${VERSION}_${os}_${arch}.tar.gz"

# --- tools ----------------------------------------------------------------
for t in curl tar; do
  command -v "$t" >/dev/null 2>&1 || die "$t is required"
done
hash256() {
  if command -v sha256sum >/dev/null 2>&1; then sha256sum "$1" | awk '{print $1}'
  elif command -v shasum >/dev/null 2>&1; then shasum -a 256 "$1" | awk '{print $1}'
  else die "need sha256sum or shasum to verify the download"; fi
}

# --- download + verify ----------------------------------------------------
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
say "download tgate $VERSION ($os/$arch)"
curl -fsSL "$BASE/$pkg" -o "$work/$pkg"
curl -fsSL "$BASE/checksums.txt" -o "$work/checksums.txt"
expected="$(awk -v f="$pkg" '$2 == f {print $1}' "$work/checksums.txt")"
[ -n "$expected" ] || die "$pkg not found in checksums.txt (release v$VERSION incomplete?)"
actual="$(hash256 "$work/$pkg")"
[ "$expected" = "$actual" ] || die "checksum mismatch for $pkg (expected $expected, got $actual)"
echo "checksum ok: $actual"

tar -xzf "$work/$pkg" -C "$work"
bin="$work/tgate_${VERSION}_${os}_${arch}/tgate"
[ -x "$bin" ] || die "tarball did not contain an executable tgate binary"

# --- install --------------------------------------------------------------
dir="${TGATE_INSTALL_DIR:-}"
if [ -z "$dir" ]; then
  if [ -w /usr/local/bin ]; then dir=/usr/local/bin
  else dir="$HOME/.local/bin"; fi
fi
mkdir -p "$dir"
cp "$bin" "$dir/tgate"
chmod 0755 "$dir/tgate"
say "installed $dir/tgate"
"$dir/tgate" version

if [[ ":$PATH:" != *":$dir:"* ]]; then
  echo "note: $dir is not on your PATH; add it (e.g. export PATH=\"$dir:\$PATH\")"
fi
echo "next: cd your project && tgate init"
