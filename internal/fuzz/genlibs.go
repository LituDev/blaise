package fuzz

import (
	"fmt"
	"math/rand/v2"
	"strings"
)

// genLibs makes a program of two tasks and main, and of two C libraries, each of which
// only one of the three may call (spec 13.3). The libraries see to it themselves: one
// that a second thread enters stops the program. Each function keeps to the library of
// who calls it, but now and then, and the checker has to refuse each program that does
// not: straight, through a call, a function given by its name, or a value released.
//
// Not made: a function given to C, which calls it on a thread of its own, and tests.
// internal/testdata/unproven/tasklibs has those.
func genLibs(r *rand.Rand) Tree {
	g := newMaker(r, libRules)
	libs := []string{"one", "two", ""}
	r.Shuffle(len(libs), func(i, j int) { libs[i], libs[j] = libs[j], libs[i] })
	body := func(who int, near string) string { // 0 and 1 are the tasks, and 2 is main
		out := ""
		for range 1 + r.IntN(3) {
			as, from := who, "calls"
			if r.IntN(8) == 0 { // mostly by a function that another calls too, which is harder to see
				as, from = r.IntN(3), g.pick("shared", "shared", "calls")
			}
			if libs[as] == "" {
				from = "idle"
			}
			g.set("lib", libs[as], "who", fmt.Sprint(as), "near", fmt.Sprintf(near, as))
			out += "  " + strings.ReplaceAll(g.fill("$"+from), "\n", "\n  ") + "\n"
		}
		return out
	}
	code := strings.Replace(libPrelude, "$main", body(2, "near%d()"), 1)
	for who := range 3 {
		code += fmt.Sprintf("\nfn near%d()\n  reads left, right\n{\n%s}\n", who, body(who, "far%d()"))
		g.set("lib", libs[who])
		far := "  idle()\n"
		if libs[who] != "" {
			far = "  " + g.fill("$plain") + "\n"
		}
		code += fmt.Sprintf("\nfn far%d() {\n%s}\n", who, far)
		if who < 2 {
			code += fmt.Sprintf("\nfn task%d()\n  reads left, right\n{\n%s}\n", who, body(who, "near%d()"))
		}
	}
	t := program("task_max = 4\nchan_max = 4\nheap_max = 65536\n", code)
	t["src/main.blz"] = "use one\nuse two\n\n" + t["src/main.blz"]
	t["imports/lib.h"] = libHeader
	for i, name := range libs {
		if name != "" {
			t["imports/"+name+".contract"] = strings.ReplaceAll(libContract, "LIB", fmt.Sprint(i))
		}
	}
	return t
}

var libRules = grammar{
	"calls": {"$plain", "$plain", "$near", "far$who()", "runs(far$who)", "runs(fn() { $lib.enter() })", "if left.take() is some(_b) { idle() }",
		"if right.take() is some(_b) { idle() }", "left.send(one.make(), within: 0) else { left.close() }", "right.send(two.make(), within: 0) else { right.close() }"},
	"plain":  {"$lib.enter()", "let _b = $lib.make()", "for _i in 0..3 { $lib.enter() }", "let _h = some($lib.make())"},
	"shared": {"far$who()", "runs(far$who)", "if left.take() is some(_b) { idle() }", "if right.take() is some(_b) { idle() }"},
	"idle":   {"$near", "far$who()", "runs(far$who)", "idle()", "idle()"},
}

const libPrelude = `state left: Chan[one.Buf, max 2] = chan()

state right: Chan[two.Buf, max 2] = chan()

fn main(sys: System) -> Exit
  reads left, right
{
  let a = go heavy task0() else |e| {
    sys.stderr.write_line(describe(e))
    return Exit.Failure
  }
  let b = go heavy task1() else |e| {
    ended(a, sys: sys)
    sys.stderr.write_line(describe(e))
    return Exit.Failure
  }
$main  ended(a, sys: sys)
  ended(b, sys: sys)
  return Exit.Success
}

fn ended(t: sink Task, sys: System) {
  t.join(within: 5000) else |e| sys.stderr.write_line(describe(e))
}

fn idle() {
}

fn runs(f: fn()) {
  f()
}
`

const libContract = `import cpp "lib.h" {
  type Buf = owned "void*" release "lib_free<LIB>" never blocks

  fn make() -> Buf
    = "lib_make<LIB>()"
    nothrow
    never blocks

  fn enter()
    = "lib_use<LIB>()"
    nothrow
    never blocks
}
`

// libHeader is the libraries. A thread is known by where its own byte is.
const libHeader = `#pragma once
#include <atomic>
#include <cstdio>
#include <cstdlib>
template <int N> inline std::atomic<const void*> lib_owner{nullptr};
template <int N> inline void lib_use() {
  static thread_local char me;
  const void* none = nullptr;
  if (!lib_owner<N>.compare_exchange_strong(none, &me) && none != &me) {
    std::fputs("two threads in one library\n", stderr);
    std::abort();
  }
}
template <int N> inline void* lib_make() { lib_use<N>(); return std::malloc(1); }
template <int N> inline void lib_free(void* p) { lib_use<N>(); std::free(p); }
`
