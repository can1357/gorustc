package traits

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/infer"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/ty"
)

// Const evaluation in the type system (rustc traits::evaluate_const,
// try_evaluate_const and const_evaluatable::is_const_evaluatable without
// generic_const_exprs).

type evalConstKind uint8

const (
	evalConstOk evalConstKind = iota
	evalConstHasGenericsOrInfers
	evalConstFailure
)

// evaluateConst evaluates an unevaluated constant to a value; constants
// that still depend on parameters or inference variables are returned
// unchanged, failures become the error constant (rustc evaluate_const).
func evaluateConst(infcx *infer.InferCtxt, c *ty.Const, env ty.ParamEnv) *ty.Const {
	r, k := tryEvaluateConst(infcx, c, env)
	switch k {
	case evalConstOk:
		return r
	case evalConstFailure:
		return ty.ErrorConst
	}
	return c
}

// tryEvaluateConst is rustc try_evaluate_const: repeat counts are evaluated
// with their identity arguments in their own post-analysis env,
// generic_const_exprs constants without parameters in the caller's env
// normalized for post-analysis and with parameters like repeat counts
// (abstract consts are not built), and all other constants only when
// their arguments are monomorphic, in the fully monomorphized env.
func tryEvaluateConst(infcx *infer.InferCtxt, c *ty.Const, env ty.ParamEnv) (*ty.Const, evalConstKind) {
	tcx := infcx.Tcx()
	c = resolve(infcx, c)
	switch c.Kind() {
	case ty.ConstValue:
		return c, evalConstOk
	case ty.ConstError:
		return c, evalConstFailure
	case ty.ConstParam, ty.ConstInfer:
		return c, evalConstHasGenericsOrInfers
	}
	uv := c.Unevaluated()
	anonKind := middle.AnonConstMCG
	if tcx.DefKind(uv.Def) == base.DefAnonConst {
		anonKind = tcx.AnonConstKindOf(uv.Def)
	}
	var typingEnv ty.TypingEnv
	switch anonKind {
	case middle.AnonConstGCE:
		if uv.Args.Flags()&(ty.HasParam|ty.HasInfer) != 0 {
			// rustc expands the abstract const (thir_abstract_const) and
			// reports HasGenericsOrInfers if it still mentions parameters
			// or inference variables; without an abstract const it
			// evaluates the body with its identity arguments in its own
			// post-analysis env. Abstract consts are not built here, so
			// the latter always applies: a body that depends on its
			// generics is TooGeneric (= HasGenericsOrInfers), one that
			// does not evaluates to its value. The only divergence is an
			// expression that mentions a parameter without depending on
			// it (`{ N - N }`), which evaluates here and stays generic in
			// rustc.
			uv = ty.UnevaluatedConst{Def: uv.Def, Args: ty.IdentityArgs(tcx, uv.Def)}
			typingEnv = tcx.TypingEnvPostAnalysis(uv.Def)
		} else {
			typingEnv = tcx.WithPostAnalysisNormalized(ty.TypingEnv{Mode: infcx.TypingMode(), ParamEnv: env})
		}
	case middle.AnonConstRepeatExprCount:
		// Repeat counts see the generics of their parent but may not use
		// them (backwards compatibility hack #76200): evaluate them with
		// their identity arguments in their own post-analysis env,
		// discarding the arguments at the use site.
		uv = ty.UnevaluatedConst{Def: uv.Def, Args: ty.IdentityArgs(tcx, uv.Def)}
		typingEnv = tcx.TypingEnvPostAnalysis(uv.Def)
	default:
		if uv.Args.Flags()&(ty.HasParam|ty.HasInfer) != 0 {
			return c, evalConstHasGenericsOrInfers
		}
		typingEnv = ty.FullyMonomorphized
	}
	span := tcx.DefSpan(uv.Def)
	vt, badTy, err := tcx.ConstEvalResolveForTypeck(typingEnv, uv, span)
	switch {
	case err != nil && err.Kind == mir.TooGeneric:
		return c, evalConstHasGenericsOrInfers
	case err != nil:
		return c, evalConstFailure
	case badTy != nil:
		return c, evalConstFailure
	}
	t := ty.Instantiate(tcx.TypeOf(uv.Def), uv.Args)
	return ty.NewValueConst(t, vt), evalConstOk
}

type constEvaluatable uint8

const (
	constEvaluatableOk constEvaluatable = iota
	constEvaluatableMentionsInfer
	constEvaluatableMentionsParam
	constEvaluatableError
)

// isConstEvaluatable is rustc is_const_evaluatable without
// generic_const_exprs.
func isConstEvaluatable(infcx *infer.InferCtxt, c *ty.Const, env ty.ParamEnv) constEvaluatable {
	switch c.Kind() {
	case ty.ConstParam, ty.ConstValue, ty.ConstError:
		return constEvaluatableOk
	case ty.ConstInfer:
		return constEvaluatableMentionsInfer
	}
	_, k := tryEvaluateConst(infcx, c, env)
	switch k {
	case evalConstOk:
		return constEvaluatableOk
	case evalConstHasGenericsOrInfers:
		switch {
		case c.Flags()&ty.HasInfer != 0:
			return constEvaluatableMentionsInfer
		case c.HasParam():
			return constEvaluatableMentionsParam
		}
	}
	return constEvaluatableError
}

type constTyKind uint8

const (
	constTyKnown constTyKind = iota
	constTyInfer
	constTyIgnore
)

// constArgType returns the type of a const argument for ConstArgHasType
// (rustc's match in evaluate_predicate_recursively / process_obligation).
func constArgType(infcx *infer.InferCtxt, c *ty.Const, env ty.ParamEnv) (*ty.Ty, constTyKind) {
	c = infcx.ShallowResolveConst(c)
	switch c.Kind() {
	case ty.ConstInfer:
		return nil, constTyInfer
	case ty.ConstError:
		return nil, constTyIgnore
	case ty.ConstValue:
		return c.Ty(), constTyKnown
	case ty.ConstUnevaluated:
		uv := c.Unevaluated()
		return ty.Instantiate(infcx.Tcx().TypeOf(uv.Def), uv.Args), constTyKnown
	case ty.ConstParam:
		return findConstTyFromEnv(c.ParamConst(), env), constTyKnown
	}
	base.Bugf("traits: unexpected const %v", c)
	return nil, 0
}

// findConstTyFromEnv finds the type of a const parameter from the
// ConstArgHasType clause of the param env (rustc
// ParamConst::find_const_ty_from_env).
func findConstTyFromEnv(p ty.ParamConst, env ty.ParamEnv) *ty.Ty {
	var found *ty.Ty
	for _, c := range env.CallerBounds.Slice() {
		if c.Kind() != ty.PredConstArgHasType {
			continue
		}
		ct, t := c.ConstArgHasType()
		if ct.Kind() == ty.ConstParam && ct.ParamConst() == p {
			if found != nil && found != t {
				base.Bugf("traits: const parameter %s has two types in the param env", p.Name)
			}
			found = t
		}
	}
	if found == nil {
		base.Bugf("traits: const parameter %s has no ConstArgHasType clause in the param env", p.Name)
	}
	return found
}
