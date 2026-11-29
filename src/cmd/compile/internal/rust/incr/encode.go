package incr

import (
	"slices"
)

// Sweep marks from the root set: items not reachable from a root (cycles
// that only reference each other) become dead, and reference counts are
// recomputed from the reachable items. O(graph); run when the root set
// changed.
func (s *State) Sweep() {
	s.op(opSweep)
	reach := s.reachable()
	refs := make([]uint32, s.nItems)
	for id := range ItemID(s.nItems) {
		if reach[id] {
			for _, u := range s.Uses(id) {
				refs[u]++
			}
		}
	}
	for id := range ItemID(s.nItems) {
		if s.Refs(id) == refs[id] {
			continue
		}
		was := s.Live(id)
		s.mut(id).refs = refs[id]
		if now := s.Live(id); now != was {
			s.liveChanged(id, now)
		}
	}
}

// reachable returns, per item, whether it is reachable from a root.
func (s *State) reachable() []bool {
	reach := make([]bool, s.nItems)
	work := slices.Clone(s.rootSet())
	for _, r := range work {
		reach[r] = true
	}
	for len(work) > 0 {
		id := work[len(work)-1]
		work = work[:len(work)-1]
		for _, u := range s.Uses(id) {
			if !reach[u] {
				reach[u] = true
				work = append(work, u)
			}
		}
	}
	return reach
}

// encodeFile returns a complete state file holding the current state as
// its base: live items only, in key order, with reference counts from
// the root-reachable graph; inputs no live item recorded are dropped.
func (s *State) encodeFile() []byte {
	s.Sweep()
	var kept []ItemID
	for id := range ItemID(s.nItems) {
		if s.Live(id) {
			kept = append(kept, id)
		}
	}
	slices.SortFunc(kept, func(a, b ItemID) int {
		ka, kb := s.Key(a), s.Key(b)
		return compareBytes(ka[:], kb[:])
	})
	newID := make([]ItemID, s.nItems)
	for i := range newID {
		newID[i] = NoItem
	}
	for i, id := range kept {
		newID[id] = ItemID(i)
	}
	// Inputs recorded by kept items, in key order.
	var depIDs []uint32
	seen := map[uint32]bool{}
	for _, id := range kept {
		for _, d := range s.itemDeps(id) {
			if !seen[d] {
				seen[d] = true
				depIDs = append(depIDs, d)
			}
		}
	}
	type depEnt struct {
		key  DepKey
		fp   Fingerprint
		post []uint32
	}
	ents := make([]depEnt, len(depIDs))
	for i, d := range depIDs {
		ents[i].key, ents[i].fp = s.depAt(d)
	}
	order := make([]int, len(ents))
	for i := range order {
		order[i] = i
	}
	slices.SortFunc(order, func(a, b int) int { return compareDepKey(ents[a].key, ents[b].key) })
	newDep := map[uint32]uint32{}
	for ni, oi := range order {
		newDep[depIDs[oi]] = uint32(ni)
	}

	var (
		items  = make([]byte, 0, len(kept)*itemRecSize)
		heap   []uint32
		str    []byte
		strIdx = map[string]uint32{}
	)
	putStr := func(v string, dedupe bool) (uint32, uint32) {
		if dedupe {
			if off, ok := strIdx[v]; ok {
				return off, uint32(len(v))
			}
		}
		off := uint32(len(str))
		str = append(str, v...)
		if dedupe {
			strIdx[v] = off
		}
		return off, uint32(len(v))
	}
	refs := make([]uint32, len(kept))
	for _, id := range kept {
		for _, u := range s.Uses(id) {
			refs[newID[u]]++
		}
	}
	sorted := make([][]uint32, len(ents))
	for ni, id := range kept {
		var rec [itemRecSize]byte
		k := s.Key(id)
		copy(rec[:], k[:])
		rec[itemOffKind] = byte(s.Kind(id))
		le.PutUint32(rec[itemOffSize:], s.Size(id))
		le.PutUint32(rec[itemOffUnit:], s.Unit(id))
		le.PutUint32(rec[itemOffRefs:], refs[ni])
		off, n := putStr(s.Symbol(id), false)
		le.PutUint32(rec[itemOffSym:], off)
		le.PutUint32(rec[itemOffSym+4:], n)
		off, n = putStr(string(s.Payload(id)), false)
		le.PutUint32(rec[itemOffPay:], off)
		le.PutUint32(rec[itemOffPay+4:], n)
		uses := s.Uses(id)
		le.PutUint32(rec[itemOffUses:], uint32(len(heap)))
		le.PutUint32(rec[itemOffUses+4:], uint32(len(uses)))
		for _, u := range uses {
			heap = append(heap, uint32(newID[u]))
		}
		nf := s.NumForeign(id)
		le.PutUint32(rec[itemOffFgn:], uint32(len(heap)))
		le.PutUint32(rec[itemOffFgn+4:], uint32(nf))
		for i := range nf {
			f := s.Foreign(id, i)
			off, n := putStr(f.Symbol, true)
			heap = append(heap, off, n, uint32(f.Flags))
		}
		ds := s.itemDeps(id)
		le.PutUint32(rec[itemOffDeps:], uint32(len(heap)))
		le.PutUint32(rec[itemOffDeps+4:], uint32(len(ds)))
		start := len(heap)
		for _, d := range ds {
			nd := newDep[d]
			heap = append(heap, nd)
			sorted[nd] = append(sorted[nd], uint32(ni))
		}
		slices.Sort(heap[start:])
		items = append(items, rec[:]...)
	}
	deps := make([]byte, 0, len(ents)*depRecSize)
	for ni, oi := range order {
		e := ents[oi]
		var rec [depRecSize]byte
		le.PutUint32(rec[0:], e.key.Kind)
		le.PutUint32(rec[4:], e.key.Sub)
		le.PutUint64(rec[8:], e.key.Crate)
		le.PutUint64(rec[16:], e.key.Key)
		le.PutUint64(rec[24:], e.key.Crate2)
		le.PutUint64(rec[32:], e.fp[0])
		le.PutUint64(rec[40:], e.fp[1])
		le.PutUint32(rec[depOffPost:], uint32(len(heap)))
		le.PutUint32(rec[depOffPost+4:], uint32(len(sorted[ni])))
		heap = append(heap, sorted[ni]...)
		deps = append(deps, rec[:]...)
	}
	var crates, owners []byte
	nOwners := uint32(0)
	for _, sid := range s.CrateIDs() {
		content, _ := s.Crate(sid)
		os := s.Owners(sid)
		var rec [crateRecSize]byte
		le.PutUint64(rec[:], sid)
		copy(rec[8:], content[:])
		le.PutUint32(rec[44:], nOwners)
		le.PutUint32(rec[48:], uint32(len(os)))
		crates = append(crates, rec[:]...)
		for _, o := range os {
			var or [ownerRecSize]byte
			le.PutUint64(or[:], o.DPH)
			for i, fp := range [3]Fingerprint{o.Sig, o.Body, o.Pos} {
				le.PutUint64(or[8+16*i:], fp[0])
				le.PutUint64(or[16+16*i:], fp[1])
			}
			owners = append(owners, or[:]...)
			nOwners++
		}
	}
	nr := make([]uint32, 0, len(s.rootSet()))
	for _, r := range s.rootSet() {
		nr = append(nr, uint32(newID[r]))
	}
	slices.Sort(nr)
	roots := u32Bytes(nr)
	var meta [8]byte
	le.PutUint64(meta[:], s.rootCrate)

	secs := [numSecs][]byte{
		secMeta: meta[:], secItems: items, secDeps: deps, secU32: u32Bytes(heap), secStr: str,
		secCrates: crates, secOwners: owners, secRoots: roots,
	}
	b := make([]byte, baseDirOffset+numSecs*16)
	copy(b, baseMagic)
	le.PutUint32(b[8:], numSecs)
	for i, sec := range secs {
		for len(b)%8 != 0 {
			b = append(b, 0)
		}
		le.PutUint64(b[baseDirOffset+16*i:], uint64(len(b)))
		le.PutUint64(b[baseDirOffset+16*i+8:], uint64(len(sec)))
		b = append(b, sec...)
	}
	sl := slot{seq: s.cur.seq + 1, key: s.key, baseOff: baseOffset, baseLen: uint64(len(b)), baseCRC: crc(b)}
	sl.journalEnd = sl.journalStart()
	file := make([]byte, sl.journalEnd)
	copy(file, sl.encode())
	copy(file[baseOffset:], b)
	return file
}

// itemDeps returns the dep ids of item id.
func (s *State) itemDeps(id ItemID) []uint32 {
	if it := s.items[id]; it != nil {
		return it.deps
	}
	return s.b.list(s.b.item(id)[itemOffDeps:])
}

func u32Bytes(xs []uint32) []byte {
	b := make([]byte, 4*len(xs))
	for i, x := range xs {
		le.PutUint32(b[4*i:], x)
	}
	return b
}

func compareBytes(a, b []byte) int {
	switch {
	case string(a) < string(b):
		return -1
	case string(a) > string(b):
		return 1
	}
	return 0
}
