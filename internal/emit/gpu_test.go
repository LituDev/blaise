package emit_test

import (
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// noGpu skips where there is no SDL3 with its GPU interface, or nothing that draws.
func noGpu(t *testing.T, out string) {
	t.Helper()
	if strings.HasPrefix(out, "Gpu(Failed)\nNo supported SDL_GPU backend") || strings.HasPrefix(out, "Gpu(Failed)\nThe video driver did not add") {
		t.Skip("nothing here draws")
	}
}

func noSdl(t *testing.T) {
	t.Helper()
	if exec.Command("pkg-config", "--atleast-version=3.2", "sdl3").Run() != nil {
		t.Skip("SDL3 not installed")
	}
}

func TestRunGpu(t *testing.T) {
	noSdl(t)
	// The library is that of the example.
	dir := t.TempDir()
	for _, from := range []string{"../testdata/net/gpu", "../../examples/skim/imports"} {
		to := dir
		if strings.HasSuffix(from, "imports") {
			to = filepath.Join(dir, "imports")
		}
		if err := os.CopyFS(to, os.DirFS(from)); err != nil {
			t.Fatal(err)
		}
	}
	out := runIn(t, t.TempDir(), buildMain(t, dir))
	noGpu(t, out)
	same(t, "what is drawn, and what each mistake gives", out, `255 128 0
0 0 255
0 0 255
too many: Range
floats as indices: Misuse
no pass: Misuse
no pipeline: Misuse
draws in what it reads: Misuse
no uniforms and no texture: Misuse
no such texture: Range
no vertices: Range
one vertex: Range
an index past the vertices: Range
four instances: Range
seven indices: Range
`)
}

// TestSkim has the game steer itself, and looks at the picture: the sky above, the
// ship in the middle, the score.
func TestSkim(t *testing.T) {
	noSdl(t)
	bin := buildMain(t, "../../examples/skim")
	shot := filepath.Join(t.TempDir(), "a.png")
	t.Setenv("SKIM_SHOT", shot)
	t.Setenv("SKIM_FRAMES", "240")
	out := runIn(t, t.TempDir(), bin)
	noGpu(t, out)
	same(t, "output", out, "")
	f, err := os.Open(shot)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	img, err := png.Decode(f)
	if err != nil {
		t.Fatal(err)
	}
	near := func(what string, x, y int, r, g, b uint32) {
		R, G, B, _ := img.At(x, y).RGBA()
		off := func(a, b uint32) bool { a >>= 8; return a > b+12 || b > a+12 }
		if off(R, r) || off(G, g) || off(B, b) {
			t.Errorf("%s: at %d, %d is %d %d %d, want about %d %d %d", what, x, y, R>>8, G>>8, B>>8, r, g, b)
		}
	}
	near("the sky", 640, 20, 26, 41, 77)
	near("a figure of the score", 1240, 35, 255, 255, 255)
}
