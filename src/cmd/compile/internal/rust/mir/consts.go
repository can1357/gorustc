package mir

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/ty"
)

// ConstKindTag is the variant of a [Const].
type ConstKindTag uint8

const (
	// ConstTy: a type-system constant TyConst of type Ty.
	ConstTy ConstKindTag = iota
	// ConstUnevaluated: an unevaluated constant Uneval of type Ty.
	ConstUnevaluated
	// ConstVal: an evaluated value Val of type Ty.
	ConstVal
)

// UnevaluatedConst is an unevaluated, possibly generic constant used in
// MIR: a const item, associated const, anon/inline const or promoted of
// Def, applied to Args (rustc mir::UnevaluatedConst).
type UnevaluatedConst struct {
	Def      base.DefId
	Args     ty.GenericArgs
	Promoted OptPromoted
}

// ShrinkToTy returns the type-system form of a non-promoted constant.
func (u UnevaluatedConst) ShrinkToTy() ty.UnevaluatedConst {
	if u.Promoted.IsSome() {
		base.Bugf("mir: ShrinkToTy of a promoted constant")
	}
	return ty.UnevaluatedConst{Def: u.Def, Args: u.Args}
}

// Const is a constant in MIR (rustc mir::Const). It is comparable. Field
// Ty is the declared type; use [Const.Type] for rustc's Const::ty.
type Const struct {
	Kind    ConstKindTag
	Ty      *ty.Ty
	TyConst *ty.Const
	Uneval  UnevaluatedConst
	Val     ConstValue
}

// TyConstOf returns Const::Ty(t, c).
func TyConstOf(t *ty.Ty, c *ty.Const) Const { return Const{Kind: ConstTy, Ty: t, TyConst: c} }

// UnevaluatedOf returns Const::Unevaluated(u, t).
func UnevaluatedOf(u UnevaluatedConst, t *ty.Ty) Const {
	return Const{Kind: ConstUnevaluated, Ty: t, Uneval: u}
}

// ValConst returns Const::Val(v, t).
func ValConst(v ConstValue, t *ty.Ty) Const { return Const{Kind: ConstVal, Ty: t, Val: v} }

// ZeroSizedConst returns the constant of the zero-sized type t.
func ZeroSizedConst(t *ty.Ty) Const { return ValConst(ZeroSizedValue, t) }

// BoolConst returns the constant b.
func BoolConst(b bool) Const { return ValConst(ConstValueFromBool(b), ty.Types.Bool) }

// UsizeConst returns the usize constant n (rustc Const::from_usize).
func UsizeConst(n uint64) Const { return ValConst(ConstValueFromTargetUsize(n), ty.Types.Usize) }

// ScalarConst returns the constant of type t holding s.
func ScalarConst(s Scalar, t *ty.Ty) Const { return ValConst(ScalarValue(s), t) }

// Type returns the type of the constant (rustc Const::ty). For type-system
// values the value's own type is used.
func (c Const) Type() *ty.Ty {
	if c.Kind == ConstTy && c.TyConst.Kind() == ty.ConstValue {
		return c.TyConst.Ty()
	}
	return c.Ty
}

// IsRequiredConst reports whether evaluating c may fail, so it must be
// listed in required_consts.
func (c Const) IsRequiredConst() bool {
	switch c.Kind {
	case ConstTy:
		return c.TyConst.Kind() != ty.ConstValue
	case ConstVal:
		return false
	}
	return true
}

// TryToScalar returns the scalar if c is already a scalar value.
func (c Const) TryToScalar() (Scalar, bool) {
	switch c.Kind {
	case ConstTy:
		if s, ok := c.TyConst.TryToScalar(); ok {
			return ScalarFromInt(s), true
		}
	case ConstVal:
		return c.Val.TryToScalar()
	}
	return Scalar{}, false
}

// TryToScalarInt returns the integer if c is already an integer value.
func (c Const) TryToScalarInt() (ty.ScalarInt, bool) {
	switch c.Kind {
	case ConstTy:
		return c.TyConst.TryToScalar()
	case ConstVal:
		return c.Val.TryToScalarInt()
	}
	return ty.ScalarInt{}, false
}

// TryToBits returns the bits if c is an integer value of size bytes.
func (c Const) TryToBits(size uint64) (base.Uint128, bool) {
	s, ok := c.TryToScalarInt()
	if !ok || uint64(s.Size()) != size {
		return base.Uint128{}, false
	}
	return s.Data(), true
}

// TryToBool returns the value if c is a bool value.
func (c Const) TryToBool() (bool, bool) {
	s, ok := c.TryToScalarInt()
	if !ok || s.Size() != 1 || s.Data().Hi != 0 || s.Data().Lo > 1 {
		return false, false
	}
	return s.Data().Lo == 1, true
}
