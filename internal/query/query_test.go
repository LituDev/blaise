package query

import (
	"strings"
	"testing"

	"github.com/LituDev/blaise/internal/diag"
	"github.com/LituDev/blaise/internal/project"
)

func load(t *testing.T, dir string) *project.Project {
	t.Helper()
	var diags diag.List
	return project.Load(dir, &diags)
}

// The summary of a module is its surface without the example bodies.
func TestSummary(t *testing.T) {
	mods, err := Summary(load(t, "../../examples/lrucache"), "lru")
	if err != nil {
		t.Fatal(err)
	}
	if len(mods) != 1 || mods[0].Name != "cache.lru" {
		t.Fatalf("modules %v", mods)
	}
	got := mods[0].Format()
	for _, want := range []string{
		"// module cache.lru (src/cache/lru.api.blz)\n",
		"/// Stores `value` under `key` and marks it most recently used.\n/// When the cache is full",
		"fn put(key: U64, value: sink Bytes[max 256]) -> or CacheError\n  writes entries, order\n",
		"table entries: Entry[max 4] {\n  key:   U64\n",
		`// example "the least recently used entry is evicted"`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("summary lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "put(1, value: [1])") {
		t.Errorf("summary shows an example body:\n%s", got)
	}
	if _, err := Summary(load(t, "../../examples/lrucache"), "nope"); err == nil {
		t.Error("no error for an unknown module")
	}
}

// main.blz has no surface: its summary shows every item, functions without
// their bodies.
func TestSummaryMain(t *testing.T) {
	mods, err := Summary(load(t, "../../examples/crunch"), "main")
	if err != nil {
		t.Fatal(err)
	}
	got := mods[0].Format()
	if !strings.Contains(got, "fn crunch(first: Int in 0..=1, totals: Chan[Total, max 2])\n") {
		t.Errorf("no crunch head:\n%s", got)
	}
	if strings.Contains(got, "narrow") {
		t.Errorf("summary shows a body:\n%s", got)
	}
}

// A module of the standard library can be read before the project uses it.
func TestStdNotUsed(t *testing.T) {
	for _, name := range []string{"std.strconv", "strconv"} {
		mods, err := Summary(load(t, "../../examples/lrucache"), name)
		if err != nil {
			t.Fatal(err)
		}
		if len(mods) != 1 || mods[0].Name != "std.strconv" || !strings.Contains(mods[0].Format(), "fn atoi") {
			t.Errorf("summary %s = %+v", name, mods)
		}
	}
	for _, sym := range []string{"std.strconv.atoi", "strconv.atoi", "std.strconv.NumError.Syntax", "sqlite.open"} {
		if items := Find(load(t, "../../examples/lrucache"), sym); len(items) != 1 {
			t.Errorf("Find(%s) = %+v", sym, items)
		}
	}
	// The comment that opens a module says how it is used.
	if mods, err := Summary(load(t, "../../examples/lrucache"), "std.net.http.server"); err != nil || !strings.Contains(mods[0].Format(), "server.new(conn)") {
		t.Errorf("no header: %v", err)
	}
	// Every name listed is one that can be used.
	for _, name := range project.StdModules() {
		if mods, err := Summary(load(t, "../../examples/lrucache"), name); err != nil || len(mods[0].Items) == 0 {
			t.Errorf("summary %s: %v", name, err)
		}
	}
}

func TestFind(t *testing.T) {
	p := load(t, "../../examples/lrucache")
	for sym, want := range map[string]string{
		"put":             "fn put(",
		"lru.put":         "fn put(",
		"cache.lru.put":   "fn put(",
		"CacheError.Miss": "error CacheError { Miss, Corrupt }",
		"unlink":          "fn unlink(id: EntryId) -> or CacheError\n  writes entries, order",
	} {
		items := Find(p, sym)
		if len(items) != 1 || !strings.HasPrefix(items[0].Text, want) {
			t.Errorf("Find(%s) = %+v, want %q", sym, items, want)
		}
	}
	if items := Find(p, "put"); items[0].File != "src/cache/lru.api.blz" || items[0].Doc == "" {
		t.Errorf("a public function is found in its surface, with its doc: %+v", items[0])
	}
	for _, sym := range []string{"nope", "lru.nope", "CacheError.Nope", "other.put"} {
		if items := Find(p, sym); len(items) != 0 {
			t.Errorf("Find(%s) = %+v", sym, items)
		}
	}
}

// Items inside a contract's import block lose the block's indentation.
func TestFindContract(t *testing.T) {
	items := Find(load(t, "../../examples/voice"), "opus.new_decoder")
	if len(items) != 1 {
		t.Fatalf("%+v", items)
	}
	want := "fn new_decoder(rate: Int in 8000..=48000, channels: Int in 1..=2) -> Decoder or OpusError\n  = \"opus_decoder_create("
	if !strings.HasPrefix(items[0].Text, want) {
		t.Errorf("got\n%s", items[0].Text)
	}
}

// The functions of a contract stand in from the margin, and their comments with them.
func TestDocOfContract(t *testing.T) {
	var diags diag.List
	items := Find(project.Load(t.TempDir(), &diags), "os.arg")
	if len(items) != 1 || !strings.Contains(items[0].Doc, "the first being 0") {
		t.Errorf("found %+v", items)
	}
}
