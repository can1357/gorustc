package incr

import (
	"errors"
	"hash/crc32"
	"io/fs"
	"os"
	"slices"
	"strconv"
	"unsafe"

	"cmd/compile/internal/rust/codec"
)

const (
	slotMagic     = "GRSSTAT1"
	formatVersion = 1
	slotSize      = 128
	slotOffCRC    = 124
	baseOffset    = 4096
	segHeader     = 16
	segMagic      = 0x4745534a // "JSEG"
)

// minCompact is the journal size below which a commit always appends
// (a variable for tests).
var minCompact uint64 = 64 << 10

var slotOffsets = [2]int64{0, 512}

var castagnoli = crc32.MakeTable(crc32.Castagnoli)

func crc(b []byte) uint32 { return crc32.Checksum(b, castagnoli) }

// slot is a decoded superblock slot.
type slot struct {
	seq        uint64
	key        Key
	baseOff    uint64
	baseLen    uint64
	journalEnd uint64
	baseCRC    uint32
	nseg       uint32
}

func (sl *slot) encode() []byte {
	b := make([]byte, slotSize)
	copy(b, slotMagic)
	le.PutUint32(b[8:], formatVersion)
	le.PutUint64(b[16:], sl.seq)
	copy(b[24:], sl.key.BuildID[:])
	copy(b[56:], sl.key.Options[:])
	le.PutUint64(b[88:], sl.baseOff)
	le.PutUint64(b[96:], sl.baseLen)
	le.PutUint64(b[104:], sl.journalEnd)
	le.PutUint32(b[112:], sl.baseCRC)
	le.PutUint32(b[116:], sl.nseg)
	le.PutUint32(b[slotOffCRC:], crc(b[:slotOffCRC]))
	return b
}

// decodeSlot returns the slot at b, or false if it is not a valid slot.
func decodeSlot(b []byte) (slot, bool) {
	var sl slot
	if len(b) < slotSize || string(b[:8]) != slotMagic || le.Uint32(b[slotOffCRC:]) != crc(b[:slotOffCRC]) {
		return sl, false
	}
	if le.Uint32(b[8:]) != formatVersion {
		return sl, false
	}
	sl.seq = le.Uint64(b[16:])
	copy(sl.key.BuildID[:], b[24:])
	copy(sl.key.Options[:], b[56:])
	sl.baseOff, sl.baseLen, sl.journalEnd = le.Uint64(b[88:]), le.Uint64(b[96:]), le.Uint64(b[104:])
	sl.baseCRC, sl.nseg = le.Uint32(b[112:]), le.Uint32(b[116:])
	return sl, true
}

func align8(n uint64) uint64 { return (n + 7) &^ 7 }

func (sl *slot) journalStart() uint64 { return align8(sl.baseOff + sl.baseLen) }

func littleEndian() bool {
	x := uint16(1)
	return *(*byte)(unsafe.Pointer(&x)) == 1
}

// Open opens the state at path for an artifact compiled under key and
// takes its lock. Opening maps the file, checks the slots and the base
// checksum and replays the journal: O(size of the journal) plus one
// checksum pass over the base.
//
// # Errors
//
// [*Error] with reason Missing (no file), Busy (locked by another
// process), Mismatch (other compiler build or options, or a big-endian
// host), Corrupt (no consistent state) or IO. Every error means: build
// from scratch (and, except for Busy, record with [Create]).
func Open(path string, key Key) (*State, error) {
	if !littleEndian() {
		return nil, &Error{Path: path, Reason: Mismatch, Detail: "big-endian host"}
	}
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, &Error{Path: path, Reason: Missing}
		}
		return nil, &Error{Path: path, Reason: IO, Err: err}
	}
	if err := lockFile(f); err != nil {
		f.Close()
		return nil, &Error{Path: path, Reason: Busy, Err: err}
	}
	fi, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, &Error{Path: path, Reason: IO, Err: err}
	}
	data, err := mapFile(f, fi.Size())
	if err != nil {
		f.Close()
		return nil, &Error{Path: path, Reason: IO, Err: err}
	}
	s, rerr := load(path, key, data)
	if rerr != nil {
		unmapFile(data)
		f.Close()
		return nil, rerr
	}
	s.f = f
	return s, nil
}

// load reads the newest consistent state of data.
func load(path string, key Key, data []byte) (*State, *Error) {
	var cands []int
	var slots [2]slot
	for i, off := range slotOffsets {
		if int64(len(data)) >= off+slotSize {
			if sl, ok := decodeSlot(data[off:]); ok {
				slots[i] = sl
				cands = append(cands, i)
			}
		}
	}
	slices.SortFunc(cands, func(a, b int) int { return cmpU64(slots[b].seq, slots[a].seq) })
	detail := "no valid superblock"
	for _, i := range cands {
		sl := slots[i]
		if sl.key != key {
			// The newest consistent state was written by another
			// compiler or with other options: never use an older one.
			return nil, &Error{Path: path, Reason: Mismatch}
		}
		s, why := loadSlot(path, data, sl)
		if s != nil {
			s.slotIdx = i
			return s, nil
		}
		detail = why
	}
	return nil, &Error{Path: path, Reason: Corrupt, Detail: detail}
}

func loadSlot(path string, data []byte, sl slot) (s *State, why string) {
	n := uint64(len(data))
	if sl.baseOff < baseOffset || sl.baseOff%8 != 0 || sl.baseOff > n || sl.baseLen > n-sl.baseOff ||
		sl.journalEnd > n || sl.journalEnd < sl.journalStart() {
		return nil, "superblock out of bounds"
	}
	b := data[sl.baseOff : sl.baseOff+sl.baseLen]
	if crc(b) != sl.baseCRC {
		return nil, "base checksum"
	}
	defer func() {
		if r := recover(); r != nil {
			switch r := r.(type) {
			case corruptPanic:
				s, why = nil, r.msg
			case *codec.Error:
				s, why = nil, r.Error()
			default:
				panic(r)
			}
		}
	}()
	s = newState(path, sl.key)
	s.data, s.cur = data, sl
	s.b = parseBase(b)
	s.rootCrate = s.b.rootCrate
	s.nItems, s.nDeps = s.b.nItems, s.b.nDeps
	off := sl.journalStart()
	for k := uint32(1); k <= sl.nseg; k++ {
		if off+segHeader > sl.journalEnd {
			corruptf("journal truncated")
		}
		h := data[off:]
		plen := uint64(le.Uint32(h[4:]))
		if le.Uint32(h) != segMagic || le.Uint32(h[8:]) != k || off+segHeader+plen > sl.journalEnd {
			corruptf("bad journal segment %d", k)
		}
		p := data[off+segHeader : off+segHeader+plen]
		if crc(p) != le.Uint32(h[12:]) {
			corruptf("journal segment %d checksum", k)
		}
		s.replay(p)
		off = align8(off + segHeader + plen)
	}
	if off != sl.journalEnd {
		corruptf("journal length")
	}
	// Replay ran the logging mutators: their operands are not this
	// session's operations.
	s.log.Reset()
	if len(s.Pending()) > 0 {
		corruptf("journal leaves live items uncomputed")
	}
	s.stale = map[ItemID]struct{}{}
	for id, it := range s.items {
		if it.stale {
			s.stale[id] = struct{}{}
		}
	}
	s.died = map[ItemID]struct{}{}
	return s, ""
}

// replay applies one journal segment.
func (s *State) replay(p []byte) {
	s.replaying = true
	defer func() { s.replaying = false }()
	r := codec.NewReader(p)
	id := func() ItemID {
		x := ItemID(r.U32())
		if uint32(x) >= s.nItems {
			corruptf("item %d out of range", x)
		}
		return x
	}
	for !r.Done() {
		switch op := r.Byte(); op {
		case opSetRootCrate:
			s.SetRootCrate(r.U64())
		case opSetCrate:
			sid := r.U64()
			content := [32]byte(r.Raw(32))
			owners := make([]OwnerFP, r.Int())
			for i := range owners {
				owners[i] = getOwner(r)
			}
			if !slices.IsSortedFunc(owners, func(a, b OwnerFP) int { return cmpU64(a.DPH, b.DPH) }) {
				corruptf("owner table not sorted")
			}
			s.SetCrate(sid, content, owners)
		case opSetContent:
			sid := r.U64()
			s.SetCrateContent(sid, [32]byte(r.Raw(32)))
		case opDelCrate:
			s.DeleteCrate(r.U64())
		case opSetOwner:
			sid := r.U64()
			s.SetOwner(sid, getOwner(r))
		case opDelOwner:
			sid := r.U64()
			s.DeleteOwner(sid, r.U64())
		case opAddItem:
			k := ItemKey(r.Raw(16))
			kind := ItemKind(r.Byte())
			sym := r.String()
			pay := r.Blob()
			if _, ok := s.Lookup(k); ok {
				corruptf("duplicate item key")
			}
			s.AddItem(k, kind, sym, pay)
		case opSetItem:
			x := id()
			var d ItemData
			d.Size, d.Unit = r.U32(), r.U32()
			d.Uses = make([]ItemID, r.Int())
			for i := range d.Uses {
				d.Uses[i] = id()
			}
			d.Foreign = make([]Foreign, r.Int())
			for i := range d.Foreign {
				d.Foreign[i] = Foreign{Symbol: r.String(), Flags: r.Byte()}
			}
			d.Deps = getDeps(r)
			s.SetItem(x, d)
		case opAddDeps:
			x := id()
			s.AddDeps(x, getDeps(r))
		case opSetUnit:
			x := id()
			s.SetUnit(x, r.U32())
		case opInvalidate:
			n := r.Int()
			for range n {
				s.markStale(id())
			}
		case opSetRoots:
			roots := make([]ItemID, r.Int())
			for i := range roots {
				roots[i] = id()
			}
			s.SetRoots(roots)
		case opSweep:
			s.Sweep()
		default:
			corruptf("unknown journal operation %d", op)
		}
	}
}

func getDeps(r *codec.Reader) []Dep {
	ds := make([]Dep, r.Int())
	for i := range ds {
		ds[i] = Dep{DepKey{Kind: r.U32(), Sub: r.U32(), Crate: r.U64(), Crate2: r.U64(), Key: r.U64()}, Fingerprint{r.U64(), r.U64()}}
	}
	return ds
}

// Create returns an empty state for path, to be filled by a full build
// and written by Commit (replacing whatever the file held). It takes the
// file's lock.
//
// # Errors
//
// [*Error] with reason Busy or IO.
func Create(path string, key Key) (*State, error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o644)
	if err != nil {
		return nil, &Error{Path: path, Reason: IO, Err: err}
	}
	if err := lockFile(f); err != nil {
		f.Close()
		return nil, &Error{Path: path, Reason: Busy, Err: err}
	}
	s := newState(path, key)
	s.f = f
	return s, nil
}

// Close releases the state without writing anything.
func (s *State) Close() error {
	if s.done {
		return nil
	}
	s.done = true
	unmapFile(s.data)
	s.data = nil
	if s.f != nil {
		return s.f.Close()
	}
	return nil
}

// Commit writes the session's changes and releases the state: it appends
// one journal segment (O(changes)), or, when the journal has grown past
// an eighth of the base (or no base exists yet), writes a compacted file
// (O(graph): unreachable items are dropped and ids renumbered) and renames
// it over the old one.
//
// # Errors
//
// [*Error] with reason Inconsistent (nothing is written: the caller
// rebuilds from scratch) or IO.
func (s *State) Commit() error {
	if s.done {
		panic("incr: Commit after Commit or Close")
	}
	defer s.Close()
	if s.err != nil {
		return s.err
	}
	if p := s.Pending(); len(p) > 0 {
		return &Error{Path: s.path, Reason: Inconsistent,
			Detail: strconv.Itoa(len(p)) + " live items were not computed, e.g. " + strconv.Quote(s.Symbol(p[0]))}
	}
	payload := s.log.Bytes()
	if s.cur.seq != 0 && len(payload) == 0 {
		return nil
	}
	jlen := s.cur.journalEnd - s.cur.journalStart()
	if s.cur.seq == 0 || jlen+uint64(len(payload)) > max(minCompact, s.cur.baseLen/8) {
		return s.compact()
	}
	return s.appendSegment(payload)
}

// appendSegment writes payload as the next journal segment and then the
// other slot.
func (s *State) appendSegment(payload []byte) error {
	seg := make([]byte, segHeader+len(payload), align8(uint64(segHeader+len(payload))))
	le.PutUint32(seg, segMagic)
	le.PutUint32(seg[4:], uint32(len(payload)))
	le.PutUint32(seg[8:], s.cur.nseg+1)
	le.PutUint32(seg[12:], crc(payload))
	copy(seg[segHeader:], payload)
	seg = seg[:cap(seg)]
	next := s.cur
	next.seq++
	next.nseg++
	next.journalEnd = s.cur.journalEnd + uint64(len(seg))
	return s.writeCommit([]pwrite{
		{int64(s.cur.journalEnd), seg},
		{slotOffsets[1-s.slotIdx], next.encode()},
	})
}

// pwrite is one write of a commit, in order.
type pwrite struct {
	off  int64
	data []byte
}

// commitHook, when set by tests, receives a commit's writes instead of
// the file (crash injection).
var commitHook func(path string, ws []pwrite) error

func (s *State) writeCommit(ws []pwrite) error {
	if commitHook != nil {
		return commitHook(s.path, ws)
	}
	for _, w := range ws {
		if _, err := s.f.WriteAt(w.data, w.off); err != nil {
			return &Error{Path: s.path, Reason: IO, Err: err}
		}
	}
	return nil
}

// compact writes the whole current state as a new base with an empty
// journal into a temporary file and renames it over the state.
func (s *State) compact() error {
	img := s.encodeFile()
	tmp := s.path + ".tmp" + strconv.Itoa(os.Getpid())
	if commitHook != nil {
		return commitHook(s.path, []pwrite{{-1, img}})
	}
	if err := os.WriteFile(tmp, img, 0o644); err != nil {
		os.Remove(tmp)
		return &Error{Path: s.path, Reason: IO, Err: err}
	}
	if err := os.Rename(tmp, s.path); err != nil {
		os.Remove(tmp)
		return &Error{Path: s.path, Reason: IO, Err: err}
	}
	return nil
}
