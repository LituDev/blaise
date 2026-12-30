package emit_test

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/bzip2"
	"compress/lzw"
	"errors"
	"fmt"
	"go/build"
	"io"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

func init() { opsOf["packs"] = packOps }

// goFiles are the files that Go tests one of its packages with, but for those
// that have one of `but` in their name.
func goFiles(pattern string, but ...string) [][]byte {
	names, _ := filepath.Glob(filepath.Join(build.Default.GOROOT, "src", pattern))
	var out [][]byte
	for _, n := range names {
		if slices.ContainsFunc(but, func(x string) bool { return strings.Contains(n, x) }) {
			continue
		}
		if b, err := os.ReadFile(n); err == nil && len(b) < 200_000 {
			out = append(out, b)
		}
	}
	return out
}

// bzipped are files packed by the bzip2 program, where there is one: Go's
// library does not write them.
func bzipped() [][]byte {
	out := goFiles("compress/bzip2/testdata/*.bz2")
	r := rand.New(rand.NewPCG(3, 3))
	for i := range 30 {
		text := bytes.Repeat(some(r, 50, "a", "aaaaaaaaaa", "b", "hello ", "\x00", "\xff"), 1+i*7)
		cmd := exec.Command("bzip2", "-c", fmt.Sprintf("-%d", 1+i%9))
		cmd.Stdin = bytes.NewReader(append(text, noise(r, 500)...))
		if b, err := cmd.Output(); err == nil {
			out = append(out, b)
		}
	}
	return out
}

// hurt gives one of the files with a few bits changed.
func hurt(files [][]byte) func(r *rand.Rand) ([]byte, []byte) {
	return func(r *rand.Rand) ([]byte, []byte) {
		x := bytes.Clone(files[r.IntN(len(files))])
		for range 1 + r.IntN(2) {
			x[r.IntN(len(x))] ^= 1 << r.IntN(8)
		}
		return x, nil
	}
}

func oneOf(files [][]byte) func(r *rand.Rand) ([]byte, []byte) {
	return func(r *rand.Rand) ([]byte, []byte) { return files[r.IntN(len(files))], nil }
}

func lzwArgs(r *rand.Rand) ([]byte, []byte) {
	width := 2 + r.IntN(7)
	x := noise(r, []int{20, 300, 9000}[r.IntN(3)])
	for i := range x {
		x[i] &= 1<<width - 1
		if r.IntN(2) == 0 {
			x[i] &= 1
		}
	}
	return x, []byte{byte(width), byte(r.IntN(2))}
}

func goLZW(a, b []byte) []byte {
	var out bytes.Buffer
	w := lzw.NewWriter(&out, lzw.Order(b[1]), int(b[0]))
	if _, err := w.Write(a); err != nil {
		panic(err)
	}
	_ = w.Close()
	return out.Bytes()
}

func nameAndBody(r *rand.Rand) ([]byte, []byte) {
	return append(some(r, []int{4, 40}[r.IntN(2)], "a", "b/", "name-", "é", ".txt", "0123456789"), 'z'), noise(r, 2000)
}

var packOps = []goOp{
	{"unbzip2", oneOf(bzips), goBzip2},
	{"unbzip2?", hurt(bzips), goBzip2},
	{"untar?", hurt(tars), wantTar},
	{"unzip?", hurt(zips), wantZip},
	{"lzw", lzwArgs, yes(goLZW)},
	{"unlzw", func(r *rand.Rand) ([]byte, []byte) {
		a, b := lzwArgs(r)
		return damaged(r, goLZW(a, b), "\x00\x55"), b
	}, func(a, b []byte) ([]byte, bool) {
		out, err := io.ReadAll(lzw.NewReader(bytes.NewReader(a), lzw.Order(b[1]), int(b[0])))
		return out, err == nil
	}},
	{"untar", func(r *rand.Rand) ([]byte, []byte) {
		if r.IntN(2) == 0 {
			return oneOf(tars)(r)
		}
		return goTar(r), nil
	}, wantTar},
	{"tar", func(r *rand.Rand) ([]byte, []byte) {
		a, b := nameAndBody(r)
		return append([]byte("n"), a...), b
	}, nil},
	{"unzip", func(r *rand.Rand) ([]byte, []byte) {
		if r.IntN(2) == 0 {
			return oneOf(zips)(r)
		}
		return goZip(r), nil
	}, wantZip},
	{"zip", func(r *rand.Rand) ([]byte, []byte) {
		a, b := nameAndBody(r)
		return append([]byte("n"), a...), b
	}, nil},
}

var (
	bzips = bzipped()
	// std.archive.tar leaves holes out, which Go fills, and passes over
	// attributes and what Go 1.7 wrote wrongly.
	tars = goFiles("archive/tar/testdata/*.tar", "sparse", "incremental", "nul-xattrs", "go17")
	zips = goFiles("archive/zip/testdata/*.zip")
)

// What Blaise writes is not what Go does byte for byte, so it is Go that reads
// it.
func init() {
	readsOf["tar"] = func(got, a, b []byte) string {
		in := tar.NewReader(bytes.NewReader(got))
		name := string(a)
		for _, want := range []tar.Header{
			{Name: name, Size: int64(len(b)), Mode: 420, ModTime: time.Unix(1700000000, 0), Typeflag: tar.TypeReg},
			{Name: "dir/", Mode: 493, ModTime: time.Unix(0, 0), Typeflag: tar.TypeDir},
			{Name: "link", Linkname: name, Mode: 511, ModTime: time.Unix(5, 0), Typeflag: tar.TypeSymlink},
		} {
			h, err := in.Next()
			if err != nil {
				return err.Error()
			}
			if h.Name != want.Name || h.Linkname != want.Linkname || h.Size != want.Size || h.Mode != want.Mode || !h.ModTime.Equal(want.ModTime) || h.Typeflag != want.Typeflag {
				return fmt.Sprintf("header %+v", h)
			}
			if body, err := io.ReadAll(in); err != nil || h.Size > 0 && !bytes.Equal(body, b) {
				return fmt.Sprintf("body %q %v", body, err)
			}
		}
		if _, err := in.Next(); err != io.EOF {
			return fmt.Sprint("the end: ", err)
		}
		return ""
	}
	readsOf["zip"] = func(got, a, b []byte) string {
		in, err := zip.NewReader(bytes.NewReader(got), int64(len(got)))
		if err != nil || len(in.File) != 3 {
			return fmt.Sprint(in, err)
		}
		for k, want := range []struct {
			name string
			body []byte
		}{{string(a), b}, {"dir/", nil}, {"small", []byte("x")}} {
			f := in.File[k]
			r, err := f.Open()
			if err != nil {
				return err.Error()
			}
			body, err := io.ReadAll(r)
			if err != nil || f.Name != want.name || !bytes.Equal(body, want.body) || f.Mode().IsDir() != strings.HasSuffix(want.name, "/") {
				return fmt.Sprintf("%+v %q %v", f.FileHeader, body, err)
			}
		}
		return ""
	}
}

func goTar(r *rand.Rand) []byte {
	var out bytes.Buffer
	w := tar.NewWriter(&out)
	for range r.IntN(4) {
		name, body := nameAndBody(r)
		h := &tar.Header{Name: "n" + string(name), Size: int64(len(body)), Mode: int64(r.IntN(512)), ModTime: time.Unix(r.Int64N(1<<34), 0), Uid: r.IntN(1 << 30), Format: []tar.Format{tar.FormatUnknown, tar.FormatPAX, tar.FormatGNU}[r.IntN(3)]}
		if err := w.WriteHeader(h); err != nil {
			panic(err)
		}
		_, _ = w.Write(body)
	}
	_ = w.Close()
	return out.Bytes()
}

func goBzip2(a, _ []byte) ([]byte, bool) {
	out, err := io.ReadAll(bzip2.NewReader(bytes.NewReader(a)))
	return out, err == nil
}

func wantTar(a, _ []byte) ([]byte, bool) {
	in := tar.NewReader(bytes.NewReader(a))
	var out []byte
	for {
		h, err := in.Next()
		if errors.Is(err, io.EOF) {
			return out, true
		}
		if err != nil {
			return nil, false
		}
		if h.Typeflag == tar.TypeXGlobalHeader {
			continue
		}
		kind := map[byte]string{'0': "File", 0: "File", '1': "Link", '2': "Symlink", '5': "Dir"}[h.Typeflag]
		if kind == "" {
			kind = "Other"
		}
		body, err := io.ReadAll(in)
		if err != nil {
			return nil, false
		}
		out = fmt.Appendf(out, "%s%s|%s|%d|%d|%d|%d|%s|", kind, h.Name, h.Linkname, h.Mode, h.ModTime.Unix(), h.Uid, h.Gid, body)
	}
}

func goZip(r *rand.Rand) []byte {
	var out bytes.Buffer
	w := zip.NewWriter(&out)
	for range r.IntN(4) {
		name, body := nameAndBody(r)
		h := &zip.FileHeader{Name: "n" + string(name), Method: []uint16{zip.Store, zip.Deflate}[r.IntN(2)]}
		f, err := w.CreateHeader(h)
		if err != nil {
			panic(err)
		}
		if !strings.HasSuffix(h.Name, "/") {
			_, _ = f.Write(body)
		}
	}
	_ = w.SetComment(strings.Repeat("PK", r.IntN(30)))
	_ = w.Close()
	return slices.Concat(bytes.Repeat([]byte("#"), r.IntN(2)*20), out.Bytes())
}

func wantZip(a, _ []byte) ([]byte, bool) {
	in, err := zip.NewReader(bytes.NewReader(a), int64(len(a)))
	if err != nil {
		return nil, false
	}
	var out []byte
	for _, f := range in.File {
		mode := uint32(0)
		if by := f.CreatorVersion >> 8; by == 3 || by == 19 {
			mode = f.ExternalAttrs >> 16
		}
		out = fmt.Appendf(out, "%s|%d|", f.Name, mode)
		d, t := int(f.ModifiedDate), int(f.ModifiedTime) //nolint:staticcheck // what is in the file, with no zone
		at := time.Date(1980+d>>9, time.Month(d>>5&15), d&31, t>>11, t>>5&63, t&31*2, 0, time.UTC)
		if at.Year() == 1980+d>>9 && int(at.Month()) == d>>5&15 && at.Day() == d&31 && at.Hour() == t>>11 && at.Minute() == t>>5&63 && at.Second() == t&31*2 {
			out = append(out, at.Format("2006-01-02T15:04:05.000Z")...)
		}
		r, err := f.Open()
		if err != nil {
			return nil, false
		}
		body, err := io.ReadAll(r)
		if err != nil {
			return nil, false
		}
		out = append(append(out, body...), '\n')
	}
	return out, true
}
