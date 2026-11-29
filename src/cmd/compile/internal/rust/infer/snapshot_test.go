package infer

import (
	"fmt"
	"math/rand/v2"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/ty"
)

// stateDump renders every observable table of infcx.
func stateDump(infcx *InferCtxt) string {
	s := fmt.Sprintf("ty=%d int=%d float=%d const=%d\n", infcx.NumTyVars(), infcx.NumIntVars(), infcx.NumFloatVars(), infcx.NumConstVars())
	for i := range infcx.NumTyVars() {
		v := TyVid(i)
		s += fmt.Sprintf("?%d=%v/%v sub=%d origin=%v\n", i, infcx.ShallowResolveTyVar(v), infcx.RootVar(v), infcx.SubUnificationTableRootVar(v), infcx.TypeVarOrigin(v))
	}
	for i := range infcx.NumIntVars() {
		s += fmt.Sprintf("?%di=%v\n", i, infcx.ShallowResolveIntVar(IntVid(i)))
	}
	for i := range infcx.NumFloatVars() {
		s += fmt.Sprintf("?%df=%v\n", i, infcx.ShallowResolveFloatVar(FloatVid(i)))
	}
	for i := range infcx.NumConstVars() {
		s += fmt.Sprintf("?%dc=%v\n", i, infcx.ShallowResolveConstVar(ConstVid(i)))
	}
	for _, o := range infcx.CloneOpaqueTypes() {
		s += fmt.Sprintf("opaque %v%v=%v\n", o.Key.Def, o.Key.Args, o.Hidden.Ty)
	}
	keys := make([]string, 0, len(infcx.projCache.m))
	for k, v := range infcx.projCache.m {
		keys = append(keys, fmt.Sprintf("proj %v=%d/%v/%v", k.Term.Args, v.Kind, v.Term.Value, v.HasComplete))
	}
	sortStrings(keys)
	for _, k := range keys {
		s += k + "\n"
	}
	return s
}

func sortStrings(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}

// mutate changes every table of infcx.
func mutate(t *testing.T, e *testEnv, infcx *InferCtxt, round int) {
	t.Helper()
	x := infcx.NextTyVar(base.Span{Lo: base.Pos(round)})
	y := infcx.NextTyVar(base.Span{})
	i := infcx.NextIntVar()
	f := infcx.NextFloatVar(base.Span{})
	c := infcx.NextConstVar(base.Span{})
	if infcx.NumTyVars() > 2 {
		mustEq(t, infcx, TyVidTy(infcx, 0), e.vecOf(x))
	}
	mustEq(t, infcx, x, ty.NewTup(i, f))
	mustEq(t, infcx, i, ty.Types.U32)
	if _, err := at(infcx).EqConst(DefineOpaqueTypesYes, c, usize(uint64(round))); err != nil {
		t.Fatal(err)
	}
	infcx.SubUnifyTyVidsRaw(TyVid(y.InferTy().Index), TyVid(0))
	op := e.opaque(ty.NewArrayUsize(ty.Types.U8, uint64(round)))
	mustEq(t, infcx, op, e.vecOf(y))
	key := ProjectionCacheKey{Term: ty.AliasTerm{Kind: ty.ProjectionTy, Def: e.item, Args: ty.NewArgsFromTys(x)}}
	pc := infcx.ProjectionCache()
	if _, ok := pc.TryStart(key); ok {
		pc.InsertTerm(key, NormalizedTerm{Value: ty.TypeTerm(ty.Types.Bool)})
	}
	pc.Complete(key, middle.EvaluatedToOk)
	k2 := ProjectionCacheKey{Term: ty.AliasTerm{Kind: ty.ProjectionTy, Def: e.item, Args: ty.NewArgsFromTys(ty.NewArrayUsize(ty.Types.U8, uint64(round)))}}
	if _, ok := pc.TryStart(k2); ok {
		pc.Ambiguous(k2)
	}
}

// TyVidTy returns the type of variable i (test helper).
func TyVidTy(infcx *InferCtxt, i uint32) *ty.Ty { return tyVarTy(i) }

func TestSnapshotNesting(t *testing.T) {
	e := newTestEnv(t)
	infcx := e.infcx()
	infcx.NextTyVar(base.Span{})
	mutate(t, e, infcx, 1)
	s0 := stateDump(infcx)

	outer := infcx.StartSnapshot()
	mutate(t, e, infcx, 2)
	s1 := stateDump(infcx)
	inner := infcx.StartSnapshot()
	mutate(t, e, infcx, 3)
	infcx.RollbackTo(inner)
	if got := stateDump(infcx); got != s1 {
		t.Fatalf("inner rollback:\n%s\nwant\n%s", got, s1)
	}
	inner = infcx.StartSnapshot()
	mutate(t, e, infcx, 4)
	s2 := stateDump(infcx)
	infcx.CommitFrom(inner)
	if got := stateDump(infcx); got != s2 {
		t.Fatal("inner commit changed state")
	}
	infcx.RollbackTo(outer)
	if got := stateDump(infcx); got != s0 {
		t.Fatalf("outer rollback after inner commit:\n%s\nwant\n%s", got, s0)
	}

	outer = infcx.StartSnapshot()
	mutate(t, e, infcx, 5)
	inner = infcx.StartSnapshot()
	mutate(t, e, infcx, 6)
	infcx.CommitFrom(inner)
	s3 := stateDump(infcx)
	infcx.CommitFrom(outer)
	if got := stateDump(infcx); got != s3 || infcx.InSnapshot() {
		t.Fatal("outer commit")
	}
	if len(infcx.tyEq.log) != 0 || len(infcx.projCache.log) != 0 || len(infcx.opaques.log) != 0 {
		t.Fatal("undo logs not cleared after outermost commit")
	}
	// Out-of-order consumption is a bug.
	a := infcx.StartSnapshot()
	b := infcx.StartSnapshot()
	defer func() {
		if r := recover(); r == nil {
			t.Fatal("expected ICE")
		}
		_ = b
	}()
	infcx.RollbackTo(a)
}

func TestProbeLeavesNoTrace(t *testing.T) {
	e := newTestEnv(t)
	infcx := e.infcx()
	infcx.NextTyVar(base.Span{})
	mutate(t, e, infcx, 1)
	before := stateDump(infcx)
	var opaquesAdded bool
	infcx.Probe(func(s Snapshot) {
		mutate(t, e, infcx, 2)
		opaquesAdded = infcx.OpaqueTypesAddedInSnapshot(s)
		start, end := infcx.TyVarsSinceSnapshot(s)
		if end-start != 2 {
			t.Errorf("vars since snapshot %d..%d", start, end)
		}
	})
	if got := stateDump(infcx); got != before {
		t.Fatalf("probe left a trace:\n%s\nwant\n%s", got, before)
	}
	if !opaquesAdded {
		t.Fatal("opaque types added in snapshot")
	}
	n := ProbeValue(infcx, func(Snapshot) int { return infcx.NumTyVars() + len(infcx.NextTyVar(base.Span{}).String()) })
	if n == 0 || stateDump(infcx) != before {
		t.Fatal("ProbeValue")
	}
	v, err := CommitIfOkValue(infcx, func(Snapshot) (*ty.Ty, error) { return infcx.NextTyVar(base.Span{}), nil })
	if err != nil || infcx.NumTyVars() != int(v.InferTy().Index)+1 {
		t.Fatal("CommitIfOkValue")
	}
}

func TestFudgeInferenceIfOk(t *testing.T) {
	e := newTestEnv(t)
	infcx := e.infcx()
	ret := infcx.NextTyVar(base.Span{})
	expected := e.vecOf(ty.NewImmRef(ty.NewSlice(ty.Types.U32)))
	formal := e.vecOf(ret)
	got, err := FudgeInferenceIfOk(infcx, func() (*ty.Ty, error) {
		inner := infcx.NextTyVar(base.Span{Lo: 7})
		if _, err := at(infcx).Eq(DefineOpaqueTypesYes, formal, e.vecOf(ty.NewTup(inner, ret))); err != nil {
			return nil, err
		}
		return ty.NewTup(ret, inner), nil
	})
	if err == nil {
		t.Fatalf("expected mismatch, got %v", got)
	}
	n := infcx.NumTyVars()
	got, err = FudgeInferenceIfOk(infcx, func() (*ty.Ty, error) {
		inner := infcx.NextTyVar(base.Span{Lo: 7})
		if _, err := at(infcx).Eq(DefineOpaqueTypesYes, formal, expected); err != nil {
			return nil, err
		}
		return ty.NewTup(ret, inner, infcx.NextIntVar()), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// ret's binding was rolled back; the result carries it resolved, and
	// the probe's variable was replaced by a fresh one with its origin.
	if infcx.ShallowResolve(ret) != ret {
		t.Fatal("fudge kept the binding")
	}
	f := got.TupleFields()
	if f.At(0) != ty.NewImmRef(ty.NewSlice(ty.Types.U32)) {
		t.Fatalf("fudged %v", got)
	}
	nv := f.At(1)
	if nv.Kind() != ty.Infer || int(nv.InferTy().Index) != n || infcx.TypeVarOrigin(TyVid(nv.InferTy().Index)).Span.Lo != 7 {
		t.Fatalf("fudged var %v (n=%d)", nv, n)
	}
	if iv := f.At(2); iv.Kind() != ty.Infer || iv.InferTy().Kind != ty.IntVar || infcx.NumIntVars() != 1 {
		t.Fatalf("fudged int var %v", iv)
	}
}

// refState is the naive reference: every variable maps to a parent (the
// smallest index of its class is the root) and a binding; snapshots copy
// everything.
type refState struct {
	parent []int
	bind   []*ty.Ty
}

func (r *refState) clone() refState {
	return refState{append([]int(nil), r.parent...), append([]*ty.Ty(nil), r.bind...)}
}

func (r *refState) root(i int) int {
	for r.parent[i] != i {
		i = r.parent[i]
	}
	return i
}

func varIdx(t *ty.Ty) (int, bool) {
	if t.Kind() == ty.Infer && t.InferTy().Kind == ty.TyVar {
		return int(t.InferTy().Index), true
	}
	return 0, false
}

func (r *refState) shallow(t *ty.Ty) *ty.Ty {
	for {
		i, ok := varIdx(t)
		if !ok {
			return t
		}
		rt := r.root(i)
		if r.bind[rt] == nil {
			return ty.NewTyVar(uint32(rt))
		}
		t = r.bind[rt]
	}
}

func (r *refState) deep(t *ty.Ty) *ty.Ty {
	t = r.shallow(t)
	if !t.HasInfer() {
		return t
	}
	return ty.SuperFoldTy(refDeep{r}, t)
}

type refDeep struct{ r *refState }

func (d refDeep) FoldTy(t *ty.Ty) *ty.Ty          { return d.r.deep(t) }
func (d refDeep) FoldConst(c *ty.Const) *ty.Const { return c }

func (r *refState) occurs(root int, t *ty.Ty) bool {
	for a := range r.deep(t).Walk() {
		if x := a.Ty(); x != nil {
			if i, ok := varIdx(x); ok && r.root(i) == root {
				return true
			}
		}
	}
	return false
}

func (r *refState) eq(a, b *ty.Ty) bool {
	a, b = r.shallow(a), r.shallow(b)
	if a == b {
		return true
	}
	ai, aVar := varIdx(a)
	bi, bVar := varIdx(b)
	switch {
	case aVar && bVar:
		ra, rb := r.root(ai), r.root(bi)
		lo, hi := min(ra, rb), max(ra, rb)
		r.parent[hi] = lo
		return true
	case aVar:
		if r.occurs(r.root(ai), b) {
			return false
		}
		r.bind[r.root(ai)] = b
		return true
	case bVar:
		return r.eq(b, a)
	}
	if a.Kind() != b.Kind() {
		return false
	}
	switch a.Kind() {
	case ty.Adt:
		if a.DefId() != b.DefId() {
			return false
		}
		for i := range a.Args().Len() {
			if !r.eq(a.Args().TypeAt(i), b.Args().TypeAt(i)) {
				return false
			}
		}
		return true
	case ty.Tuple:
		as, bs := a.TupleFields().Slice(), b.TupleFields().Slice()
		if len(as) != len(bs) {
			return false
		}
		for i := range as {
			if !r.eq(as[i], bs[i]) {
				return false
			}
		}
		return true
	}
	return false
}

// TestRandomizedAgainstReference runs random unification scripts with
// random snapshot nesting and compares every variable's resolution with
// the naive reference after each step.
func TestRandomizedAgainstReference(t *testing.T) {
	e := newTestEnv(t)
	for seed := int64(1); seed <= 300; seed++ {
		rng := rand.New(rand.NewPCG(uint64(seed), 0))
		infcx := e.infcx()
		var ref refState
		type frame struct {
			s   Snapshot
			ref refState
		}
		var stack []frame
		randTy := func(depth int) *ty.Ty {
			var gen func(d int) *ty.Ty
			gen = func(d int) *ty.Ty {
				n := len(ref.parent)
				k := rng.IntN(6)
				if d <= 0 && k >= 3 {
					k = rng.IntN(3)
				}
				switch {
				case k == 0 && n > 0:
					return ty.NewTyVar(uint32(rng.IntN(n)))
				case k == 1:
					return ty.Types.I32
				case k == 2:
					return ty.Types.U8
				case k == 3:
					return e.vecOf(gen(d - 1))
				case k == 4:
					return ty.NewTup(gen(d-1), gen(d-1))
				}
				return e.pairOf(gen(d-1), gen(d-1))
			}
			return gen(depth)
		}
		for step := range 120 {
			switch op := rng.IntN(10); {
			case op <= 1 || len(ref.parent) < 2:
				infcx.NextTyVar(base.Span{})
				ref.parent = append(ref.parent, len(ref.parent))
				ref.bind = append(ref.bind, nil)
			case op <= 5:
				a, b := randTy(2), randTy(2)
				saved := ref.clone()
				refOK := ref.eq(a, b)
				if !refOK {
					ref = saved
				}
				err := infcx.CommitIfOk(func(Snapshot) error {
					_, err := at(infcx).Eq(DefineOpaqueTypesYes, a, b)
					return err
				})
				if (err == nil) != refOK {
					t.Fatalf("seed %d step %d: Eq(%v, %v) err=%v, reference ok=%v", seed, step, a, b, err, refOK)
				}
			case op == 6 && len(stack) < 4:
				stack = append(stack, frame{infcx.StartSnapshot(), ref.clone()})
			case op == 7 && len(stack) > 0:
				f := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				infcx.RollbackTo(f.s)
				ref = f.ref
			case op == 8 && len(stack) > 0:
				f := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				infcx.CommitFrom(f.s)
			}
			if infcx.NumTyVars() != len(ref.parent) {
				t.Fatalf("seed %d step %d: %d vars, reference %d", seed, step, infcx.NumTyVars(), len(ref.parent))
			}
			for i := range ref.parent {
				v := ty.NewTyVar(uint32(i))
				got := ResolveVarsIfPossible(infcx, v)
				want := ref.deep(v)
				if got != want {
					t.Fatalf("seed %d step %d: ?%d resolves to %v, reference %v", seed, step, i, got, want)
				}
			}
		}
		for len(stack) > 0 {
			infcx.RollbackTo(stack[len(stack)-1].s)
			stack = stack[:len(stack)-1]
		}
	}
}

// BenchmarkUnifyLargeTypes unifies two identical-shape types of ~1000
// nodes, one with variables at the leaves.
func BenchmarkUnifyLargeTypes(b *testing.B) {
	e := newTestEnv(b)
	var build func(d int, leaf func() *ty.Ty) *ty.Ty
	build = func(d int, leaf func() *ty.Ty) *ty.Ty {
		if d == 0 {
			return leaf()
		}
		return e.pairOf(build(d-1, leaf), ty.NewTup(build(d-1, leaf), ty.Types.Bool))
	}
	concrete := build(9, func() *ty.Ty { return ty.Types.I32 })
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		b.StopTimer()
		infcx := e.infcx()
		pattern := build(9, func() *ty.Ty { return infcx.NextTyVar(base.Span{}) })
		b.StartTimer()
		if _, err := at(infcx).Eq(DefineOpaqueTypesYes, pattern, concrete); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkUnifyIdentical relates two identical interned types.
func BenchmarkUnifyIdentical(b *testing.B) {
	e := newTestEnv(b)
	infcx := e.infcx()
	x := infcx.NextTyVar(base.Span{})
	t := e.pairOf(e.vecOf(x), ty.NewTup(ty.Types.I32, x))
	b.ReportAllocs()
	for range b.N {
		if _, err := at(infcx).Eq(DefineOpaqueTypesYes, t, t); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkShallowResolve resolves a non-variable and a bound variable.
func BenchmarkShallowResolve(b *testing.B) {
	e := newTestEnv(b)
	infcx := e.infcx()
	x := infcx.NextTyVar(base.Span{})
	mustEq(&testing.T{}, infcx, x, ty.Types.U8)
	v := e.vecOf(ty.Types.U8)
	b.ReportAllocs()
	for range b.N {
		if infcx.ShallowResolve(v) != v || infcx.ShallowResolve(x) != ty.Types.U8 {
			b.Fatal("resolve")
		}
	}
}

// BenchmarkSnapshotRollback1000 binds 1,000 variables inside a snapshot and
// rolls back.
func BenchmarkSnapshotRollback1000(b *testing.B) {
	e := newTestEnv(b)
	infcx := e.infcx()
	vars := make([]*ty.Ty, 1000)
	for i := range vars {
		vars[i] = infcx.NextTyVar(base.Span{})
	}
	cause := DummyCause()
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		s := infcx.StartSnapshot()
		for i, v := range vars {
			if i%2 == 0 {
				infcx.EquateTyVidsRaw(TyVid(i), TyVid(i+1))
			} else {
				if _, err := infcx.At(cause, ty.EmptyParamEnv).Eq(DefineOpaqueTypesYes, v, ty.Types.U32); err != nil {
					b.Fatal(err)
				}
			}
		}
		infcx.RollbackTo(s)
	}
}
