package mirbuild

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/thir"
	"cmd/compile/internal/rust/ty"
)

// Port of rustc_mir_build/src/builder/matches/match_pair.rs: lowering THIR
// patterns into flat lists of refutable match pairs.

// prefixSliceSuffix pairs each subpattern of an array or slice pattern with
// its projected place. arrayLen is the array length (isArray) or ignored
// for slice patterns.
func prefixSliceSuffix(place placeBuilder, arrayLen uint64, isArray bool, prefix []thir.Pat, slice *thir.Pat, suffix []thir.Pat) ([]placeBuilder, []*thir.Pat) {
	prefixLen := uint64(len(prefix))
	suffixLen := uint64(len(suffix))
	n := len(prefix) + len(suffix)
	if slice != nil {
		n++
	}
	places := make([]placeBuilder, 0, n)
	pats := make([]*thir.Pat, 0, n)

	minLength := prefixLen + suffixLen
	if isArray {
		minLength = arrayLen
	}
	for i := range prefix {
		places = append(places, place.cloneProject(mir.ConstantIndexElem(uint64(i), minLength, false)))
		pats = append(pats, &prefix[i])
	}
	if slice != nil {
		to := suffixLen
		if isArray {
			to = minLength - suffixLen
		}
		places = append(places, place.cloneProject(mir.SubsliceElem(prefixLen, to, !isArray)))
		pats = append(pats, slice)
	}
	for i := len(suffix) - 1; i >= 0; i-- {
		offsetFromEnd := uint64(len(suffix) - i)
		offset := offsetFromEnd
		if isArray {
			offset = minLength - offsetFromEnd
		}
		places = append(places, place.cloneProject(mir.ConstantIndexElem(offset, minLength, !isArray)))
		pats = append(pats, &suffix[i])
	}
	return places, pats
}

// newFlatPat lowers pattern matched against place into a flatPat (rustc
// FlatPat::new).
func (b *Builder) newFlatPat(place placeBuilder, pattern *thir.Pat) flatPat {
	return flatPatFromInterPat(b.lowerThirPat(place, pattern))
}

// flatPatFromInterPat squashes an interPat into a flatPat.
func flatPatFromInterPat(ip interPat) flatPat {
	var fp flatPat
	fp.extraData = patternExtraData{span: ip.patternSpan, isNever: ip.isNever}
	squashInterPat(ip, &fp.matchPairs, &fp.extraData)
	return fp
}

// squashInterPat squashes ip into a forest of refutable match pairs
// appended to matchPairs, accumulating bindings in extraData.
func squashInterPat(ip interPat, matchPairs *[]matchPairTree, extraData *patternExtraData) {
	switch ip.kind {
	case interOr:
		orSubpats := make([]flatPat, len(ip.subpats))
		for i := range ip.subpats {
			orSubpats[i] = flatPatFromInterPat(ip.subpats[i])
		}
		if len(orSubpats[0].extraData.bindings) != 0 {
			extraData.bindings = append(extraData.bindings, subpatternBindings{fromOrPattern: true})
		}
		*matchPairs = append(*matchPairs, matchPairTree{isOr: true, orSubpats: orSubpats, patternSpan: ip.patternSpan})
	case interRefutable:
		var subpairs []matchPairTree
		for i := range ip.subpats {
			squashInterPat(ip.subpats[i], &subpairs, extraData)
		}
		*matchPairs = append(*matchPairs, matchPairTree{place: ip.place, testableCase: ip.testableCase, subpairs: subpairs, patternSpan: ip.patternSpan})
	case interIrrefutable:
		for i := range ip.subpats {
			squashInterPat(ip.subpats[i], matchPairs, extraData)
		}
		if ip.hasBinding {
			extraData.bindings = append(extraData.bindings, subpatternBindings{one: ip.binding})
		}
	}
}

type interPatKind uint8

const (
	interOr interPatKind = iota
	interRefutable
	interIrrefutable
)

// interPat is a partly lowered THIR pattern (rustc InterPat). For interOr,
// subpats are the alternatives.
type interPat struct {
	kind         interPatKind
	place        mir.Place    // interRefutable
	testableCase testableCase // interRefutable
	subpats      []interPat
	binding      binding // interIrrefutable, if hasBinding
	hasBinding   bool
	patternSpan  base.Span
	isNever      bool
}

// lowerThirPat is rustc InterPat::lower_thir_pat.
func (b *Builder) lowerThirPat(pb placeBuilder, pattern *thir.Pat) interPat {
	if resolved, ok := pb.resolveUpvar(b); ok {
		pb = resolved
	}

	// The old trait solver is used: add an OpaqueCast projection if the
	// place is an opaque type and the pattern's type is not.
	mayNeedCast := true
	if !pb.base.upvar {
		t := b.placeTy(mir.Place{Local: pb.base.local, Projection: pb.projection})
		mayNeedCast = t != pattern.Ty && t.HasOpaque()
	}
	if mayNeedCast {
		pb = pb.project(mir.OpaqueCastElem(pattern.Ty))
	}

	place, havePlace := pb.tryToPlace(b)
	unwrapPlace := func() mir.Place {
		if !havePlace {
			base.Bugf("mirbuild: refutable patterns must have captured a place")
		}
		return place
	}

	ip := interPat{kind: interIrrefutable, patternSpan: pattern.Span}
	switch k := pattern.Kind.(type) {
	case *thir.PatMissing, *thir.PatWild, *thir.PatError, *thir.PatGuard:
		// PatGuard: guard patterns are not lowered yet (rustc FIXME).

	case *thir.PatOr:
		ip.kind = interOr
		ip.subpats = make([]interPat, len(k.Pats))
		for i := range k.Pats {
			ip.subpats[i] = b.lowerThirPat(pb, &k.Pats[i])
		}

	case *thir.PatRange:
		if full, ok := k.IsFullRange(); !(ok && full) {
			ip.kind = interRefutable
			ip.place = unwrapPlace()
			ip.testableCase = testableCase{kind: caseRange, rng: k}
		}

	case *thir.PatConstant:
		t := pattern.Ty
		var ck patConstKind
		switch {
		case t.IsBool():
			ck = constBool
		case t.IsIntegral() || t.IsChar():
			ck = constIntOrChar
		case t.IsFloatingPoint():
			ck = constFloat
		case t.IsStr():
			ck = constString
		default:
			ck = constOther
		}
		ip.kind = interRefutable
		ip.place = unwrapPlace()
		ip.testableCase = testableCase{kind: caseConstant, value: k.Value, constKind: ck}

	case *thir.PatBinding:
		if k.Subpattern != nil {
			ip.subpats = []interPat{b.lowerThirPat(pb, k.Subpattern)}
		}
		if havePlace {
			ip.hasBinding = true
			ip.binding = binding{span: pattern.Span, source: place, varId: k.Var, bindingMode: k.Mode, isShorthand: k.IsShorthand}
		}

	case *thir.PatArray:
		if pattern.Ty.Kind() == ty.Array {
			if n, ok := pattern.Ty.ArrayLen().TryToTargetUsize(); ok {
				places, pats := prefixSliceSuffix(pb, n, true, k.Prefix, k.Slice, k.Suffix)
				ip.subpats = make([]interPat, len(pats))
				for i := range pats {
					ip.subpats[i] = b.lowerThirPat(places[i], pats[i])
				}
			}
		}

	case *thir.PatSlice:
		places, pats := prefixSliceSuffix(pb, 0, false, k.Prefix, k.Slice, k.Suffix)
		ip.subpats = make([]interPat, len(pats))
		for i := range pats {
			ip.subpats[i] = b.lowerThirPat(places[i], pats[i])
		}
		if !(len(k.Prefix) == 0 && k.Slice != nil && len(k.Suffix) == 0) {
			op := sliceLenEqual
			if k.Slice != nil {
				op = sliceLenGreaterOrEqual
			}
			ip.kind = interRefutable
			ip.place = unwrapPlace()
			ip.testableCase = testableCase{kind: caseSlice, sliceLen: uint64(len(k.Prefix) + len(k.Suffix)), sliceOp: op}
		}

	case *thir.PatVariant:
		downcast := pb.downcast(k.AdtDef, mir.VariantIdx(k.VariantIndex))
		ip.subpats = b.s.interPats.slice(len(k.Subpatterns))
		for i := range k.Subpatterns {
			fp := &k.Subpatterns[i]
			ip.subpats[i] = b.lowerThirPat(downcast.cloneProject(mir.FieldElem(mir.FieldIdx(fp.Field), fp.Pattern.Ty)), &fp.Pattern)
		}
		if len(k.AdtDef.Variants) > 1 || k.AdtDef.IsVariantListNonExhaustive() {
			ip.kind = interRefutable
			ip.place = unwrapPlace()
			ip.testableCase = testableCase{kind: caseVariant, adtDef: k.AdtDef, variantIndex: mir.VariantIdx(k.VariantIndex)}
		}

	case *thir.PatLeaf:
		ip.subpats = b.s.interPats.slice(len(k.Subpatterns))
		for i := range k.Subpatterns {
			fp := &k.Subpatterns[i]
			ip.subpats[i] = b.lowerThirPat(pb.cloneProject(mir.FieldElem(mir.FieldIdx(fp.Field), fp.Pattern.Ty)), &fp.Pattern)
		}

	case *thir.PatDeref:
		if k.Pin == hir.Pinned {
			refTy, ok := b.pinnedTy(pattern.Ty)
			if !ok || !refTy.IsRef() {
				base.Bugf("mirbuild: bad type for pinned deref: %v", pattern.Ty)
			}
			ip.subpats = []interPat{b.lowerThirPat(pb.field(0, refTy).deref(), k.Subpattern)}
		} else {
			ip.subpats = []interPat{b.lowerThirPat(pb.deref(), k.Subpattern)}
		}

	case *thir.PatDerefPattern:
		if k.Borrow.Kind == ty.DerefPatBox {
			ip.subpats = []interPat{b.lowerThirPat(pb.deref(), k.Subpattern)}
		} else {
			m := k.Borrow.Mutbl
			temp := b.temp(ty.NewRef(k.Subpattern.Ty, m), pattern.Span)
			sub := b.lowerThirPat(placeBuilderFromPlace(temp).deref(), k.Subpattern)
			ip.kind = interRefutable
			ip.place = unwrapPlace()
			ip.testableCase = testableCase{kind: caseDeref, temp: temp, mutability: m}
			ip.subpats = []interPat{sub}
		}

	case *thir.PatNever:
		ip.kind = interRefutable
		ip.place = unwrapPlace()
		ip.testableCase = testableCase{kind: caseNever}

	default:
		base.Bugf("mirbuild: unexpected pattern kind %T", k)
	}

	switch {
	case ip.kind == interRefutable && ip.testableCase.kind == caseNever:
		ip.isNever = true
	case ip.kind == interOr:
		ip.isNever = true
		for i := range ip.subpats {
			if !ip.subpats[i].isNever {
				ip.isNever = false
				break
			}
		}
	default:
		for i := range ip.subpats {
			if ip.subpats[i].isNever {
				ip.isNever = true
				break
			}
		}
	}
	return ip
}

// pinnedTy returns T for `Pin<T>` (rustc Ty::pinned_ty).
func (b *Builder) pinnedTy(t *ty.Ty) (*ty.Ty, bool) {
	if t.Kind() == ty.Adt && b.tcx.IsLangItem(t.AdtDef().Did, middle.LangItemPin) {
		return t.Args().TypeAt(0), true
	}
	return nil, false
}
