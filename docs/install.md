# Installing Blaise

Blaise is one program, `blaise`. It needs two others: a C++ compiler, which makes the
final program, and [z3](https://github.com/Z3Prover/z3), which makes the proofs. The steps
below install all three. Each system's are run by [our CI](../.github/workflows/release.yml)
before a release.

This is an alpha: a later version may break your programs.

## Linux

Ubuntu 24.04, Debian 13 or newer:

```bash
sudo apt install g++ z3 curl
```

```bash
curl -fL https://github.com/LituDev/blaise/releases/download/v0.1.0-alpha/blaise-linux-$(dpkg --print-architecture).tar.gz | tar -xz
```

```bash
sudo install blaise/blaise /usr/local/bin/
```

On another distribution, take `g++` (13 or newer) and `z3` from its packages, and the archive
that ends in `amd64` (Intel, AMD) or `arm64`. With clang installed, Blaise uses it instead of g++.

## macOS

On a Mac with an Apple processor, with [Homebrew](https://brew.sh):

```bash
xcode-select --install
```

```bash
brew install z3
```

```bash
curl -fL https://github.com/LituDev/blaise/releases/download/v0.1.0-alpha/blaise-macos-arm64.tar.gz | tar -xz
```

```bash
sudo mkdir -p /usr/local/bin && sudo install blaise/blaise /usr/local/bin/
```

Fetched with a browser instead of `curl`, the program is held back by macOS, since it is not
signed by a registered developer. On a Mac with an Intel processor, [build it](#from-the-source).

## Windows

1. Install [MSYS2](https://www.msys2.org), in its usual folder `C:\msys64`. It has the C++
   compiler and z3.
2. In PowerShell, install both:

   ```powershell
   C:\msys64\usr\bin\pacman.exe -S --needed --noconfirm mingw-w64-ucrt-x86_64-gcc mingw-w64-ucrt-x86_64-z3
   ```

3. Fetch Blaise and unpack it in your own folder:

   ```powershell
   curl.exe -fLO https://github.com/LituDev/blaise/releases/download/v0.1.0-alpha/blaise-windows-amd64.zip
   Expand-Archive blaise-windows-amd64.zip -DestinationPath $HOME
   ```

4. Put both on your PATH, then open a new PowerShell:

   ```powershell
   [Environment]::SetEnvironmentVariable('Path', [Environment]::GetEnvironmentVariable('Path', 'User') + ";$HOME\blaise;C:\msys64\ucrt64\bin", 'User')
   ```

Windows may warn that the program comes from an unknown publisher: it is not signed.

On Windows there are no sanitizers, so `blaise build` always makes the optimised program. Native
Windows is the newest of the three, and the least tried.

## The first program

```bash
blaise version
```

Make a folder `hello` with these two files:

```toml
# hello/project.toml
name      = "hello"
kind      = "bin"
stack_max = 262144
```

```
// hello/src/main.blz
fn main(sys: System) -> Exit {
  sys.stdout.write_line("hello")
  return Exit.Success
}
```

```bash
blaise build hello
```

```bash
./hello/generated/hello
```

On Windows, the program is `hello\generated\hello.exe`. An editor there may end the lines in
its own way, and Blaise then says that the file is not formatted: `blaise fmt hello` repairs it.

Next: [the examples](../examples/README.md), [colours for Visual Studio
Code](../tools/vscode/README.md), and for a coding agent, what `blaise context` prints.

## From the source

With Go 1.27.2 or later, and a C++20 compiler and z3 as above:

```bash
git clone https://github.com/LituDev/blaise
```

```bash
cd blaise && go build -o blaise ./cmd/blaise
```

## When it does not work

| It says | What to do |
|---|---|
| `cannot start the solver "z3"` | z3 is not on the PATH. `BLAISE_Z3` may name the program instead |
| `the C++ compiler failed`, with `executable file not found` | The C++ compiler is not on the PATH. `CXX` may name another |
| `F001 file is not formatted` | `blaise fmt` and the folder |

Anything else: [open an issue](https://github.com/LituDev/blaise/issues).

## Checking and removing

`SHA256SUMS`, beside the archives of a release, has their sums. To remove Blaise, delete the
program; the proofs it keeps are in the folder `blaise` of your user's cache.
