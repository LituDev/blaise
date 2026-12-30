// Package std holds the standard library: a Blaise project of its own,
// built into the tool. A project that writes `use std.bytes` gets that
// module and those it uses, and nothing else (project.Load).
package std

import "embed"

// Files are the modules, src/std/<path>.api.blz and .blz, and the contracts
// they use, imports/<lib>.contract, some with a header that
// goes into the programs that use them. The paths follow Go's library.
//
//go:embed src/std/*.blz src/std/*/*.blz src/std/*/*/*.blz imports/*.contract imports/*.hpp
var Files embed.FS
