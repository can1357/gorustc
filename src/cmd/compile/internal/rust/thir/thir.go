// Package thir is the typed high-level IR of a body (port of
// rustc_middle/src/thir.rs and thir/visit.rs, and of the -Zunpretty=thir-tree
// printer in rustc_mir_build/src/thir/print.rs): a tree built from HIR and
// the body's TypeckResults in which method calls, overloaded operators and
// adjustments are explicit, consumed by MIR building.
//
// The nodes of one body live in the arenas of a [Thir] and refer to each
// other by dense index ids ([ExprId], [StmtId], [BlockId], [ArmId],
// [ParamId]). Patterns are owned trees, as in rustc.
//
// Deliberate differences from rustc (see coverage_test.go for the full
// variant table):
//
//   - User type annotations (user_ty fields, pattern ascriptions,
//     PatExtra) are omitted: they only feed borrowck's AscribeUserType.
//     PlaceTypeAscription and ValueTypeAscription are kept as pass-through
//     nodes because they decide place-versus-value semantics.
//   - Closure fake reads (borrowck-only), loop unroll hints (LLVM-only)
//     and lint levels are omitted.
//   - Binary, AssignOp and Unary carry the HIR operator kinds
//     (hir.BinOpKind, hir.AssignOpKind, hir.UnOp); MIR building maps them
//     to MIR operators. Borrow carries this package's [BorrowKind].
//   - StaticRef carries no AllocId: MIR building creates the static's
//     allocation. InlineAsmOperand Const carries the unevaluated anonymous
//     constant (def, args, type) instead of a mir::Const.
//   - [Scope] (rustc middle::region::Scope) is defined here so that THIR,
//     a data package, does not import middle; middle's ScopeTree uses it.
package thir

import (
	"fmt"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/ty"
)

// ExprId indexes Thir.Exprs.
type ExprId uint32

// StmtId indexes Thir.Stmts.
type StmtId uint32

// BlockId indexes Thir.Blocks.
type BlockId uint32

// ArmId indexes Thir.Arms.
type ArmId uint32

// ParamId indexes Thir.Params.
type ParamId uint32

func (id ExprId) String() string  { return fmt.Sprintf("e%d", uint32(id)) }
func (id StmtId) String() string  { return fmt.Sprintf("s%d", uint32(id)) }
func (id BlockId) String() string { return fmt.Sprintf("b%d", uint32(id)) }
func (id ArmId) String() string   { return fmt.Sprintf("a%d", uint32(id)) }
func (id ParamId) String() string { return fmt.Sprintf("p%d", uint32(id)) }

// BodyTyKind is the variant of a [BodyTy].
type BodyTyKind uint8

const (
	// BodyConst is the body of a const, static or anonymous/inline const.
	BodyConst BodyTyKind = iota
	// BodyFn is the body of a fn or closure.
	BodyFn
	// BodyGlobalAsm is the body of a global_asm!.
	BodyGlobalAsm
)

// BodyTy is the type of a body: the const type, or the (liberated) fn
// signature.
type BodyTy struct {
	Kind BodyTyKind
	Ty   *ty.Ty    // BodyConst, BodyGlobalAsm
	Sig  *ty.FnSig // BodyFn
}

// Thir is the THIR of one body.
type Thir struct {
	BodyType BodyTy
	Arms     []Arm
	Blocks   []Block
	Exprs    []Expr
	Stmts    []Stmt
	Params   []Param
}

// New returns an empty THIR for a body of type bodyType.
func New(bodyType BodyTy) *Thir { return &Thir{BodyType: bodyType} }

// Expr returns the expression id.
func (t *Thir) Expr(id ExprId) *Expr { return &t.Exprs[id] }

// Stmt returns the statement id.
func (t *Thir) Stmt(id StmtId) *Stmt { return &t.Stmts[id] }

// Block returns the block id.
func (t *Thir) Block(id BlockId) *Block { return &t.Blocks[id] }

// Arm returns the arm id.
func (t *Thir) Arm(id ArmId) *Arm { return &t.Arms[id] }

// Param returns the parameter id.
func (t *Thir) Param(id ParamId) *Param { return &t.Params[id] }

// PushExpr appends e and returns its id.
func (t *Thir) PushExpr(e Expr) ExprId {
	t.Exprs = append(t.Exprs, e)
	return ExprId(len(t.Exprs) - 1)
}

// PushStmt appends s and returns its id.
func (t *Thir) PushStmt(s Stmt) StmtId {
	t.Stmts = append(t.Stmts, s)
	return StmtId(len(t.Stmts) - 1)
}

// PushBlock appends b and returns its id.
func (t *Thir) PushBlock(b Block) BlockId {
	t.Blocks = append(t.Blocks, b)
	return BlockId(len(t.Blocks) - 1)
}

// PushArm appends a and returns its id.
func (t *Thir) PushArm(a Arm) ArmId {
	t.Arms = append(t.Arms, a)
	return ArmId(len(t.Arms) - 1)
}

// PushParam appends p and returns its id.
func (t *Thir) PushParam(p Param) ParamId {
	t.Params = append(t.Params, p)
	return ParamId(len(t.Params) - 1)
}

// Param is a type-checked fn parameter.
type Param struct {
	// Pat is the parameter's pattern; nil for implicit parameters (the
	// closure environment).
	Pat *Pat
	// Ty is the (possibly inferred) type.
	Ty *ty.Ty
	// TySpan is the span of the written type; HasTySpan is false when the
	// type is inferred (closures) or implicit.
	TySpan    base.Span
	HasTySpan bool
	// SelfKind says whether and how this is `self` (ImplicitSelfNone
	// otherwise).
	SelfKind hir.ImplicitSelfKind
	// HirId is the parameter's node; hir.InvalidHirId for implicit
	// parameters.
	HirId hir.HirId
}

// Block is a block expression's contents.
type Block struct {
	// TargetedByBreak: the block itself has a label (`'a: {}`) or is a
	// try block; labels on loops do not count.
	TargetedByBreak bool
	RegionScope     Scope
	// Span covers the braces, label and `unsafe` keyword.
	Span  base.Span
	Stmts []StmtId
	// Expr is the trailing expression; HasExpr is false if none.
	Expr    ExprId
	HasExpr bool
	// SafetyMode records unsafe blocks (only printed: unsafety checking
	// is not ported).
	SafetyMode BlockSafety
}

// BlockSafety says whether a block is an `unsafe` block (rustc
// BlockSafety).
type BlockSafety struct {
	Kind BlockSafetyKind
	// HirId is the block of an ExplicitUnsafe block.
	HirId hir.HirId
}

// BlockSafetyKind is the variant of a [BlockSafety].
type BlockSafetyKind uint8

const (
	// BlockSafe is a safe block.
	BlockSafe BlockSafetyKind = iota
	// BlockBuiltinUnsafe is a compiler-generated unsafe block.
	BlockBuiltinUnsafe
	// BlockExplicitUnsafe is a user-written `unsafe` block.
	BlockExplicitUnsafe
)

// Stmt is a statement: *StmtExpr or *StmtLet.
type Stmt struct {
	Kind StmtKind
}

// StmtKind is *StmtExpr or *StmtLet.
type StmtKind interface{ isStmtKind() }

// StmtExpr is an expression with a trailing semicolon.
type StmtExpr struct {
	// Scope is the statement's scope, the lifetime of its temporaries.
	Scope Scope
	Expr  ExprId
}

// StmtLet is a `let` statement.
type StmtLet struct {
	// RemainderScope covers this and the remaining statements of the block.
	RemainderScope Scope
	// InitScope is the scope of the initialization.
	InitScope Scope
	Pattern   *Pat
	// Initializer is valid if HasInitializer.
	Initializer    ExprId
	HasInitializer bool
	// ElseBlock is valid if HasElse (let-else).
	ElseBlock BlockId
	HasElse   bool
	HirId     hir.HirId
	// Span covers `let <PAT> = <INIT>`.
	Span base.Span
}

func (*StmtExpr) isStmtKind() {}
func (*StmtLet) isStmtKind()  {}

// LocalVarId names a local variable by the HirId of its (canonical)
// binding.
type LocalVarId struct{ HirId hir.HirId }

func (v LocalVarId) String() string { return "LocalVarId(" + v.HirId.String() + ")" }

// Expr is a THIR expression.
type Expr struct {
	Kind ExprKind
	Ty   *ty.Ty
	// TempScopeId is the HIR expression whose temporary scope applies to
	// this expression (ScopeTree.TemporaryScope); also maps the node back
	// to HIR.
	TempScopeId hir.ItemLocalId
	Span        base.Span
}

// Arm is a match arm.
type Arm struct {
	Pattern *Pat
	// Guard is valid if HasGuard.
	Guard    ExprId
	HasGuard bool
	Body     ExprId
	HirId    hir.HirId
	Scope    Scope
	Span     base.Span
}

// LogicalOp is `&&` or `||`.
type LogicalOp uint8

const (
	LogicalAnd LogicalOp = iota
	LogicalOr
)

func (o LogicalOp) String() string { return [...]string{"And", "Or"}[o] }

// BorrowKind is the kind of a `&` borrow expression (the subset of rustc's
// mir::BorrowKind THIR produces; Fake borrows only appear in MIR).
type BorrowKind uint8

const (
	// BorrowShared is `&`.
	BorrowShared BorrowKind = iota
	// BorrowMut is `&mut` (MutBorrowKind::Default).
	BorrowMut
	// BorrowMutTwoPhase is an auto-borrowed `&mut` allowing a two-phase
	// borrow (MutBorrowKind::TwoPhaseBorrow).
	BorrowMutTwoPhase
	// BorrowMutClosureCapture is a unique immutable borrow of a closure
	// capture (MutBorrowKind::ClosureCapture).
	BorrowMutClosureCapture
)

func (k BorrowKind) String() string {
	return [...]string{"Shared", "Mut { kind: Default }", "Mut { kind: TwoPhaseBorrow }", "Mut { kind: ClosureCapture }"}[k]
}

// Mutability returns the mutability of the produced reference.
func (k BorrowKind) Mutability() ty.Mutability {
	if k == BorrowShared {
		return ty.Immut
	}
	return ty.Mut
}

// ScopeDataKind is the variant of a [ScopeData].
type ScopeDataKind uint8

const (
	// ScopeNode is the scope of any HIR node that has a scope.
	ScopeNode ScopeDataKind = iota
	// ScopeCallSite is the call-site scope of a fn or closure (outlives the
	// arguments and the body).
	ScopeCallSite
	// ScopeArguments is the scope of the arguments of a fn or closure
	// (they outlive its body).
	ScopeArguments
	// ScopeDestruction is the scope of destructors for temporaries of the
	// node.
	ScopeDestruction
	// ScopeIfThen is the scope of the condition and then block of an `if`,
	// for variables introduced by `if let`.
	ScopeIfThen
	// ScopeIfThenRescope is IfThen for edition 2024 `if let` rescoping:
	// lifetimes do not cross beyond it.
	ScopeIfThenRescope
	// ScopeMatchGuard is the scope of the condition and body of a match
	// arm with a guard, for variables introduced in an if-let guard.
	ScopeMatchGuard
	// ScopeRemainder is the scope following `let` statement
	// FirstStatementIndex of a block, up to the end of the block.
	ScopeRemainder
)

// ScopeData is rustc's region::ScopeData: the kind of a scope, plus the
// statement index for ScopeRemainder (zero otherwise). It is comparable.
type ScopeData struct {
	Kind                ScopeDataKind
	FirstStatementIndex uint32
}

// Scope is a statically describable scope that bounds the lifetimes of
// values: a node of the body owner and which part of it (rustc
// middle::region::Scope). It is comparable. The scope tree relating scopes
// is middle.ScopeTree.
type Scope struct {
	LocalId hir.ItemLocalId
	Data    ScopeData
}

// NodeScope returns Scope{id, Node}.
func NodeScope(id hir.ItemLocalId) Scope { return Scope{LocalId: id} }

// MakeScope returns Scope{id, kind} for kinds without payload.
func MakeScope(id hir.ItemLocalId, kind ScopeDataKind) Scope {
	return Scope{LocalId: id, Data: ScopeData{Kind: kind}}
}

// RemainderScope returns the scope of block after its statement
// firstStatementIndex.
func RemainderScope(block hir.ItemLocalId, firstStatementIndex uint32) Scope {
	return Scope{LocalId: block, Data: ScopeData{Kind: ScopeRemainder, FirstStatementIndex: firstStatementIndex}}
}

// String renders the scope like rustc's Debug impl, e.g. "Node(4)" or
// "Remainder { block: 3, first_statement_index: 0}".
func (s Scope) String() string {
	switch s.Data.Kind {
	case ScopeNode:
		return fmt.Sprintf("Node(%d)", s.LocalId)
	case ScopeCallSite:
		return fmt.Sprintf("CallSite(%d)", s.LocalId)
	case ScopeArguments:
		return fmt.Sprintf("Arguments(%d)", s.LocalId)
	case ScopeDestruction:
		return fmt.Sprintf("Destruction(%d)", s.LocalId)
	case ScopeIfThen:
		return fmt.Sprintf("IfThen(%d)", s.LocalId)
	case ScopeIfThenRescope:
		return fmt.Sprintf("IfThen[edition2024](%d)", s.LocalId)
	case ScopeMatchGuard:
		return fmt.Sprintf("MatchGuard(%d)", s.LocalId)
	}
	return fmt.Sprintf("Remainder { block: %d, first_statement_index: %d}", s.LocalId, s.Data.FirstStatementIndex)
}
