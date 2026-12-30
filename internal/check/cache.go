// Proof cache. A query's answer depends only on its text, the limit and
// the solver, so the answer is stored under a hash of the three. Only
// definite answers are kept: an Unknown may be a query stopped by the clock
// (hang), so it is asked again.
//
// The answers are lines of 256 files, one by the first byte of the hash,
// each read once and then appended to. A file per answer took a disk block
// each: 2.4 GB for 5 MB of answers.

package check

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

// proofCache keeps answers in files under dir, or in mem when mem is set.
type proofCache struct {
	dir    string
	mem    *MemCache
	shards [256]shard
}

// shard is one file of the cache, as this process knows it.
type shard struct {
	mu   sync.Mutex
	seen map[string]Answer // nil until the file is read
}

const (
	// keyLen is how many hex digits of the hash are kept: 128 bits.
	keyLen = 32
	// shardMax is the size past which a file loses its older half when it
	// is next read, so the cache stays below 32 MB.
	shardMax = 128 << 10
)

// MemCache keeps proof answers in memory, shared by the solvers of one
// process, for a run too long to leave a file per answer: a fuzz campaign
// asks millions of queries. It holds at most Max answers, in two
// generations: when the newer fills half of Max it becomes the older and
// the older is dropped, so the answers asked again stay.
type MemCache struct {
	Max      int
	mu       sync.Mutex
	cur, old map[string]Answer
}

// NewMemCache keeps at most max answers.
func NewMemCache(max int) *MemCache {
	return &MemCache{Max: max, cur: map[string]Answer{}}
}

func (m *MemCache) get(key string) (Answer, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if a, ok := m.cur[key]; ok {
		return a, true
	}
	a, ok := m.old[key]
	if ok {
		m.cur[key] = a
	}
	return a, ok
}

func (m *MemCache) put(key string, a Answer) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.cur) >= max(m.Max/2, 1) {
		m.old, m.cur = m.cur, map[string]Answer{}
	}
	m.cur[key] = a
}

// Len is the number of answers kept.
func (m *MemCache) Len() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.cur) + len(m.old)
}

// DefaultCacheDir is where blaise keeps proof answers; BLAISE_CACHE
// overrides it, and BLAISE_CACHE=off turns the cache off.
func DefaultCacheDir() string {
	if d := os.Getenv("BLAISE_CACHE"); d != "" {
		if d == "off" {
			return ""
		}
		return d
	}
	base, err := os.UserCacheDir()
	if err != nil {
		return ""
	}
	return filepath.Join(base, "blaise", "proofs")
}

// UseCache keeps answers under dir. An empty dir leaves the cache off.
func (s *Solver) UseCache(dir string) {
	if s == nil || dir == "" {
		return
	}
	s.cache = &proofCache{dir: dir}
}

// UseMemCache keeps answers in m instead of files.
func (s *Solver) UseMemCache(m *MemCache) {
	if s == nil || m == nil {
		return
	}
	s.cache = &proofCache{mem: m}
}

func (s *Solver) cacheKey(query string, steps int) string {
	h := sha256.New()
	fmt.Fprintf(h, "%s\x00%d\x00", s.version, steps)
	h.Write([]byte(query))
	return hex.EncodeToString(h.Sum(nil))
}

func (pc *proofCache) shard(key string) (*shard, string) {
	n, err := hex.DecodeString(key[:2])
	if err != nil {
		panic("a proof key is not hexadecimal: " + key)
	}
	return &pc.shards[n[0]], filepath.Join(pc.dir, key[:2]+".txt")
}

// load reads the file at path into sh. A line is a key, a space and p or r;
// any other, such as one cut short by a crash, is passed over. When two
// lines have one key they agree, as the answer follows from the key.
func (sh *shard) load(path string) {
	sh.seen = map[string]Answer{}
	b, err := os.ReadFile(path)
	if err != nil {
		return
	}
	if len(b) > shardMax {
		b = b[len(b)-shardMax/2:]
		if i := bytes.IndexByte(b, '\n'); i >= 0 {
			b = b[i+1:]
		}
		replaceFile(path, b)
	}
	for _, l := range bytes.Split(b, []byte{'\n'}) {
		if len(l) != keyLen+2 || l[keyLen] != ' ' {
			continue
		}
		switch l[keyLen+1] {
		case 'p':
			sh.seen[string(l[:keyLen])] = Proven
		case 'r':
			sh.seen[string(l[:keyLen])] = Refuted
		}
	}
}

// replaceFile puts b in place of the file at path, whole or not at all. An
// answer another process adds meanwhile may be lost, and is asked again.
func replaceFile(path string, b []byte) {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return
	}
	_, werr := tmp.Write(b)
	cerr := tmp.Close()
	if werr != nil || cerr != nil || os.Rename(tmp.Name(), path) != nil {
		_ = os.Remove(tmp.Name())
	}
}

func (pc *proofCache) get(key string) (Answer, bool) {
	if pc.mem != nil {
		return pc.mem.get(key)
	}
	sh, path := pc.shard(key)
	sh.mu.Lock()
	defer sh.mu.Unlock()
	if sh.seen == nil {
		sh.load(path)
	}
	a, ok := sh.seen[key[:keyLen]]
	return a, ok
}

// put records a definite answer. A failure to write only costs a later
// query, so it is ignored.
func (pc *proofCache) put(key string, a Answer) {
	if a == Unknown {
		return
	}
	if pc.mem != nil {
		pc.mem.put(key, a)
		return
	}
	sh, path := pc.shard(key)
	sh.mu.Lock()
	defer sh.mu.Unlock()
	if sh.seen == nil {
		sh.load(path)
	}
	if _, ok := sh.seen[key[:keyLen]]; ok {
		return
	}
	sh.seen[key[:keyLen]] = a
	val := " r\n"
	if a == Proven {
		val = " p\n"
	}
	if err := os.MkdirAll(pc.dir, 0o755); err != nil {
		return
	}
	// One small write in append mode: lines of two processes do not mix.
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	_, _ = f.WriteString(key[:keyLen] + val)
	_ = f.Close()
}
