#!/usr/bin/env bash
# Builds linux-amd64-casaos-message-bus-<version>.tar.gz with the same layout as the upstream release asset.
#
#   docker run --rm --platform linux/amd64 -v "$PWD":/src -w /src golang:1 release/build.sh
#
# Output goes to dist/. Needs Go 1.26.x (GOTOOLCHAIN is pinned below), GNU tar and network access
# for `go generate` (oapi-codegen v1.12.4) and the module downloads.
set -euo pipefail

cd "$(dirname "$0")/.."

VERSION="${1:-$(cat release/VERSION)}"   # e.g. v0.4.18
NAME=casaos-message-bus
OUT="linux-amd64-${NAME}-${VERSION}.tar.gz"

export GOTOOLCHAIN="${GOTOOLCHAIN:-go1.26.12}"
export GOOS=linux GOARCH=amd64
# Everything here is pure Go (glebarez/sqlite, no cgo), so a static binary needs no C toolchain.
export CGO_ENABLED=0

COMMIT="$(git rev-parse --short HEAD 2>/dev/null || echo unknown)"
DATE="$(git log -1 --format=%cI 2>/dev/null || date -u +%Y-%m-%dT%H:%M:%SZ)" # commit date keeps rebuilds comparable

go generate ./...   # codegen/ is not committed

rm -rf dist && mkdir -p dist/stage
cp -a build dist/stage/build
mkdir -p dist/stage/build/sysroot/usr/bin

go build -trimpath \
  -tags "musl netgo osusergo" \
  -ldflags "-X main.commit=${COMMIT} -X main.date=${DATE} -s -w -extldflags \"-static\"" \
  -o "dist/stage/build/sysroot/usr/bin/${NAME}" .

chmod 755 "dist/stage/build/sysroot/usr/bin/${NAME}"

# the binary must report the version we are releasing
if [ "$(uname -m)" = x86_64 ]; then
  got="$("dist/stage/build/sysroot/usr/bin/${NAME}" -v)"
  [ "$got" = "$VERSION" ] || { echo "binary reports ${got}, expected ${VERSION}" >&2; exit 1; }
fi

# files + symlinks only (the upstream asset has no directory entries), fixed owner/order/mtime
(cd dist/stage && find build ! -type d -print0 | LC_ALL=C sort -z |
  tar --null --no-recursion --owner=0 --group=0 --numeric-owner \
      --mtime="${DATE}" -cf - -T - | gzip -9n > "../${OUT}")

(cd dist && sha256sum "${OUT}" > "${OUT}.sha256")
rm -rf dist/stage
ls -l "dist/${OUT}" "dist/${OUT}.sha256"
