package dataflow

import (
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/ty"
)

// IterFields calls f on every direct field of t (rustc
// value_analysis::iter_fields): the elements of a tuple, the fields of
// every variant of a struct or enum (hasVariant is set for enum
// variants), and the upvars of closures and coroutines. Unions and other
// types have no fields. Field types are normalized in env when possible.
func IterFields(tcx *middle.Ctxt, env ty.TypingEnv, t *ty.Ty, f func(variant mir.VariantIdx, hasVariant bool, field mir.FieldIdx, fieldTy *ty.Ty)) {
	switch t.Kind() {
	case ty.Tuple:
		for i, ft := range t.TupleFields().Slice() {
			f(0, false, mir.FieldIdx(i), ft)
		}
	case ty.Adt:
		def := t.AdtDef()
		if def.IsUnion() {
			return
		}
		isStruct := def.IsStruct()
		args := t.Args()
		for vi := range def.Variants {
			for fi, fd := range def.Variants[vi].Fields {
				ft := tcx.TypeOfInstantiated(fd.Did, args)
				if n, ok := tcx.TryNormalizeErasingRegions(env, ft); ok {
					ft = n
				}
				f(mir.VariantIdx(vi), !isStruct, mir.FieldIdx(fi), ft)
			}
		}
	case ty.Closure:
		IterFields(tcx, env, t.Args().AsClosure().TupledUpvarsTy(), f)
	case ty.Coroutine:
		IterFields(tcx, env, t.Args().AsCoroutine().TupledUpvarsTy(), f)
	case ty.CoroutineClosure:
		IterFields(tcx, env, t.Args().AsCoroutineClosure().TupledUpvarsTy(), f)
	}
}

// ExcludedLocals returns the locals whose address may be observed through
// a direct (non-deref) place: a pointer to such a place could reach other
// places with the same local, so value tracking and scalar replacement
// must leave the whole local alone (rustc value_analysis::excluded_locals).
func ExcludedLocals(body *mir.Body) *GrowableBitSet[mir.Local] {
	c := &excludedLocalsCollector{result: NewGrowableBitSet[mir.Local](len(body.LocalDecls))}
	mir.WalkBody(c, body)
	return c.result
}

type excludedLocalsCollector struct {
	mir.VisitorBase
	result *GrowableBitSet[mir.Local]
}

func (c *excludedLocalsCollector) VisitPlace(place *mir.Place, ctx mir.PlaceContext, _ mir.Location) {
	if ctx.MayObserveAddress() && !place.IsIndirect() {
		c.result.Insert(place.Local)
	}
}
