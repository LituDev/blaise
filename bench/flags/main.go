// Flags prints what `blaise build --release` gives the compiler named by its
// argument, for the scripts of bench/ that build a port and a program in C++
// around it: not the version of the language, nor the warnings. With CHECKED=1
// the runtime test at each proven site stays.
package main

import (
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/LituDev/blaise/internal/emit"
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: flags COMPILER")
		os.Exit(2)
	}
	flags := slices.Concat(emit.ReleaseFlags, emit.HostFlags, emit.TuneFlags(os.Args[1]))
	if os.Getenv("CHECKED") != "1" {
		flags = append(flags, emit.TrustProofs)
	}
	flags = slices.DeleteFunc(flags, func(f string) bool {
		return strings.HasPrefix(f, "-std=") || strings.HasPrefix(f, "-W")
	})
	fmt.Println(strings.Join(flags, " "))
}
