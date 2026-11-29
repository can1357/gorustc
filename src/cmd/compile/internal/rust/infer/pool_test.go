package infer

import (
	"strings"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/ty"
)

func TestReleaseReuse(t *testing.T) {
	e := newTestEnv(t)
	for round := range 3 {
		infcx := e.infcx()
		if infcx.NumTyVars() != 0 || infcx.NumIntVars() != 0 || infcx.NumConstVars() != 0 || infcx.HasOpaqueTypesInStorage() ||
			infcx.SelectionCache.Len() != 0 || len(infcx.projCache.m) != 0 || infcx.View() != ty.ViewOf(e.body) {
			t.Fatalf("round %d: reused context not reset", round)
		}
		mutate(t, e, infcx, round+1)
		infcx.SelectionCache.Insert(SelectionCacheKey{Predicate: ty.AmbiguousPredicate}, 1)
		x := infcx.NextTyVar(base.Span{})
		if FreshenNew(infcx, x) != freshTy(ty.FreshTy, 0) {
			t.Fatal("FreshenNew")
		}
		infcx.Release()
	}
	pa := NewBuilder(e.tcx).Build(ty.PostAnalysis)
	if pa.CanDefineOpaqueTy(e.opq) || len(pa.DefiningOpaqueTypes()) != 0 {
		t.Fatal("defining opaques leaked through the pool")
	}
	// Releasing with open snapshots (a panic unwinding through a probe)
	// discards them; releasing twice is a bug.
	pa.StartSnapshot()
	pa.NextTyVar(base.Span{})
	pa.Release()
	defer func() {
		if recover() == nil {
			t.Fatal("double release not detected")
		}
	}()
	pa.Release()
}

func TestForkCopyOnWrite(t *testing.T) {
	e := newTestEnv(t)
	parent := e.infcx()
	parent.NextTyVar(base.Span{})
	mutate(t, e, parent, 1)
	parent.SelectionCache.Insert(SelectionCacheKey{Predicate: ty.AmbiguousPredicate}, 1)
	before := stateDump(parent)
	child := parent.Fork()
	if stateDump(child) != before || child.SelectionCache.Len() != 1 {
		t.Fatal("fork differs from parent")
	}
	// Writes on the child are invisible to the parent.
	mutate(t, e, child, 2)
	child.SelectionCache.Insert(SelectionCacheKey{Predicate: ty.AmbiguousPredicate, ParamEnv: ty.EmptyParamEnv}, 2)
	child.ProjectionCache().Clear()
	child.TakeOpaqueTypes()
	if got := stateDump(parent); got != before {
		t.Fatalf("child write leaked:\n%s\nwant\n%s", got, before)
	}
	childState := stateDump(child)
	// Writes on the parent are invisible to the child, including in
	// snapshots and rollbacks.
	s := parent.StartSnapshot()
	mutate(t, e, parent, 3)
	parent.RollbackTo(s)
	mutate(t, e, parent, 4)
	if got := stateDump(child); got != childState {
		t.Fatalf("parent write leaked into child:\n%s\nwant\n%s", got, childState)
	}
	// Releasing the child does not disturb the parent's shared storage.
	parentState := stateDump(parent)
	child.Release()
	c2 := e.infcx()
	mutate(t, e, c2, 5)
	if stateDump(parent) != parentState {
		t.Fatal("released fork storage reused while shared")
	}
}

func TestFreshenerManyVars(t *testing.T) {
	e := newTestEnv(t)
	infcx := e.infcx()
	var vs []*ty.Ty
	for range 3 * linearLimit {
		vs = append(vs, infcx.NextTyVar(base.Span{}))
	}
	// Repeat every variable; fresh numbering follows first occurrence.
	all := append(append([]*ty.Ty(nil), vs...), vs...)
	got := Freshen(NewTypeFreshener(infcx), ty.NewTup(all...)).TupleFields().Slice()
	for i := range vs {
		if got[i] != freshTy(ty.FreshTy, uint32(i)) || got[i+len(vs)] != got[i] {
			t.Fatalf("fresh %d = %v / %v", i, got[i], got[i+len(vs)])
		}
	}
	if FreshenNew(infcx, ty.NewTup(all...)) != ty.NewTup(got...) {
		t.Fatal("FreshenNew differs")
	}
}

// TestAllocationFree checks the per-body hot paths allocate nothing once
// the pool is warm: building and releasing a context with variables,
// relating identical-shape types, probing, freshening and resolving.
func TestAllocationFree(t *testing.T) {
	if raceEnabled {
		t.Skip("sync.Pool drops objects at random under the race detector")
	}
	e := newTestEnv(t)
	concrete := e.pairOf(ty.Types.I32, e.vecOf(ty.Types.U8))
	run := func() {
		infcx := NewBuilder(e.tcx).WithDefiningOpaqueTypes(nil).Build(ty.TypeckFor(e.body))
		x, y := infcx.NextTyVar(base.Span{}), infcx.NextTyVar(base.Span{})
		pattern := e.pairOf(x, e.vecOf(y))
		infcx.Probe(func(Snapshot) {
			if _, err := at(infcx).Eq(DefineOpaqueTypesYes, pattern, concrete); err != nil {
				t.Fatal(err)
			}
		})
		fudged, err := FudgeInferenceIfOk(infcx, func() (*ty.Ty, error) {
			z := infcx.NextTyVar(base.Span{})
			_, err := at(infcx).Eq(DefineOpaqueTypesYes, x, ty.Types.I32)
			return ty.NewTup(x, z), err
		})
		if err != nil || fudged.TupleFields().At(0) != ty.Types.I32 || fudged.TupleFields().At(1).Kind() != ty.Infer {
			t.Fatalf("fudge %v %v", fudged, err)
		}
		if FreshenNew(infcx, pattern) != e.pairOf(freshTy(ty.FreshTy, 0), e.vecOf(freshTy(ty.FreshTy, 1))) {
			t.Fatal("freshen")
		}
		if _, err := at(infcx).Eq(DefineOpaqueTypesYes, pattern, concrete); err != nil {
			t.Fatal(err)
		}
		if ResolveVarsIfPossible(infcx, pattern) != concrete {
			t.Fatal("resolve")
		}
		if r, err := FullyResolve(infcx, pattern); err != nil || r != concrete {
			t.Fatal("fully resolve")
		}
		infcx.Release()
	}
	run()
	if n := testing.AllocsPerRun(100, run); n != 0 {
		t.Fatalf("%v allocations per context", n)
	}
}

func TestEpoch(t *testing.T) {
	e := newTestEnv(t)
	infcx := e.infcx()
	defer infcx.Release()
	x, y := infcx.NextTyVar(base.Span{}), infcx.NextTyVar(base.Span{})
	i := infcx.NextIntVar()
	c := infcx.NextConstVar(base.Span{})
	ep := infcx.Epoch()
	// Reads, path compression, new variables and sub-unification do not
	// count.
	infcx.ShallowResolve(x)
	ResolveVarsIfPossible(infcx, e.pairOf(x, y))
	FreshenNew(infcx, e.pairOf(x, i))
	infcx.NextTyVar(base.Span{})
	infcx.SubUnifyTyVidsRaw(TyVid(x.InferTy().Index), TyVid(y.InferTy().Index))
	if _, err := at(infcx).Eq(DefineOpaqueTypesYes, e.vecOf(x), e.vecOf(x)); err != nil {
		t.Fatal(err)
	}
	if infcx.Epoch() != ep {
		t.Fatal("epoch changed without a variable change")
	}
	steps := []func(){
		func() { mustEq(t, infcx, x, y) },
		func() { mustEq(t, infcx, y, ty.Types.Bool) },
		func() { mustEq(t, infcx, i, ty.Types.U8) },
		func() {
			if _, err := at(infcx).EqConst(DefineOpaqueTypesYes, c, usize(1)); err != nil {
				t.Fatal(err)
			}
		},
		func() { mustEq(t, infcx, e.opaque(ty.Types.U8), ty.Types.I32) },
		// A rolled-back binding still counts (spurious change is allowed).
		func() {
			infcx.Probe(func(Snapshot) { mustEq(t, infcx, infcx.NextTyVar(base.Span{}), ty.Types.Char) })
		},
	}
	for n, step := range steps {
		before := infcx.Epoch()
		step()
		if infcx.Epoch() <= before {
			t.Fatalf("step %d did not advance the epoch", n)
		}
	}
}

func TestNewTypeFreshenerSlab(t *testing.T) {
	e := newTestEnv(t)
	run := func() {
		infcx := e.infcx()
		x := infcx.NextTyVar(base.Span{})
		var fs []*TypeFreshener
		for range 3 * freshenerChunk {
			f := NewTypeFreshener(infcx)
			if Freshen(f, e.vecOf(x)) != e.vecOf(freshTy(ty.FreshTy, 0)) {
				t.Fatal("freshen")
			}
			fs = append(fs, f)
		}
		// Fresheners handed out earlier stay valid and independent.
		y := infcx.NextTyVar(base.Span{})
		if Freshen(fs[0], ty.NewTup(y, x)) != ty.NewTup(freshTy(ty.FreshTy, 1), freshTy(ty.FreshTy, 0)) {
			t.Fatal("first freshener lost its state")
		}
		infcx.Release()
	}
	run()
	if raceEnabled {
		return
	}
	var fs [3 * freshenerChunk]*TypeFreshener
	n := testing.AllocsPerRun(50, func() {
		infcx := NewBuilder(e.tcx).Build(ty.PostAnalysis)
		for i := range fs {
			fs[i] = NewTypeFreshener(infcx)
		}
		infcx.Release()
	})
	if n != 0 {
		t.Fatalf("%v allocations per context", n)
	}
}

func TestPoisonMode(t *testing.T) {
	e := newTestEnv(t)
	old := poisonMode
	poisonMode = true
	defer func() { poisonMode = old }()
	expectPoison := func(name string, f func()) {
		t.Helper()
		defer func() {
			r := recover()
			ice, ok := r.(*base.ICE)
			if !ok || !strings.Contains(ice.Msg, "use of a released inference context") || !strings.Contains(ice.Msg, "released at") {
				t.Fatalf("%s: expected a poison report, got %v", name, r)
			}
		}()
		f()
	}
	for _, c := range []struct {
		name string
		use  func(infcx *InferCtxt, x *ty.Ty, f *TypeFreshener)
	}{
		{"shallow resolve", func(infcx *InferCtxt, x *ty.Ty, _ *TypeFreshener) { infcx.ShallowResolve(x) }},
		{"new variable", func(infcx *InferCtxt, _ *ty.Ty, _ *TypeFreshener) { infcx.NextTyVar(base.Span{}) }},
		{"snapshot", func(infcx *InferCtxt, _ *ty.Ty, _ *TypeFreshener) { infcx.StartSnapshot() }},
		{"relate", func(infcx *InferCtxt, x *ty.Ty, _ *TypeFreshener) { at(infcx).Eq(DefineOpaqueTypesYes, x, ty.Types.U8) }},
		{"slab freshener", func(_ *InferCtxt, x *ty.Ty, f *TypeFreshener) { Freshen(f, ty.Types.U8) }},
		{"slab freshener retargeted", func(_ *InferCtxt, x *ty.Ty, f *TypeFreshener) { f.Init(e.infcx()) }},
		{"scratch freshener", func(infcx *InferCtxt, x *ty.Ty, _ *TypeFreshener) { FreshenNew(infcx, x) }},
		{"resolve", func(infcx *InferCtxt, x *ty.Ty, _ *TypeFreshener) { ResolveVarsIfPossible(infcx, x) }},
		{"projection cache", func(infcx *InferCtxt, _ *ty.Ty, _ *TypeFreshener) { infcx.ProjectionCache().Get(ProjectionCacheKey{}) }},
		{"double release", func(infcx *InferCtxt, _ *ty.Ty, _ *TypeFreshener) { infcx.Release() }},
	} {
		infcx := e.infcx()
		x := infcx.NextTyVar(base.Span{})
		f := NewTypeFreshener(infcx)
		infcx.Release()
		expectPoison(c.name, func() { c.use(infcx, x, f) })
	}
}
