// C++ made of lines, and the pieces that several kinds of function share.

package emit

import (
	"fmt"
	"strings"

	"github.com/LituDev/blaise/internal/check"
	"github.com/LituDev/blaise/internal/types"
)

// lines is C++ being written, a line after another, ind deep.
type lines struct {
	b   strings.Builder
	ind int
}

// w writes a statement, whose lines are indented alike.
func (l *lines) w(format string, args ...any) { l.text(fmt.Sprintf(format, args...)) }

// text is w for a statement that is not a format.
func (l *lines) text(s string) {
	for line := range strings.SplitSeq(s, "\n") {
		for range l.ind {
			l.b.WriteString("  ")
		}
		l.b.WriteString(line)
		l.b.WriteByte('\n')
	}
}

// block writes what emit writes inside head and a closing brace.
func (l *lines) block(head string, emit func()) {
	l.text(head)
	l.ind++
	emit()
	l.ind--
	l.text("}")
}

// outside is the test that the C++ value v is not in the range of t: what C
// gives, or a caller in C, is never taken at its word.
func outside(v string, t *types.Int) string {
	return fmt.Sprintf("%s < %s || %s > %s", v, lit(t.Lo), v, lit(t.Hi))
}

// trapOutside stops the program, saying what, when v is not in the range of t.
func trapOutside(line func(string, ...any), v string, t *types.Int, what string) {
	line("if (%s) bz::trap(%s);", outside(v, t), cquote(what))
}

// failWith is the statement that leaves the foreign function f with the error
// variant.
func failWith(f *check.Func, variant int) string {
	return fmt.Sprintf("return bz::Fail<%s>{%s};", ctype(f.Err), variantValue(&check.VariantObj{Enum: f.Err, Index: variant}))
}
