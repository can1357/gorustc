package middle

import (
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/thir"
	"cmd/compile/internal/rust/ty"
)

// docExampleTree builds the scope tree of rustc's documented example (see
// rustc_middle/src/middle/region.rs):
//
//	let a = f().g( 'b: { let x = d(); let y = d(); x.h(y)  }   ) ;
//
// Local ids: outer block 100, the let statement 1 (M1), f() 2 (M2),
// f().g(..) 3 (M3), block 'b 4 (M4), `let x` 5 (M5) with d() 6, `let y` 8
// (M8) with d() 9, the tail x.h(y) 11, bindings x 20 and y 21.
func docExampleTree() *ScopeTree {
	t := NewScopeTree(hir.HirId{Owner: base.DefId{Krate: 0, Index: 7}, Local: 100})
	node := thir.NodeScope
	dest := func(id hir.ItemLocalId) thir.Scope { return thir.MakeScope(id, thir.ScopeDestruction) }
	rec := func(c, p thir.Scope) { t.RecordScopeParent(c, p, true) }
	rec(dest(1), node(100))                                   // D12
	rec(node(1), dest(1))                                     // M1
	rec(node(3), node(1))                                     // M3
	rec(node(2), node(3))                                     // M2
	rec(dest(4), node(3))                                     // D11
	rec(node(4), dest(4))                                     // M4
	rec(dest(5), node(4))                                     // D6
	rec(node(5), dest(5))                                     // M5
	rec(node(6), node(5))                                     // d()
	rec(thir.RemainderScope(4, 0), node(4))                   // R7
	rec(dest(8), thir.RemainderScope(4, 0))                   // D9
	rec(node(8), dest(8))                                     // M8
	rec(node(9), node(8))                                     // d()
	rec(thir.RemainderScope(4, 1), thir.RemainderScope(4, 0)) // R10
	rec(node(11), thir.RemainderScope(4, 1))
	t.RecordScopeParent(node(100), thir.Scope{}, false)
	t.RecordVarScope(20, thir.RemainderScope(4, 0))
	t.RecordVarScope(21, thir.RemainderScope(4, 1))
	return t
}

func TestScopeTreeDocExample(t *testing.T) {
	tree := docExampleTree()
	temps := []struct {
		expr hir.ItemLocalId
		want thir.Scope
	}{
		{6, thir.NodeScope(5)},  // temporaries of `let x = d()` die at the end of M5 (D6)
		{9, thir.NodeScope(8)},  // ... and of `let y = d()` at the end of M8 (D9)
		{2, thir.NodeScope(1)},  // f() lives until the end of the whole statement (D12)
		{11, thir.NodeScope(4)}, // the tail's temporaries die with the block (D11)
		{3, thir.NodeScope(1)},
	}
	for _, c := range temps {
		got, ok := tree.TemporaryScope(c.expr)
		if !ok || got != c.want {
			t.Errorf("TemporaryScope(%d) = %v, %v; want %v", c.expr, got, ok, c.want)
		}
	}
	if s, ok := tree.VarScope(20); !ok || s != thir.RemainderScope(4, 0) {
		t.Errorf("VarScope(x) = %v", s)
	}
	if s, ok := tree.VarScope(21); !ok || s.String() != "Remainder { block: 4, first_statement_index: 1}" {
		t.Errorf("VarScope(y) = %v", s)
	}
	if _, ok := tree.VarScope(99); ok {
		t.Error("VarScope of unknown var")
	}
	if p, ok := tree.OptEnclScope(thir.NodeScope(4)); !ok || p.String() != "Destruction(4)" {
		t.Errorf("OptEnclScope(M4) = %v", p)
	}
	if _, ok := tree.OptEnclScope(thir.NodeScope(100)); ok {
		t.Error("root has a parent")
	}
	if !tree.IsSubscopeOf(thir.NodeScope(9), thir.NodeScope(4)) || !tree.IsSubscopeOf(thir.NodeScope(9), thir.RemainderScope(4, 0)) {
		t.Error("d() of `let y` should be inside 'b and R7")
	}
	if tree.IsSubscopeOf(thir.NodeScope(6), thir.RemainderScope(4, 0)) {
		t.Error("the initializer of `let x` is not inside its own remainder scope")
	}
	if tree.IsSubscopeOf(thir.NodeScope(2), thir.NodeScope(4)) || !tree.IsSubscopeOf(thir.NodeScope(4), thir.NodeScope(4)) {
		t.Error("IsSubscopeOf")
	}
	if id, ok := tree.ScopeHirId(thir.NodeScope(5)); !ok || id.Local != 5 || id.Owner.Index != 7 {
		t.Errorf("ScopeHirId = %v", id)
	}
	msg := mustICE(t, func() { tree.TemporaryScope(100) })
	if msg != "middle: no enclosing temporary scope for Node(100)" {
		t.Errorf("ICE %q", msg)
	}
}

func TestScopeTreeExtendedAndRescope(t *testing.T) {
	tree := docExampleTree()
	// `let r = &temp();` style extension: temporaries of 30 live in R7.
	tree.RecordExtendedTempScope(30, thir.RemainderScope(4, 0), true)
	tree.RecordScopeParent(thir.NodeScope(30), thir.NodeScope(5), true)
	if s, ok := tree.TemporaryScope(30); !ok || s != thir.RemainderScope(4, 0) {
		t.Errorf("extended TemporaryScope = %v %v", s, ok)
	}
	// Extended by a const/static: never dropped.
	tree.RecordExtendedTempScope(31, thir.Scope{}, false)
	if _, ok := tree.TemporaryScope(31); ok {
		t.Error("const-extended temporary has a scope")
	}
	// Edition 2024 if-let rescoping and match guards end temporaries at the
	// rescope scope itself.
	rescope := thir.MakeScope(40, thir.ScopeIfThenRescope)
	tree.RecordScopeParent(rescope, thir.NodeScope(11), true)
	tree.RecordScopeParent(thir.NodeScope(41), rescope, true)
	tree.RecordScopeParent(thir.NodeScope(42), thir.NodeScope(41), true)
	if s, _ := tree.TemporaryScope(42); s != rescope || s.String() != "IfThen[edition2024](40)" {
		t.Errorf("rescope TemporaryScope = %v", s)
	}
	guard := thir.MakeScope(50, thir.ScopeMatchGuard)
	tree.RecordScopeParent(guard, thir.NodeScope(11), true)
	tree.RecordScopeParent(thir.NodeScope(51), guard, true)
	if s, _ := tree.TemporaryScope(51); s != guard {
		t.Errorf("guard TemporaryScope = %v", s)
	}
	// IfThen (pre-2024) is transparent.
	ifThen := thir.MakeScope(60, thir.ScopeIfThen)
	tree.RecordScopeParent(ifThen, thir.NodeScope(11), true)
	tree.RecordScopeParent(thir.NodeScope(61), ifThen, true)
	if s, _ := tree.TemporaryScope(61); s != thir.NodeScope(4) {
		t.Errorf("IfThen TemporaryScope = %v", s)
	}
	mustICE(t, func() { tree.RecordScopeParent(thir.NodeScope(61), ifThen, true) })
	mustICE(t, func() { tree.RecordVarScope(5, thir.NodeScope(5)) })
}

func TestScopeStrings(t *testing.T) {
	want := map[thir.Scope]string{
		thir.NodeScope(3):                          "Node(3)",
		thir.MakeScope(3, thir.ScopeCallSite):      "CallSite(3)",
		thir.MakeScope(3, thir.ScopeArguments):     "Arguments(3)",
		thir.MakeScope(3, thir.ScopeDestruction):   "Destruction(3)",
		thir.MakeScope(3, thir.ScopeIfThen):        "IfThen(3)",
		thir.MakeScope(3, thir.ScopeIfThenRescope): "IfThen[edition2024](3)",
		thir.MakeScope(3, thir.ScopeMatchGuard):    "MatchGuard(3)",
		thir.RemainderScope(3, 2):                  "Remainder { block: 3, first_statement_index: 2}",
	}
	for s, w := range want {
		if s.String() != w {
			t.Errorf("%#v.String() = %q, want %q", s, s.String(), w)
		}
	}
}

func TestTypeckQueries(t *testing.T) {
	tcx := newTestCtxt("app")
	root := tcx.CreateCrateRoot(0, base.Span{})
	fn := tcx.CreateDef(root, ty.DefPathData{Kind: ty.DPValueNs, Name: "f"}, DefData{Kind: base.DefFn})
	clo := tcx.CreateDef(fn, ty.DefPathData{Kind: ty.DPClosure}, DefData{Kind: base.DefClosure})
	inner := tcx.CreateDef(clo, ty.DefPathData{Kind: ty.DPClosure}, DefData{Kind: base.DefClosure})

	calls := 0
	TypeckRootQuery.ProvideFor(tcx, func(tcx *Ctxt, def base.DefId) *ty.TypeckResults {
		calls++
		if def != fn {
			t.Errorf("typeck_root(%v) not redirected", def)
		}
		r := ty.NewTypeckResults(def)
		var l ty.RootVariableMinCaptureList
		v := hir.HirId{Owner: fn, Local: 3}
		l.Set(v, []ty.CapturedPlace{{
			VarIdent: base.Ident{Name: "x"},
			Place:    ty.HirPlace{BaseTy: ty.Types.I32, Base: ty.HirPlaceBase{Kind: ty.PlaceUpvar, Upvar: ty.NewUpvarId(v, clo)}},
			Info:     ty.CaptureInfo{CaptureKindExprId: hir.InvalidHirId, PathExprId: hir.InvalidHirId, CaptureKind: ty.ByRefCapture(ty.BorrowImmutable)},
		}})
		r.SetClosureMinCaptures(clo, &l)
		r.Freeze()
		return r
	})
	if tcx.Typeck(clo) != tcx.Typeck(fn) || tcx.Typeck(inner) != tcx.Typeck(fn) || calls != 1 {
		t.Fatalf("typeck redirection: calls=%d", calls)
	}
	caps := tcx.ClosureCaptures(clo)
	if len(caps) != 1 || caps[0].ToString() != "x" || !caps[0].IsByRef() {
		t.Fatalf("ClosureCaptures = %v", caps)
	}
	if tcx.ClosureCaptures(fn) != nil || len(tcx.ClosureCaptures(inner)) != 0 {
		t.Fatal("captures of non-capturing defs")
	}

	scopeCalls := 0
	RegionScopeTreeQuery.ProvideFor(tcx, func(tcx *Ctxt, def base.DefId) *ScopeTree {
		scopeCalls++
		return NewScopeTree(hir.HirId{Owner: def, Local: 1})
	})
	// Per body and not memoized: freed with the THIR.
	if tcx.RegionScopeTree(clo).RootBody.Owner != clo || tcx.RegionScopeTree(clo) == nil || scopeCalls != 2 {
		t.Fatal("region_scope_tree is not per body and unmemoized")
	}

	thirCalls := 0
	ThirBodyQuery.ProvideFor(tcx, func(tcx *Ctxt, def base.DefId) ThirBody {
		thirCalls++
		th := thir.New(thir.BodyTy{Kind: thir.BodyConst, Ty: ty.Types.Unit})
		e := th.PushExpr(thir.Expr{Kind: &thir.ExprTuple{}, Ty: ty.Types.Unit})
		return ThirBody{Thir: th, Expr: e}
	})
	a, b := tcx.ThirBody(fn), tcx.ThirBody(fn)
	if thirCalls != 2 || a.Thir == b.Thir || a.Expr != 0 {
		t.Fatalf("thir_body must not be memoized: calls=%d", thirCalls)
	}
	ThirBodyQuery.ProvideFor(tcx, func(tcx *Ctxt, def base.DefId) ThirBody { return tcx.ThirBody(def) })
	if msg := mustICE(t, func() { tcx.ThirBody(clo) }); msg == "" {
		t.Fatal("thir_body cycle not detected")
	}
}

// TestScopeTreeDense checks the dense storage: ids recorded out of order
// (re-basing below the first id), all scope kinds, variable scopes and
// extended temporaries with and without a scope.
func TestScopeTreeDense(t *testing.T) {
	tr := NewScopeTree(hir.HirId{Local: 50})
	node := thir.NodeScope
	tr.RecordScopeParent(node(40), thir.MakeScope(40, thir.ScopeDestruction), true)
	tr.RecordScopeParent(thir.MakeScope(40, thir.ScopeDestruction), thir.MakeScope(50, thir.ScopeArguments), true)
	tr.RecordScopeParent(node(3), node(40), true)
	tr.RecordScopeParent(thir.RemainderScope(3, 1), node(3), true)
	tr.RecordScopeParent(node(90), thir.RemainderScope(3, 1), true)
	tr.RecordScopeParent(node(7), node(3), false)
	tr.RecordVarScope(5, thir.RemainderScope(3, 1))
	tr.RecordExtendedTempScope(90, node(3), true)
	tr.RecordExtendedTempScope(91, thir.Scope{}, false)
	for _, c := range []struct {
		child, parent thir.Scope
		ok            bool
	}{
		{node(40), thir.MakeScope(40, thir.ScopeDestruction), true},
		{thir.MakeScope(40, thir.ScopeDestruction), thir.MakeScope(50, thir.ScopeArguments), true},
		{node(3), node(40), true},
		{thir.RemainderScope(3, 1), node(3), true},
		{node(90), thir.RemainderScope(3, 1), true},
		{node(7), thir.Scope{}, false},
		{node(1000), thir.Scope{}, false},
		{thir.MakeScope(50, thir.ScopeCallSite), thir.Scope{}, false},
	} {
		if got, ok := tr.OptEnclScope(c.child); ok != c.ok || got != c.parent {
			t.Errorf("parent of %v = %v %v", c.child, got, ok)
		}
	}
	if s, ok := tr.VarScope(5); !ok || s != thir.RemainderScope(3, 1) {
		t.Errorf("var scope %v %v", s, ok)
	}
	if _, ok := tr.VarScope(3); ok {
		t.Error("var scope of a non-variable")
	}
	if s, ok := tr.TemporaryScope(90); !ok || s != node(3) {
		t.Errorf("extended temp %v %v", s, ok)
	}
	if _, ok := tr.TemporaryScope(91); ok {
		t.Error("never-dropped temporary has a scope")
	}
	if s, ok := tr.TemporaryScope(40); !ok || s != node(40) {
		t.Errorf("default temp scope %v %v", s, ok)
	}
	if !tr.IsSubscopeOf(node(90), node(40)) || tr.IsSubscopeOf(node(40), node(90)) {
		t.Error("IsSubscopeOf")
	}
}
