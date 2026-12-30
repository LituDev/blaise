// The stack as compiled (spec 11): the checker's frame sizes are estimates
// made from Blaise's types, and the C++ compiler decides the real ones (its
// temporaries, its inlining, its slot sharing, the sanitizers' redzones).
// The build reads the frames the compiler reports (-fstack-usage) and adds
// them up along the call graph the checker knows, from main, from each
// task and from each test, so that what is proven fits is the binary that
// runs.

package emit

import (
	"bufio"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"

	"github.com/LituDev/blaise/internal/ast"
	"github.com/LituDev/blaise/internal/check"
)

// StackUsageFlag makes the compiler write each function's frame size to a
// .su file beside the object.
const StackUsageFlag = "-fstack-usage"

// SanitizerScale is how much larger the sanitizers may make the stack than
// stack_max: their redzones and unshared slots made frames two to three
// times their optimised size with clang, and six times with GCC (bench/ports/cjson). task::go sizes a task's
// thread from it.
const SanitizerScale = 8

// StackSlack is the part of a thread's stack left for the frames no .su
// file shows: the runtime's, the C library's and foreign code's. task::go
// adds it to a task's thread; on the first thread it comes out of
// MainStack.
const StackSlack = 1 << 20

// MainStack is the stack of a program's first thread: the system's 8 MiB
// on macOS and Linux, and what a Windows build asks the linker for
// (WindowsStackFlag).
const MainStack = 8 << 20

// WindowsStackFlag gives a Windows program's first thread MainStack, where
// the linker's own default is 2 MiB.
const WindowsStackFlag = "-Wl,--stack,8388608"

// Frames is the frame size the compiler reports for each function and
// test it kept out of line. One it inlined is missing: its frame is part of
// its caller's.
type Frames struct {
	Func map[*check.Func]int64
	Test map[*check.Test]int64
	// Light is the frame, on the stack of whoever runs the task, of the version
	// of a function for light tasks, with the largest of the loops moved out of
	// it. What outlives a wait is not in it.
	Light map[*check.Func]int64
	Main  int64 // the C++ main, which calls the program's main or the tests
}

// ReadFrames reads the .su file the compiler wrote for prog's object.
func ReadFrames(path string, prog *check.Program) (*Frames, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fr := &Frames{Func: map[*check.Func]int64{}, Test: map[*check.Test]int64{}, Light: map[*check.Func]int64{}}
	testName := func(m *check.Mod, i int) string { return fmt.Sprintf("%s::test_%d", nsOf(m.Name), i) }
	withLoop := map[string]bool{} // the C++ functions that a parallel for is in
	for _, m := range prog.Mods {
		for _, fn := range m.Funcs {
			if fn.Parallel {
				withLoop[funcName(fn)], withLoop[lightName(fn)+"_Run"] = true, true
			}
		}
		for i, t := range m.Tests {
			withLoop[testName(m, i)] = t.Parallel
		}
	}
	// By C++ function: its frame, and those of the blocks of a parallel for in it,
	// which are functions that are called from there, and so count as part of it.
	sizes, blocks := map[string]int64{}, map[string]int64{}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		// file:line:col:name<TAB>bytes<TAB>static|dynamic|dynamic,bounded
		cols := strings.Split(sc.Text(), "\t")
		if len(cols) < 2 {
			continue
		}
		size, err := strconv.ParseInt(strings.TrimSpace(cols[1]), 10, 64)
		if err != nil {
			continue
		}
		name := suName(cols[0])
		if keys := loopKeys(name, withLoop); keys != nil {
			for _, key := range keys {
				blocks[key] += size
			}
			continue
		}
		if name == "main" || strings.HasPrefix(name, "int main(") {
			fr.Main = max(fr.Main, size)
		}
		key := movedLoop.ReplaceAllString(symbolKey(name), "_Loop") // the largest of them counts
		sizes[key] = max(sizes[key], size)
	}
	for _, m := range prog.Mods {
		for _, fn := range m.Funcs {
			own, light := funcName(fn), lightName(fn)
			fr.Func[fn] = sizes[own] + blocks[own]
			fr.Light[fn] = sizes[light+"_Run"] + blocks[light+"_Run"] + sizes[light+"_Loop"]
		}
		for i, t := range m.Tests {
			fr.Test[t] = sizes[testName(m, i)] + blocks[testName(m, i)]
		}
	}
	return fr, sc.Err()
}

// movedLoop ends the name of a loop moved out of a light function.
var movedLoop = regexp.MustCompile(`_Loop\d+$`)

// loopPart is in the name of a block of a parallel for, or of what runs its
// parts: a function with no name in C++, in one of the program.
var (
	loopPart    = regexp.MustCompile(`\$_\d|Ul\w*E\d*_|lambda|bz::parallel|N2bz\d+parallel`)
	mangledFunc = regexp.MustCompile(`N\d+m_`)
	shortFunc   = regexp.MustCompile(`NS[0-9A-Z]*_(L?\d+(?:L_|f_|g\d|test_))`)
)

// loopKeys is symbolKey of the function of in that such a name is in, or nil.
// Clang writes a module a second time as S1_ or the like, without saying which
// it is: the function may then be of any module in the name, and all that fit are
// given, so that a frame is counted twice rather than not at all.
func loopKeys(name string, in map[string]bool) []string {
	if !loopPart.MatchString(name) {
		return nil
	}
	mods := map[string]bool{}
	for _, m := range mangledFunc.FindAllStringIndex(name, -1) { // types come first
		if key := symbolKey("_Z" + name[m[0]:]); in[key] {
			return []string{key}
		}
		if ns := segment(name[m[0]+1:]); ns != "" {
			mods[ns] = true
		}
	}
	for _, m := range demangled.FindAllStringSubmatch(name, -1) {
		if in[m[1]] {
			return []string{m[1]}
		}
	}
	for _, m := range shortFunc.FindAllStringSubmatchIndex(name, -1) {
		var keys []string
		for ns := range mods {
			if key := symbolKey(fmt.Sprintf("_ZN%d%s%s", len(ns), ns, name[m[2]:])); in[key] {
				keys = append(keys, key)
			}
		}
		if keys != nil {
			return keys
		}
	}
	return nil
}

// segment is the first part of a mangled name, written after its length.
func segment(s string) string {
	n := 0
	for n < len(s) && s[n] >= '0' && s[n] <= '9' {
		n++
	}
	k, err := strconv.Atoi(s[:n])
	if err != nil || n+k > len(s) {
		return ""
	}
	return s[n : n+k]
}

var lineCol = regexp.MustCompile(`:\d+:(?:\d+:)?`)

// suName is the function's name in a .su location: file:line:name as Clang
// writes it, file:line:col:name as GCC does. The name may hold colons
// itself (GCC writes it demangled), so it is what follows the first line
// number.
func suName(loc string) string {
	if m := lineCol.FindStringIndex(loc); m != nil {
		return loc[m[1]:]
	}
	return loc
}

var demangled = regexp.MustCompile(`\b(m_[A-Za-z0-9_]+::(?:(?:L_)?(?:f|g[0-9]+)_[A-Za-z0-9_]+|test_[0-9]+))\(`)

// symbolKey is "namespace::name" for a function of the program, from the
// mangled name Clang writes (_ZN14m_core__worker7f_serveE...) or the
// demangled one GCC writes, and "" for anything else (the runtime, a
// lambda, a clone the name does not say whose it is).
func symbolKey(name string) string {
	if m := demangled.FindStringSubmatch(name); m != nil {
		return m[1]
	}
	s, ok := strings.CutPrefix(name, "_ZN")
	if !ok {
		return ""
	}
	seg := func() string {
		s = strings.TrimPrefix(s, "L")
		out := segment(s)
		s = strings.TrimLeft(s, "0123456789")
		s = s[len(out):]
		return out
	}
	ns := seg()
	if !strings.HasPrefix(ns, "m_") {
		return ""
	}
	fn := seg()
	if fn == "" || !strings.HasPrefix(s, "E") {
		return ""
	}
	return ns + "::" + fn
}

// StackLimit is the most stack a path from a root may use in a build:
// stack_max, or SanitizerScale times it under the sanitizers. A task's
// thread is sized from it (task::go); the first thread, which runs main and
// the tests, has MainStack, less StackSlack.
func StackLimit(prog *check.Program, sanitized, task bool) int64 {
	limit := prog.Proj.Manifest.StackMax
	if sanitized {
		limit *= SanitizerScale
	}
	if !task {
		limit = min(limit, MainStack-StackSlack)
	}
	return limit
}

// CheckStack reports each root whose deepest path, with the frames as
// compiled, uses more than StackLimit.
func CheckStack(prog *check.Program, fr *Frames, sanitized bool) []string {
	if prog.Proj.Manifest.StackMax <= 0 {
		return nil
	}
	thread := prog.Stack(func(f *check.Func) int64 { return fr.Func[f] })
	// A light task runs the light version of what waits.
	light := prog.Stack(func(f *check.Func) int64 { return max(fr.Light[f], fr.Func[f]) })
	var out []string
	over := func(what string, u int64, frames string, task bool) {
		limit := StackLimit(prog, sanitized, task)
		if u <= limit {
			return
		}
		why := fmt.Sprintf("stack_max %d", prog.Proj.Manifest.StackMax)
		if sanitized {
			why += fmt.Sprintf(" x %d under the sanitizers", SanitizerScale)
		}
		if !task {
			why += ", and the first thread's 8 MiB less 1 MiB at most"
		}
		out = append(out, fmt.Sprintf("%s uses %d bytes of stack as compiled, more than %d (%s); frames: %s", what, u, limit, why, frames))
	}
	if m := prog.Main; m != nil {
		over("the program", fr.Main+thread.Use(m).Int64(), fmt.Sprintf("main %d -> %s", fr.Main, thread.Path(m)), false)
	}
	for _, kind := range []struct {
		ast.GoKind
		*check.Stack
		what string
	}{{ast.GoHeavy, thread, "the task "}, {ast.GoLight, light, "the light task "}} {
		seen := map[*check.Func]bool{}
		for _, s := range prog.Tasks {
			if s.Kind == kind.GoKind && !seen[s.Fn] {
				seen[s.Fn] = true
				over(kind.what+s.Fn.Name, kind.Use(s.Fn).Int64(), kind.Path(s.Fn), true)
			}
		}
	}
	// A part runs on a thread as large as a task's (parts::offer), and there
	// calls what the function of the loop calls, from the frame of the block.
	// That frame counts in the function's own, so a part takes no more than it.
	// A test's own loops are in the test, which is held to less below.
	for _, m := range prog.Mods {
		for _, f := range m.Funcs {
			for _, w := range []*check.Stack{thread, light} {
				if f.Parallel && (w == thread || fr.Light[f] > 0) {
					over("a part of the parallel for in "+f.Name, w.Use(f).Int64(), w.Path(f), true)
				}
			}
		}
	}
	for _, f := range prog.ThreadCalls {
		over("the callback "+f.Name, thread.Use(f).Int64(), thread.Path(f), true)
	}
	for _, m := range prog.Mods {
		for _, t := range m.Tests {
			below, via := thread.Deepest(t.Callees)
			frames := fmt.Sprintf("main %d -> the test %d", fr.Main, fr.Test[t])
			if via != nil {
				frames += " -> " + thread.Path(via)
			}
			over(fmt.Sprintf("%s: test %q", t.File.Path, check.DecodeText(t.Name)), fr.Main+fr.Test[t]+below.Int64(), frames, false)
		}
	}
	return out
}
