package fuzz

import (
	"fmt"
	"maps"
	"math/rand/v2"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// A made program is text with pieces to fill in. In it $name is one of the
// texts that the grammar has for name, $100 a number below 100, and @ a name
// that nothing else has.
type grammar map[string][]string

type maker struct {
	r     *rand.Rand
	rules grammar
	scope func(piece string) string // gives a piece the grammar has not, or ""
	names int
}

func newMaker(r *rand.Rand, rules grammar) maker { return maker{r: r, rules: maps.Clone(rules)} }

var pieces = regexp.MustCompile(`\$(\w+!?)`)

func (m *maker) pick(from ...string) string { return from[m.r.IntN(len(from))] }

// set makes each name stand for the one text after it.
func (m *maker) set(namesAndTexts ...string) {
	for i := 0; i < len(namesAndTexts); i += 2 {
		m.rules[namesAndTexts[i]] = namesAndTexts[i+1 : i+2]
	}
}

func (m *maker) fill(text string) string {
	if strings.Contains(text, "@") {
		m.names++
		text = strings.ReplaceAll(text, "@", fmt.Sprintf("v%d", m.names))
	}
	return pieces.ReplaceAllStringFunc(text, func(p string) string {
		if n, err := strconv.Atoi(p[1:]); err == nil {
			return strconv.Itoa(m.r.IntN(n))
		}
		if of := m.rules[p[1:]]; of != nil {
			return m.fill(m.choose(of))
		}
		return m.scope(p[1:])
	})
}

// choose takes one of the texts whose pieces there are.
func (m *maker) choose(of []string) string {
	return m.pick(slices.DeleteFunc(slices.Clone(of), func(text string) bool {
		return slices.ContainsFunc(pieces.FindAllString(text, -1), func(p string) bool {
			_, err := strconv.Atoi(p[1:])
			return err != nil && m.rules[p[1:]] == nil && (m.scope == nil || m.scope(p[1:]) == "")
		})
	})...)
}

// program is a project of the declarations in code, with these limits beside
// the stack's.
func program(limits, code string) Tree {
	return Tree{
		"project.toml": "name = \"gen\"\nkind = \"bin\"\nstack_max = 524288\n" + limits,
		"src/main.blz": strings.Join(reached(code), "\n\n") + "\n",
	}
}

var (
	declared = regexp.MustCompile(`(?m)^(?:const|type|enum|error|state|table|fn) (\w+)`)
	words    = regexp.MustCompile(`\w+`)
	foreign  = regexp.MustCompile(`//.*|\btwin\.\w+`) // no name of the module
)

func nameOf(decl string) string { return declared.FindStringSubmatch(decl)[1] }

// reached gives the declarations of code, which blank lines part, that main
// needs: what nothing uses is refused.
func reached(code string) []string {
	all := strings.Split(strings.TrimSpace(code), "\n\n")
	at := map[string]int{}
	for i, d := range all {
		all[i] = strings.Trim(d, "\n")
		at[nameOf(d)] = i
	}
	need := make([]bool, len(all))
	var reach func(name string)
	reach = func(name string) {
		if i, ok := at[name]; ok && !need[i] {
			need[i] = true
			for _, w := range words.FindAllString(foreign.ReplaceAllString(all[i], ""), -1) {
				reach(w)
			}
		}
	}
	reach("main")
	var out []string
	for i, d := range all {
		if need[i] {
			out = append(out, d)
		}
	}
	return out
}
