#!/bin/sh
# try-package.sh BLAISE: what docs/install.md promises to someone who has just installed it:
# the first program builds and runs, a test runs, and a program that is wrong is refused.
set -eu
blaise=$1
root=$(cd "$(dirname "$0")/.." && pwd)
"$blaise" version
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
mkdir -p "$work/hello/src"
cd "$work"
# With the ends of lines of Windows, as Notepad writes them.
printf 'name      = "hello"\r\nkind      = "bin"\r\nstack_max = 262144\r\n' >hello/project.toml
printf 'fn main(sys: System) -> Exit {\r\n  sys.stdout.write_line("hello")\r\n  return Exit.Success\r\n}\r\n' >hello/src/main.blz
"$blaise" fmt hello
for how in "" --release; do
  "$blaise" build $how hello
  [ "$(hello/generated/hello | tr -d '\r')" = hello ] || { echo "it does not say hello"; exit 1; }
done
cat >hello/src/main.blz <<'X'
fn main(sys: System) -> Exit {
  sys.stdout.write_line(describe(nth([1, 2, 3], i: 7)))
  return Exit.Success
}

fn nth(xs: Array[U8, 3], i: U32) -> U8 {
  return xs[i]
}
X
"$blaise" check hello >said 2>&1 || true
cat said
grep -q V002 said || { echo "an index that is not proven was accepted"; exit 1; }
cp -R "$root/examples/ratelimit" ratelimit
"$blaise" test ratelimit
echo "all as docs/install.md says"
