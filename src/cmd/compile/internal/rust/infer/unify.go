package infer

import "cmd/compile/internal/rust/base"

// This file ports the union-find table and snapshot vector of the `ena`
// crate (rustc_data_structures::unify, snapshot_vec) that rustc's inference
// tables are built on. Each table keeps its own undo log; an
// [InferCtxt] snapshot records the length of every log, and rolling back
// replays each log backwards to that length. Tables are independent, so the
// relative order of entries in different logs does not matter.

// varValue is one slot of a unification table: the union-find parent (the
// slot's own index for a root), the rank of a root, and the value of a root.
type varValue[V any] struct {
	parent uint32
	rank   uint32
	value  V
}

// unifyUndo records how to undo one change to a table: either the creation
// of slot idx (isNew) or the overwrite of slot idx whose previous content
// was old.
type unifyUndo[V any] struct {
	idx   uint32
	isNew bool
	old   varValue[V]
}

// unifyValue is the merge operation of a table's values (ena UnifyValue).
// merge reports a bug for combinations that rustc rejects with bug!.
type unifyValue[V any] interface {
	merge(other V) V
}

// unifyTable is a union-find table with rank-based union, path compression
// and an undo log (ena UnificationTable over InPlace storage).
type unifyTable[V unifyValue[V]] struct {
	values []varValue[V]
	log    []unifyUndo[V]
	// minRoot makes the smaller index the new root when two roots are
	// united (rustc's order_roots for TyVidEqKey and ConstVidKey).
	minRoot bool
	// logging is set while the owning context has an open snapshot;
	// changes are logged only then.
	logging bool
	// shared marks values as shared with a forked context: the first
	// write copies them.
	shared bool
	// dead is set when the owning context was released in poison mode.
	dead *poisonInfo
	// changes counts unions and value merges (never decremented, not even
	// by rollbacks); see [InferCtxt.Epoch].
	changes uint64
}

// own copies values if they are shared with a fork.
func (t *unifyTable[V]) own() {
	if t.shared {
		v := make([]varValue[V], len(t.values), max(len(t.values)*2, 8))
		copy(v, t.values)
		t.values = v
		t.shared = false
	}
}

func (t *unifyTable[V]) len() int { return len(t.values) }

// newKey creates a new root with value v.
func (t *unifyTable[V]) newKey(v V) uint32 {
	if t.dead != nil {
		t.dead.check()
	}
	t.own()
	i := uint32(len(t.values))
	t.values = append(t.values, varValue[V]{parent: i, value: v})
	if t.logging {
		t.log = append(t.log, unifyUndo[V]{idx: i, isNew: true})
	}
	return i
}

func (t *unifyTable[V]) set(i uint32, v varValue[V]) {
	if t.dead != nil {
		t.dead.check()
	}
	t.own()
	if t.logging {
		t.log = append(t.log, unifyUndo[V]{idx: i, old: t.values[i]})
	}
	t.values[i] = v
}

// find returns the root of i, compressing the path.
func (t *unifyTable[V]) find(i uint32) uint32 {
	if t.dead != nil {
		t.dead.check()
	}
	p := t.values[i].parent
	if p == i {
		return i
	}
	root := t.find(p)
	if root != p {
		v := t.values[i]
		v.parent = root
		t.set(i, v)
	}
	return root
}

// findNoCompress returns the root of i without modifying the table (ena's
// read-only probe used by try_probe_value).
func (t *unifyTable[V]) findNoCompress(i uint32) uint32 {
	if t.dead != nil {
		t.dead.check()
	}
	for {
		p := t.values[i].parent
		if p == i {
			return i
		}
		i = p
	}
}

// probe returns the root of i and its value.
func (t *unifyTable[V]) probe(i uint32) (uint32, V) {
	if t.dead != nil {
		t.dead.check()
	}
	r := t.find(i)
	return r, t.values[r].value
}

// union unites the sets of a and b, merging their values.
func (t *unifyTable[V]) union(a, b uint32) {
	ra, rb := t.find(a), t.find(b)
	if ra == rb {
		return
	}
	t.changes++
	combined := t.values[ra].value.merge(t.values[rb].value)
	rankA, rankB := t.values[ra].rank, t.values[rb].rank
	if t.minRoot {
		newRoot, redirected := ra, rb
		if rb < ra {
			newRoot, redirected = rb, ra
		}
		var newRank uint32
		if newRoot == ra {
			newRank = rankB + 1
			if rankA > rankB {
				newRank = rankA
			}
		} else {
			newRank = rankA + 1
			if rankB > rankA {
				newRank = rankB
			}
		}
		t.redirectRoot(newRank, redirected, newRoot, combined)
		return
	}
	switch {
	case rankA > rankB:
		t.redirectRoot(rankA, rb, ra, combined)
	case rankA < rankB:
		t.redirectRoot(rankB, ra, rb, combined)
	default:
		t.redirectRoot(rankA+1, ra, rb, combined)
	}
}

func (t *unifyTable[V]) redirectRoot(newRank uint32, oldRoot, newRoot uint32, v V) {
	o := t.values[oldRoot]
	o.parent = newRoot
	t.set(oldRoot, o)
	n := t.values[newRoot]
	n.rank = newRank
	n.value = v
	t.set(newRoot, n)
}

// unionValue merges v into the value of i's root.
func (t *unifyTable[V]) unionValue(i uint32, v V) {
	t.changes++
	r := t.find(i)
	n := t.values[r]
	n.value = n.value.merge(v)
	t.set(r, n)
}

// rollbackTo undoes every change logged after log length n.
func (t *unifyTable[V]) rollbackTo(n int) {
	for i := len(t.log) - 1; i >= n; i-- {
		u := t.log[i]
		if u.isNew {
			if int(u.idx) != len(t.values)-1 {
				base.Bugf("infer: unification table rollback out of order")
			}
			t.values = t.values[:u.idx]
		} else {
			t.values[u.idx] = u.old
		}
	}
	clear(t.log[n:])
	t.log = t.log[:n]
}

// unitValue is the value of the sub-unification table, which only tracks
// sets.
type unitValue struct{}

func (unitValue) merge(unitValue) unitValue { return unitValue{} }
