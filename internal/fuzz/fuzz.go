// Package fuzz implements `blaise fuzz`: it mutates projects that check,
// and runs every mutant the checker still accepts under the address and
// undefined-behaviour sanitizers.
//
// The oracle is the promise of the language (spec 1): a program that
// checks has no out-of-bounds access, overflow, use-after-free or stack
// overflow. So a mutant that checks and then trips a sanitizer, fails a
// runtime test of a fact the checker proved (bz::trap), crashes, or makes
// the C++ compiler refuse the emitted code is a bug in the checker, the
// emitter or the runtime. With Diff, a release build of each mutant runs
// too, with the proven tests left out as blaise build --release leaves them
// out, and a different output is a bug as well.
//
// A campaign can also make its programs (Made), each kind with an oracle of its
// own: tasks, parallel for, and proofs (evalproofs.go).
//
// A mutant that checks and runs becomes a seed in its turn, so changes add
// up across generations. Each finding is saved with the project that shows
// it, then reduced (reduce.go).
package fuzz

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Options configure a campaign.
type Options struct {
	Seeds   []string      // project directories to start from
	Out     string        // where findings are written
	Jobs    int           // workers; Cores() when 0
	For     time.Duration // stop after this long; 0 is no limit
	Max     int           // stop after this many programs; 0 is no limit
	Timeout time.Duration // per test run
	CXX     string
	Diff    bool   // compare each mutant with its release build
	Made    Made   // the programs to make, instead of mutants of the seeds
	Reduce  bool   // reduce each new finding
	Rand    uint64 // seed of the random choices; 0 picks one
	Corpus  int    // mutants kept to build on; 2000 when 0
	// Log receives progress lines and findings.
	Log func(string)
}

// Stats count what became of the programs tried.
type Stats struct {
	Tried    int
	ByKind   map[Kind]int
	Findings []*Finding
	Corpus   int
	Elapsed  time.Duration
}

// Finding is one bug, with the first program that showed it.
type Finding struct {
	Kind      Kind     `json:"kind"`
	Signature string   `json:"signature"`
	Seed      string   `json:"seed"`
	Edits     []string `json:"edits"`
	Dir       string   `json:"dir"`
	Reduced   string   `json:"reduced,omitempty"`
	Hits      int      `json:"hits"`
	Detail    string   `json:"-"`
	tree      Tree
}

// Made is a kind of program that a campaign makes itself, "" for mutants. It is
// also the seed of what such a campaign finds.
type Made string

const (
	Tasks  Made = "tasks"  // tasks that wait: light ones must do as heavy ones (GenTasks, GenCrowd, genLibs)
	Loops  Made = "loops"  // parallel for, which must do as an ordinary loop (GenLoops)
	Proofs Made = "proofs" // values that change in every way: what a run saw, the checker must allow (EvalProofs)
)

// Made is what fd's program is.
func (fd *Finding) Made() Made {
	if m := Made(fd.Seed); m == Tasks || m == Loops || m == Proofs {
		return m
	}
	return ""
}

// made makes a program of the kind that e is for, and runs it.
func (e *Evaluator) made(r *rand.Rand) (Tree, Result) {
	var t Tree
	switch {
	case e.Made == Proofs:
		return e.EvalProofs(r)
	case e.Made == Loops:
		t = GenLoops(r)
	case r.IntN(3) == 0:
		t = GenCrowd(r)
	case r.IntN(4) == 0:
		t = genLibs(r)
	default:
		t = GenTasks(r)
	}
	return t, e.Eval(t)
}

// entry is a program of the corpus: a seed, or a mutant that checked and
// ran, with the edits that lead to it from its seed.
type entry struct {
	seed  string
	tree  Tree
	edits []Edit
	out   string // the test runner's output, to keep only mutants that changed it
}

// Run fuzzes until the time or the count is spent, or stop is closed.
func Run(o Options, stop <-chan struct{}) (*Stats, error) {
	if o.Jobs <= 0 {
		o.Jobs = Cores()
	}
	if o.Corpus <= 0 {
		o.Corpus = 2000
	}
	if o.Rand == 0 {
		o.Rand = uint64(time.Now().UnixNano())
	}
	if o.Log == nil {
		o.Log = func(string) {}
	}
	if err := os.MkdirAll(o.Out, 0o755); err != nil {
		return nil, err
	}
	work, err := os.MkdirTemp("", "blaise-fuzz-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(work)

	f := &fuzzer{o: o, found: map[string]*Finding{}, stats: &Stats{ByKind: map[Kind]int{}}}
	if o.Made == "" {
		if err := f.loadSeeds(work); err != nil {
			return nil, err
		}
	}
	start := time.Now()
	var wg sync.WaitGroup
	done := make(chan struct{})
	var once sync.Once
	finish := func() { once.Do(func() { close(done) }) }
	if o.For > 0 {
		t := time.AfterFunc(o.For, finish)
		defer t.Stop()
	}
	go func() {
		select {
		case <-stop:
			finish()
		case <-done:
		}
	}()
	go func() {
		tick := time.NewTicker(30 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-done:
				return
			case <-tick.C:
				o.Log(f.progress(time.Since(start)))
			}
		}
	}()
	for w := range o.Jobs {
		ev, err := NewEvaluator(filepath.Join(work, fmt.Sprintf("w%d", w)), o.CXX, o.Timeout, o.Diff)
		if err != nil {
			finish()
			wg.Wait()
			return nil, err
		}
		ev.Made = o.Made
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer ev.Close()
			r := rand.New(rand.NewPCG(o.Rand, uint64(w)))
			for {
				select {
				case <-done:
					return
				default:
				}
				if !f.step(ev, r, stop) {
					finish()
					return
				}
			}
		}()
	}
	wg.Wait()
	finish()
	f.stats.Elapsed = time.Since(start)
	o.Log(f.progress(f.stats.Elapsed))
	if o.Reduce {
		for _, fd := range f.stats.Findings {
			select {
			case <-stop:
				return f.stats, nil
			default:
			}
			if fd.Signature == LoopDiffers.sig("an ordinary loop") {
				continue // with a line less in one of the two, they may differ
			}
			f.reduce(work, fd)
		}
	}
	return f.stats, nil
}

type fuzzer struct {
	o      Options
	mu     sync.Mutex
	seeds  []*entry
	corpus []*entry
	found  map[string]*Finding
	stats  *Stats
}

// loadSeeds reads each seed and keeps those that check and whose tests
// pass as they are: a seed that already fails would blame the mutations.
func (f *fuzzer) loadSeeds(work string) error {
	ev, err := NewEvaluator(filepath.Join(work, "seeds"), f.o.CXX, f.o.Timeout, f.o.Diff)
	if err != nil {
		return err
	}
	defer ev.Close()
	for _, dir := range f.o.Seeds {
		t, err := ReadTree(dir)
		if err != nil {
			return err
		}
		if len(t.Mutable()) == 0 {
			f.o.Log(fmt.Sprintf("seed %s: no source to mutate, left out", dir))
			continue
		}
		res := ev.Eval(t)
		if res.Kind.IsFinding() {
			// The seed misbehaves with no change: that is its own test of
			// the runtime (a contract that lies, say), not something the
			// mutations found. It would be reported on every run.
			f.o.Log(fmt.Sprintf("seed %s: %s as it is, left out: %s", dir, res.Kind, res.Signature))
			continue
		}
		if res.Kind != Passed {
			f.o.Log(fmt.Sprintf("seed %s: %s as it is, left out: %s", dir, res.Kind, oneLine(res.Detail)))
			continue
		}
		f.seeds = append(f.seeds, &entry{seed: dir, tree: t, out: res.Stdout})
		f.o.Log(fmt.Sprintf("seed %s: ok in %s", dir, res.Duration.Round(time.Millisecond)))
	}
	if len(f.seeds) == 0 {
		return fmt.Errorf("no seed checks and passes its tests")
	}
	return nil
}

// step tries one mutant. It returns false when the count is spent. A
// result that arrives once stop is closed is dropped: Ctrl-C, or systemd stopping the service, signals the whole
// process group, so the compiler or program under way was killed and its
// result says nothing about the child.
func (f *fuzzer) step(ev *Evaluator, r *rand.Rand, stop <-chan struct{}) bool {
	f.mu.Lock()
	if f.o.Max > 0 && f.stats.Tried >= f.o.Max {
		f.mu.Unlock()
		return false
	}
	f.stats.Tried++
	if made := f.o.Made; made != "" {
		f.mu.Unlock()
		t, res := ev.made(r)
		return f.judge(r, &entry{seed: string(made), tree: t}, res, "", stop)
	}
	parent := f.seeds[r.IntN(len(f.seeds))]
	// Half the time start from a mutant that ran, so changes add up.
	if len(f.corpus) > 0 && r.IntN(2) == 0 {
		parent = f.corpus[r.IntN(len(f.corpus))]
	}
	f.mu.Unlock()

	child := &entry{seed: parent.seed, tree: parent.tree.clone(), edits: append([]Edit{}, parent.edits...)}
	files := child.tree.Mutable()
	sw := newSwarm(r)
	n := 1
	for n < 4 && r.IntN(3) == 0 {
		n++
	}
	for range n {
		file := files[r.IntN(len(files))]
		src, ed, ok := mutateOnce(r, file, child.tree[file], sw)
		if !ok {
			continue
		}
		child.tree[file] = src
		child.edits = append(child.edits, ed)
	}
	if len(child.edits) == len(parent.edits) {
		return true
	}
	return f.judge(r, child, ev.Eval(child.tree), parent.out, stop)
}

// judge keeps what child shows, which gave res and whose parent printed out. It
// returns false once stop is closed.
func (f *fuzzer) judge(r *rand.Rand, child *entry, res Result, out string, stop <-chan struct{}) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	select {
	case <-stop:
		f.stats.Tried--
		return false
	default:
	}
	f.stats.ByKind[res.Kind]++
	switch {
	case res.Kind.IsFinding():
		f.record(child, res)
	case (res.Kind == Passed || res.Kind == Failed) && f.o.Made == "" && res.Stdout != out && len(child.edits) <= 12:
		child.out = res.Stdout
		// Past o.Corpus mutants, a new one replaces a random one.
		if len(f.corpus) < f.o.Corpus {
			f.corpus = append(f.corpus, child)
		} else {
			f.corpus[r.IntN(len(f.corpus))] = child
		}
		f.stats.Corpus = len(f.corpus)
	}
	return true
}

// record saves a finding the first time its signature is seen, and counts
// it after that. f.mu is held, or the workers have not started.
func (f *fuzzer) record(e *entry, res Result) {
	sig := res.Signature
	if sig == "" {
		sig = string(res.Kind)
	}
	if fd, ok := f.found[sig]; ok {
		fd.Hits++
		return
	}
	sum := sha256.Sum256([]byte(sig))
	name := string(res.Kind) + "-" + hex.EncodeToString(sum[:4])
	fd := &Finding{Kind: res.Kind, Signature: sig, Seed: e.seed, Dir: filepath.Join(f.o.Out, name), Hits: 1, Detail: res.Detail, tree: e.tree}
	for _, ed := range e.edits {
		fd.Edits = append(fd.Edits, ed.String())
	}
	f.found[sig] = fd
	f.stats.Findings = append(f.stats.Findings, fd)
	if err := fd.save(); err != nil {
		f.o.Log(fmt.Sprintf("cannot save %s: %v", fd.Dir, err))
	}
	f.o.Log(fmt.Sprintf("FINDING %s\n  %s\n  from %s after %d edits, saved in %s", fd.Kind, fd.Signature, fd.Seed, len(fd.Edits), fd.Dir))
}

// save writes the project that shows the finding, formatted so that blaise
// test runs it as it is, with a report beside it.
func (fd *Finding) save() error {
	t := fd.tree.clone()
	t.formatSources()
	if err := t.Write(filepath.Join(fd.Dir, "project")); err != nil {
		return err
	}
	return fd.writeReport()
}

func (fd *Finding) writeReport() error {
	b, err := json.MarshalIndent(fd, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(fd.Dir, "finding.json"), append(b, '\n'), 0o644); err != nil {
		return err
	}
	var s strings.Builder
	fmt.Fprintf(&s, "%s\n\n%s\n\nFrom the seed %s, with these edits:\n", fd.Kind, fd.Signature, fd.Seed)
	for _, e := range fd.Edits {
		fmt.Fprintf(&s, "  %s\n", e)
	}
	fmt.Fprintf(&s, "\nReplay: blaise fuzz -replay %s\n", fd.Dir)
	if fd.Reduced != "" {
		fmt.Fprintf(&s, "Reduced: %s\n", fd.Reduced)
	}
	fmt.Fprintf(&s, "\nOutput:\n%s\n", fd.Detail)
	return os.WriteFile(filepath.Join(fd.Dir, "report.txt"), []byte(s.String()), 0o644)
}

func (f *fuzzer) progress(d time.Duration) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	s := f.stats
	ran := s.ByKind[Passed] + s.ByKind[Failed]
	accepted := 0.0
	if s.Tried > 0 {
		accepted = 100 * float64(ran+len(s.Findings)) / float64(s.Tried)
	}
	rate := float64(s.Tried) / max(d.Seconds(), 1)
	return fmt.Sprintf("%s: %d programs (%.1f/s), %.1f%% checked and ran, corpus %d, %d timeouts, %d findings",
		d.Round(time.Second), s.Tried, rate, accepted, len(f.corpus), s.ByKind[Timeout], len(s.Findings))
}
