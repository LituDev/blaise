#!/bin/sh
# Cross-compiles for Windows, with MinGW-w64, the tests of internal/testdata/windows/* and
# internal/testdata/run/*, and the programs of internal/testdata/net that need nothing else, into a
# folder; tools/run-windows-tests.ps1 runs what is there on Windows.
set -eu
cd "$(dirname "$0")/.."
to=${1:?a folder}
mkdir -p "$to"
go build -o "$to/blaise-host" ./cmd/blaise
for dir in internal/testdata/windows/*/ internal/testdata/run/*/; do
  exe=$("$to/blaise-host" test --target windows "$dir")
  cp "$exe" "$to/$(basename "$dir")-test.exe"
done
for name in loop within; do
  exe=$("$to/blaise-host" build --target windows "internal/testdata/net/$name")
  cp "$exe" "$to/net-$name.exe"
done
rm "$to/blaise-host"
