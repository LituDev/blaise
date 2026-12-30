package emit_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// noSqlite skips where there is no library to link: std.database.sqlite binds the
// system's.
func noSqlite(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	put(t, filepath.Join(dir, "a.c"), []byte("#include <sqlite3.h>\nint main(void) { return sqlite3_libversion_number() == 0; }\n"))
	if err := exec.Command("cc", "-o", filepath.Join(dir, "a"), filepath.Join(dir, "a.c"), "-lsqlite3").Run(); err != nil {
		t.Skip("no sqlite3 to link")
	}
}

func TestRunSqlite(t *testing.T) {
	noSqlite(t)
	bin := buildMain(t, "../testdata/net/sqlite")
	dir := t.TempDir()
	same(t, "every call", runIn(t, dir, bin, filepath.Join(dir, "a.db")), `Constraint
Failed
near "selec": syntax error
Misuse
Misuse
row
TooBig
Misuse
Range
ReadOnly
Busy
`)
}

func TestNotes(t *testing.T) {
	noSqlite(t)
	bin := buildMain(t, "../../examples/notes")
	dir := t.TempDir()
	db := filepath.Join(dir, "n.db")
	if err := os.WriteFile(filepath.Join(dir, "lines"), []byte("buy milk\nl'été à Brest\n"+strings.Repeat("x", 4096)+"\nmilk the cow'); drop table notes; --\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) string { return runIn(t, dir, bin, append([]string{db}, args...)...) }
	same(t, "import", run("import", filepath.Join(dir, "lines")), "4\n")
	same(t, "add", run("add", "café"), "")
	same(t, "find", run("find", "milk"), "1  buy [milk]\n4  [milk] the cow'); drop table notes; --\n")
	same(t, "find without the accents", run("find", "ete OR cafe"), "5  [café]\n2  l'[été] à Brest\n")
	same(t, "remove", run("remove", "1"), "")
	same(t, "remove again", run("remove", "1"), "NoNumber\n")
	same(t, "find", run("find", "buy"), "")
	same(t, "words that are no search", run("find", "\""), "Sql(Failed)\n")
}

// TestRunSql drives std.database.sql: SQLite, then a driver of the project's own.
func TestRunSql(t *testing.T) {
	noSqlite(t)
	bin := buildMain(t, "../testdata/net/sql")
	dir := t.TempDir()
	same(t, "every call", runIn(t, dir, bin, filepath.Join(dir, "a.db")), `Constraint
Failed
near "selec": syntax error
Misuse
Mismatch
TooBig
Mismatch
Misuse
Busy
begun
ReadOnly
begun
CantOpen
Failed
Failed
Unsupported
begin;rollback;fail;
`)
}
