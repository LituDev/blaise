package emit

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
)

// A build for Windows asks for libraries of Windows only.
func TestPkgConfigWindows(t *testing.T) {
	if _, err := exec.LookPath("pkg-config"); err != nil {
		t.Skip("no pkg-config")
	}
	dir := t.TempDir()
	pc := "Name: lab\nDescription: for a test\nVersion: 1\nLibs: -L/some/where -lLab\nCflags: -I/some/include\n"
	if err := os.WriteFile(filepath.Join(dir, "bzlab.pc"), []byte(pc), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv(windowsPackages, "")
	if out, err := pkgConfig(false, "--libs", "bzlab"); err == nil {
		t.Errorf("without %s: %q", windowsPackages, out)
	}
	t.Setenv(windowsPackages, dir)
	out, err := pkgConfig(false, "--libs", "bzlab")
	if err != nil || !slices.Equal(out, []string{"-L/some/where", "-lLab"}) {
		t.Errorf("got %q, %v", out, err)
	}
	if out, err := pkgConfig(true, "--libs", "bzlab"); err == nil {
		t.Errorf("a native build found it: %q", out)
	}
}
