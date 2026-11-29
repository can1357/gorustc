package hir

import "cmd/compile/internal/rust/base"

// BinOpKind is a binary operator (rustc_ast::BinOpKind, same order).
type BinOpKind uint8

const (
	BinAdd BinOpKind = iota
	BinSub
	BinMul
	BinDiv
	BinRem
	BinAnd
	BinOr
	BinBitXor
	BinBitAnd
	BinBitOr
	BinShl
	BinShr
	BinEq
	BinLt
	BinLe
	BinNe
	BinGe
	BinGt
	numBinOps
)

var binOpStrs = [numBinOps]string{
	"+", "-", "*", "/", "%", "&&", "||", "^", "&", "|", "<<", ">>", "==", "<", "<=", "!=", ">=", ">",
}

// AsStr returns the operator token.
func (k BinOpKind) AsStr() string  { return binOpStrs[k] }
func (k BinOpKind) String() string { return binOpStrs[k] }

// IsLazy reports whether k is `&&` or `||`.
func (k BinOpKind) IsLazy() bool { return k == BinAnd || k == BinOr }

// IsComparison reports whether k is a comparison operator.
func (k BinOpKind) IsComparison() bool {
	switch k {
	case BinEq, BinNe, BinLt, BinLe, BinGt, BinGe:
		return true
	}
	return false
}

// IsByValue reports whether the operator takes its operands by value
// (comparisons take them by reference).
func (k BinOpKind) IsByValue() bool { return !k.IsComparison() }

// BinOpCategory groups operators by their builtin typing rules (rustc_hir_typeck
// op.rs).
type BinOpCategory uint8

const (
	// CategoryShortcircuit: `&&`, `||` (not overloadable).
	CategoryShortcircuit BinOpCategory = iota
	// CategoryShift: `<<`, `>>`; for integers the rhs may be any integer type.
	CategoryShift
	// CategoryMath: `+ - * / %`; equal operand types, same result type.
	CategoryMath
	// CategoryBitwise: `& | ^`; like Math, also for bool.
	CategoryBitwise
	// CategoryComparison: `== != < <= > >=`; equal operand types, bool result.
	CategoryComparison
)

// Category returns the operator's category.
func (k BinOpKind) Category() BinOpCategory {
	switch k {
	case BinShl, BinShr:
		return CategoryShift
	case BinAdd, BinSub, BinMul, BinDiv, BinRem:
		return CategoryMath
	case BinBitXor, BinBitAnd, BinBitOr:
		return CategoryBitwise
	case BinAnd, BinOr:
		return CategoryShortcircuit
	}
	return CategoryComparison
}

// binOpLang maps operators to (method name, lang item name of the trait)
// as in rustc_hir_typeck's lang_item_for_binop.
var binOpLang = [numBinOps][2]string{
	BinAdd: {"add", "add"}, BinSub: {"sub", "sub"}, BinMul: {"mul", "mul"},
	BinDiv: {"div", "div"}, BinRem: {"rem", "rem"}, BinBitXor: {"bitxor", "bitxor"},
	BinBitAnd: {"bitand", "bitand"}, BinBitOr: {"bitor", "bitor"}, BinShl: {"shl", "shl"},
	BinShr: {"shr", "shr"}, BinLt: {"lt", "partial_ord"}, BinLe: {"le", "partial_ord"},
	BinGe: {"ge", "partial_ord"}, BinGt: {"gt", "partial_ord"}, BinEq: {"eq", "eq"},
	BinNe: {"ne", "eq"},
}

// OverloadMethod returns the trait method an overloaded use of k calls
// (`add`, `lt`, ...) and the name of the lang item of its trait (`add`,
// `partial_ord`, `eq`, ...; middle.LangItem names). It panics for `&&`/`||`.
func (k BinOpKind) OverloadMethod() (method, langItem string) {
	if k.IsLazy() {
		base.Bugf("&& and || are not overloadable")
	}
	e := binOpLang[k]
	return e[0], e[1]
}

// BinOp is a binary operator with its span.
type BinOp struct {
	Node BinOpKind
	Span base.Span
}

// AssignOpKind is a compound assignment operator (same order as rustc).
type AssignOpKind uint8

const (
	AddAssign AssignOpKind = iota
	SubAssign
	MulAssign
	DivAssign
	RemAssign
	BitXorAssign
	BitAndAssign
	BitOrAssign
	ShlAssign
	ShrAssign
	numAssignOps
)

var assignOpStrs = [numAssignOps]string{"+=", "-=", "*=", "/=", "%=", "^=", "&=", "|=", "<<=", ">>="}

// AsStr returns the operator token.
func (k AssignOpKind) AsStr() string  { return assignOpStrs[k] }
func (k AssignOpKind) String() string { return assignOpStrs[k] }

// IsByValue is always true: compound assignments take operands by value.
func (k AssignOpKind) IsByValue() bool { return true }

// BinOp returns the binary operator a compound assignment applies.
func (k AssignOpKind) BinOp() BinOpKind {
	return [numAssignOps]BinOpKind{BinAdd, BinSub, BinMul, BinDiv, BinRem, BinBitXor, BinBitAnd,
		BinBitOr, BinShl, BinShr}[k]
}

// Category returns the operator's category.
func (k AssignOpKind) Category() BinOpCategory { return k.BinOp().Category() }

// OverloadMethod returns the trait method (`add_assign`, ...) and the lang
// item name of its trait (`add_assign`, ...).
func (k AssignOpKind) OverloadMethod() (method, langItem string) {
	m, _ := k.BinOp().OverloadMethod()
	return m + "_assign", m + "_assign"
}

// AssignOp is a compound assignment operator with its span.
type AssignOp struct {
	Node AssignOpKind
	Span base.Span
}

// UnOp is a unary operator. `&` is not an operator (see ExprAddrOf).
type UnOp uint8

const (
	UnDeref UnOp = iota
	UnNot
	UnNeg
)

// AsStr returns the operator token.
func (o UnOp) AsStr() string  { return [...]string{"*", "!", "-"}[o] }
func (o UnOp) String() string { return o.AsStr() }

// IsByValue reports whether the operator takes its operand by value.
func (o UnOp) IsByValue() bool { return o == UnNeg || o == UnNot }

// OverloadMethod returns the trait method (`not`, `neg`) and lang item name
// of its trait. It panics for Deref, which is handled by autoderef.
func (o UnOp) OverloadMethod() (method, langItem string) {
	switch o {
	case UnNot:
		return "not", "not"
	case UnNeg:
		return "neg", "neg"
	}
	base.Bugf("Deref is not overloadable")
	return "", ""
}
