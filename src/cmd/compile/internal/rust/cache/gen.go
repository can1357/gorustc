package cache

import (
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"syscall"
	"unsafe"
)

// File format constants (see the package documentation for the layout).
const (
	indexMagic    = "GRSCIDX1"
	segMagic      = "GRSCSEG1"
	formatVersion = 1

	headerSize = 4096 // index header; slots start here
	slotSize   = 8    // one atomic word per slot
	stampSize  = 4    // one uint32 last-use stamp per slot

	// Index header field offsets. The immutable fields are covered by the
	// header checksum; every mutable counter has its own cache line.
	hMagic     = 0
	hVersion   = 8
	hSlotsLog2 = 12
	hGen       = 16
	hSum       = 24
	hEpoch     = 64
	hNextSeg   = 128
	hCount     = 192
	hBytes     = 256
	hSealed    = 320

	segHeaderSize   = 16 // magic + generation number
	entryHeaderSize = 24 // checksum u32, length u32, key [16]

	offBits  = 30
	segBits  = 10
	tagShift = offBits + segBits
	offMask  = 1<<offBits - 1
	segMask  = 1<<segBits - 1

	segCap  = 1 << offBits // maximum segment file size
	maxSegs = 1 << segBits // segment numbers 1..maxSegs-1 per generation

	minSlotsLog2     = 16
	defaultSlotsLog2 = 18
	maxSlotsLog2     = 30
	maxProbe         = 256

	minSegMap = 1 << 16 // smallest read mapping of a segment

	currentLink = "current"
	lockFile    = "lock"
	indexFile   = "index"
)

// errCorrupt marks an index file that failed validation; the store replaces
// its generation with a fresh one.
var errCorrupt = errors.New("corrupt index")

// errSealed marks a generation that a compaction has replaced.
var errSealed = errors.New("generation sealed")

// gen is one generation: a directory holding an index file and the segment
// files its slots point into, as mapped by this process.
type gen struct {
	num  uint64
	name string // directory name, "g%08d"
	dir  string // absolute directory path
	fd   int    // index file; holds a shared flock while the process uses the generation
	data []byte // index mapping (read-write, shared)

	words  []atomic.Uint64
	stamps []atomic.Uint32
	mask   uint64

	epoch    uint32 // this process's last-use stamp in this generation
	maxCount uint64 // claims of empty slots stop here (75 % load)

	epochP, nextSegP, countP, bytesP *atomic.Uint64
	sealedP                          *atomic.Uint32
	ignoreSeal                       atomic.Bool

	mapMu sync.Mutex // serializes segment opening and remapping
	segs  [maxSegs]atomic.Pointer[segMap]

	// verified records, per slot, the slot word whose entry this process has
	// checksummed (values of at least verifyOnceMin bytes only). Entries are
	// immutable, so a later hit through the same word skips the checksum; a
	// replaced or damaged word differs and is checked again. Allocated lazily
	// in chunks of verChunk.
	verified atomic.Pointer[[]atomic.Pointer[verChunk]]
}

// segMap is a read-only mapping of one segment file. A mapping is never
// unmapped: values returned by Get point into it for the life of the
// process. Growing a segment beyond the mapping installs a larger mapping
// and keeps the old one.
type segMap struct {
	data []byte       // mapping, may extend past the end of the file
	size atomic.Int64 // file size last observed; always ≤ len(data)
	fd   int          // read-only descriptor, shared by all mappings of the segment
}

// deadSeg stands for a segment that cannot be opened; lookups through it
// miss without retrying the open.
var deadSeg = &segMap{fd: -1}

func genName(num uint64) string { return fmt.Sprintf("g%08d", num) }

func segName(num uint64) string { return fmt.Sprintf("s%04d", num) }

// parseGenName returns the generation number of a directory name "g%08d".
func parseGenName(name string) (uint64, bool) {
	if len(name) != 9 || name[0] != 'g' {
		return 0, false
	}
	n, err := strconv.ParseUint(name[1:], 10, 64)
	return n, err == nil && n > 0
}

func indexSize(log2 uint32) int64 {
	n := int64(1) << log2
	return headerSize + n*slotSize + n*stampSize
}

// u64 returns the atomic word at offset off of b (8-byte aligned).
func u64(b []byte, off int) *atomic.Uint64 {
	return (*atomic.Uint64)(unsafe.Pointer(&b[off]))
}

func u32(b []byte, off int) *atomic.Uint32 {
	return (*atomic.Uint32)(unsafe.Pointer(&b[off]))
}

// attach validates the mapped index data and fills the accessors of g.
func (g *gen) attach(data []byte) error {
	if len(data) < headerSize || string(data[hMagic:hMagic+8]) != indexMagic ||
		binary.LittleEndian.Uint32(data[hVersion:]) != formatVersion ||
		binary.LittleEndian.Uint64(data[hSum:]) != headerSum(data) {
		return errCorrupt
	}
	log2 := binary.LittleEndian.Uint32(data[hSlotsLog2:])
	if log2 < minSlotsLog2 || log2 > maxSlotsLog2 || int64(len(data)) != indexSize(log2) ||
		binary.LittleEndian.Uint64(data[hGen:]) != g.num {
		return errCorrupt
	}
	n := 1 << log2
	g.data = data
	g.mask = uint64(n - 1)
	g.maxCount = uint64(n) / 4 * 3
	g.words = unsafe.Slice((*atomic.Uint64)(unsafe.Pointer(&data[headerSize])), n)
	g.stamps = unsafe.Slice((*atomic.Uint32)(unsafe.Pointer(&data[headerSize+n*slotSize])), n)
	g.epochP = u64(data, hEpoch)
	g.nextSegP = u64(data, hNextSeg)
	g.countP = u64(data, hCount)
	g.bytesP = u64(data, hBytes)
	g.sealedP = u32(data, hSealed)
	return nil
}

// openGen maps generation name of the store at dir and takes the shared
// lock that keeps it from being deleted. It fails with errSealed if a
// compaction replaced the generation before the lock was taken.
func openGen(dir, name string) (*gen, error) {
	num, ok := parseGenName(name)
	if !ok {
		return nil, errCorrupt
	}
	g := &gen{num: num, name: name, dir: filepath.Join(dir, name), fd: -1}
	path := filepath.Join(g.dir, indexFile)
	fd, err := syscall.Open(path, syscall.O_RDWR|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, &Error{Op: "open", Path: path, Err: err}
	}
	var st syscall.Stat_t
	if err := syscall.Fstat(fd, &st); err != nil {
		syscall.Close(fd)
		return nil, &Error{Op: "stat", Path: path, Err: err}
	}
	if st.Size < headerSize || st.Size > indexSize(maxSlotsLog2) {
		syscall.Close(fd)
		return nil, errCorrupt
	}
	data, err := syscall.Mmap(fd, 0, int(st.Size), syscall.PROT_READ|syscall.PROT_WRITE, syscall.MAP_SHARED)
	if err != nil {
		syscall.Close(fd)
		return nil, &Error{Op: "mmap", Path: path, Err: err}
	}
	if err := g.attach(data); err != nil {
		syscall.Munmap(data)
		syscall.Close(fd)
		return nil, err
	}
	if err := flock(fd, syscall.LOCK_SH|syscall.LOCK_NB); err != nil {
		syscall.Munmap(data)
		syscall.Close(fd)
		if err == syscall.EWOULDBLOCK {
			// A sweep holds the generation exclusively to delete it.
			return nil, errSealed
		}
		return nil, &Error{Op: "flock", Path: path, Err: err}
	}
	g.fd = fd
	if g.sealedP.Load() != 0 {
		return g, errSealed
	}
	g.epoch = uint32(g.epochP.Add(1))
	return g, nil
}

// release drops the shared lock and unmaps the index. Segment mappings stay.
func (g *gen) release() {
	if g.fd >= 0 {
		syscall.Close(g.fd)
		g.fd = -1
	}
	if g.data != nil {
		syscall.Munmap(g.data)
		g.data, g.words, g.stamps = nil, nil, nil
	}
}

func (g *gen) sealed() bool {
	return g.sealedP.Load() != 0 && !g.ignoreSeal.Load()
}

// Results of reading one entry.
const (
	fetchOK      = iota
	fetchOther   // a valid header with another key
	fetchCorrupt // out of bounds, unreadable or checksum mismatch
)

// fetch reads the entry that slot word w points to and returns its value if
// it is the entry of key k. With sum false the checksum is not
// verified (bounds and key still are).
func (g *gen) fetch(w uint64, k *Key, sum bool) ([]byte, int) {
	seg := (w >> offBits) & segMask
	off := int64(w & offMask)
	if seg == 0 || off < segHeaderSize {
		return nil, fetchCorrupt
	}
	m := g.segs[seg].Load()
	if m == nil {
		m = g.openSeg(seg)
	}
	hdrEnd := off + entryHeaderSize
	if hdrEnd > m.size.Load() {
		if m = g.refresh(seg, hdrEnd); m == nil {
			return nil, fetchCorrupt
		}
	}
	d := m.data
	if Key(d[off+8:hdrEnd]) != *k {
		return nil, fetchOther
	}
	end := hdrEnd + int64(binary.LittleEndian.Uint32(d[off+4:]))
	if end > m.size.Load() {
		if m = g.refresh(seg, end); m == nil {
			return nil, fetchCorrupt
		}
		d = m.data
	}
	if sum && entrySum(d[off+4:hdrEnd], d[hdrEnd:end]) != binary.LittleEndian.Uint32(d[off:]) {
		return nil, fetchCorrupt
	}
	return d[hdrEnd:end:end], fetchOK
}

// headerKey returns the key stored in the entry w points to.
func (g *gen) headerKey(w uint64) (Key, bool) {
	seg := (w >> offBits) & segMask
	off := int64(w & offMask)
	if seg == 0 || off < segHeaderSize {
		return Key{}, false
	}
	m := g.segs[seg].Load()
	if m == nil {
		m = g.openSeg(seg)
	}
	end := off + entryHeaderSize
	if end > m.size.Load() {
		if m = g.refresh(seg, end); m == nil {
			return Key{}, false
		}
	}
	return Key(m.data[off+8 : end]), true
}

// openSeg maps segment seg for reading, or installs deadSeg.
func (g *gen) openSeg(seg uint64) *segMap {
	g.mapMu.Lock()
	defer g.mapMu.Unlock()
	if m := g.segs[seg].Load(); m != nil {
		return m
	}
	m := g.mapNew(seg)
	g.segs[seg].Store(m)
	return m
}

func (g *gen) mapNew(seg uint64) *segMap {
	fd, err := syscall.Open(filepath.Join(g.dir, segName(seg)), syscall.O_RDONLY|syscall.O_CLOEXEC, 0)
	if err != nil {
		return deadSeg
	}
	var st syscall.Stat_t
	var hdr [segHeaderSize]byte
	if syscall.Fstat(fd, &st) != nil || st.Size < segHeaderSize || st.Size > segCap ||
		!readFull(fd, hdr[:], 0) || !validSegHeader(hdr[:], g.num) {
		syscall.Close(fd)
		return deadSeg
	}
	m, err := mapSeg(fd, st.Size)
	if err != nil {
		syscall.Close(fd)
		return deadSeg
	}
	return m
}

// mapSeg maps fd with room for growth: the mapping length is the smallest
// power of two ≥ size (at least minSegMap, at most segCap).
func mapSeg(fd int, size int64) (*segMap, error) {
	n := int64(minSegMap)
	for n < size && n < segCap {
		n <<= 1
	}
	data, err := syscall.Mmap(fd, 0, int(n), syscall.PROT_READ, syscall.MAP_SHARED)
	if err != nil {
		return nil, err
	}
	m := &segMap{data: data, fd: fd}
	m.size.Store(size)
	return m, nil
}

// refresh re-reads the size of segment seg after another writer appended to
// it and returns a mapping covering need bytes, or nil if the file is
// shorter than need.
func (g *gen) refresh(seg uint64, need int64) *segMap {
	g.mapMu.Lock()
	defer g.mapMu.Unlock()
	m := g.segs[seg].Load()
	if m == nil || m.fd < 0 {
		return nil
	}
	if need <= m.size.Load() {
		return m
	}
	var st syscall.Stat_t
	if syscall.Fstat(m.fd, &st) != nil || need > st.Size || st.Size > segCap {
		return nil
	}
	if st.Size <= int64(len(m.data)) {
		m.size.Store(st.Size)
		return m
	}
	nm, err := mapSeg(m.fd, st.Size)
	if err != nil {
		return nil
	}
	g.segs[seg].Store(nm)
	return nm
}

// closeSegs closes the descriptors of the segments g mapped. The mappings stay.
func (g *gen) closeSegs() {
	g.mapMu.Lock()
	defer g.mapMu.Unlock()
	for i := range g.segs {
		if m := g.segs[i].Load(); m != nil && m.fd >= 0 {
			syscall.Close(m.fd)
			g.segs[i].Store(deadSeg)
		}
	}
}

func validSegHeader(hdr []byte, gen uint64) bool {
	return string(hdr[:8]) == segMagic && binary.LittleEndian.Uint64(hdr[8:]) == gen
}

func readFull(fd int, b []byte, off int64) bool {
	for len(b) > 0 {
		n, err := syscall.Pread(fd, b, off)
		if err == syscall.EINTR {
			continue
		}
		if err != nil || n <= 0 {
			return false
		}
		b, off = b[n:], off+int64(n)
	}
	return true
}

func writeFull(fd int, b []byte, off int64) error {
	for len(b) > 0 {
		n, err := syscall.Pwrite(fd, b, off)
		if err == syscall.EINTR {
			continue
		}
		if err != nil {
			return err
		}
		if n <= 0 {
			return syscall.EIO
		}
		b, off = b[n:], off+int64(n)
	}
	return nil
}

func flock(fd, how int) error {
	for {
		err := syscall.Flock(fd, how)
		if err != syscall.EINTR {
			return err
		}
	}
}

// createGen creates generation num with 2^log2 slots in a temporary
// directory under dir and returns it mapped (not yet locked or published).
func createGen(dir string, num uint64, log2 uint32, epoch uint64) (*gen, error) {
	tmp := filepath.Join(dir, fmt.Sprintf("%s.tmp%d", genName(num), os.Getpid()))
	os.RemoveAll(tmp)
	if err := os.Mkdir(tmp, 0o755); err != nil {
		return nil, &Error{Op: "mkdir", Path: tmp, Err: err}
	}
	path := filepath.Join(tmp, indexFile)
	fd, err := syscall.Open(path, syscall.O_RDWR|syscall.O_CREAT|syscall.O_EXCL|syscall.O_CLOEXEC, 0o644)
	if err != nil {
		return nil, &Error{Op: "create", Path: path, Err: err}
	}
	size := indexSize(log2)
	if err := allocate(fd, size); err != nil {
		syscall.Close(fd)
		return nil, &Error{Op: "allocate", Path: path, Err: err}
	}
	data, err := syscall.Mmap(fd, 0, int(size), syscall.PROT_READ|syscall.PROT_WRITE, syscall.MAP_SHARED)
	if err != nil {
		syscall.Close(fd)
		return nil, &Error{Op: "mmap", Path: path, Err: err}
	}
	copy(data[hMagic:], indexMagic)
	binary.LittleEndian.PutUint32(data[hVersion:], formatVersion)
	binary.LittleEndian.PutUint32(data[hSlotsLog2:], log2)
	binary.LittleEndian.PutUint64(data[hGen:], num)
	binary.LittleEndian.PutUint64(data[hSum:], headerSum(data))
	binary.LittleEndian.PutUint64(data[hEpoch:], epoch)
	binary.LittleEndian.PutUint64(data[hNextSeg:], 1)
	g := &gen{num: num, name: genName(num), dir: tmp, fd: fd}
	if err := g.attach(data); err != nil {
		panic("cache: freshly written index does not validate")
	}
	g.epoch = uint32(epoch)
	return g, nil
}

// entrySum is the checksum of an entry: CRC-32 (IEEE, hardware-accelerated)
// of its length and key fields (the 20 header bytes after the checksum word)
// followed by its value.
func entrySum(lenAndKey, value []byte) uint32 {
	return crc32.Update(crc32.ChecksumIEEE(lenAndKey), crc32.IEEETable, value)
}

func headerSum(hdr []byte) uint64 { return uint64(crc32.ChecksumIEEE(hdr[:hSum])) }

// verifyOnceMin is the value size from which a process checksums an entry
// only at its first hit; smaller values are checksummed at every hit, which
// costs less than consulting the verified table.
const verifyOnceMin = 512

const verChunkLog2 = 9

// verChunk holds the verified slot words of 512 consecutive slots.
type verChunk [1 << verChunkLog2]atomic.Uint64

// wasVerified reports whether this process checksummed the entry of slot
// word w in slot i.
func (g *gen) wasVerified(i, w uint64) bool {
	t := g.verified.Load()
	if t == nil {
		return false
	}
	c := (*t)[i>>verChunkLog2].Load()
	return c != nil && c[i&(1<<verChunkLog2-1)].Load() == w
}

// markVerified records that the entry of slot word w in slot i passed its
// checksum.
func (g *gen) markVerified(i, w uint64) {
	t := g.verified.Load()
	if t == nil {
		g.mapMu.Lock()
		if t = g.verified.Load(); t == nil {
			tab := make([]atomic.Pointer[verChunk], g.mask>>verChunkLog2+1)
			t = &tab
			g.verified.Store(t)
		}
		g.mapMu.Unlock()
	}
	p := &(*t)[i>>verChunkLog2]
	c := p.Load()
	if c == nil {
		c = new(verChunk)
		if !p.CompareAndSwap(nil, c) {
			c = p.Load()
		}
	}
	c[i&(1<<verChunkLog2-1)].Store(w)
}
