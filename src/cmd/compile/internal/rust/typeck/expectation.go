package typeck

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/ty"
)

// ExpectationKind is the variant of an [Expectation].
type ExpectationKind uint8

const (
	// NoExpectation: we know nothing about the type to be inferred.
	NoExpectation ExpectationKind = iota
	// ExpectHasType: this expression should have the type Ty.
	ExpectHasType
	// ExpectCastableToType: this expression will be cast to Ty.
	ExpectCastableToType
	// ExpectRvalueLikeUnsized: this rvalue expression will be wrapped in
	// `&` or `Box` and coerced to `&Ty` or `Box<Ty>`, respectively; Ty is
	// `[T]` or `Trait`.
	ExpectRvalueLikeUnsized
)

// Expectation is a hint about the type of an expression, propagated
// downward (rustc Expectation).
type Expectation struct {
	Kind ExpectationKind
	Ty   *ty.Ty
	// rc is the region class of the expected type's references (see
	// regionClass); only meaningful for ExpectHasType.
	rc regionClass
}

var noExpectation = Expectation{}

func expectHasType(t *ty.Ty) Expectation { return Expectation{Kind: ExpectHasType, Ty: t} }

// expectHasTypeRC is expectHasType with the region class of t's references.
func expectHasTypeRC(t *ty.Ty, rc regionClass) Expectation {
	return Expectation{Kind: ExpectHasType, Ty: t, rc: rc}
}

// coercionRegionClass is the region class of the coercion target an
// expression checked with e uses: e's class for a hard expectation.
func (e Expectation) coercionRegionClass() regionClass {
	if e.Kind == ExpectHasType {
		return e.rc
	}
	return regionFresh
}

func expectCastableToType(t *ty.Ty) Expectation {
	return Expectation{Kind: ExpectCastableToType, Ty: t}
}

// tryStructurallyResolveAndAdjustForBranches gives the expectation for
// the branches of an if/match: a known type is kept, everything else is
// dropped.
func (e Expectation) tryStructurallyResolveAndAdjustForBranches(fcx *FnCtxt) Expectation {
	switch e.Kind {
	case ExpectHasType:
		t := fcx.deeplyResolveIgnoringRegionsWithObligations(e.Ty)
		if !t.IsTyVar() {
			return expectHasTypeRC(t, e.rc)
		}
		return noExpectation
	case ExpectRvalueLikeUnsized:
		return e
	}
	return noExpectation
}

// rvalueHint is the expectation for the operand of `&`/`Box::new` whose
// result is expected to point to t: unsized tails give
// ExpectRvalueLikeUnsized.
func rvalueHint(fcx *FnCtxt, t *ty.Ty) Expectation {
	switch fcx.tcx.StructTailRaw(t, func(t *ty.Ty) *ty.Ty { return t }, func() {}).Kind() {
	case ty.Slice, ty.Str, ty.Dynamic:
		return Expectation{Kind: ExpectRvalueLikeUnsized, Ty: t}
	}
	return expectHasType(t)
}

func (e Expectation) resolve(fcx *FnCtxt) Expectation {
	if e.Kind == NoExpectation {
		return e
	}
	return Expectation{Kind: e.Kind, Ty: fcx.deeplyResolveIgnoringRegions(e.Ty), rc: e.rc}
}

// toOption returns the expected type of any kind, resolved.
func (e Expectation) toOption(fcx *FnCtxt) *ty.Ty {
	return e.resolve(fcx).Ty
}

// onlyHasType returns the type of an ExpectHasType, resolved.
func (e Expectation) onlyHasType(fcx *FnCtxt) *ty.Ty {
	if e.Kind == ExpectHasType {
		return fcx.deeplyResolveIgnoringRegions(e.Ty)
	}
	return nil
}

// coercionTargetType returns onlyHasType or a fresh variable.
func (e Expectation) coercionTargetType(fcx *FnCtxt, span base.Span) *ty.Ty {
	if t := e.onlyHasType(fcx); t != nil {
		return t
	}
	return fcx.infcx.NextTyVar(span)
}

// DivergesKind is the variant of [Diverges].
type DivergesKind uint8

const (
	// DivergesMaybe: potentially unknown, some cases converge, others
	// require a CFG to determine.
	DivergesMaybe DivergesKind = iota
	// DivergesAlways: definitely known to diverge (Span is the
	// diverging expression).
	DivergesAlways
	// DivergesWarnedAlways: same as Always but with a reachability
	// warning already emitted (never set here: there are no warnings,
	// kept for the lattice).
	DivergesWarnedAlways
)

// Diverges tracks whether the code checked so far diverges (rustc
// Diverges). The order Maybe < Always < WarnedAlways is the lattice.
type Diverges struct {
	Kind DivergesKind
	Span base.Span
}

func divergesAlways(sp base.Span) Diverges { return Diverges{DivergesAlways, sp} }

// isAlways reports Always or WarnedAlways.
func (d Diverges) isAlways() bool { return d.Kind != DivergesMaybe }

// and is rustc's `&`: the minimum, keeping the left operand on ties.
func (d Diverges) and(o Diverges) Diverges {
	switch {
	case d.Kind == DivergesMaybe:
		return d
	case o.Kind == DivergesMaybe:
		return o
	case d.Kind == DivergesAlways && o.Kind == DivergesAlways:
		return d
	case d.Kind == DivergesWarnedAlways:
		return o
	}
	return d
}

// or is rustc's `|`: the maximum, keeping the left operand on ties.
func (d Diverges) or(o Diverges) Diverges {
	switch {
	case d.Kind == DivergesWarnedAlways:
		return d
	case o.Kind == DivergesWarnedAlways:
		return o
	case d.Kind == DivergesAlways && o.Kind == DivergesAlways:
		return d
	case d.Kind == DivergesMaybe:
		return o
	}
	return d
}
