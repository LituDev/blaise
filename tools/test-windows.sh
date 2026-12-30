#!/bin/sh
# Runs the Windows programs of build-windows-tests.sh on a Windows machine over
# SSH, as CI does on a machine of its own. The host must run OpenSSH with
# PowerShell as its shell; BLAISE_WIN_HOST names it. Nothing is left there.
set -eu
cd "$(dirname "$0")/.."
host=${BLAISE_WIN_HOST:?set BLAISE_WIN_HOST to an ssh host running Windows}
dir=$(mktemp -d)
far=blaise-tests
trap 'rm -rf "$dir"' EXIT
tools/build-windows-tests.sh "$dir/$far"
cp tools/run-windows-tests.ps1 "$dir/$far/"
scp -q -r "$dir/$far" "$host:$far"
status=0
# shellcheck disable=SC2029 # $far is ours
ssh "$host" "powershell -ExecutionPolicy Bypass -File $far\\run-windows-tests.ps1 $far; \$code = \$LASTEXITCODE; Remove-Item -Recurse $far; exit \$code" || status=1
exit $status
