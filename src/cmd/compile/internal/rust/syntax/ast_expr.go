package syntax

import (
	"cmd/compile/internal/rust/base"
)

// Expr is an expression. Tokens is set by the parser only for expressions
// with outer attributes.
type Expr struct {
	ID     NodeId
	Kind   ExprKind
	Span   base.Span
	Attrs  []*Attribute
	Tokens TokenStream
}

// ExprKind is the kind of an expression. Implementations: *ExprArray,
// *ExprConstBlock, *ExprCall, *MethodCall, *ExprTup, *ExprBinary,
// *ExprUnary, *ExprMove, *ExprLit, *ExprCast, *ExprType, *ExprLet, *ExprIf,
// *ExprWhile, *ForLoop, *ExprLoop, *ExprMatch, *Closure, *ExprBlock,
// *ExprGen, *ExprAwait, *ExprUse, *ExprTryBlock, *ExprAssign,
// *ExprAssignOp, *ExprFieldAccess, *ExprIndex, *ExprRange, *ExprUnderscore,
// *ExprPath, *ExprAddrOf, *ExprBreak, *ExprContinue, *ExprRet, *InlineAsm,
// *ExprOffsetOf, *MacCall, *StructExpr, *ExprRepeat, *ExprParen, *ExprTry,
// *ExprYield, *ExprYeet, *ExprBecome, *ExprIncludedBytes, *FormatArgs,
// *ExprUnsafeBinderCast, *ExprGcaMacro.
type ExprKind interface{ exprKind() }

// ExprArray is `[a, b, c]`.
type ExprArray struct {
	Elems []*Expr
}

// ExprConstBlock is `const { ... }`.
type ExprConstBlock struct {
	AnonConst *AnonConst
}

// ExprCall is `f(a, b)`.
type ExprCall struct {
	Func *Expr
	Args []*Expr
}

// MethodCall is `receiver.seg::<T>(args)`; Span covers `seg::<T>(args)`.
type MethodCall struct {
	Seg      PathSegment
	Receiver *Expr
	Args     []*Expr
	Span     base.Span
}

// ExprTup is `(a, b)`.
type ExprTup struct {
	Elems []*Expr
}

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

// ExprMove is the experimental `move(expr)` operator; Span is the keyword.
type ExprMove struct {
	Expr *Expr
	Span base.Span
}

// ExprLit is a literal expression; the token literal is converted to a
// value by [LitValueFromToken].
type ExprLit struct {
	Lit Lit
}

// ExprCast is `expr as T`.
type ExprCast struct {
	Expr *Expr
	Ty   *Ty
}

// ExprType is the builtin type ascription `type_ascribe!(expr, T)`.
type ExprType struct {
	Expr *Expr
	Ty   *Ty
}

// ExprLet is `let pat = expr` in a condition (let chains); Span covers the
// whole `let`.
type ExprLet struct {
	Pat  *Pat
	Expr *Expr
	Span base.Span
}

// ExprIf is `if cond { then } else els`; Else is a block or if expression.
type ExprIf struct {
	Cond *Expr
	Then *Block
	Else *Expr
}

// ExprWhile is `'label: while cond { body }`.
type ExprWhile struct {
	Cond  *Expr
	Body  *Block
	Label *Label
}

// ForLoopKind distinguishes `for` from `for await`.
type ForLoopKind uint8

const (
	ForLoopFor ForLoopKind = iota
	ForLoopForAwait
)

// ForLoop is `'label: for pat in iter { body }`.
type ForLoop struct {
	Pat   *Pat
	Iter  *Expr
	Body  *Block
	Label *Label
	Kind  ForLoopKind
}

// ExprLoop is `'label: loop { body }`; Span is the `loop` keyword.
type ExprLoop struct {
	Body  *Block
	Label *Label
	Span  base.Span
}

// MatchKind distinguishes `match x {}` from postfix `x.match {}`.
type MatchKind uint8

const (
	MatchPrefix MatchKind = iota
	MatchPostfix
)

// ExprMatch is `match scrutinee { arms }`.
type ExprMatch struct {
	Scrutinee *Expr
	Arms      []*Arm
	Kind      MatchKind
}

// CaptureByKind is the tag of a CaptureBy.
type CaptureByKind uint8

const (
	CaptureByRef   CaptureByKind = iota
	CaptureByValue               // `move`
	CaptureByUse                 // `use`
)

// CaptureBy is a closure's capture clause; Span is the keyword.
type CaptureBy struct {
	Kind CaptureByKind
	Span base.Span
}

// ClosureBinder is the optional `for<'a>` of a closure.
type ClosureBinder struct {
	Present       bool
	Span          base.Span
	GenericParams []*GenericParam
}

// Closure is `for<'a> static async move |params| -> R { body }`.
type Closure struct {
	Binder          ClosureBinder
	CaptureClause   CaptureBy
	Constness       Const
	CoroutineMarker *CoroutineMarker
	Movability      Movability
	FnDecl          *FnDecl
	Body            *Expr
	FnDeclSpan      base.Span
	FnArgSpan       base.Span
}

// ExprBlock is `'label: { ... }` or `unsafe { ... }`.
type ExprBlock struct {
	Block *Block
	Label *Label
}

// ExprGen is an `async`/`gen`/`async gen` block; DeclSpan covers the
// keywords.
type ExprGen struct {
	Capture  CaptureBy
	Block    *Block
	Kind     CoroutineKind
	DeclSpan base.Span
}

// ExprAwait is `expr.await`; Span is the `await` keyword.
type ExprAwait struct {
	Expr *Expr
	Span base.Span
}

// ExprUse is `expr.use`; Span is the `use` keyword.
type ExprUse struct {
	Expr *Expr
	Span base.Span
}

// ExprTryBlock is `try { ... }` or `try bikeshed T { ... }`.
type ExprTryBlock struct {
	Block *Block
	Ty    *Ty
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

// ExprFieldAccess is `expr.field` or `expr.0` (rustc's ExprKind::Field).
type ExprFieldAccess struct {
	Expr  *Expr
	Ident base.Ident
}

// ExprIndex is `expr[index]`; Span covers the brackets.
type ExprIndex struct {
	Expr, Index *Expr
	Span        base.Span
}

// RangeLimits says whether a range includes its end.
type RangeLimits uint8

const (
	RangeHalfOpen RangeLimits = iota // `..`
	RangeClosed                      // `..=`
)

// ExprRange is `start..end` / `start..=end`; ends may be nil.
type ExprRange struct {
	Start, End *Expr
	Limits     RangeLimits
}

// ExprUnderscore is `_` in destructuring assignments.
type ExprUnderscore struct{}

// ExprPath is a path expression, optionally qualified.
type ExprPath struct {
	QSelf *QSelf
	Path  Path
}

// BorrowKind is the kind of a borrow expression.
type BorrowKind uint8

const (
	BorrowRef BorrowKind = iota // `&e`, `&mut e`
	BorrowRaw                   // `&raw const e`, `&raw mut e`
	BorrowPin                   // `&pin const e`, `&pin mut e`
)

// ExprAddrOf is a borrow expression.
type ExprAddrOf struct {
	Kind BorrowKind
	Mut  Mutability
	Expr *Expr
}

// ExprBreak is `break 'label expr`.
type ExprBreak struct {
	Label *Label
	Expr  *Expr
}

// ExprContinue is `continue 'label`.
type ExprContinue struct {
	Label *Label
}

// ExprRet is `return expr`.
type ExprRet struct {
	Expr *Expr
}

// ExprOffsetOf is `offset_of!(T, a.b.0)`.
type ExprOffsetOf struct {
	Container *Ty
	Fields    []base.Ident
}

// StructRestKind is the tag of a StructRest.
type StructRestKind uint8

const (
	StructRestNone StructRestKind = iota
	StructRestBase                // `..base`
	StructRestRest                // `..` (default field values)
)

// StructRest is the optional `..base` / `..` of a struct expression.
type StructRest struct {
	Kind StructRestKind
	Base *Expr
	Span base.Span // of the `..` for StructRestRest
}

// StructExpr is `Path { a: 1, b, ..rest }`.
type StructExpr struct {
	QSelf  *QSelf
	Path   Path
	Fields []*ExprField
	Rest   StructRest
}

// ExprRepeat is `[expr; count]`.
type ExprRepeat struct {
	Elem  *Expr
	Count *AnonConst
}

// ExprParen is `(expr)`.
type ExprParen struct {
	Expr *Expr
}

// ExprTry is `expr?`.
type ExprTry struct {
	Expr *Expr
}

// ExprYield is `yield expr` or postfix `expr.yield`.
type ExprYield struct {
	Expr    *Expr
	Postfix bool
}

// ExprYeet is `do yeet expr`.
type ExprYeet struct {
	Expr *Expr
}

// ExprBecome is `become expr`.
type ExprBecome struct {
	Expr *Expr
}

// ExprIncludedBytes holds the bytes of `include_bytes!`.
type ExprIncludedBytes struct {
	Bytes []byte
}

// UnsafeBinderCastKind distinguishes `wrap_binder!` from `unwrap_binder!`.
type UnsafeBinderCastKind uint8

const (
	UnsafeBinderWrap UnsafeBinderCastKind = iota
	UnsafeBinderUnwrap
)

// ExprUnsafeBinderCast is `wrap_binder!(e, T)` / `unwrap_binder!(e)`.
type ExprUnsafeBinderCast struct {
	Kind UnsafeBinderCastKind
	Expr *Expr
	Ty   *Ty
}

// ExprGcaMacro is a generic-const-argument macro in expression position.
type ExprGcaMacro struct {
	Expr *Expr
}

func (*ExprArray) exprKind()            {}
func (*ExprConstBlock) exprKind()       {}
func (*ExprCall) exprKind()             {}
func (*MethodCall) exprKind()           {}
func (*ExprTup) exprKind()              {}
func (*ExprBinary) exprKind()           {}
func (*ExprUnary) exprKind()            {}
func (*ExprMove) exprKind()             {}
func (*ExprLit) exprKind()              {}
func (*ExprCast) exprKind()             {}
func (*ExprType) exprKind()             {}
func (*ExprLet) exprKind()              {}
func (*ExprIf) exprKind()               {}
func (*ExprWhile) exprKind()            {}
func (*ForLoop) exprKind()              {}
func (*ExprLoop) exprKind()             {}
func (*ExprMatch) exprKind()            {}
func (*Closure) exprKind()              {}
func (*ExprBlock) exprKind()            {}
func (*ExprGen) exprKind()              {}
func (*ExprAwait) exprKind()            {}
func (*ExprUse) exprKind()              {}
func (*ExprTryBlock) exprKind()         {}
func (*ExprAssign) exprKind()           {}
func (*ExprAssignOp) exprKind()         {}
func (*ExprFieldAccess) exprKind()      {}
func (*ExprIndex) exprKind()            {}
func (*ExprRange) exprKind()            {}
func (*ExprUnderscore) exprKind()       {}
func (*ExprPath) exprKind()             {}
func (*ExprAddrOf) exprKind()           {}
func (*ExprBreak) exprKind()            {}
func (*ExprContinue) exprKind()         {}
func (*ExprRet) exprKind()              {}
func (*InlineAsm) exprKind()            {}
func (*ExprOffsetOf) exprKind()         {}
func (*MacCall) exprKind()              {}
func (*StructExpr) exprKind()           {}
func (*ExprRepeat) exprKind()           {}
func (*ExprParen) exprKind()            {}
func (*ExprTry) exprKind()              {}
func (*ExprYield) exprKind()            {}
func (*ExprYeet) exprKind()             {}
func (*ExprBecome) exprKind()           {}
func (*ExprIncludedBytes) exprKind()    {}
func (*FormatArgs) exprKind()           {}
func (*ExprUnsafeBinderCast) exprKind() {}
func (*ExprGcaMacro) exprKind()         {}

// PeelParens strips parentheses.
func (e *Expr) PeelParens() *Expr {
	for {
		p, ok := e.Kind.(*ExprParen)
		if !ok {
			return e
		}
		e = p.Expr
	}
}

// PeelParensAndRefs strips parentheses and `&`/`&mut` borrows.
func (e *Expr) PeelParensAndRefs() *Expr {
	for {
		switch k := e.Kind.(type) {
		case *ExprParen:
			e = k.Expr
		case *ExprAddrOf:
			if k.Kind != BorrowRef {
				return e
			}
			e = k.Expr
		default:
			return e
		}
	}
}

// MaybeUnwrapBlock removes one layer of braces around a single trailing
// expression (`{ e }` -> `e`) of an unlabeled block, or returns e.
func (e *Expr) MaybeUnwrapBlock() *Expr {
	if b, ok := e.Kind.(*ExprBlock); ok && b.Label == nil && len(b.Block.Stmts) == 1 {
		if s, ok := b.Block.Stmts[0].Kind.(*StmtExpr); ok {
			return s.Expr
		}
	}
	return e
}

// IsPotentialTrivialConstArg reports whether e (after removing at most one
// layer of braces) is an unqualified single-segment path without generic
// arguments, i.e. could be a const argument that needs no anon const. Only
// meaningful after macro expansion.
func (e *Expr) IsPotentialTrivialConstArg() bool {
	p, ok := e.MaybeUnwrapBlock().Kind.(*ExprPath)
	return ok && p.QSelf == nil && p.Path.IsSingleArglessIdent()
}

// OptionallyBracedMacCall reports whether e is a macro call, possibly in
// one layer of braces (unless alreadyStripped). It returns whether braces
// were peeled (now or before) and the NodeId of the macro call statement or
// expression.
func (e *Expr) OptionallyBracedMacCall(alreadyStripped bool) (braced bool, id NodeId, ok bool) {
	switch k := e.Kind.(type) {
	case *ExprBlock:
		if k.Label != nil || len(k.Block.Stmts) != 1 || alreadyStripped {
			return false, 0, false
		}
		st := k.Block.Stmts[0]
		switch sk := st.Kind.(type) {
		case *MacCallStmt:
			return true, st.ID, true
		case *StmtExpr:
			if _, isMac := sk.Expr.Kind.(*MacCall); isMac {
				return true, sk.Expr.ID, true
			}
		}
	case *MacCall:
		return alreadyStripped, e.ID, true
	}
	return false, 0, false
}

// BinOpKind is a binary operator.
type BinOpKind uint8

const (
	BinAdd    BinOpKind = iota // +
	BinSub                     // -
	BinMul                     // *
	BinDiv                     // /
	BinRem                     // %
	BinAnd                     // &&
	BinOr                      // ||
	BinBitXor                  // ^
	BinBitAnd                  // &
	BinBitOr                   // |
	BinShl                     // <<
	BinShr                     // >>
	BinEq                      // ==
	BinLt                      // <
	BinLe                      // <=
	BinNe                      // !=
	BinGe                      // >=
	BinGt                      // >
)

var binOpStrings = [...]string{"+", "-", "*", "/", "%", "&&", "||", "^", "&", "|", "<<", ">>",
	"==", "<", "<=", "!=", ">=", ">"}

// AsStr returns the operator's source text.
func (k BinOpKind) AsStr() string { return binOpStrings[k] }

// IsLazy reports whether the operator short-circuits.
func (k BinOpKind) IsLazy() bool { return k == BinAnd || k == BinOr }

// IsComparison reports whether k is a comparison operator.
func (k BinOpKind) IsComparison() bool { return k >= BinEq }

// IsByValue reports whether the operator takes its operands by value (as
// opposed to comparisons, which take them by reference).
func (k BinOpKind) IsByValue() bool { return !k.IsComparison() }

// BinOp is a binary operator with its span.
type BinOp struct {
	Kind BinOpKind
	Span base.Span
}

// AssignOpKind is a compound assignment operator.
type AssignOpKind uint8

const (
	AddAssign    AssignOpKind = iota // +=
	SubAssign                        // -=
	MulAssign                        // *=
	DivAssign                        // /=
	RemAssign                        // %=
	BitXorAssign                     // ^=
	BitAndAssign                     // &=
	BitOrAssign                      // |=
	ShlAssign                        // <<=
	ShrAssign                        // >>=
)

var assignOpStrings = [...]string{"+=", "-=", "*=", "/=", "%=", "^=", "&=", "|=", "<<=", ">>="}

// AsStr returns the operator's source text.
func (k AssignOpKind) AsStr() string { return assignOpStrings[k] }

// BinOp returns the binary operator a compound assignment applies.
func (k AssignOpKind) BinOp() BinOpKind {
	return [...]BinOpKind{BinAdd, BinSub, BinMul, BinDiv, BinRem, BinBitXor, BinBitAnd, BinBitOr,
		BinShl, BinShr}[k]
}

// IsByValue reports whether the operator takes the right operand by value;
// all compound assignments do.
func (k AssignOpKind) IsByValue() bool { return true }

// AssignOp is a compound assignment operator with its span.
type AssignOp struct {
	Kind AssignOpKind
	Span base.Span
}

// UnOp is a unary operator.
type UnOp uint8

const (
	UnDeref UnOp = iota // *
	UnNot               // !
	UnNeg               // -
)

// AsStr returns the operator's source text.
func (o UnOp) AsStr() string { return [...]string{"*", "!", "-"}[o] }

// IsByValue reports whether the operator takes its operand by value.
func (o UnOp) IsByValue() bool { return o == UnNeg || o == UnNot }

// BlockCheckMode says whether a block is `unsafe`.
type BlockCheckMode uint8

const (
	BlockDefault BlockCheckMode = iota
	BlockUnsafeUserProvided
	BlockUnsafeCompilerGenerated
)

// Block is `{ stmts }`.
type Block struct {
	Stmts []*Stmt
	ID    NodeId
	Rules BlockCheckMode
	Span  base.Span
}

// Stmt is a statement. Tokens holds the statement's token trees (outer
// attributes included) when its kind can carry attributes.
type Stmt struct {
	ID     NodeId
	Kind   StmtKind
	Span   base.Span
	Tokens TokenStream
}

// StmtKind is the kind of a statement. Implementations: *Local (`let`),
// *StmtItem, *StmtExpr, *StmtSemi, *StmtEmpty, *MacCallStmt.
type StmtKind interface{ stmtKind() }

// StmtItem is an item declaration statement.
type StmtItem struct {
	Item *Item
}

// StmtExpr is an expression without trailing semicolon.
type StmtExpr struct {
	Expr *Expr
}

// StmtSemi is an expression with trailing semicolon.
type StmtSemi struct {
	Expr *Expr
}

// StmtEmpty is a lone `;`.
type StmtEmpty struct{}

func (*Local) stmtKind()       {}
func (*StmtItem) stmtKind()    {}
func (*StmtExpr) stmtKind()    {}
func (*StmtSemi) stmtKind()    {}
func (*StmtEmpty) stmtKind()   {}
func (*MacCallStmt) stmtKind() {}

// Attrs returns the attributes of the statement's kind.
func (s *Stmt) Attrs() []*Attribute {
	switch k := s.Kind.(type) {
	case *Local:
		return k.Attrs
	case *StmtItem:
		return k.Item.Attrs
	case *StmtExpr:
		return k.Expr.Attrs
	case *StmtSemi:
		return k.Expr.Attrs
	case *MacCallStmt:
		return k.Attrs
	}
	return nil
}

// HasTrailingSemicolon reports whether the statement ends in `;`.
func (s *Stmt) HasTrailingSemicolon() bool {
	switch k := s.Kind.(type) {
	case *StmtSemi:
		return true
	case *MacCallStmt:
		return k.Style == MacStmtSemicolon
	}
	return false
}

// MacStmtStyle says how a macro statement is terminated.
type MacStmtStyle uint8

const (
	MacStmtSemicolon MacStmtStyle = iota // `foo!(...);`, `foo![...];`
	MacStmtBraces                        // `foo! { ... }`
	MacStmtNoBraces                      // `foo!(...)` as a trailing expression
)

// MacCallStmt is a macro invocation in statement position.
type MacCallStmt struct {
	Mac   *MacCall
	Style MacStmtStyle
	Attrs []*Attribute
}

// Local is `super let pat: ty = init else { els };`. Init is nil for a
// plain declaration; Else is set only for let-else.
type Local struct {
	ID        NodeId
	Super     OptSpan
	Pat       *Pat
	Ty        *Ty
	Init      *Expr
	Else      *Block
	Span      base.Span
	ColonSpan OptSpan
	Attrs     []*Attribute
}

// Arm is a match arm; Body is nil for never-pattern arms without body.
type Arm struct {
	Attrs         []*Attribute
	Pat           *Pat
	Guard         *Guard
	Body          *Expr
	Span          base.Span
	ID            NodeId
	IsPlaceholder bool
	Tokens        TokenStream
}

// Guard is an `if cond` match or pattern guard.
type Guard struct {
	Cond              *Expr
	SpanWithLeadingIf base.Span
}

// ExprField is `ident: expr` or shorthand `ident` in a struct expression.
type ExprField struct {
	Attrs         []*Attribute
	ID            NodeId
	Span          base.Span
	Ident         base.Ident
	Expr          *Expr
	IsShorthand   bool
	IsPlaceholder bool
	Tokens        TokenStream
}

// MacCall is a macro invocation `path!(tokens)`. It implements every kind
// interface a macro can stand for (expression, pattern, type, item,
// associated item, foreign item).
type MacCall struct {
	Path Path
	Args *DelimArgs
}

// Span returns the span of the whole invocation.
func (m *MacCall) Span() base.Span { return m.Path.Span.To(m.Args.DSpan.Entire()) }

// DelimArgs are delimited macro or attribute arguments; Delim is never
// invisible.
type DelimArgs struct {
	DSpan  DelimSpan
	Delim  Delimiter
	Tokens TokenStream
}

// NeedSemicolon reports whether a macro with these arguments needs a `;`
// as a standalone item or statement.
func (d *DelimArgs) NeedSemicolon() bool { return d.Delim.Kind != DelimBrace }

// EiiDecl is the `#[eii_declaration(path, unsafe)]` of a macro definition.
type EiiDecl struct {
	ForeignItem Path
	ImplUnsafe  bool
}

// MacroDef is a `macro_rules!` (MacroRules) or `macro` definition.
type MacroDef struct {
	Body           *DelimArgs
	MacroRules     bool
	EiiDeclaration *EiiDecl
}

// InlineAsmOptions are `options(...)` of an asm block.
type InlineAsmOptions uint16

const (
	AsmPure InlineAsmOptions = 1 << iota
	AsmNomem
	AsmReadonly
	AsmPreservesFlags
	AsmNoreturn
	AsmNostack
	AsmAttSyntax
	AsmRaw
	AsmMayUnwind
)

// AsmMacro says which asm macro produced an InlineAsm.
type AsmMacro uint8

const (
	AsmMacroAsm AsmMacro = iota
	AsmMacroGlobalAsm
	AsmMacroNakedAsm
)

// MacroName returns the macro's name.
func (m AsmMacro) MacroName() string {
	return [...]string{"asm", "global_asm", "naked_asm"}[m]
}

// InlineAsmTemplatePiece is a literal string or an operand placeholder.
type InlineAsmTemplatePiece struct {
	IsPlaceholder bool
	String        string
	OperandIdx    int
	Modifier      rune // 0 when absent
	Span          base.Span
}

// InlineAsmRegOrRegClass is `"eax"` (explicit register) or `reg` (class).
type InlineAsmRegOrRegClass struct {
	IsClass bool
	Name    string
}

// InlineAsmSym is the operand of `sym path`.
type InlineAsmSym struct {
	ID    NodeId
	QSelf *QSelf
	Path  Path
}

// InlineAsmOperandKind is the tag of an InlineAsmOperand.
type InlineAsmOperandKind uint8

const (
	AsmOperandIn InlineAsmOperandKind = iota
	AsmOperandOut
	AsmOperandInOut
	AsmOperandSplitInOut
	AsmOperandConst
	AsmOperandSym
	AsmOperandLabel
)

// InlineAsmOperand is one asm operand. Fields used per kind:
// In: Reg, Expr. Out: Reg, Late, Expr (nil for `_`). InOut: Reg, Late,
// Expr. SplitInOut: Reg, Late, Expr (input), OutExpr (nil for `_`).
// Const: AnonConst. Sym: Sym. Label: Block.
type InlineAsmOperand struct {
	Kind      InlineAsmOperandKind
	Reg       InlineAsmRegOrRegClass
	Late      bool
	Expr      *Expr
	OutExpr   *Expr
	AnonConst *AnonConst
	Sym       *InlineAsmSym
	Block     *Block
	Span      base.Span
}

// InlineAsmTemplateStr is one template string argument with its symbol,
// optional snippet and span.
type InlineAsmTemplateStr struct {
	Symbol  string
	Snippet string // "" when absent
	Span    base.Span
}

// InlineAsmClobberAbi is a `clobber_abi("C")` argument.
type InlineAsmClobberAbi struct {
	Abi  string
	Span base.Span
}

// InlineAsm is an `asm!`, `global_asm!` or `naked_asm!` invocation after
// argument parsing. It implements ExprKind and ItemKind (global_asm!).
type InlineAsm struct {
	AsmMacro     AsmMacro
	Template     []InlineAsmTemplatePiece
	TemplateStrs []InlineAsmTemplateStr
	Operands     []InlineAsmOperand
	ClobberAbis  []InlineAsmClobberAbi
	Options      InlineAsmOptions
	LineSpans    []base.Span
}
