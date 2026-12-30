package cimport

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/LituDev/blaise/internal/check"
	"github.com/LituDev/blaise/internal/diag"
	"github.com/LituDev/blaise/internal/emit"
	"github.com/LituDev/blaise/internal/project"
)

func TestNames(t *testing.T) {
	for in, want := range map[string]string{
		"GetTickCount64":     "get_tick_count64",
		"lpdwFlags":          "lpdw_flags",
		"hWnd":               "h_wnd",
		"HTTPServer":         "http_server",
		"opus_encoder_init":  "opus_encoder_init",
		"Fs":                 "fs",
		"_reserved":          "reserved",
		"2d":                 "n2d",
		"max__data":          "max_data",
		"cbBuffer":           "cb_buffer",
		"UPPER_CASE_MACRO_X": "upper_case_macro_x",
	} {
		if got := snake(in); got != want {
			t.Errorf("snake(%q) = %q, want %q", in, got, want)
		}
	}
	for in, want := range map[string]string{
		"HANDLE":      "Handle",
		"DRED":        "Dred",
		"Encoder":     "Encoder",
		"zstd_cctx":   "ZstdCctx",
		"DREDDecoder": "DREDDecoder",
	} {
		if got := pascal(in); got != want {
			t.Errorf("pascal(%q) = %q, want %q", in, got, want)
		}
	}
	if avoidKeyword("error", "arg") != "error_arg" || avoidKeyword("rate", "arg") != "rate" {
		t.Error("avoidKeyword")
	}
}

func TestLengthName(t *testing.T) {
	for _, n := range []string{"len", "frame_size", "max_data_bytes", "nSize", "cbBuffer", "cchName", "n", "count"} {
		if !lengthName(n) {
			t.Errorf("%s should read as a length", n)
		}
	}
	for _, n := range []string{"Fs", "decode_fec", "flags", "nothing", "channels"} {
		if lengthName(n) {
			t.Errorf("%s should not read as a length", n)
		}
	}
}

func TestMatches(t *testing.T) {
	if !matches("opus_", "opus_encode") || matches("opus_", "opus_") || matches("opus_", "xopus_a") {
		t.Error("prefix match")
	}
	if !matches("ReadFile", "ReadFile") || matches("ReadFile", "ReadFileEx") {
		t.Error("exact match")
	}
}

func TestCanon(t *testing.T) {
	res := map[string]string{
		"LPDWORD":    "DWORD *",
		"DWORD":      "unsigned long",
		"opus_int16": "short",
		"Ctx":        "struct Ctx",
		"PCSTR":      "const CHAR *",
		"CHAR":       "char",
	}
	for in, want := range map[string]ctype{
		"LPDWORD":              {base: "unsigned long", ptrs: 1},
		"const opus_int16 *":   {base: "short", ptrs: 1, constBase: true},
		"Ctx *":                {base: "struct Ctx", ptrs: 1},
		"PCSTR":                {base: "char", ptrs: 1, constBase: true},
		"unsigned char *const": {base: "unsigned char", ptrs: 1},
		"int (*)(void *)":      {base: "int (*)(void *)"},
	} {
		if got := canon(in, res); got != want {
			t.Errorf("canon(%q) = %+v, want %+v", in, got, want)
		}
	}
}

// The draft of a small API, without clang: what each shape of C parameter
// becomes.
func TestDraft(t *testing.T) {
	res := map[string]string{"Ctx": "struct Ctx", "u16": "unsigned short", "size_t": "unsigned long"}
	fns := []*cfunc{
		{Name: "ctx_new", Ret: "Ctx *", Params: []cparam{{"rate", "int"}, {"error", "int *"}}, Doc: "Makes a context."},
		{Name: "ctx_free", Ret: "void", Params: []cparam{{"c", "Ctx *"}}},
		{Name: "ctx_read", Ret: "int", Params: []cparam{{"c", "Ctx *"}, {"buf", "unsigned char *"}, {"cap", "size_t"}}},
		{Name: "ctx_write", Ret: "int", Params: []cparam{{"c", "const Ctx *"}, {"samples", "const u16 *"}, {"count", "int"}}},
		{Name: "ctx_name", Ret: "const char *", Params: []cparam{{"c", "Ctx *"}}},
		{Name: "ctx_log", Ret: "void", Params: []cparam{{"fmt", "const char *"}}, Variadic: true},
		{Name: "ctx_reset", Ret: "Ctx *", Params: []cparam{{"c", "Ctx *"}}},
		{Name: "ctx_ok", Ret: "_Bool", Params: []cparam{{"c", "Ctx *"}, {"on", "_Bool"}}},
		{Name: "ctx_ready", Ret: "void", Params: []cparam{{"c", "Ctx *"}, {"out", "_Bool *"}}},
	}
	got, err := Draft(Options{Lib: "ctx", Header: "ctx.h"}, fns, res)
	if err != nil {
		t.Fatalf("%v\n%s", err, got)
	}
	for _, want := range []string{
		`import cpp "ctx.h" link "ctx" {`,
		`type Ctx = owned "Ctx*" release "ctx_free"`,
		"error CtxError {",
		"/// Makes a context.",
		"fn new(rate: I32, error_arg: set I32) -> Ctx or CtxError",
		`= "ctx_new($rate, $error_arg.ptr)"`,
		"result null -> CtxError.Failed from inferred",
		"nothrow from type",
		"fn read(c: inout Ctx, buf: set Bytes[max 4096]) -> I32",
		`= "ctx_read($c, $buf.ptr, $buf.cap)"`,
		"fn write(c: Ctx, samples: View[U16]) -> I32",
		`= "ctx_write($c, $samples.ptr, $samples.len)"`,
		"fn ok(c: inout Ctx, on: Bool) -> Bool",
		"fn ready(c: inout Ctx, out: set Bool)",
		`= "ctx_ready($c, $out.ptr)"`,
		"requires samples.len <= 2147483647",
		"fn name(c: inout Ctx) -> Text[max 1024] or CtxError",
		"// skipped ctx_log: variadic",
		"// skipped ctx_reset: may return the Ctx* it was given",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("draft lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "fn free") {
		t.Errorf("the release function is part of the owned type, not a function:\n%s", got)
	}
}

// The whole path through clang, then the checker on the draft.
func TestGenerate(t *testing.T) {
	if _, err := exec.LookPath("clang"); err != nil {
		t.Skip("no clang")
	}
	dir := t.TempDir()
	header := `#include <stddef.h>
typedef struct Ctx Ctx;
typedef int ctx_int;
/** Makes a context.
 * @param[out] error the reason it failed */
Ctx *ctx_new(ctx_int rate, int *error);
void ctx_free(Ctx *c);
/** Reads into buf. */
int ctx_read(Ctx *c, unsigned char *buf, size_t len);
int ctx_rate(const Ctx *c);
`
	if err := os.WriteFile(filepath.Join(dir, "ctx.h"), []byte(header), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := Generate(Options{Lib: "ctx", Header: "ctx.h", Args: []string{"-I", dir}})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`type Ctx = owned "Ctx*" release "ctx_free"`,
		"fn new(rate: I32, error_arg: set I32) -> Ctx or CtxError",
		"/// Makes a context.",
		"fn read(c: inout Ctx, buf: set Bytes[max 4096]) -> I32",
		"fn rate(c: Ctx) -> I32",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("draft lacks %q:\n%s", want, got)
		}
	}

	// The draft is a contract the checker accepts.
	s, err := check.NewSolver()
	if err != nil {
		t.Skipf("z3 not available: %v", err)
	}
	defer s.Close()
	proj := t.TempDir()
	files := map[string]string{
		"project.toml":         "name       = \"app\"\nkind       = \"lib\"\nstack_max  = 262144\n[dependencies]\n",
		"imports/ctx.contract": got,
		"src/app.blz":          "use ctx\n\nfn rate_of(c: ctx.Ctx) -> I32 {\n  return ctx.rate(c)\n}\n",
		"src/app.api.blz":      "fn rate_of(c: ctx.Ctx) -> I32\n",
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

// What games, audio and databases have in their headers: strings, floats, structs
// in structs, enums, constants and functions to call back.
const shapes = `#include <stddef.h>
#define GFX_MAX 12
#define GFX_MASK (1u << 31 | 1)
#define GFX_NAME "gfx"
typedef struct Vec { float x, y; } Vec;
typedef struct { unsigned char r, g, b, a; } Color;
typedef struct Cam { Vec eye; float viewMatrix[4][4]; int kind; } Cam;
typedef struct Bits { int a : 3; } Bits;
typedef struct Linked { struct Linked *next; } Linked;
typedef enum { KEY_NONE, KEY_A = 65, KEY_B } Key;
typedef struct Win Win;
typedef void (*FillFn)(void *user, float *samples, int frames);
typedef int VisitFn(void *user, const char *name, const Vec *at, char **rest);
Win *gfx_open(const char *title, double scale);
int gfx_make(int size, Win **out);
void gfx_close(Win *w);
const char *gfx_title(const Win *w);
void gfx_draw(Win *w, const Vec *points, int count, Color tint);
void gfx_look(Cam *cam, Key key);
Cam gfx_camera(void);
Key gfx_key(void);
void gfx_play(FillFn fill, void *user);
void gfx_visit(Win *w, VisitFn *visit, void *user);
void gfx_text(Win *w, const char *s, int len);
void gfx_mix(float *samples, unsigned short count);
void gfx_bits(Bits b);
void gfx_linked(Linked *l);
void gfx_log(const char *fmt, ...);
`

func TestGenerateShapes(t *testing.T) {
	if _, err := exec.LookPath("clang"); err != nil {
		t.Skip("no clang")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "gfx.h"), []byte(shapes), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, match := range [][]string{{"gfx_", "GFX_"}, {"*"}} {
		got, err := Generate(Options{Lib: "gfx", Header: "gfx.h", Match: match, Args: []string{"-I", dir}})
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{
			"const MAX: I32 = 12",
			"const MASK: U32 = 2147483649",
			"const KEY_A: I32 = 65",
			"const KEY_B: I32 = 66",
			`type Vec = struct "Vec" {`,
			`type Color = struct "Color" {`,
			"view_matrix: Array[F32, 16] = \"viewMatrix\"",
			"eye:         Vec",
			"fn open(title: Text[max 1024], scale: F64) -> Win or GfxError",
			"nul -> GfxError.Failed",
			"fn make(size: I32) -> Win or GfxError",
			`= "[&] { Win* made = nullptr; return gfx_make($size, &made) == 0 ? made : nullptr; }()"`,
			"fn title(w: Win) -> Text[max 1024] or GfxError",
			"fn draw(w: inout Win, points: View[Vec], tint: Color)",
			"requires points.len <= 2147483647",
			"fn look(cam: inout Cam, key: I32)",
			`= "gfx_look($cam.ptr, static_cast<Key>($key))"`,
			"fn camera() -> Cam",
			"fn key() -> I32",
			`callback FillFn(a2: inout View[F32]) = "FillFn"`,
			`a2.ptr = "$2"`,
			`a2.len = "$3"`,
			"$1 (void *) is left out",
			"fn play(fill: FillFn)",
			`= "gfx_play($fill, nullptr)"`,
			`callback VisitFn(a2: Text[max 1024], a3: Vec) -> I32 = "VisitFn *"`,
			`a3 = "*$3"`,
			"$4 (char **) is left out",
			"fn text(w: inout Win, s: Text[max 4096])",
			"fn mix(samples: set List[F32, max 4096])",
			"// skipped gfx_bits: parameter b has type Bits, which cannot be mirrored: a is a bit field",
			"// skipped gfx_linked: parameter l has type Linked *, which cannot be mirrored: next is of type struct Linked *",
			"// skipped gfx_log: variadic",
		} {
			if match[0] == "*" && strings.HasPrefix(want, "const MA") {
				want = "const GFX_" + strings.TrimPrefix(want, "const ")
			}
			if !strings.Contains(got, want) && !strings.Contains(got, strings.Replace(want, "fn ", "fn gfx_", 1)) && !strings.Contains(got, strings.Replace(want, "GFX_", "", 1)) {
				t.Errorf("draft with %v lacks %q", match, want)
			}
		}
		if t.Failed() {
			t.Fatal(got)
		}
		checksAndCompiles(t, dir, got)
	}
}

// checksAndCompiles holds a draft to what it promises: it is a contract, and C++
// that a compiler takes.
func checksAndCompiles(t *testing.T, include, contract string) {
	t.Helper()
	s, err := check.NewSolver()
	if err != nil {
		t.Skipf("z3 not available: %v", err)
	}
	defer s.Close()
	proj := t.TempDir()
	for name, text := range map[string]string{
		"project.toml":         "name       = \"app\"\nkind       = \"lib\"\nstack_max  = 262144\n[dependencies]\n",
		"imports/gfx.contract": contract,
		"src/app.blz":          "use gfx\n\nfn key() -> I32 {\n  return gfx.KEY_A\n}\n",
		"src/app.api.blz":      "fn key() -> I32\n",
	} {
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
	var prog *check.Program
	if diags.Len() == 0 {
		prog = check.Check(p, s, &diags)
	}
	if diags.Len() > 0 {
		var b bytes.Buffer
		diags.WriteText(&b)
		t.Fatalf("the draft does not check:\n%s\n%s", b.String(), contract)
	}
	cxx := os.Getenv("CXX")
	if cxx == "" {
		cxx = "clang++"
	}
	src := filepath.Join(proj, "app.cpp")
	// The header is C, as its declarations say to C++ when a library writes one.
	text := strings.Replace(emit.Program(prog), "#include <gfx.h>", "extern \"C\" {\n#include <gfx.h>\n}", 1)
	if err := os.WriteFile(src, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(proj, "blaise.hpp"), []byte(emit.Runtime), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(cxx, "-std=c++20", "-fsyntax-only", "-I", include, src).CombinedOutput(); err != nil {
		t.Fatalf("the draft does not compile:\n%s\n%s", out, contract)
	}
}

// The Windows headers through MinGW-w64: DWORD is 32 bits there, and BOOL
// results become a zero test.
func TestGenerateWindows(t *testing.T) {
	if _, err := exec.LookPath("clang"); err != nil {
		t.Skip("no clang")
	}
	if _, err := exec.LookPath("x86_64-w64-mingw32-gcc"); err != nil {
		t.Skip("no MinGW-w64")
	}
	got, err := Generate(Options{
		Lib: "win", Header: "windows.h", Links: []string{"kernel32"}, Windows: true,
		Match: []string{"GetTickCount64", "GetHandleInformation", "WaitForSingleObject", "CreateEventW"},
		Owned: map[string]string{"HANDLE": "CloseHandle"},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`type Handle = owned "HANDLE" release "CloseHandle"`,
		"fn get_tick_count64() -> U64",
		"fn get_handle_information(h_object: inout Handle, lpdw_flags: set U32) -> or WinError",
		"result zero -> WinError.Failed from inferred",
		"fn wait_for_single_object(h_handle: inout Handle, dw_milliseconds: U32) -> U32",
		"// skipped CreateEventW: parameter lpEventAttributes has type LPSECURITY_ATTRIBUTES",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("draft lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "WaitForSingleObjectEx") {
		t.Errorf("a name without a trailing _ is matched exactly:\n%s", got)
	}
}

// Two names of C may be one here: with one value it is declared once, and with
// another it has a name of its own.
func TestGenerateSameNames(t *testing.T) {
	if _, err := exec.LookPath("clang"); err != nil {
		t.Skip("no clang")
	}
	dir := t.TempDir()
	h := "#define _WIDE 1\n#define __WIDE__ 1\n#define WIDE_ 2\n#define __WIDE 3\nvoid gfx_go(void);\n"
	if err := os.WriteFile(filepath.Join(dir, "gfx.h"), []byte(h), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := Generate(Options{Lib: "gfx", Header: "gfx.h", Match: []string{"*"}, Args: []string{"-I", dir}})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"const WIDE: I32", "const WIDE_2: I32", "const WIDE_3: I32"} {
		if strings.Count(got, want) != 1 {
			t.Errorf("the draft has %d times %q", strings.Count(got, want), want)
		}
	}
}
