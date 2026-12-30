package project

import (
	"strconv"
	"strings"

	"github.com/LituDev/blaise/internal/diag"
)

// Manifest is the content of project.toml (spec section 2).
type Manifest struct {
	Name         string
	Kind         string // "bin" or "lib"
	StackMax     int64
	NetMax       int64  // the most listeners and connections open together; 0 for the default
	HeapMax      int64  // the most bytes the growable lists hold together; 0 for no bound
	Commit       string // "startup" or "on_use": when a bin's memory is committed
	LoopMax      int64  // the most times a range loop may be proven to run; 0 for no bound
	TaskMax      int64  // the most heavy tasks running together; 0 for the default
	LightMax     int64  // the most light tasks started and not ended; 0 for the default
	ChanMax      int64  // the most channels of one type open together; 0 for the default
	Bare         bool   // os = "none": a library with no operating system under it
	Dependencies map[string]string
}

// parseManifest reads the fixed project.toml schema. It accepts only the
// subset of TOML the schema needs: `key = value` lines, `#` comments, and a
// `[dependencies]` table of `name = "version"` lines.
func parseManifest(path, src string, diags *diag.List) *Manifest {
	m := &Manifest{Commit: "startup", Dependencies: map[string]string{}}
	commitLine := 0
	section := ""
	seen := map[string]bool{}
	var errAt manifestErr = func(line int, format string, args ...any) {
		diags.Errorf(diag.TreeManifest, path, diag.Range{Start: diag.Pos{Line: line, Col: 1}, End: diag.Pos{Line: line + 1, Col: 1}}, format, args...)
	}
	lines := strings.Split(src, "\n")
	for i, raw := range lines {
		n := i + 1
		text := stripComment(raw)
		text = strings.TrimSpace(text)
		if text == "" {
			continue
		}
		if strings.HasPrefix(text, "[") {
			if text != "[dependencies]" {
				errAt(n, "unknown table %s; the only table is [dependencies]", text)
			}
			section = strings.Trim(text, "[]")
			continue
		}
		key, val, ok := strings.Cut(text, "=")
		if !ok {
			errAt(n, "expected `key = value`")
			continue
		}
		key = strings.TrimSpace(key)
		val = strings.TrimSpace(val)
		if section == "dependencies" {
			s, ok := unquote(val)
			if !ok {
				errAt(n, "dependency %s needs a quoted version", key)
				continue
			}
			m.Dependencies[key] = s
			continue
		}
		if seen[key] {
			errAt(n, "%s is set twice", key)
		}
		seen[key] = true
		if setKey(m, key, val, n, errAt) {
			commitLine = n
		}
	}
	if commitLine > 0 && m.Kind == "lib" {
		errAt(commitLine, "commit is for a bin; the program that uses a library decides")
	}
	if m.Bare && m.Kind != "lib" {
		errAt(1, "os = \"none\" is for a lib: the code around it, a driver's or a boot loader's, starts first")
	}
	for _, k := range []string{"name", "kind", "stack_max"} {
		if !seen[k] {
			diags.Errorf(diag.TreeManifest, path, diag.Range{Start: diag.Pos{Line: 1, Col: 1}, End: diag.Pos{Line: 1, Col: 1}}, "%s is missing", k)
		}
	}
	return m
}

// manifestErr reports a problem on one line of project.toml.
type manifestErr func(line int, format string, args ...any)

// setKey stores the value of one top-level key of project.toml in m,
// reporting a value of the wrong form or an unknown key. It returns true
// when the line set commit, so the caller can check it against the kind.
func setKey(m *Manifest, key, val string, n int, errAt manifestErr) bool {
	switch key {
	case "name":
		s, ok := unquote(val)
		if !ok || !isSnake(s) {
			errAt(n, "name must be a quoted snake_case string")
		}
		m.Name = s
	case "kind":
		s, ok := unquote(val)
		if !ok || (s != "bin" && s != "lib") {
			errAt(n, `kind must be "bin" or "lib"`)
		}
		m.Kind = s
	case "os":
		s, ok := unquote(val)
		if !ok || s != "none" {
			errAt(n, `os can only be "none"; leave it out for a program that runs on an operating system`)
		}
		m.Bare = true
	case "stack_max":
		v, err := parseCount(val)
		if err != nil || v <= 0 {
			errAt(n, "stack_max must be a positive integer number of bytes")
		}
		m.StackMax = v
	case "heap_max":
		v, err := parseCount(val)
		if err != nil || v <= 0 {
			errAt(n, "heap_max must be a positive integer number of bytes")
		}
		m.HeapMax = v
	case "net_max":
		v, err := parseCount(val)
		if err != nil || v <= 0 || v > 1<<20 {
			errAt(n, "net_max must be a number of sockets from 1 to 1048576")
		}
		m.NetMax = v
	case "commit":
		s, ok := unquote(val)
		if !ok || (s != "startup" && s != "on_use") {
			errAt(n, `commit must be "startup" or "on_use"`)
			return false
		}
		m.Commit = s
		return true
	case "loop_max":
		v, err := parseCount(val)
		if err != nil || v <= 0 {
			errAt(n, "loop_max must be a positive integer number of iterations")
		}
		m.LoopMax = v
	case "task_max", "light_max", "chan_max":
		most := map[string]int64{"task_max": 4096, "light_max": 1_000_000, "chan_max": 1_000_000}[key]
		v, err := parseCount(val)
		if err != nil || v <= 0 || v > most {
			errAt(n, "%s must be a number from 1 to %d", key, most)
		}
		*map[string]*int64{"task_max": &m.TaskMax, "light_max": &m.LightMax, "chan_max": &m.ChanMax}[key] = v
	default:
		errAt(n, "unknown key %s; the keys are name, kind, stack_max, heap_max, net_max, task_max, light_max, chan_max, commit, loop_max and [dependencies]", key)
	}
	return false
}

// parseCount reads an integer value, which may group its digits with `_`.
func parseCount(val string) (int64, error) {
	return strconv.ParseInt(strings.ReplaceAll(val, "_", ""), 10, 64)
}

func stripComment(s string) string {
	inStr := false
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '"':
			inStr = !inStr
		case '#':
			if !inStr {
				return s[:i]
			}
		}
	}
	return s
}

func unquote(s string) (string, bool) {
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		return s[1 : len(s)-1], true
	}
	return "", false
}
