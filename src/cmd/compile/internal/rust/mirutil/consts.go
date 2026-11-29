package mirutil

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/ty"
)

// ConstEval evaluates a MIR constant (rustc mir::Const::eval).
func ConstEval(tcx *middle.Ctxt, c mir.Const, env ty.TypingEnv, span base.Span) (mir.ConstValue, *mir.ErrorHandled) {
	switch c.Kind {
	case mir.ConstTy:
		k := c.TyConst
		switch {
		case k.Kind() == ty.ConstError:
			return mir.ConstValue{}, &mir.ErrorHandled{Kind: mir.Reported, Span: span, Msg: "constant has errors"}
		case k.HasParam():
			return mir.ConstValue{}, &mir.ErrorHandled{Kind: mir.TooGeneric, Span: span}
		case k.Kind() == ty.ConstValue:
			return tcx.ValTreeToConstVal(k), nil
		}
		return mir.ConstValue{}, &mir.ErrorHandled{Kind: mir.Reported, Span: span, Msg: "unevaluated ty::Const in MIR body"}
	case mir.ConstUnevaluated:
		return tcx.ConstEvalResolve(env, c.Uneval, span)
	}
	return c.Val, nil
}

// TryEvalScalar evaluates c to a scalar; type-system constants are not
// evaluated (normalization does that) (rustc try_eval_scalar).
func TryEvalScalar(tcx *middle.Ctxt, c mir.Const, env ty.TypingEnv) (mir.Scalar, bool) {
	if c.Kind == mir.ConstTy {
		return c.TryToScalar()
	}
	v, err := ConstEval(tcx, c, env, base.Span{})
	if err != nil {
		return mir.Scalar{}, false
	}
	return v.TryToScalar()
}

// TryEvalScalarInt evaluates c to an integer scalar.
func TryEvalScalarInt(tcx *middle.Ctxt, c mir.Const, env ty.TypingEnv) (ty.ScalarInt, bool) {
	s, ok := TryEvalScalar(tcx, c, env)
	if !ok {
		return ty.ScalarInt{}, false
	}
	return s.TryToScalarInt()
}

// TypeSize returns the size in bytes of t in env.
func TypeSize(tcx *middle.Ctxt, env ty.TypingEnv, t *ty.Ty) (uint64, bool) {
	l, err := tcx.LayoutOf(env, t)
	if err != nil {
		return 0, false
	}
	return l.Size.Bytes(), true
}

// TryEvalBits evaluates c to the bits of its integer value (rustc
// try_eval_bits).
func TryEvalBits(tcx *middle.Ctxt, c mir.Const, env ty.TypingEnv) (base.Uint128, bool) {
	s, ok := TryEvalScalarInt(tcx, c, env)
	if !ok {
		return base.Uint128{}, false
	}
	size, ok := TypeSize(tcx, env, c.Type())
	if !ok {
		return base.Uint128{}, false
	}
	if uint64(s.Size()) != size {
		base.Bugf("mirutil: scalar of %d bytes for type %v of %d bytes", s.Size(), c.Type(), size)
	}
	return s.Data(), true
}

// EvalBits is TryEvalBits for constants that must evaluate (rustc
// eval_bits).
func EvalBits(tcx *middle.Ctxt, c mir.Const, env ty.TypingEnv) base.Uint128 {
	b, ok := TryEvalBits(tcx, c, env)
	if !ok {
		base.Bugf("mirutil: expected bits of %v", c.Type())
	}
	return b
}

// TryEvalTargetUsize evaluates c to a usize.
func TryEvalTargetUsize(tcx *middle.Ctxt, c mir.Const, env ty.TypingEnv) (uint64, bool) {
	s, ok := TryEvalScalarInt(tcx, c, env)
	if !ok || s.Size() != mir.PointerSize {
		return 0, false
	}
	return s.Data().Lo, true
}

// TryEvalBool evaluates c to a bool.
func TryEvalBool(tcx *middle.Ctxt, c mir.Const, env ty.TypingEnv) (bool, bool) {
	s, ok := TryEvalScalarInt(tcx, c, env)
	if !ok || s.Size() != 1 || s.Data().Hi != 0 || s.Data().Lo > 1 {
		return false, false
	}
	return s.Data().Lo == 1, true
}

// ConstFromBits returns the constant of type t with the given bits (rustc
// Const::from_bits).
func ConstFromBits(tcx *middle.Ctxt, bits base.Uint128, env ty.TypingEnv, t *ty.Ty) mir.Const {
	size, ok := TypeSize(tcx, env, t)
	if !ok {
		base.Bugf("mirutil: could not compute layout for %v", t)
	}
	return mir.ScalarConst(mir.ScalarFromUint(bits, uint8(size)), t)
}

// FunctionHandle returns the zero-sized constant naming fn def with args
// (rustc Operand::function_handle).
func FunctionHandle(tcx *middle.Ctxt, def base.DefId, args ty.GenericArgs, span base.Span) mir.Operand {
	return mir.ZeroSizedConstant(tcx.TypeOfInstantiated(def, args), span)
}

// UnevaluatedConstant returns the operand for the const item def applied
// to args (rustc Operand::unevaluated_constant).
func UnevaluatedConstant(tcx *middle.Ctxt, def base.DefId, args ty.GenericArgs, span base.Span) mir.Operand {
	c := mir.UnevaluatedOf(mir.UnevaluatedConst{Def: def, Args: args}, tcx.TypeOfInstantiated(def, args))
	return mir.ConstantOf(&mir.ConstOperand{Span: span, Const: c})
}

// CheckStaticPtr returns the static a constant points to, if it is a
// pointer into a static (rustc ConstOperand::check_static_ptr).
func CheckStaticPtr(tcx *middle.Ctxt, c *mir.ConstOperand) (base.DefId, bool) {
	s, ok := c.Const.TryToScalar()
	if !ok || !s.IsPtr {
		return base.NoDef, false
	}
	a := tcx.GlobalAlloc(s.Ptr.Prov.AllocId())
	if a.Kind != mir.GlobalStatic {
		return base.NoDef, false
	}
	if tcx.IsThreadLocalStatic(a.Def) {
		base.Bugf("mirutil: constant pointer to a thread local static")
	}
	return a.Def, true
}
