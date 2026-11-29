package thir

import (
	"flag"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/ty"
)

var update = flag.Bool("update", false, "rewrite testdata golden files")

func did(i uint32) base.DefId { return base.DefId{Krate: 0, Index: base.DefIndex(i)} }

var owner = did(10)

func hid(l uint32) hir.HirId { return hir.HirId{Owner: owner, Local: hir.ItemLocalId(l)} }

func sp(lo uint32) base.Span { return base.Span{Lo: base.Pos(lo), Hi: base.Pos(lo + 1)} }

// corpus builds a body that uses every ExprKind, PatKind, StmtKind and
// inline asm operand variant. It returns the THIR, its root expression and
// the closure upvar expressions (which, as in rustc, visitors skip).
func corpus() (*Thir, ExprId, []ExprId) {
	t := New(BodyTy{Kind: BodyFn, Sig: ty.NewFnSig([]*ty.Ty{ty.Types.I32}, ty.Types.Unit, false, ty.Safe, ty.AbiRust)})
	n := uint32(0)
	next := func() uint32 { n++; return n }
	push := func(k ExprKind, typ *ty.Ty) ExprId {
		id := next()
		return t.PushExpr(Expr{Kind: k, Ty: typ, TempScopeId: hir.ItemLocalId(id), Span: sp(id)})
	}
	unit := func() ExprId { return push(&ExprTuple{}, ty.Types.Unit) }
	i32 := func() ExprId {
		return push(&ExprLiteral{Lit: hir.Lit{Kind: hir.LitInt, Int: base.U128From64(7)}}, ty.Types.I32)
	}
	scope := func(kind ScopeDataKind) Scope { return MakeScope(hir.ItemLocalId(next()), kind) }
	block := func(stmts []StmtId, expr ExprId, hasExpr bool) BlockId {
		return t.PushBlock(Block{RegionScope: scope(ScopeNode), Span: sp(next()), Stmts: stmts, Expr: expr, HasExpr: hasExpr})
	}
	adt := ty.NewAdtDef(did(20), ty.AdtEnum, []ty.VariantDef{
		{Def: did(21), Name: "A", Fields: []ty.FieldDef{{Did: did(22), Name: "f"}}},
		{Def: did(23), Name: "B"},
	}, ty.ReprOptions{}, 0)
	adtTy := ty.NewAdt(adt, ty.GenericArgs{})
	binding := func(name string, l uint32) Pat {
		return Pat{Ty: ty.Types.I32, Span: sp(l), Kind: &PatBinding{Name: name, Mode: hir.BindingNone,
			Var: LocalVarId{hid(l)}, Ty: ty.Types.I32, IsPrimary: true}}
	}
	wild := func() Pat { return Pat{Ty: ty.Types.I32, Span: sp(next()), Kind: &PatWild{}} }
	u8v := func(v uint64) ty.ValTree { return ty.LeafValTree(ty.NewScalarInt(base.U128From64(v), 1)) }

	guardCond := push(&ExprLiteral{Lit: hir.Lit{Kind: hir.LitBool, Bool: true}}, ty.Types.Bool)
	sub := binding("inner", next())
	allPats := Pat{Ty: ty.Types.I32, Span: sp(next()), Kind: &PatOr{Pats: []Pat{
		{Ty: ty.Types.I32, Kind: &PatMissing{}},
		wild(),
		{Ty: ty.Types.I32, Kind: &PatBinding{Name: "x", Mode: hir.BindingRefMut, Var: LocalVarId{hid(90)}, Ty: ty.NewMutRef(ty.Types.I32), Subpattern: &sub, IsPrimary: true, IsShorthand: true}},
		{Ty: adtTy, Kind: &PatVariant{AdtDef: adt, VariantIndex: 0, Subpatterns: []FieldPat{{Field: 0, Pattern: wild()}}}},
		{Ty: ty.NewTup(ty.Types.I32), Kind: &PatLeaf{Subpatterns: []FieldPat{{Field: 0, Pattern: binding("l", 91)}}}},
		{Ty: ty.NewImmRef(ty.Types.I32), Kind: &PatDeref{Subpattern: &Pat{Ty: ty.Types.I32, Kind: &PatNever{}}}},
		{Ty: ty.Types.I32, Kind: &PatDerefPattern{Subpattern: &Pat{Ty: ty.Types.I32, Kind: &PatError{}}, Borrow: ty.DerefPatBorrowMode{Kind: ty.DerefPatBox}}},
		{Ty: ty.Types.I32, Kind: &PatConstant{Value: ty.NewIntConst(ty.Types.I32, base.U128From64(5))}},
		{Ty: ty.Types.U8, Kind: &PatRange{Lo: FiniteBoundary(u8v(1)), Hi: PatRangeBoundary{Kind: BoundaryPosInfinity}, End: hir.RangeIncluded, Ty: ty.Types.U8}},
		{Ty: ty.NewSlice(ty.Types.I32), Kind: &PatSlice{Prefix: []Pat{wild()}, Slice: &Pat{Ty: ty.NewSlice(ty.Types.I32), Kind: &PatWild{}}, Suffix: []Pat{binding("last", 92)}}},
		{Ty: ty.NewArrayUsize(ty.Types.I32, 2), Kind: &PatArray{Prefix: []Pat{wild(), wild()}}},
		{Ty: ty.Types.I32, Kind: &PatGuard{Subpattern: &Pat{Ty: ty.Types.I32, Kind: &PatWild{}}, Condition: guardCond}},
	}}}

	var stmts []StmtId
	stmt := func(e ExprId) {
		stmts = append(stmts, t.PushStmt(Stmt{Kind: &StmtExpr{Scope: scope(ScopeNode), Expr: e}}))
	}

	// Expressions, in ExprKind declaration order.
	inner := unit()
	stmt(push(&ExprScope{RegionScope: scope(ScopeDestruction), HirId: hid(next()), Value: inner}, ty.Types.Unit))
	thenB := push(&ExprBlock{Block: block(nil, 0, false)}, ty.Types.Unit)
	elseB := push(&ExprBlock{Block: block(nil, 0, false)}, ty.Types.Unit)
	stmt(push(&ExprIf{IfThenScope: scope(ScopeIfThen), Cond: guardCond, Then: thenB, Else: elseB, HasElse: true}, ty.Types.Unit))
	fnTy := ty.NewFnDef(did(30), ty.GenericArgs{})
	fn := push(&ExprZstLiteral{}, fnTy)
	stmt(push(&ExprCall{Ty: fnTy, Fun: fn, Args: []ExprId{i32(), i32()}, FromHirCall: true, FnSpan: sp(next())}, ty.Types.Unit))
	stmt(push(&ExprByUse{Expr: i32(), Span: sp(next())}, ty.Types.I32))
	stmt(push(&ExprDeref{Arg: push(&ExprStaticRef{Ty: ty.NewImmRef(ty.Types.I32), DefId: did(31)}, ty.NewImmRef(ty.Types.I32))}, ty.Types.I32))
	stmt(push(&ExprBinary{Op: hir.BinShl, Lhs: i32(), Rhs: i32()}, ty.Types.I32))
	stmt(push(&ExprLogicalOp{Op: LogicalOr, Lhs: guardCond, Rhs: guardCond}, ty.Types.Bool))
	stmt(push(&ExprUnary{Op: hir.UnNeg, Arg: i32()}, ty.Types.I32))
	stmt(push(&ExprCast{Source: i32()}, ty.Types.I64))
	stmt(push(&ExprValueExpr{Source: i32()}, ty.Types.I32))
	stmt(push(&ExprNeverToAny{Source: push(&ExprReturn{}, ty.Types.Never)}, ty.Types.I32))
	stmt(push(&ExprPointerCoercion{Cast: ty.PointerCoercion{Kind: ty.ReifyFnPointer}, Source: fn, IsFromAsCast: true}, ty.Types.Unit))
	stmt(push(&ExprLoop{Body: push(&ExprBreak{Label: scope(ScopeNode), Value: i32(), HasValue: true}, ty.Types.Never)}, ty.Types.I32))
	stateVar := push(&ExprVarRef{Id: LocalVarId{hid(93)}}, ty.Types.U8)
	lmArm := t.PushArm(Arm{Pattern: &Pat{Ty: ty.Types.U8, Kind: &PatWild{}},
		Body:  push(&ExprConstContinue{Label: scope(ScopeNode), Value: push(&ExprNonHirLiteral{Lit: ty.NewScalarInt(base.U128From64(3), 1)}, ty.Types.U8)}, ty.Types.Never),
		HirId: hid(next()), Scope: scope(ScopeNode), Span: sp(next())})
	stmt(push(&ExprLoopMatch{State: stateVar, RegionScope: scope(ScopeNode), MatchData: LoopMatchMatchData{Scrutinee: stateVar, Arms: []ArmId{lmArm}, Span: sp(next())}}, ty.Types.Unit))
	letPat := binding("y", next())
	stmt(push(&ExprLet{Expr: i32(), Pat: &letPat}, ty.Types.Bool))
	arm1 := t.PushArm(Arm{Pattern: &allPats, Guard: guardCond, HasGuard: true, Body: push(&ExprContinue{Label: scope(ScopeNode)}, ty.Types.Never),
		HirId: hid(next()), Scope: scope(ScopeMatchGuard), Span: sp(next())})
	stmt(push(&ExprMatch{Scrutinee: i32(), Arms: []ArmId{arm1}, MatchSource: hir.MatchSource{Kind: hir.MatchTryDesugar, TryDesugarId: hid(94)}}, ty.Types.Unit))
	stmt(push(&ExprAssign{Lhs: push(&ExprVarRef{Id: LocalVarId{hid(90)}}, ty.Types.I32), Rhs: i32()}, ty.Types.Unit))
	stmt(push(&ExprAssignOp{Op: hir.SubAssign, Lhs: push(&ExprUpvarRef{ClosureDefId: did(40), VarHirId: LocalVarId{hid(95)}}, ty.Types.I32), Rhs: i32()}, ty.Types.Unit))
	stmt(push(&ExprField{Lhs: push(&ExprVarRef{Id: LocalVarId{hid(96)}}, adtTy), VariantIndex: 0, Name: 0}, ty.Types.I32))
	arr := ty.NewArrayUsize(ty.Types.I32, 3)
	stmt(push(&ExprIndex{Lhs: push(&ExprRepeat{Value: i32(), Count: ty.NewUsizeConst(3)}, arr), Index: push(&ExprArray{Fields: []ExprId{i32()}}, ty.Types.Usize)}, ty.Types.I32))
	stmt(push(&ExprBorrow{BorrowKind: BorrowMutTwoPhase, Arg: i32()}, ty.NewMutRef(ty.Types.I32)))
	stmt(push(&ExprRawBorrow{Mutability: ty.Mut, Arg: i32()}, ty.NewPtr(ty.Types.I32, ty.Mut)))
	stmt(push(&ExprReturn{Value: unit(), HasValue: true}, ty.Types.Never))
	stmt(push(&ExprBecome{Value: push(&ExprCall{Ty: fnTy, Fun: fn, FromHirCall: true, FnSpan: sp(next())}, ty.Types.Unit)}, ty.Types.Never))
	stmt(push(&ExprConstBlock{Did: did(41), Args: ty.NewArgsFromTys(ty.Types.I32)}, ty.Types.I32))
	stmt(push(&AdtExpr{AdtDef: adt, VariantIndex: 0, Fields: []FieldExpr{{Name: 0, Expr: i32()}},
		Base: AdtExprBase{Kind: AdtBaseBase, Fru: FruInfo{Base: push(&ExprVarRef{Id: LocalVarId{hid(96)}}, adtTy), FieldTypes: []*ty.Ty{ty.Types.I32}}}}, adtTy))
	stmt(push(&AdtExpr{AdtDef: adt, VariantIndex: 1, Base: AdtExprBase{Kind: AdtBaseDefaultFields}}, adtTy))
	stmt(push(&ExprPlaceTypeAscription{Source: i32(), UserTySpan: sp(next())}, ty.Types.I32))
	stmt(push(&ExprValueTypeAscription{Source: i32(), UserTySpan: sp(next())}, ty.Types.I32))
	stmt(push(&ExprPlaceUnwrapUnsafeBinder{Source: i32()}, ty.Types.I32))
	stmt(push(&ExprValueUnwrapUnsafeBinder{Source: i32()}, ty.Types.I32))
	stmt(push(&ExprWrapUnsafeBinder{Source: i32()}, ty.Types.I32))
	upvar := push(&ExprBorrow{BorrowKind: BorrowMutClosureCapture, Arg: push(&ExprVarRef{Id: LocalVarId{hid(97)}}, ty.Types.I32)}, ty.NewMutRef(ty.Types.I32))
	upvarArg := upvar - 1
	cloTy := ty.NewClosure(did(40), ty.NewClosureArgs(ty.GenericArgs{}, ty.Types.I8, ty.NewFnPtr(ty.NewFnSig(nil, ty.Types.Unit, false, ty.Safe, ty.AbiRustCall)), ty.NewTup(ty.NewMutRef(ty.Types.I32))).Args)
	stmt(push(&ClosureExpr{ClosureId: did(40), Args: ty.UpvarArgsOf(cloTy), Upvars: []ExprId{upvar}}, cloTy))
	stmt(push(&ExprNamedConst{DefId: did(42), Args: ty.GenericArgs{}}, ty.Types.I32))
	stmt(push(&ExprConstParam{Param: ty.ParamConst{Index: 0, Name: "N"}, DefId: did(43)}, ty.Types.Usize))
	asmBlock := block(nil, 0, false)
	stmt(push(&InlineAsmExpr{AsmMacro: hir.AsmMacroAsm,
		Template: []hir.InlineAsmTemplatePiece{{String: "mov "}, {IsPlaceholder: true, OperandIdx: 0, Span: sp(next())}},
		Operands: []InlineAsmOperand{
			&AsmIn{Reg: hir.InlineAsmRegOrRegClass{Name: "rax"}, Expr: i32()},
			&AsmOut{Reg: hir.InlineAsmRegOrRegClass{IsClass: true, Name: "reg"}, Late: true, Expr: push(&ExprVarRef{Id: LocalVarId{hid(90)}}, ty.Types.I32), HasExpr: true},
			&AsmOut{Reg: hir.InlineAsmRegOrRegClass{IsClass: true, Name: "reg"}},
			&AsmInOut{Reg: hir.InlineAsmRegOrRegClass{IsClass: true, Name: "reg"}, Expr: push(&ExprVarRef{Id: LocalVarId{hid(90)}}, ty.Types.I32)},
			&AsmSplitInOut{Reg: hir.InlineAsmRegOrRegClass{IsClass: true, Name: "reg"}, InExpr: i32(), OutExpr: push(&ExprVarRef{Id: LocalVarId{hid(90)}}, ty.Types.I32), HasOut: true},
			&AsmConst{Def: did(44), Ty: ty.Types.I32, Span: sp(next())},
			&AsmSymFn{Value: fn},
			&AsmSymStatic{DefId: did(31)},
			&AsmLabel{Block: asmBlock},
		},
		Options:   hir.AsmNomem | hir.AsmNostack,
		LineSpans: []base.Span{sp(next())}}, ty.Types.Unit))
	stmt(push(&ExprThreadLocalRef{DefId: did(45)}, ty.NewPtr(ty.Types.I32, ty.Immut)))
	stmt(push(&ExprYield{Value: unit()}, ty.Types.Unit))
	stmt(push(&ExprReborrow{Source: push(&ExprVarRef{Id: LocalVarId{hid(98)}}, adtTy), Mutability: ty.Mut, Target: adtTy}, adtTy))

	// let (with else) and a plain let.
	letX := binding("z", next())
	elseBlk := block(nil, push(&ExprReturn{}, ty.Types.Never), true)
	stmts = append(stmts, t.PushStmt(Stmt{Kind: &StmtLet{RemainderScope: RemainderScope(hir.ItemLocalId(next()), 0), InitScope: scope(ScopeNode),
		Pattern: &letX, Initializer: i32(), HasInitializer: true, ElseBlock: elseBlk, HasElse: true, HirId: hid(next()), Span: sp(next())}}))
	letW := wild()
	stmts = append(stmts, t.PushStmt(Stmt{Kind: &StmtLet{RemainderScope: RemainderScope(hir.ItemLocalId(next()), 1), InitScope: scope(ScopeNode),
		Pattern: &letW, HirId: hid(next()), Span: sp(next())}}))

	paramPat := binding("arg", 1)
	t.PushParam(Param{Pat: &paramPat, Ty: ty.Types.I32, TySpan: sp(2), HasTySpan: true, HirId: hid(1)})
	t.PushParam(Param{Ty: ty.Types.Unit, HirId: hir.InvalidHirId})

	root := push(&ExprBlock{Block: block(stmts, unit(), true)}, ty.Types.Unit)
	return t, root, []ExprId{upvar, upvarArg}
}

// countingVisitor records how often each expression and pattern is
// visited.
type countingVisitor struct {
	VisitorBase
	exprs map[*Expr]int
	pats  int
	binds []string
}

func (v *countingVisitor) VisitExpr(e *Expr) {
	v.exprs[e]++
	WalkExpr(v, e)
}

func (v *countingVisitor) VisitPat(p *Pat) {
	v.pats++
	if b, ok := p.Kind.(*PatBinding); ok {
		v.binds = append(v.binds, b.Name)
	}
	WalkPat(v, p)
}

func TestVisitorCoverage(t *testing.T) {
	th, root, skipped := corpus()
	v := &countingVisitor{exprs: map[*Expr]int{}}
	v.Self, v.T = v, th
	v.VisitExpr(th.Expr(root))
	isSkipped := func(id ExprId) bool {
		for _, s := range skipped {
			if s == id {
				return true
			}
		}
		return false
	}
	for i := range th.Exprs {
		id := ExprId(i)
		n := v.exprs[&th.Exprs[i]]
		if n == 0 && !isSkipped(id) {
			t.Errorf("expression %v (%T) never visited", id, th.Exprs[i].Kind)
		}
		if n > 0 && isSkipped(id) {
			t.Errorf("closure upvar %v visited", id)
		}
	}
	// Every ExprKind, PatKind, StmtKind and asm operand appears in the
	// corpus.
	seen := map[string]bool{}
	for i := range th.Exprs {
		seen[typeName(th.Exprs[i].Kind)] = true
		if a, ok := th.Exprs[i].Kind.(*InlineAsmExpr); ok {
			for _, op := range a.Operands {
				seen[typeName(op)] = true
			}
		}
	}
	for i := range th.Stmts {
		seen[typeName(th.Stmts[i].Kind)] = true
		if l, ok := th.Stmts[i].Kind.(*StmtLet); ok {
			l.Pattern.WalkAlways(func(p *Pat) { seen[typeName(p.Kind)] = true })
		}
	}
	for i := range th.Arms {
		th.Arms[i].Pattern.WalkAlways(func(p *Pat) { seen[typeName(p.Kind)] = true })
	}
	for _, iface := range []string{"isExprKind", "isPatKind", "isStmtKind", "isAsmOperand"} {
		for _, name := range goVariants(t, iface) {
			if !seen[name] {
				t.Errorf("corpus lacks %s", name)
			}
		}
	}
	want := []string{"x", "inner", "l", "last", "y", "z", "arg"}
	for _, w := range want {
		found := false
		for _, b := range v.binds {
			found = found || b == w
		}
		if !found && w != "arg" {
			t.Errorf("binding %s not visited (got %v)", w, v.binds)
		}
	}
	var each []string
	th.Arms[1].Pattern.EachBinding(func(name string, _ hir.ByRef, _ *ty.Ty, _ base.Span) { each = append(each, name) })
	if strings.Join(each, ",") != "x,inner,l,last" {
		t.Errorf("EachBinding = %v", each)
	}
	if name, ok := th.Params[0].Pat.SimpleIdent(); !ok || name != "arg" {
		t.Error("SimpleIdent")
	}
	if !th.Arms[1].Pattern.HasError() || th.Params[0].Pat.HasError() {
		t.Error("HasError")
	}
}

func typeName(v any) string { return reflect.TypeOf(v).Elem().Name() }

func TestPrinterSnapshot(t *testing.T) {
	th, root, _ := corpus()
	got := Print(th, root, PrintConfig{})
	path := filepath.Join("testdata", "thir_tree.golden")
	if *update {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run with -update to create)", err)
	}
	if got != string(want) {
		t.Errorf("THIR tree differs from %s (run with -update after checking):\n%s", path, firstDiff(got, string(want)))
	}
}

func firstDiff(a, b string) string {
	al, bl := strings.Split(a, "\n"), strings.Split(b, "\n")
	for i := range min(len(al), len(bl)) {
		if al[i] != bl[i] {
			return "line " + strconv.Itoa(i+1) + ":\n got: " + al[i] + "\nwant: " + bl[i]
		}
	}
	return "length differs"
}

func TestPatRange(t *testing.T) {
	u8 := func(v uint64) PatRangeBoundary {
		return FiniteBoundary(ty.LeafValTree(ty.NewScalarInt(base.U128From64(v), 1)))
	}
	i8 := func(v int64) PatRangeBoundary {
		return FiniteBoundary(ty.LeafValTree(ty.NewScalarInt(base.U128FromI64(v), 1)))
	}
	neg, pos := PatRangeBoundary{Kind: BoundaryNegInfinity}, PatRangeBoundary{Kind: BoundaryPosInfinity}
	full := []*PatRange{
		{Lo: u8(0), Hi: u8(255), End: hir.RangeIncluded, Ty: ty.Types.U8},
		{Lo: u8(0), Hi: pos, End: hir.RangeIncluded, Ty: ty.Types.U8},
		{Lo: i8(-128), Hi: i8(127), End: hir.RangeIncluded, Ty: ty.Types.I8},
		{Lo: neg, Hi: pos, Ty: ty.Types.Char},
	}
	for _, r := range full {
		if f, ok := r.IsFullRange(); !ok || !f {
			t.Errorf("%v should be full", r)
		}
	}
	notFull := []*PatRange{
		{Lo: u8(0), Hi: u8(255), End: hir.RangeExcluded, Ty: ty.Types.U8},
		{Lo: i8(0), Hi: i8(127), End: hir.RangeIncluded, Ty: ty.Types.I8},
		{Lo: i8(-128), Hi: i8(-1), End: hir.RangeIncluded, Ty: ty.Types.I8},
	}
	for _, r := range notFull {
		if f, ok := r.IsFullRange(); !ok || f {
			t.Errorf("%v should not be full", r)
		}
	}
	neg5 := &PatRange{Lo: i8(-5), Hi: i8(5), End: hir.RangeExcluded, Ty: ty.Types.I8}
	for v, want := range map[int64]bool{-6: false, -5: true, 0: true, 4: true, 5: false, 100: false} {
		c := ty.NewIntConst(ty.Types.I8, base.U128FromI64(v))
		if in, ok := neg5.Contains(c); !ok || in != want {
			t.Errorf("-5..5 contains %d = %v", v, in)
		}
	}
	if s, want := neg5.String(), ty.NewIntConst(ty.Types.I8, base.U128FromI64(-5)).String()+".."+ty.NewIntConst(ty.Types.I8, base.U128From64(5)).String(); s != want {
		t.Errorf("String = %q, want %q", s, want)
	}
	a := &PatRange{Lo: u8(0), Hi: u8(10), End: hir.RangeExcluded, Ty: ty.Types.U8}
	b := &PatRange{Lo: u8(10), Hi: pos, End: hir.RangeIncluded, Ty: ty.Types.U8}
	c := &PatRange{Lo: u8(9), Hi: u8(9), End: hir.RangeIncluded, Ty: ty.Types.U8}
	if o, _ := a.Overlaps(b); o {
		t.Error("0..10 and 10.. do not overlap")
	}
	if o, _ := a.Overlaps(c); !o {
		t.Error("0..10 and 9..=9 overlap")
	}

	// Floats compare numerically, with -0 == +0 and NaN unordered.
	f32 := func(bits uint64) PatRangeBoundary {
		return FiniteBoundary(ty.LeafValTree(ty.NewScalarInt(base.U128From64(bits), 4)))
	}
	one, mone, zero, mzero, nan := f32(0x3f800000), f32(0xbf800000), f32(0), f32(0x80000000), f32(0x7fc00000)
	cmp := func(x, y PatRangeBoundary) int {
		c, ok := x.CompareWith(y, ty.Types.F32)
		if !ok {
			return 99
		}
		return c
	}
	if cmp(mone, one) >= 0 || cmp(one, mone) <= 0 || cmp(zero, mzero) != 0 || cmp(nan, one) != 99 ||
		cmp(neg, mone) >= 0 || cmp(pos, one) <= 0 || cmp(mone, f32(0xc0000000)) <= 0 {
		t.Error("float comparisons")
	}
	if c, _ := i8(-1).CompareWith(i8(1), ty.Types.I8); c >= 0 {
		t.Error("signed comparison")
	}
	if c, _ := u8(255).CompareWith(u8(1), ty.Types.U8); c <= 0 {
		t.Error("unsigned comparison")
	}
	lo, hi, _ := NumericMinAndMaxAsBits(ty.Types.I16)
	if lo != base.U128From64(0x8000) || hi != base.U128From64(0x7fff) {
		t.Errorf("i16 min/max bits %v %v", lo, hi)
	}
	lo, hi, _ = NumericMinAndMaxAsBits(ty.Types.F64)
	if lo != base.U128From64(0xfff0000000000000) || hi != base.U128From64(0x7ff0000000000000) {
		t.Errorf("f64 min/max bits %v %v", lo, hi)
	}
}
