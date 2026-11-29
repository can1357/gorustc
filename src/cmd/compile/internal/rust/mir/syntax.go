package mir

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/ty"
)

// MirPhase is the stage a body is in (rustc MirPhase flattened with its
// AnalysisPhase/RuntimePhase sub-phases). Phases are ordered.
type MirPhase uint8

const (
	// PhaseBuilt: produced by MIR building, before any pass.
	PhaseBuilt MirPhase = iota
	// PhaseAnalysisInitial: rustc Analysis(Initial).
	PhaseAnalysisInitial
	// PhaseAnalysisPostCleanup: rustc Analysis(PostCleanup).
	PhaseAnalysisPostCleanup
	// PhaseRuntimeInitial: after drop elaboration (rustc Runtime(Initial)).
	PhaseRuntimeInitial
	// PhaseRuntimePostCleanup: rustc Runtime(PostCleanup).
	PhaseRuntimePostCleanup
	// PhaseRuntimeOptimized: after the optimization pipeline (rustc
	// Runtime(Optimized)).
	PhaseRuntimeOptimized
)

// Name returns rustc's MirPhase::name.
func (p MirPhase) Name() string {
	return [...]string{"built", "analysis", "analysis-post-cleanup", "runtime", "runtime-post-cleanup", "runtime-optimized"}[p]
}

// IsRuntime reports whether p is a runtime phase.
func (p MirPhase) IsRuntime() bool { return p >= PhaseRuntimeInitial }

// SourceInfo is the source location of a statement or terminator.
type SourceInfo struct {
	Span  base.Span
	Scope SourceScope
}

// OutermostSourceInfo returns span in the outermost scope.
func OutermostSourceInfo(span base.Span) SourceInfo {
	return SourceInfo{Span: span, Scope: OutermostSourceScope}
}

// ---------------------------------------------------------------------------
// Statements

// StatementKind is the variant of a [Statement] (rustc StatementKind minus
// the borrowck-only variants; see the package documentation).
type StatementKind uint8

const (
	// StmtAssign: `Place = Rvalue`.
	StmtAssign StatementKind = iota
	// StmtSetDiscriminant: write the discriminant for VariantIndex into
	// Place.
	StmtSetDiscriminant
	// StmtStorageLive: Local's storage starts.
	StmtStorageLive
	// StmtStorageDead: Local's storage ends.
	StmtStorageDead
	// StmtIntrinsic: a non-diverging intrinsic call (Intrinsic).
	StmtIntrinsic
	// StmtConstEvalCounter: a counter for const-eval step limits.
	StmtConstEvalCounter
	// StmtNop: does nothing.
	StmtNop
)

var statementKindNames = [...]string{"Assign", "SetDiscriminant", "StorageLive", "StorageDead", "Intrinsic", "ConstEvalCounter", "Nop"}

// Name returns rustc's StatementKind::name.
func (k StatementKind) Name() string { return statementKindNames[k] }

// Statement is one statement of a basic block. It is a flat tagged struct:
// which fields are meaningful depends on Kind.
type Statement struct {
	SourceInfo SourceInfo
	Kind       StatementKind
	// Place: the destination of Assign / SetDiscriminant.
	Place Place
	// Rvalue: the source of Assign.
	Rvalue Rvalue
	// Local: the local of StorageLive / StorageDead.
	Local Local
	// VariantIndex: the variant of SetDiscriminant.
	VariantIndex VariantIdx
	// Intrinsic: the call of an Intrinsic statement.
	Intrinsic *NonDivergingIntrinsic
}

// NewAssign returns `place = rv`.
func NewAssign(si SourceInfo, place Place, rv Rvalue) Statement {
	return Statement{SourceInfo: si, Kind: StmtAssign, Place: place, Rvalue: rv}
}

// NewStorageLive returns `StorageLive(l)`.
func NewStorageLive(si SourceInfo, l Local) Statement {
	return Statement{SourceInfo: si, Kind: StmtStorageLive, Local: l}
}

// NewStorageDead returns `StorageDead(l)`.
func NewStorageDead(si SourceInfo, l Local) Statement {
	return Statement{SourceInfo: si, Kind: StmtStorageDead, Local: l}
}

// NewSetDiscriminant returns `discriminant(place) = v`.
func NewSetDiscriminant(si SourceInfo, place Place, v VariantIdx) Statement {
	return Statement{SourceInfo: si, Kind: StmtSetDiscriminant, Place: place, VariantIndex: v}
}

// NewNop returns a nop statement.
func NewNop(si SourceInfo) Statement { return Statement{SourceInfo: si, Kind: StmtNop} }

// MakeNop turns s into a nop in place (rustc Statement::make_nop); this
// keeps statement indices stable.
func (s *Statement) MakeNop() {
	*s = Statement{SourceInfo: s.SourceInfo, Kind: StmtNop}
}

// AsAssign returns the destination and rvalue of an Assign.
func (s *Statement) AsAssign() (Place, Rvalue, bool) {
	if s.Kind != StmtAssign {
		return Place{}, nil, false
	}
	return s.Place, s.Rvalue, true
}

// NonDivergingIntrinsicKind is the variant of a [NonDivergingIntrinsic].
type NonDivergingIntrinsicKind uint8

const (
	// IntrinsicAssume: `assume(Operand)`; UB if the operand is false.
	IntrinsicAssume NonDivergingIntrinsicKind = iota
	// IntrinsicCopyNonOverlapping: `copy_nonoverlapping(Src, Dst,
	// Count)`.
	IntrinsicCopyNonOverlapping
)

// NonDivergingIntrinsic is an intrinsic call lowered to a statement
// (rustc NonDivergingIntrinsic). Assume uses Src only.
type NonDivergingIntrinsic struct {
	Kind  NonDivergingIntrinsicKind
	Src   Operand
	Dst   Operand
	Count Operand
}

// ---------------------------------------------------------------------------
// Terminators

// Terminator ends a basic block.
type Terminator struct {
	SourceInfo SourceInfo
	Kind       TerminatorKind
}

// TerminatorKind is the variant of a terminator: one of the pointer types
// *Goto, *SwitchInt, *UnwindResume, *UnwindTerminate, *Return,
// *Unreachable, *Drop, *Call, *TailCall, *Assert, *Yield, *CoroutineDrop,
// *InlineAsm. Terminators are mutable in place by passes that own the body.
type TerminatorKind interface {
	// Name returns rustc's TerminatorKind::name.
	Name() string
	isTerminatorKind()
}

// Goto jumps to Target (rustc Goto; the loop_hint_attrs of
// `#[rustc_...unroll]` are not modelled).
type Goto struct{ Target BasicBlock }

// SwitchInt evaluates Discr (an integer, char or bool) and jumps to the
// matching target or the otherwise target.
type SwitchInt struct {
	Discr   Operand
	Targets SwitchTargets
}

// UnwindResume continues unwinding at the end of a cleanup path.
type UnwindResume struct{}

// UnwindTerminate aborts the process while unwinding.
type UnwindTerminate struct{ Reason UnwindTerminateReason }

// Return returns from the function with the value in the return place.
type Return struct{}

// Unreachable marks a point that is never reached.
type Unreachable struct{}

// Drop drops Place, then continues at Target, or at the Unwind cleanup if
// the destructor panics. Replace marks drops that come from assignments
// (`place = value` dropping the old value). Drop is the coroutine drop
// target of async drops (NoBlock otherwise).
type Drop struct {
	Place   Place
	Target  BasicBlock
	Unwind  UnwindAction
	Replace bool
	Drop    BasicBlock
}

// Spanned is a value with the span of its source expression (rustc
// Spanned<T>).
type Spanned[T any] struct {
	Node T
	Span base.Span
}

// Call calls Func with Args, writes the result to Destination and continues
// at Target (NoBlock if the call diverges).
type Call struct {
	Func        Operand
	Args        []Spanned[Operand]
	Destination Place
	Target      BasicBlock
	Unwind      UnwindAction
	CallSource  CallSource
	FnSpan      base.Span
}

// TailCall is `become Func(Args)`.
type TailCall struct {
	Func   Operand
	Args   []Spanned[Operand]
	FnSpan base.Span
}

// Assert panics with Msg unless Cond == Expected, else continues at Target.
type Assert struct {
	Cond     Operand
	Expected bool
	Msg      *AssertKind
	Target   BasicBlock
	Unwind   UnwindAction
}

// Yield suspends a coroutine with Value; on resume, the resume argument is
// written to ResumeArg and execution continues at Resume. Drop is the block
// run when the suspended coroutine is dropped (NoBlock if none).
type Yield struct {
	Value     Operand
	Resume    BasicBlock
	ResumeArg Place
	Drop      BasicBlock
}

// CoroutineDrop ends the drop path of a coroutine.
type CoroutineDrop struct{}

// InlineAsm is an `asm!`/`naked_asm!` block. Targets are the fallthrough
// target (if the asm returns) followed by the `label` operand targets.
type InlineAsm struct {
	AsmMacro  InlineAsmMacro
	Template  []hir.InlineAsmTemplatePiece
	Operands  []InlineAsmOperand
	Options   hir.InlineAsmOptions
	LineSpans []base.Span
	Targets   []BasicBlock
	Unwind    UnwindAction
}

func (*Goto) Name() string            { return "Goto" }
func (*SwitchInt) Name() string       { return "SwitchInt" }
func (*UnwindResume) Name() string    { return "UnwindResume" }
func (*UnwindTerminate) Name() string { return "UnwindTerminate" }
func (*Return) Name() string          { return "Return" }
func (*Unreachable) Name() string     { return "Unreachable" }
func (*Drop) Name() string            { return "Drop" }
func (*Call) Name() string            { return "Call" }
func (*TailCall) Name() string        { return "TailCall" }
func (*Assert) Name() string          { return "Assert" }
func (*Yield) Name() string           { return "Yield" }
func (*CoroutineDrop) Name() string   { return "CoroutineDrop" }
func (*InlineAsm) Name() string       { return "InlineAsm" }

func (*Goto) isTerminatorKind()            {}
func (*SwitchInt) isTerminatorKind()       {}
func (*UnwindResume) isTerminatorKind()    {}
func (*UnwindTerminate) isTerminatorKind() {}
func (*Return) isTerminatorKind()          {}
func (*Unreachable) isTerminatorKind()     {}
func (*Drop) isTerminatorKind()            {}
func (*Call) isTerminatorKind()            {}
func (*TailCall) isTerminatorKind()        {}
func (*Assert) isTerminatorKind()          {}
func (*Yield) isTerminatorKind()           {}
func (*CoroutineDrop) isTerminatorKind()   {}
func (*InlineAsm) isTerminatorKind()       {}

// NewIf returns `switchInt(cond) -> [0: f, otherwise: t]` (rustc
// TerminatorKind::if_).
func NewIf(cond Operand, t, f BasicBlock) *SwitchInt {
	return &SwitchInt{Discr: cond, Targets: StaticIf(base.Uint128{}, f, t)}
}

// CallSource says where a call comes from (rustc CallSource).
type CallSource uint8

const (
	// CallOverloadedOperator: an operator overloaded through a trait.
	CallOverloadedOperator CallSource = iota
	// CallMatchCmp: a comparison call introduced by match lowering.
	CallMatchCmp
	// CallMisc: other compiler-introduced calls.
	CallMisc
	// CallUse: a call from a `use` expression (ergonomic clones).
	CallUse
	// CallNormal: a call written in source.
	CallNormal
)

// FromHirCall reports whether the call was written in the source.
func (c CallSource) FromHirCall() bool { return c == CallNormal }

// InlineAsmMacro says which macro produced an InlineAsm terminator.
type InlineAsmMacro uint8

const (
	AsmMacroAsm InlineAsmMacro = iota
	AsmMacroNakedAsm
)

// Diverges reports whether the asm block never falls through.
func (m InlineAsmMacro) Diverges(opts hir.InlineAsmOptions) bool {
	return m == AsmMacroNakedAsm || opts&hir.AsmNoreturn != 0
}

// InlineAsmOperandKind is the variant of an [InlineAsmOperand].
type InlineAsmOperandKind uint8

const (
	AsmOpIn InlineAsmOperandKind = iota
	AsmOpOut
	AsmOpInOut
	AsmOpConst
	AsmOpSymFn
	AsmOpSymStatic
	AsmOpLabel
)

// InlineAsmOperand is one operand of an InlineAsm terminator (rustc
// InlineAsmOperand). In: Reg, Value. Out: Reg, Late, Place (HasPlace).
// InOut: Reg, Late, Value, Place (HasPlace). Const/SymFn: Const. SymStatic:
// Def. Label: TargetIndex into InlineAsm.Targets.
type InlineAsmOperand struct {
	Kind        InlineAsmOperandKind
	Reg         hir.InlineAsmRegOrRegClass
	Late        bool
	Value       Operand
	Place       Place
	HasPlace    bool
	Const       *ConstOperand
	Def         base.DefId
	TargetIndex int
}

// SwitchTargets are the values and targets of a SwitchInt. Targets has one
// more element than Values: the last target is "otherwise".
type SwitchTargets struct {
	Values  []base.Uint128
	Targets []BasicBlock
}

// NewSwitchTargets builds targets from value/target pairs and the
// otherwise target.
func NewSwitchTargets(values []base.Uint128, targets []BasicBlock, otherwise BasicBlock) SwitchTargets {
	if len(values) != len(targets) {
		base.Bugf("mir: NewSwitchTargets: %d values, %d targets", len(values), len(targets))
	}
	t := make([]BasicBlock, len(targets)+1)
	copy(t, targets)
	t[len(targets)] = otherwise
	return SwitchTargets{Values: append([]base.Uint128(nil), values...), Targets: t}
}

// StaticIf returns targets that jump to then if the value is v, else to
// els.
func StaticIf(v base.Uint128, then, els BasicBlock) SwitchTargets {
	return SwitchTargets{Values: []base.Uint128{v}, Targets: []BasicBlock{then, els}}
}

// AsStaticIf is the inverse of [StaticIf].
func (s *SwitchTargets) AsStaticIf() (v base.Uint128, then, els BasicBlock, ok bool) {
	if len(s.Values) == 1 && len(s.Targets) == 2 {
		return s.Values[0], s.Targets[0], s.Targets[1], true
	}
	return
}

// Otherwise returns the fallback target.
func (s *SwitchTargets) Otherwise() BasicBlock { return s.Targets[len(s.Targets)-1] }

// TargetForValue returns the target jumped to for v.
func (s *SwitchTargets) TargetForValue(v base.Uint128) BasicBlock {
	for i, x := range s.Values {
		if x == v {
			return s.Targets[i]
		}
	}
	return s.Otherwise()
}

// AddTarget adds a value/target pair before the otherwise target.
func (s *SwitchTargets) AddTarget(v base.Uint128, bb BasicBlock) {
	for _, x := range s.Values {
		if x == v {
			base.Bugf("mir: switch target value %v already present", v)
		}
	}
	s.Values = append(s.Values, v)
	n := len(s.Targets)
	s.Targets = append(s.Targets, s.Targets[n-1])
	s.Targets[n-1] = bb
}

// IsDistinct reports whether all targets, including otherwise, differ.
func (s *SwitchTargets) IsDistinct() bool {
	seen := make(map[BasicBlock]struct{}, len(s.Targets))
	for _, t := range s.Targets {
		if _, ok := seen[t]; ok {
			return false
		}
		seen[t] = struct{}{}
	}
	return true
}

// UnwindActionKind is the variant of an [UnwindAction].
type UnwindActionKind uint8

const (
	// UnwindContinue: continue unwinding into the caller.
	UnwindContinue UnwindActionKind = iota
	// UnwindUnreachable: unwinding is impossible (UB if it happens).
	UnwindUnreachable
	// UnwindTerminateAction: abort with Reason.
	UnwindTerminateAction
	// UnwindCleanup: run the cleanup block Block.
	UnwindCleanup
)

// UnwindAction says what happens when a terminator unwinds (rustc
// UnwindAction). It is comparable.
type UnwindAction struct {
	Kind   UnwindActionKind
	Reason UnwindTerminateReason
	Block  BasicBlock
}

// UnwindActionContinue is UnwindAction::Continue.
var UnwindActionContinue = UnwindAction{Kind: UnwindContinue}

// UnwindActionUnreachable is UnwindAction::Unreachable.
var UnwindActionUnreachable = UnwindAction{Kind: UnwindUnreachable}

// UnwindActionTerminate returns UnwindAction::Terminate(r).
func UnwindActionTerminate(r UnwindTerminateReason) UnwindAction {
	return UnwindAction{Kind: UnwindTerminateAction, Reason: r}
}

// UnwindActionCleanup returns UnwindAction::Cleanup(bb).
func UnwindActionCleanup(bb BasicBlock) UnwindAction {
	return UnwindAction{Kind: UnwindCleanup, Block: bb}
}

// CleanupBlock returns the cleanup block, if any.
func (u UnwindAction) CleanupBlock() (BasicBlock, bool) {
	return u.Block, u.Kind == UnwindCleanup
}

// UnwindTerminateReason says why an unwind terminates.
type UnwindTerminateReason uint8

const (
	// TerminateAbi: unwinding out of a function that cannot unwind.
	TerminateAbi UnwindTerminateReason = iota
	// TerminateInCleanup: a panic in a destructor during cleanup.
	TerminateInCleanup
)

// AsStr returns the panic message (rustc as_str).
func (r UnwindTerminateReason) AsStr() string {
	if r == TerminateAbi {
		return "panic in a function that cannot unwind"
	}
	return "panic in a destructor during cleanup"
}

// AsShortStr returns the MIR printing form (rustc as_short_str).
func (r UnwindTerminateReason) AsShortStr() string {
	if r == TerminateAbi {
		return "abi"
	}
	return "cleanup"
}

// AssertKindTag is the variant of an [AssertKind].
type AssertKindTag uint8

const (
	// AssertBoundsCheck: A = len, B = index.
	AssertBoundsCheck AssertKindTag = iota
	// AssertOverflow: Op overflowed on A, B.
	AssertOverflow
	// AssertOverflowNeg: negation of A overflowed.
	AssertOverflowNeg
	// AssertDivisionByZero: A / 0.
	AssertDivisionByZero
	// AssertRemainderByZero: A % 0.
	AssertRemainderByZero
	// AssertResumedAfterReturn: Coroutine resumed after completion.
	AssertResumedAfterReturn
	// AssertResumedAfterPanic: Coroutine resumed after panicking.
	AssertResumedAfterPanic
	// AssertResumedAfterDrop: Coroutine resumed after async drop.
	AssertResumedAfterDrop
	// AssertMisalignedPointerDereference: A = required, B = found.
	AssertMisalignedPointerDereference
	// AssertNullPointerDereference: a null pointer was dereferenced.
	AssertNullPointerDereference
	// AssertNullReferenceConstructed: a null reference was produced.
	AssertNullReferenceConstructed
	// AssertInvalidEnumConstruction: A is the invalid source value.
	AssertInvalidEnumConstruction
)

// AssertKind is the message of an Assert terminator (rustc
// AssertKind<Operand>). Operands A and B are used as documented on the
// AssertKindTag constants.
type AssertKind struct {
	Kind      AssertKindTag
	Op        BinOp
	A, B      Operand
	Coroutine ty.CoroutineKind
}

// IsOptionalOverflowCheck reports whether the assert is an overflow check
// controlled by -C overflow-checks.
func (a *AssertKind) IsOptionalOverflowCheck() bool {
	switch a.Kind {
	case AssertOverflowNeg:
		return true
	case AssertOverflow:
		switch a.Op {
		case BinAdd, BinSub, BinMul, BinShl, BinShr:
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// Places

// ProjectionKind is the variant of a [PlaceElem].
type ProjectionKind uint8

const (
	// ProjDeref: `*place`.
	ProjDeref ProjectionKind = iota
	// ProjField: `place.Index` with field type Ty.
	ProjField
	// ProjIndex: `place[Local]`.
	ProjIndex
	// ProjConstantIndex: `place[Offset of MinLength]`, counted from the
	// end if FromEnd.
	ProjConstantIndex
	// ProjSubslice: `place[Offset..MinLength]` (rustc from..to), `to`
	// counted from the end if FromEnd.
	ProjSubslice
	// ProjDowncast: `(place as Variant)`; Index is the variant, Name its
	// name (may be empty).
	ProjDowncast
	// ProjOpaqueCast: cast of an opaque type to its hidden type Ty.
	ProjOpaqueCast
	// ProjUnwrapUnsafeBinder: unwrap an unsafe binder to Ty.
	ProjUnwrapUnsafeBinder
	// ProjPhantomDeref: symbolic dereference of a Reborrow type.
	ProjPhantomDeref
)

// PlaceElem is one projection of a [Place] (rustc PlaceElem). It is a
// comparable flat struct; which fields are used depends on Kind (see the
// ProjectionKind constants). For Subslice, Offset is `from` and MinLength
// is `to`.
type PlaceElem struct {
	Kind      ProjectionKind
	FromEnd   bool
	Index     uint32
	Local     Local
	Offset    uint64
	MinLength uint64
	Ty        *ty.Ty
	Name      string
}

// DerefElem is the Deref projection.
var DerefElem = PlaceElem{Kind: ProjDeref}

// FieldElem returns the projection to field f of type t.
func FieldElem(f FieldIdx, t *ty.Ty) PlaceElem {
	return PlaceElem{Kind: ProjField, Index: uint32(f), Ty: t}
}

// IndexElem returns the projection `[l]`.
func IndexElem(l Local) PlaceElem { return PlaceElem{Kind: ProjIndex, Local: l} }

// ConstantIndexElem returns `[offset of minLength]` (from the end if
// fromEnd).
func ConstantIndexElem(offset, minLength uint64, fromEnd bool) PlaceElem {
	return PlaceElem{Kind: ProjConstantIndex, Offset: offset, MinLength: minLength, FromEnd: fromEnd}
}

// SubsliceElem returns `[from..to]` (to from the end if fromEnd).
func SubsliceElem(from, to uint64, fromEnd bool) PlaceElem {
	return PlaceElem{Kind: ProjSubslice, Offset: from, MinLength: to, FromEnd: fromEnd}
}

// DowncastElem returns the downcast to variant v named name.
func DowncastElem(name string, v VariantIdx) PlaceElem {
	return PlaceElem{Kind: ProjDowncast, Index: uint32(v), Name: name}
}

// OpaqueCastElem returns the opaque cast to t.
func OpaqueCastElem(t *ty.Ty) PlaceElem { return PlaceElem{Kind: ProjOpaqueCast, Ty: t} }

// UnwrapUnsafeBinderElem returns the unsafe binder unwrap to t.
func UnwrapUnsafeBinderElem(t *ty.Ty) PlaceElem {
	return PlaceElem{Kind: ProjUnwrapUnsafeBinder, Ty: t}
}

// Field returns the field index of a Field projection.
func (e PlaceElem) Field() FieldIdx { return FieldIdx(e.Index) }

// Variant returns the variant index of a Downcast projection.
func (e PlaceElem) Variant() VariantIdx { return VariantIdx(e.Index) }

// IsIndirect reports whether the projection may refer to different memory
// than its base.
func (e PlaceElem) IsIndirect() bool { return e.Kind == ProjDeref || e.Kind == ProjPhantomDeref }

// IsStableOffset reports whether the projection's target is at a fixed
// offset from its base.
func (e PlaceElem) IsStableOffset() bool { return e.Kind != ProjDeref && e.Kind != ProjIndex }

// IsDowncastTo reports whether e is a downcast to v.
func (e PlaceElem) IsDowncastTo(v VariantIdx) bool {
	return e.Kind == ProjDowncast && e.Index == uint32(v)
}

// IsFieldTo reports whether e is a projection to field f.
func (e PlaceElem) IsFieldTo(f FieldIdx) bool { return e.Kind == ProjField && e.Index == uint32(f) }

// CanUseInDebuginfo reports whether e may appear in debuginfo places.
func (e PlaceElem) CanUseInDebuginfo() bool {
	switch e.Kind {
	case ProjConstantIndex:
		return !e.FromEnd
	case ProjDeref, ProjDowncast, ProjField:
		return true
	}
	return false
}

// ---------------------------------------------------------------------------
// Operands

// OperandKind is the variant of an [Operand].
type OperandKind uint8

const (
	// OpCopy loads Place.
	OpCopy OperandKind = iota
	// OpMove loads Place and may invalidate it.
	OpMove
	// OpConstant is the constant Const.
	OpConstant
	// OpRuntimeChecks is the session flag Checks of the current crate.
	OpRuntimeChecks
)

// Operand is a value used by an rvalue or terminator (rustc Operand).
type Operand struct {
	Kind   OperandKind
	Checks RuntimeChecks
	Place  Place
	Const  *ConstOperand
}

// CopyOf returns `copy p`.
func CopyOf(p Place) Operand { return Operand{Kind: OpCopy, Place: p} }

// MoveOf returns `move p`.
func MoveOf(p Place) Operand { return Operand{Kind: OpMove, Place: p} }

// ConstantOf returns the constant operand c.
func ConstantOf(c *ConstOperand) Operand { return Operand{Kind: OpConstant, Const: c} }

// RuntimeChecksOf returns the RuntimeChecks operand for c.
func RuntimeChecksOf(c RuntimeChecks) Operand { return Operand{Kind: OpRuntimeChecks, Checks: c} }

// ZeroSizedConstant returns a constant of the zero-sized type t (rustc
// Operand::zero_sized_constant).
func ZeroSizedConstant(t *ty.Ty, span base.Span) Operand {
	return ConstantOf(&ConstOperand{Span: span, Const: ValConst(ZeroSizedValue, t)})
}

// ConstFromScalar returns the constant of type t holding s (rustc
// Operand::const_from_scalar).
func ConstFromScalar(t *ty.Ty, s Scalar, span base.Span) Operand {
	return ConstantOf(&ConstOperand{Span: span, Const: ValConst(ScalarValue(s), t)})
}

// IsMove reports whether o is a move.
func (o Operand) IsMove() bool { return o.Kind == OpMove }

// IsPlace reports whether o loads a place.
func (o Operand) IsPlace() bool { return o.Kind == OpCopy || o.Kind == OpMove }

// ToCopy turns a move into a copy.
func (o Operand) ToCopy() Operand {
	if o.Kind == OpMove {
		o.Kind = OpCopy
	}
	return o
}

// GetPlace returns the loaded place, if o is a copy or move.
func (o Operand) GetPlace() (Place, bool) { return o.Place, o.IsPlace() }

// Constant returns the constant, or nil.
func (o Operand) Constant() *ConstOperand {
	if o.Kind == OpConstant {
		return o.Const
	}
	return nil
}

// ConstFnDef returns the fn item of a constant function operand (rustc
// const_fn_def).
func (o Operand) ConstFnDef() (base.DefId, ty.GenericArgs, bool) {
	if c := o.Constant(); c != nil {
		if t := c.Ty(); t.Kind() == ty.FnDef {
			return t.DefId(), t.Args(), true
		}
	}
	return base.NoDef, ty.GenericArgs{}, false
}

// RuntimeChecks names a session flag read at run time (rustc
// RuntimeChecks).
type RuntimeChecks uint8

const (
	UbChecks RuntimeChecks = iota
	ContractChecks
	OverflowChecks
)

// Name returns the variant name as rustc's Debug prints it.
func (r RuntimeChecks) Name() string {
	return [...]string{"UbChecks", "ContractChecks", "OverflowChecks"}[r]
}

// ConstOperand is a constant with its span (rustc ConstOperand; user type
// annotations are not modelled).
type ConstOperand struct {
	Span  base.Span
	Const Const
}

// Ty returns the type of the constant.
func (c *ConstOperand) Ty() *ty.Ty { return c.Const.Type() }

// ---------------------------------------------------------------------------
// Rvalues

// Rvalue computes a value (rustc Rvalue): one of the pointer types *Use,
// *Repeat, *Ref, *ThreadLocalRef, *RawPtr, *Cast, *BinaryOp, *UnaryOp,
// *Discriminant, *Aggregate, *CopyForDeref, *WrapUnsafeBinder, *Reborrow.
type Rvalue interface{ isRvalue() }

// Use yields Operand unchanged (rustc Use). NoRetag is rustc's
// WithRetag::No: set by passes that copy through deref temporaries; it
// blocks promotion and is printed as `no_retag`.
type Use struct {
	Operand Operand
	NoRetag bool
}

// Repeat is `[Operand; Count]`.
type Repeat struct {
	Operand Operand
	Count   *ty.Const
}

// Ref is `&Place` / `&mut Place`.
type Ref struct {
	Kind  BorrowKind
	Place Place
}

// ThreadLocalRef is a pointer/reference to the thread local static Def.
type ThreadLocalRef struct{ Def base.DefId }

// RawPtr is `&raw const Place` / `&raw mut Place`.
type RawPtr struct {
	Kind  RawPtrKind
	Place Place
}

// Cast converts Operand to Ty.
type Cast struct {
	Kind    CastKind
	Operand Operand
	Ty      *ty.Ty
}

// BinaryOp applies Op to Lhs and Rhs.
type BinaryOp struct {
	Op       BinOp
	Lhs, Rhs Operand
}

// UnaryOp applies Op to Operand.
type UnaryOp struct {
	Op      UnOp
	Operand Operand
}

// Discriminant reads the discriminant of Place.
type Discriminant struct{ Place Place }

// Aggregate builds a value of Kind from Operands (fields in order).
type Aggregate struct {
	Kind     *AggregateKind
	Operands []Operand
}

// CopyForDeref is a copy that drop elaboration treats as transparent.
type CopyForDeref struct{ Place Place }

// WrapUnsafeBinder wraps Operand into the unsafe binder type Ty.
type WrapUnsafeBinder struct {
	Operand Operand
	Ty      *ty.Ty
}

// Reborrow is a bitwise copy of Place as Ty (generic Reborrow /
// CoerceShared coercion).
type Reborrow struct {
	Ty         *ty.Ty
	Mutability ty.Mutability
	Place      Place
}

func (*Use) isRvalue()              {}
func (*Repeat) isRvalue()           {}
func (*Ref) isRvalue()              {}
func (*ThreadLocalRef) isRvalue()   {}
func (*RawPtr) isRvalue()           {}
func (*Cast) isRvalue()             {}
func (*BinaryOp) isRvalue()         {}
func (*UnaryOp) isRvalue()          {}
func (*Discriminant) isRvalue()     {}
func (*Aggregate) isRvalue()        {}
func (*CopyForDeref) isRvalue()     {}
func (*WrapUnsafeBinder) isRvalue() {}
func (*Reborrow) isRvalue()         {}

// IsSafeToRemove reports whether rv can be removed when its result is
// unused.
func IsSafeToRemove(rv Rvalue) bool {
	if c, ok := rv.(*Cast); ok && c.Kind.Kind == CastPointerExposeProvenance {
		return false
	}
	return true
}

// BorrowKind is the kind of a reference rvalue, reduced to what code
// generation and MIR transforms observe (rustc BorrowKind without fake
// borrows; two-phase and closure-capture mutable borrows are plain Mut).
type BorrowKind uint8

const (
	BorrowShared BorrowKind = iota
	BorrowMut
)

// Mutability returns the mutability of the produced reference.
func (b BorrowKind) Mutability() ty.Mutability {
	if b == BorrowMut {
		return ty.Mut
	}
	return ty.Immut
}

// RawPtrKind is the kind of a raw-pointer rvalue.
type RawPtrKind uint8

const (
	RawPtrMut RawPtrKind = iota
	RawPtrConst
	// RawPtrFakeForPtrMetadata: a `*const` taken only to read metadata.
	RawPtrFakeForPtrMetadata
)

// RawPtrKindFrom returns the raw pointer kind for a mutability.
func RawPtrKindFrom(m ty.Mutability) RawPtrKind {
	if m == ty.Mut {
		return RawPtrMut
	}
	return RawPtrConst
}

// IsFake reports whether k is FakeForPtrMetadata.
func (k RawPtrKind) IsFake() bool { return k == RawPtrFakeForPtrMetadata }

// Mutability returns the pointer mutability (rustc to_mutbl_lossy).
func (k RawPtrKind) Mutability() ty.Mutability {
	if k == RawPtrMut {
		return ty.Mut
	}
	return ty.Immut
}

// PtrStr returns rustc's ptr_str.
func (k RawPtrKind) PtrStr() string {
	return [...]string{"mut", "const", "const (fake)"}[k]
}

// CastKindTag is the variant of a [CastKind].
type CastKindTag uint8

const (
	CastPointerExposeProvenance CastKindTag = iota
	CastPointerWithExposedProvenance
	// CastPointerCoercion: Coercion, with Source saying how it was written.
	CastPointerCoercion
	CastIntToInt
	CastFloatToInt
	CastFloatToFloat
	CastIntToFloat
	CastPtrToPtr
	CastFnPtrToPtr
	CastTransmute
	CastBoxDerefTransmute
	CastSubtype
)

var castKindNames = [...]string{"PointerExposeProvenance", "PointerWithExposedProvenance", "PointerCoercion",
	"IntToInt", "FloatToInt", "FloatToFloat", "IntToFloat", "PtrToPtr", "FnPtrToPtr", "Transmute", "BoxDerefTransmute", "Subtype"}

// Name returns the variant name.
func (k CastKindTag) Name() string { return castKindNames[k] }

// CoercionSource says how a pointer coercion was written.
type CoercionSource uint8

const (
	CoercionAsCast CoercionSource = iota
	CoercionImplicit
)

// CastKind is the kind of a Cast rvalue (rustc CastKind). It is
// comparable.
type CastKind struct {
	Kind     CastKindTag
	Coercion ty.PointerCoercion
	Source   CoercionSource
}

// SimpleCast returns a CastKind without coercion payload.
func SimpleCast(k CastKindTag) CastKind { return CastKind{Kind: k} }

// PointerCoercionCast returns CastKind::PointerCoercion(c, src).
func PointerCoercionCast(c ty.PointerCoercion, src CoercionSource) CastKind {
	return CastKind{Kind: CastPointerCoercion, Coercion: c, Source: src}
}

// AggregateKindTag is the variant of an [AggregateKind].
type AggregateKindTag uint8

const (
	// AggArray: array of element type Ty.
	AggArray AggregateKindTag = iota
	// AggTuple: a tuple.
	AggTuple
	// AggAdt: variant Variant of ADT Def with Args; ActiveField is the
	// initialized field of a union (NoField otherwise).
	AggAdt
	// AggClosure: closure Def with Args.
	AggClosure
	// AggCoroutine: coroutine Def with Args.
	AggCoroutine
	// AggCoroutineClosure: coroutine-closure Def with Args.
	AggCoroutineClosure
	// AggRawPtr: a raw pointer to Ty with Mutbl from (data, metadata).
	AggRawPtr
)

// AggregateKind is the kind of an Aggregate rvalue (rustc AggregateKind;
// user type annotations are not modelled).
type AggregateKind struct {
	Kind        AggregateKindTag
	Ty          *ty.Ty
	Def         base.DefId
	Variant     VariantIdx
	Args        ty.GenericArgs
	ActiveField FieldIdx
	Mutbl       ty.Mutability
}

// UnOp is a unary operator (rustc UnOp).
type UnOp uint8

const (
	UnNot UnOp = iota
	UnNeg
	// UnPtrMetadata: the metadata of a (possibly wide) pointer.
	UnPtrMetadata
)

// Name returns the variant name.
func (o UnOp) Name() string { return [...]string{"Not", "Neg", "PtrMetadata"}[o] }

// BinOp is a binary operator (rustc BinOp).
type BinOp uint8

const (
	BinAdd BinOp = iota
	BinAddUnchecked
	BinAddWithOverflow
	BinSub
	BinSubUnchecked
	BinSubWithOverflow
	BinMul
	BinMulUnchecked
	BinMulWithOverflow
	BinDiv
	BinRem
	BinBitXor
	BinBitAnd
	BinBitOr
	BinShl
	BinShlUnchecked
	BinShr
	BinShrUnchecked
	BinEq
	BinLt
	BinLe
	BinNe
	BinGe
	BinGt
	BinCmp
	BinOffset
)

var binOpNames = [...]string{"Add", "AddUnchecked", "AddWithOverflow", "Sub", "SubUnchecked", "SubWithOverflow",
	"Mul", "MulUnchecked", "MulWithOverflow", "Div", "Rem", "BitXor", "BitAnd", "BitOr", "Shl", "ShlUnchecked",
	"Shr", "ShrUnchecked", "Eq", "Lt", "Le", "Ne", "Ge", "Gt", "Cmp", "Offset"}

// Name returns the variant name as rustc's Debug prints it.
func (o BinOp) Name() string { return binOpNames[o] }

// OverflowingToWrapping maps FooWithOverflow to Foo.
func (o BinOp) OverflowingToWrapping() (BinOp, bool) {
	switch o {
	case BinAddWithOverflow:
		return BinAdd, true
	case BinSubWithOverflow:
		return BinSub, true
	case BinMulWithOverflow:
		return BinMul, true
	}
	return o, false
}

// IsOverflowing reports whether o is a FooWithOverflow.
func (o BinOp) IsOverflowing() bool { _, ok := o.OverflowingToWrapping(); return ok }

// WrappingToOverflowing maps Foo to FooWithOverflow.
func (o BinOp) WrappingToOverflowing() (BinOp, bool) {
	switch o {
	case BinAdd:
		return BinAddWithOverflow, true
	case BinSub:
		return BinSubWithOverflow, true
	case BinMul:
		return BinMulWithOverflow, true
	}
	return o, false
}

// IsComparison reports whether o is one of Eq, Lt, Le, Ne, Ge, Gt.
func (o BinOp) IsComparison() bool { return o >= BinEq && o <= BinGt }

// HirStr returns the source operator for ops that have one (rustc
// to_hir_binop().as_str()).
func (o BinOp) HirStr() string {
	switch o {
	case BinAdd, BinAddWithOverflow:
		return "+"
	case BinSub, BinSubWithOverflow:
		return "-"
	case BinMul, BinMulWithOverflow:
		return "*"
	case BinDiv:
		return "/"
	case BinRem:
		return "%"
	case BinBitXor:
		return "^"
	case BinBitAnd:
		return "&"
	case BinBitOr:
		return "|"
	case BinShl:
		return "<<"
	case BinShr:
		return ">>"
	case BinEq:
		return "=="
	case BinNe:
		return "!="
	case BinLt:
		return "<"
	case BinGt:
		return ">"
	case BinLe:
		return "<="
	case BinGe:
		return ">="
	}
	base.Bugf("mir: %s has no HIR operator", o.Name())
	return ""
}
