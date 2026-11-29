package mir

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/ty"
)

type tracer struct {
	VisitorBase
	log []string
}

func (t *tracer) VisitLocal(l Local, ctx PlaceContext, loc Location) {
	t.log = append(t.log, fmt.Sprintf("%v local %v %v", loc, l, ctx))
}

func (t *tracer) VisitConstOperand(c *ConstOperand, loc Location) {
	t.log = append(t.log, fmt.Sprintf("%v const", loc))
	SuperConstOperand(t, c, loc)
}

func (t *tracer) VisitTy(x *ty.Ty, ctx TyContext) {
	where := []string{"LocalDecl", "ReturnTy", "YieldTy", "ResumeTy", "Location"}[ctx.Kind]
	if ctx.Kind == TyCtxLocalDecl {
		where += "(" + ctx.Local.String() + ")"
	}
	t.log = append(t.log, fmt.Sprintf("ty %v %s", x, where))
}

func (t *tracer) VisitTyConst(c *ty.Const, loc Location) {
	t.log = append(t.log, fmt.Sprintf("%v tyconst %v", loc, c))
}

func (t *tracer) VisitArgs(a ty.GenericArgs, loc Location) {
	t.log = append(t.log, fmt.Sprintf("%v args %v", loc, a))
}

func ci(v uint64, t *ty.Ty, size uint8) Operand {
	return ConstFromScalar(t, Scalar{Int: ty.NewScalarInt(base.U128From64(v), size)}, base.Span{})
}

// visitBody exercises every statement kind and the main rvalue, operand,
// projection and terminator forms.
func visitBody() (*Body, *ty.AdtDef) {
	T := ty.Types
	adt := ty.NewAdtDef(base.DefId{Krate: 0, Index: 7}, ty.AdtStruct, []ty.VariantDef{{Name: "S", Fields: []ty.FieldDef{{Name: "0"}}}}, ty.ReprOptions{}, 0)
	adtTy := ty.NewAdt(adt, ty.NewArgsFromTys(T.I32))
	arr2 := ty.NewArrayUsize(T.I32, 2)
	locals := []LocalDecl{
		NewLocalDecl(T.I32, base.Span{}),
		NewLocalDecl(ty.NewRef(arr2, ty.Mut), base.Span{}),
		NewLocalDecl(T.Usize, base.Span{}),
		NewLocalDecl(T.I32, base.Span{}),
		NewLocalDecl(ty.NewTup(T.I32, T.Bool), base.Span{}),
		NewLocalDecl(adtTy, base.Span{}),
		NewLocalDecl(ty.NewRef(arr2, ty.Mut), base.Span{}),
		NewLocalDecl(ty.NewImmPtr(T.I32), base.Span{}),
		NewLocalDecl(ty.NewArrayUsize(T.I32, 4), base.Span{}),
		NewLocalDecl(T.Bool, base.Span{}),
	}
	p := PlaceFromLocal
	fnTy := ty.NewFnDef(base.DefId{Krate: 0, Index: 9}, ty.GenericArgs{})
	si := SourceInfo{}
	b0 := BasicBlockData{
		Statements: []Statement{
			NewStorageLive(si, 2),
			NewAssign(si, p(2), &Use{Operand: ci(1, T.Usize, 8)}),
			NewAssign(si, p(3), &Use{Operand: CopyOf(p(1).Deref().ProjectDeeper(IndexElem(2)))}),
			NewAssign(si, p(1).Deref().ProjectDeeper(ConstantIndexElem(0, 2, false)), &Use{Operand: MoveOf(p(3))}),
			NewAssign(si, p(4), &BinaryOp{Op: BinAddWithOverflow, Lhs: CopyOf(p(3)), Rhs: ci(2, T.I32, 4)}),
			NewSetDiscriminant(si, p(5), 1),
			NewAssign(si, p(6), &Ref{Kind: BorrowMut, Place: p(1).Deref()}),
			NewAssign(si, p(7), &RawPtr{Kind: RawPtrConst, Place: p(3)}),
			NewAssign(si, p(8), &Repeat{Operand: CopyOf(p(3)), Count: ty.NewUsizeConst(4)}),
			NewAssign(si, p(2), &Cast{Kind: SimpleCast(CastIntToInt), Operand: MoveOf(p(3)), Ty: T.Usize}),
			{SourceInfo: si, Kind: StmtIntrinsic, Intrinsic: &NonDivergingIntrinsic{Kind: IntrinsicAssume, Src: CopyOf(p(9))}},
			NewAssign(si, p(5), &Aggregate{Kind: &AggregateKind{Kind: AggAdt, Def: adt.Did, Args: ty.NewArgsFromTys(T.I32), ActiveField: NoField}, Operands: []Operand{MoveOf(p(3))}}),
			NewAssign(si, p(3), &Use{Operand: CopyOf(p(4).ProjectDeeper(FieldElem(0, T.I32)))}),
			NewStorageDead(si, 2),
		},
		Terminator: &Terminator{Kind: &Call{Func: ZeroSizedConstant(fnTy, base.Span{}), Args: []Spanned[Operand]{{Node: MoveOf(p(3))}}, Destination: ReturnPlaceP, Target: 1, Unwind: UnwindActionContinue}},
	}
	blocks := []BasicBlockData{
		b0,
		{Terminator: &Terminator{Kind: &Drop{Place: p(5), Target: 2, Unwind: UnwindActionContinue, Drop: NoBlock}}},
		{Terminator: &Terminator{Kind: &Assert{Cond: CopyOf(p(9)), Expected: true, Msg: &AssertKind{Kind: AssertBoundsCheck, A: CopyOf(p(2)), B: ci(3, T.Usize, 8)}, Target: 3, Unwind: UnwindActionContinue}}},
		{Terminator: &Terminator{Kind: &Return{}}},
	}
	scopes := []SourceScopeData{{ParentScope: NoSourceScope, InlinedParentScope: NoSourceScope}}
	dbg := []VarDebugInfo{{Name: "x", Place: p(3)}}
	return NewBody(ItemSource(base.DefId{Krate: 0, Index: 1}), blocks, scopes, locals, 1, dbg, base.Span{}, nil), adt
}

func TestVisitorCoverage(t *testing.T) {
	b, _ := visitBody()
	tr := &tracer{}
	WalkBody(tr, b)
	want := []string{
		"bb0[0] local _3 NonUse(VarDebugInfo)",
		"bb0[0] local _2 NonUse(StorageLive)",
		"bb0[1] local _2 MutatingUse(Store)",
		"bb0[1] const",
		"ty usize Location",
		"bb0[2] local _3 MutatingUse(Store)",
		"bb0[2] local _1 NonMutatingUse(Projection)",
		"bb0[2] local _2 NonMutatingUse(Copy)",
		"bb0[3] local _1 MutatingUse(Projection)",
		"bb0[3] local _3 NonMutatingUse(Move)",
		"bb0[4] local _4 MutatingUse(Store)",
		"bb0[4] local _3 NonMutatingUse(Copy)",
		"bb0[4] const",
		"ty i32 Location",
		"bb0[5] local _5 MutatingUse(SetDiscriminant)",
		"bb0[6] local _6 MutatingUse(Store)",
		"bb0[6] local _1 MutatingUse(Projection)",
		"bb0[7] local _7 MutatingUse(Store)",
		"bb0[7] local _3 NonMutatingUse(RawBorrow)",
		"bb0[8] local _8 MutatingUse(Store)",
		"bb0[8] local _3 NonMutatingUse(Copy)",
		"bb0[8] tyconst 4",
		"bb0[9] local _2 MutatingUse(Store)",
		"bb0[9] local _3 NonMutatingUse(Move)",
		"ty usize Location",
		"bb0[10] local _9 NonMutatingUse(Copy)",
		"bb0[11] local _5 MutatingUse(Store)",
		"bb0[11] args [i32]",
		"bb0[11] local _3 NonMutatingUse(Move)",
		"bb0[12] local _3 MutatingUse(Store)",
		"bb0[12] local _4 NonMutatingUse(Projection)",
		"ty i32 Location",
		"bb0[13] local _2 NonUse(StorageDead)",
		"bb0[14] const",
		"ty fn item {DefId(0:9)} Location",
		"bb0[14] local _3 NonMutatingUse(Move)",
		"bb0[14] local _0 MutatingUse(Call)",
		"bb1[0] local _5 MutatingUse(Drop)",
		"bb2[0] local _9 NonMutatingUse(Copy)",
		"bb2[0] local _2 NonMutatingUse(Copy)",
		"bb2[0] const",
		"ty usize Location",
		"bb3[0] local _0 NonMutatingUse(Move)",
		"ty i32 ReturnTy",
	}
	for i, l := range b.LocalDecls {
		want = append(want, fmt.Sprintf("ty %v LocalDecl(%v)", l.Ty, Local(i)))
	}
	if !slices.Equal(tr.log, want) {
		t.Errorf("visit trace mismatch:\n%s", diffLines(tr.log, want))
	}
}

func diffLines(got, want []string) string {
	var sb strings.Builder
	n := max(len(got), len(want))
	for i := range n {
		g, w := "", ""
		if i < len(got) {
			g = got[i]
		}
		if i < len(want) {
			w = want[i]
		}
		mark := "  "
		if g != w {
			mark = "! "
		}
		fmt.Fprintf(&sb, "%s%-55s | %s\n", mark, g, w)
	}
	return sb.String()
}

// renamer swaps two locals everywhere and replaces i32 with i64.
type renamer struct {
	MutVisitorBase
	a, b Local
}

func (r *renamer) VisitLocal(l *Local, _ PlaceContext, _ Location) {
	switch *l {
	case r.a:
		*l = r.b
	case r.b:
		*l = r.a
	}
}

func (r *renamer) VisitTy(t **ty.Ty, _ TyContext) {
	if *t == ty.Types.I32 {
		*t = ty.Types.I64
	}
}

func TestMutVisitorRewritesClone(t *testing.T) {
	orig, _ := visitBody()
	b := orig.Clone()
	WalkBodyMut(&renamer{a: 2, b: 3}, b)
	s := b.Block(0).Statements
	if s[0].Local != 3 || s[1].Place.Local != 3 {
		t.Errorf("storage/assign locals not renamed: %v %v", s[0].Local, s[1].Place.Local)
	}
	// _3 = copy (*_1)[_2]  becomes  _2 = copy (*_1)[_3]
	if s[2].Place.Local != 2 || s[2].Rvalue.(*Use).Operand.Place.Projection.At(1).Local != 3 {
		t.Errorf("index projection not rewritten")
	}
	// The field type in `copy (_4.0: i32)` becomes i64, reinterned.
	if e := s[12].Rvalue.(*Use).Operand.Place.Projection.At(0); e.Ty != ty.Types.I64 {
		t.Errorf("field type not rewritten: %v", e.Ty)
	}
	// Constant types are rewritten in the clone only.
	if c := s[4].Rvalue.(*BinaryOp).Rhs.Const; c.Const.Ty != ty.Types.I64 {
		t.Errorf("const type not rewritten")
	}
	if c := orig.Block(0).Statements[4].Rvalue.(*BinaryOp).Rhs.Const; c.Const.Ty != ty.Types.I32 {
		t.Errorf("original body mutated through a shared constant")
	}
	if orig.Block(0).Statements[0].Local != 2 || orig.LocalDecls[0].Ty != ty.Types.I32 {
		t.Errorf("original body mutated")
	}
	if b.LocalDecls[0].Ty != ty.Types.I64 || b.VarDebugInfo[0].Place.Local != 2 {
		t.Errorf("decls/debuginfo not rewritten")
	}
}

func TestVisitPlacesWith(t *testing.T) {
	b, _ := visitBody()
	var n int
	VisitPlacesWith(b, func(p Place, ctx PlaceContext) {
		if p.Local == 1 && !p.Projection.IsEmpty() {
			n++
		}
	})
	if n != 3 {
		t.Errorf("projected places of _1: %d, want 3", n)
	}
}

func TestVisitTypesStops(t *testing.T) {
	b, _ := visitBody()
	if b.HasParam() {
		t.Errorf("monomorphic body reported generic")
	}
	b.LocalDecls[3].Ty = ty.NewParam(0, "T")
	if !b.HasParam() {
		t.Errorf("generic body not detected")
	}
}

// refWrapper wraps every type it visits in a shared reference: a
// non-idempotent fold.
type refWrapper struct{ MutVisitorBase }

func (*refWrapper) VisitTy(t **ty.Ty, _ TyContext) { *t = ty.NewRef(*t, ty.Immut) }

// TestMutVisitorFoldsReturnTyOnce checks that the return type is folded
// once, through _0's declaration (rustc visits a copy as ReturnTy).
func TestMutVisitorFoldsReturnTyOnce(t *testing.T) {
	orig, _ := visitBody()
	b := orig.Clone()
	WalkBodyMut(&refWrapper{}, b)
	if want := ty.NewRef(orig.LocalDecls[0].Ty, ty.Immut); b.LocalDecls[0].Ty != want {
		t.Errorf("return type folded to %v, want %v", b.LocalDecls[0].Ty, want)
	}
}
