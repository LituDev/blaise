// Package docs holds the pages the blaise tool prints for models: the
// context document (`blaise context`) and the grammar (`blaise grammar`).
package docs

import _ "embed"

// Context teaches the language and the tools in one page.
//
//go:embed context.md
var Context string

// Grammar is the GBNF grammar of source files, for constrained generation.
//
//go:embed blaise.gbnf
var Grammar string
