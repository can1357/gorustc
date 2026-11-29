package incr

import (
	"os"
	"slices"
	"unsafe"

	"cmd/compile/internal/rust/codec"
)

// State is the open incremental state of one artifact: a mapped snapshot
// plus an in-memory overlay holding the replayed journal and this
// session's changes. A State is used by one goroutine; it holds the
// file's lock until [State.Commit] or [State.Close].
type State struct {
	path    string
	key     Key
	f       *os.File
	data    []byte // mapping of the whole file (nil when none)
	cur     slot   // the slot the state was read from (seq 0: new state)
	slotIdx int
	b       base

	rootCrate uint64

	// Overlay over the base.
	items    map[ItemID]*item // touched items (base) and every new item
	nItems   uint32
	keys     map[ItemKey]ItemID // keys of items added after the base
	deps     map[DepKey]*dep    // touched dependencies
	depByID  map[uint32]*dep
	nDeps    uint32
	crates   map[uint64]*crateOv
	roots    []ItemID // current root set when rootsSet
	rootsSet bool

	// Session.
	log       codec.Writer // operations since Open, in order
	replaying bool
	stale     map[ItemID]struct{} // items whose data must be computed
	died      map[ItemID]struct{} // live → dead this session (and still dead)
	err       *Error              // first inconsistency
	done      bool
}

// item is the overlay form of an item record. Slices may alias the base
// mapping; they are replaced, never modified in place.
type item struct {
	key     ItemKey
	kind    ItemKind
	size    uint32
	unit    uint32
	refs    uint32
	sym     string
	payload string // caller's encoding of the item (immutable per key)
	uses    []ItemID
	foreign []Foreign
	deps    []uint32 // dep ids
	stale   bool     // data invalid: must be recomputed before it is live at commit
}

// dep is the overlay form of an index entry: its fingerprint and the
// changes to the base posting list (both sorted).
type dep struct {
	key           DepKey
	id            uint32
	fp            Fingerprint
	adds, removes []ItemID
}

// crateOv is the overlay of one crate's record.
type crateOv struct {
	content [32]byte
	deleted bool
	// owners replaces the base owner table when replaced is set; edits
	// apply on top (DPH → entry, deleted entries have del set).
	replaced bool
	owners   []OwnerFP
	edits    map[uint64]ownerEdit
}

type ownerEdit struct {
	o   OwnerFP
	del bool
}

func newState(path string, key Key) *State {
	return &State{
		path: path, key: key,
		items:   map[ItemID]*item{},
		keys:    map[ItemKey]ItemID{},
		deps:    map[DepKey]*dep{},
		depByID: map[uint32]*dep{},
		crates:  map[uint64]*crateOv{},
		stale:   map[ItemID]struct{}{},
		died:    map[ItemID]struct{}{},
	}
}

// ---- items: lookups (allocation-free) ----

// Lookup returns the item with key k.
func (s *State) Lookup(k ItemKey) (ItemID, bool) {
	if id, ok := s.keys[k]; ok {
		return id, true
	}
	return s.b.findItem(&k)
}

// NumItems returns the number of item ids in use (live, dead and stale).
func (s *State) NumItems() int { return int(s.nItems) }

func (s *State) checkID(id ItemID) {
	if uint32(id) >= s.nItems {
		panic("incr: item id out of range")
	}
}

// Key returns the key of item id.
func (s *State) Key(id ItemID) ItemKey {
	if it := s.items[id]; it != nil {
		return it.key
	}
	s.checkID(id)
	return ItemKey(s.b.item(id)[:16])
}

// Kind returns the kind of item id.
func (s *State) Kind(id ItemID) ItemKind {
	if it := s.items[id]; it != nil {
		return it.kind
	}
	s.checkID(id)
	return ItemKind(s.b.item(id)[itemOffKind])
}

// Symbol returns the symbol of item id (valid until the state is closed).
func (s *State) Symbol(id ItemID) string {
	if it := s.items[id]; it != nil {
		return it.sym
	}
	s.checkID(id)
	r := s.b.item(id)
	return s.b.string(le.Uint32(r[itemOffSym:]), le.Uint32(r[itemOffSym+4:]))
}

// Payload returns the opaque payload of item id given to AddItem (valid
// until the state is closed; do not modify).
func (s *State) Payload(id ItemID) []byte {
	var p string
	if it := s.items[id]; it != nil {
		p = it.payload
	} else {
		s.checkID(id)
		r := s.b.item(id)
		p = s.b.string(le.Uint32(r[itemOffPay:]), le.Uint32(r[itemOffPay+4:]))
	}
	return unsafe.Slice(unsafe.StringData(p), len(p))
}

// Size returns the size estimate of item id.
func (s *State) Size(id ItemID) uint32 {
	if it := s.items[id]; it != nil {
		return it.size
	}
	s.checkID(id)
	return le.Uint32(s.b.item(id)[itemOffSize:])
}

// Unit returns the link unit of item id.
func (s *State) Unit(id ItemID) uint32 {
	if it := s.items[id]; it != nil {
		return it.unit
	}
	s.checkID(id)
	return le.Uint32(s.b.item(id)[itemOffUnit:])
}

// Refs returns the number of edges into item id from live items.
func (s *State) Refs(id ItemID) uint32 {
	if it := s.items[id]; it != nil {
		return it.refs
	}
	s.checkID(id)
	return le.Uint32(s.b.item(id)[itemOffRefs:])
}

// Uses returns the edges of item id (shared; do not modify).
func (s *State) Uses(id ItemID) []ItemID {
	if it := s.items[id]; it != nil {
		return it.uses
	}
	s.checkID(id)
	return s.b.ids(s.b.item(id)[itemOffUses:])
}

// NumForeign returns the number of foreign references of item id.
func (s *State) NumForeign(id ItemID) int {
	if it := s.items[id]; it != nil {
		return len(it.foreign)
	}
	s.checkID(id)
	return int(le.Uint32(s.b.item(id)[itemOffFgn+4:]))
}

// Foreign returns foreign reference i of item id.
func (s *State) Foreign(id ItemID, i int) Foreign {
	if it := s.items[id]; it != nil {
		return it.foreign[i]
	}
	s.checkID(id)
	l := s.b.foreign(s.b.item(id))[3*i:]
	return Foreign{Symbol: s.b.string(l[0], l[1]), Flags: uint8(l[2])}
}

// Deps calls f with every recorded input of item id, in canonical order.
func (s *State) Deps(id ItemID, f func(Dep)) {
	var ds []uint32
	if it := s.items[id]; it != nil {
		ds = it.deps
	} else {
		s.checkID(id)
		ds = s.b.list(s.b.item(id)[itemOffDeps:])
	}
	for _, d := range ds {
		k, fp := s.depAt(d)
		f(Dep{k, fp})
	}
}

// IsRoot reports whether id is in the root set.
func (s *State) IsRoot(id ItemID) bool {
	_, ok := slices.BinarySearch(s.rootSet(), id)
	return ok
}

// Roots returns the root set, sorted (shared; do not modify).
func (s *State) Roots() []ItemID { return s.rootSet() }

func (s *State) rootSet() []ItemID {
	if s.rootsSet {
		return s.roots
	}
	return s.b.roots
}

// Live reports whether item id is a root or used by a live item.
func (s *State) Live(id ItemID) bool { return s.Refs(id) > 0 || s.IsRoot(id) }

// Stale reports whether item id has no valid data (new, or invalidated
// and not recomputed yet).
func (s *State) Stale(id ItemID) bool {
	if it := s.items[id]; it != nil {
		return it.stale
	}
	s.checkID(id)
	return false
}

// ---- dependencies: lookups ----

// Dep returns the recorded fingerprint of input k.
func (s *State) Dep(k DepKey) (Fingerprint, bool) {
	if d := s.deps[k]; d != nil {
		return d.fp, true
	}
	if i, ok := s.b.findDep(k); ok {
		return depRecFP(s.b.dep(i)), true
	}
	return Fingerprint{}, false
}

func (s *State) depAt(id uint32) (DepKey, Fingerprint) {
	if d := s.depByID[id]; d != nil {
		return d.key, d.fp
	}
	r := s.b.dep(id)
	return depRecKey(r), depRecFP(r)
}

// depID returns the id of k's entry.
func (s *State) depID(k DepKey) (uint32, bool) {
	if d := s.deps[k]; d != nil {
		return d.id, true
	}
	return s.b.findDep(k)
}

// postings calls f with every item on the posting list of dep id.
func (s *State) postings(id uint32, f func(ItemID)) {
	d := s.depByID[id]
	if id < s.b.nDeps {
		for _, p := range s.b.ids(s.b.dep(id)[depOffPost:]) {
			if d != nil {
				if _, removed := slices.BinarySearch(d.removes, p); removed {
					continue
				}
			}
			f(p)
		}
	}
	if d != nil {
		for _, p := range d.adds {
			f(p)
		}
	}
}

// ForEachDep calls f with every recorded input k with lo ≤ k ≤ hi in
// canonical order, until f returns false. The cost is the number of
// inputs in the range (plus the inputs added this session).
func (s *State) ForEachDep(lo, hi DepKey, f func(Dep) bool) {
	var extra []*dep // new entries in range, sorted
	for _, d := range s.depByID {
		if d.id >= s.b.nDeps && compareDepKey(d.key, lo) >= 0 && compareDepKey(d.key, hi) <= 0 {
			extra = append(extra, d)
		}
	}
	slices.SortFunc(extra, func(a, b *dep) int { return compareDepKey(a.key, b.key) })
	i, _ := s.b.findDep(lo)
	for {
		var bk DepKey
		haveBase := i < s.b.nDeps
		if haveBase {
			bk = depRecKey(s.b.dep(i))
			haveBase = compareDepKey(bk, hi) <= 0
		}
		if len(extra) > 0 && (!haveBase || compareDepKey(extra[0].key, bk) < 0) {
			if !f(Dep{extra[0].key, extra[0].fp}) {
				return
			}
			extra = extra[1:]
			continue
		}
		if !haveBase {
			return
		}
		fp := depRecFP(s.b.dep(i))
		if d := s.depByID[i]; d != nil {
			fp = d.fp
		}
		if !f(Dep{bk, fp}) {
			return
		}
		i++
	}
}

// ---- crates and owners ----

// RootCrate returns the stable id of the root crate the state was
// recorded for (0 if unset).
func (s *State) RootCrate() uint64 { return s.rootCrate }

// SetRootCrate records the root crate's stable id.
func (s *State) SetRootCrate(sid uint64) {
	s.rootCrate = sid
	s.op(opSetRootCrate)
	s.log.U64(sid)
}

// Crate returns the recorded content hash of crate sid.
func (s *State) Crate(sid uint64) (content [32]byte, ok bool) {
	if c := s.crates[sid]; c != nil {
		return c.content, !c.deleted
	}
	if i, ok := s.b.findCrate(sid); ok {
		copy(content[:], s.b.crates[i*crateRecSize+8:])
		return content, true
	}
	return content, false
}

// CrateIDs returns the stable ids of every recorded crate, sorted.
func (s *State) CrateIDs() []uint64 {
	var out []uint64
	for i := range s.b.nCrates {
		sid := le.Uint64(s.b.crates[i*crateRecSize:])
		if c := s.crates[sid]; c == nil || !c.deleted {
			out = append(out, sid)
		}
	}
	for sid, c := range s.crates {
		if _, inBase := s.b.findCrate(sid); !inBase && !c.deleted {
			out = append(out, sid)
		}
	}
	slices.Sort(out)
	return out
}

// Owner returns the recorded fingerprints of owner dph of crate sid.
func (s *State) Owner(sid, dph uint64) (OwnerFP, bool) {
	c := s.crates[sid]
	if c != nil {
		if c.deleted {
			return OwnerFP{}, false
		}
		if e, ok := c.edits[dph]; ok {
			return e.o, !e.del
		}
		if c.replaced {
			i, ok := slices.BinarySearchFunc(c.owners, dph, func(o OwnerFP, d uint64) int { return cmpU64(o.DPH, d) })
			if ok {
				return c.owners[i], true
			}
			return OwnerFP{}, false
		}
	}
	ci, ok := s.b.findCrate(sid)
	if !ok {
		return OwnerFP{}, false
	}
	recs := s.b.crateOwners(ci)
	if i, ok := findOwner(recs, dph); ok {
		return ownerRec(recs[i*ownerRecSize:]), true
	}
	return OwnerFP{}, false
}

// Owners returns crate sid's owner table sorted by DPH (allocates).
func (s *State) Owners(sid uint64) []OwnerFP {
	c := s.crates[sid]
	var out []OwnerFP
	switch {
	case c != nil && c.deleted:
		return nil
	case c != nil && c.replaced:
		out = slices.Clone(c.owners)
	default:
		if ci, ok := s.b.findCrate(sid); ok {
			recs := s.b.crateOwners(ci)
			out = make([]OwnerFP, 0, len(recs)/ownerRecSize)
			for i := 0; i < len(recs); i += ownerRecSize {
				out = append(out, ownerRec(recs[i:]))
			}
		}
	}
	if c == nil || len(c.edits) == 0 {
		return out
	}
	m := make(map[uint64]OwnerFP, len(out))
	for _, o := range out {
		m[o.DPH] = o
	}
	for dph, e := range c.edits {
		if e.del {
			delete(m, dph)
		} else {
			m[dph] = e.o
		}
	}
	out = out[:0]
	for _, o := range m {
		out = append(out, o)
	}
	slices.SortFunc(out, func(a, b OwnerFP) int { return cmpU64(a.DPH, b.DPH) })
	return out
}

func cmpU64(a, b uint64) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

func (s *State) crateOv(sid uint64) *crateOv {
	c := s.crates[sid]
	if c == nil {
		c = &crateOv{}
		if i, ok := s.b.findCrate(sid); ok {
			copy(c.content[:], s.b.crates[i*crateRecSize+8:])
		} else {
			c.replaced = true // new crate: empty table
		}
		s.crates[sid] = c
	}
	return c
}

// SetCrate records crate sid with its content hash and complete owner
// table (sorted by DPH; copied).
func (s *State) SetCrate(sid uint64, content [32]byte, owners []OwnerFP) {
	c := s.crateOv(sid)
	c.deleted, c.content, c.replaced, c.edits = false, content, true, nil
	c.owners = slices.Clone(owners)
	if !slices.IsSortedFunc(c.owners, func(a, b OwnerFP) int { return cmpU64(a.DPH, b.DPH) }) {
		panic("incr: SetCrate: owners not sorted by DPH")
	}
	s.op(opSetCrate)
	s.log.U64(sid)
	s.log.Raw(content[:])
	s.log.Int(len(owners))
	for _, o := range owners {
		putOwner(&s.log, o)
	}
}

// SetCrateContent records crate sid's content hash, keeping its owners.
func (s *State) SetCrateContent(sid uint64, content [32]byte) {
	c := s.crateOv(sid)
	c.deleted, c.content = false, content
	s.op(opSetContent)
	s.log.U64(sid)
	s.log.Raw(content[:])
}

// DeleteCrate removes crate sid and its owner table.
func (s *State) DeleteCrate(sid uint64) {
	c := s.crateOv(sid)
	*c = crateOv{deleted: true, replaced: true}
	s.op(opDelCrate)
	s.log.U64(sid)
}

// SetOwner records the fingerprints of one owner of crate sid.
func (s *State) SetOwner(sid uint64, o OwnerFP) {
	c := s.crateOv(sid)
	c.deleted = false
	if c.edits == nil {
		c.edits = map[uint64]ownerEdit{}
	}
	c.edits[o.DPH] = ownerEdit{o: o}
	s.op(opSetOwner)
	s.log.U64(sid)
	putOwner(&s.log, o)
}

// DeleteOwner removes owner dph of crate sid.
func (s *State) DeleteOwner(sid, dph uint64) {
	c := s.crateOv(sid)
	if c.edits == nil {
		c.edits = map[uint64]ownerEdit{}
	}
	c.edits[dph] = ownerEdit{o: OwnerFP{DPH: dph}, del: true}
	s.op(opDelOwner)
	s.log.U64(sid)
	s.log.U64(dph)
}

func putOwner(w *codec.Writer, o OwnerFP) {
	w.U64(o.DPH)
	for _, fp := range [3]Fingerprint{o.Sig, o.Body, o.Pos} {
		w.U64(fp[0])
		w.U64(fp[1])
	}
}

func getOwner(r *codec.Reader) OwnerFP {
	o := OwnerFP{DPH: r.U64()}
	for _, fp := range [3]*Fingerprint{&o.Sig, &o.Body, &o.Pos} {
		fp[0], fp[1] = r.U64(), r.U64()
	}
	return o
}
