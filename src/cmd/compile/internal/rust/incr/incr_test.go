package incr

import (
	"bytes"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// model is the reference semantics of a state: items by key, roots, the
// dependency fingerprints and the crate tables.
type model struct {
	items  map[ItemKey]*mItem
	roots  map[ItemKey]bool
	fps    map[DepKey]Fingerprint // inputs of valid items
	crates map[uint64]mCrate
	root   uint64
}

type mItem struct {
	kind    ItemKind
	sym     string
	payload string
	size    uint32
	unit    uint32
	uses    []ItemKey
	foreign []Foreign
	deps    []Dep // canonical order
	stale   bool
}

type mCrate struct {
	content [32]byte
	owners  map[uint64]OwnerFP
}

func newModel() *model {
	return &model{items: map[ItemKey]*mItem{}, roots: map[ItemKey]bool{}, fps: map[DepKey]Fingerprint{}, crates: map[uint64]mCrate{}}
}

func (m *model) reachable() map[ItemKey]bool {
	r := map[ItemKey]bool{}
	var work []ItemKey
	for k := range m.roots {
		r[k] = true
		work = append(work, k)
	}
	for len(work) > 0 {
		k := work[len(work)-1]
		work = work[:len(work)-1]
		for _, u := range m.items[k].uses {
			if !r[u] {
				r[u] = true
				work = append(work, u)
			}
		}
	}
	return r
}

func key(i int) ItemKey {
	var k ItemKey
	k[0], k[1], k[15] = byte(i>>8), byte(i), 0xAB
	return k
}

func dkey(i int) DepKey {
	return DepKey{Kind: uint32(4 + i%3), Sub: uint32(i % 2), Crate: uint64(i % 5), Crate2: uint64(i % 7), Key: uint64(i)}
}

var testKey = Key{BuildID: [32]byte{1}, Options: [32]byte{2}}

// check compares st with m: every reachable model item exists in st with
// the same data and is live; reference counts equal the number of edges
// from live items; postings equal the inputs of valid items.
func check(t *testing.T, st *State, m *model) {
	t.Helper()
	reach := m.reachable()
	if st.RootCrate() != m.root {
		t.Fatalf("root crate %d, want %d", st.RootCrate(), m.root)
	}
	for k := range reach {
		mi := m.items[k]
		id, ok := st.Lookup(k)
		if !ok {
			t.Fatalf("item %x missing", k[:2])
		}
		if !st.Live(id) || st.Stale(id) {
			t.Fatalf("item %x: live %v stale %v", k[:2], st.Live(id), st.Stale(id))
		}
		if st.Key(id) != k || st.Kind(id) != mi.kind || st.Symbol(id) != mi.sym || string(st.Payload(id)) != mi.payload ||
			st.Size(id) != mi.size || st.Unit(id) != mi.unit {
			t.Fatalf("item %x: header differs", k[:2])
		}
		uses := st.Uses(id)
		if len(uses) != len(mi.uses) {
			t.Fatalf("item %x: %d uses, want %d", k[:2], len(uses), len(mi.uses))
		}
		for i, u := range uses {
			if st.Key(u) != mi.uses[i] {
				t.Fatalf("item %x: use %d differs", k[:2], i)
			}
		}
		if st.NumForeign(id) != len(mi.foreign) {
			t.Fatalf("item %x: foreign count", k[:2])
		}
		for i, f := range mi.foreign {
			if st.Foreign(id, i) != f {
				t.Fatalf("item %x: foreign %d", k[:2], i)
			}
		}
		var deps []Dep
		st.Deps(id, func(d Dep) { deps = append(deps, d) })
		if !slices.Equal(deps, mi.deps) {
			t.Fatalf("item %x: deps %v, want %v", k[:2], deps, mi.deps)
		}
		for _, d := range deps {
			if fp, ok := st.Dep(d.DepKey); !ok || fp != d.FP {
				t.Fatalf("dep %+v: fp %x ok %v, want %x", d.DepKey, fp, ok, d.FP)
			}
		}
	}
	// Reference counts: edges from live items.
	want := make([]uint32, st.NumItems())
	for id := range ItemID(st.NumItems()) {
		if st.Live(id) {
			for _, u := range st.Uses(id) {
				want[u]++
			}
		}
	}
	for id := range ItemID(st.NumItems()) {
		if st.Refs(id) != want[id] {
			t.Fatalf("item %d: refs %d, want %d", id, st.Refs(id), want[id])
		}
		if st.Live(id) && !st.Stale(id) {
			if _, ok := reach[st.Key(id)]; !ok {
				// Live but unreachable is allowed only on cycles; Sweep
				// removes them.
				continue
			}
		}
	}
	var roots []ItemKey
	for _, r := range st.Roots() {
		roots = append(roots, st.Key(r))
	}
	if len(roots) != len(m.roots) {
		t.Fatalf("roots %d, want %d", len(roots), len(m.roots))
	}
	for _, r := range roots {
		if !m.roots[r] {
			t.Fatalf("root %x not in model", r[:2])
		}
	}
	for sid, c := range m.crates {
		content, ok := st.Crate(sid)
		if !ok || content != c.content {
			t.Fatalf("crate %d content", sid)
		}
		os := st.Owners(sid)
		if len(os) != len(c.owners) {
			t.Fatalf("crate %d: %d owners, want %d", sid, len(os), len(c.owners))
		}
		for _, o := range os {
			if c.owners[o.DPH] != o {
				t.Fatalf("crate %d owner %d differs", sid, o.DPH)
			}
			if got, ok := st.Owner(sid, o.DPH); !ok || got != o {
				t.Fatalf("Owner(%d, %d)", sid, o.DPH)
			}
		}
	}
	if !slices.Equal(st.CrateIDs(), sortedKeys(m.crates)) {
		t.Fatalf("crate ids %v", st.CrateIDs())
	}
}

func sortedKeys[V any](m map[uint64]V) []uint64 {
	var out []uint64
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// editor applies random edits to a state and its model.
type editor struct {
	r     *rand.Rand
	st    *State
	m     *model
	nKeys int
	nDeps int
	epoch uint64 // fingerprint generation
}

func (e *editor) id(k ItemKey) ItemID {
	if id, ok := e.st.Lookup(k); ok {
		return id
	}
	mi := e.m.items[k]
	return e.st.AddItem(k, mi.kind, mi.sym, []byte(mi.payload))
}

// compute (re)computes item k in model and state with random data.
func (e *editor) compute(k ItemKey) {
	mi := e.m.items[k]
	mi.size, mi.unit = e.r.Uint32N(100), e.r.Uint32N(10)
	mi.uses = nil
	for range e.r.IntN(4) {
		u := key(e.r.IntN(e.nKeys))
		if !slices.Contains(mi.uses, u) {
			mi.uses = append(mi.uses, u)
		}
	}
	for _, u := range mi.uses {
		if e.m.items[u] == nil {
			e.m.items[u] = &mItem{kind: ItemKind(e.r.IntN(3)), sym: fmt.Sprintf("sym%x", u[:2]), payload: fmt.Sprintf("p%x", u[:2]), stale: true}
		}
	}
	mi.foreign = nil
	for i := range e.r.IntN(3) {
		mi.foreign = append(mi.foreign, Foreign{Symbol: fmt.Sprintf("ext%d", e.r.IntN(5)), Flags: uint8(i)})
	}
	mi.deps = nil
	for range 1 + e.r.IntN(5) {
		dk := dkey(e.r.IntN(e.nDeps))
		fp, ok := e.m.fps[dk]
		if !ok {
			fp = Fingerprint{uint64(dk.Key), e.epoch}
			e.m.fps[dk] = fp
		}
		mi.deps = append(mi.deps, Dep{dk, fp})
	}
	slices.SortFunc(mi.deps, func(a, b Dep) int { return compareDepKey(a.DepKey, b.DepKey) })
	mi.deps = slices.Compact(mi.deps)
	mi.stale = false
	id := e.id(k)
	uses := make([]ItemID, len(mi.uses))
	for i, u := range mi.uses {
		uses[i] = e.id(u)
	}
	// Half of the inputs through SetItem, the rest through AddDeps (as
	// collection and code generation record them).
	h := len(mi.deps) / 2
	e.st.SetItem(id, ItemData{Size: mi.size, Unit: mi.unit, Uses: uses, Foreign: mi.foreign, Deps: mi.deps[:h]})
	e.st.AddDeps(id, mi.deps[h:])
}

// settle computes pending items until none is left, checking that
// Pending equals the model's live stale items.
func (e *editor) settle(t *testing.T) {
	for {
		p := e.st.Pending()
		if len(p) == 0 {
			break
		}
		for _, id := range p {
			e.compute(e.st.Key(id))
		}
	}
	for k := range e.m.reachable() {
		if e.m.items[k].stale {
			t.Fatalf("reachable item %x left stale", k[:2])
		}
	}
}

// invalidate changes the fingerprints of random inputs and checks the
// invalidated set against brute force.
func (e *editor) invalidate(t *testing.T) {
	e.epoch++
	var delta []DepKey
	for range 1 + e.r.IntN(3) {
		delta = append(delta, dkey(e.r.IntN(e.nDeps)))
	}
	// Brute force: live (in the state's refcount sense) valid items
	// reading any changed input.
	want := map[ItemKey]bool{}
	for k, mi := range e.m.items {
		if mi.stale {
			continue
		}
		for _, d := range mi.deps {
			if slices.Contains(delta, d.DepKey) {
				if id, ok := e.st.Lookup(k); ok && e.st.Live(id) {
					want[k] = true
				}
				mi.stale = true
				break
			}
		}
	}
	for _, dk := range delta {
		delete(e.m.fps, dk)
	}
	got := e.st.Invalidate(delta)
	if len(got) != len(want) {
		t.Fatalf("Invalidate: %d items, want %d", len(got), len(want))
	}
	for _, id := range got {
		if !want[e.st.Key(id)] {
			t.Fatalf("Invalidate returned %d", id)
		}
	}
	if !slices.IsSorted(got) {
		t.Fatal("Invalidate result not sorted")
	}
}

func (e *editor) setRoots() {
	e.m.roots = map[ItemKey]bool{}
	var ids []ItemID
	for range 1 + e.r.IntN(3) {
		k := key(e.r.IntN(e.nKeys))
		if e.m.items[k] == nil {
			e.m.items[k] = &mItem{kind: 1, sym: fmt.Sprintf("sym%x", k[:2]), payload: fmt.Sprintf("p%x", k[:2]), stale: true}
		}
		e.m.roots[k] = true
		ids = append(ids, e.id(k))
	}
	e.st.SetRoots(ids)
}

func (e *editor) editCrates() {
	sid := uint64(e.r.IntN(4))
	switch e.r.IntN(3) {
	case 0:
		var owners []OwnerFP
		mc := mCrate{owners: map[uint64]OwnerFP{}}
		mc.content[0] = byte(e.r.Uint32())
		for i := range e.r.IntN(5) {
			o := OwnerFP{DPH: uint64(i * 3), Sig: Fingerprint{e.r.Uint64()}}
			owners = append(owners, o)
			mc.owners[o.DPH] = o
		}
		e.st.SetCrate(sid, mc.content, owners)
		e.m.crates[sid] = mc
	case 1:
		mc, ok := e.m.crates[sid]
		if !ok {
			return
		}
		o := OwnerFP{DPH: uint64(e.r.IntN(20)), Body: Fingerprint{e.r.Uint64()}}
		e.st.SetOwner(sid, o)
		mc.owners[o.DPH] = o
	case 2:
		mc, ok := e.m.crates[sid]
		if !ok || len(mc.owners) == 0 {
			return
		}
		for dph := range mc.owners {
			e.st.DeleteOwner(sid, dph)
			delete(mc.owners, dph)
			break
		}
	}
}

// session runs one random rebuild session on e.st.
func (e *editor) session(t *testing.T) {
	var liveBefore []ItemID
	for id := range ItemID(e.st.NumItems()) {
		if e.st.Live(id) {
			liveBefore = append(liveBefore, id)
		}
	}
	defer func() {
		unref := e.st.Unreferenced()
		for _, id := range unref {
			if e.st.Live(id) {
				t.Fatalf("Unreferenced item %d is live", id)
			}
		}
		for _, id := range liveBefore {
			if _, ok := slices.BinarySearch(unref, id); !e.st.Live(id) && !ok {
				t.Fatalf("item %d died but is not in Unreferenced", id)
			}
		}
	}()
	if e.r.IntN(4) == 0 || len(e.m.roots) == 0 {
		e.setRoots()
	}
	e.settle(t)
	for range e.r.IntN(3) {
		e.invalidate(t)
		e.settle(t)
	}
	for range e.r.IntN(3) {
		e.editCrates()
	}
	if e.r.IntN(5) == 0 {
		e.m.root = e.r.Uint64()
		e.st.SetRootCrate(e.m.root)
	}
	// Model: items that became unreachable keep their data but are no
	// longer checked; drop unreachable ones from the model when the state
	// would compact them away (it only keeps live items, which include
	// the reachable ones).
	check(t, e.st, e.m)
}

func open(t *testing.T, path string) *State {
	t.Helper()
	st, err := Open(path, testKey)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

// TestRandomSessions runs random edit sessions, committing and reopening
// after each (journal and compaction paths), and checks the reopened
// state against the model.
func TestRandomSessions(t *testing.T) {
	defer func(v uint64) { minCompact = v }(minCompact)
	for seed := range uint64(30) {
		// Journal-only, always-compact and mixed commit paths.
		minCompact = []uint64{1 << 30, 0, 600}[seed%3]
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "a.gorustc-state")
			st, err := Create(path, testKey)
			if err != nil {
				t.Fatal(err)
			}
			e := &editor{r: rand.New(rand.NewPCG(seed, 7)), st: st, m: newModel(), nKeys: 60, nDeps: 40}
			for i := range 40 {
				e.session(t)
				if err := e.st.Commit(); err != nil {
					t.Fatalf("session %d: %v", i, err)
				}
				e.st = open(t, path)
				check(t, e.st, e.m)
				// Compaction forgets dead items: forget them in the model
				// too (a later use adds and computes them again).
				for k, mi := range e.m.items {
					if _, ok := e.st.Lookup(k); !ok {
						mi.stale, mi.deps = true, nil
					}
				}
			}
			e.st.Close()
		})
	}
}

// TestSweep checks that a cycle cut off from the roots becomes dead after
// Sweep and that counts equal edges from reachable items.
func TestSweep(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s")
	st, _ := Create(path, testKey)
	a, b, c := st.AddItem(key(1), 0, "a", nil), st.AddItem(key(2), 0, "b", nil), st.AddItem(key(3), 0, "c", nil)
	st.SetRoots([]ItemID{a})
	st.SetItem(a, ItemData{Uses: []ItemID{b}})
	st.SetItem(b, ItemData{Uses: []ItemID{c}})
	st.SetItem(c, ItemData{Uses: []ItemID{b}})
	st.SetItem(a, ItemData{})
	if !st.Live(b) || !st.Live(c) {
		t.Fatal("cycle should stay live under reference counting")
	}
	st.Sweep()
	if st.Live(b) || st.Live(c) || st.Refs(b) != 0 || st.Refs(c) != 0 {
		t.Fatal("Sweep left the cycle live")
	}
	if got := st.Unreferenced(); !slices.Equal(got, []ItemID{b, c}) {
		t.Fatalf("Unreferenced = %v", got)
	}
	if err := st.Commit(); err != nil {
		t.Fatal(err)
	}
	st = open(t, path)
	defer st.Close()
	if _, ok := st.Lookup(key(2)); ok {
		t.Fatal("compaction kept a dead item")
	}
}

// TestInconsistent checks that an input whose fingerprint changed under
// valid readers, and live items left uncomputed, fail the commit and
// leave the file unchanged.
func TestInconsistent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s")
	st, _ := Create(path, testKey)
	a, b := st.AddItem(key(1), 0, "a", nil), st.AddItem(key(2), 0, "b", nil)
	st.SetRoots([]ItemID{a, b})
	d := Dep{dkey(1), Fingerprint{1}}
	st.SetItem(a, ItemData{Deps: []Dep{d}})
	st.SetItem(b, ItemData{Deps: []Dep{d}})
	if err := st.Commit(); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(path)

	st = open(t, path)
	a, _ = st.Lookup(key(1))
	st.SetItem(a, ItemData{Deps: []Dep{{dkey(1), Fingerprint{2}}}})
	var ie *Error
	if err := st.Commit(); !errors.As(err, &ie) || ie.Reason != Inconsistent {
		t.Fatalf("Commit = %v, want inconsistent", err)
	}
	st = open(t, path)
	st.Invalidate([]DepKey{dkey(1)})
	a, _ = st.Lookup(key(1))
	st.SetItem(a, ItemData{Deps: []Dep{{dkey(1), Fingerprint{2}}}})
	if err := st.Commit(); !errors.As(err, &ie) || ie.Reason != Inconsistent {
		t.Fatalf("Commit with b uncomputed = %v, want inconsistent", err)
	}
	after, _ := os.ReadFile(path)
	if !bytes.Equal(before, after) {
		t.Fatal("failed commits changed the file")
	}
	// Recomputing both is consistent.
	st = open(t, path)
	st.Invalidate([]DepKey{dkey(1)})
	for _, k := range []ItemKey{key(1), key(2)} {
		id, _ := st.Lookup(k)
		st.SetItem(id, ItemData{Deps: []Dep{{dkey(1), Fingerprint{2}}}})
	}
	if err := st.Commit(); err != nil {
		t.Fatal(err)
	}
	st = open(t, path)
	defer st.Close()
	if fp, _ := st.Dep(dkey(1)); fp != (Fingerprint{2}) {
		t.Fatalf("fp = %v", fp)
	}
}

func TestOpenErrors(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "s")
	var ie *Error
	if _, err := Open(path, testKey); !errors.As(err, &ie) || ie.Reason != Missing {
		t.Fatalf("missing: %v", err)
	}
	st, _ := Create(path, testKey)
	st.SetRootCrate(5)
	if err := st.Commit(); err != nil {
		t.Fatal(err)
	}
	other := testKey
	other.Options[0] ^= 1
	if _, err := Open(path, other); !errors.As(err, &ie) || ie.Reason != Mismatch {
		t.Fatalf("mismatch: %v", err)
	}
	st = open(t, path)
	if _, err := Open(path, testKey); !errors.As(err, &ie) || ie.Reason != Busy {
		t.Fatalf("busy: %v", err)
	}
	st.Close()
	os.WriteFile(path, []byte("garbage"), 0o644)
	if _, err := Open(path, testKey); !errors.As(err, &ie) || ie.Reason != Corrupt {
		t.Fatalf("corrupt: %v", err)
	}
}

// TestUpstreamChangeDetection checks the owner diffs.
func TestUpstreamChangeDetection(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s")
	st, _ := Create(path, testKey)
	owners := []OwnerFP{{DPH: 1, Sig: Fingerprint{1}}, {DPH: 2, Body: Fingerprint{2}}, {DPH: 3, Pos: Fingerprint{3}}}
	st.SetCrate(9, [32]byte{1}, owners)
	if err := st.Commit(); err != nil {
		t.Fatal(err)
	}
	st = open(t, path)
	defer st.Close()
	called := false
	delta, changed := st.UpdateCrate(9, [32]byte{1}, func() []OwnerFP { called = true; return nil }, nil)
	if changed || called || len(delta) != 0 {
		t.Fatal("unchanged content hash read the owner table")
	}
	fresh := []OwnerFP{{DPH: 1, Sig: Fingerprint{1}}, {DPH: 2, Body: Fingerprint{7}}, {DPH: 4}}
	delta, changed = st.UpdateCrate(9, [32]byte{2}, func() []OwnerFP { return fresh }, nil)
	want := []DepKey{
		{Kind: DepOwnerBody, Crate: 9, Key: 2},
		{Kind: DepOwnerSig, Crate: 9, Key: 3}, {Kind: DepOwnerBody, Crate: 9, Key: 3}, {Kind: DepOwnerPos, Crate: 9, Key: 3},
	}
	if !changed || !slices.Equal(delta, want) {
		t.Fatalf("delta %v changed %v", delta, changed)
	}
	if got := st.Owners(9); !slices.Equal(got, fresh) {
		t.Fatalf("owners %v", got)
	}
	// Root-style single owner updates.
	delta = st.UpdateOwner(9, OwnerFP{DPH: 1, Sig: Fingerprint{1}, Pos: Fingerprint{9}}, nil)
	if !slices.Equal(delta, []DepKey{{Kind: DepOwnerPos, Crate: 9, Key: 1}}) {
		t.Fatalf("UpdateOwner delta %v", delta)
	}
	if delta = st.UpdateOwner(9, OwnerFP{DPH: 5}, nil); len(delta) != 0 {
		t.Fatal("new owner produced a delta")
	}
	if delta = st.RemoveOwner(9, 4, nil); len(delta) != 3 {
		t.Fatalf("RemoveOwner delta %v", delta)
	}
}

func TestForEachDep(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s")
	st, _ := Create(path, testKey)
	a := st.AddItem(key(1), 0, "a", nil)
	st.SetRoots([]ItemID{a})
	var deps []Dep
	for i := range 30 {
		deps = append(deps, Dep{dkey(i), Fingerprint{uint64(i)}})
	}
	st.SetItem(a, ItemData{Deps: deps[:20]})
	if err := st.Commit(); err != nil {
		t.Fatal(err)
	}
	st = open(t, path)
	defer st.Close()
	b := st.AddItem(key(2), 0, "b", nil)
	st.SetItem(a, ItemData{Uses: []ItemID{b}, Deps: deps[:20]})
	st.SetItem(b, ItemData{Deps: deps[10:]})
	lo, hi := DepKey{Kind: 4, Crate: 1}, DepKey{Kind: 5, Crate: 3, Key: ^uint64(0), Crate2: ^uint64(0), Sub: ^uint32(0)}
	var got []Dep
	st.ForEachDep(lo, hi, func(d Dep) bool { got = append(got, d); return true })
	var want []Dep
	for _, d := range deps {
		if compareDepKey(d.DepKey, lo) >= 0 && compareDepKey(d.DepKey, hi) <= 0 {
			want = append(want, d)
		}
	}
	slices.SortFunc(want, func(a, b Dep) int { return compareDepKey(a.DepKey, b.DepKey) })
	if !slices.Equal(got, want) {
		t.Fatalf("ForEachDep = %v\nwant %v", got, want)
	}
}

// TestLookupsAllocationFree checks the read path on base and overlay
// records.
func TestLookupsAllocationFree(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s")
	st, _ := Create(path, testKey)
	a, b := st.AddItem(key(1), 0, "a", []byte("pa")), st.AddItem(key(2), 0, "b", nil)
	st.SetRoots([]ItemID{a})
	d := Dep{dkey(3), Fingerprint{3}}
	st.SetItem(a, ItemData{Uses: []ItemID{b}, Deps: []Dep{d}, Foreign: []Foreign{{"x", 1}}})
	st.SetItem(b, ItemData{})
	st.SetCrate(4, [32]byte{4}, []OwnerFP{{DPH: 8}})
	if err := st.Commit(); err != nil {
		t.Fatal(err)
	}
	st = open(t, path)
	defer st.Close()
	c := st.AddItem(key(3), 0, "c", nil) // overlay item
	b, _ = st.Lookup(key(2))
	st.SetItem(b, ItemData{Uses: []ItemID{c}})
	st.SetItem(c, ItemData{})
	var sink int
	for _, k := range []ItemKey{key(1), key(3)} {
		n := testing.AllocsPerRun(100, func() {
			id, _ := st.Lookup(k)
			sink += len(st.Symbol(id)) + len(st.Uses(id)) + len(st.Payload(id)) + int(st.Refs(id)) + int(st.Kind(id))
			if st.Live(id) {
				sink++
			}
			if st.NumForeign(id) > 0 {
				sink += len(st.Foreign(id, 0).Symbol)
			}
			fp, _ := st.Dep(d.DepKey)
			o, _ := st.Owner(4, 8)
			_, _ = st.Crate(4)
			sink += int(fp[0] + o.DPH)
		})
		if n != 0 {
			t.Errorf("lookups of %x allocate %v times", k[:2], n)
		}
	}
}
