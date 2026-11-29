package thir

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/ty"
)

// ExprKind is one of the Expr* variant types, or *AdtExpr, *ClosureExpr,
// *InlineAsmExpr (rustc thir::ExprKind).
type ExprKind interface{ isExprKind() }

// ExprScope marks a destruction scope and records the HirId of the
// expression within it.
type ExprScope struct {
	RegionScope Scope
	HirId       hir.HirId
	Value       ExprId
}

// ExprIf is an `if`; Then is always an ExprBlock, Else (if HasElse) an
// ExprBlock or ExprIf.
type ExprIf struct {
	IfThenScope Scope
	Cond        ExprId
	Then        ExprId
	Else        ExprId
	HasElse     bool
}

// ExprCall is a call; method calls and overloaded operators are calls too.
type ExprCall struct {
	// Ty is the type of the callee, usually a FnDef or FnPtr.
	Ty   *ty.Ty
	Fun  ExprId
	Args []ExprId
	// FromHirCall is true for calls written as calls in HIR, false for
	// overloaded operators.
	FromHirCall bool
	// FnSpan is the span of the callee without receiver (`foo(a, b)` in
	// `x.foo(a, b)`).
	FnSpan base.Span
}

// ExprByUse is `x.use`.
type ExprByUse struct {
	Expr ExprId
	// Span is the span of `use`.
	Span base.Span
}

// ExprDeref is a non-overloaded dereference.
type ExprDeref struct{ Arg ExprId }

// ExprBinary is a non-overloaded binary operation (never `&&`/`||`).
type ExprBinary struct {
	Op       hir.BinOpKind
	Lhs, Rhs ExprId
}

// ExprLogicalOp is a lazily evaluated `&&` / `||`.
type ExprLogicalOp struct {
	Op       LogicalOp
	Lhs, Rhs ExprId
}

// ExprUnary is a non-overloaded `!` or `-` (deref is ExprDeref).
type ExprUnary struct {
	Op  hir.UnOp
	Arg ExprId
}

// ExprCast is `source as T`; T is the type of the expression.
type ExprCast struct{ Source ExprId }

// ExprValueExpr forces its operand to be treated as a value, not a place
// (inserted for some no-op casts).
type ExprValueExpr struct{ Source ExprId }

// ExprNeverToAny coerces `!` to any type.
type ExprNeverToAny struct{ Source ExprId }

// ExprPointerCoercion is a pointer coercion; other pointer casts are
// ExprCast.
type ExprPointerCoercion struct {
	Cast   ty.PointerCoercion
	Source ExprId
	// IsFromAsCast: written as an `as` cast.
	IsFromAsCast bool
}

// ExprLoop is `loop { body }`.
type ExprLoop struct{ Body ExprId }

// ExprLoopMatch is a `#[loop_match] loop { state = 'blk: { match state
// { ... } } }`.
type ExprLoopMatch struct {
	// State is the state variable assigned to; MatchData.Scrutinee is the
	// same variable with another span.
	State       ExprId
	RegionScope Scope
	MatchData   LoopMatchMatchData
}

// LoopMatchMatchData is the `match` part of a `#[loop_match]`.
type LoopMatchMatchData struct {
	Scrutinee ExprId
	Arms      []ArmId
	Span      base.Span
}

// ExprLet is the `let` of `if let`, let chains and if-let guards.
type ExprLet struct {
	Expr ExprId
	Pat  *Pat
}

// ExprMatch is a `match`.
type ExprMatch struct {
	Scrutinee   ExprId
	Arms        []ArmId
	MatchSource hir.MatchSource
}

// ExprBlock is a block expression.
type ExprBlock struct{ Block BlockId }

// ExprAssign is `lhs = rhs`.
type ExprAssign struct{ Lhs, Rhs ExprId }

// ExprAssignOp is a non-overloaded `lhs op= rhs`.
type ExprAssignOp struct {
	Op       hir.AssignOpKind
	Lhs, Rhs ExprId
}

// ExprField is a field access of a struct, tuple, union or enum variant.
type ExprField struct {
	Lhs          ExprId
	VariantIndex int
	Name         int // field index
}

// ExprIndex is a non-overloaded `lhs[index]`.
type ExprIndex struct{ Lhs, Index ExprId }

// ExprVarRef is a local variable.
type ExprVarRef struct{ Id LocalVarId }

// ExprUpvarRef is an upvar mentioned in a closure or coroutine.
type ExprUpvarRef struct {
	ClosureDefId base.DefId
	// VarHirId is the root variable.
	VarHirId LocalVarId
}

// ExprBorrow is `&arg` / `&mut arg`.
type ExprBorrow struct {
	BorrowKind BorrowKind
	Arg        ExprId
}

// ExprRawBorrow is `&raw const arg` / `&raw mut arg`.
type ExprRawBorrow struct {
	Mutability ty.Mutability
	Arg        ExprId
}

// ExprBreak is `break` with an optional value (HasValue).
type ExprBreak struct {
	Label    Scope
	Value    ExprId
	HasValue bool
}

// ExprContinue is `continue`.
type ExprContinue struct{ Label Scope }

// ExprConstContinue is a `#[const_continue] break`.
type ExprConstContinue struct {
	Label Scope
	Value ExprId
}

// ExprReturn is `return` with an optional value (HasValue).
type ExprReturn struct {
	Value    ExprId
	HasValue bool
}

// ExprBecome is `become value`.
type ExprBecome struct{ Value ExprId }

// ExprConstBlock is an inline `const {}` block.
type ExprConstBlock struct {
	Did  base.DefId
	Args ty.GenericArgs
}

// ExprRepeat is `[value; count]`.
type ExprRepeat struct {
	Value ExprId
	Count *ty.Const
}

// ExprArray is `[a, b, c]`.
type ExprArray struct{ Fields []ExprId }

// ExprTuple is `(a, b, c)`.
type ExprTuple struct{ Fields []ExprId }

// AdtExpr is an ADT constructor `Foo { x: 1, y: 2 }` (ExprKind::Adt).
type AdtExpr struct {
	AdtDef       *ty.AdtDef
	VariantIndex int
	Args         ty.GenericArgs
	Fields       []FieldExpr
	Base         AdtExprBase
}

// FieldExpr is one explicitly given field of an AdtExpr.
type FieldExpr struct {
	Name int // field index
	Expr ExprId
}

// AdtExprBaseKind is the variant of an [AdtExprBase].
type AdtExprBaseKind uint8

const (
	// AdtBaseNone: every field is given.
	AdtBaseNone AdtExprBaseKind = iota
	// AdtBaseBase: `Foo { ..base }`; see Fru.
	AdtBaseBase
	// AdtBaseDefaultFields: `Foo { .. }` using default field values; see
	// DefaultFieldTypes.
	AdtBaseDefaultFields
)

// AdtExprBase says how the fields not given explicitly are filled.
type AdtExprBase struct {
	Kind AdtExprBaseKind
	// Fru describes AdtBaseBase.
	Fru FruInfo
	// DefaultFieldTypes are the field types for AdtBaseDefaultFields.
	DefaultFieldTypes []*ty.Ty
}

// FruInfo is the base expression of functional record update and the
// normalized types of all fields.
type FruInfo struct {
	Base       ExprId
	FieldTypes []*ty.Ty
}

// ExprPlaceTypeAscription is a type ascription on a place; the user type
// itself is omitted (borrowck-only).
type ExprPlaceTypeAscription struct {
	Source     ExprId
	UserTySpan base.Span
}

// ExprValueTypeAscription is a type ascription on a value
// (`type_ascribe!(42, i32)`, coercion casts); the user type itself is
// omitted.
type ExprValueTypeAscription struct {
	Source     ExprId
	UserTySpan base.Span
}

// ExprPlaceUnwrapUnsafeBinder is `unwrap_binder!(place)`.
type ExprPlaceUnwrapUnsafeBinder struct{ Source ExprId }

// ExprValueUnwrapUnsafeBinder is `unwrap_binder!(rvalue)`, making a
// temporary.
type ExprValueUnwrapUnsafeBinder struct{ Source ExprId }

// ExprWrapUnsafeBinder is `wrap_binder!(e)`.
type ExprWrapUnsafeBinder struct{ Source ExprId }

// ClosureExpr is a closure definition (ExprKind::Closure). Fake reads are
// omitted (borrowck-only).
type ClosureExpr struct {
	ClosureId base.DefId
	Args      ty.UpvarArgs
	// Upvars are the captured values, one per captured place.
	Upvars []ExprId
	// Movability is set for coroutines (HasMovability).
	Movability    ty.Movability
	HasMovability bool
}

// ExprLiteral is a literal.
type ExprLiteral struct {
	Lit hir.Lit
	Neg bool
}

// ExprNonHirLiteral is a scalar literal not written in HIR.
type ExprNonHirLiteral struct{ Lit ty.ScalarInt }

// ExprZstLiteral is a value of a zero-sized type (fn items, unit structs).
type ExprZstLiteral struct{}

// ExprNamedConst is a const item or associated const.
type ExprNamedConst struct {
	DefId base.DefId
	Args  ty.GenericArgs
}

// ExprConstParam is a const generic parameter.
type ExprConstParam struct {
	Param ty.ParamConst
	DefId base.DefId
}

// ExprStaticRef is the address of a `static`; Ty is the pointer type.
// MIR building creates the static's allocation.
type ExprStaticRef struct {
	Ty    *ty.Ty
	DefId base.DefId
}

// InlineAsmExpr is `asm!` / `naked_asm!` (ExprKind::InlineAsm).
type InlineAsmExpr struct {
	AsmMacro  hir.AsmMacro
	Template  []hir.InlineAsmTemplatePiece
	Operands  []InlineAsmOperand
	Options   hir.InlineAsmOptions
	LineSpans []base.Span
}

// InlineAsmOperand is one of the Asm* operand types.
type InlineAsmOperand interface{ isAsmOperand() }

// AsmIn is `in(reg) expr`.
type AsmIn struct {
	Reg  hir.InlineAsmRegOrRegClass
	Expr ExprId
}

// AsmOut is `out(reg) place` (HasExpr false for `_`).
type AsmOut struct {
	Reg     hir.InlineAsmRegOrRegClass
	Late    bool
	Expr    ExprId
	HasExpr bool
}

// AsmInOut is `inout(reg) place`.
type AsmInOut struct {
	Reg  hir.InlineAsmRegOrRegClass
	Late bool
	Expr ExprId
}

// AsmSplitInOut is `inout(reg) in => out` (HasOut false for `_`).
type AsmSplitInOut struct {
	Reg     hir.InlineAsmRegOrRegClass
	Late    bool
	InExpr  ExprId
	OutExpr ExprId
	HasOut  bool
}

// AsmConst is `const EXPR`: the anonymous constant applied to the typeck
// root's identity args, unevaluated, and its type.
type AsmConst struct {
	Def  base.DefId
	Args ty.GenericArgs
	Ty   *ty.Ty
	Span base.Span
}

// AsmSymFn is `sym path` naming a fn.
type AsmSymFn struct{ Value ExprId }

// AsmSymStatic is `sym path` naming a static.
type AsmSymStatic struct{ DefId base.DefId }

// AsmLabel is `label { block }`.
type AsmLabel struct{ Block BlockId }

func (*AsmIn) isAsmOperand()         {}
func (*AsmOut) isAsmOperand()        {}
func (*AsmInOut) isAsmOperand()      {}
func (*AsmSplitInOut) isAsmOperand() {}
func (*AsmConst) isAsmOperand()      {}
func (*AsmSymFn) isAsmOperand()      {}
func (*AsmSymStatic) isAsmOperand()  {}
func (*AsmLabel) isAsmOperand()      {}

// ExprThreadLocalRef takes a reference to a thread local.
type ExprThreadLocalRef struct{ DefId base.DefId }

// ExprYield is `yield value`.
type ExprYield struct{ Value ExprId }

// ExprReborrow is the use of an ADT implementing Reborrow (Mutability Mut)
// or CoerceShared (Immut), produced by Adjust::GenericReborrow; Target is
// the produced type.
type ExprReborrow struct {
	Source     ExprId
	Mutability ty.Mutability
	Target     *ty.Ty
}

func (*ExprScope) isExprKind()                   {}
func (*ExprIf) isExprKind()                      {}
func (*ExprCall) isExprKind()                    {}
func (*ExprByUse) isExprKind()                   {}
func (*ExprDeref) isExprKind()                   {}
func (*ExprBinary) isExprKind()                  {}
func (*ExprLogicalOp) isExprKind()               {}
func (*ExprUnary) isExprKind()                   {}
func (*ExprCast) isExprKind()                    {}
func (*ExprValueExpr) isExprKind()               {}
func (*ExprNeverToAny) isExprKind()              {}
func (*ExprPointerCoercion) isExprKind()         {}
func (*ExprLoop) isExprKind()                    {}
func (*ExprLoopMatch) isExprKind()               {}
func (*ExprLet) isExprKind()                     {}
func (*ExprMatch) isExprKind()                   {}
func (*ExprBlock) isExprKind()                   {}
func (*ExprAssign) isExprKind()                  {}
func (*ExprAssignOp) isExprKind()                {}
func (*ExprField) isExprKind()                   {}
func (*ExprIndex) isExprKind()                   {}
func (*ExprVarRef) isExprKind()                  {}
func (*ExprUpvarRef) isExprKind()                {}
func (*ExprBorrow) isExprKind()                  {}
func (*ExprRawBorrow) isExprKind()               {}
func (*ExprBreak) isExprKind()                   {}
func (*ExprContinue) isExprKind()                {}
func (*ExprConstContinue) isExprKind()           {}
func (*ExprReturn) isExprKind()                  {}
func (*ExprBecome) isExprKind()                  {}
func (*ExprConstBlock) isExprKind()              {}
func (*ExprRepeat) isExprKind()                  {}
func (*ExprArray) isExprKind()                   {}
func (*ExprTuple) isExprKind()                   {}
func (*AdtExpr) isExprKind()                     {}
func (*ExprPlaceTypeAscription) isExprKind()     {}
func (*ExprValueTypeAscription) isExprKind()     {}
func (*ExprPlaceUnwrapUnsafeBinder) isExprKind() {}
func (*ExprValueUnwrapUnsafeBinder) isExprKind() {}
func (*ExprWrapUnsafeBinder) isExprKind()        {}
func (*ClosureExpr) isExprKind()                 {}
func (*ExprLiteral) isExprKind()                 {}
func (*ExprNonHirLiteral) isExprKind()           {}
func (*ExprZstLiteral) isExprKind()              {}
func (*ExprNamedConst) isExprKind()              {}
func (*ExprConstParam) isExprKind()              {}
func (*ExprStaticRef) isExprKind()               {}
func (*InlineAsmExpr) isExprKind()               {}
func (*ExprThreadLocalRef) isExprKind()          {}
func (*ExprYield) isExprKind()                   {}
func (*ExprReborrow) isExprKind()                {}
