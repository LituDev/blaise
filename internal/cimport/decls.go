// The types a header declares: structs, enums, what typedefs stand for and
// the constants, read from Clang's dump of the whole header.

package cimport

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// decls are the types that functions may name. A key is the type as Clang spells
// it: "struct Color", "enum Mode".
type decls struct {
	res     map[string]string // what each typedef stands for
	structs map[string]*cstruct
	enums   map[string]*cenum
	consts  []cconst         // those that --match selects
	funcs   []map[string]any // every function, when --match has *
}

type cstruct struct {
	fields []cparam
	bad    string // why it cannot be mirrored
}

type cenum struct {
	name   string // as C code spells the type
	values []cconst
}

type cconst struct {
	name  string
	value string // decimal
}

// readDecls gathers what the top-level declarations nodes hold. Clang gives an
// unnamed struct or enum the name of its typedef.
func readDecls(nodes []map[string]any) *decls {
	d := &decls{res: map[string]string{}, structs: map[string]*cstruct{}, enums: map[string]*cenum{}}
	unnamed := map[string]map[string]any{}
	for _, n := range nodes {
		name := str(n, "name")
		switch str(n, "kind") {
		case "FunctionDecl":
			d.funcs = append(d.funcs, n)
		case "RecordDecl", "EnumDecl":
			if name == "" {
				unnamed[str(n, "id")] = n
			} else {
				d.tag(n, name, tagOf(n)+" "+name)
			}
		case "TypedefDecl":
			ty, _ := n["type"].(map[string]any)
			d.res[name] = str(ty, "qualType")
			for _, k := range kids(n) {
				own, _ := k["ownedTagDecl"].(map[string]any)
				if own == nil {
					own, _ = k["decl"].(map[string]any)
				}
				if u := unnamed[str(own, "id")]; u != nil {
					d.res[name] = tagOf(u) + " " + name
					d.tag(u, name, name)
				}
			}
		}
	}
	return d
}

func tagOf(n map[string]any) string {
	if str(n, "kind") == "EnumDecl" {
		return "enum"
	}
	return str(n, "tagUsed")
}

// tag notes the struct or enum n; spelled is what C code writes for it.
func (d *decls) tag(n map[string]any, name, spelled string) {
	key := tagOf(n) + " " + name
	if tagOf(n) == "enum" {
		if e := readEnum(n, spelled); len(e.values) > 0 {
			d.enums[key] = e
		}
		return
	}
	if whole, _ := n["completeDefinition"].(bool); !whole {
		return
	}
	s := &cstruct{}
	if tagOf(n) != "struct" {
		s.bad = "it is a union"
	}
	for _, k := range kids(n) {
		switch str(k, "kind") {
		case "FieldDecl":
			ty, _ := k["type"].(map[string]any)
			s.fields = append(s.fields, cparam{Name: str(k, "name"), Type: str(ty, "qualType")})
			if bits, _ := k["isBitfield"].(bool); bits {
				s.bad = str(k, "name") + " is a bit field"
			}
			if str(k, "name") == "" {
				s.bad = "a member has no name"
			}
		case "RecordDecl":
			if str(k, "name") == "" {
				s.bad = "a struct in it has no name"
			}
		}
	}
	if len(s.fields) == 0 && s.bad == "" {
		s.bad = "it is empty"
	}
	d.structs[key] = s
}

func readEnum(n map[string]any, spelled string) *cenum {
	e := &cenum{name: spelled}
	next := int64(0)
	for _, k := range kids(n) {
		if str(k, "kind") != "EnumConstantDecl" {
			continue
		}
		if v := constValue(k); v != "" {
			x, err := strconv.ParseInt(v, 10, 64)
			if err != nil {
				return &cenum{} // past I64
			}
			next = x
		}
		e.values = append(e.values, cconst{name: str(k, "name"), value: strconv.FormatInt(next, 10)})
		next++
	}
	return e
}

// constValue is the value of the first constant expression in n.
func constValue(n map[string]any) string {
	for _, k := range kids(n) {
		if str(k, "kind") == "ConstantExpr" {
			if v := str(k, "value"); v != "" {
				return v
			}
		}
		if v := constValue(k); v != "" {
			return v
		}
	}
	return ""
}

// decls reads every declaration of the header.
func (c *clang) decls(funcs bool) (*decls, error) {
	src, clean, err := c.source("")
	if err != nil {
		return nil, err
	}
	defer clean()
	cmd := exec.Command(c.bin, append(append([]string{}, c.args...), "-x", "c", "-fsyntax-only", "-Xclang", "-ast-dump=json", src)...)
	var errb bytes.Buffer
	cmd.Stderr = &errb
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	nodes, err := topLevel(out, funcs)
	_, _ = io.Copy(io.Discard, out)
	runErr := cmd.Wait()
	switch {
	case err != nil && runErr != nil:
		return nil, fmt.Errorf("clang failed on %s: %w\n%s", c.o.Header, runErr, tail(errb.String(), 20))
	case err != nil:
		return nil, fmt.Errorf("reading clang's JSON: %w", err)
	}
	return readDecls(nodes), nil
}

// topLevel reads the types among the declarations of a whole dump, one at a time:
// the dump of a large header has a hundred megabytes. With funcs, the functions
// too.
func topLevel(r io.Reader, funcs bool) ([]map[string]any, error) {
	dec := json.NewDecoder(r)
	if _, err := dec.Token(); err != nil {
		return nil, err
	}
	var nodes []map[string]any
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return nil, err
		}
		if key != "inner" {
			var skip json.RawMessage
			if err := dec.Decode(&skip); err != nil {
				return nil, err
			}
			continue
		}
		if _, err := dec.Token(); err != nil {
			return nil, err
		}
		for dec.More() {
			var raw json.RawMessage
			if err := dec.Decode(&raw); err != nil {
				return nil, err
			}
			var head struct{ Kind string }
			if err := json.Unmarshal(raw, &head); err != nil {
				return nil, err
			}
			if head.Kind != "RecordDecl" && head.Kind != "EnumDecl" && head.Kind != "TypedefDecl" && !(funcs && head.Kind == "FunctionDecl") {
				continue
			}
			var n map[string]any
			if err := json.Unmarshal(raw, &n); err != nil {
				return nil, err
			}
			nodes = append(nodes, n)
		}
		if _, err := dec.Token(); err != nil {
			return nil, err
		}
	}
	return nodes, nil
}

// source writes a file that includes the header, with extra after it.
func (c *clang) source(extra string) (path string, clean func(), err error) {
	dir, err := os.MkdirTemp("", "blaise-import-")
	if err != nil {
		return "", nil, err
	}
	clean = func() { _ = os.RemoveAll(dir) }
	path = filepath.Join(dir, "import.c")
	if err := os.WriteFile(path, []byte(fmt.Sprintf("#include <%s>\n%s", c.o.Header, extra)), 0o644); err != nil {
		clean()
		return "", nil, err
	}
	return path, clean, nil
}

var defineRe = regexp.MustCompile(`(?m)^#define ([A-Za-z_]\w*) (.+)$`)

// constants are the macros and enum values that --match selects and that are
// integers. Clang says what each macro comes to.
func (c *clang) constants(d *decls, filters []string) ([]cconst, error) {
	var out []cconst
	seen := map[string]bool{}
	wanted := func(name string) bool {
		for _, m := range filters {
			if matches(m, name) && !seen[name] {
				seen[name] = true
				return true
			}
		}
		return false
	}
	var keys []string
	for k := range d.enums {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		for _, v := range d.enums[k].values {
			if wanted(v.name) {
				out = append(out, v)
			}
		}
	}
	src, clean, err := c.source("")
	if err != nil {
		return nil, err
	}
	defer clean()
	text, err := exec.Command(c.bin, append(append([]string{}, c.args...), "-x", "c", "-E", "-dM", src)...).Output()
	if err != nil {
		return nil, fmt.Errorf("clang failed on %s: %w", c.o.Header, err)
	}
	var probe strings.Builder
	var names []string
	for _, m := range defineRe.FindAllStringSubmatch(string(text), -1) {
		if wanted(m[1]) {
			fmt.Fprintf(&probe, "enum { blaise_const_%d = (%s) };\n", len(names), m[1])
			names = append(names, m[1])
		}
	}
	if len(names) == 0 {
		return out, nil
	}
	// Those that are no integers are errors, one each.
	nodes, err := c.dump(probe.String(), "blaise_const_")
	if err != nil {
		return nil, err
	}
	for _, n := range nodes {
		i, err := strconv.Atoi(strings.TrimPrefix(str(n, "name"), "blaise_const_"))
		if v := constValue(n); err == nil && i < len(names) && v != "" {
			out = append(out, cconst{name: names[i], value: v})
		}
	}
	return out, nil
}

// declared lists the functions of the header's own file, for --match '*'.
func (c *clang) declared() ([]string, error) {
	src, clean, err := c.source("")
	if err != nil {
		return nil, err
	}
	defer clean()
	deps, err := exec.Command(c.bin, append(append([]string{}, c.args...), "-x", "c", "-M", src)...).Output()
	if err != nil {
		return nil, fmt.Errorf("clang failed on %s: %w", c.o.Header, err)
	}
	for _, f := range strings.Fields(strings.ReplaceAll(string(deps), "\\\n", " ")) {
		if !strings.HasSuffix(filepath.ToSlash(f), "/"+c.o.Header) && f != c.o.Header {
			continue
		}
		text, err := os.ReadFile(f)
		if err != nil {
			return nil, err
		}
		var out []string
		seen := map[string]bool{}
		for _, m := range callRe.FindAllStringSubmatch(string(text), -1) {
			if !seen[m[1]] {
				seen[m[1]] = true
				out = append(out, m[1])
			}
		}
		return out, nil
	}
	return nil, errors.New("--match '*' found no file " + c.o.Header)
}

var callRe = regexp.MustCompile(`\b([A-Za-z_]\w*)\s*\(`)
