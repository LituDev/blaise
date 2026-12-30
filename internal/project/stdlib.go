package project

import (
	"io/fs"
	"sort"
	"strings"

	"github.com/LituDev/blaise/internal/ast"
	"github.com/LituDev/blaise/internal/diag"
	"github.com/LituDev/blaise/internal/parser"
	"github.com/LituDev/blaise/std"
)

// addStd adds the modules of the standard library that files use
// with `use std.<module>`, and what those use in turn. A module of the
// project's own with the same name is taken instead: the library is itself a
// project. Its files are not in p.Files, as they are not the project's to
// format or to look through.
func (p *Project) addStd(files []*SourceFile, diags *diag.List) {
	have := map[string]bool{}
	for _, m := range p.Modules {
		have[m.Name] = true
	}
	for _, f := range p.Imports {
		have[f.Library()] = true
	}
	var add func(f *SourceFile, inStd bool)
	add = func(f *SourceFile, inStd bool) {
		if f == nil || f.AST == nil {
			return
		}
		for _, u := range f.AST.Uses {
			var parts []string
			for _, id := range u.Path {
				parts = append(parts, id.Name)
			}
			name := strings.Join(parts, ".")
			switch {
			case have[name]:
			case len(parts) >= 2 && parts[0] == "std":
				base := "src/" + strings.Join(parts, "/")
				s, i := stdFile(base+".api.blz", diags), stdFile(base+".blz", diags)
				if s == nil || i == nil {
					// A module that only binds C++ is a contract of its own.
					// One without either is reported where it is used, as
					// any unknown module.
					if c := publicContract(name, diags); c != nil {
						have[name] = true
						c.name = name
						p.Imports = append(p.Imports, c)
						p.stdHeader(c)
						add(c, true)
					}
					continue
				}
				have[name] = true
				s.IsSurface = true
				// Its examples are tests of the library, not of the program.
				s.AST.Items = withoutExamples(s.AST.Items)
				p.Modules = append(p.Modules, &Module{Name: name, Surface: s, Impl: i, Std: true})
				add(s, true)
				add(i, true)
			case inStd && len(parts) == 1:
				if c := stdFile("imports/"+name+".contract", diags); c != nil {
					have[name] = true
					p.Imports = append(p.Imports, c)
				}
			}
		}
	}
	for _, f := range append(append([]*SourceFile(nil), files...), p.Imports...) {
		add(f, f.Std)
	}
}

// UseStd adds a module of the standard library that the project does not
// use, as if a file of it did, for a tool that shows the module.
func (p *Project) UseStd(name string) {
	var scratch diag.List
	f := &SourceFile{AST: parser.ParseFile("", "use "+name+"\n", &scratch)}
	p.addStd([]*SourceFile{f}, &scratch)
}

// StdModules returns the names of the modules a program can use, sorted.
func StdModules() []string {
	var out []string
	_ = fs.WalkDir(std.Files, "src", func(path string, _ fs.DirEntry, err error) error {
		name, ok := strings.CutSuffix(path, ".api.blz")
		if err == nil && ok && !strings.HasPrefix(name, "src/std/internal/") {
			out = append(out, dotted(strings.TrimPrefix(name, "src/")))
		}
		return err
	})
	contracts, _ := fs.Glob(std.Files, "imports/*.contract")
	for _, c := range contracts {
		b, _ := std.Files.ReadFile(c)
		// See publicContract.
		if name, _, ok := strings.Cut(strings.TrimPrefix(string(b), "// "), ":"); ok && strings.HasPrefix(name, "std.") {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

// publicContract returns the contract that programs use themselves as name,
// std.<path>, or nil: its file has the last part of the path as its name, and
// opens with the whole path. The others are for the library's own modules.
func publicContract(name string, diags *diag.List) *SourceFile {
	c := stdFile("imports/"+name[strings.LastIndex(name, ".")+1:]+".contract", diags)
	if c == nil || !strings.HasPrefix(c.Src, "// "+name+":") {
		return nil
	}
	return c
}

// stdHeader adds the C++ header beside a contract of the library, when it has one,
// under a name that no header of a project's own has.
func (p *Project) stdHeader(c *SourceFile) {
	d := c.AST.Import
	if d == nil {
		return
	}
	name := strings.Trim(d.Header, `"`)
	if text, err := std.Files.ReadFile("imports/" + name); err == nil {
		d.Header = `"std/` + name + `"`
		p.addHeader("std/"+name, string(text))
	}
}

func (p *Project) addHeader(name, text string) {
	if p.Headers == nil {
		p.Headers = map[string]string{}
	}
	p.Headers[name] = text
}

func stdFile(name string, diags *diag.List) *SourceFile {
	b, err := std.Files.ReadFile(name)
	if err != nil {
		return nil
	}
	f := &SourceFile{Path: "<std>/" + name, Src: string(b), ParseOK: true}
	if strings.HasSuffix(name, ".contract") {
		f.IsSurface, f.IsContract, f.Std = true, true, true
		f.AST = parser.ParseContract(f.Path, f.Src, diags)
	} else {
		f.AST = parser.ParseFile(f.Path, f.Src, diags)
	}
	return f
}

// IsStd reports whether p is the standard library itself, under test.
func (p *Project) IsStd() bool { return p.Manifest.Name == "bzstd" }

func withoutExamples(items []ast.Item) []ast.Item {
	var out []ast.Item
	for _, it := range items {
		if itemKind(it) != "example" {
			out = append(out, it)
		}
	}
	return out
}
