// Package cimport implements `blaise import` (spec 14): it drafts a contract
// from a C header by reading Clang's JSON dump of the declarations.
//
// The draft is a starting point, not a trusted contract. Ranges are the full
// C types, capacities are placeholders, and every guess the generator makes
// is marked `from inferred` or flagged with a `// review:` comment. What it
// cannot express is listed at the end of the file as `// skipped:` lines.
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
	"slices"
	"strings"
)

// Capacity is the placeholder capacity of a buffer parameter.
const Capacity = 4096

// Options describe one import.
type Options struct {
	Lib     string   // the contract's library name, snake_case
	Header  string   // as written in #include <...>
	Links   []string // libraries to link; Lib when empty
	Match   []string // a prefix ending in _, an exact name, or * for all of the header; Lib+"_" when empty
	Clang   string   // the clang binary; $BLAISE_CLANG or clang when empty
	Args    []string // extra clang arguments (-I, -D)
	Windows bool     // parse for x86_64-w64-mingw32 (long is 32 bits)
	// Owned names C handle types the user declares owned, with the function
	// that releases them: {"HANDLE": "CloseHandle"}.
	Owned map[string]string
	// Whole are the names in the header's own file, when Match has "*".
	Whole map[string]bool
}

// Generate runs clang and returns the drafted contract.
func Generate(o Options) (string, error) {
	cl := &clang{o: o}
	if err := cl.setup(); err != nil {
		return "", err
	}
	filters := matchesOf(o)
	if slices.Contains(filters, "*") {
		all, err := cl.declared()
		if err != nil {
			return "", err
		}
		o.Whole = map[string]bool{}
		for _, n := range all {
			o.Whole[n] = true
		}
	}
	d, err := cl.decls(o.Whole != nil)
	if err != nil {
		return "", err
	}
	var fns []*cfunc
	seen := map[string]int{}
	for _, m := range filters {
		nodes := d.funcs
		if m != "*" {
			if nodes, err = cl.dump("", m); err != nil {
				return "", err
			}
		}
		for _, n := range nodes {
			f := readFunc(n)
			if f == nil || !matches(m, f.Name) || m == "*" && !o.Whole[f.Name] {
				continue
			}
			if i, ok := seen[f.Name]; ok {
				if fns[i].Doc == "" {
					fns[i].Doc = f.Doc
				}
				continue
			}
			seen[f.Name] = len(fns)
			fns = append(fns, f)
		}
	}
	if len(fns) == 0 {
		return "", fmt.Errorf("clang found no function matching %s in %s", strings.Join(filters, ", "), o.Header)
	}
	if d.consts, err = cl.constants(d, filters); err != nil {
		return "", err
	}
	return draft(o, fns, d)
}

// ------------------------------------------------------------------ clang

type clang struct {
	o    Options
	bin  string
	args []string
}

func (c *clang) setup() error {
	c.bin = c.o.Clang
	if c.bin == "" {
		c.bin = os.Getenv("BLAISE_CLANG")
	}
	if c.bin == "" {
		c.bin = "clang"
	}
	if _, err := exec.LookPath(c.bin); err != nil {
		return fmt.Errorf("blaise import needs clang: %w", err)
	}
	if c.o.Windows {
		inc, err := mingwInclude()
		if err != nil {
			return err
		}
		c.args = append(c.args, "--target=x86_64-w64-mingw32", "-nostdlibinc", "-isystem", inc)
	}
	c.args = append(c.args, c.o.Args...)
	return nil
}

// mingwInclude is the MinGW-w64 header directory, taken from the search
// list of its gcc. Clang keeps its own builtin headers: gcc's do not parse.
func mingwInclude() (string, error) {
	cmd := exec.Command("x86_64-w64-mingw32-gcc", "-xc", "-E", "-v", "-")
	cmd.Stdin = strings.NewReader("")
	out, _ := cmd.CombinedOutput()
	for _, l := range strings.Split(string(out), "\n") {
		l = strings.TrimSpace(l)
		if strings.HasSuffix(filepath.ToSlash(l), "x86_64-w64-mingw32/include") {
			return l, nil
		}
	}
	return "", errors.New("--target windows needs MinGW-w64 (x86_64-w64-mingw32-gcc) for the Windows headers")
}

// dump parses the header followed by extra and returns the declarations
// whose name contains filter. Errors inside system headers do not stop the
// dump, so only an empty dump is an error.
func (c *clang) dump(extra, filter string) ([]map[string]any, error) {
	src, clean, err := c.source(extra)
	if err != nil {
		return nil, err
	}
	defer clean()
	args := append(append([]string{}, c.args...),
		"-x", "c", "-fsyntax-only", "-Xclang", "-ast-dump=json",
		"-ferror-limit=0", "-Xclang", "-ast-dump-filter="+filter, src)
	var out, errb bytes.Buffer
	cmd := exec.Command(c.bin, args...)
	cmd.Stdout, cmd.Stderr = &out, &errb
	runErr := cmd.Run()
	var nodes []map[string]any
	dec := json.NewDecoder(&out)
	for {
		var n map[string]any
		if err := dec.Decode(&n); err == io.EOF {
			break
		} else if err != nil {
			return nil, fmt.Errorf("reading clang's JSON: %w", err)
		}
		nodes = append(nodes, n)
	}
	if len(nodes) == 0 && runErr != nil {
		return nil, fmt.Errorf("clang failed on %s: %w\n%s", c.o.Header, runErr, tail(errb.String(), 20))
	}
	return nodes, nil
}

func tail(s string, n int) string {
	ls := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(ls) > n {
		ls = ls[len(ls)-n:]
	}
	return strings.Join(ls, "\n")
}

// ------------------------------------------------------------------ reading

type cfunc struct {
	Name     string
	Ret      string // spelled C type
	Params   []cparam
	Variadic bool
	Doc      string
	Dirs     map[string]string // parameter -> in, out, in,out from \param[dir]
	Skip     string            // why it cannot be drafted, found before drafting
}

type cparam struct {
	Name string
	Type string
}

func str(m map[string]any, k string) string {
	if m == nil {
		return ""
	}
	s, _ := m[k].(string)
	return s
}

func kids(m map[string]any) []map[string]any {
	in, _ := m["inner"].([]any)
	var out []map[string]any
	for _, x := range in {
		if k, ok := x.(map[string]any); ok {
			out = append(out, k)
		}
	}
	return out
}

func readFunc(n map[string]any) *cfunc {
	if str(n, "kind") != "FunctionDecl" || str(n, "storageClass") == "static" {
		return nil
	}
	ty, _ := n["type"].(map[string]any)
	qt := str(ty, "qualType")
	i := strings.Index(qt, "(")
	if i < 0 {
		return nil
	}
	f := &cfunc{Name: str(n, "name"), Ret: strings.TrimSpace(qt[:i]), Dirs: map[string]string{}}
	f.Variadic, _ = n["variadic"].(bool)
	for _, k := range kids(n) {
		switch str(k, "kind") {
		case "ParmVarDecl":
			pt, _ := k["type"].(map[string]any)
			f.Params = append(f.Params, cparam{Name: str(k, "name"), Type: str(pt, "qualType")})
		case "FullComment":
			readDoc(f, k)
		}
	}
	return f
}

// readDoc keeps the first paragraph of a Doxygen comment and the direction
// of each \param.
func readDoc(f *cfunc, full map[string]any) {
	for _, k := range kids(full) {
		switch str(k, "kind") {
		case "ParagraphComment":
			if f.Doc == "" {
				var b strings.Builder
				collectText(k, &b)
				f.Doc = strings.Join(strings.Fields(b.String()), " ")
			}
		case "ParamCommandComment":
			if e, _ := k["explicit"].(bool); e {
				f.Dirs[str(k, "param")] = str(k, "direction")
			}
		}
	}
}

func collectText(m map[string]any, b *strings.Builder) {
	if str(m, "kind") == "TextComment" {
		b.WriteString(str(m, "text"))
		b.WriteByte(' ')
	}
	for _, k := range kids(m) {
		collectText(k, b)
	}
}
