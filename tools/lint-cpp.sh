#!/bin/sh
# Lints the C++ runtime header: formatting (clang-format) and static
# analysis (clang-tidy, configured in .clang-tidy). CI pins both at 23.x;
# set CLANG_FORMAT / CLANG_TIDY to use other binaries.
set -eu
cd "$(dirname "$0")/.."
fmt=${CLANG_FORMAT:-clang-format}
tidy=${CLANG_TIDY:-clang-tidy}
dir=$(mktemp -d)
trap 'rm -rf "$dir"' EXIT
# The runtime is one header, in the files of internal/emit/runtime.
cat internal/emit/runtime/*.hpp >"$dir/blaise.hpp"

"$fmt" --style=file:.clang-format --dry-run --Werror "$dir/blaise.hpp" std/imports/*.hpp examples/skim/imports/*.hpp

# clang-tidy needs a translation unit; one that includes the header is
# enough. It is checked three times: plain; as a release build that trusts the
# checker's proofs, with the optional parts (networking, the system, process
# isolation, std.simd, and TLS where OpenSSL is installed); and as a test build with tasks
# and the sockets that wait themselves, with TLS too.
sysroot=""
if command -v xcrun >/dev/null 2>&1; then
  sysroot="-isysroot $(xcrun --show-sdk-path)"
fi
printf '#include "blaise.hpp"\n' >"$dir/plain.cpp"
tasks='#define BZ_TASKS 1\n#define BZ_LIGHT 1\n#define BZ_PARALLEL 1\n#define BZ_PART_DELAY 1\n#define BZ_TEST 1\n#define BZ_NET 1\n#define BZ_SOCK 1\n#define BZ_STACK_MAX 1048576\n'
features='#define BZ_TASKS 1\n#define BZ_NET 1\n#define BZ_SOCK 1\n#define BZ_PROC 1\n#define BZ_SIMD 1\n#define BZ_TERM 1\n#define BZ_OS 1\n#define BZ_USER 1\n#define BZ_SIGNAL 1\n#define BZ_PROCESS 1\n#define BZ_UDP 1\n#define BZ_DNS 1\n#define BZ_TRUST_PROOFS 1\n'
ssl=""
if pkg-config --exists openssl 2>/dev/null; then
  ssl=$(pkg-config --cflags openssl | sed 's/-I/-isystem /g')
  features="$features"'#define BZ_PKI 1\n#define BZ_TLS 1\n'
  tasks="$tasks"'#define BZ_PKI 1\n#define BZ_TLS 1\n'
fi
printf '%b#include "blaise.hpp"\n' "$features" >"$dir/features.cpp"
printf '%b#include "blaise.hpp"\n' "$tasks" >"$dir/tasks.cpp"
# The headers of std's contracts and of skim's, where what they bind is installed.
own=""
for lib in std/imports/sqlite:sqlite3.h examples/skim/imports/gpu:SDL3/SDL.h; do
  file=${lib%%:*}.hpp
  name=$(basename "$file" .hpp)
  [ -f "$file" ] || continue
  # shellcheck disable=SC2086
  if printf '#include <%s>\n' "${lib#*:}" | "${CXX:-c++}" $(pkg-config --cflags sdl3 2>/dev/null) -x c++ -fsyntax-only - 2>/dev/null; then
    ssl="$ssl $(pkg-config --cflags sdl3 2>/dev/null | sed 's/-I/-isystem /g')"
    # What a contract uses comes before it.
    printf '#include "blaise.hpp"\n#include "%s"\n#include "%s"\n' "$PWD/std/imports/sql.hpp" "$PWD/$file" >"$dir/$name.cpp"
    own="$own $dir/$name.cpp"
  fi
done
# shellcheck disable=SC2086
for tu in "$dir/plain.cpp" "$dir/features.cpp" "$dir/tasks.cpp" $own; do
  # shellcheck disable=SC2086
  "$tidy" --quiet "$tu" --config-file=.clang-tidy -- -std=c++20 -I"$dir" $ssl $sysroot
done
# A Mac sees the code for its own processor only, and can look at the other's too.
if [ "$(uname -sm)" = "Darwin arm64" ]; then
  # shellcheck disable=SC2086
  "$tidy" --quiet "$dir/features.cpp" --config-file=.clang-tidy -- -std=c++20 -target x86_64-apple-macos13 -I"$dir" $ssl $sysroot
fi
echo "C++ runtime: clean"
