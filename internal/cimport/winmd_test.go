package cimport

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/LituDev/blaise/internal/check"
	"github.com/LituDev/blaise/internal/diag"
	"github.com/LituDev/blaise/internal/project"
)

// testdata/winmd/fixture.winmd is compiled from fixture.cs (build.ps1): an
// assembly laid out as Windows.Win32.winmd is.
const fixture = "testdata/winmd/fixture.winmd"

var fixtureFns = []string{"CloseHandle", "CreateEventW", "SetEvent", "GetTickCount64", "WaitForSingleObject",
	"Sleep", "GetModuleFileNameW", "GetHandleInformation", "MulDiv", "FakeRatio"}

func TestWinmdRead(t *testing.T) {
	b, err := os.ReadFile(fixture)
	if err != nil {
		t.Fatal(err)
	}
	fns, res, owned, dlls, err := readWinmd(b, fixtureFns)
	if err != nil {
		t.Fatal(err)
	}
	if len(fns) != len(fixtureFns) {
		t.Fatalf("read %d functions, want %d", len(fns), len(fixtureFns))
	}
	byName := map[string]*cfunc{}
	for _, f := range fns {
		byName[f.Name] = f
	}
	h := byName["GetHandleInformation"]
	if h.Ret != "BOOL" || len(h.Params) != 2 || h.Params[0].Type != "HANDLE" || h.Params[1].Type != "unsigned int*" ||
		h.Params[1].Name != "lpdwFlags" || h.Dirs["lpdwFlags"] != "out" || h.Dirs["hObject"] != "in" {
		t.Errorf("GetHandleInformation read as %+v", h)
	}
	if c := byName["CreateEventW"]; c.Params[3].Type != "const PWSTR" || c.Params[0].Type != "RECT*" {
		t.Errorf("CreateEventW read as %+v", c)
	}
	if f := byName["FakeRatio"]; f.Ret != "double" || f.Params[2].Type != "signed char" || f.Params[5].Type != "unsigned long long" {
		t.Errorf("FakeRatio read as %+v", f)
	}
	if d := byName["GetTickCount64"].Doc; !strings.Contains(d, "nf-sysinfoapi-gettickcount64") {
		t.Errorf("GetTickCount64 documentation %q", d)
	}
	want := map[string]string{"BOOL": "int", "HANDLE": "void*", "HMODULE": "void*", "PWSTR": "unsigned short*", "WAIT_EVENT": "unsigned int", "RECT": "struct RECT"}
	for k, v := range want {
		if res[k] != v {
			t.Errorf("%s resolves to %q, want %q", k, res[k], v)
		}
	}
	if owned["HANDLE"] != "CloseHandle" || len(owned) != 1 {
		t.Errorf("owned %v", owned)
	}
	if strings.Join(dlls, ",") != "kernel32" {
		t.Errorf("dlls %v", dlls)
	}
}

// The draft from metadata names the DLL, releases HANDLE with CloseHandle,
// tests BOOL results for zero, and is accepted by the checker as it is.
func TestGenerateWinmd(t *testing.T) {
	got, err := GenerateWinmd(Options{Lib: "kernel", Match: fixtureFns}, fixture)
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range []string{
		`import cpp "windows.h" link "kernel32" {`,
		`type Handle = owned "HANDLE" release "CloseHandle"`,
		"fn set_event(h_event: Handle) -> or KernelError",
		"result zero -> KernelError.Failed from inferred",
		"fn get_handle_information(h_object: Handle, lpdw_flags: set U32) -> or KernelError",
		`= "GetHandleInformation($h_object, $lpdw_flags.ptr)"`,
		"fn wait_for_single_object(h_handle: Handle, dw_milliseconds: U32) -> U32",
		"fn get_tick_count64() -> U64",
		"/// See",
		"// skipped CreateEventW: parameter lpEventAttributes has type RECT*",
		"fn fake_ratio(x: F32, y: I16, z: I8, w: U8, v: I64, u: U64) -> F64",
	} {
		if !strings.Contains(got, w) {
			t.Errorf("draft lacks %q:\n%s", w, got)
		}
	}
	if strings.Contains(got, "fn close_handle") {
		t.Errorf("CloseHandle releases Handle and is not a function of its own:\n%s", got)
	}

	s, err := check.NewSolver()
	if err != nil {
		t.Skipf("z3 not available: %v", err)
	}
	defer s.Close()
	proj := t.TempDir()
	files := map[string]string{
		"project.toml":            "name       = \"app\"\nkind       = \"lib\"\nstack_max  = 262144\n[dependencies]\n",
		"imports/kernel.contract": got,
		"src/app.blz":             "use kernel\n\nfn ticks() -> U64 {\n  return kernel.get_tick_count64()\n}\n",
		"src/app.api.blz":         "fn ticks() -> U64\n",
	}
	for name, text := range files {
		p := filepath.Join(proj, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var diags diag.List
	p := project.Load(proj, &diags)
	project.Check(p, &diags)
	if diags.Len() == 0 {
		check.Check(p, s, &diags)
	}
	if diags.Len() > 0 {
		var b bytes.Buffer
		diags.WriteText(&b)
		t.Fatalf("the draft does not check:\n%s\n%s", b.String(), got)
	}
}

// A truncated or corrupted file is an error, never a panic or a hang.
func TestWinmdCorrupt(t *testing.T) {
	b, err := os.ReadFile(fixture)
	if err != nil {
		t.Fatal(err)
	}
	for n := 0; n < len(b); n += 7 {
		_, _, _, _, _ = readWinmd(b[:n], fixtureFns)
	}
	for i := 0; i < len(b); i++ {
		for _, v := range []byte{0x00, 0xFF, b[i] ^ 0x80} {
			c := bytes.Clone(b)
			c[i] = v
			_, _, _, _, _ = readWinmd(c, fixtureFns)
		}
	}
	if _, _, _, _, err := readWinmd([]byte("MZ"), nil); err == nil {
		t.Error("a two-byte file was read")
	}
}

func FuzzWinmd(f *testing.F) {
	if b, err := os.ReadFile(fixture); err == nil {
		f.Add(b)
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		_, _, _, _, _ = readWinmd(b, fixtureFns)
	})
}
