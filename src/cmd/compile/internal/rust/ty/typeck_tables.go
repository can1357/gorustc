package ty

import (
	"cmp"
	"math/bits"
	"slices"
	"sort"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
)

// Tables keyed by the ItemLocalId of nodes of one HIR owner (rustc's
// ItemLocalMap wrapped in LocalTableInContext). Two representations share
// one method set:
//
//   - [LocalTable]: sparse. While the type checker writes it, a Go map;
//     [TypeckResults.Freeze] compacts it into sorted parallel slices looked
//     up by binary search, which is smaller and iterates deterministically.
//   - [DenseLocalTable]: a slice indexed by ItemLocalId, for tables that
//     have an entry for nearly every expression and pattern (node types,
//     node args).
//
// Every access validates that the HirId belongs to the table's owner, as
// rustc's validate_hir_id_for_typeck_results does. Writes after freezing
// are internal compiler errors; frozen tables may be read concurrently.

func validateHirId(owner base.DefId, id hir.HirId) {
	if id.Owner != owner {
		invalidHirId(owner, id)
	}
}

func invalidHirId(owner base.DefId, id hir.HirId) {
	base.Bugf("ty: node %v cannot be placed in TypeckResults with hir_owner %v", id, owner)
}

// LocalTable is a sparse table of V keyed by the nodes of one owner. It
// allocates nothing until the first insertion.
type LocalTable[V any] struct {
	owner base.DefId
	m     map[hir.ItemLocalId]V
	// entries is the frozen form, sorted by key.
	entries []localEntry[V]
	// frozen is set by freeze; m is nil afterwards.
	frozen bool
}

type localEntry[V any] struct {
	key hir.ItemLocalId
	val V
}

func newLocalTable[V any](owner base.DefId) LocalTable[V] { return LocalTable[V]{owner: owner} }

func (t *LocalTable[V]) find(id hir.ItemLocalId) (int, bool) {
	return slices.BinarySearchFunc(t.entries, id, func(e localEntry[V], id hir.ItemLocalId) int {
		return cmp.Compare(e.key, id)
	})
}

// Get returns the entry for id.
func (t *LocalTable[V]) Get(id hir.HirId) (V, bool) {
	validateHirId(t.owner, id)
	return t.GetLocal(id.Local)
}

// GetLocal returns the entry for the local id of a node of the owner.
func (t *LocalTable[V]) GetLocal(id hir.ItemLocalId) (V, bool) {
	if !t.frozen {
		v, ok := t.m[id]
		return v, ok
	}
	if i, ok := t.find(id); ok {
		return t.entries[i].val, true
	}
	var zero V
	return zero, false
}

// Index returns the entry for id and reports an internal compiler error if
// there is none (rustc's Index impl).
func (t *LocalTable[V]) Index(id hir.HirId) V {
	v, ok := t.Get(id)
	if !ok {
		base.Bugf("ty: LocalTable(%v): key %v not found", t.owner, id)
	}
	return v
}

// ContainsKey reports whether id has an entry.
func (t *LocalTable[V]) ContainsKey(id hir.HirId) bool {
	_, ok := t.Get(id)
	return ok
}

// Len returns the number of entries.
func (t *LocalTable[V]) Len() int {
	if t.frozen {
		return len(t.entries)
	}
	return len(t.m)
}

// IsEmpty reports whether the table has no entries.
func (t *LocalTable[V]) IsEmpty() bool { return t.Len() == 0 }

func (t *LocalTable[V]) mutable() {
	if t.frozen {
		base.Bugf("ty: write to frozen TypeckResults table of %v", t.owner)
	}
	if t.m == nil {
		t.m = make(map[hir.ItemLocalId]V)
	}
}

// Insert sets the entry for id and returns the previous one.
func (t *LocalTable[V]) Insert(id hir.HirId, v V) (prev V, had bool) {
	validateHirId(t.owner, id)
	t.mutable()
	prev, had = t.m[id.Local]
	t.m[id.Local] = v
	return prev, had
}

// Remove deletes the entry for id and returns it.
func (t *LocalTable[V]) Remove(id hir.HirId) (V, bool) {
	validateHirId(t.owner, id)
	t.mutable()
	v, ok := t.m[id.Local]
	delete(t.m, id.Local)
	return v, ok
}

// Items calls f for every entry in increasing ItemLocalId order (rustc
// items_in_stable_order), stopping when f returns false.
func (t *LocalTable[V]) Items(f func(id hir.ItemLocalId, v V) bool) {
	if t.frozen {
		for _, e := range t.entries {
			if !f(e.key, e.val) {
				return
			}
		}
		return
	}
	keys := make([]hir.ItemLocalId, 0, len(t.m))
	for k := range t.m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		if !f(k, t.m[k]) {
			return
		}
	}
}

func (t *LocalTable[V]) freeze() {
	if t.frozen {
		return
	}
	if len(t.m) > 0 {
		t.entries = make([]localEntry[V], 0, len(t.m))
		for k, v := range t.m {
			t.entries = append(t.entries, localEntry[V]{k, v})
		}
		slices.SortFunc(t.entries, func(a, b localEntry[V]) int { return cmp.Compare(a.key, b.key) })
	}
	t.m = nil
	t.frozen = true
}

// LocalSet is a set of nodes of one owner (rustc ItemLocalSet in context).
type LocalSet struct{ t LocalTable[struct{}] }

// Contains reports whether id is in the set.
func (s *LocalSet) Contains(id hir.HirId) bool { return s.t.ContainsKey(id) }

// Insert adds id and reports whether it was absent.
func (s *LocalSet) Insert(id hir.HirId) bool {
	_, had := s.t.Insert(id, struct{}{})
	return !had
}

// Remove deletes id and reports whether it was present.
func (s *LocalSet) Remove(id hir.HirId) bool {
	_, had := s.t.Remove(id)
	return had
}

// Len returns the number of elements.
func (s *LocalSet) Len() int { return s.t.Len() }

// IsEmpty reports whether the set is empty.
func (s *LocalSet) IsEmpty() bool { return s.t.IsEmpty() }

// Items calls f for every element in increasing order, stopping when f
// returns false.
func (s *LocalSet) Items(f func(id hir.ItemLocalId) bool) {
	s.t.Items(func(id hir.ItemLocalId, _ struct{}) bool { return f(id) })
}

// DenseLocalTable is a table of V indexed directly by ItemLocalId, with a
// presence bitmap (so a zero V, e.g. empty generic args, is a valid entry).
type DenseLocalTable[V comparable] struct {
	owner   base.DefId
	vals    []V
	present []uint64
	n       int
	frozen  bool
}

func newDenseLocalTable[V comparable](owner base.DefId) DenseLocalTable[V] {
	return DenseLocalTable[V]{owner: owner}
}

// Get returns the entry for id.
func (t *DenseLocalTable[V]) Get(id hir.HirId) (V, bool) {
	validateHirId(t.owner, id)
	return t.GetLocal(id.Local)
}

// GetLocal returns the entry for a local id of the owner.
func (t *DenseLocalTable[V]) GetLocal(id hir.ItemLocalId) (V, bool) {
	i := int(id)
	if i>>6 < len(t.present) && t.present[i>>6]&(1<<(i&63)) != 0 {
		return t.vals[i], true
	}
	var zero V
	return zero, false
}

// ContainsKey reports whether id has an entry.
func (t *DenseLocalTable[V]) ContainsKey(id hir.HirId) bool {
	_, ok := t.Get(id)
	return ok
}

// Len returns the number of entries.
func (t *DenseLocalTable[V]) Len() int { return t.n }

// IsEmpty reports whether the table has no entries.
func (t *DenseLocalTable[V]) IsEmpty() bool { return t.n == 0 }

// reserve sizes an empty table for the local ids 0..n-1.
func (t *DenseLocalTable[V]) reserve(n int) {
	if t.frozen || t.n != 0 || n <= len(t.vals) {
		return
	}
	t.vals = make([]V, n)
	t.present = make([]uint64, (n+63)>>6)
}

// Insert sets the entry for id and returns the previous one.
func (t *DenseLocalTable[V]) Insert(id hir.HirId, v V) (prev V, had bool) {
	validateHirId(t.owner, id)
	if t.frozen {
		base.Bugf("ty: write to frozen TypeckResults table of %v", t.owner)
	}
	i := int(id.Local)
	if i >= len(t.vals) {
		n := max(2*len(t.vals), i+1, 64)
		t.vals = append(t.vals, make([]V, n-len(t.vals))...)
		t.present = append(t.present, make([]uint64, (n+63)>>6-len(t.present))...)
	}
	prev, had = t.GetLocal(id.Local)
	t.vals[i] = v
	if !had {
		t.present[i>>6] |= 1 << (i & 63)
		t.n++
	}
	return prev, had
}

// Remove deletes the entry for id and returns it.
func (t *DenseLocalTable[V]) Remove(id hir.HirId) (V, bool) {
	validateHirId(t.owner, id)
	if t.frozen {
		base.Bugf("ty: write to frozen TypeckResults table of %v", t.owner)
	}
	v, had := t.GetLocal(id.Local)
	if had {
		i := int(id.Local)
		var zero V
		t.vals[i] = zero
		t.present[i>>6] &^= 1 << (i & 63)
		t.n--
	}
	return v, had
}

// Items calls f for every entry in increasing ItemLocalId order, stopping
// when f returns false.
func (t *DenseLocalTable[V]) Items(f func(id hir.ItemLocalId, v V) bool) {
	for w, word := range t.present {
		for word != 0 {
			b := bits.TrailingZeros64(word)
			word &^= 1 << b
			i := w<<6 | b
			if !f(hir.ItemLocalId(i), t.vals[i]) {
				return
			}
		}
	}
}

func (t *DenseLocalTable[V]) freeze() {
	if t.frozen {
		return
	}
	// Trim the growth slack.
	last := -1
	for i := len(t.present) - 1; i >= 0 && last < 0; i-- {
		if t.present[i] != 0 {
			last = i
		}
	}
	nw := last + 1
	t.present = slices.Clip(t.present[:nw])
	t.vals = slices.Clip(t.vals[:min(len(t.vals), nw<<6)])
	t.frozen = true
}

// sortDefIds sorts defs by (crate, index) for deterministic iteration.
func sortDefIds(defs []base.DefId) {
	sort.Slice(defs, func(i, j int) bool {
		if defs[i].Krate != defs[j].Krate {
			return defs[i].Krate < defs[j].Krate
		}
		return defs[i].Index < defs[j].Index
	})
}
