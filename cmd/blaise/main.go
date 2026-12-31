// Command blaise is the Blaise compiler front end.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/LituDev/blaise/docs"
	"github.com/LituDev/blaise/internal/check"
	"github.com/LituDev/blaise/internal/cimport"
	"github.com/LituDev/blaise/internal/diag"
	"github.com/LituDev/blaise/internal/emit"
	"github.com/LituDev/blaise/internal/format"
	"github.com/LituDev/blaise/internal/parser"
	"github.com/LituDev/blaise/internal/project"
)

// version is that of the language and of the tool (SPEC.md).
const version = "0.1.0-alpha"

const usage = `usage: blaise <command> [flags] [paths]

commands:
  check [--json] [dir]              parse, type-check and prove the project
  build [--release] [--cpu NAME] [--json] [dir]  check, emit C++ to generated/ and compile it
  test [--release] [--strict] [dir] check, then build and run the examples and tests
  audit [--json] [dir]              list every place the program can carry on past a problem
  mutate [--json] [dir]             change operators and constants; report the changes no test notices
  fuzz [flags] [seed dirs]          mutate projects and run what still checks under the sanitizers:
                                    a crash, a sanitizer report or a failed proof is a compiler bug
  fmt [--check] [--json] [paths]    rewrite .blz and .contract files in canonical form
  import [flags] <lib> <header>     draft imports/<lib>.contract from a C header with clang
                                    (or from Win32 metadata with --winmd)
  summary [--json] [--dir d] [mod]  print the public surface of a module, or of every module
  doc [--json] [--dir d] <symbol>   print a declaration and its documentation, without the body
  refs [--json] [--dir d] <symbol>  list every place a declaration is named
  context                           print a one-page guide to the language and these tools, for models
  grammar                           print the grammar of source files in GBNF, for constrained generation
  version                           print the version
`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	switch os.Args[1] {
	case "check":
		os.Exit(runCheck(os.Args[2:]))
	case "fmt":
		os.Exit(runFmt(os.Args[2:]))
	case "build":
		os.Exit(runBuild(os.Args[2:], false))
	case "test":
		os.Exit(runBuild(os.Args[2:], true))
	case "import":
		os.Exit(runImport(os.Args[2:]))
	case "audit":
		os.Exit(runAudit(os.Args[2:]))
	case "fuzz":
		os.Exit(runFuzz(os.Args[2:]))
	case "mutate":
		os.Exit(runMutate(os.Args[2:]))
	case "summary":
		os.Exit(runSummary(os.Args[2:]))
	case "doc":
		os.Exit(runDoc(os.Args[2:]))
	case "refs":
		os.Exit(runRefs(os.Args[2:]))
	case "context":
		fmt.Print(docs.Context)
	case "grammar":
		fmt.Print(docs.Grammar)
	case "version", "--version":
		fmt.Println("blaise " + version)
	case "help", "-h", "--help":
		fmt.Print(usage)
	default:
		fmt.Fprintf(os.Stderr, "blaise: unknown command %q\n\n%s", os.Args[1], usage)
		os.Exit(2)
	}
}

func report(diags *diag.List, asJSON bool) int {
	diags.Sort()
	if asJSON {
		_ = diags.WriteJSON(os.Stdout)
	} else {
		diags.WriteText(os.Stderr)
	}
	if diags.Len() > 0 {
		return 1
	}
	return 0
}

func runCheck(args []string) int {
	fl := flag.NewFlagSet("check", flag.ExitOnError)
	asJSON := fl.Bool("json", false, "print diagnostics as JSON")
	_ = fl.Parse(args)
	dir := "."
	if fl.NArg() > 0 {
		dir = fl.Arg(0)
	}
	var diags diag.List
	analyze(dir, &diags)
	return report(&diags, *asJSON)
}

// analyze loads, checks and proves the project at dir. The program is nil
// when the front end found errors.
func analyze(dir string, diags *diag.List) (*project.Project, *check.Program) {
	p := project.Load(dir, diags)
	project.Check(p, diags)
	if diags.Len() > 0 {
		return p, nil
	}
	solver, err := check.NewSolver()
	if err != nil {
		fmt.Fprintf(os.Stderr, "blaise: %v; obligations that need the solver will be reported\n", err)
		solver = nil
	}
	defer solver.Close()
	solver.UseCache(check.DefaultCacheDir())
	prog := check.Check(p, solver, diags)
	return p, prog
}

func runFmt(args []string) int {
	fl := flag.NewFlagSet("fmt", flag.ExitOnError)
	check := fl.Bool("check", false, "report unformatted files instead of rewriting them")
	asJSON := fl.Bool("json", false, "print diagnostics as JSON")
	_ = fl.Parse(args)
	paths := fl.Args()
	if len(paths) == 0 {
		paths = []string{"."}
	}
	var files []string
	for _, p := range paths {
		st, err := os.Stat(p)
		if err != nil {
			fmt.Fprintf(os.Stderr, "blaise fmt: %v\n", err)
			return 2
		}
		if !st.IsDir() {
			files = append(files, p)
			continue
		}
		_ = filepath.WalkDir(p, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() && path != p && strings.HasPrefix(d.Name(), ".") {
				return filepath.SkipDir
			}
			if !d.IsDir() && (strings.HasSuffix(path, ".blz") || strings.HasSuffix(path, ".contract")) {
				files = append(files, path)
			}
			return nil
		})
	}
	var diags diag.List
	for _, path := range files {
		b, err := os.ReadFile(path)
		if err != nil {
			fmt.Fprintf(os.Stderr, "blaise fmt: %v\n", err)
			return 2
		}
		before := diags.Len()
		parse := parser.ParseFile
		if strings.HasSuffix(path, ".contract") {
			parse = parser.ParseContract
		}
		f := parse(path, string(b), &diags)
		if diags.Len() != before {
			continue // never rewrite a file that does not parse
		}
		out := format.Format(f)
		if out == format.Lines(string(b)) {
			continue
		}
		if *check {
			diags.Errorf(diag.FmtUnformatted, path, diag.Range{Start: diag.Pos{Line: 1, Col: 1}, End: diag.Pos{Line: 1, Col: 1}}, "file is not formatted; run blaise fmt")
			continue
		}
		if err := os.WriteFile(path, []byte(out), 0o644); err != nil {
			fmt.Fprintf(os.Stderr, "blaise fmt: %v\n", err)
			return 2
		}
		if !*asJSON {
			fmt.Println(path)
		}
	}
	return report(&diags, *asJSON)
}

// buildFlags are the C++ compiler's flags for a build of prog.
func buildFlags(p *project.Project, prog *check.Program, release, tests bool, target string) []string {
	flags := append([]string{}, emit.Flags...)
	bare := p.Manifest.Bare && !tests
	if release || target != "" || bare {
		flags = append([]string{}, emit.ReleaseFlags...)
		if target == "" {
			flags = append(flags, emit.HostFlags...)
		}
		// A release program leaves out the runtime test of each proven site
		// unless a proof may rest on a foreign ensures. The tests always keep
		// it, to check the checker.
		if ok, _ := emit.Trusted(prog); ok && !tests {
			flags = append(flags, emit.TrustProofs)
		}
	}
	if bare {
		flags = append(flags, emit.BareFlags(runtime.GOOS, runtime.GOARCH)...)
	}
	return flags
}

// cxxJob is the C++ compiler's part of the command `name`, on the file src.
type cxxJob struct{ name, src string }

// run runs the compiler or the linker and reports whether it succeeded.
func (j cxxJob) run(cxx string, args []string) bool {
	msg, err := exec.Command(cxx, args...).CombinedOutput()
	if why, much := emit.TooMuch(string(msg)); much && err != nil {
		fmt.Fprintf(os.Stderr, "blaise %s: %s\n", j.name, why)
		return false
	}
	_, _ = os.Stderr.Write(msg)
	if err != nil {
		fmt.Fprintf(os.Stderr, "blaise %s: the C++ compiler failed on %s: %v\n", j.name, j.src, err)
	}
	return err == nil
}

// compile makes the object file obj, again with other flags when its tables are
// too large for these.
func (j cxxJob) compile(cxx string, flags []string, obj string) bool {
	args := slices.Concat(flags, []string{"-c", j.src, "-o", obj})
	if !j.run(cxx, args) {
		return false
	}
	far := emit.FarFlags(obj)
	return far == nil || j.run(cxx, append(far, args...))
}

// runBuild checks the project, writes generated/<name>.cpp and blaise.hpp,
// and compiles them with the address and undefined-behaviour sanitizers, or
// optimised without them under --release. With tests set, it compiles the test runner and runs it.
func runBuild(args []string, tests bool) int {
	name := "build"
	if tests {
		name = "test"
	}
	fl := flag.NewFlagSet(name, flag.ExitOnError)
	asJSON := fl.Bool("json", false, "print diagnostics as JSON")
	release := fl.Bool("release", false, "optimise (-O2) and leave out the sanitizers")
	cpu := fl.String("cpu", "", `the processor to build for, as the C++ compiler names it: "native" is this one, "x86-64-v3" any x86-64 since 2013 or so (default: any)`)
	target := fl.String("target", "", `cross-compile: "windows" builds a static .exe with MinGW-w64, optimised`)
	strict := fl.Bool("strict", false, "test: fail a test that carried on past a problem")
	_ = fl.Parse(args)
	if *target != "" && *target != "windows" {
		fmt.Fprintf(os.Stderr, "blaise %s: unknown target %q; the only one is windows\n", name, *target)
		return 2
	}
	here := *target == "" // it is built for this machine
	if here && runtime.GOOS == "windows" {
		*target = "windows" // MinGW-w64, which has no sanitizers
	}
	dir := "."
	if fl.NArg() > 0 {
		dir = fl.Arg(0)
	}
	var diags diag.List
	p, prog := analyze(dir, &diags)
	if diags.Len() > 0 || prog == nil {
		return report(&diags, *asJSON)
	}
	out := filepath.Join(dir, "generated")
	if err := os.MkdirAll(out, 0o755); err != nil {
		fmt.Fprintf(os.Stderr, "blaise %s: %v\n", name, err)
		return 2
	}
	src := filepath.Join(out, p.Manifest.Name+".cpp")
	if err := os.WriteFile(filepath.Join(out, "blaise.hpp"), []byte(emit.Runtime), 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "blaise %s: %v\n", name, err)
		return 2
	}
	if err := os.WriteFile(src, []byte(emit.Program(prog)), 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "blaise %s: %v\n", name, err)
		return 2
	}
	if emit.HasCAPI(prog) && !tests {
		if err := os.WriteFile(filepath.Join(out, p.Manifest.Name+".h"), []byte(emit.CHeader(prog)), 0o644); err != nil {
			fmt.Fprintf(os.Stderr, "blaise %s: %v\n", name, err)
			return 2
		}
	}
	cxx, linker := emit.Compiler(), emit.Compiler()
	var tune []string // for what is compiled, not for the link
	if *target == "windows" {
		cxx, tune = emit.WindowsCompiler()
		linker = cxx
		if cxx == "clang++" {
			linker = emit.WindowsLinker
		}
	}
	flags := buildFlags(p, prog, *release, tests, *target)
	if !tests && !p.Manifest.Bare && (*release || *target != "") {
		tune = append(tune, emit.TuneFlags(cxx)...)
	}
	if *cpu != "" {
		flags = append(flags, emit.CPUFlags(*cpu, cxx)...)
	}
	cflags, libs := emit.ForeignFlags(prog, *target == "")
	flags = append(flags, cflags...)
	bin := filepath.Join(out, p.Manifest.Name)
	job := cxxJob{name: name, src: src}
	if !tests && prog.Main == nil {
		// A library is an object file, linked by its user.
		bin += ".o"
		if !job.compile(cxx, slices.Concat(flags, tune), bin) {
			return 2
		}
		fmt.Println(bin)
		return 0
	}
	if tests {
		bin += "-test"
		flags = append(flags, "-DBZ_TEST")
	}
	// The program is compiled to an object first, with the size of each
	// frame written beside it, and the stack it uses as compiled is checked
	// before it is linked (spec 11).
	obj := bin + ".o"
	if !job.compile(cxx, slices.Concat(flags, tune, []string{emit.StackUsageFlag}), obj) {
		return 2
	}
	fr, err := emit.ReadFrames(strings.TrimSuffix(obj, ".o")+".su", prog)
	if err != nil {
		fmt.Fprintf(os.Stderr, "blaise %s: the compiler wrote no frame sizes: %v\n", name, err)
		return 2
	}
	sanitized := slices.ContainsFunc(flags, func(f string) bool { return strings.HasPrefix(f, "-fsanitize=") })
	if over := emit.CheckStack(prog, fr, sanitized); len(over) > 0 {
		for _, o := range over {
			fmt.Fprintf(os.Stderr, "blaise %s: %s\n", name, o)
		}
		return 1
	}
	if *target == "windows" {
		bin += ".exe"
		flags = append(flags, "-static", emit.WindowsStackFlag)
		res, err := emit.WindowsResources(out)
		if err != nil {
			fmt.Fprintf(os.Stderr, "blaise %s: %v\n", name, err)
			return 2
		}
		libs = append(libs, res)
	}
	if !job.run(linker, append(append(append([]string{}, flags...), obj, "-o", bin), libs...)) {
		return 2
	}
	if !tests || !here {
		if !tests {
			fmt.Fprint(os.Stderr, emit.LightSizes(prog))
		}
		fmt.Println(bin)
		return 0
	}
	run := exec.Command(bin)
	run.Stdout, run.Stderr = os.Stdout, os.Stderr
	asan := "abort_on_error=0"
	if runtime.GOOS == "linux" {
		asan += ":detect_leaks=1"
	}
	run.Env = append(os.Environ(), "ASAN_OPTIONS="+asan, "UBSAN_OPTIONS=print_stacktrace=1:halt_on_error=1")
	if *strict {
		run.Env = append(run.Env, "BLAISE_STRICT=1")
	}
	if err := run.Run(); err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return ee.ExitCode()
		}
		fmt.Fprintf(os.Stderr, "blaise test: %v\n", err)
		return 2
	}
	return 0
}

// list is a repeatable string flag.
type list []string

func (l *list) String() string     { return strings.Join(*l, ",") }
func (l *list) Set(v string) error { *l = append(*l, v); return nil }

func runImport(args []string) int {
	fl := flag.NewFlagSet("import", flag.ExitOnError)
	var links, matches, owned, cflags list
	fl.Var(&links, "link", "a library to link (repeatable; default: <lib>)")
	fl.Var(&matches, "match", "a function or constant name, a prefix ending in _, or * for all the header declares itself (repeatable; default: <lib>_)")
	fl.Var(&owned, "owned", "CTYPE=release: a handle type and the function that releases it (repeatable)")
	fl.Var(&cflags, "cflag", "an argument for clang, such as -I/opt/include (repeatable)")
	target := fl.String("target", "", `"windows" parses the headers as MinGW-w64 sees them`)
	winmd := fl.String("winmd", "", "read Win32 metadata (Windows.Win32.winmd) instead of a header; <header> defaults to windows.h")
	out := fl.String("o", "", "write the draft here instead of standard output")
	fl.Usage = func() {
		fmt.Fprint(os.Stderr, "usage: blaise import [flags] <lib> <header>\n       blaise import --winmd <file> --match <Function> [flags] <lib> [header]\n\nDrafts a contract from a C header or from Win32 metadata (spec 14). Review the draft before use.\n\n")
		fl.PrintDefaults()
	}
	_ = fl.Parse(args)
	nargs := fl.NArg() == 2 || (*winmd != "" && fl.NArg() == 1)
	if !nargs || (*target != "" && *target != "windows") {
		fl.Usage()
		return 2
	}
	o := cimport.Options{Lib: fl.Arg(0), Header: fl.Arg(1), Links: links, Match: matches, Args: cflags, Windows: *target == "windows", Owned: map[string]string{}}
	for _, kv := range owned {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || k == "" || v == "" {
			fmt.Fprintf(os.Stderr, "blaise import: --owned wants CTYPE=release, not %q\n", kv)
			return 2
		}
		o.Owned[k] = v
	}
	var text string
	var err error
	switch {
	case *winmd != "":
		if len(matches) == 0 {
			fmt.Fprintln(os.Stderr, "blaise import: --winmd needs --match: the metadata holds the whole Windows API")
			return 2
		}
		text, err = cimport.GenerateWinmd(o, *winmd)
	default:
		text, err = generateHeader(o, links, cflags)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "blaise import: %v\n", err)
		return 1
	}
	if *out == "" {
		fmt.Print(text)
		return 0
	}
	if err := os.WriteFile(*out, []byte(text), 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "blaise import: %v\n", err)
		return 1
	}
	return 0
}

// generateHeader drafts a contract from a C header through clang.
func generateHeader(o cimport.Options, links, cflags list) (string, error) {
	if o.Windows && len(links) == 0 {
		o.Links = []string{"kernel32"}
	}
	if len(cflags) == 0 && !o.Windows {
		if c, err := exec.Command("pkg-config", "--cflags", o.Lib).Output(); err == nil {
			o.Args = strings.Fields(string(c))
		}
	}
	// clang looks for <header> in its own folders only.
	if _, err := os.Stat(o.Header); err == nil && !filepath.IsAbs(o.Header) {
		o.Args = append(o.Args, "-I.")
	}
	return cimport.Generate(o)
}
