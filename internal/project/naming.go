package project

import "regexp"

var (
	snakeRe = regexp.MustCompile(`^_?[a-z][a-z0-9]*(_[a-z0-9]+)*$`)
	constRe = regexp.MustCompile(`^[A-Z][A-Z0-9]*(_[A-Z0-9]+)*$`)
	typeRe  = regexp.MustCompile(`^[A-Z][A-Za-z0-9]*$`)
	lowerRe = regexp.MustCompile(`[a-z]`)
)

// isSnake: values, functions, fields, tables, state and modules. A leading
// underscore marks a name that is bound but not used (`_i`); `_` alone is a
// discard.
func isSnake(s string) bool { return s == "_" || snakeRe.MatchString(s) }

// isConst: UPPER_SNAKE.
func isConst(s string) bool { return constRe.MatchString(s) }

// isPascal: types and variants. A name in all capitals is read as a constant,
// so a type needs at least one lowercase letter (`Id`, not `ID`).
func isPascal(s string) bool { return typeRe.MatchString(s) && lowerRe.MatchString(s) }
