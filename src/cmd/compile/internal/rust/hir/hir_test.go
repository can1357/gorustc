package hir

import (
	"fmt"
	"strings"
	"testing"

	"cmd/compile/internal/rust/base"
)

// idRecorder records every VisitId call.
type idRecorder struct {
	VisitorBase
	ids []HirId
}

func (r *idRecorder) VisitId(id HirId) { r.ids = append(r.ids, id) }

func TestVisitOrderAndCoverage(t *testing.T) {
	f := buildFoo()
	nodes, parenting := indexTest(f.item, f.bodies, f.n)
	if nodes.NumNodes() != f.n {
		t.Fatalf("indexed %d nodes, built %d", nodes.NumNodes(), f.n)
	}
	if len(parenting) != 0 {
		t.Errorf("unexpected parenting %v", parenting)
	}
	r := &idRecorder{}
	r.Self = r
	r.Bodies = nodes
	r.VisitItem(f.item)
	// The builder allocated ids in rustc's intravisit order, so the visit
	// must see 0, 1, 2, ... each exactly once.
	if len(r.ids) != f.n {
		t.Fatalf("visited %d ids, owner has %d nodes", len(r.ids), f.n)
	}
	for i, id := range r.ids {
		if id.Owner != defFoo || id.Local != ItemLocalId(i) {
			t.Fatalf("visit %d: got %v (%T), want local %d", i, id, nodes.Node(id), i)
		}
	}

	// Without nested bodies, only the signature is visited.
	r2 := &idRecorder{}
	r2.Self = r2
	r2.VisitItem(f.item)
	bodyStart := int(f.item.Kind.(*ItemFn).Body.HirId.Local) - 4 // two params with one pat each
	if len(r2.ids) != bodyStart {
		t.Errorf("no-bodies visit saw %d ids, want %d", len(r2.ids), bodyStart)
	}
}

func TestParentLinks(t *testing.T) {
	f := buildFoo()
	o, _ := indexTest(f.item, f.bodies, f.n)
	parentNode := func(n Node) Node { return o.Node(o.Parent(NodeHirId(n))) }

	if _, ok := parentNode(f.patN).(*LetStmt); !ok {
		t.Errorf("parent of let pattern is %T", parentNode(f.patN))
	}
	if s, ok := parentNode(f.letN).(*Stmt); !ok || s.Kind != StmtKind(f.letN) {
		t.Errorf("parent of LetStmt is %T", parentNode(f.letN))
	}
	if p, ok := parentNode(f.patX).(*Param); !ok || p.Pat != f.patX {
		t.Errorf("parent of param pattern is %T", parentNode(f.patX))
	}
	// The fn body value's parent is the item; a closure body's is the
	// closure expression.
	fnBody := o.Body(f.item.Kind.(*ItemFn).Body)
	if got := o.BodyOwner(fnBody.Id()); got != MakeOwnerHirId(defFoo) {
		t.Errorf("fn body owner %v", got)
	}
	if got := o.BodyOwner(f.closureBody.Id()); got != f.closure.HirId {
		t.Errorf("closure body owner %v, want %v", got, f.closure.HirId)
	}
	// Path segments are children of the expression, not of the path.
	if got := o.Parent(f.lenSeg.HirId); got != f.matchE.Kind.(*ExprMatch).Scrutinee.HirId {
		t.Errorf("method segment parent %v", got)
	}
	// ParentIter from the break walks up to the owner.
	var kinds []string
	for _, n := range o.ParentIter(f.breakE.HirId) {
		kinds = append(kinds, fmt.Sprintf("%T", n))
	}
	want := "*hir.Stmt *hir.Block *hir.Expr *hir.Stmt *hir.Block *hir.Expr *hir.Item"
	if got := strings.Join(kinds, " "); got != want {
		t.Errorf("ParentIter = %s\nwant       %s", got, want)
	}
	// Local defs: the closure and the generic param.
	if id, ok := o.LocalDefHirId(defClosure); !ok || id != f.closure.HirId {
		t.Errorf("closure def -> %v %v", id, ok)
	}
	if id, ok := o.LocalDefHirId(defT); !ok {
		t.Errorf("T def missing")
	} else if _, isParam := o.Node(id).(*GenericParam); !isParam {
		t.Errorf("T def maps to %T", o.Node(id))
	}
	// The break targets the loop.
	if o.Node(f.breakE.Kind.(*ExprBreak).Dest.TargetId) != Node(f.loopE) {
		t.Errorf("break target mismatch")
	}
}

func TestIndexOtherOwners(t *testing.T) {
	trait, area, describe, dbodies, nArea, nDescr := buildShape()
	to, tpar := indexTest(trait, nil, 1)
	if to.NumNodes() != 1 || len(tpar) != 0 {
		t.Errorf("trait owner: %d nodes, parenting %v", to.NumNodes(), tpar)
	}
	ao, _ := indexTest(area, nil, nArea)
	if ao.NumNodes() != 3 || nArea != 3 { // owner, trait ref, segment
		t.Errorf("assoc type owner has %d nodes", ao.NumNodes())
	}
	do, _ := indexTest(describe, dbodies, nDescr)
	if b, ok := OwnerBodyId(do.OwnerNode()); !ok || do.Body(b).Value.Kind.(*ExprBlock) == nil {
		t.Errorf("describe body missing")
	}
	impl, implTy, nImpl, nTy := buildImpl()
	io, _ := indexTest(impl, nil, nImpl)
	if _, ok := io.Node(impl.Kind.(*Impl).OfTrait.TraitRef.HirRefId).(*TraitRef); !ok {
		t.Errorf("impl trait ref not indexed")
	}
	indexTest(implTy, nil, nTy)
	enum, ebodies, nEnum := buildEnum()
	eo, _ := indexTest(enum, ebodies, nEnum)
	va := enum.Kind.(*ItemEnum).Def.Variants[0]
	if eo.Node(va.Data.CtorId) != Node(va.Data) {
		t.Errorf("ctor not indexed")
	}
	if eo.Parent(va.Data.CtorId) != va.HirId {
		t.Errorf("ctor parent is not the variant")
	}
	if id, ok := eo.LocalDefHirId(did(0, 52)); !ok || id != va.Data.CtorId {
		t.Errorf("ctor def mapping %v %v", id, ok)
	}
	if eo.BodyOwner(va.DisrExpr.Body) != va.DisrExpr.HirId {
		t.Errorf("discriminant body owner")
	}
}

func TestIndexRejectsBrokenOwners(t *testing.T) {
	mustPanic := func(name string, f func()) {
		t.Helper()
		defer func() {
			r := recover()
			if _, ok := r.(*base.ICE); !ok {
				t.Errorf("%s: expected ICE, got %v", name, r)
			}
		}()
		f()
	}
	b := newOB(defStatic)
	ty := b.prim("u8")
	b.next += 2 // a gap: ids never used
	val := b.lit(1, "u8")
	item := &Item{OwnerId: defStatic, Kind: &ItemStatic{Ident: ident("S"), Ty: ty, Body: BodyId{HirId: val.HirId}}}
	bodies := map[ItemLocalId]*Body{val.HirId.Local: {Value: val}}
	n := int(b.next) + 1
	mustPanic("gap", func() { indexTest(item, bodies, n) })
	mustPanic("too few ids", func() { indexTest(item, bodies, 3) })
	dup := &Item{OwnerId: defStatic, Kind: &ItemStatic{Ident: ident("S"), Ty: ty, Body: BodyId{HirId: ty.HirId}}}
	mustPanic("duplicate", func() {
		indexTest(dup, map[ItemLocalId]*Body{ty.HirId.Local: {Value: &Expr{HirId: ty.HirId, Kind: &ExprTup{}}}}, n)
	})
	other := &Item{OwnerId: defStatic, Kind: &ItemStatic{Ident: ident("S"),
		Ty: &Ty{HirId: HirId{Owner: defFoo, Local: 1}, Kind: &TyNever{}}, Body: BodyId{HirId: val.HirId}}}
	mustPanic("foreign id", func() { indexTest(other, bodies, n) })
	mustPanic("missing body", func() { indexTest(item, nil, n) })
}

func TestPatUtil(t *testing.T) {
	b := newOB(defFoo)
	some := DefRes(CtorDefKind(base.CtorOfVariant, base.CtorFn), defSome)
	none := DefRes(CtorDefKind(base.CtorOfVariant, base.CtorConst), defNone)
	// Some(ref x) | None, (a, ref mut b, ..)
	x := b.bind("x", BindingRef)
	someP := &Pat{HirId: b.id(), Kind: &PatTupleStruct{QPath: &QPathResolved{Path: b.path(some, "Some")}, Pats: []*Pat{x}, DotDot: NoDotDot}}
	noneP := &Pat{HirId: b.id(), Kind: &PatExpr{HirId: b.id(), Kind: &PatExprPath{QPath: &QPathResolved{Path: b.path(none, "None")}}}}
	or := &Pat{HirId: b.id(), Kind: &PatOr{Pats: []*Pat{someP, noneP}}}
	a := b.bind("a", BindingNone)
	bb := b.bind("b", BindingRefMut)
	tup := &Pat{HirId: b.id(), Kind: &PatTuple{Pats: []*Pat{or, a, bb}, DotDot: DotDotAt(3)}}

	var names []string
	tup.EachBinding(func(_ BindingMode, _ HirId, _ base.Span, id base.Ident) { names = append(names, id.Name) })
	if got := strings.Join(names, ","); got != "x,a,b" {
		t.Errorf("EachBinding = %s", got)
	}
	names = nil
	never := &Pat{HirId: b.id(), Kind: &PatNever{}}
	y := b.bind("y", BindingNone)
	or2 := &Pat{HirId: b.id(), Kind: &PatOr{Pats: []*Pat{never, y, b.bind("z", BindingNone)}}}
	or2.EachBindingOrFirst(func(_ BindingMode, _ HirId, _ base.Span, id base.Ident) { names = append(names, id.Name) })
	if got := strings.Join(names, ","); got != "y" {
		t.Errorf("EachBindingOrFirst = %s", got)
	}
	if !never.IsNeverPattern() || or2.IsNeverPattern() {
		t.Errorf("IsNeverPattern wrong")
	}
	allNever := &Pat{HirId: b.id(), Kind: &PatOr{Pats: []*Pat{never, never}}}
	if !allNever.IsNeverPattern() {
		t.Errorf("or of never patterns should be never")
	}
	if id, ok := a.SimpleIdent(); !ok || id.Name != "a" {
		t.Errorf("SimpleIdent(a)")
	}
	if _, ok := bb.SimpleIdent(); ok {
		t.Errorf("SimpleIdent(ref mut b) should fail")
	}
	if m, ok := tup.ContainsExplicitRefBinding(); !ok || m != Mut {
		t.Errorf("ContainsExplicitRefBinding = %v %v", m, ok)
	}
	if m, ok := someP.ContainsExplicitRefBinding(); !ok || m != Not {
		t.Errorf("ContainsExplicitRefBinding(Some(ref x)) = %v %v", m, ok)
	}
	if _, ok := a.ContainsExplicitRefBinding(); ok {
		t.Errorf("ContainsExplicitRefBinding(a)")
	}
	// Or-patterns are not looked into; the tuple-struct is.
	if v := tup.NecessaryVariants(); len(v) != 0 {
		t.Errorf("NecessaryVariants(tuple with or) = %v", v)
	}
	if v := someP.NecessaryVariants(); len(v) != 1 || v[0] != defSome {
		t.Errorf("NecessaryVariants(Some(..)) = %v", v)
	}
	// WalkShort stops at the first false.
	visited := 0
	ok := tup.WalkShort(func(p *Pat) bool {
		visited++
		_, isBinding := p.Kind.(*PatBinding)
		return !isBinding
	})
	if ok || visited != 4 { // tup, or, Some(..), x
		t.Errorf("WalkShort ok=%v visited=%d", ok, visited)
	}
	var got []string
	EnumerateAndAdjust(3, 5, DotDotAt(1), func(field, i int) { got = append(got, fmt.Sprintf("%d:%d", i, field)) })
	if s := strings.Join(got, " "); s != "0:0 1:3 2:4" {
		t.Errorf("EnumerateAndAdjust = %s", s)
	}
	got = nil
	EnumerateAndAdjust(2, 2, NoDotDot, func(field, i int) { got = append(got, fmt.Sprintf("%d:%d", i, field)) })
	if s := strings.Join(got, " "); s != "0:0 1:1" {
		t.Errorf("EnumerateAndAdjust no gap = %s", s)
	}
	wild := &Pat{Kind: &PatWild{}}
	if wild.IsGuaranteedToConstituteReadForNever() || !x.IsGuaranteedToConstituteReadForNever() {
		t.Errorf("IsGuaranteedToConstituteReadForNever")
	}
}

func TestPlaceExprHelpers(t *testing.T) {
	f := buildFoo()
	b := newOB(defFoo)
	b.next = 1000
	n := b.local("n", f.patN)
	static := b.pathExpr(DefRes(StaticDefKind(Safe, Not, false), defStatic), "S")
	konst := b.pathExpr(DefRes(Kind(base.DefConst), did(0, 99)), "K")
	call := &Expr{HirId: b.id(), Kind: &ExprCall{Fn: b.pathExpr(DefRes(Kind(base.DefFn), defFoo), "foo")}}
	field := func(e *Expr) *Expr {
		return &Expr{HirId: b.id(), Kind: &ExprFieldAccess{Expr: e, Field: ident("x")}}
	}
	deref := &Expr{HirId: b.id(), Kind: &ExprUnary{Op: UnDeref, Expr: call}}
	neg := &Expr{HirId: b.id(), Kind: &ExprUnary{Op: UnNeg, Expr: n}}
	never := func(*Expr) bool { return false }

	cases := []struct {
		name            string
		e               *Expr
		syntactic, real bool
	}{
		{"local", n, true, true},
		{"static", static, true, true},
		{"const", konst, false, false},
		{"call", call, false, false},
		{"call.x", field(call), true, false},
		{"local.x", field(n), true, true},
		{"*call", deref, true, true},
		{"-n", neg, false, false},
		{"type-relative", b.typeRelExpr(), false, false},
	}
	for _, c := range cases {
		if got := c.e.IsSyntacticPlaceExpr(); got != c.syntactic {
			t.Errorf("%s: IsSyntacticPlaceExpr = %v", c.name, got)
		}
		if got := c.e.IsPlaceExpr(never); got != c.real {
			t.Errorf("%s: IsPlaceExpr = %v", c.name, got)
		}
	}

	if f.ifCond.PeelDropTemps().Kind.(*ExprBinary).Op.Node != BinEq {
		t.Errorf("PeelDropTemps")
	}
	blk := &Expr{HirId: b.id(), Kind: &ExprBlock{Block: &Block{HirId: b.id(), Expr: &Expr{HirId: b.id(), Kind: &ExprBlock{Block: &Block{HirId: b.id(), Expr: n}}}}}}
	if blk.PeelBlocks() != n {
		t.Errorf("PeelBlocks")
	}
	ref := &Expr{HirId: b.id(), Kind: &ExprAddrOf{Kind: BorrowRef, Mutbl: Mut, Expr: &Expr{HirId: b.id(), Kind: &ExprAddrOf{Expr: n}}}}
	if ref.PeelBorrows() != n {
		t.Errorf("PeelBorrows")
	}
	if n.CanHaveSideEffects() || field(n).CanHaveSideEffects() || !call.CanHaveSideEffects() || !f.assignN.CanHaveSideEffects() {
		t.Errorf("CanHaveSideEffects basic")
	}
	ctorCall := &Expr{HirId: b.id(), Kind: &ExprCall{
		Fn:   b.pathExpr(DefRes(CtorDefKind(base.CtorOfVariant, base.CtorFn), defSome), "Some"),
		Args: []*Expr{n},
	}}
	if ctorCall.CanHaveSideEffects() {
		t.Errorf("ctor call of a local has no side effects")
	}
	if id, ok := f.countCall.MethodIdent(); !ok || id.Name != "count" {
		t.Errorf("MethodIdent = %v", id)
	}
	if !konst.IsConstantForZeroRepeat() || n.IsConstantForZeroRepeat() {
		t.Errorf("IsConstantForZeroRepeat")
	}
	if !b.lit(3, "").IsSizeLit() || !b.lit(3, "usize").IsSizeLit() || b.lit(3, "u8").IsSizeLit() {
		t.Errorf("IsSizeLit")
	}

	// Range literals need both the shape and the desugaring mark.
	rangeSpan := base.Span{Lo: 10, Hi: 20}.MarkWithReason(base.DesugaringRangeExpr, base.Edition2024)
	rangeE := &Expr{HirId: b.id(), Span: rangeSpan, Kind: &ExprStruct{
		QPath:  &QPathResolved{Path: b.path(structRes(did(1, 30)), "core", "ops", "Range")},
		Fields: []*ExprField{{Ident: ident("start"), Expr: n}, {Ident: ident("end"), Expr: n}},
	}}
	if !IsRangeLiteral(rangeE) || !ExprNeedsParens(rangeE) {
		t.Errorf("range literal not recognized")
	}
	plain := *rangeE
	plain.Span = base.Span{Lo: 10, Hi: 20}
	if IsRangeLiteral(&plain) {
		t.Errorf("user-written Range struct is not a range literal")
	}
	forSpan := base.Span{Lo: 10, Hi: 20}.MarkWithReason(base.DesugaringForLoop, base.Edition2024)
	other := *rangeE
	other.Span = forSpan
	if IsRangeLiteral(&other) {
		t.Errorf("a different desugaring is not a range literal")
	}
	if !rangeE.EquivalentForIndexing(rangeE) {
		t.Errorf("EquivalentForIndexing(range, range)")
	}
	if f.structE.IsApproximatelyPattern() != true || f.closure.IsApproximatelyPattern() {
		t.Errorf("IsApproximatelyPattern")
	}
}

func (b *ob) typeRelExpr() *Expr {
	id := b.id()
	self := b.tyPath(structRes(defVec), "Vec")
	return &Expr{HirId: id, Kind: &ExprPath{QPath: &QPathTypeRelative{QSelf: self, Segment: b.seg("new", ErrRes)}}}
}

func TestResAndTables(t *testing.T) {
	r := DefRes(CtorDefKind(base.CtorOfStruct, base.CtorFn), defPoint)
	if !r.ExpectedInTupleStructPat() || r.ExpectedInUnitStructPat() {
		t.Errorf("ctor fn expectations")
	}
	if ns, ok := r.Ns(); !ok || ns != base.ValueNS {
		t.Errorf("ctor ns")
	}
	if !ErrRes.MatchesNs(base.MacroNS) {
		t.Errorf("Err matches every namespace")
	}
	if r != DefRes(CtorDefKind(base.CtorOfStruct, base.CtorFn), defPoint) {
		t.Errorf("Res not comparable")
	}
	if PresentItems(DefRes(Kind(base.DefMod), defFoo).InNamespace())[0].DefId != defFoo {
		t.Errorf("InNamespace")
	}
	if p, ok := PrimTyFromName("f128"); !ok || p != PrimF128 || p.Name() != "f128" {
		t.Errorf("PrimTy table")
	}
	if len(AllPrimTys) != 19 {
		t.Errorf("PrimTy::ALL has 19 entries")
	}
	if m, l := BinLt.OverloadMethod(); m != "lt" || l != "partial_ord" {
		t.Errorf("BinLt overload %s %s", m, l)
	}
	if m, l := ShlAssign.OverloadMethod(); m != "shl_assign" || l != "shl_assign" {
		t.Errorf("ShlAssign overload %s %s", m, l)
	}
	if !BinOr.IsLazy() || BinEq.IsByValue() || !BinAdd.IsByValue() || !BinGe.IsComparison() {
		t.Errorf("binop predicates")
	}
	if BitXorAssign.BinOp() != BinBitXor || ShrAssign.Category() != CategoryShift {
		t.Errorf("assign op mapping")
	}
	if m, _ := UnNeg.OverloadMethod(); m != "neg" || UnDeref.IsByValue() {
		t.Errorf("unop")
	}
	if a, ok := ParseExternAbi("C-unwind"); !ok || a != AbiCUnwind || AbiSysV64.String() != "sysv64" {
		t.Errorf("abi table")
	}
	pr := PartialResWithUnresolved(ErrRes, 3)
	if _, ok := pr.FullRes(); !ok {
		t.Errorf("Err partial res is full")
	}
	if BindingMutRefMut.PrefixStr() != "mut ref mut " {
		t.Errorf("binding prefix %q", BindingMutRefMut.PrefixStr())
	}
}

// itemMap serves nested items for visitors.
type itemMap map[base.DefId]OwnerNode

func (m itemMap) Item(id ItemId) *Item                      { return m[id.OwnerId].(*Item) }
func (m itemMap) TraitItem(id TraitItemId) *TraitItem       { return m[id.OwnerId].(*TraitItem) }
func (m itemMap) ImplItem(id ImplItemId) *ImplItem          { return m[id.OwnerId].(*ImplItem) }
func (m itemMap) ForeignItem(id ForeignItemId) *ForeignItem { return m[id.OwnerId].(*ForeignItem) }

type ownerRecorder struct {
	VisitorBase
	owners []base.DefId
}

func (r *ownerRecorder) VisitId(id HirId) {
	if id.IsOwner() {
		r.owners = append(r.owners, id.Owner)
	}
}

func TestNestedItemsAndParenting(t *testing.T) {
	// fn outer() { fn inner() {} }
	defOuter, defInner := did(0, 70), did(0, 71)
	b := newOB(defOuter)
	val := &Expr{HirId: b.id()}
	blk := &Block{HirId: b.id()}
	st := &Stmt{HirId: b.id(), Kind: &StmtItem{Item: ItemId{OwnerId: defInner}}}
	blk.Stmts = []*Stmt{st}
	val.Kind = &ExprBlock{Block: blk}
	body := &Body{Value: val}
	outer := &Item{OwnerId: defOuter, Kind: &ItemFn{Ident: ident("outer"), Generics: EmptyGenerics,
		Sig: FnSig{Decl: sDecl()}, Body: body.Id(), HasBody: true}}
	o, parenting := indexTest(outer, map[ItemLocalId]*Body{val.HirId.Local: body}, int(b.next)+1)
	if parenting[defInner] != st.HirId.Local {
		t.Errorf("parenting = %v, want inner -> %d", parenting, st.HirId.Local)
	}

	ib := newOB(defInner)
	ival := &Expr{HirId: ib.id(), Kind: &ExprBlock{Block: &Block{HirId: ib.id()}}}
	ibody := &Body{Value: ival}
	inner := &Item{OwnerId: defInner, Kind: &ItemFn{Ident: ident("inner"), Generics: EmptyGenerics,
		Sig: FnSig{Decl: sDecl()}, Body: ibody.Id(), HasBody: true}}
	io, _ := indexTest(inner, map[ItemLocalId]*Body{ival.HirId.Local: ibody}, int(ib.next)+1)

	crate := &Crate{OwnerId: did(0, 0), Mod: &Mod{ItemIds: []ItemId{{OwnerId: defOuter}}}}
	co, cpar := indexTest(crate, nil, 1)
	if co.NumNodes() != 1 || len(cpar) != 0 {
		t.Errorf("crate owner: %d nodes, parenting %v", co.NumNodes(), cpar)
	}

	// Visiting the crate with nested items and bodies reaches both fns.
	bodies := multiBodies{o, io}
	r := &ownerRecorder{}
	r.Self = r
	r.Items = itemMap{defOuter: outer, defInner: inner}
	r.Bodies = bodies
	r.VisitMod(crate.Mod, base.Span{}, MakeOwnerHirId(crate.OwnerId))
	if len(r.owners) != 2 || r.owners[0] != defOuter || r.owners[1] != defInner {
		t.Errorf("nested visit owners = %v", r.owners)
	}
	// Without Items, nested items are skipped.
	r2 := &ownerRecorder{}
	r2.Self = r2
	r2.Bodies = bodies
	r2.VisitItem(outer)
	if len(r2.owners) != 1 {
		t.Errorf("owners without nested items = %v", r2.owners)
	}
	if got := PrintOwner(co); got != "(crate 0:0 (items 0:70))" {
		t.Errorf("crate print = %s", got)
	}
}

type multiBodies []*OwnerNodes

func (m multiBodies) Body(id BodyId) *Body {
	for _, o := range m {
		if o.Owner == id.HirId.Owner {
			return o.Body(id)
		}
	}
	return nil
}

func TestVisitorBaseWithoutSelfPanics(t *testing.T) {
	defer func() {
		if _, ok := recover().(*base.ICE); !ok {
			t.Errorf("expected ICE")
		}
	}()
	var v VisitorBase
	v.VisitExpr(sE())
}

func TestUseTreeIndexing(t *testing.T) {
	// use a::{b}; where `b` is both a module and a function.
	defUse, defNested := did(0, 80), did(0, 81)
	modA := DefRes(Kind(base.DefMod), did(2, 1))
	b := newOB(defUse)
	top := &UsePath{Res: PerNS[Res]{TypeNS: modA}, Segments: []*PathSegment{b.seg("a", modA)}}
	nestedId := b.id()
	both := PerNS[Res]{TypeNS: DefRes(Kind(base.DefMod), did(2, 2)), ValueNS: DefRes(Kind(base.DefFn), did(2, 3))}
	inner := &UsePath{Res: both, Segments: []*PathSegment{b.seg("a", modA), b.seg("b", ErrRes)}}
	tree := &UseTree{Prefix: top, Kind: UseNested, Nested: []NestedUseTree{{
		Tree:  &UseTree{Prefix: inner, Kind: UseSingle, Ident: ident("b")},
		HirId: nestedId,
		DefId: defNested,
	}}}
	item := &Item{OwnerId: defUse, Kind: tree}
	o, _ := indexTest(item, nil, int(b.next)+1)
	// As in rustc, the indexer does not make a nested tree the parent of
	// its path segments.
	if o.Parent(inner.Segments[1].HirId) != MakeOwnerHirId(defUse) {
		t.Errorf("nested segment parent")
	}
	if _, ok := o.Node(nestedId).(*UseTree); !ok {
		t.Errorf("nested use tree not indexed")
	}
	if n := len(tree.Resolutions()); n != 1 {
		t.Errorf("Resolutions() = %d leaves", n)
	}
	want := `(use 0:80
  (use-path Def(Mod,2:1) a#1)
  (nested#2 0:81 (use-path Def(Mod,2:2) Def(Fn,2:3) a#3 b#4) as b))`
	if got := PrintOwner(o); got != want {
		t.Errorf("use print:\n got %s\nwant %s", got, want)
	}
}
