# Go's library and Blaise's

`std` follows the library of Go: the same names in the same places, where the
language allows it. This says what became of each of the 180 packages of Go
1.27, without its internal ones. It does not say that a module has every
function of its package: SPEC 17.2 lists those it has. The tests in
`internal/emit` give the same input to most of them and to Go's, and compare
what comes out.

## In `std` under the same name (90)

`archive/tar`, `archive/zip`, `bytes`, `cmp`, `compress/bzip2`,
`compress/flate`, `compress/gzip`, `compress/lzw`, `compress/zlib`,
`container/heap`, `container/list`, `container/ring`, `crypto/aes`,
`crypto/ecdh`, `crypto/ecdsa`, `crypto/ed25519`, `crypto/hkdf`, `crypto/hmac`,
`crypto/hpke`, `crypto/md5`, `crypto/mldsa`, `crypto/mlkem`, `crypto/pbkdf2`,
`crypto/rand`, `crypto/rsa`, `crypto/sha1`, `crypto/sha256`, `crypto/sha3`,
`crypto/sha512`, `crypto/subtle`, `crypto/tls`, `crypto/x509`,
`encoding/ascii85`, `encoding/asn1`, `encoding/base32`, `encoding/base64`,
`encoding/binary`, `encoding/csv`, `encoding/hex`, `encoding/json`,
`encoding/pem`, `encoding/xml`, `flag`, `fmt`, `hash/adler32`, `hash/crc32`,
`hash/crc64`, `hash/fnv`, `hash/maphash`, `html`, `image`, `image/color`,
`image/color/palette`, `image/gif`, `image/jpeg`, `image/png`,
`index/suffixarray`, `log`, `log/slog`, `maps`, `math`, `math/big`, `math/bits`,
`math/cmplx`, `math/rand`, `mime`, `mime/multipart`, `mime/quotedprintable`,
`net/http`, `net/http/cookiejar`, `net/mail`, `net/netip`, `net/smtp`,
`net/textproto`, `net/url`, `os`, `os/signal`, `os/user`, `path`, `regexp`,
`slices`, `strconv`, `strings`, `text/scanner`, `text/tabwriter`, `time`,
`unicode`, `unicode/utf16`, `unicode/utf8`, `uuid`

## Elsewhere, or in the language (28)

| Go | Blaise |
|----|--------|
| `bufio` | `std.os.read_line` for files; a view of bytes and a place in it elsewhere, as `bytes.split_seq` |
| `context` | the language: a task ends with the block that started it; calls that wait take `ms` or `within` |
| `crypto` | only names what others share |
| `crypto/cipher` | `std.crypto.gcm`, and the CBC and CTR modes in `std.crypto.aes` |
| `crypto/x509/pkix` | `std.crypto.x509` |
| `embed` | the language: `embed("file")`, for one file at a time |
| `encoding` | only interfaces; every format has functions of its own |
| `encoding/json/jsontext` | `std.encoding.json`, which gives a token at a time |
| `encoding/json/v2` | `std.encoding.json` |
| `errors` | the language: `error`, `?`, `else |e|` |
| `hash` | only interfaces |
| `image/draw` | `std.image` (`draw`, `crop`), and `dither` in `std.image.color.palette`; no masks |
| `io` | only interfaces; what comes in pieces is given to a function piece by piece |
| `io/fs` | `std.os.files` |
| `io/ioutil` | `std.os.files` |
| `iter` | the language: `for`, and `next` functions |
| `math/rand/v2` | `std.math.rand` |
| `net` | the language: `sys.net`; `std.net.dns`, `std.net.udp`. No Unix sockets |
| `net/http/httputil` | chunked bodies are in `std.net.http`; no reverse proxy |
| `os/exec` | `std.os.exec` |
| `path/filepath` | `std.path` and `std.os.files` |
| `sort` | `std.slices` |
| `structs` | the language: a contract says how a struct is laid out |
| `sync` | the language: tasks and channels |
| `sync/atomic` | the language: tasks and channels; tasks share nothing that changes |
| `testing` | the language: `test` and `example`, and `blaise test` |
| `time/tzdata` | `std.time.zone` reads the system's files; none come with a program |
| `unsafe` | the language: contracts for C and C++, and `std.mmio` |

## Left out (62)

These need reflection, which Blaise does not have: a program there does not know
its types when it runs: `encoding/gob`, `expvar`, `html/template`, `reflect`,
`text/template`, `text/template/parse`.

These are kept in Go for old programs, or are not safe any more: `crypto/des`,
`crypto/dsa`, `crypto/elliptic`, `crypto/rc4`, `log/syslog`, `net/http/cgi`,
`net/http/fcgi`, `net/rpc`, `net/rpc/jsonrpc`.

These are only an interface, whose drivers are not in Go's library either:
`database/sql`, `database/sql/driver`.

These are about Go programs, Go's compiler or its runtime: `crypto/fips140`,
`debug/buildinfo`, `debug/gosym`, `debug/plan9obj`, `go/ast`, `go/build`,
`go/build/constraint`, `go/constant`, `go/doc`, `go/doc/comment`, `go/format`,
`go/importer`, `go/parser`, `go/printer`, `go/scanner`, `go/token`, `go/types`,
`go/version`, `plugin`, `regexp/syntax`, `runtime`, `runtime/cgo`,
`runtime/coverage`, `runtime/debug`, `runtime/metrics`, `runtime/pprof`,
`runtime/race`, `runtime/trace`, `syscall`, `unique`, `weak`.

These read executables, for debuggers and linkers. Nothing stands in the way of
them, but few programs want them: they are for a library of their own:
`debug/dwarf`, `debug/elf`, `debug/macho`, `debug/pe`.

These help to test or to measure Go programs: `crypto/mlkem/mlkemtest`,
`net/http/httptest`, `net/http/httptrace`, `net/http/pprof`,
`testing/cryptotest`, `testing/fstest`, `testing/iotest`, `testing/quick`,
`testing/slogtest`, `testing/synctest`.

## Smaller than Go's

- `std.crypto.hpke` has one suite: X25519, HKDF-SHA-256 and AES-256-GCM.
- `std.net.http.cookiejar` has no list of public suffixes: it knows that `org` is
  one, and not that `co.uk` is.
- `std.net.smtp` signs in with `AUTH PLAIN` only.
- `std.hash.maphash` is SipHash-2-4, so its values are not those of Go, which
  differ from one run to the next.
- `std.log.slog` writes JSON lines; `std.log` writes text.

## Not in Go

`std.container.sets`, `std.crypto.gcm`, `std.math32`, `std.net.dns`,
`std.net.http.client`, `std.net.http.cookie`, `std.net.http.server`, `std.net.http.pieces`,
`std.net.websocket`, `std.net.websocket.line`, `std.os.files`, `std.time.zone`, `std.mmio`, `std.simd`,
`std.net.udp`
