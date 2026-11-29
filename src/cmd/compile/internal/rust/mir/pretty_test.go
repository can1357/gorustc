package mir

import (
	"strings"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/ty"
)

// fakeEnv prints only primitive types; any definition lookup panics.
type fakeEnv struct {
	ty.PrintEnv
}

func (fakeEnv) DefKind(base.DefId) base.DefKind { return base.DefFn }
func (fakeEnv) DefKey(base.DefId) ty.DefKey {
	return ty.DefKey{Parent: base.InvalidDefIndex, Data: ty.DisambiguatedDefPathData{Data: ty.DefPathData{Kind: ty.DPCrateRoot}}}
}
func (fakeEnv) DefPathStr(base.DefId) string                         { return "f" }
func (fakeEnv) AdtDef(base.DefId) *ty.AdtDef                         { panic("AdtDef") }
func (fakeEnv) StaticMutability(base.DefId) ty.Mutability            { return ty.Mut }
func (fakeEnv) IsForeignItem(base.DefId) bool                        { return false }
func (fakeEnv) ClosureCaptureNames(base.DefId) []string              { return []string{"x"} }
func (fakeEnv) DefSpan(base.DefId) base.Span                         { return base.Span{} }
func (fakeEnv) SpanString(base.Span) string                          { return "a.rs:1:1: 1:2" }
func (fakeEnv) TryGetGlobalAlloc(AllocId) (GlobalAlloc, bool)        { return GlobalAlloc{}, false }
func (fakeEnv) EvalStaticInitializer(base.DefId) (*Allocation, bool) { return nil, false }
func (fakeEnv) RequiresCallerLocation(ty.InstanceKind) bool          { return false }
func (fakeEnv) DestructureConst(ConstValue, *ty.Ty) (VariantIdx, []ConstValue, []*ty.Ty, bool) {
	return 0, nil, nil, false
}

func TestFormatTerminators(t *testing.T) {
	p := PlaceFromLocal
	env := fakeEnv{}
	async := ty.CoroutineKind{Tag: ty.DesugaredCoroutine, Desugaring: ty.DesugarAsync, Source: ty.SourceFn}
	gen := ty.CoroutineKind{Tag: ty.DesugaredCoroutine, Desugaring: ty.DesugarGen, Source: ty.SourceBlock}
	plain := ty.CoroutineKind{Tag: ty.PlainCoroutine}
	cases := []struct {
		k    TerminatorKind
		want string
	}{
		{&Yield{Value: CopyOf(p(1)), Resume: 2, ResumeArg: p(2), Drop: 4}, "_2 = yield(copy _1) -> [resume: bb2, drop: bb4]"},
		{&Yield{Value: MoveOf(p(1)), Resume: 2, ResumeArg: p(2), Drop: NoBlock}, "_2 = yield(move _1) -> bb2"},
		{&CoroutineDrop{}, "coroutine_drop"},
		{&UnwindTerminate{Reason: TerminateAbi}, "terminate(abi)"},
		{&UnwindResume{}, "resume"},
		{&TailCall{Func: CopyOf(p(1)), Args: []Spanned[Operand]{{Node: MoveOf(p(2))}}}, "tailcall copy _1(move _2)"},
		{&Call{Func: CopyOf(p(1)), Destination: p(0), Target: NoBlock, Unwind: UnwindActionContinue}, "_0 = copy _1() -> unwind continue"},
		{&Call{Func: CopyOf(p(1)), Destination: p(0), Target: NoBlock, Unwind: UnwindActionCleanup(3)}, "_0 = copy _1() -> bb3"},
		{&Call{Func: CopyOf(p(1)), Destination: p(0), Target: 1, Unwind: UnwindActionUnreachable}, "_0 = copy _1() -> [return: bb1, unwind unreachable]"},
		{&Drop{Place: p(1), Target: 1, Unwind: UnwindActionContinue, Drop: 2}, "drop(_1) -> [return: bb1, drop: bb2, unwind continue]"},
		{&Drop{Place: p(1), Target: 1, Unwind: UnwindActionCleanup(3), Drop: 2}, "drop(_1) -> [return: bb1, unwind: bb3, drop: bb2]"},
		{&Assert{Cond: CopyOf(p(1)), Expected: true, Msg: &AssertKind{Kind: AssertNullPointerDereference}, Target: 1, Unwind: UnwindActionUnreachable},
			`assert(copy _1, "null pointer dereference occurred") -> [success: bb1, unwind unreachable]`},
		{&Assert{Cond: CopyOf(p(1)), Msg: &AssertKind{Kind: AssertResumedAfterReturn, Coroutine: async}, Target: 1, Unwind: UnwindActionContinue},
			"assert(!copy _1, \"`async fn` resumed after completion\") -> [success: bb1, unwind continue]"},
		{&Assert{Cond: CopyOf(p(1)), Msg: &AssertKind{Kind: AssertResumedAfterPanic, Coroutine: gen}, Target: 1, Unwind: UnwindActionCleanup(2)},
			"assert(!copy _1, \"`gen fn` should just keep returning `None` after panicking\") -> [success: bb1, unwind: bb2]"},
		{&Assert{Cond: CopyOf(p(1)), Msg: &AssertKind{Kind: AssertResumedAfterDrop, Coroutine: plain}, Target: 1, Unwind: UnwindActionContinue},
			"assert(!copy _1, \"coroutine resumed after async drop\") -> [success: bb1, unwind continue]"},
		{&Assert{Cond: CopyOf(p(1)), Msg: &AssertKind{Kind: AssertMisalignedPointerDereference, A: CopyOf(p(2)), B: CopyOf(p(3))}, Target: 1, Unwind: UnwindActionTerminate(TerminateAbi)},
			`assert(!copy _1, "misaligned pointer dereference: address must be a multiple of {} but is {}", copy _2, copy _3) -> [success: bb1, unwind terminate(abi)]`},
		{&Assert{Cond: CopyOf(p(1)), Msg: &AssertKind{Kind: AssertOverflow, Op: BinShr, A: CopyOf(p(2)), B: CopyOf(p(3))}, Target: 1, Unwind: UnwindActionContinue},
			"assert(!copy _1, \"attempt to shift right by `{}`, which would overflow\", copy _3) -> [success: bb1, unwind continue]"},
		{&Assert{Cond: CopyOf(p(1)), Msg: &AssertKind{Kind: AssertInvalidEnumConstruction, A: CopyOf(p(2))}, Target: 1, Unwind: UnwindActionContinue},
			`assert(!copy _1, "trying to construct an enum from an invalid value {}", copy _2) -> [success: bb1, unwind continue]`},
		{&InlineAsm{Template: []hir.InlineAsmTemplatePiece{{String: "mov {{x}} "}, {IsPlaceholder: true, OperandIdx: 0}, {IsPlaceholder: true, OperandIdx: 1, Modifier: 'e'}},
			Operands: []InlineAsmOperand{
				{Kind: AsmOpIn, Reg: hir.InlineAsmRegOrRegClass{IsClass: true, Name: "reg"}, Value: CopyOf(p(1))},
				{Kind: AsmOpOut, Reg: hir.InlineAsmRegOrRegClass{Name: "eax"}, Late: true, Place: p(2), HasPlace: true},
				{Kind: AsmOpInOut, Reg: hir.InlineAsmRegOrRegClass{IsClass: true, Name: "reg"}, Value: MoveOf(p(3))},
				{Kind: AsmOpLabel, TargetIndex: 1},
			},
			Options: hir.AsmNomem | hir.AsmNostack, Targets: []BasicBlock{1, 2}, Unwind: UnwindActionUnreachable},
			`asm!("mov {{{{x}}}} {0}{1:e}", in(reg) copy _1, lateout("eax") _2, inout(reg) move _3 => _, label 1, options(NOMEM | NOSTACK)) -> [return: bb1, label: bb2, unwind unreachable]`},
		{&InlineAsm{Template: []hir.InlineAsmTemplatePiece{{String: "ud2"}}, Options: hir.AsmNoreturn, Unwind: UnwindActionContinue},
			`asm!("ud2", options(NORETURN)) -> unwind continue`},
	}
	for _, c := range cases {
		if got := FormatTerminator(env, nil, &Terminator{Kind: c.k}); got != c.want {
			t.Errorf("got  %s\nwant %s", got, c.want)
		}
	}
}

func TestFormatStatementsAndRvalues(t *testing.T) {
	p := PlaceFromLocal
	env := fakeEnv{}
	T := ty.Types
	stmts := []struct {
		s    Statement
		want string
	}{
		{NewSetDiscriminant(SourceInfo{}, p(1).Deref(), 2), "discriminant((*_1)) = 2"},
		{Statement{Kind: StmtIntrinsic, Intrinsic: &NonDivergingIntrinsic{Kind: IntrinsicCopyNonOverlapping, Src: CopyOf(p(1)), Dst: CopyOf(p(2)), Count: CopyOf(p(3))}},
			"copy_nonoverlapping(dst = copy _2, src = copy _1, count = copy _3)"},
		{Statement{Kind: StmtIntrinsic, Intrinsic: &NonDivergingIntrinsic{Kind: IntrinsicAssume, Src: MoveOf(p(1))}}, "assume(move _1)"},
		{Statement{Kind: StmtConstEvalCounter}, "ConstEvalCounter"},
		{NewNop(SourceInfo{}), "nop"},
	}
	for _, c := range stmts {
		if got := FormatStatement(env, nil, &c.s); got != c.want {
			t.Errorf("got %q want %q", got, c.want)
		}
	}
	rvs := []struct {
		rv   Rvalue
		want string
	}{
		{&Use{Operand: CopyOf(p(1)), NoRetag: true}, "no_retag copy _1"},
		{&Use{Operand: RuntimeChecksOf(UbChecks)}, "UbChecks"},
		{&Ref{Kind: BorrowMut, Place: p(1)}, "&mut _1"},
		{&RawPtr{Kind: RawPtrMut, Place: p(1)}, "&raw mut _1"},
		{&RawPtr{Kind: RawPtrFakeForPtrMetadata, Place: p(1)}, "&raw const (fake) _1"},
		{&CopyForDeref{Place: p(1).Deref()}, "deref_copy (*_1)"},
		{&Discriminant{Place: p(1)}, "discriminant(_1)"},
		{&UnaryOp{Op: UnPtrMetadata, Operand: CopyOf(p(1))}, "PtrMetadata(copy _1)"},
		{&BinaryOp{Op: BinCmp, Lhs: CopyOf(p(1)), Rhs: CopyOf(p(2))}, "Cmp(copy _1, copy _2)"},
		{&BinaryOp{Op: BinOffset, Lhs: CopyOf(p(1)), Rhs: CopyOf(p(2))}, "Offset(copy _1, copy _2)"},
		{&Cast{Kind: PointerCoercionCast(ty.PointerCoercion{Kind: ty.MutToConstPointer}, CoercionImplicit), Operand: MoveOf(p(1)), Ty: ty.NewImmPtr(T.I32)},
			"move _1 as *const i32 (PointerCoercion(MutToConstPointer, Implicit))"},
		{&Cast{Kind: PointerCoercionCast(ty.PointerCoercion{Kind: ty.ReifyFnPointer, Safety: ty.Unsafe}, CoercionAsCast), Operand: MoveOf(p(1)), Ty: T.Usize},
			"move _1 as usize (PointerCoercion(ReifyFnPointer(Unsafe), AsCast))"},
		{&Cast{Kind: SimpleCast(CastTransmute), Operand: MoveOf(p(1)), Ty: T.U32}, "move _1 as u32 (Transmute)"},
		{&Aggregate{Kind: &AggregateKind{Kind: AggTuple}, Operands: []Operand{MoveOf(p(1))}}, "(move _1,)"},
		{&Aggregate{Kind: &AggregateKind{Kind: AggTuple}}, "()"},
		{&Aggregate{Kind: &AggregateKind{Kind: AggArray, Ty: T.U8}}, "[]"},
		{&Aggregate{Kind: &AggregateKind{Kind: AggRawPtr, Ty: T.I32, Mutbl: ty.Mut}, Operands: []Operand{CopyOf(p(1)), CopyOf(p(2))}}, "*mut i32 from (copy _1, copy _2)"},
		{&Aggregate{Kind: &AggregateKind{Kind: AggClosure, Def: base.DefId{Index: 3}}, Operands: []Operand{CopyOf(p(1))}}, "{closure@a.rs:1:1: 1:2} { x: copy _1 }"},
		{&Aggregate{Kind: &AggregateKind{Kind: AggCoroutine, Def: base.DefId{Index: 3}}, Operands: []Operand{CopyOf(p(1))}}, "{coroutine@a.rs:1:1: 1:2 (#0)} { x: copy _1 }"},
		{&WrapUnsafeBinder{Operand: MoveOf(p(1)), Ty: T.I32}, "wrap_binder!(move _1; i32)"},
		{&Reborrow{Ty: T.I32, Mutability: ty.Mut, Place: p(1)}, "i32(reborrow _1)"},
		{&Use{Operand: CopyOf(NewPlace(1, DerefElem, ConstantIndexElem(1, 4, true)))}, "copy (*_1)[-1 of 4]"},
		{&Use{Operand: CopyOf(NewPlace(1, SubsliceElem(1, 0, true)))}, "copy _1[1:]"},
		{&Use{Operand: CopyOf(NewPlace(1, SubsliceElem(0, 2, true)))}, "copy _1[:-2]"},
		{&Use{Operand: CopyOf(NewPlace(1, SubsliceElem(1, 2, true)))}, "copy _1[1:-2]"},
		{&Use{Operand: CopyOf(NewPlace(1, SubsliceElem(1, 3, false)))}, "copy _1[1..3]"},
		{&Use{Operand: CopyOf(NewPlace(1, DowncastElem("", 2), FieldElem(0, T.U8)))}, "copy ((_1 as variant#2).0: u8)"},
		{&Use{Operand: CopyOf(NewPlace(1, OpaqueCastElem(T.I32)))}, "copy (_1 as i32)"},
		{&Use{Operand: CopyOf(NewPlace(1, UnwrapUnsafeBinderElem(T.I32)))}, "copy unwrap_binder!(_1; i32)"},
		{&Use{Operand: CopyOf(Place{Local: 1, Projection: NewProjection(PlaceElem{Kind: ProjPhantomDeref})})}, "copy reborrow!(_1)"},
		{&Use{Operand: ConstantOf(&ConstOperand{Const: ValConst(ScalarValue(ScalarFromPointer(Pointer{Prov: ProvenanceOf(4), Offset: 16})), ty.NewRef(T.I32, ty.Immut))})},
			"const {alloc4+0x10: &i32}"},
		{&Use{Operand: ConstantOf(&ConstOperand{Const: ValConst(IndirectValue(4, 0), T.I32)})}, "const Indirect { alloc_id: alloc4, offset: Size(0 bytes) }: i32"},
	}
	for _, c := range rvs {
		if got := FormatRvalue(env, c.rv); got != c.want {
			t.Errorf("got  %s\nwant %s", got, c.want)
		}
	}
}

func TestDisplayAllocation(t *testing.T) {
	a := NewAllocation(20, 8, true, ty.Immut)
	a.Provenance.InsertPtr(0, ProvenanceOf(3))
	copy(a.Bytes[8:], []byte{'h', 'i', 0, 0, 1, 2, 3, 4, 5, 6, 7, 8})
	a.Init.SetRange(10, 12, false)
	want := "size: 20, align: 8) {\n" +
		"    0x00 │ ╾───────alloc3────────╼ 68 69 __ __ 01 02 03 04 │ ╾──────╼hi░░....\n" +
		"    0x10 │ 05 06 07 08                                     │ ....\n" +
		"}"
	if got := displayAllocation(a); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
	small := AllocationFromBytes([]byte("hi"), 1, ty.Immut)
	if got := displayAllocation(small); got != "size: 2, align: 1) {\n    68 69                                           │ hi\n}" {
		t.Errorf("small allocation:\n%s", got)
	}
	if got := displayAllocation(NewAllocation(0, 1, true, ty.Immut)); got != "size: 0, align: 1) {}" {
		t.Errorf("empty allocation: %s", got)
	}
}

func TestNormalizeForDiff(t *testing.T) {
	ours := `fn f(_1: Vec<i32>) -> () {
    let mut _0: ();
    let _2: std::option::Option<i32>;
    debug v => _1;

    bb0: {
        _2 = const {alloc7: &i32};
        _0 = {closure@src/a.rs:1:2: 3:4} { x: move _1 };
        return;
    }
}
`
	theirs := `// WARNING: header
fn f(_1: Vec<i32>) -> () {
    debug v => _1;
    let mut _0: ();
    scope 1 {
        let _2: std::option::Option<i32>;
    }

    bb0: {
        _2 = const {alloc1: &i32};
        _0 = {closure@a.rs:9:9: 9:10} { x: move _1 };
        return;
    }
}
`
	if a, b := NormalizeForDiff(ours), NormalizeForDiff(theirs); a != b {
		t.Errorf("normalized forms differ:\n%s---\n%s", a, b)
	}
	if !strings.Contains(NormalizeForDiff(ours), "_0 = {closure} { x: move _1 };") {
		t.Errorf("closure span not normalized")
	}
	wrongPath := strings.Replace(ours, "std::option::Option", "core::option::Option", 1)
	if NormalizeForDiff(wrongPath) == NormalizeForDiff(theirs) {
		t.Errorf("a wrong path qualifier is hidden by normalization")
	}
}
