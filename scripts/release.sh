#!/usr/bin/env bash
# Build release binaries for distribution. Pure Go (modernc.org/sqlite, no
# CGO), so cross-compilation is trivial.
#
#   ./scripts/release.sh            # build dist/ for the matrix + checksums
#   ./scripts/release.sh --tag      # also print the git tag command
#
# Binaries land in dist/tgate_<version>_<os>_<arch>[.exe] with a
# dist/checksums.txt. The version comes from cmd/version.go; the commit is
# stamped in via -ldflags.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

VERSION="$(sed -n 's/^\tVersion = "\(.*\)"$/\1/p' cmd/version.go)"
if [[ -z "$VERSION" || "$VERSION" == *dev* && "$1" != "--allow-dev" ]]; then
  if [[ "$VERSION" == *dev* ]]; then
    echo "refusing to release a dev version string" >&2
    exit 1
  fi
fi
COMMIT="$(git rev-parse --short HEAD 2>/dev/null || echo unknown)"
DIST="$ROOT/dist"
rm -rf "$DIST"
mkdir -p "$DIST"

PLATFORMS="darwin/amd64 darwin/arm64 linux/amd64 linux/arm64 windows/amd64 windows/arm64"

echo "== building tgate $VERSION (commit $COMMIT)"
for p in $PLATFORMS; do
  os="${p%%/*}"; arch="${p##*/}"
  bin="tgate"
  [[ "$os" == "windows" ]] && bin="tgate.exe"
  echo "  $os/$arch"
  CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" go build \
    -ldflags "-X tgate/cmd.Version=$VERSION -X tgate/cmd.Commit=$COMMIT" \
    -o "$DIST/$bin" .
  pkg="tgate_${VERSION}_${os}_${arch}"
  mkdir -p "$DIST/$pkg"
  mv "$DIST/$bin" "$DIST/$pkg/$bin"
  cp LICENSE README.md CHANGELOG.md "$DIST/$pkg/"
  tar -czf "$DIST/$pkg.tar.gz" -C "$DIST" "$pkg"
  rm -rf "$DIST/$pkg"
done

echo "== checksums"
(cd "$DIST" && sha256sum tgate_*.tar.gz > checksums.txt)
ls -la "$DIST"

if [[ "${1:-}" == "--tag" ]]; then
  echo
  echo "tag with:  git tag -a v$VERSION -m \"tgate v$VERSION\""
fi
