#!/bin/sh
# package.sh FOLDER: builds the compiler for each system, on any of them, into FOLDER: an
# archive for each, and SHA256SUMS. The names have no version, so that
# releases/latest/download/NAME stays the same.
set -eu
cd "$(dirname "$0")/.."
mkdir -p "$1"
to=$(cd "$1" && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
for t in linux-amd64 linux-arm64 macos-arm64 windows-amd64; do
  os=${t%-*}
  exe=blaise
  [ "$os" = windows ] && exe=blaise.exe
  dir=$work/$t/blaise
  mkdir -p "$dir"
  CGO_ENABLED=0 GOOS=$(echo "$os" | sed 's/macos/darwin/') GOARCH=${t#*-} \
    go build -trimpath -ldflags '-s -w' -o "$dir/$exe" ./cmd/blaise
  cp LICENSE THIRD_PARTY.md docs/install.md "$dir"
  if [ "$os" = windows ]; then
    (cd "$work/$t" && zip -qr "$to/blaise-$t.zip" blaise)
  else
    tar -czf "$to/blaise-$t.tar.gz" -C "$work/$t" blaise
  fi
done
cd "$to"
if command -v sha256sum >/dev/null; then sha256sum blaise-*; else shasum -a 256 blaise-*; fi >SHA256SUMS
cat SHA256SUMS
