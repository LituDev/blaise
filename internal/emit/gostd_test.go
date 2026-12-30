package emit_test

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// goOp is a function of the library beside what Go's gives for the same
// arguments; ok is false when it fails. With a ? after its name one may fail
// where the other does not: for files with damage that Go does not see, or does
// not look for.
type goOp struct {
	name string
	args func(r *rand.Rand) (a, b []byte)
	want func(a, b []byte) (out []byte, ok bool)
}

// readsOf says what is wrong with what a function gives where that need not be
// what Go's does, so that it has no want.
var readsOf = map[string]func(got, a, b []byte) string{}

// opsOf are the operations of internal/testdata/net/gostd, a file for each of its
// modules.
var opsOf = map[string][]goOp{}

// TestStdAgainstGo runs functions of the library on inputs made at random and
// compares each result with that of Go's library.
func TestStdAgainstGo(t *testing.T) {
	bin := buildMain(t, "../testdata/net/gostd", "-O1")
	for mod, ops := range opsOf {
		t.Run(mod, func(t *testing.T) {
			t.Parallel()
			rounds := 3000
			if mod == "packs" || mod == "pictures" || mod == "seals" {
				rounds = 500 // whole files, and slow keys
			}
			againstGo(t, bin, ops, rounds)
		})
	}
}

// BLAISE_STD_SEEDS=from-to repeats each comparison with those seeds in place of the
// one it always has: a search for faults, and not only a test.
func againstGo(t *testing.T, bin string, ops []goOp, rounds int) {
	from, to := uint64(7), uint64(7)
	if s := os.Getenv("BLAISE_STD_SEEDS"); s != "" {
		if _, err := fmt.Sscanf(s, "%d-%d", &from, &to); err != nil {
			t.Fatalf("BLAISE_STD_SEEDS=%s: %v", s, err)
		}
	}
	for seed := from; seed <= to; seed++ {
		againstGoOnce(t, bin, ops, rounds, seed)
	}
}

func againstGoOnce(t *testing.T, bin string, ops []goOp, rounds int, seed uint64) {
	type call struct {
		op   goOp
		a, b []byte
	}
	var calls []call
	var in []byte
	add := func(x []byte) {
		in = binary.LittleEndian.AppendUint32(in, uint32(len(x)))
		in = append(in, x...)
	}
	for i, op := range ops {
		r := rand.New(rand.NewPCG(uint64(i), seed))
		for range rounds {
			a, b := op.args(r)
			calls = append(calls, call{op, a, b})
			add([]byte(strings.TrimSuffix(op.name, "?")))
			add(a)
			add(b)
		}
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "in.bin"), in, 0o644); err != nil {
		t.Fatal(err)
	}
	if other := os.Getenv("BLAISE_STD_RUNNER"); other != "" {
		bin = other // a script that has another machine make out.bin of in.bin
	}
	cmd := exec.Command(bin)
	cmd.Dir = dir
	if msg, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, msg)
	}
	out, err := os.ReadFile(filepath.Join(dir, "out.bin"))
	if err != nil {
		t.Fatal(err)
	}
	_ = os.RemoveAll(dir) // with many seeds they fill the disk
	wrong, good := map[string]int{}, map[string]int{}
	for _, c := range calls {
		ok, n := out[0] == 1, binary.LittleEndian.Uint32(out[1:])
		got := out[5 : 5+n]
		out = out[5+n:]
		if reads := readsOf[c.op.name]; reads != nil {
			good[c.op.name]++
			why := "it failed"
			if ok {
				why = reads(got, c.a, c.b)
			} else if strings.HasSuffix(c.op.name, "?") {
				why = ""
			}
			if why == "" {
				continue
			}
			if wrong[c.op.name]++; wrong[c.op.name] <= 3 {
				t.Errorf("%s(%q, %q): %.300s", c.op.name, cut(c.a), cut(c.b), why)
			}
			continue
		}
		want, wantOK := c.op.want(c.a, c.b)
		if wantOK {
			good[c.op.name]++
		}
		if loose := strings.HasSuffix(c.op.name, "?"); ok == wantOK && (!ok || bytes.Equal(got, want)) || loose && !(ok && wantOK) {
			continue
		}
		if wrong[c.op.name]++; wrong[c.op.name] <= 3 {
			at := 0 // where they part, or the bytes before it
			for at < min(len(got), len(want)) && got[at] == want[at] {
				at++
			}
			at = max(0, at-40)
			t.Errorf("%s(%q, %q)\n from byte %d\n got %q %v\nwant %q %v", c.op.name, cut(c.a), cut(c.b), at, cut(got[at:]), ok, cut(want[at:]), wantOK)
		}
	}
	for _, op := range ops {
		if wrong[op.name] > 0 {
			t.Errorf("%s: %d of %d differ (seed %d)", op.name, wrong[op.name], rounds, seed)
		}
		if good[op.name] < rounds/50 && !strings.HasSuffix(op.name, "?") {
			t.Errorf("%s: only %d of %d inputs were good ones", op.name, good[op.name], rounds)
		}
	}
}

func cut(b []byte) string {
	if len(b) > 160 {
		return fmt.Sprintf("%s... (%d)", b[:160], len(b))
	}
	return string(b)
}

// some makes a string of up to most of the parts.
func some(r *rand.Rand, most int, parts ...string) []byte {
	var out []byte
	for range r.IntN(most + 1) {
		out = append(out, parts[r.IntN(len(parts))]...)
	}
	return out
}

// noise makes up to most bytes of any value.
func noise(r *rand.Rand, most int) []byte {
	out := make([]byte, r.IntN(most+1))
	for i := range out {
		out[i] = byte(r.Uint32())
	}
	return out
}

// damaged changes, drops or adds a byte or two of x, one time in two.
func damaged(r *rand.Rand, x []byte, bytes string) []byte {
	x = append([]byte(nil), x...)
	if r.IntN(2) == 0 {
		return x
	}
	for range 1 + r.IntN(2) {
		at, c := r.IntN(len(x)+1), bytes[r.IntN(len(bytes))]
		switch {
		case at == len(x) || r.IntN(3) == 0:
			x = append(x[:at], append([]byte{c}, x[at:]...)...)
		case r.IntN(2) == 0:
			x = append(x[:at], x[at+1:]...)
		default:
			x[at] = c
		}
	}
	return x
}
