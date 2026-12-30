package emit_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"testing"

	"github.com/LituDev/blaise/internal/emit"
)

// A value with a large list in it costs what the list holds and not what it could
// hold: nobody clears it first, neither the runtime nor what the emitter writes. A
// server lost half of its time to that. The types are those of internal/testdata/run/large as
// they are emitted, made in each way that the C++ makes one, in memory full of 0xA5.
// GCC and clang do not clear the same ones.
func TestLargeIsNotCleared(t *testing.T) {
	prog, refused := asKind(t, "../testdata/run/large", "light")
	if refused != "" {
		t.Fatal(refused)
	}
	src := emit.Program(prog)
	// An array has no constructor of ours, so {} may clear it, except as a member.
	if s := regexp.MustCompile(`bz::Array<.*> \w+\{\};`).FindAllString(src, -1); len(s) != 1 {
		t.Errorf("only the field rows_ should have {}: %q", s)
	}
	// GCC works out what a local optional is made of, and then writes all of it.
	if !regexp.MustCompile(`std::optional<[^;]*Row_> found_\d+\(bz::nothing\(\)\);`).MatchString(src) {
		t.Error("the local found is not made of bz::nothing()")
	}
	if testing.Short() || runtime.GOOS == "windows" {
		t.Skip("builds C++")
	}
	cxx := os.Getenv("CXX")
	if cxx == "" {
		cxx = "c++"
	}
	ns := regexp.MustCompile(`namespace (\w+) \{\nstruct Row_ `).FindStringSubmatch(src)
	if ns == nil {
		t.Fatal("no type Row_ in the C++")
	}
	dir := t.TempDir()
	put(t, filepath.Join(dir, "blaise.hpp"), []byte(emit.Runtime))
	cpp, bin := filepath.Join(dir, "large.cpp"), filepath.Join(dir, "large")
	put(t, cpp, []byte(src+"\nusing namespace "+ns[1]+";"+`
template <class T> void look(const char* how, const void* p) {
  __asm__ volatile("" : "+r"(p) : : "memory");
  const auto* at = static_cast<const unsigned char*>(p);
  const auto n = static_cast<std::size_t>(std::count(at, at + sizeof(T), 0xA5));
  if (n < sizeof(T) / 10 * 9) std::printf("%s: %zu of %zu bytes were written\n", how, sizeof(T) - n, sizeof(T));
}
template <class T, class Make> void kept(const char* how, Make make) {
  alignas(T) static unsigned char at[sizeof(T)];
  std::memset(at, 0xA5, sizeof at);
  void* p = at;
  __asm__ volatile("" : "+r"(p) : : "memory");
  make(p);
  look<T>(how, at);
}
// The same for a local variable: its frame lies where that of paint was.
[[gnu::noinline]] void paint() {
  unsigned char at[1 << 20];
  void* p = at;
  __asm__ volatile("" : "+r"(p) : : "memory");
  std::memset(p, 0xA5, sizeof at);
  __asm__ volatile("" : "+r"(p) : : "memory");
}
#define LOCAL(T, ...)                                       \
  {                                                         \
    struct F {                                              \
      [[gnu::noinline]] static void f() {                   \
        T x __VA_ARGS__;                                    \
        look<T>("local " #T " " #__VA_ARGS__, &x);          \
      }                                                     \
    };                                                      \
    paint();                                                \
    F::f();                                                 \
  }
#define NEW(...)                                                         \
  kept<__VA_ARGS__>(#__VA_ARGS__ "{}", [](void* p) { new (p) __VA_ARGS__{}; }); \
  kept<__VA_ARGS__>(#__VA_ARGS__ "()", [](void* p) { new (p) __VA_ARGS__(); })
#define BARE(...) kept<__VA_ARGS__>(#__VA_ARGS__, [](void* p) { new (p) __VA_ARGS__; })
using Rows3 = bz::Array<Row_, 3>;
using Maybe = std::optional<Row_>;
using ResPage = bz::Res<Page_, bz::Full_>;
using ResMaybe = bz::Res<Maybe, bz::Full_>;
bz::task::ChanSlot<Row_, 1>& slot = bz::task::chans<Row_, 1>()[0];
int main() {
  NEW(Row_); NEW(Page_); NEW(Shelf_); NEW(Got_);
  NEW(bz::Res<Row_, bz::Full_>); NEW(bz::Res<Rows3, bz::Full_>); NEW(bz::Res<Got_, bz::Full_>);
  NEW(bz::List<Row_, 3>); NEW(bz::Queue<Row_, 3>); NEW(std::optional<Row_>);
  BARE(Rows3); BARE(bz::task::ChanSlot<Row_, 3>);
  kept<std::optional<Row_>>("emplace()", [](void* p) { (new (p) std::optional<Row_>)->emplace(); });
  LOCAL(Row_, {}) LOCAL(Page_, {}) LOCAL(Shelf_, {}) LOCAL(Got_, {}) LOCAL(Rows3, )
  LOCAL(ResPage, {}) LOCAL(ResMaybe, {}) LOCAL(Maybe, (bz::nothing()))
  slot.len = 1;
  LOCAL(Maybe, = bz::task::take(bz::Chan<Row_, 1>{}))
}
`))
	args := []string{"-std=c++20", "-O0", "-pthread", cpp, "-o", bin}
	if out, err := exec.Command(cxx, args...).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if out, err := exec.Command(bin).CombinedOutput(); err != nil || len(out) != 0 {
		t.Errorf("%v\n%s", err, out)
	}
}
