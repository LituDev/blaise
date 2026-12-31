// Package project loads a Blaise project from disk, checks its layout
// (spec section 2) and parses its sources.
package project

import (
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/LituDev/blaise/internal/ast"
	"github.com/LituDev/blaise/internal/diag"
	"github.com/LituDev/blaise/internal/format"
	"github.com/LituDev/blaise/internal/parser"
)

// SourceFile is one parsed source with its original text.
type SourceFile struct {
	Path       string // relative to the project root, with forward slashes
	Src        string
	AST        *ast.File
	ParseOK    bool // no lexical or syntax errors
	IsMain     bool
	IsSurface  bool // .api.blz
	IsPart     bool // src/<module>/<part>.blz, a further file of a module
	IsTest     bool // .test.blz, the tests of a module or of main
	IsContract bool // imports/<lib>.contract
	Std        bool // a contract of the standard library
	name       string
}

// Library is the name of the module a contract declares.
func (f *SourceFile) Library() string {
	if f.name != "" {
		return f.name
	}
	return strings.TrimSuffix(path.Base(f.Path), ".contract")
}

// Module pairs a .api.blz with its .blz, the parts that continue the .blz in a
// directory of the module's name, and the .test.blz that holds its tests (spec
// 2).
type Module struct {
	Name    string // dotted path
	Surface *SourceFile
	Impl    *SourceFile
	Parts   []*SourceFile // sorted by path
	Tests   *SourceFile   // nil when the module has no tests
	// TestOnly is a module that is a .test.blz alone: helpers and tests that
	// only the test build has, as Rust's #[cfg(test)] mod (spec 2).
	TestOnly bool
	// Std is a module of the standard library (package std).
	Std bool
}

// ImplFiles returns the .blz, its parts and its .test.blz: the files that see
// the module's private declarations.
func (m *Module) ImplFiles() []*SourceFile {
	var out []*SourceFile
	if m.Impl != nil {
		out = append(out, m.Impl)
	}
	out = append(out, m.Parts...)
	if m.Tests != nil {
		out = append(out, m.Tests)
	}
	return out
}

type Project struct {
	Root      string
	Manifest  *Manifest
	Main      *SourceFile
	MainTests *SourceFile // src/main.test.blz
	Modules   []*Module
	Files     []*SourceFile // every source, sorted by path
	Imports   []*SourceFile // imports/*.contract, sorted by path
	// Headers are the project's own C++ headers, imports/*.h and *.hpp, by name.
	Headers map[string]string
	// MayBlock lets light tasks call C code that may block. Only the tests set it, to
	// run what is written for heavy tasks as light ones too.
	MayBlock bool
}

func rel(root, p string) string {
	r, err := filepath.Rel(root, p)
	if err != nil {
		return p
	}
	return filepath.ToSlash(r)
}

func point(line int) diag.Range {
	return diag.Range{Start: diag.Pos{Line: line, Col: 1}, End: diag.Pos{Line: line, Col: 1}}
}

// Load reads and parses the project at root. Every problem found goes to
// diags; Load returns whatever could be loaded.
func Load(root string, diags *diag.List) *Project {
	p := &Project{Root: root}
	manifestPath := filepath.Join(root, "project.toml")
	if b, err := os.ReadFile(manifestPath); err != nil {
		diags.Errorf(diag.TreeNoManifest, "project.toml", point(1), "project.toml is missing")
	} else {
		p.Manifest = parseManifest("project.toml", string(b), diags)
	}

	srcDir := filepath.Join(root, "src")
	if st, err := os.Stat(srcDir); err != nil || !st.IsDir() {
		diags.Errorf(diag.TreeNoSrc, "src", point(1), "src/ is missing")
		return p
	}

	srcs := &found{
		surfaces: map[string]*SourceFile{},
		impls:    map[string]*SourceFile{},
		tests:    map[string]*SourceFile{},
	}
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		return p.visit(path, d, srcs, diags)
	})

	p.checkMain(diags)
	p.pairModules(srcs, diags)
	p.parseAll(diags)
	p.addStd(p.Files, diags)
	sort.Slice(p.Modules, func(a, b int) bool { return p.Modules[a].Name < p.Modules[b].Name })
	return p
}

// found holds the sources of src/ by module path while the tree is walked:
// the .api.blz, the .blz and the .test.blz of each module.
type found struct {
	surfaces map[string]*SourceFile
	impls    map[string]*SourceFile
	tests    map[string]*SourceFile
}

// The ends of the names of the sources: of a module's code, of what others see of
// it, and of its tests.
const (
	CodeExt    = ".blz"
	SurfaceExt = ".api.blz"
	TestExt    = ".test.blz"
)

// SplitName cuts the end off the name of a source, which is "" for another file.
func SplitName(name string) (base, ext string) {
	for _, ext := range []string{SurfaceExt, TestExt, CodeExt} {
		if base, ok := strings.CutSuffix(name, ext); ok {
			return base, ext
		}
	}
	return name, ""
}

// visit looks at one entry of the walk over the project root. It skips
// hidden directories, checks the names of the directories in src/, loads
// the contracts in imports/ and reports a file that does not belong where
// it is; a source in src/ goes on to addSource.
func (p *Project) visit(path string, d fs.DirEntry, found *found, diags *diag.List) error {
	r := rel(p.Root, path)
	name := d.Name()
	if d.IsDir() {
		if path != p.Root && strings.HasPrefix(name, ".") {
			return filepath.SkipDir
		}
		if strings.HasPrefix(r, "src/") && !isSnake(name) {
			diags.Errorf(diag.TreeModuleName, r, point(1), "directory %s is part of a module path and must be snake_case", name)
		}
		return nil
	}
	_, ext := SplitName(name)
	if strings.HasPrefix(r, "imports/") {
		p.loadImport(path, r, name, diags)
		return nil
	}
	inSrc := strings.HasPrefix(r, "src/")
	if ext == "" {
		if inSrc {
			diags.Errorf(diag.TreeStrayFile, r, point(1), "only .blz, .api.blz and .test.blz files belong in src/")
		}
		return nil
	}
	if !inSrc {
		diags.Errorf(diag.TreeStrayFile, r, point(1), "source files belong in src/")
		return nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		diags.Errorf(diag.TreeStrayFile, r, point(1), "cannot read: %v", err)
		return nil
	}
	p.addSource(r, ext, string(b), found, diags)
	return nil
}

// addSource files one source of src/, at r relative to the root and with
// extension ext, as main, the tests of main or a file of a module, and adds
// it to the project's files unless it is a main.api.blz.
func (p *Project) addSource(r, ext, src string, found *found, diags *diag.List) {
	modPath := strings.TrimSuffix(strings.TrimPrefix(r, "src/"), ext)
	sf := &SourceFile{Path: r, Src: src, IsSurface: ext == SurfaceExt, IsTest: ext == TestExt}
	switch {
	case sf.IsTest:
		if modPath == "main" {
			p.MainTests = sf
		} else {
			found.tests[modPath] = sf
		}
	case modPath == "main":
		if sf.IsSurface {
			diags.Errorf(diag.TreeMainSurface, r, point(1), "main.blz has no .api.blz")
			return
		}
		sf.IsMain = true
		p.Main = sf
	default:
		base := filepath.Base(modPath)
		if !isSnake(base) || strings.HasPrefix(base, "_") {
			diags.Errorf(diag.TreeModuleName, r, point(1), "module name %s must be snake_case", base)
		}
		if sf.IsSurface {
			found.surfaces[modPath] = sf
		} else {
			found.impls[modPath] = sf
		}
	}
	p.Files = append(p.Files, sf)
}

// checkMain reports a src/main.blz that the project's kind forbids or
// needs, and a src/main.test.blz with no src/main.blz to test.
func (p *Project) checkMain(diags *diag.List) {
	if p.Manifest != nil {
		switch {
		case p.Manifest.Kind == "bin" && p.Main == nil:
			diags.Errorf(diag.TreeMain, "src/main.blz", point(1), `a "bin" project needs src/main.blz`)
		case p.Manifest.Kind == "lib" && p.Main != nil:
			diags.Errorf(diag.TreeMain, "src/main.blz", point(1), `a "lib" project has no src/main.blz`)
		}
	}
	if p.MainTests != nil && p.Main == nil {
		diags.Errorf(diag.TreeUnpaired, p.MainTests.Path, point(1), "src/main.test.blz tests src/main.blz, which is missing")
	}
}

// pairModules builds the project's modules from the sources found: each
// .api.blz with its .blz, parts and .test.blz, reporting a half that is missing,
// then each .test.blz left alone as a test-only module. The modules end up
// sorted by name.
func (p *Project) pairModules(found *found, diags *diag.List) {
	surfaces, impls, tests := found.surfaces, found.impls, found.tests
	names := map[string]bool{}
	for k := range surfaces {
		names[k] = true
	}
	for k := range impls {
		names[k] = true
	}
	parts := findParts(surfaces, impls, names, diags)
	var sorted []string
	for k := range names {
		sorted = append(sorted, k)
	}
	sort.Strings(sorted)
	for _, k := range sorted {
		s, i := surfaces[k], impls[k]
		switch {
		case s == nil:
			diags.Errorf(diag.TreeUnpaired, i.Path, point(1), "module %s has no src/%s.api.blz", dotted(k), k)
		case i == nil:
			diags.Errorf(diag.TreeUnpaired, s.Path, point(1), "module %s has no src/%s.blz", dotted(k), k)
		}
		m := &Module{Name: dotted(k), Surface: s, Impl: i, Parts: parts[k], Tests: tests[k]}
		delete(tests, k)
		sort.Slice(m.Parts, func(a, b int) bool { return m.Parts[a].Path < m.Parts[b].Path })
		p.Modules = append(p.Modules, m)
	}

	// A .test.blz with no module beside it is a module of its own that only
	// the test build has.
	var alone []string
	for k := range tests {
		alone = append(alone, k)
	}
	sort.Strings(alone)
	for _, k := range alone {
		base := filepath.Base(k)
		if !isSnake(base) || strings.HasPrefix(base, "_") {
			diags.Errorf(diag.TreeModuleName, tests[k].Path, point(1), "module name %s must be snake_case", base)
		}
		p.Modules = append(p.Modules, &Module{Name: dotted(k), Tests: tests[k], TestOnly: true})
	}
	sort.Slice(p.Modules, func(a, b int) bool { return p.Modules[a].Name < p.Modules[b].Name })
}

// parseAll sorts the project's sources and contracts by path and parses
// each, marking the ones that parsed without an error.
func (p *Project) parseAll(diags *diag.List) {
	sort.Slice(p.Files, func(a, b int) bool { return p.Files[a].Path < p.Files[b].Path })
	for _, f := range p.Files {
		before := diags.Len()
		f.AST = parser.ParseFile(f.Path, f.Src, diags)
		f.ParseOK = diags.Len() == before
	}
	sort.Slice(p.Imports, func(a, b int) bool { return p.Imports[a].Path < p.Imports[b].Path })
	for _, f := range p.Imports {
		before := diags.Len()
		f.AST = parser.ParseContract(f.Path, f.Src, diags)
		f.ParseOK = diags.Len() == before
	}
}

// findParts takes out of impls and names every .blz that is a part of a
// module: one with no .api.blz of its own, directly inside a directory named
// like a module that has both a .api.blz and a .blz. Such a directory holds
// parts only. It returns the parts by module path.
func findParts(surfaces, impls map[string]*SourceFile, names map[string]bool, diags *diag.List) map[string][]*SourceFile {
	parts := map[string][]*SourceFile{}
	var keys []string
	for k := range impls {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if surfaces[k] != nil {
			continue
		}
		owner := path.Dir(k)
		if owner == "." || surfaces[owner] == nil || impls[owner] == nil {
			continue
		}
		f := impls[k]
		f.IsPart = true
		parts[owner] = append(parts[owner], f)
		delete(impls, k)
		delete(names, k)
	}
	var owners []string
	for o := range parts {
		owners = append(owners, o)
	}
	sort.Strings(owners)
	for _, o := range owners {
		if len(parts[o]) > MaxModuleParts {
			f := parts[o][MaxModuleParts]
			diags.Errorf(diag.TreePart, f.Path, point(1), "module %s has %d parts; the limit is %d", dotted(o), len(parts[o]), MaxModuleParts).Expected = fmt.Sprintf("at most %d files in src/%s/", MaxModuleParts, o)
		}
		for k := range names {
			if strings.HasPrefix(k, o+"/") {
				f := surfaces[k]
				if f == nil {
					f = impls[k]
				}
				diags.Errorf(diag.TreePart, f.Path, point(1), "src/%s/ holds the parts of module %s, so it cannot hold module %s", o, dotted(o), dotted(k))
			}
		}
	}
	return parts
}

func dotted(modPath string) string { return strings.ReplaceAll(modPath, "/", ".") }

// Check runs every stage-1 rule over a loaded project: layout, naming,
// size limits, signature pairing and formatting.
func Check(p *Project, diags *diag.List) {
	for _, f := range p.Files {
		checkFile(f, diags)
		if f.ParseOK {
			checkFormatted(f, diags)
		}
	}
	for _, f := range p.Imports {
		if f.ParseOK && !f.Std {
			checkFormatted(f, diags)
			declaredOnce(diags, f)
		}
	}
	for _, m := range p.Modules {
		switch {
		case m.Std: // checked in its own project
		case m.Surface != nil && m.Impl != nil:
			checkPair(m, diags)
		case m.Impl != nil:
			checkSections(m.Impl, map[string]bool{}, diags)
		case m.TestOnly:
			checkSections(m.Tests, map[string]bool{}, diags)
			declaredOnce(diags, m.Tests)
		}
	}
	if p.MainTests != nil {
		checkSections(p.MainTests, map[string]bool{}, diags)
	}
	main := &Module{Impl: p.Main, Tests: p.MainTests}
	declaredOnce(diags, main.ImplFiles()...)
}

// checkFormatted reports a file that `blaise fmt` would change, with an edit
// that replaces the whole file by its formatted text.
func checkFormatted(f *SourceFile, diags *diag.List) {
	want := format.Format(f.AST)
	src := format.Lines(f.Src)
	if want == src {
		return
	}
	got := strings.Split(src, "\n")
	exp := strings.Split(want, "\n")
	line := 1
	for line <= len(got) && line <= len(exp) && got[line-1] == exp[line-1] {
		line++
	}
	d := diags.Errorf(diag.FmtUnformatted, f.Path, point(line), "file is not formatted; run blaise fmt")
	if line <= len(exp) {
		d.Expected = strings.TrimSpace(exp[line-1])
	}
	d.Edit = &diag.Edit{
		Range: diag.Range{Start: diag.Pos{Line: 1, Col: 1}, End: diag.Pos{Line: len(got) + 1, Col: 1}},
		Text:  want,
	}
}

// loadImport reads one file of imports/ (r is its path from the root): a
// contract (spec 14).
func (p *Project) loadImport(path, r, name string, diags *diag.List) {
	ext := filepath.Ext(name)
	lib := strings.TrimSuffix(name, ".contract")
	switch {
	case (ext == ".h" || ext == ".hpp") && strings.Count(r, "/") == 1:
		b, err := os.ReadFile(path)
		if err != nil {
			diags.Errorf(diag.TreeStrayFile, r, point(1), "cannot read: %v", err)
			return
		}
		p.addHeader(name, string(b))
	case ext != ".contract" || strings.Count(r, "/") != 1:
		diags.Errorf(diag.TreeStrayFile, r, point(1), "only imports/<lib>.contract files, and headers they name, belong in imports/")
	case !isSnake(lib):
		diags.Errorf(diag.TreeModuleName, r, point(1), "library name %s must be snake_case", lib)
	default:
		b, err := os.ReadFile(path)
		if err != nil {
			diags.Errorf(diag.TreeStrayFile, r, point(1), "cannot read: %v", err)
			return
		}
		p.Imports = append(p.Imports, &SourceFile{Path: r, Src: string(b), IsSurface: true, IsContract: true})
	}
}
