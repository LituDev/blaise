// Package emit translates a checked Blaise program into one C++20
// translation unit that includes the runtime header blaise.hpp.
//
// Every value has a fixed C++ type: integers are stored in the smallest
// standard integer type covering their range, and arithmetic is done in
// __int128, where no Blaise expression can overflow (spec 5). Calls are
// hoisted into temporaries so arguments are evaluated left to right.
package emit

import (
	"embed"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"

	"github.com/LituDev/blaise/internal/ast"
	"github.com/LituDev/blaise/internal/check"
	"github.com/LituDev/blaise/internal/types"
)

//go:embed runtime/*.hpp
var runtimeFiles embed.FS

// Runtime is the header that generated code includes as blaise.hpp: the files of
// runtime/, joined in the order of their names.
var Runtime = join(runtimeFiles)

// NoFiniteLoops keeps a loop that never ends a loop. C++ lets the compiler
// assume that a loop with no side effect ends, and clang at -O2 deletes
// such a loop and runs on into whatever code follows (found by blaise fuzz:
// `i = i / 1` in a while loop ended in SIGTRAP). Blaise does not promise
// termination (spec 1), so a program that loops must hang, never do
// something else.
const NoFiniteLoops = "-fno-finite-loops"

// NoFused keeps x * y + z two operations, each rounded. Where the processor has
// one for both, as every arm64 has, C++ may take it, and a program would then print
// other digits on one machine than on another.
const NoFused = "-ffp-contract=off"

// Flags are the C++ compiler flags for generated code: C++20, debug info,
// and the address and undefined-behaviour sanitizers, which stop at the
// first finding.
var Flags = []string{"-std=c++20", "-g", "-O1", "-fno-omit-frame-pointer", NoFiniteLoops, NoFused,
	"-fsanitize=address,undefined", "-fno-sanitize-recover=all",
	"-Wall", "-Wextra", "-Wno-unused-variable", "-Wno-unused-parameter", "-Wno-unused-but-set-variable"}

// ReleaseFlags build optimised code without the sanitizers. The runtime's
// own checks (bounds, overflow on narrowing, capacity) stay in; with
// TrustProofs (added by blaise build when Trusted says so), those the
// checker proved are left out. Joining separate integer operations into
// vector ones (SLP) halves the speed of hashes that keep four lanes, which
// xxHash's own source works around with an empty asm, and gained nothing in
// the other libraries of bench/; loops are still vectorised.
var ReleaseFlags = []string{"-std=c++20", "-O2", NoFiniteLoops, NoFused, "-fno-tree-slp-vectorize",
	"-Wall", "-Wextra", "-Wno-unused-variable", "-Wno-unused-parameter", "-Wno-unused-but-set-variable"}

// BareFlags are what is added for a project with os = "none", but to its tests: no
// library, nothing that needs one behind the scenes, and no register of
// floats, which a kernel does not save.
// On x86-64 an interrupt also writes just below the stack pointer.
func BareFlags(system, arch string) []string {
	flags := []string{"-ffreestanding", "-fno-exceptions", "-fno-rtti", "-fno-threadsafe-statics", "-fno-stack-protector"}
	switch {
	case arch == "arm64" && system == "linux":
		// Atomics by instructions, and not by calls to a library.
		return append(flags, "-mgeneral-regs-only", "-mno-outline-atomics")
	case arch == "arm64":
		return append(flags, "-mgeneral-regs-only")
	case arch != "amd64":
		return flags
	case system == "darwin":
		// Not -mgeneral-regs-only or -mno-sse: the system's headers name
		// long double and _Float16, which those take away.
		return append(flags, "-mno-red-zone", "-mno-implicit-float")
	}
	return append(flags, "-mno-red-zone", "-mno-mmx", "-mno-sse")
}

// HostFlags are what a program built for this machine needs on top of
// Flags (which has them already) or ReleaseFlags. On Linux for arm64 the
// compiler reaches a thread's variables through an offset of 24 bits unless
// told otherwise, and a program whose large temporaries (check.OffStack)
// come to more than 16 MiB does not link.
var HostFlags = hostFlags()

func hostFlags() []string {
	if runtime.GOOS == "linux" && runtime.GOARCH == "arm64" {
		return []string{"-mtls-size=32"}
	}
	return nil
}

func init() { Flags = append(Flags, HostFlags...) }

// Compiler is the C++ compiler a build uses when CXX names none. Clang's code
// for what Blaise emits is some 16% faster than GCC's (bench/libs on a Zen 5),
// so it is taken where it is installed; on macOS c++ is clang.
func Compiler() string {
	if cxx := os.Getenv("CXX"); cxx != "" {
		return cxx
	}
	if runtime.GOOS == "linux" {
		if _, err := exec.LookPath("clang++"); err == nil {
			return "clang++"
		}
	}
	return "c++"
}

// TuneFlags are for a release build by the compiler cxx, whose version it asks.
// What is emitted has more and smaller functions than C++ written by hand, as each
// thing that can fail is one, so both are told to inline more. For clang that
// is worth 10% on a Zen 5 and 6% on an M4, the mean of bench/libs; for GCC, 7%.
func TuneFlags(cxx string) []string {
	out, err := exec.Command(cxx, "--version").Output()
	switch {
	case err != nil:
		return nil
	case strings.Contains(string(out), "clang"):
		return []string{"-mllvm", "-inline-threshold=1000"}
	case strings.Contains(string(out), "Free Software Foundation"):
		// It also warns of copies that a test just above them rules out.
		return []string{"-O3", "-Wno-array-bounds", "-Wno-stringop-overflow", "-Wno-stringop-overread"}
	}
	return nil
}

// CPUFlags build for the processor of that name, and for no older one. MinGW's
// GCC keeps 32-byte vectors on a stack that is aligned to 16 (its bug 54412),
// so there the assembler is told to take the moves that allow it.
func CPUFlags(cpu, cxx string) []string {
	flags := []string{"-march=" + cpu}
	if strings.Contains(cxx, "mingw32-g++") {
		flags = append(flags, "-Wa,-muse-unaligned-vector-move")
	}
	return flags
}

// TrustProofs makes a release program reach a proven index, byte offset or
// narrowing with no test (bz::at, bz::span, bz::conv). A release build gets
// it when Trusted says so; test runners never do: their tests are what
// checks the checker's proofs.
const TrustProofs = "-DBZ_TRUST_PROOFS"

// Trusted reports whether every proof in prog rests on checked facts only,
// so that a release build may leave out the runtime test at each proven
// site (about 10% in bench/lz4). What foreign code returns is checked at the
// call against its declared ranges, and its contract's ensures clauses are
// tested after the call (ensures.go). A clause that cannot be tested is a
// relation nothing checks: a wrong one would make a proof wrong, and only
// the test would stop the access it allowed. When there is one, Trusted is
// false and names its function.
func Trusted(prog *check.Program) (bool, string) {
	for _, m := range prog.Mods {
		for _, f := range m.Funcs {
			if !ensuresCheckable(f) {
				return false, fullName(f)
			}
		}
	}
	return true, ""
}

// Program returns the C++ source of prog. The test runner is compiled in
// when BZ_TEST is defined; otherwise main() runs the program's main, if any.
func Program(prog *check.Program) string { return program(prog, "") }

func program(prog *check.Program, mistake string) string {
	e := &emitter{mistake: mistake, prog: withoutIdle(prog), info: prog.Info}
	return e.program()
}

func (e *emitter) program() string {
	prog := e.prog
	e.sizes = map[*check.Func]*frameSize{}
	e.w("// Generated by blaise from project %s. Do not edit.\n", prog.Proj.Manifest.Name)
	e.defines()
	e.w("#include \"blaise.hpp\"\n")
	e.includes()
	e.types()
	e.consts()
	e.files()
	e.globals()
	e.prototypes()
	e.lightFrames()
	for _, m := range prog.Mods {
		for _, f := range m.Funcs {
			switch {
			case f.Foreign != nil:
				e.foreign(f)
			case f.Decl != nil && f.Decl.Body != nil:
				e.testOnly(f.File.IsTest || f.TestOnly, func() { e.function(f) })
			}
		}
	}
	e.lightBodies()
	e.resetAll()
	e.procServers()
	e.w("\n#ifdef BZ_TEST\n")
	e.tests()
	e.w("#else\n")
	if prog.Main != nil {
		e.w("%s", e.procMain())
		e.w("  bz::check_main_stack();\n")
		e.commitAll()
		e.w("  bz_reset_all(true);\n")
		e.w("  bz::System sys = bz::System::real();\n")
		e.w("  sys.args_ = {argc, argv};\n")
		e.w("  bz::Exit_ r = %s(sys);\n", funcName(prog.Main))
		e.w("  std::fflush(stdout);\n")
		e.w("  if ((bz::trace_flags() & bz::trace_summary) != 0) bz::report_sites(stderr, \"blaise: \");\n")
		e.w("  return bz::leave(r == bz::Exit_::Success_ ? 0 : 1);\n")
		e.w("}\n")
	}
	if HasCAPI(prog) {
		e.capi()
	}
	e.w("#endif\n")
	return e.b.String()
}

// defines asks for the parts of the runtime that the program uses, and says what is
// the most of each thing it may have.
func (e *emitter) defines() {
	prog, limits := e.prog, e.prog.Proj.Manifest
	define := func(name string, on bool) {
		if on {
			e.w("#define %s 1\n", name)
		}
	}
	most := func(name string, n int64, suffix string) {
		if n > 0 {
			e.w("#define %s %d%s\n", name, n, suffix)
		}
	}
	if limits.Bare {
		e.w("#ifndef BZ_TEST\n#define BZ_FREESTANDING 1\n#endif\n")
	}
	define("BZ_NET", usesNet(prog))
	define("BZ_SOCK", hasSockets(prog))
	// The parts that a module of the library binds.
	define("BZ_UDP", usesStd(prog, "std.net.udp"))
	define("BZ_DNS", usesStd(prog, "std.net.dns"))
	define("BZ_OS", usesStd(prog, "std.os"))
	define("BZ_PROCESS", usesStd(prog, "std.os.exec"))
	define("BZ_USER", usesStd(prog, "std.os.user"))
	define("BZ_SIGNAL", usesStd(prog, "std.os.signal"))
	define("BZ_SIMD", usesStd(prog, "std.simd"))
	define("BZ_TERM", usesStd(prog, "cterm"))
	define("BZ_PKI", slices.ContainsFunc([]string{"rsa", "ecdsa", "ecdh", "ed25519", "mlkem", "mldsa", "x509", "tls"},
		func(name string) bool { return usesStd(prog, "std.crypto."+name) }))
	define("BZ_TLS", usesStd(prog, "std.crypto.tls"))
	most("BZ_NET_MAX", limits.NetMax, "")
	define("BZ_TASKS", prog.Threaded() || hasSockets(prog)) // which have a thread
	define("BZ_HEAVY", prog.HasHeavyCalls())
	e.parallelDefine()
	define("BZ_LIGHT", prog.HasLight())
	most("BZ_TASK_MAX", limits.TaskMax, "")
	most("BZ_LIGHT_MAX", limits.LightMax, "")
	most("BZ_CHAN_MAX", limits.ChanMax, "")
	define("BZ_PROC", usesProc(prog))
	most("BZ_HEAP_MAX", limits.HeapMax, "ULL")
	if limits.StackMax > 0 {
		most("BZ_STACK_MAX", limits.StackMax, "ULL")
		most("BZ_MAIN_CAP", MainStack-StackSlack, "ULL")
	}
	define("BZ_COMMIT", limits.Commit == "startup")
}

// files writes what embed puts in the program, as texts: compilers read those
// much faster than lists of numbers.
func (e *emitter) files() {
	for i, f := range e.info.Files {
		e.w("\n// %q\nstatic const char bz_file_%d[%d] =", f.Path, i, len(f.Bytes)+1)
		for part := range slices.Chunk(f.Bytes, 1024) {
			e.w("\n    %s", cquote(string(part)))
		}
		if len(f.Bytes) == 0 {
			e.w(" \"\"")
		}
		e.w(";\n")
	}
}

type emitter struct {
	prog *check.Program
	info *check.Info
	b    strings.Builder

	waits map[*check.Func]bool // the functions that wait, of those that light tasks reach
	light []lightBody          // what runs their frames
	sizes map[*check.Func]*frameSize

	mistake string // see Mistaken
}

func (e *emitter) w(format string, args ...any) { fmt.Fprintf(&e.b, format, args...) }

// testOnly writes what emit writes, inside #ifdef BZ_TEST when it is for
// tests only: what a .test.blz declares is test code, which the program build does
// not have (spec 2), as Rust's #[cfg(test)].
func (e *emitter) testOnly(only bool, emit func()) {
	if !only {
		emit()
		return
	}
	e.w("#ifdef BZ_TEST\n")
	emit()
	e.w("#endif\n")
}

// passing is how a function takes a parameter, on a thread and in a light task.
type passing int

const (
	byCopy   passing = iota // in registers, or an address and a length
	byMove                  // the function owns it, and can move it on
	toChange                // by the address of the caller's
	toRead                  // the same, and const
)

func passed(p *check.Param) passing {
	switch {
	case types.Edited(p.Type):
		return byCopy
	case p.Mode == ast.ModeInout || p.Mode == ast.ModeSet:
		return toChange
	case p.Mode == ast.ModeSink && isOwned(p.Type):
		return byMove
	case !byValue(p.Type):
		return toRead
	}
	return byCopy
}

// signature is how C++ declares f, under this name.
func signature(f *check.Func, name string) string {
	var ps []string
	for _, p := range f.Params {
		t := ctype(p.Type)
		switch passed(p) {
		case toChange:
			t += "&"
		case toRead:
			t = "const " + t + "&"
		}
		name := p.Name
		switch {
		case f.Foreign != nil:
			name = "p_" + p.Name + "_"
		case p.Var != nil:
			name = varName(p.Var)
		}
		if strings.HasSuffix(t, "&") && unaliased(f, p.Type) {
			t += " __restrict__" // macOS headers define __restrict away in C++
		}
		ps = append(ps, t+" "+name)
	}
	if byRef(f) {
		return fmt.Sprintf("void %s(%s)", name, strings.Join(append(ps, ctype(f.Result)+"& r_out"), ", "))
	}
	return fmt.Sprintf("%s %s(%s)", resultType(f), name, strings.Join(ps, ", "))
}

// unaliased reports whether nothing else f reaches can be the storage of its
// parameter of type t, so that the C++ compiler may be told so. Without it
// every byte written through one list makes it load the length and the
// address of every other again. An argument never overlaps an inout or set
// one (check.CheckArgs, spec 6.1), which leaves the tables and states f
// touches: a growable list is never in one (spec 4.3.1), and anything else
// is safe in a function that touches none.
func unaliased(f *check.Func, t types.Type) bool {
	return f.Foreign == nil && (types.Growable(t) || len(f.Reads) == 0 && len(f.Writes) == 0)
}

// byRef reports whether f gives its result through a reference, r_out: an
// array the size of a vector register or less. By value C++ returns it in
// two registers of 64 bits, and a vector load of it then waits until both
// have reached memory (docs/slow.md).
func byRef(f *check.Func) bool {
	ct, ok := f.Result.(*types.Coll)
	if !ok || ct.Kind != types.KindArray || f.Err != nil {
		return false
	}
	size := scalarSize[ctype(ct.Elem)]
	return size > 0 && size*ct.Cap <= 16
}

func resultType(f *check.Func) string {
	if f.Err != nil {
		return ctype(&types.Result{Val: f.Result, Err: f.Err})
	}
	if isUnit(f.Result) {
		return "void"
	}
	return ctype(f.Result)
}

// BigFrame is the frame, in bytes, from which a function is never inlined.
// The stack estimate (check.Func.Frame, spec 11) counts each function as a
// frame of its own and, below a caller, only its deepest callee. A compiler
// that inlines the callees into the caller gives it one frame holding all
// of them side by side: a worker whose jobs each
// run in a function of their own so that one job's buffers are on the stack
// at a time, had a frame of 859 KB at -O2 and 2.3 MB under the sanitizers
// once its jobs were inlined, and overran its task's stack.
const BigFrame = 4096

func (e *emitter) prototypes() {
	for _, m := range e.prog.Mods {
		if len(m.Funcs) == 0 {
			continue
		}
		e.w("\nnamespace %s {\n", nsOf(m.Name))
		for _, f := range m.Funcs {
			// inline is the hint GCC needs to inline at -O2 as a header's
			// functions are: without it the input_wire port ran 16 times
			// slower than the original under MinGW GCC (bench/inputwire).
			// used keeps an out-of-line copy, so a library
			// built to an object file still exports what its .api.blz names.
			// The rest of a module is reached only from this file: static
			// gives it internal linkage, so calls to it are direct and it
			// may be inlined or dropped. As an inline (weak) external
			// symbol, each call went through a dyld stub on macOS
			// (bench/lz4).
			// A function never inlined is not declared inline, which GCC
			// warns of.
			hint := "inline "
			if f.Frame >= BigFrame {
				hint = "__attribute__((noinline)) "
			}
			e.testOnly(f.File.IsTest || f.TestOnly, func() {
				if m.Public[f.Name] && f.Inst == 0 && !m.TestOnly && !m.Std {
					e.w("%s__attribute__((used)) %s;\n", hint, signature(f, ownName(f)))
				} else {
					e.w("[[maybe_unused]] static %s%s;\n", hint, signature(f, ownName(f)))
				}
				if e.waitsLight(f) {
					e.w("[[maybe_unused]] static %s%s;\n", hint, lightForeign(f, lightOwn(f)))
				}
			})
		}
		e.w("}\n")
	}
}

// ---------------------------------------------------------------- bodies

// body makes what emits the body of f.
func (e *emitter) body(f *check.Func) *fnEm {
	return &fnEm{e: e, info: e.info, li: newTree(e.mistake), fn: f, file: f.File.Path, result: f.Result, errT: f.Err}
}

func (e *emitter) function(f *check.Func) {
	fe := e.body(f)
	body := fe.text(func() {
		fe.begin(f.Decl.Body)
		if f.Depth > 0 && f.DepthErr != nil {
			fe.line("static thread_local int depth_ = 0;")
			fe.line("if (depth_ >= %d) return bz::Fail<%s>{%s};", f.Depth, ctype(f.Err), variantValue(f.DepthErr))
			fe.line("bz::DepthGuard guard_(depth_);")
		}
		fe.body(f.Decl.Body.Stmts)
		if f.Err != nil && isUnit(f.Result) {
			fe.line("return %s::okv(bz::Unit{});", resultType(f))
		} else if !isUnit(f.Result) {
			fe.line("bz::trap(\"%s ended without return\");", f.Name)
		}
	})
	e.w("\n%s {\n%s}\n", signature(f, funcName(f)), body)
}

func (e *emitter) tests() {
	type entry struct{ name, fn string }
	var all []entry
	for _, m := range e.prog.Mods {
		for i, t := range m.Tests {
			fe := &fnEm{e: e, info: e.info, li: newTree(""), file: t.File.Path, result: types.Unit}
			body := fe.text(func() {
				fe.begin(t.Decl.Body)
				fe.body(t.Decl.Body.Stmts)
				fe.line("return true;")
			})
			name := fmt.Sprintf("test_%d", i)
			e.w("\nnamespace %s {\nstatic bool %s() {\n%s}\n}\n", nsOf(m.Name), name, body)
			kind := "test"
			if t.IsExample {
				kind = "example"
			}
			label := fmt.Sprintf("%s: %s %q", t.File.Path, kind, check.DecodeText(t.Name))
			all = append(all, entry{label, nsOf(m.Name) + "::" + name})
		}
	}
	e.w("%s  struct T { const char* name; bool (*fn)(); };\n", e.procMain())
	if len(all) == 0 {
		e.w("  std::printf(\"no tests\\n\");\n  return 0;\n}\n")
		return
	}
	e.w("  static const T tests[] = {\n")
	for _, t := range all {
		e.w("    {%s, %s},\n", cquote(t.name), t.fn)
	}
	// Under BLAISE_STRICT a test that hit a hidden-event site fails.
	e.w("  };\n  int failed = 0, noisy = 0;\n")
	e.w("  const bool strict = std::getenv(\"BLAISE_STRICT\") != nullptr;\n")
	e.w("  for (const T& t : tests) {\n")
	e.w("    bz::test_reason[0] = 0;\n    bz_reset_all(false);\n    bz::reset_sites();\n    bool ok = t.fn();\n")
	e.w("    int hid = 0;\n    for (bz::Site* s = bz::sites; s != nullptr; s = s->next) hid += s->hits != 0 ? 1 : 0;\n")
	e.w("    if (hid != 0) noisy++;\n")
	// A task a test left running would run on into the next test, whose
	// reset rewrites its tables and states: the test fails, and the run
	// stops after it.
	e.w("#ifdef BZ_TASKS\n    const bool left = bz::task::running(1000) != 0;\n")
	e.w("    if (left) {\n      ok = false;\n      std::snprintf(bz::test_reason, sizeof bz::test_reason, \"a task it started still runs; the tests after it cannot run safely\");\n    }\n#endif\n")
	e.w("    if (ok && strict && hid != 0) {\n      ok = false;\n      std::snprintf(bz::test_reason, sizeof bz::test_reason, \"carried on past a problem (BLAISE_STRICT)\");\n    }\n")
	e.w("    std::printf(\"%%s %%s\\n\", ok ? \"ok  \" : \"FAIL\", t.name);\n")
	e.w("    if (!ok) {\n      failed++;\n      std::printf(\"     %%s\\n\", bz::test_reason);\n    }\n")
	e.w("    bz::report_sites(stdout, \"     hid \");\n")
	e.w("#ifdef BZ_TASKS\n    if (left) {\n      std::fflush(stdout);\n      return bz::leave(1);\n    }\n#endif\n  }\n")
	e.w("  std::printf(\"%%d passed, %%d failed\", %d - failed, failed);\n", len(all))
	e.w("  if (noisy != 0) std::printf(\", %%d carried on past a problem\", noisy);\n")
	e.w("  std::printf(\"\\n\");\n")
	e.w("  std::fflush(stdout);\n  return bz::leave(failed ? 1 : 0);\n}\n")
}

// join gives the files of fs in one text.
func join(fs embed.FS) string {
	names, err := fs.ReadDir("runtime")
	if err != nil {
		panic(err) // it is in the program
	}
	var b strings.Builder
	for _, n := range names {
		text, err := fs.ReadFile("runtime/" + n.Name())
		if err != nil {
			panic(err)
		}
		b.Write(text)
	}
	return b.String()
}
