package tyutil

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/ty"
)

// Inhabitedness providers (rustc_middle/src/ty/inhabitedness/mod.rs).

func init() {
	providers = append(providers, func() {
		middle.InhabitedPredicateForDefQuery.Provide(inhabitedPredicateForDef)
		middle.InhabitedPredicateTypeQuery.Provide(inhabitedPredicateType)
		middle.IsOpsemInhabitedAdtCachedQuery.Provide(isOpsemInhabitedAdtCached)
	})
}

// inhabitedPredicateForDef returns the predicate of an enum (some variant
// inhabited), a struct or a variant (all fields inhabited, private struct
// fields only from outside their module), generic over the ADT's
// parameters (rustc inhabited_predicate_for_def).
func inhabitedPredicateForDef(tcx *middle.Ctxt, def base.DefId) *middle.InhabitedPredicate {
	switch k := tcx.DefKind(def); k {
	case base.DefEnum:
		a := tcx.AdtDef(def)
		ps := make([]*middle.InhabitedPredicate, len(a.Variants))
		for i := range a.Variants {
			v := &a.Variants[i]
			if len(v.Fields) == 0 {
				ps[i] = middle.InhabitedTrue
			} else {
				ps[i] = tcx.InhabitedPredicateForDef(v.Def)
			}
		}
		return middle.InhabitedAny(tcx, ps)
	case base.DefStruct:
		a := tcx.AdtDef(def)
		return variantInhabitedPredicate(tcx, a, a.NonEnumVariant())
	case base.DefVariant:
		a := tcx.AdtDef(tcx.Parent(def))
		return variantInhabitedPredicate(tcx, a, a.VariantWithId(def))
	default:
		base.Bugf("tyutil: inhabited_predicate_for_def of %v %s", k, tcx.DefPathStr(def))
	}
	return nil
}

func variantInhabitedPredicate(tcx *middle.Ctxt, a *ty.AdtDef, v *ty.VariantDef) *middle.InhabitedPredicate {
	ps := make([]*middle.InhabitedPredicate, len(v.Fields))
	for i := range v.Fields {
		f := &v.Fields[i]
		p := tcx.InhabitedPredicate(tcx.TypeOf(f.Did))
		if !a.IsEnum() && !f.Vis.Public {
			p = (&middle.InhabitedPredicate{Kind: middle.InhabNotInModule, Module: f.Vis.Module}).Or(tcx, p)
		}
		ps[i] = p
	}
	return middle.InhabitedAll(tcx, ps)
}

// inhabitedPredicateType returns the predicate of an ADT, tuple or array
// type (rustc inhabited_predicate_type).
func inhabitedPredicateType(tcx *middle.Ctxt, t *ty.Ty) *middle.InhabitedPredicate {
	switch t.Kind() {
	case ty.Adt:
		return tcx.InhabitedPredicateForDef(t.DefId()).Instantiate(tcx, t.Args())
	case ty.Tuple:
		fs := t.TupleFields().Slice()
		ps := make([]*middle.InhabitedPredicate, len(fs))
		for i, f := range fs {
			ps[i] = tcx.InhabitedPredicate(f)
		}
		return middle.InhabitedAll(tcx, ps)
	case ty.Array:
		n, ok := t.ArrayLen().TryToTargetUsize()
		switch {
		case ok && n == 0:
			return middle.InhabitedTrue
		case ok:
			return tcx.InhabitedPredicate(t.Elem())
		}
		return tcx.InhabitedPredicate(t.Elem()).Or(tcx, &middle.InhabitedPredicate{Kind: middle.InhabConstIsZero, Const: t.ArrayLen()})
	}
	base.Bugf("tyutil: inhabited_predicate_type of %v", t)
	return nil
}

func isOpsemInhabitedAdtCached(tcx *middle.Ctxt, key middle.TyInput) bool {
	c := &middle.OpsemInhabitedCtx{Tcx: tcx, Env: key.Env, Seen: map[base.DefId]bool{}}
	return c.IsInhabitedAdtTy(key.Ty)
}
