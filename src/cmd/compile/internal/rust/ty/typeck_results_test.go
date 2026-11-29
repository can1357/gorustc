package ty

import (
	"slices"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
)

var tcOwner = def(0, 40)

func hid(local uint32) hir.HirId { return hir.HirId{Owner: tcOwner, Local: hir.ItemLocalId(local)} }

// buildTypeckResults fills every table the way writeback would.
func buildTypeckResults(t *testing.T) *TypeckResults {
	t.Helper()
	r := NewTypeckResults(tcOwner)
	r.NodeTypes().Insert(hid(1), Types.I32)
	r.NodeTypes().Insert(hid(2), Types.Unit) // zero-ish values are real entries
	r.NodeTypes().Insert(hid(100_000), Types.Bool)
	r.NodeArgsTable().Insert(hid(3), NewArgsFromTys(Types.U8))
	r.NodeArgsTable().Insert(hid(4), GenericArgs{})

	vecLike := NewAdt(testAdt, GenericArgs{})
	r.Adjustments().Insert(hid(5), []Adjustment{
		{Kind: AdjustOverloadedDeref(Immut, base.Span{Lo: 7, Hi: 9}), Target: NewImmRef(Types.Str)},
		{Kind: AdjustBuiltinDeref, Target: Types.Str},
		{Kind: AdjustBorrowOf(AutoBorrow{Kind: AutoBorrowRef, RefMutbl: NewAutoBorrowMutability(Mut, true)}), Target: NewMutRef(Types.Str)},
	})
	r.Adjustments().Insert(hid(6), []Adjustment{
		{Kind: AdjustBorrowOf(AutoBorrow{Kind: AutoBorrowRef}), Target: NewImmRef(NewArrayUsize(Types.U8, 4))},
		{Kind: AdjustPointerOf(PointerCoercion{Kind: Unsize}), Target: NewImmRef(NewSlice(Types.U8))},
	})
	r.NodeTypes().Insert(hid(5), vecLike)

	r.TypeDependentDefs().Insert(hid(7), TypeDependentDef{Kind: hir.Kind(base.DefAssocFn), DefId: def(0, 41)})
	r.TypeDependentDefs().Insert(hid(8), TypeDependentDef{Kind: hir.Kind(base.DefAssocConst), DefId: def(0, 42)})
	r.TypeDependentDefs().Insert(hid(9), TypeDependentDef{Kind: hir.Kind(base.DefAssocFn), DefId: def(0, 43)})
	r.FieldIndices().Insert(hid(10), 2)
	r.PatBindingModes().Insert(hid(11), hir.BindingRefMut)
	r.PatBindingModes().Insert(hid(12), hir.BindingNone)
	r.PatAdjustments().Insert(hid(13), []PatAdjustment{{Kind: PatBuiltinDeref, Source: NewImmRef(NewImmRef(Types.I32))}, {Kind: PatBuiltinDeref, Source: NewImmRef(Types.I32)}})
	r.SkippedRefPats().Insert(hid(14))
	sig := NewFnSig([]*Ty{Types.I32}, Types.Bool, false, Safe, AbiRust)
	r.LiberatedFnSigs().Insert(hid(0), sig)
	r.FruFieldTypes().Insert(hid(15), []*Ty{Types.I32, Types.Bool})
	r.SetCoercionCast(16)
	r.OffsetOfData().Insert(hid(17), []OffsetOfField{{Container: vecLike, Variant: 0, Field: 1}})
	r.SplattedDefs().Insert(hid(18), SplattedDef{Kind: SplattedFnDef, DefId: def(0, 44), ArgIndex: 1, ArgCount: 2})
	r.AddHiddenType(OpaqueHiddenType{Def: def(0, 50), Ty: Types.Char})
	r.AddHiddenType(OpaqueHiddenType{Def: def(0, 51), Ty: Types.Str})
	r.AddHiddenType(OpaqueHiddenType{Def: def(0, 50), Ty: Types.I32}) // replaces in place
	return r
}

func checkTypeckResults(t *testing.T, r *TypeckResults) {
	t.Helper()
	if r.NodeType(hid(1)) != Types.I32 || r.NodeType(hid(2)) != Types.Unit || r.NodeType(hid(100_000)) != Types.Bool {
		t.Error("node types")
	}
	if r.NodeTypeOpt(hid(99)) != nil || r.NodeTypeOpt(hid(1_000_000)) != nil {
		t.Error("absent node types")
	}
	if r.NodeArgs(hid(3)).Len() != 1 || !r.NodeArgs(hid(99)).IsEmpty() {
		t.Error("node args")
	}
	if a, ok := r.NodeArgsOpt(hid(4)); !ok || !a.IsEmpty() {
		t.Error("empty args must be a real entry")
	}
	if _, ok := r.NodeArgsOpt(hid(99)); ok {
		t.Error("absent args")
	}

	recv := &hir.Expr{HirId: hid(5), Kind: &hir.ExprPath{}}
	adj := r.ExprAdjustments(recv)
	if len(adj) != 3 || !adj[0].Kind.IsOverloadedDeref() || adj[0].Kind.OverloadedSpan.Lo != 7 ||
		!adj[2].IsRegionBorrow() || !adj[2].Kind.Borrow.RefMutbl.AllowTwoPhase() {
		t.Errorf("adjustments %v", adj)
	}
	if r.ExprTy(recv) != NewAdt(testAdt, GenericArgs{}) || r.ExprTyAdjusted(recv) != NewMutRef(Types.Str) {
		t.Error("ExprTy / ExprTyAdjusted")
	}
	plain := &hir.Expr{HirId: hid(1), Kind: &hir.ExprTup{}}
	if r.ExprTyAdjusted(plain) != Types.I32 || r.ExprAdjustments(plain) != nil {
		t.Error("unadjusted expression")
	}
	if r.ExprTyAdjustedOpt(&hir.Expr{HirId: hid(98), Kind: &hir.ExprTup{}}) != nil {
		t.Error("ExprTyAdjustedOpt of untyped expression")
	}
	unsize := r.ExprAdjustments(&hir.Expr{HirId: hid(6)})
	if unsize[1].Kind.String() != "Pointer(Unsize)" || unsize[0].Kind.String() != "Borrow(Ref(Not))" {
		t.Errorf("adjust strings %v", unsize)
	}

	method := &hir.Expr{HirId: hid(7), Kind: &hir.ExprMethodCall{}}
	path := &hir.Expr{HirId: hid(9), Kind: &hir.ExprPath{}}
	if !r.IsMethodCall(method) || r.IsMethodCall(path) || r.IsMethodCall(&hir.Expr{HirId: hid(8), Kind: &hir.ExprCall{}}) {
		t.Error("IsMethodCall")
	}
	rel := &hir.QPathTypeRelative{}
	if res := r.QPathRes(rel, hid(8)); res != hir.DefRes(hir.Kind(base.DefAssocConst), def(0, 42)) {
		t.Errorf("QPathRes = %v", res)
	}
	if res := r.QPathRes(rel, hid(97)); res != hir.ErrRes {
		t.Errorf("unresolved QPathRes = %v", res)
	}
	resolved := &hir.QPathResolved{Path: &hir.Path{Res: hir.LocalRes(hid(3))}}
	if res := r.QPathRes(resolved, hid(8)); res != hir.LocalRes(hid(3)) {
		t.Error("resolved QPathRes")
	}
	if d, ok := r.TypeDependentDefId(hid(9)); !ok || d != def(0, 43) {
		t.Error("TypeDependentDefId")
	}
	if r.FieldIndex(hid(10)) != 2 {
		t.Error("FieldIndex")
	}
	if _, ok := r.OptFieldIndex(hid(11)); ok {
		t.Error("OptFieldIndex")
	}

	refMut := &hir.Pat{HirId: hid(11), Kind: &hir.PatBinding{Mode: hir.BindingNone, VarHirId: hid(11)}}
	byVal := &hir.Pat{HirId: hid(12), Kind: &hir.PatBinding{Mode: hir.BindingNone, VarHirId: hid(12)}}
	tuple := &hir.Pat{HirId: hid(19), Kind: &hir.PatTuple{Pats: []*hir.Pat{byVal, refMut}, DotDot: hir.NoDotDot}}
	if r.ExtractBindingMode(hid(11), base.Span{}) != hir.BindingRefMut {
		t.Error("ExtractBindingMode")
	}
	if !r.PatHasRefMutBinding(tuple) || r.PatHasRefMutBinding(byVal) {
		t.Error("PatHasRefMutBinding")
	}
	if m := r.DerefPatBorrowMode(NewImmRef(Types.I32), tuple); m != (DerefPatBorrowMode{Kind: DerefPatBorrow, Mutbl: Mut}) || m.String() != "Borrow(Mut)" {
		t.Errorf("DerefPatBorrowMode = %v", m)
	}
	if pa, _ := r.PatAdjustments().Get(hid(13)); len(pa) != 2 || pa[1].Source != NewImmRef(Types.I32) {
		t.Error("pat adjustments")
	}
	if !r.SkippedRefPats().Contains(hid(14)) || r.SkippedRefPats().Contains(hid(13)) {
		t.Error("skipped ref pats")
	}
	if s, ok := r.LiberatedFnSigs().Get(hid(0)); !ok || s.Output() != Types.Bool {
		t.Error("liberated sigs")
	}
	if f := r.FruFieldTypes().Index(hid(15)); len(f) != 2 {
		t.Error("fru field types")
	}
	if !r.IsCoercionCast(hid(16)) || r.IsCoercionCast(hid(15)) {
		t.Error("coercion casts")
	}
	if o, _ := r.OffsetOfData().Get(hid(17)); len(o) != 1 || o[0].Field != 1 {
		t.Error("offset_of data")
	}
	callee := &hir.Expr{HirId: hid(18), Kind: &hir.ExprCall{}}
	if s, ok := r.SplattedDef(hid(18)); !ok || !r.IsSplattedCall(callee) || s.ArgCount != 2 {
		t.Error("splatted defs")
	} else if d, ok := s.OptDefId(); !ok || d != def(0, 44) {
		t.Error("splatted def id")
	}
	if len(r.HiddenTypes) != 2 || r.HiddenTypes[0].Ty != Types.I32 || r.HiddenTypes[1].Def != def(0, 51) {
		t.Errorf("hidden types %v", r.HiddenTypes)
	}
	if h, ok := r.HiddenType(def(0, 51)); !ok || h.Ty != Types.Str {
		t.Error("HiddenType")
	}

	var ids []hir.ItemLocalId
	r.NodeTypes().Items(func(id hir.ItemLocalId, _ *Ty) bool { ids = append(ids, id); return true })
	if !slices.Equal(ids, []hir.ItemLocalId{1, 2, 5, 100_000}) || r.NodeTypes().Len() != 4 {
		t.Errorf("node type items %v", ids)
	}
	ids = ids[:0]
	r.TypeDependentDefs().Items(func(id hir.ItemLocalId, _ TypeDependentDef) bool { ids = append(ids, id); return id < 8 })
	if !slices.Equal(ids, []hir.ItemLocalId{7, 8}) {
		t.Errorf("stable items with early stop %v", ids)
	}
}

func TestTypeckResultsRoundTrip(t *testing.T) {
	r := buildTypeckResults(t)
	checkTypeckResults(t, r) // readable while being built (inference reads it)
	r.Freeze()
	if !r.IsFrozen() {
		t.Fatal("not frozen")
	}
	checkTypeckResults(t, r)

	mustICE(t, func() { r.NodeTypes().Insert(hid(3), Types.I8) })
	mustICE(t, func() { r.Adjustments().Insert(hid(3), nil) })
	mustICE(t, func() { r.SetCoercionCast(3) })
	mustICE(t, func() { r.AddHiddenType(OpaqueHiddenType{}) })
	other := hir.HirId{Owner: def(0, 41), Local: 1}
	mustICE(t, func() { r.NodeTypeOpt(other) })
	mustICE(t, func() { r.NodeType(hid(55)) })
	mustICE(t, func() { r.FieldIndex(hid(1)) })
	mustICE(t, func() { r.ExtractBindingMode(hid(1), base.Span{}) })
}

func TestTypeckResultsRemove(t *testing.T) {
	r := NewTypeckResults(tcOwner)
	r.NodeTypes().Insert(hid(3), Types.I8)
	if prev, had := r.NodeTypes().Insert(hid(3), Types.I16); !had || prev != Types.I8 {
		t.Fatal("dense Insert prev")
	}
	if v, ok := r.NodeTypes().Remove(hid(3)); !ok || v != Types.I16 || r.NodeTypes().Len() != 0 || r.NodeTypes().ContainsKey(hid(3)) {
		t.Fatal("dense Remove")
	}
	r.Adjustments().Insert(hid(4), []Adjustment{{Kind: AdjustNeverToAnyKind, Target: Types.I32}})
	if _, ok := r.Adjustments().Remove(hid(4)); !ok || !r.Adjustments().IsEmpty() {
		t.Fatal("sparse Remove")
	}
	r.SkippedRefPats().Insert(hid(5))
	if !r.SkippedRefPats().Remove(hid(5)) || r.SkippedRefPats().Len() != 0 {
		t.Fatal("set Remove")
	}
	r.Freeze()
	if r.NodeTypes().Len() != 0 || r.Adjustments().Len() != 0 {
		t.Fatal("empty frozen tables")
	}
}

func TestAdjustStrings(t *testing.T) {
	cases := map[string]string{
		AdjustNeverToAnyKind.String():                    "NeverToAny",
		AdjustBuiltinDeref.String():                      "Deref(Builtin)",
		AdjustPinDeref.String():                          "Deref(Pin)",
		AdjustOverloadedDeref(Mut, base.Span{}).String(): "Deref(Overloaded(Mut))",
		AdjustBorrowOf(AutoBorrow{Kind: AutoBorrowRawPtr, RefMutbl: AutoBorrowMut}).String():      "Borrow(RawPtr(Mut))",
		AdjustBorrowOf(AutoBorrow{Kind: AutoBorrowPin}).String():                                  "Borrow(Pin(Not))",
		AdjustBorrowOf(AutoBorrow{Kind: AutoBorrowRef, RefMutbl: AutoBorrowMutTwoPhase}).String(): "Borrow(Ref(Mut { allow_two_phase_borrow: Yes }))",
		AdjustPointerOf(PointerCoercion{Kind: ReifyFnPointer, Safety: Unsafe}).String():           "Pointer(ReifyFnPointer(Unsafe))",
		AdjustPointerOf(PointerCoercion{Kind: ClosureFnPointer}).String():                         "Pointer(ClosureFnPointer(Safe))",
		AdjustPointerOf(PointerCoercion{Kind: MutToConstPointer}).String():                        "Pointer(MutToConstPointer)",
		AdjustPointerOf(PointerCoercion{Kind: ArrayToPointer}).String():                           "Pointer(ArrayToPointer)",
		AdjustPointerOf(PointerCoercion{Kind: UnsafeFnPointer}).String():                          "Pointer(UnsafeFnPointer)",
		AdjustGenericReborrowOf(Immut).String():                                                   "GenericReborrow(Not)",
	}
	for got, want := range cases {
		if got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
	if NewAutoBorrowMutability(Immut, true) != AutoBorrowNot || NewAutoBorrowMutability(Mut, false).Mutability() != Mut {
		t.Error("AutoBorrowMutability")
	}
}

func TestClosureCaptures(t *testing.T) {
	closure := def(0, 45)
	x, y := hid(20), hid(21)
	pairAdt := NewAdtDef(def(0, 46), AdtStruct, []VariantDef{{Def: def(0, 46), Name: "P",
		Fields: []FieldDef{{Did: def(0, 47), Name: "left"}, {Did: def(0, 48), Name: "right"}}}}, ReprOptions{}, 0)
	pair := NewAdt(pairAdt, GenericArgs{})
	tup := NewTup(Types.I32, pair)
	upvar := func(v hir.HirId) HirPlaceBase {
		return HirPlaceBase{Kind: PlaceUpvar, Upvar: NewUpvarId(v, closure)}
	}
	// x: &(i32, P); captured: (*x).1.right by ref, and y by value.
	xPlace := HirPlace{BaseTy: NewImmRef(tup), Base: upvar(x), Projections: []HirProjection{
		{Ty: tup, Kind: HirProjectionKind{Tag: ProjDeref}},
		{Ty: pair, Kind: FieldProjection(1, 0)},
		{Ty: Types.I32, Kind: FieldProjection(1, 0)},
	}}
	none := hir.InvalidHirId
	capX := CapturedPlace{VarIdent: base.Ident{Name: "x"}, Place: xPlace, Mutability: Immut,
		Info: CaptureInfo{CaptureKindExprId: hid(30), PathExprId: none, CaptureKind: ByRefCapture(BorrowUniqueImmutable)}}
	capY := CapturedPlace{VarIdent: base.Ident{Name: "y"}, Place: HirPlace{BaseTy: Types.Bool, Base: upvar(y)},
		Info: CaptureInfo{CaptureKindExprId: none, PathExprId: none, CaptureKind: UpvarCapture{Kind: CaptureByValue}}}

	r := NewTypeckResults(tcOwner)
	var l RootVariableMinCaptureList
	l.Set(y, []CapturedPlace{capY})
	l.Set(x, []CapturedPlace{capX})
	l.Set(y, []CapturedPlace{capY}) // replacing keeps first-capture order
	r.SetClosureMinCaptures(closure, &l)
	r.Freeze()

	flat := r.ClosureMinCapturesFlattened(closure)
	if len(flat) != 2 || flat[0].VarIdent.Name != "y" || flat[1].VarIdent.Name != "x" {
		t.Fatalf("flattened order %v", flat)
	}
	if got := flat[1].ToString(); got != "*x.1.right" {
		t.Errorf("ToString = %q", got)
	}
	if got := flat[1].ToSymbol(); got != "x__1__right" {
		t.Errorf("ToSymbol = %q", got)
	}
	if !flat[1].IsByRef() || flat[0].IsByRef() || flat[1].GetRootVariable() != x || flat[1].GetClosureLocalDefId() != closure {
		t.Error("capture accessors")
	}
	if flat[1].Place.Ty() != Types.I32 || flat[1].Place.TyBeforeProjection(1) != tup || len(flat[1].Place.DerefTys()) != 1 {
		t.Error("place types")
	}
	if got := r.ClosureMinCaptures(closure); got.Len() != 2 {
		t.Error("ClosureMinCaptures")
	}
	if r.ClosureMinCapturesFlattened(def(0, 99)) != nil || !slices.Equal(r.ClosuresWithCaptures(), []base.DefId{closure}) {
		t.Error("closures with captures")
	}
	mustICE(t, func() { r.SetClosureMinCaptures(closure, &l) })

	// Capture strength order.
	byVal, byUse := UpvarCapture{Kind: CaptureByValue}, UpvarCapture{Kind: CaptureByUse}
	imm, uniq := ByRefCapture(BorrowImmutable), ByRefCapture(BorrowUniqueImmutable)
	if c, ok := imm.PartialCmp(uniq); !ok || c >= 0 {
		t.Error("imm < uniq")
	}
	if c, ok := byVal.PartialCmp(uniq); !ok || c <= 0 {
		t.Error("by-value > by-ref")
	}
	if _, ok := byVal.PartialCmp(byUse); ok {
		t.Error("by-value and by-use are incomparable")
	}
	if BorrowUniqueImmutable.ToMutblLossy() != Mut || BorrowKindFromMutbl(Immut) != BorrowImmutable {
		t.Error("borrow kind conversions")
	}

	kinds := func(p HirPlace) []HirProjectionKind {
		var out []HirProjectionKind
		for _, pr := range p.Projections {
			out = append(out, pr.Kind)
		}
		return out
	}
	if !IsAncestorOrSameCapture(kinds(xPlace)[:1], kinds(xPlace)) || IsAncestorOrSameCapture(kinds(xPlace), kinds(xPlace)[:2]) {
		t.Error("IsAncestorOrSameCapture")
	}

	// A coroutine-closure capturing x (deref'd) whose coroutine refines it.
	parentX := capX
	parentX.Place.Projections = xPlace.Projections[:1]
	var pairs [][2]int
	AnalyzeCoroutineClosureCaptures([]*CapturedPlace{&capY, &parentX}, []*CapturedPlace{&capY, &capX},
		func(pi int, _ *CapturedPlace, ci int, _ *CapturedPlace) { pairs = append(pairs, [2]int{pi, ci}) })
	if !slices.Equal(pairs, [][2]int{{0, 0}, {1, 1}}) {
		t.Errorf("coroutine closure capture pairs %v", pairs)
	}
	mustICE(t, func() {
		AnalyzeCoroutineClosureCaptures([]*CapturedPlace{&capY, &parentX}, []*CapturedPlace{&capY}, func(int, *CapturedPlace, int, *CapturedPlace) {})
	})
}

// TestReserveLocalIds checks that reserving sizes the dense tables once and
// that tables without entries allocate nothing, before and after freezing.
func TestReserveLocalIds(t *testing.T) {
	owner := base.DefId{Index: 7}
	r := NewTypeckResults(owner)
	r.ReserveLocalIds(100)
	allocs := testing.AllocsPerRun(10, func() {
		r.NodeTypes().Insert(hir.HirId{Owner: owner, Local: 99}, Types.I32)
		r.NodeTypes().Remove(hir.HirId{Owner: owner, Local: 99})
	})
	if allocs != 0 {
		t.Errorf("insert into a reserved table allocates %v", allocs)
	}
	r.Adjustments().Insert(hir.HirId{Owner: owner, Local: 3}, nil)
	r.Freeze()
	if r.FieldIndices().Len() != 0 || r.Adjustments().Len() != 1 || !r.Adjustments().ContainsKey(hir.HirId{Owner: owner, Local: 3}) {
		t.Error("frozen sparse tables")
	}
}
