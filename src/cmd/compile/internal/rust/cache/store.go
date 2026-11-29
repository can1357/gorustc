package cache

import (
	"encoding/binary"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
)

// Key identifies a cached value: a 128-bit hash computed by the caller over
// everything the value is a function of (except the dependencies the value
// records and validates itself). Byte 15 is the [Kind]; build keys with
// [MakeKey].
type Key [16]byte

// Kind is the namespace of a key, so that the caches of several compiler
// stages share one store without key collisions and are counted separately
// in [Stats].
type Kind uint8

// The kinds used by the compiler. Kind 0 is reserved for tests.
const (
	// KindInstance: machine code and mono edges of one mono item (§3.5).
	KindInstance Kind = 1
	// KindMIR: optimized MIR of one body (§3.6).
	KindMIR Kind = 2
	// KindTypeckFacts: cross-body type-check facts of one body owner (§3.6).
	KindTypeckFacts Kind = 3
	// KindTypeckResults: full type-check results of one body owner (§3.6).
	KindTypeckResults Kind = 4
	// KindMetadata: crate metadata reused across library compiles (§3.4.2).
	KindMetadata Kind = 5
	// KindProcMacro: output of one pure proc-macro expansion, keyed by the
	// content hash of the macro, its input and options (frontend F3b).
	KindProcMacro Kind = 6
)

// MaxKinds bounds the kind values a key may carry.
const MaxKinds = 16

// DefaultMaxBytes is the size budget of a store opened with [Open].
const DefaultMaxBytes = 2 << 30

// MakeKey builds the key of kind from the first 15 bytes of sum, a
// cryptographic or otherwise uniformly distributed hash (for example a
// SHA-256 digest). It panics if sum is shorter than 15 bytes or kind is
// not below [MaxKinds].
func MakeKey(kind Kind, sum []byte) Key {
	if len(sum) < 15 || kind >= MaxKinds {
		panic("cache.MakeKey: short hash or kind out of range")
	}
	var k Key
	copy(k[:15], sum)
	k[15] = byte(kind)
	return k
}

// Kind returns the namespace of k.
func (k Key) Kind() Kind { return Kind(k[15] & (MaxKinds - 1)) }

// Options configures [OpenWith].
type Options struct {
	// MaxBytes is the size budget of the store. When the bytes appended to
	// the current generation exceed it, Close compacts the store to half the
	// budget, evicting the least recently used entries. 0 means
	// DefaultMaxBytes.
	MaxBytes int64
	// Compaction selects what Close does when compaction is due.
	Compaction CompactionMode
	// Paranoid checksums every hit (verify mode, perf-design §3.8). By
	// default a process checksums an entry of 512 bytes or more only at its
	// first hit.
	Paranoid bool
}

// CompactionMode selects how Close compacts a store that needs it.
type CompactionMode uint8

const (
	// CompactDetached: Close spawns the running executable as a detached
	// helper (see [CompactArg]) that compacts at low priority after this
	// process is gone; Close itself does not wait.
	CompactDetached CompactionMode = iota
	// CompactInline: Close compacts before returning.
	CompactInline
	// CompactNever: Close never compacts; [Store.Compact] still works.
	CompactNever
)

// Error reports a failed file-system operation on the store.
type Error struct {
	Op   string // system call or step, e.g. "mmap"
	Path string
	Err  error
}

func (e *Error) Error() string { return "cache: " + e.Op + " " + e.Path + ": " + e.Err.Error() }

// Unwrap returns the underlying system error.
func (e *Error) Unwrap() error { return e.Err }

// Store is an open cache directory. Its methods are safe for concurrent use
// by many goroutines, and any number of processes may have the same
// directory open, except that Close must not run concurrently with Get or
// Put.
type Store struct {
	dir  string
	opts Options
	gen  atomic.Pointer[gen]

	mu      sync.Mutex // guards w, retired, gens, closed
	w       *writer
	retired []*writer
	gens    []*gen
	closed  bool

	full    atomic.Bool // a put found no free slot: compact on close
	corrupt atomic.Uint64
	kinds   [MaxKinds]kindCounters
}

type kindCounters struct {
	hits, misses, puts, putBytes, dropped atomic.Uint64
}

// writer is this process's append position in one segment file, which it
// holds with an exclusive flock.
type writer struct {
	g   *gen
	num uint64
	fd  int
	end int64
}

// Stats are the counters of one Store (this process) plus the shared
// counters of the current generation.
type Stats struct {
	Kinds      [MaxKinds]KindStats
	Corrupt    uint64 // entries that failed validation (treated as misses)
	Generation uint64 // current generation number
	Entries    uint64 // occupied index slots
	Capacity   uint64 // index slots
	Bytes      uint64 // bytes appended to the current generation by all processes
	Segments   uint64 // segment files of the current generation
}

// KindStats counts the operations of one key kind.
type KindStats struct {
	Hits, Misses, Puts, PutBytes uint64
	Dropped                      uint64 // puts that could not be stored
}

// Open opens the store in dir, creating it if needed, with the default
// options. The cost is O(1): a readlink, an open, an mmap and a flock.
//
// # Errors
//
// Open fails with an [*Error] only when the directory cannot be created,
// locked or mapped. Corrupt or missing index files are not errors: the
// store starts a fresh, empty generation instead.
func Open(dir string) (*Store, error) { return OpenWith(dir, Options{}) }

// OpenWith is [Open] with options.
func OpenWith(dir string, o Options) (*Store, error) {
	if o.MaxBytes <= 0 {
		o.MaxBytes = DefaultMaxBytes
	}
	if !filepath.IsAbs(dir) {
		abs, err := filepath.Abs(dir)
		if err != nil {
			return nil, &Error{Op: "abs", Path: dir, Err: err}
		}
		dir = abs
	}
	g, err := openCurrent(dir)
	if err != nil {
		return nil, err
	}
	s := &Store{dir: dir, opts: o, gens: []*gen{g}}
	s.gen.Store(g)
	return s, nil
}

// Get returns the value stored under k. The slice is a read-only view of
// mapped memory, valid for the life of the process (also after Close); it
// must not be modified. A hit costs one or two cache-line probes of the
// index and a key compare, and allocates nothing; the value is checksummed
// at its first hit in this Store (values under 512 bytes, and every hit
// with Options.Paranoid, at every hit).
// If a compaction replaced the generation, a miss moves the store to the
// current generation and looks again.
func (s *Store) Get(k Key) ([]byte, bool) {
	c := &s.kinds[k[15]&(MaxKinds-1)]
	if g := s.gen.Load(); g != nil {
		v, ok := s.lookup(g, &k)
		if !ok && g.sealed() {
			// A compaction replaced the generation: move to the new one.
			if ng := s.follow(g); ng != g {
				v, ok = s.lookup(ng, &k)
			}
		}
		if ok {
			c.hits.Add(1)
			return v, true
		}
	}
	c.misses.Add(1)
	return nil, false
}

func (s *Store) lookup(g *gen, k *Key) ([]byte, bool) {
	h := binary.LittleEndian.Uint64(k[:8])
	tag := h >> tagShift
	i := h & g.mask
	for range maxProbe {
		w := g.words[i].Load()
		if w == 0 {
			return nil, false
		}
		if w>>tagShift == tag {
			known := !s.opts.Paranoid && g.wasVerified(i, w)
			v, st := g.fetch(w, k, !known)
			if st == fetchOK {
				if !known && !s.opts.Paranoid && len(v) >= verifyOnceMin {
					g.markVerified(i, w)
				}
				if sp := &g.stamps[i]; sp.Load() < g.epoch {
					sp.Store(g.epoch)
				}
				return v, true
			}
			if st == fetchCorrupt {
				s.corrupt.Add(1)
			}
		}
		i = (i + 1) & g.mask
	}
	return nil, false
}

// smallValue bounds the values written with a single pwrite from a pooled
// buffer; larger values are written in place after their header.
const smallValue = 64 << 10

var bufPool = sync.Pool{New: func() any { b := make([]byte, 0, entryHeaderSize+smallValue); return &b }}

// Put stores v under k, replacing any previous value, and makes it visible
// to every process that has the store open. The bytes of v are copied. A
// put that cannot be stored (disk full, index full, value over 1 GiB) is
// dropped and counted in [Stats]; the store stays consistent.
func (s *Store) Put(k Key, v []byte) {
	c := &s.kinds[k[15]&(MaxKinds-1)]
	if !s.put(&k, v) {
		c.dropped.Add(1)
		return
	}
	c.puts.Add(1)
	c.putBytes.Add(uint64(len(v)))
}

func (s *Store) put(k *Key, v []byte) bool {
	n := int64(entryHeaderSize) + int64(len(v))
	if n > segCap-segHeaderSize {
		return false
	}
	g := s.gen.Load()
	if g == nil {
		return false
	}
	if g.sealed() {
		g = s.follow(g)
	}
	w, off := s.reserve(g, n)
	if w == nil {
		return false
	}
	var err error
	if len(v) <= smallValue {
		bp := bufPool.Get().(*[]byte)
		b := (*bp)[:entryHeaderSize]
		binary.LittleEndian.PutUint32(b[4:], uint32(len(v)))
		copy(b[8:], k[:])
		b = append(b, v...)
		binary.LittleEndian.PutUint32(b[0:], entrySum(b[4:entryHeaderSize], v))
		err = writeFull(w.fd, b, off)
		*bp = b
		bufPool.Put(bp)
	} else {
		hdr := make([]byte, entryHeaderSize)
		binary.LittleEndian.PutUint32(hdr[4:], uint32(len(v)))
		copy(hdr[8:], k[:])
		binary.LittleEndian.PutUint32(hdr[0:], entrySum(hdr[4:], v))
		if err = writeFull(w.fd, hdr, off); err == nil {
			err = writeFull(w.fd, v, off+entryHeaderSize)
		}
	}
	if err != nil {
		return false
	}
	return s.publish(g, k, w.num<<offBits|uint64(off))
}

// reserve returns this process's writer in g and the offset of n bytes
// reserved in its segment.
func (s *Store) reserve(g *gen, n int64) (*writer, int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, 0
	}
	w := s.w
	if w == nil || w.g != g || w.end+n > segCap {
		if w != nil {
			s.retired = append(s.retired, w)
			s.w = nil
		}
		if w = acquireWriter(g, n); w == nil {
			return nil, 0
		}
		s.w = w
	}
	off := w.end
	w.end += n
	g.bytesP.Add(uint64(n))
	return w, off
}

// reuseTries is how many of the most recently created segments a new writer
// tries to take over (from processes that have exited) before creating one.
const reuseTries = 8

// acquireWriter takes over an idle segment of g with room for need bytes or
// creates a new one.
func acquireWriter(g *gen, need int64) *writer {
	next := min(g.nextSegP.Load(), maxSegs)
	for n := next - 1; n >= 1 && n+reuseTries >= next; n-- {
		if w := tryReuse(g, n, need); w != nil {
			return w
		}
	}
	for {
		n := g.nextSegP.Add(1) - 1
		if n >= maxSegs {
			return nil
		}
		path := filepath.Join(g.dir, segName(n))
		fd, err := syscall.Open(path, syscall.O_RDWR|syscall.O_CREAT|syscall.O_EXCL|syscall.O_CLOEXEC, 0o644)
		if err == syscall.EEXIST {
			continue
		}
		if err != nil {
			return nil
		}
		var hdr [segHeaderSize]byte
		copy(hdr[:], segMagic)
		binary.LittleEndian.PutUint64(hdr[8:], g.num)
		if flock(fd, syscall.LOCK_EX) != nil || writeFull(fd, hdr[:], 0) != nil {
			syscall.Close(fd)
			return nil
		}
		g.bytesP.Add(segHeaderSize)
		return &writer{g: g, num: n, fd: fd, end: segHeaderSize}
	}
}

func tryReuse(g *gen, n uint64, need int64) *writer {
	fd, err := syscall.Open(filepath.Join(g.dir, segName(n)), syscall.O_RDWR|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil
	}
	var st syscall.Stat_t
	var hdr [segHeaderSize]byte
	if flock(fd, syscall.LOCK_EX|syscall.LOCK_NB) != nil || syscall.Fstat(fd, &st) != nil ||
		st.Size < segHeaderSize || st.Size+need > segCap ||
		!readFull(fd, hdr[:], 0) || !validSegHeader(hdr[:], g.num) {
		syscall.Close(fd)
		return nil
	}
	return &writer{g: g, num: n, fd: fd, end: st.Size}
}

// publish points the slot of k at loc: an empty slot is claimed with a
// compare-and-swap, a slot holding k is replaced with one.
func (s *Store) publish(g *gen, k *Key, loc uint64) bool {
	h := binary.LittleEndian.Uint64(k[:8])
	tag := h >> tagShift
	word := tag<<tagShift | loc
	i := h & g.mask
	for p := 0; p < maxProbe; {
		sl := &g.words[i]
		w := sl.Load()
		if w == 0 {
			if g.countP.Load() >= g.maxCount {
				break
			}
			if sl.CompareAndSwap(0, word) {
				g.countP.Add(1)
				g.stamps[i].Store(g.epoch)
				return true
			}
			continue
		}
		if w>>tagShift == tag {
			if hk, ok := g.headerKey(w); ok && hk == *k {
				if sl.CompareAndSwap(w, word) {
					g.stamps[i].Store(g.epoch)
					return true
				}
				continue
			}
		}
		i = (i + 1) & g.mask
		p++
	}
	s.full.Store(true)
	return false
}

// follow moves the store from the sealed generation g to the current one.
func (s *Store) follow(g *gen) *gen {
	s.mu.Lock()
	defer s.mu.Unlock()
	if cur := s.gen.Load(); cur != g {
		return cur
	}
	name, err := os.Readlink(filepath.Join(s.dir, currentLink))
	if err != nil || name == g.name {
		g.ignoreSeal.Store(true)
		return g
	}
	ng, err := openGen(s.dir, name)
	if err != nil {
		if ng != nil {
			ng.release()
		}
		g.ignoreSeal.Store(true)
		return g
	}
	s.gens = append(s.gens, ng)
	s.gen.Store(ng)
	return ng
}

// Stats returns the counters of this Store and its current generation.
func (s *Store) Stats() Stats {
	var st Stats
	for i := range s.kinds {
		c := &s.kinds[i]
		st.Kinds[i] = KindStats{
			Hits: c.hits.Load(), Misses: c.misses.Load(), Puts: c.puts.Load(),
			PutBytes: c.putBytes.Load(), Dropped: c.dropped.Load(),
		}
	}
	st.Corrupt = s.corrupt.Load()
	if g := s.gen.Load(); g != nil {
		st.Generation = g.num
		st.Entries = g.countP.Load()
		st.Capacity = g.mask + 1
		st.Bytes = g.bytesP.Load()
		st.Segments = g.nextSegP.Load() - 1
	}
	return st
}

// Close releases the store's locks and descriptors. Values returned by Get
// stay valid. If the store is over its budget, its index is filling up or
// it has too many segments, Close arranges a compaction as Options.Compaction
// says: by default it spawns a detached helper and returns at once (the cost
// of a fork and exec, about once per MaxBytes/2 bytes put).
//
// # Errors
//
// Close returns the error of a failed compaction or helper start; the store
// is still closed and consistent.
func (s *Store) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	s.mu.Unlock()
	var err error
	if g := s.gen.Load(); g != nil && s.needsCompaction(g) {
		switch s.opts.Compaction {
		case CompactInline:
			err = s.compact(g)
		case CompactDetached:
			err = s.spawnCompactor(g)
		}
	}
	s.gen.Store(nil)
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, w := range append(s.retired, s.w) {
		if w != nil {
			syscall.Close(w.fd)
		}
	}
	s.w, s.retired = nil, nil
	for _, g := range s.gens {
		g.closeSegs()
		g.release()
	}
	s.gens = nil
	return err
}

// compactSegs is the segment count of a generation that triggers compaction.
const compactSegs = maxSegs / 2

func (s *Store) needsCompaction(g *gen) bool {
	return s.full.Load() || g.bytesP.Load() > uint64(s.opts.MaxBytes) ||
		g.nextSegP.Load() > compactSegs || g.countP.Load()*8 > (g.mask+1)*5
}

// openCurrent opens the generation the "current" link names, or repairs the
// store if there is none or it is corrupt.
func openCurrent(dir string) (*gen, error) {
	link := filepath.Join(dir, currentLink)
	for range 3 {
		name, err := os.Readlink(link)
		if err != nil {
			break
		}
		g, err := openGen(dir, name)
		if err == nil {
			return g, nil
		}
		if g != nil {
			g.release()
		}
		if !errors.Is(err, errSealed) && !errors.Is(err, fs.ErrNotExist) {
			break
		}
	}
	return repair(dir)
}

// repair runs under the directory lock: it opens the current generation if
// another process fixed it meanwhile, else creates a fresh one.
func repair(dir string) (*gen, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, &Error{Op: "mkdir", Path: dir, Err: err}
	}
	lfd, err := lockDir(dir, true)
	if err != nil {
		return nil, err
	}
	defer syscall.Close(lfd)
	if name, err := os.Readlink(filepath.Join(dir, currentLink)); err == nil {
		g, err := openGen(dir, name)
		if err == nil {
			return g, nil
		}
		if g != nil {
			g.release()
		}
		if !errors.Is(err, errCorrupt) && !errors.Is(err, errSealed) && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
	}
	g, err := createGen(dir, maxGenNum(dir)+1, defaultSlotsLog2, 0)
	if err != nil {
		return nil, err
	}
	if err := publishGen(dir, g); err != nil {
		g.release()
		os.RemoveAll(g.dir)
		return nil, err
	}
	g.epoch = uint32(g.epochP.Add(1))
	sweep(dir, g.name)
	return g, nil
}

// lockDir takes the exclusive directory lock that serializes generation
// changes. With block false it fails with EWOULDBLOCK if the lock is held.
func lockDir(dir string, block bool) (int, error) {
	path := filepath.Join(dir, lockFile)
	fd, err := syscall.Open(path, syscall.O_RDWR|syscall.O_CREAT|syscall.O_CLOEXEC, 0o644)
	if err != nil {
		return -1, &Error{Op: "open", Path: path, Err: err}
	}
	how := syscall.LOCK_EX
	if !block {
		how |= syscall.LOCK_NB
	}
	if err := flock(fd, how); err != nil {
		syscall.Close(fd)
		return -1, &Error{Op: "flock", Path: path, Err: err}
	}
	return fd, nil
}

// maxGenNum returns the highest generation number used in dir, including
// temporary directories.
func maxGenNum(dir string) uint64 {
	var top uint64
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		name, _, _ := strings.Cut(e.Name(), ".")
		if n, ok := parseGenName(name); ok && n > top {
			top = n
		}
	}
	return top
}

// publishGen moves the finished generation g from its temporary directory
// to its final name, takes its shared lock and points "current" at it.
// The caller holds the directory lock.
func publishGen(dir string, g *gen) error {
	final := filepath.Join(dir, g.name)
	if err := os.Rename(g.dir, final); err != nil {
		return &Error{Op: "rename", Path: final, Err: err}
	}
	g.dir = final
	if err := flock(g.fd, syscall.LOCK_SH); err != nil {
		return &Error{Op: "flock", Path: final, Err: err}
	}
	tmp := filepath.Join(dir, currentLink+".tmp"+strconv.Itoa(os.Getpid()))
	os.Remove(tmp)
	if err := os.Symlink(g.name, tmp); err != nil {
		return &Error{Op: "symlink", Path: tmp, Err: err}
	}
	if err := os.Rename(tmp, filepath.Join(dir, currentLink)); err != nil {
		os.Remove(tmp)
		return &Error{Op: "rename", Path: tmp, Err: err}
	}
	return nil
}

// sweep deletes the generations other than keep that no process uses and
// the leftovers of interrupted generation changes; a generation still in use
// is sealed so that its writers move on, and deleted by a later sweep. It
// returns the number of generations left besides keep. The caller holds the
// directory lock.
func sweep(dir, keep string) (left int) {
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		name := e.Name()
		path := filepath.Join(dir, name)
		switch {
		case name == keep:
		case strings.HasPrefix(name, currentLink+".tmp"):
			os.Remove(path)
		case strings.HasPrefix(name, "g") && strings.Contains(name, ".tmp"):
			os.RemoveAll(path)
		default:
			if _, ok := parseGenName(name); ok && !retire(path) {
				left++
			}
		}
	}
	return left
}

// retire deletes the generation directory path if no process holds its
// shared lock, else seals it. It reports whether path was deleted.
func retire(path string) bool {
	fd, err := syscall.Open(filepath.Join(path, indexFile), syscall.O_RDWR|syscall.O_CLOEXEC, 0)
	if err != nil {
		return os.RemoveAll(path) == nil
	}
	defer syscall.Close(fd)
	if flock(fd, syscall.LOCK_EX|syscall.LOCK_NB) == nil {
		return os.RemoveAll(path) == nil
	}
	var st syscall.Stat_t
	if syscall.Fstat(fd, &st) == nil && st.Size >= headerSize {
		var one [4]byte
		binary.LittleEndian.PutUint32(one[:], 1)
		writeFull(fd, one[:], hSealed)
	}
	return false
}
