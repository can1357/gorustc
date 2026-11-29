package tyutil

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/ty"
)

// Sizedness of ADTs and impl self types (rustc_ty_utils/src/ty.rs).

func init() {
	providers = append(providers, func() {
		middle.AdtSizednessConstraintQuery.Provide(adtSizednessConstraint)
		middle.UnsizingParamsForAdtQuery.Provide(unsizingParamsForAdt)
		middle.ImplSelfIsGuaranteedUnsizedQuery.Provide(implSelfIsGuaranteedUnsized)
	})
}

// sizednessConstraintForTy returns nil if t implements the sizedness
// trait kind unconditionally, else the type that must implement it for t
// to (rustc sizedness_constraint_for_ty).
func sizednessConstraintForTy(tcx *middle.Ctxt, kind middle.SizedTraitKind, t *ty.Ty) *ty.Ty {
	switch t.Kind() {
	case ty.Bool, ty.Char, ty.Int, ty.Uint, ty.Float, ty.RawPtr, ty.Ref, ty.FnDef, ty.FnPtr, ty.Array,
		ty.Closure, ty.CoroutineClosure, ty.Coroutine, ty.CoroutineWitness, ty.Never:
		return nil
	case ty.Str, ty.Slice, ty.Dynamic:
		if kind == middle.SizedTrait {
			return t
		}
		return nil
	case ty.Param, ty.Alias, ty.Error, ty.Foreign:
		return t
	case ty.Pat:
		return sizednessConstraintForTy(tcx, kind, t.Elem())
	case ty.Tuple:
		f := t.TupleFields()
		if f.Len() == 0 {
			return nil
		}
		return sizednessConstraintForTy(tcx, kind, f.At(f.Len()-1))
	case ty.Adt:
		c := tcx.AdtSizednessConstraint(t.DefId(), kind)
		if c == nil {
			return nil
		}
		return sizednessConstraintForTy(tcx, kind, ty.Instantiate(c, t.Args()))
	}
	base.Bugf("tyutil: unexpected type %v in sizedness_constraint_for_ty", t)
	return nil
}

// adtSizednessConstraint returns the type, in terms of the struct's
// generics, that must be Sized/MetaSized for the struct to be (rustc
// adt_sizedness_constraint). Enums and unions are always sized: they get
// nil, as rustc's AdtDef::sizedness_constraint wrapper returns for them.
func adtSizednessConstraint(tcx *middle.Ctxt, key middle.SizednessKey) *ty.Ty {
	a := tcx.AdtDef(key.Adt)
	if !a.IsStruct() {
		return nil
	}
	fs := a.NonEnumVariant().Fields
	if len(fs) == 0 {
		return nil
	}
	c := sizednessConstraintForTy(tcx, key.Kind, tcx.TypeOf(fs[len(fs)-1].Did))
	if c == nil {
		return nil
	}
	// A `c: Sized` where clause on the struct already guarantees it.
	item := middle.LangItemSized
	if key.Kind == middle.MetaSizedTrait {
		item = middle.LangItemMetaSized
	}
	trait := tcx.RequireLangItem(item, base.Span{})
	for _, sp := range tcx.PredicatesOf(key.Adt).Predicates {
		if tp, ok := sp.Pred.AsTrait(); ok && tp.Def() == trait && tp.SelfTy() == c {
			return nil
		}
	}
	return c
}

// unsizingParamsForAdt returns, per generic parameter of struct def,
// whether it is mentioned by the last field and by no other field (rustc
// unsizing_params_for_adt).
func unsizingParamsForAdt(tcx *middle.Ctxt, def base.DefId) []bool {
	a := tcx.AdtDef(def)
	out := make([]bool, tcx.GenericsOf(def).Count())
	fs := a.NonEnumVariant().Fields
	if len(fs) == 0 {
		return out
	}
	mark := func(field base.DefId, v bool) {
		for arg := range tcx.TypeOf(field).Walk() {
			if t := arg.Ty(); t != nil && t.Kind() == ty.Param {
				out[t.ParamTy().Index] = v
			} else if c := arg.Const(); c != nil && c.Kind() == ty.ConstParam {
				out[c.ParamConst().Index] = v
			}
		}
	}
	mark(fs[len(fs)-1].Did, true)
	for _, f := range fs[:len(fs)-1] {
		mark(f.Did, false)
	}
	return out
}

// implSelfIsGuaranteedUnsized reports whether the self type of trait impl
// impl has a str, slice or trait object tail (rustc
// impl_self_is_guaranteed_unsized).
func implSelfIsGuaranteedUnsized(tcx *middle.Ctxt, impl base.DefId) bool {
	env := tcx.TypingEnvNonBodyAnalysis(impl)
	norm := func(t *ty.Ty) *ty.Ty {
		// Ambiguity is ignored, as in rustc.
		if n, ok := tcx.TryNormalizeErasingRegions(env, t); ok {
			return n
		}
		return t
	}
	tail := tcx.StructTailRaw(norm(tcx.TypeOf(impl)), norm, nil)
	switch tail.Kind() {
	case ty.Dynamic, ty.Slice, ty.Str:
		return true
	}
	return false
}
