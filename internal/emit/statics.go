package emit

import (
	"debug/elf"
	"strings"
)

// Tables and states are the program's from its start, however large. How far
// from its code they may be is a matter of the machine and the linker: past 2
// GB for x86-64 and 4 GB for ARM a program needs another form of address.
// Linux has one on x86-64 (FarFlags); elsewhere bz::statics_max is the most
// there can be, and the emitted code checks it.

// tooMuch is what the C++ compiler says of a program that has more.
const tooMuch = "the tables and states of this program take more memory than this system lets a program have from its start"

// statics checks the size of the named tables and states.
func (e *emitter) statics(names []string) {
	if len(names) > 0 {
		e.w("\nstatic_assert(sizeof(%s) <= bz::statics_max, %q);\n", strings.Join(names, ") + sizeof("), tooMuch)
	}
}

// TooMuch says so in the compiler's own words, when that is why the C++
// compiler refused a program.
func TooMuch(out string) (string, bool) {
	if !strings.Contains(out, tooMuch) {
		return "", false
	}
	return tooMuch + " (2 GB on Windows, 4 GB on ARM); lower the `max` of the largest", true
}

// FarFlags are what the object file has to be compiled with again when its tables
// and states are out of reach of its code, and none when they are not. The
// code then is a little slower where it uses those above 16 MB. Not from 64 KB,
// as the compilers have it: GCC cannot place a thread_local that is above.
func FarFlags(obj string) []string {
	f, err := elf.Open(obj)
	if err != nil {
		return nil // no ELF: macOS or Windows
	}
	defer func() { _ = f.Close() }()
	var size uint64
	for _, s := range f.Sections {
		if s.Type == elf.SHT_NOBITS {
			size += s.Size
		}
	}
	const near = 1<<31 - 1<<26 // the rest for the code and the libraries
	if f.Machine != elf.EM_X86_64 || size <= near {
		return nil
	}
	return []string{"-mcmodel=medium", "-mlarge-data-threshold=16777216"}
}
