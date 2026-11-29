package typeck

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/traits"
	"cmd/compile/internal/rust/ty"
)

// Patterns: a port of rustc_hir_typeck/src/pat.rs (check_pat_top, the
// match-ergonomics driver check_pat/check_pat_inner, adjust modes and
// peeling). The per-kind checks are in pat_kinds.go. Diagnostics, the
// Rust 2024 migration table and TopInfo (diagnostics only) are dropped;
// type mismatches are internal compiler errors.

// declOrigin says where a pattern of a declaration comes from (rustc
// DeclOrigin): a `let` statement (els is its else block, nil if none)
// or a `let` expression.
type declOrigin struct {
	letExpr bool
	els     *hir.Block
}

// patFeatures are the unstable features of the local crate that change
// pattern typing, looked up once per top-level pattern.
type patFeatures uint8

const (
	featDerefPatterns patFeatures = 1 << iota
	featPinErgonomics
	featRefPatEatOneLayer2024
	featRefPatEatOneLayer2024Structural
)

// mutblCap restricts the mutability of bindings (rustc MutblCap): `ref
// mut` is not allowed behind a shared reference.
type mutblCap uint8

const (
	// mutblCapNot: mutability restricted to immutable.
	mutblCapNot mutblCap = iota
	// mutblCapWeaklyNot: restricted to immutable only because of an `&`
	// pattern, not the scrutinee type.
	mutblCapWeaklyNot
	// mutblCapMut: no restriction.
	mutblCapMut
)

// capToWeaklyNot is rustc MutblCap::cap_to_weakly_not.
func (c mutblCap) capToWeaklyNot() mutblCap {
	if c == mutblCapNot {
		return mutblCapNot
	}
	return mutblCapWeaklyNot
}

// asMutbl is rustc MutblCap::as_mutbl.
func (c mutblCap) asMutbl() hir.Mutability {
	if c == mutblCapMut {
		return hir.Mut
	}
	return hir.Not
}

// pinnednessCap says whether bindings are behind a pinned reference
// (rustc PinnednessCap): unpinned `ref` bindings then need `Unpin`.
type pinnednessCap uint8

const (
	pinnednessCapNot pinnednessCap = iota
	pinnednessCapPinned
)

// patInfo is the state passed down while checking a pattern (rustc
// PatInfo without the diagnostics-only top_info and current_depth).
type patInfo struct {
	bindingMode   hir.ByRef
	maxPinnedness pinnednessCap
	maxRefMutbl   mutblCap
	decl          *declOrigin
	feat          patFeatures
}

// peelKind restricts what types to peel when adjusting the expected type
// (rustc PeelKind).
type peelKind struct {
	// explicitDerefPat: only peel references (explicit `deref!(_)`).
	explicitDerefPat bool
	// untilAdt is the ADT the pattern is a constructor for, which is not
	// peeled even if it is a smart pointer (hasUntilAdt).
	untilAdt    base.DefId
	hasUntilAdt bool
	// patRefLayers is the number of references at the head of the
	// pattern's type, left untouched (1 for string literals).
	patRefLayers int
}

// adjustMode is how the expected type and binding mode are adjusted
// before checking a pattern (rustc AdjustMode): peel or pass.
type adjustMode struct {
	peel bool
	kind peelKind
}

// adjustPass is AdjustMode::Pass.
var adjustPass = adjustMode{}

// peelUntilAdt is AdjustMode::peel_until_adt.
func peelUntilAdt(adt base.DefId, has bool) adjustMode {
	return adjustMode{peel: true, kind: peelKind{untilAdt: adt, hasUntilAdt: has}}
}

// peelAll is AdjustMode::peel_all.
func peelAll() adjustMode { return adjustMode{peel: true} }

// inheritedRefMatchRule is when reference patterns match against
// inherited references (rustc InheritedRefMatchRule, RFC 3627 Rule 4).
type inheritedRefMatchRule uint8

const (
	// eatOuter: consume only the inherited reference if possible.
	eatOuter inheritedRefMatchRule = iota
	// eatInner: consume only a reference of the underlying type if
	// possible.
	eatInner
	// eatBothConsiderInherited: consume both layers; an inherited
	// reference is considered when deciding whether the pattern matches.
	eatBothConsiderInherited
	// eatBoth: consume both layers; only the underlying type is matched
	// (stable Rust).
	eatBoth
)

// resolvedPatKind is the variant of a resolvedPat.
type resolvedPatKind uint8

const (
	resolvedPath resolvedPatKind = iota
	resolvedStruct
	resolvedTupleStruct
)

// resolvedPat is the resolution of a path, struct or tuple-struct pattern,
// needed before peeling to decide match ergonomics (rustc ResolvedPat).
type resolvedPat struct {
	// ty is the type of the pattern.
	ty   *ty.Ty
	kind resolvedPatKind
	// res is the path's resolution (Path, TupleStruct).
	res hir.Res
	// variant is the matched variant (Struct, TupleStruct).
	variant *ty.VariantDef
}

// adjustMode is rustc ResolvedPat::adjust_mode: constants may have
// reference types and are not peeled; constructors peel references but
// not their own ADT.
func (r *resolvedPat) adjustMode() adjustMode {
	if r.kind == resolvedPath && (r.res.IsDef(base.DefConst) || r.res.IsDef(base.DefAssocConst)) {
		return adjustPass
	}
	if r.ty.Kind() == ty.Adt {
		return peelUntilAdt(r.ty.AdtDef().Did, true)
	}
	return peelUntilAdt(base.DefId{}, false)
}

// patFeaturesOf looks up the pattern-relevant features of the crate of
// the body being checked (rustc tcx.features()).
func (fcx *FnCtxt) patFeaturesOf() patFeatures {
	feats := fcx.tcx.CrateFeatures(fcx.bodyDefId.Krate)
	var f patFeatures
	if feats.Enabled("deref_patterns") {
		f |= featDerefPatterns
	}
	if feats.Enabled("pin_ergonomics") {
		f |= featPinErgonomics
	}
	if feats.Enabled("ref_pat_eat_one_layer_2024") {
		f |= featRefPatEatOneLayer2024
	}
	if feats.Enabled("ref_pat_eat_one_layer_2024_structural") {
		f |= featRefPatEatOneLayer2024Structural
	}
	return f
}

// downgradeMutInsideShared is RFC 3627 Rule 3: after matching a shared
// reference, `ref mut` default binding modes become `ref` (rustc
// downgrade_mut_inside_shared).
func (pi *patInfo) downgradeMutInsideShared() bool {
	return pi.feat&featRefPatEatOneLayer2024Structural != 0
}

// refPatMatchesInheritedRef is rustc ref_pat_matches_inherited_ref.
func (pi *patInfo) refPatMatchesInheritedRef(edition base.Edition) inheritedRefMatchRule {
	if edition >= base.Edition2024 {
		switch {
		case pi.feat&featRefPatEatOneLayer2024 != 0:
			return eatOuter
		case pi.feat&featRefPatEatOneLayer2024Structural != 0:
			return eatInner
		}
		return eatBoth
	}
	if pi.feat&(featRefPatEatOneLayer2024|featRefPatEatOneLayer2024Structural) != 0 {
		return eatBothConsiderInherited
	}
	return eatBoth
}

// refPatMatchesMutRef is RFC 3627 Rule 5: `&` patterns match `&mut`
// references (rustc ref_pat_matches_mut_ref).
func (pi *patInfo) refPatMatchesMutRef() bool {
	return pi.feat&(featRefPatEatOneLayer2024|featRefPatEatOneLayer2024Structural) != 0
}

// checkPatTop type-checks a top-level pattern against expected
// (rustc check_pat_top). tySpan is the span of the type annotation
// giving expected (zero if none); originExpr is the scrutinee, if any.
func (fcx *FnCtxt) checkPatTop(pat *hir.Pat, expected *ty.Ty, tySpan base.Span, originExpr *hir.Expr, decl *declOrigin) {
	pi := patInfo{
		bindingMode:   hir.ByRefNo,
		maxPinnedness: pinnednessCapNot,
		maxRefMutbl:   mutblCapMut,
		decl:          decl,
		feat:          fcx.patFeaturesOf(),
	}
	fcx.checkPat(pat, expected, pi)
}

// checkPat type-checks pat against expected with the default binding mode
// of pi, records the pattern's type (before its pattern adjustments) and
// registers DerefMut bounds for implicit overloaded derefs that need them
// (rustc check_pat).
func (fcx *FnCtxt) checkPat(pat *hir.Pat, expected *ty.Ty, pi patInfo) {
	var pathRes *resolvedPat
	switch k := pat.Kind.(type) {
	case *hir.PatExpr:
		if p, ok := k.Kind.(*hir.PatExprPath); ok {
			pathRes = fcx.resolvePatPath(k.HirId, k.Span, p.QPath)
		}
	case *hir.PatStruct:
		pathRes = fcx.resolvePatStruct(pat, k.QPath)
	case *hir.PatTupleStruct:
		pathRes = fcx.resolvePatTupleStruct(pat, k.QPath)
	}
	am := fcx.calcAdjustMode(pat, pathRes, &pi)
	t := fcx.checkPatInner(pat, pathRes, am, expected, pi)
	fcx.writeTy(pat.HirId, t)

	// Implicit overloaded derefs need DerefMut if the pattern binds by
	// `ref mut` underneath them.
	if adjs, ok := fcx.results.PatAdjustments().Get(pat.HirId); ok {
		var derefed []*ty.Ty
		for _, a := range adjs {
			if a.Kind == ty.PatOverloadedDeref {
				derefed = append(derefed, a.Source)
			}
		}
		if len(derefed) > 0 {
			fcx.registerDerefMutBoundsIfNeeded(pat.Span, pat, derefed)
		}
	}
}

// checkPatInner checks pat after its path (if any) was resolved, peeling
// references and smart pointers from expected as the adjust mode allows
// (rustc check_pat_inner).
func (fcx *FnCtxt) checkPatInner(pat *hir.Pat, pathRes *resolvedPat, am adjustMode, expected *ty.Ty, pi patInfo) *ty.Ty {
	if am.peel && pat.DefaultBindingModes {
		expected = fcx.deeplyResolveIgnoringRegionsWithObligations(expected)

		// Peel off a `&` or `&mut` from the scrutinee type.
		if expected.Kind() == ty.Ref && fcx.shouldPeelRef(am.kind, expected) {
			fcx.pushPatAdjustment(pat.HirId, ty.PatAdjustment{Kind: ty.PatBuiltinDeref, Source: expected})
			npi := fcx.adjustPatInfo(hir.NotPinned, hir.Mutability(expected.Mutbl()), pi)
			return fcx.checkPatInner(pat, pathRes, am, expected.Elem(), npi)
		}
		// pin_ergonomics: peel the `&pin` of a pinned reference.
		if pi.feat&featPinErgonomics != 0 && fcx.shouldPeelSmartPointer(am.kind, expected) {
			if pinned := patPinnedTy(expected); pinned != nil && pinned.Kind() == ty.Ref {
				npi := fcx.adjustPatInfo(hir.Pinned, hir.Mutability(pinned.Mutbl()), pi)
				return fcx.checkDerefPattern(pat, pathRes, am, expected, pinned.Elem(), ty.PatPinDeref, npi)
			}
		}
		// deref_patterns: peel a smart pointer (requires DerefPure).
		if pi.feat&featDerefPatterns != 0 && fcx.shouldPeelSmartPointer(am.kind, expected) {
			inner := fcx.derefPatTarget(pat.Span, expected)
			return fcx.checkDerefPattern(pat, pathRes, am, expected, inner, ty.PatOverloadedDeref, pi)
		}
	}

	switch k := pat.Kind.(type) {
	case *hir.PatMissing, *hir.PatWild:
		return expected
	case *hir.PatErr:
		base.Bugf("typeck: erroneous pattern at %v", pat.Span)
		return nil
	case *hir.PatNever:
		// Any type is allowed; match checking ensures it is uninhabited.
		return expected
	case *hir.PatExpr:
		if _, ok := k.Kind.(*hir.PatExprPath); ok {
			t := fcx.checkPatPath(pat.Span, pathRes, expected)
			fcx.writeTy(k.HirId, t)
			return t
		}
		return fcx.checkPatLit(pat.Span, k, &k.Kind.(*hir.PatExprLit).Lit, expected)
	case *hir.PatRange:
		return fcx.checkPatRange(pat.Span, k.Lo, k.Hi, expected)
	case *hir.PatBinding:
		return fcx.checkPatIdent(pat, k, expected, pi)
	case *hir.PatTupleStruct:
		if pathRes.kind != resolvedTupleStruct {
			base.Bugf("typeck: tuple struct pattern at %v resolved to %v", pat.Span, pathRes.res)
		}
		return fcx.checkPatTupleStruct(pat, k, pathRes.ty, pathRes.variant, expected, pi)
	case *hir.PatStruct:
		if pathRes.kind != resolvedStruct {
			base.Bugf("typeck: struct pattern at %v resolved to %v", pat.Span, pathRes.res)
		}
		return fcx.checkPatStruct(pat, k, pathRes.ty, pathRes.variant, expected, pi)
	case *hir.PatGuard:
		fcx.checkPat(k.Sub, expected, pi)
		fcx.checkExprHasType(k.Cond, ty.Types.Bool)
		return expected
	case *hir.PatOr:
		for _, alt := range k.Pats {
			fcx.checkPat(alt, expected, pi)
		}
		return expected
	case *hir.PatTuple:
		return fcx.checkPatTuple(pat.Span, k.Pats, k.DotDot, expected, pi)
	case *hir.PatDeref:
		return fcx.checkPatDeref(pat.Span, k.Sub, expected, pi)
	case *hir.PatRef:
		return fcx.checkPatRef(pat, k, expected, pi)
	case *hir.PatSlice:
		return fcx.checkPatSlice(pat.Span, k.Before, k.Slice, k.After, expected, pi)
	}
	base.Bugf("typeck: unknown pattern kind %T at %v", pat.Kind, pat.Span)
	return nil
}

// pushPatAdjustment appends an implicit deref to the pattern adjustments
// of pattern id.
func (fcx *FnCtxt) pushPatAdjustment(id hir.HirId, a ty.PatAdjustment) {
	tbl := fcx.results.PatAdjustments()
	prev, _ := tbl.Get(id)
	n := make([]ty.PatAdjustment, len(prev)+1)
	copy(n, prev)
	n[len(prev)] = a
	tbl.Insert(id, n)
}

// adjustPatInfo updates the default binding mode after implicitly
// dereferencing a reference of the given pinnedness and mutability (rustc
// adjust_pat_info).
func (fcx *FnCtxt) adjustPatInfo(innerPin hir.Pinnedness, innerMut hir.Mutability, pi patInfo) patInfo {
	var bm hir.ByRef
	if !pi.bindingMode.Yes {
		// By value becomes `ref`, `ref mut`, `ref pin const` or `ref pin mut`.
		bm = hir.ByRef{Yes: true, Pinned: innerPin, Mutability: innerMut}
	} else {
		// `ref` stays `ref` (on `&`) or becomes `ref pin` (on `&pin`);
		// `ref pin` stays `ref pin`.
		pin := pi.bindingMode.Pinned
		if pin == hir.NotPinned {
			pin = innerPin
		}
		// `ref mut` stays `ref mut` on `&mut` and becomes `ref` on `&`;
		// once a `ref`, always a `ref`.
		m := pi.bindingMode.Mutability
		if m == hir.Mut {
			m = innerMut
		}
		bm = hir.ByRef{Yes: true, Pinned: pin, Mutability: m}
	}
	if pi.downgradeMutInsideShared() {
		bm = bm.CapRefMutability(pi.maxRefMutbl.asMutbl())
	}
	switch {
	case bm.Yes && bm.Mutability == hir.Not:
		pi.maxRefMutbl = mutblCapNot
	case bm.Yes && bm.Pinned == hir.Pinned:
		pi.maxPinnedness = pinnednessCapPinned
	}
	pi.bindingMode = bm
	return pi
}

// checkDerefPattern records an implicit smart-pointer (or `&pin`) deref of
// expected and checks pat against the pointee innerTy (rustc
// check_deref_pattern). Peeling smart pointers does not change the
// default binding mode.
func (fcx *FnCtxt) checkDerefPattern(pat *hir.Pat, pathRes *resolvedPat, am adjustMode, expected, innerTy *ty.Ty, kind ty.PatAdjust, pi patInfo) *ty.Ty {
	adjs, _ := fcx.results.PatAdjustments().Get(pat.HirId)
	if len(adjs) > autoderefRecursionLimit {
		base.Bugf("typeck: reached the recursion limit while auto-dereferencing %v at %v", expected, pat.Span)
	}
	fcx.pushPatAdjustment(pat.HirId, ty.PatAdjustment{Kind: kind, Source: expected})
	return fcx.checkPatInner(pat, pathRes, am, innerTy, pi)
}

// calcAdjustMode decides how the expected type and binding mode are
// adjusted for pat; pathRes is the resolution of a pattern with a path
// (rustc calc_adjust_mode). For literals it computes and records the
// literal's type.
func (fcx *FnCtxt) calcAdjustMode(pat *hir.Pat, pathRes *resolvedPat, pi *patInfo) adjustMode {
	switch k := pat.Kind.(type) {
	case *hir.PatTuple, *hir.PatRange, *hir.PatSlice:
		// Product-like patterns always need a non-reference expected type.
		return peelAll()
	case *hir.PatDeref:
		// Explicit deref patterns only peel references.
		return adjustMode{peel: true, kind: peelKind{explicitDerefPat: true}}
	case *hir.PatNever:
		// A never pattern behaves like a literal or unit variant.
		return peelAll()
	case *hir.PatStruct, *hir.PatTupleStruct:
		return pathRes.adjustMode()
	case *hir.PatExpr:
		if _, ok := k.Kind.(*hir.PatExprPath); ok {
			return pathRes.adjustMode()
		}
		// String and byte-string literals have reference types; all other
		// literals do not.
		litTy := fcx.deeplyResolveIgnoringRegions(fcx.checkPatExprUnadjusted(k))
		if pi.feat&featDerefPatterns != 0 {
			peeled := litTy
			layers := 0
			for {
				r := fcx.deeplyResolveIgnoringRegionsWithObligations(peeled)
				if r.Kind() != ty.Ref {
					break
				}
				layers++
				peeled = r.Elem()
			}
			return adjustMode{peel: true, kind: peelKind{patRefLayers: layers}}
		}
		if litTy.IsRef() {
			return adjustPass
		}
		return peelAll()
	case *hir.PatRef, *hir.PatMissing, *hir.PatWild, *hir.PatErr, *hir.PatBinding, *hir.PatOr, *hir.PatGuard:
		// Ref patterns are handled in checkPatRef; bindings, wildcards,
		// or-patterns and guards take the expected type as is.
		return adjustPass
	}
	base.Bugf("typeck: unknown pattern kind %T at %v", pat.Kind, pat.Span)
	return adjustPass
}

// shouldPeelRef decides whether the reference type expected is peeled
// before matching (rustc should_peel_ref): patterns with reference types
// (string literals under deref_patterns) keep as many layers as they have.
func (fcx *FnCtxt) shouldPeelRef(pk peelKind, expected *ty.Ty) bool {
	layers := 0
	if !pk.explicitDerefPat {
		layers = pk.patRefLayers
	}
	if layers == 0 {
		return true
	}
	expectedLayers := 0
	for expected.Kind() == ty.Ref {
		if expected.Mutbl() == ty.Mut {
			// `&mut` can't be at the head of a constant's type.
			return true
		}
		expectedLayers++
		expected = expected.Elem()
	}
	return layers < expectedLayers || fcx.shouldPeelSmartPointer(pk, expected)
}

// shouldPeelSmartPointer decides whether expected is a smart pointer that
// is implicitly dereferenced before matching (rustc
// should_peel_smart_pointer): a known ADT, not the pattern's own ADT, that
// may implement Deref.
func (fcx *FnCtxt) shouldPeelSmartPointer(pk peelKind, expected *ty.Ty) bool {
	if pk.explicitDerefPat || expected.Kind() != ty.Adt {
		return false
	}
	if pk.hasUntilAdt && pk.untilAdt == expected.AdtDef().Did {
		return false
	}
	deref, ok := fcx.tcx.LangItem(middle.LangItemDeref)
	if !ok {
		return false
	}
	return traits.TypeImplementsTrait(fcx.infcx, deref, ty.NewArgsFromTys(expected), fcx.paramEnv).MayApply()
}

// patPinnedTy returns T of `Pin<T>`, nil for other types (rustc pinned_ty).
func patPinnedTy(t *ty.Ty) *ty.Ty {
	if t.Kind() == ty.Adt && t.AdtDef().IsPin() {
		return t.Args().TypeAt(0)
	}
	return nil
}

// maybePinnedRef splits `&T`/`&mut T` and `Pin<&T>`/`Pin<&mut T>` into
// pointee, pinnedness and mutability (rustc maybe_pinned_ref).
func maybePinnedRef(t *ty.Ty) (*ty.Ty, hir.Pinnedness, hir.Mutability, bool) {
	if p := patPinnedTy(t); p != nil && p.Kind() == ty.Ref {
		return p.Elem(), hir.Pinned, hir.Mutability(p.Mutbl()), true
	}
	if t.Kind() == ty.Ref {
		return t.Elem(), hir.NotPinned, hir.Mutability(t.Mutbl()), true
	}
	return nil, hir.NotPinned, hir.Not, false
}

// newRefTy returns `&mutbl t`, wrapped in `Pin` if pinned (rustc
// new_ref_ty; regions are erased).
func (fcx *FnCtxt) newRefTy(span base.Span, pinned hir.Pinnedness, mutbl hir.Mutability, t *ty.Ty) *ty.Ty {
	r := ty.NewRef(t, ty.Mutability(mutbl))
	if pinned == hir.Pinned {
		pin := fcx.tcx.RequireLangItem(middle.LangItemPin, span)
		return ty.NewAdt(fcx.tcx.AdtDef(pin), ty.NewArgsFromTys(r))
	}
	return r
}
