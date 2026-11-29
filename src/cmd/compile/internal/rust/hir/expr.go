package hir

import "cmd/compile/internal/rust/base"

// Expr is an expression.
type Expr struct {
	HirId HirId
	Span  base.Span
	Kind  ExprKind
}

// ExprKind is one of the Expr* variant types, or *ConstBlock, *LetExpr,
// *Closure, *InlineAsm (the variants whose only payload is that struct).
type ExprKind interface{ isExprKind() }

// ExprArray is `[a, b, c]`.
type ExprArray struct{ Elems []*Expr }

// ExprCall is a call `f(args)`, including tuple struct/variant constructors.
type ExprCall struct {
	Fn   *Expr
	Args []*Expr
}

// ExprMethodCall is `receiver.segment(args)`; Span covers the segment and
// the arguments. The resolved method is in the typeck results.
type ExprMethodCall struct {
	Segment  *PathSegment
	Receiver *Expr
	Args     []*Expr
	Span     base.Span
}

// ExprUse is `expr.use` (ergonomic clones); Span is the `use` keyword.
type ExprUse struct {
	Expr *Expr
	Span base.Span
}

// ExprTup is `(a, b)`.
type ExprTup struct{ Elems []*Expr }

// ExprBinary is `lhs op rhs`.
type ExprBinary struct {
	Op       BinOp
	Lhs, Rhs *Expr
}

// ExprUnary is `op expr`.
type ExprUnary struct {
	Op   UnOp
	Expr *Expr
}

// ExprLit is a literal.
type ExprLit struct{ Lit Lit }

// ExprCast is `expr as ty`.
type ExprCast struct {
	Expr *Expr
	Ty   *Ty
}

// ExprType is a type ascription `type_ascribe!(expr, ty)`.
type ExprType struct {
	Expr *Expr
	Ty   *Ty
}

// ExprDropTemps wraps an expression in a terminating scope; equivalent to
// `{ let _t = expr; _t }`.
type ExprDropTemps struct{ Expr *Expr }

// LetExpr is `let pat: ty = init` as an expression (in `if let`, let
// chains and let-else desugaring; ExprKind::Let).
type LetExpr struct {
	Span base.Span
	Pat  *Pat
	Ty   *Ty
	Init *Expr
}

// ExprIf is `if cond then else`. Then is always an ExprBlock; Else is nil,
// an ExprBlock or an ExprIf.
type ExprIf struct {
	Cond, Then, Else *Expr
}

// ExprLoop is a conditionless loop; Span is the loop header.
type ExprLoop struct {
	Body   *Block
	Label  *Label
	Source LoopSource
	Span   base.Span
}

// ExprMatch is a `match`, possibly from a desugaring.
type ExprMatch struct {
	Scrutinee *Expr
	Arms      []*Arm
	Source    MatchSource
}

// Closure is a closure, coroutine or coroutine-closure (ExprKind::Closure).
// The `for<..>` binder and its lifetime parameters are erased.
type Closure struct {
	DefId         base.DefId
	Constness     Constness
	CaptureClause CaptureBy
	FnDecl        *FnDecl
	Body          BodyId
	// FnDeclSpan covers `move |...| -> ...`.
	FnDeclSpan base.Span
	// FnArgSpan covers `|...|`; dummy for async blocks.
	FnArgSpan        base.Span
	Kind             ClosureKind
	ExplicitCaptures []ExplicitCapture
}

// ExplicitCapture is a local that must be captured by value.
type ExplicitCapture struct{ VarHirId HirId }

// ExprBlock is a block, optionally labeled.
type ExprBlock struct {
	Block *Block
	Label *Label
}

// ExprAssign is `lhs = rhs`; Span is the `=`.
type ExprAssign struct {
	Lhs, Rhs *Expr
	Span     base.Span
}

// ExprAssignOp is `lhs op= rhs`.
type ExprAssignOp struct {
	Op       AssignOp
	Lhs, Rhs *Expr
}

// ExprFieldAccess is `expr.field` / `expr.0` (ExprKind::Field; renamed
// because ExprField is the struct-literal field node).
type ExprFieldAccess struct {
	Expr  *Expr
	Field base.Ident
}

// ExprIndex is `base[index]`; Span covers the brackets.
type ExprIndex struct {
	Base, Index *Expr
	Span        base.Span
}

// ExprPath is a path expression.
type ExprPath struct{ QPath QPath }

// ExprAddrOf is `&e`, `&mut e`, `&raw const e`, ...
type ExprAddrOf struct {
	Kind  BorrowKind
	Mutbl Mutability
	Expr  *Expr
}

// ExprBreak is `break 'label value`.
type ExprBreak struct {
	Dest  Destination
	Value *Expr
}

// ExprContinue is `continue 'label`.
type ExprContinue struct{ Dest Destination }

// ExprRet is `return value`.
type ExprRet struct{ Value *Expr }

// ExprBecome is `become call`.
type ExprBecome struct{ Expr *Expr }

// ExprOffsetOf is `offset_of!(Container, a.b)`.
type ExprOffsetOf struct {
	Container *Ty
	Fields    []base.Ident
}

// ExprStruct is `Path { fields, ..tail }`.
type ExprStruct struct {
	QPath  QPath
	Fields []*ExprField
	Tail   StructTailExpr
}

// ExprRepeat is `[elem; count]`.
type ExprRepeat struct {
	Elem  *Expr
	Count *ConstArg
}

// ExprYield is `yield value` (or the yield of a desugared `.await`).
type ExprYield struct {
	Value  *Expr
	Source YieldSource
}

// ExprUnsafeBinderCast is `wrap_binder!(e)` / `unwrap_binder!(e)`.
type ExprUnsafeBinderCast struct {
	Kind UnsafeBinderCastKind
	Expr *Expr
	Ty   *Ty
}

// ExprErr is an expression that failed to lower.
type ExprErr struct{}

func (*ConstBlock) isExprKind()           {}
func (*ExprArray) isExprKind()            {}
func (*ExprCall) isExprKind()             {}
func (*ExprMethodCall) isExprKind()       {}
func (*ExprUse) isExprKind()              {}
func (*ExprTup) isExprKind()              {}
func (*ExprBinary) isExprKind()           {}
func (*ExprUnary) isExprKind()            {}
func (*ExprLit) isExprKind()              {}
func (*ExprCast) isExprKind()             {}
func (*ExprType) isExprKind()             {}
func (*ExprDropTemps) isExprKind()        {}
func (*LetExpr) isExprKind()              {}
func (*ExprIf) isExprKind()               {}
func (*ExprLoop) isExprKind()             {}
func (*ExprMatch) isExprKind()            {}
func (*Closure) isExprKind()              {}
func (*ExprBlock) isExprKind()            {}
func (*ExprAssign) isExprKind()           {}
func (*ExprAssignOp) isExprKind()         {}
func (*ExprFieldAccess) isExprKind()      {}
func (*ExprIndex) isExprKind()            {}
func (*ExprPath) isExprKind()             {}
func (*ExprAddrOf) isExprKind()           {}
func (*ExprBreak) isExprKind()            {}
func (*ExprContinue) isExprKind()         {}
func (*ExprRet) isExprKind()              {}
func (*ExprBecome) isExprKind()           {}
func (*InlineAsm) isExprKind()            {}
func (*ExprOffsetOf) isExprKind()         {}
func (*ExprStruct) isExprKind()           {}
func (*ExprRepeat) isExprKind()           {}
func (*ExprYield) isExprKind()            {}
func (*ExprUnsafeBinderCast) isExprKind() {}
func (*ExprErr) isExprKind()              {}

// StructTailKind is the variant of a StructTailExpr.
type StructTailKind uint8

const (
	// StructTailNone: all fields listed, `Foo { a, b }`.
	StructTailNone StructTailKind = iota
	// StructTailBase: `Foo { a, ..base }`.
	StructTailBase
	// StructTailDefaultFields: `Foo { a, .. }` using field defaults.
	StructTailDefaultFields
)

// StructTailExpr is what follows the fields of a struct expression.
type StructTailExpr struct {
	Kind StructTailKind
	Base *Expr     // StructTailBase
	Span base.Span // StructTailDefaultFields: the `..`
}

// ExprField is a field initializer `ident: expr` in a struct expression.
type ExprField struct {
	HirId       HirId
	Ident       base.Ident
	Expr        *Expr
	Span        base.Span
	IsShorthand bool
}

// Block is `{ stmts; expr }`.
type Block struct {
	Stmts []*Stmt
	// Expr is the trailing expression without semicolon, or nil.
	Expr  *Expr
	HirId HirId
	Rules BlockCheckMode
	// Span includes the braces.
	Span base.Span
	// TargetedByBreak is set for labeled blocks and `try` blocks that a
	// `break` may target.
	TargetedByBreak bool
}

// InnermostBlock follows trailing block expressions to the innermost block.
func (b *Block) InnermostBlock() *Block {
	for b.Expr != nil {
		inner, ok := b.Expr.Kind.(*ExprBlock)
		if !ok {
			break
		}
		b = inner.Block
	}
	return b
}

// UnsafeSource says who wrote an unsafe block.
type UnsafeSource uint8

const (
	CompilerGenerated UnsafeSource = iota
	UserProvided
)

// BlockCheckMode is DefaultBlock (Unsafe false) or UnsafeBlock(Source).
type BlockCheckMode struct {
	Unsafe bool
	Source UnsafeSource
}

// Stmt is a statement.
type Stmt struct {
	HirId HirId
	Kind  StmtKind
	Span  base.Span
}

// StmtKind is *LetStmt, *StmtItem, *StmtExpr or *StmtSemi.
type StmtKind interface{ isStmtKind() }

// StmtItem is an item statement; the item is a separate owner.
type StmtItem struct{ Item ItemId }

// StmtExpr is an expression statement without semicolon (unit type).
type StmtExpr struct{ Expr *Expr }

// StmtSemi is an expression statement with semicolon.
type StmtSemi struct{ Expr *Expr }

func (*LetStmt) isStmtKind()  {}
func (*StmtItem) isStmtKind() {}
func (*StmtExpr) isStmtKind() {}
func (*StmtSemi) isStmtKind() {}

// LocalSource hints at the code a `let` statement came from.
type LocalSource uint8

const (
	LocalNormal LocalSource = iota
	// LocalAsyncFn: parameter rebinding inside an async fn body.
	LocalAsyncFn
	// LocalAwaitDesugar: from a desugared `.await`.
	LocalAwaitDesugar
	// LocalAssignDesugar: from destructuring assignment.
	LocalAssignDesugar
	// LocalContract: from a contract `#[ensures]` check.
	LocalContract
)

// LetStmt is `let pat: ty = init else { els };` (StmtKind::Let).
type LetStmt struct {
	// Super is set for `super let`.
	Super bool
	Pat   *Pat
	Ty    *Ty
	Init  *Expr
	Els   *Block
	HirId HirId
	Span  base.Span
	// Source is LocalNormal unless the let comes from a desugaring.
	Source LocalSource
}

// Arm is a match arm `pat if guard => body`.
type Arm struct {
	HirId HirId
	Span  base.Span
	Pat   *Pat
	Guard *Expr
	Body  *Expr
}

// Param is a function or closure parameter in a body.
type Param struct {
	HirId  HirId
	Pat    *Pat
	TySpan base.Span
	Span   base.Span
}

// Body is the body of a function, closure, constant or static: parameter
// patterns plus the value expression.
type Body struct {
	Params []*Param
	Value  *Expr
}

// Id returns the body's id.
func (b *Body) Id() BodyId { return BodyId{HirId: b.Value.HirId} }

// CoroutineSource says which construct a desugared coroutine came from.
type CoroutineSource uint8

const (
	CoroutineSourceBlock CoroutineSource = iota
	CoroutineSourceClosure
	CoroutineSourceFn
)

// CoroutineDesugaring is async, gen or async gen.
type CoroutineDesugaring uint8

const (
	DesugaringAsync CoroutineDesugaring = iota
	DesugaringGen
	DesugaringAsyncGen
)

// CoroutineKind is Desugared(Desugaring, Source) when Desugared is set, and
// otherwise a coroutine literal with movability Mov.
type CoroutineKind struct {
	Desugared  bool
	Desugaring CoroutineDesugaring
	Source     CoroutineSource
	Mov        Movability
}

// Movability returns the coroutine's movability (async coroutines are
// static, gen coroutines movable).
func (k CoroutineKind) Movability() Movability {
	if !k.Desugared {
		return k.Mov
	}
	if k.Desugaring == DesugaringGen {
		return Movable
	}
	return Static
}

// IsFnLike reports whether the coroutine is the body of an async/gen fn.
func (k CoroutineKind) IsFnLike() bool { return k.Desugared && k.Source == CoroutineSourceFn }

// IsAsyncDesugaring reports whether k is async or async gen.
func (k CoroutineKind) IsAsyncDesugaring() bool {
	return k.Desugared && (k.Desugaring == DesugaringAsync || k.Desugaring == DesugaringAsyncGen)
}

// ClosureTag is the variant of a ClosureKind.
type ClosureTag uint8

const (
	// ClosurePlain is a plain closure.
	ClosurePlain ClosureTag = iota
	// ClosureCoroutine is a coroutine (Coroutine field).
	ClosureCoroutine
	// ClosureCoroutineClosure is an async/gen closure (Desugaring field).
	ClosureCoroutineClosure
)

// ClosureKind says what a closure expression is.
type ClosureKind struct {
	Tag        ClosureTag
	Coroutine  CoroutineKind
	Desugaring CoroutineDesugaring
}

// MatchSourceKind is the variant of a MatchSource.
type MatchSourceKind uint8

const (
	MatchNormal MatchSourceKind = iota
	MatchPostfix
	MatchForLoopDesugar
	MatchTryDesugar
	MatchAwaitDesugar
	MatchFormatArgs
)

// MatchSource hints at the code a match came from; TryDesugarId is the
// HirId of the `?` expression for MatchTryDesugar.
type MatchSource struct {
	Kind         MatchSourceKind
	TryDesugarId HirId
}

// Name returns the construct's name as rustc prints it.
func (m MatchSource) Name() string {
	return [...]string{"match", ".match", "for", "?", ".await", "format_args!()"}[m.Kind]
}

// LoopSource says which loop construct produced an ExprLoop.
type LoopSource uint8

const (
	LoopLoop LoopSource = iota
	LoopWhile
	LoopForLoop
)

// Name returns the keyword.
func (l LoopSource) Name() string { return [...]string{"loop", "while", "for"}[l] }

// Destination is the target of a break or continue; TargetId is the loop
// or block expression targeted.
type Destination struct {
	Label    *Label
	TargetId HirId
}

// YieldSource says whether a yield is a desugared `.await` (AwaitExpr is the
// awaited expression's HirId, invalid if absent) or a plain `yield`.
type YieldSource struct {
	Await     bool
	AwaitExpr HirId
}

// InlineAsmRegOrRegClass is an explicit register (`"eax"`) or a register
// class (`reg`), by name.
type InlineAsmRegOrRegClass struct {
	IsClass bool
	Name    string
}

// InlineAsmOperand is one of the Asm* operand types.
type InlineAsmOperand interface{ isAsmOperand() }

// AsmIn is `in(reg) expr`.
type AsmIn struct {
	Reg  InlineAsmRegOrRegClass
	Expr *Expr
}

// AsmOut is `out(reg) expr` / `lateout`; Expr nil for `_`.
type AsmOut struct {
	Reg  InlineAsmRegOrRegClass
	Late bool
	Expr *Expr
}

// AsmInOut is `inout(reg) expr`.
type AsmInOut struct {
	Reg  InlineAsmRegOrRegClass
	Late bool
	Expr *Expr
}

// AsmSplitInOut is `inout(reg) in => out`; OutExpr nil for `_`.
type AsmSplitInOut struct {
	Reg     InlineAsmRegOrRegClass
	Late    bool
	InExpr  *Expr
	OutExpr *Expr
}

// AsmConst is `const expr`.
type AsmConst struct{ AnonConst *ConstBlock }

// AsmSymFn is `sym path` naming a function (a path expression).
type AsmSymFn struct{ Expr *Expr }

// AsmSymStatic is `sym path` naming a static.
type AsmSymStatic struct {
	QPath QPath
	DefId base.DefId
}

// AsmLabel is `label { block }`.
type AsmLabel struct{ Block *Block }

func (*AsmIn) isAsmOperand()         {}
func (*AsmOut) isAsmOperand()        {}
func (*AsmInOut) isAsmOperand()      {}
func (*AsmSplitInOut) isAsmOperand() {}
func (*AsmConst) isAsmOperand()      {}
func (*AsmSymFn) isAsmOperand()      {}
func (*AsmSymStatic) isAsmOperand()  {}
func (*AsmLabel) isAsmOperand()      {}

// AsmOperandRegOf returns the register of an in/out operand.
func AsmOperandRegOf(op InlineAsmOperand) (InlineAsmRegOrRegClass, bool) {
	switch op := op.(type) {
	case *AsmIn:
		return op.Reg, true
	case *AsmOut:
		return op.Reg, true
	case *AsmInOut:
		return op.Reg, true
	case *AsmSplitInOut:
		return op.Reg, true
	}
	return InlineAsmRegOrRegClass{}, false
}

// IsClobber reports whether op is `out("reg") _`.
func IsClobber(op InlineAsmOperand) bool {
	o, ok := op.(*AsmOut)
	return ok && !o.Reg.IsClass && o.Expr == nil
}

// AsmOperandSpan is an operand with its span.
type AsmOperandSpan struct {
	Op   InlineAsmOperand
	Span base.Span
}

// AsmTemplateStr is one template string argument: its text, the snippet
// as written (empty if unknown) and its span.
type AsmTemplateStr struct {
	Sym     string
	Snippet string
	Span    base.Span
}

// InlineAsm is an `asm!`/`naked_asm!` expression (ExprKind::InlineAsm) or
// the assembly of a `global_asm!` item.
type InlineAsm struct {
	AsmMacro     AsmMacro
	Template     []InlineAsmTemplatePiece
	TemplateStrs []AsmTemplateStr
	Operands     []AsmOperandSpan
	Options      InlineAsmOptions
	LineSpans    []base.Span
}

// ContainsLabel reports whether an operand is a label block.
func (a *InlineAsm) ContainsLabel() bool {
	for _, op := range a.Operands {
		if _, ok := op.Op.(*AsmLabel); ok {
			return true
		}
	}
	return false
}

// BodyOwnerKind classifies the owner of a body.
type BodyOwnerKind uint8

const (
	BodyOwnerFn BodyOwnerKind = iota
	BodyOwnerClosure
	// BodyOwnerConst: const items, associated consts, anon consts.
	BodyOwnerConst
	// BodyOwnerInlineConst: `const { }` blocks (Const{inline: true}).
	BodyOwnerInlineConst
	BodyOwnerStatic
	BodyOwnerStaticMut
	// BodyOwnerGlobalAsm: the fake body of a global_asm! item.
	BodyOwnerGlobalAsm
)

// IsFnOrClosure reports whether k is Fn or Closure.
func (k BodyOwnerKind) IsFnOrClosure() bool { return k == BodyOwnerFn || k == BodyOwnerClosure }

// ConstContext is the kind of const-checked context a body is in.
type ConstContext uint8

const (
	ConstContextConstFn ConstContext = iota
	ConstContextStatic
	ConstContextStaticMut
	// ConstContextConst: const items and other const contexts that allow
	// promotion of const fn calls.
	ConstContextConst
	// ConstContextConstNoFnPromotion: inline consts and comptime fns.
	ConstContextConstNoFnPromotion
)

// TraitCandidate is a trait in scope at a method call or path, with the
// imports that brought it into scope.
type TraitCandidate struct {
	DefId     base.DefId
	ImportIds []base.DefId
	// LintAmbiguous is set if the trait is ambiguously glob-imported.
	LintAmbiguous bool
}

// Upvar is a variable captured by a closure.
type Upvar struct {
	// Span is the first use.
	Span base.Span
}
