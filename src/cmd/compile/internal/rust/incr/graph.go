package incr

import (
	"fmt"
	"slices"
)

// Journal operation codes (see replay).
const (
	opSetRootCrate byte = iota + 1
	opSetCrate
	opSetContent
	opDelCrate
	opSetOwner
	opDelOwner
	opAddItem
	opSetItem
	opSetUnit
	opInvalidate
	opSetRoots
	opSweep
	opAddDeps
)

func (s *State) op(code byte) {
	if s.done {
		panic("incr: state used after Commit or Close")
	}
	if !s.replaying {
		s.log.Byte(code)
	}
}

// fail records the first inconsistency; Commit reports it.
func (s *State) fail(format string, args ...any) {
	if s.replaying {
		corruptf(format, args...)
	}
	if s.err == nil {
		s.err = &Error{Path: s.path, Reason: Inconsistent, Detail: fmt.Sprintf(format, args...)}
	}
}

// Err returns the first inconsistency of the session, if any.
func (s *State) Err() error {
	if s.err == nil {
		return nil
	}
	return s.err
}

// mut returns the overlay record of id, copying it from the base first.
func (s *State) mut(id ItemID) *item {
	if it := s.items[id]; it != nil {
		return it
	}
	if uint32(id) >= s.b.nItems {
		corruptf("item %d out of range", id)
	}
	r := s.b.item(id)
	it := &item{
		key:     ItemKey(r[:16]),
		kind:    ItemKind(r[itemOffKind]),
		size:    le.Uint32(r[itemOffSize:]),
		unit:    le.Uint32(r[itemOffUnit:]),
		refs:    le.Uint32(r[itemOffRefs:]),
		sym:     s.b.string(le.Uint32(r[itemOffSym:]), le.Uint32(r[itemOffSym+4:])),
		payload: s.b.string(le.Uint32(r[itemOffPay:]), le.Uint32(r[itemOffPay+4:])),
		uses:    s.b.ids(r[itemOffUses:]),
		deps:    s.b.list(r[itemOffDeps:]),
	}
	if n := le.Uint32(r[itemOffFgn+4:]); n > 0 {
		l := s.b.foreign(r)
		it.foreign = make([]Foreign, n)
		for i := range it.foreign {
			it.foreign[i] = Foreign{Symbol: s.b.string(l[3*i], l[3*i+1]), Flags: uint8(l[3*i+2])}
		}
	}
	s.items[id] = it
	return it
}

// AddItem adds a new item with key k, kind, symbol and payload (the
// caller's encoding of the item, from which it can be recomputed). It starts stale (no data) and
// dead; it becomes live when a live item's SetItem uses it or it is made
// a root, and must then be computed (Pending) before Commit. Adding an
// existing key returns the existing item.
func (s *State) AddItem(k ItemKey, kind ItemKind, symbol string, payload []byte) ItemID {
	if id, ok := s.Lookup(k); ok {
		return id
	}
	s.op(opAddItem)
	s.log.Raw(k[:])
	s.log.Byte(byte(kind))
	s.log.String(symbol)
	s.log.Blob(payload)
	id := ItemID(s.nItems)
	s.nItems++
	s.items[id] = &item{key: k, kind: kind, sym: symbol, payload: string(payload), stale: true}
	s.keys[k] = id
	s.stale[id] = struct{}{}
	return id
}

// SetItem records the result of computing item id: its edges, foreign
// references and recorded inputs (any order; duplicates allowed). Edges
// to items that were dead make them live (they must be computed if
// stale). An input already in the index with another fingerprint is an
// inconsistency (reported by Commit) unless no valid item recorded it.
func (s *State) SetItem(id ItemID, d ItemData) {
	if uint32(id) >= s.nItems {
		s.fail("SetItem: item %d out of range", id)
		return
	}
	for _, u := range d.Uses {
		if uint32(u) >= s.nItems {
			s.fail("SetItem: edge to item %d out of range", u)
			return
		}
	}
	s.op(opSetItem)
	if !s.replaying {
		s.log.U32(uint32(id))
		s.log.U32(d.Size)
		s.log.U32(d.Unit)
		s.log.Int(len(d.Uses))
		for _, u := range d.Uses {
			s.log.U32(uint32(u))
		}
		s.log.Int(len(d.Foreign))
		for _, f := range d.Foreign {
			s.log.String(f.Symbol)
			s.log.Byte(f.Flags)
		}
		s.log.Int(len(d.Deps))
		for _, dp := range d.Deps {
			putDep(s, dp)
		}
	}
	it := s.mut(id)
	live := s.Live(id)
	oldUses := it.uses
	it.uses = slices.Clone(d.Uses)
	it.foreign = slices.Clone(d.Foreign)
	it.size, it.unit = d.Size, d.Unit
	it.stale = false
	delete(s.stale, id)
	s.setDeps(id, it, d.Deps)
	if live {
		// New edges first, so that shared children never die in between.
		for _, u := range it.uses {
			s.incRef(u)
		}
		for _, u := range oldUses {
			s.decRef(u)
		}
	}
}

func putDep(s *State, d Dep) {
	s.log.U32(d.Kind)
	s.log.U32(d.Sub)
	s.log.U64(d.Crate)
	s.log.U64(d.Crate2)
	s.log.U64(d.Key)
	s.log.U64(d.FP[0])
	s.log.U64(d.FP[1])
}

// AddDeps adds recorded inputs to item id (inputs read by a later stage
// of its computation, e.g. code generation after collection), with the
// same consistency rule as SetItem.
func (s *State) AddDeps(id ItemID, deps []Dep) {
	if uint32(id) >= s.nItems {
		s.fail("AddDeps: item %d out of range", id)
		return
	}
	if len(deps) == 0 {
		return
	}
	s.op(opAddDeps)
	if !s.replaying {
		s.log.U32(uint32(id))
		s.log.Int(len(deps))
		for _, dp := range deps {
			putDep(s, dp)
		}
	}
	it := s.mut(id)
	// Merge: inputs already recorded keep their posting (a hot input's
	// posting list is long; removing and re-inserting would cost its
	// length per item).
	have := make(map[DepKey]Fingerprint, len(it.deps))
	for _, d := range it.deps {
		k, fp := s.depAt(d)
		have[k] = fp
	}
	var add []Dep
	for _, dp := range deps {
		if fp, ok := have[dp.DepKey]; ok {
			if fp != dp.FP {
				s.fail("input %+v recorded with two fingerprints", dp.DepKey)
			}
			continue
		}
		have[dp.DepKey] = dp.FP
		add = append(add, dp)
	}
	if len(add) == 0 {
		return
	}
	ids := make([]uint32, 0, len(it.deps)+len(add))
	ids = append(ids, it.deps...)
	for _, dp := range add {
		ids = append(ids, s.addPosting(dp, id))
	}
	// Keep the canonical (key) order.
	slices.SortFunc(ids, func(a, b uint32) int {
		ka, _ := s.depAt(a)
		kb, _ := s.depAt(b)
		return compareDepKey(ka, kb)
	})
	it.deps = ids
}

// setDeps replaces the inputs of item id by ds (any order, duplicates
// allowed).
func (s *State) setDeps(id ItemID, it *item, ds []Dep) {
	s.dropDeps(id, it)
	ds = slices.Clone(ds)
	slices.SortFunc(ds, func(a, b Dep) int { return compareDepKey(a.DepKey, b.DepKey) })
	ds = slices.CompactFunc(ds, func(a, b Dep) bool {
		if a.DepKey == b.DepKey && a.FP != b.FP {
			s.fail("input %+v recorded with two fingerprints", a.DepKey)
		}
		return a.DepKey == b.DepKey
	})
	it.deps = make([]uint32, len(ds))
	for i, dp := range ds {
		it.deps[i] = s.addPosting(dp, id)
	}
}

// SetUnit records the link unit of item id.
func (s *State) SetUnit(id ItemID, unit uint32) {
	s.op(opSetUnit)
	s.log.U32(uint32(id))
	s.log.U32(unit)
	s.mut(id).unit = unit
}

// dropDeps removes id from the posting lists of its inputs.
func (s *State) dropDeps(id ItemID, it *item) {
	for _, d := range it.deps {
		s.removePosting(d, id)
	}
	it.deps = nil
}

// mutDep returns the overlay entry of dep id.
func (s *State) mutDep(id uint32) *dep {
	if d := s.depByID[id]; d != nil {
		return d
	}
	r := s.b.dep(id)
	d := &dep{key: depRecKey(r), id: id, fp: depRecFP(r)}
	s.depByID[id] = d
	s.deps[d.key] = d
	return d
}

func (s *State) addPosting(dp Dep, id ItemID) uint32 {
	var d *dep
	if i, ok := s.depID(dp.DepKey); ok {
		d = s.mutDep(i)
		if d.fp != dp.FP {
			// Allowed only when no valid item recorded the old value.
			n := 0
			s.postings(i, func(ItemID) { n++ })
			if n > 0 {
				s.fail("input %+v changed (%x → %x) but %d valid items recorded the old fingerprint", dp.DepKey, d.fp, dp.FP, n)
			}
			d.fp = dp.FP
		}
	} else {
		d = &dep{key: dp.DepKey, id: s.nDeps, fp: dp.FP}
		s.nDeps++
		s.depByID[d.id] = d
		s.deps[d.key] = d
	}
	if i, ok := slices.BinarySearch(d.removes, id); ok {
		d.removes = slices.Delete(d.removes, i, i+1)
	} else if i, ok := slices.BinarySearch(d.adds, id); !ok {
		d.adds = slices.Insert(d.adds, i, id)
	}
	return d.id
}

func (s *State) removePosting(depID uint32, id ItemID) {
	d := s.mutDep(depID)
	if i, ok := slices.BinarySearch(d.adds, id); ok {
		d.adds = slices.Delete(d.adds, i, i+1)
	} else if i, ok := slices.BinarySearch(d.removes, id); !ok {
		d.removes = slices.Insert(d.removes, i, id)
	}
}

// incRef and decRef adjust the reference count of id and propagate
// liveness changes along edges (iteratively: chains can be long).
func (s *State) incRef(id ItemID) { s.adjust(id, +1) }
func (s *State) decRef(id ItemID) { s.adjust(id, -1) }

func (s *State) adjust(id ItemID, delta int) {
	type step struct {
		id    ItemID
		delta int
	}
	work := []step{{id, delta}}
	for len(work) > 0 {
		st := work[len(work)-1]
		work = work[:len(work)-1]
		it := s.mut(st.id)
		was := it.refs > 0 || s.IsRoot(st.id)
		if st.delta < 0 && it.refs == 0 {
			corruptf("reference count of item %d underflows", st.id)
		}
		it.refs = uint32(int(it.refs) + st.delta)
		now := it.refs > 0 || s.IsRoot(st.id)
		if was == now {
			continue
		}
		s.liveChanged(st.id, now)
		for _, u := range it.uses {
			work = append(work, step{u, st.delta})
		}
	}
}

func (s *State) liveChanged(id ItemID, live bool) {
	if live {
		delete(s.died, id)
	} else {
		s.died[id] = struct{}{}
	}
}

// SetRoots replaces the root set.
func (s *State) SetRoots(roots []ItemID) {
	for _, r := range roots {
		if uint32(r) >= s.nItems {
			s.fail("SetRoots: item %d out of range", r)
			return
		}
	}
	s.op(opSetRoots)
	if !s.replaying {
		s.log.Int(len(roots))
		for _, r := range roots {
			s.log.U32(uint32(r))
		}
	}
	nr := slices.Clone(roots)
	slices.Sort(nr)
	nr = slices.Compact(nr)
	old := s.rootSet()
	var added, removed []ItemID
	for _, r := range nr {
		if _, ok := slices.BinarySearch(old, r); !ok {
			added = append(added, r)
		}
	}
	for _, r := range old {
		if _, ok := slices.BinarySearch(nr, r); !ok {
			removed = append(removed, r)
		}
	}
	// Flip one root at a time so that each liveness change is seen.
	cur := slices.Clone(old)
	for _, r := range added {
		was := s.Live(r)
		i, _ := slices.BinarySearch(cur, r)
		cur = slices.Insert(cur, i, r)
		s.roots, s.rootsSet = cur, true
		if !was {
			s.liveChanged(r, true)
			for _, u := range s.Uses(r) {
				s.incRef(u)
			}
		}
	}
	for _, r := range removed {
		i, _ := slices.BinarySearch(cur, r)
		cur = slices.Delete(cur, i, i+1)
		s.roots, s.rootsSet = cur, true
		if !s.Live(r) {
			s.liveChanged(r, false)
			for _, u := range s.Uses(r) {
				s.decRef(u)
			}
		}
	}
	s.roots, s.rootsSet = nr, true
}

// Invalidate marks stale every item that recorded one of the inputs in
// delta (changed base inputs) and returns the live ones, sorted: those
// must be recomputed (SetItem) before Commit. Stale dead items keep their
// key; they are recomputed only if they become live again. The cost is
// the total length of the posting lists of delta.
func (s *State) Invalidate(delta []DepKey) []ItemID {
	var hit []ItemID
	for _, k := range delta {
		if i, ok := s.depID(k); ok {
			s.postings(i, func(p ItemID) { hit = append(hit, p) })
		}
	}
	slices.Sort(hit)
	hit = slices.Compact(hit)
	if len(hit) == 0 {
		return nil
	}
	s.op(opInvalidate)
	if !s.replaying {
		s.log.Int(len(hit))
		for _, id := range hit {
			s.log.U32(uint32(id))
		}
	}
	live := hit[:0]
	for _, id := range hit {
		s.markStale(id)
		if s.Live(id) {
			live = append(live, id)
		}
	}
	return live
}

func (s *State) markStale(id ItemID) {
	it := s.mut(id)
	s.dropDeps(id, it)
	it.stale = true
	s.stale[id] = struct{}{}
}

// Pending returns the live stale items, sorted: the items that must be
// computed before Commit. Computing one (SetItem) can make further items
// live, so callers loop until it is empty.
func (s *State) Pending() []ItemID {
	var out []ItemID
	for id := range s.stale {
		if s.Live(id) {
			out = append(out, id)
		}
	}
	slices.Sort(out)
	return out
}

// Unreferenced returns the items that were live when the session started
// (or became live during it) and are dead now, sorted: their link units
// can be released.
func (s *State) Unreferenced() []ItemID {
	out := make([]ItemID, 0, len(s.died))
	for id := range s.died {
		out = append(out, id)
	}
	slices.Sort(out)
	return out
}

// ---- change detection ----

// ownerKeys appends the keys of the parts of owner dph of crate sid
// whose fingerprints differ between old and cur (all three if !haveOld).
func ownerKeys(delta []DepKey, sid uint64, old OwnerFP, haveOld bool, cur OwnerFP) []DepKey {
	if !haveOld || old.Sig != cur.Sig {
		delta = append(delta, DepKey{Kind: DepOwnerSig, Crate: sid, Key: cur.DPH})
	}
	if !haveOld || old.Body != cur.Body {
		delta = append(delta, DepKey{Kind: DepOwnerBody, Crate: sid, Key: cur.DPH})
	}
	if !haveOld || old.Pos != cur.Pos {
		delta = append(delta, DepKey{Kind: DepOwnerPos, Crate: sid, Key: cur.DPH})
	}
	return delta
}

// UpdateOwner compares the fresh fingerprints o of an owner of crate sid
// with the recorded ones, appends the inputs that changed to delta and
// records o. A new owner changes nothing (no item can have read it).
func (s *State) UpdateOwner(sid uint64, o OwnerFP, delta []DepKey) []DepKey {
	old, ok := s.Owner(sid, o.DPH)
	if ok && old == o {
		return delta
	}
	if ok {
		delta = ownerKeys(delta, sid, old, true, o)
	}
	s.SetOwner(sid, o)
	return delta
}

// RemoveOwner records that owner dph of crate sid no longer exists and
// appends its inputs to delta.
func (s *State) RemoveOwner(sid, dph uint64, delta []DepKey) []DepKey {
	if _, ok := s.Owner(sid, dph); !ok {
		return delta
	}
	s.DeleteOwner(sid, dph)
	return ownerKeys(delta, sid, OwnerFP{}, false, OwnerFP{DPH: dph})
}

// ReplaceOwners diffs crate sid's complete fresh owner table (sorted by
// DPH) against the recorded one, appends the changed and removed owners'
// inputs to delta and records the table if it differs. O(owners).
func (s *State) ReplaceOwners(sid uint64, fresh []OwnerFP, delta []DepKey) []DepKey {
	old := s.Owners(sid)
	changed := len(old) != len(fresh)
	i, j := 0, 0
	for i < len(old) || j < len(fresh) {
		switch {
		case j == len(fresh) || i < len(old) && old[i].DPH < fresh[j].DPH:
			delta = ownerKeys(delta, sid, OwnerFP{}, false, OwnerFP{DPH: old[i].DPH})
			changed = true
			i++
		case i == len(old) || fresh[j].DPH < old[i].DPH:
			changed = true
			j++
		default:
			if old[i] != fresh[j] {
				delta = ownerKeys(delta, sid, old[i], true, fresh[j])
				changed = true
			}
			i++
			j++
		}
	}
	if changed {
		content, _ := s.Crate(sid)
		s.SetCrate(sid, content, fresh)
	}
	return delta
}

// UpdateCrate is upstream change detection for crate sid: if its content
// hash equals the recorded one nothing is read; otherwise owners() (the
// crate's complete owner table, sorted) is diffed (ReplaceOwners), the
// content hash recorded, and changed reports that the crate's non-owner
// inputs (crate tables, impl sets, interface) must be revalidated.
func (s *State) UpdateCrate(sid uint64, content [32]byte, owners func() []OwnerFP, delta []DepKey) (_ []DepKey, changed bool) {
	if old, ok := s.Crate(sid); ok && old == content {
		return delta, false
	}
	delta = s.ReplaceOwners(sid, owners(), delta)
	s.SetCrateContent(sid, content)
	return delta, true
}
