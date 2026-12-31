package emit

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// windowsManifest makes UTF-8 the process code page (Windows 10 1903 and
// later): the narrow C functions a program or its libraries call, such as
// getenv, fopen and the program's arguments, then use UTF-8, as Text does,
// instead of the system's ANSI code page.
const windowsManifest = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<assembly xmlns="urn:schemas-microsoft-com:asm.v1" manifestVersion="1.0">
  <compatibility xmlns="urn:schemas-microsoft-com:compatibility.v1">
    <application>
      <supportedOS Id="{8e0f7a12-bfb3-4fe8-b9a5-48fd50a15a9a}"/>
    </application>
  </compatibility>
  <application xmlns="urn:schemas-microsoft-com:asm.v3">
    <windowsSettings>
      <activeCodePage xmlns="http://schemas.microsoft.com/SMI/2019/WindowsSettings">UTF-8</activeCodePage>
    </windowsSettings>
  </application>
</assembly>
`

// WindowsLinker makes the executable, and compiles too where there is no clang.
const WindowsLinker = "x86_64-w64-mingw32-g++"

// WindowsCompiler is the compiler of a Windows build and the flags that make it
// one: $CXX, or clang on MinGW-w64's headers, or else MinGW-w64's GCC, which is up
// to a third slower (examples/brc). GCC links in each case.
func WindowsCompiler() (cxx string, flags []string) {
	if cxx := os.Getenv("CXX"); cxx != "" {
		return cxx, nil
	}
	if _, err := exec.LookPath("clang++"); err != nil || runtime.GOOS == "windows" {
		return WindowsLinker, nil // on Windows, a clang is most often that of Visual Studio
	}
	cmd := exec.Command(WindowsLinker, "-xc++", "-E", "-v", "-")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return WindowsLinker, nil // which says what is wrong with it
	}
	// Variables of a thread as GCC has them: the linker of Ubuntu 24.04 spoils the address
	// of clang's own.
	flags = []string{"--target=x86_64-w64-mingw32", "-femulated-tls", "-nostdinc++", "-nostdlibinc"}
	_, list, _ := strings.Cut(string(out), "#include <...> search starts here:")
	list, _, _ = strings.Cut(list, "End of search list.")
	for _, dir := range strings.Split(list, "\n") {
		// Clang has builtin headers of its own: GCC's do not parse.
		dir = filepath.ToSlash(strings.TrimSpace(dir))
		if dir == "" || strings.Contains(dir, "/lib/gcc/") && (strings.HasSuffix(dir, "/include") || strings.HasSuffix(dir, "/include-fixed")) && !strings.HasSuffix(dir, "x86_64-w64-mingw32/include") {
			continue
		}
		flags = append(flags, "-isystem", dir)
	}
	return "clang++", flags
}

// WindowsResources writes the manifest of a Windows executable to dir and
// compiles it with windres ($WINDRES, or MinGW-w64's), returning the object
// to link.
func WindowsResources(dir string) (string, error) {
	man := filepath.Join(dir, "blaise.manifest")
	rc := filepath.Join(dir, "blaise.rc")
	obj := filepath.Join(dir, "blaise-res.o")
	if err := os.WriteFile(man, []byte(windowsManifest), 0o644); err != nil {
		return "", err
	}
	// 1 is CREATEPROCESS_MANIFEST_RESOURCE_ID and 24 is RT_MANIFEST.
	if err := os.WriteFile(rc, []byte("1 24 \"blaise.manifest\"\n"), 0o644); err != nil {
		return "", err
	}
	windres := os.Getenv("WINDRES")
	if windres == "" {
		windres = "x86_64-w64-mingw32-windres"
		if _, err := exec.LookPath(windres); err != nil && runtime.GOOS == "windows" {
			windres = "windres" // as MSYS2 names it
		}
	}
	cmd := exec.Command(windres, "-O", "coff", "-i", "blaise.rc", "-o", "blaise-res.o")
	cmd.Dir = dir
	if b, err := cmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("%s failed: %w\n%s", windres, err, b)
	}
	return obj, nil
}
