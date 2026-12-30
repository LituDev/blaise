// Package diag holds the structured diagnostics every blaise command reports.
package diag

import (
	"encoding/json"
	"fmt"
	"io"
	"sort"
)

// Pos is a 1-based line and column. Columns count bytes.
type Pos struct {
	Line int `json:"line"`
	Col  int `json:"col"`
}

// Range is a half-open source range [Start, End).
type Range struct {
	Start Pos `json:"start"`
	End   Pos `json:"end"`
}

// Edit replaces Range in File with Text.
type Edit struct {
	Range Range  `json:"range"`
	Text  string `json:"text"`
}

// Diagnostic is one error. Every field except Expected and Edit is always set.
type Diagnostic struct {
	Code     string `json:"code"`
	File     string `json:"file"`
	Range    Range  `json:"range"`
	Message  string `json:"message"`
	Expected string `json:"expected,omitempty"`
	Edit     *Edit  `json:"edit,omitempty"`
}

// List collects diagnostics for one run.
type List struct {
	Items []Diagnostic
}

func (l *List) Add(d Diagnostic) { l.Items = append(l.Items, d) }

func (l *List) Errorf(code, file string, r Range, format string, args ...any) *Diagnostic {
	l.Items = append(l.Items, Diagnostic{Code: code, File: file, Range: r, Message: fmt.Sprintf(format, args...)})
	return &l.Items[len(l.Items)-1]
}

func (l *List) Len() int { return len(l.Items) }

// Sort orders diagnostics by file, then position, then code.
func (l *List) Sort() {
	sort.SliceStable(l.Items, func(i, j int) bool {
		a, b := l.Items[i], l.Items[j]
		if a.File != b.File {
			return a.File < b.File
		}
		if a.Range.Start.Line != b.Range.Start.Line {
			return a.Range.Start.Line < b.Range.Start.Line
		}
		if a.Range.Start.Col != b.Range.Start.Col {
			return a.Range.Start.Col < b.Range.Start.Col
		}
		return a.Code < b.Code
	})
	// A body the checker goes over twice (a loop, a function it returns
	// to) says the same thing twice: once is enough.
	kept := l.Items[:0]
	for i, d := range l.Items {
		if i > 0 {
			p := l.Items[i-1]
			if p.Code == d.Code && p.File == d.File && p.Range == d.Range && p.Message == d.Message {
				continue
			}
		}
		kept = append(kept, d)
	}
	l.Items = kept
}

// WriteText prints one diagnostic per line, compiler style.
func (l *List) WriteText(w io.Writer) {
	for _, d := range l.Items {
		fmt.Fprintf(w, "%s:%d:%d: %s %s", d.File, d.Range.Start.Line, d.Range.Start.Col, d.Code, d.Message)
		if d.Expected != "" {
			fmt.Fprintf(w, " (expected %s)", d.Expected)
		}
		fmt.Fprintln(w)
	}
}

// WriteJSON prints {"diagnostics": [...]}.
func (l *List) WriteJSON(w io.Writer) error {
	items := l.Items
	if items == nil {
		items = []Diagnostic{}
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(struct {
		Diagnostics []Diagnostic `json:"diagnostics"`
	}{items})
}
