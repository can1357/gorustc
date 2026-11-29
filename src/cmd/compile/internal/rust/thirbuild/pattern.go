package thirbuild

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/thir"
	"cmd/compile/internal/rust/ty"
)

// Pattern lowering: a port of rustc_mir_build/src/thir/pattern/mod.rs and
// const_to_pat.rs. The Rust 2024 match-ergonomics migration
// (pattern/migration.rs) only produces diagnostics and is not ported; user
// type ascriptions are not recorded (borrowck-only). Errors for invalid
// patterns (empty ranges, non-structural constants, NaN) are internal
// errors since the input is valid Rust.

// patternFromHir lowers a pattern (rustc pat_from_hir).
func (c *cx) patternFromHir(p *hir.Pat) *thir.Pat { return c.lowerPattern(p) }

func (c *cx) lowerPattern(p *hir.Pat) *thir.Pat {
	adjustments, _ := c.tr.PatAdjustments().Get(p.HirId)
	// With implicit derefs, the unadjusted pattern has the type after
	// dereferencing; wrap it in derefs, innermost (last adjustment) first.
	var pat *thir.Pat
	if r, ok := p.Kind.(*hir.PatRef); ok && c.tr.SkippedRefPats().Contains(p.HirId) {
		pat = c.lowerPattern(r.Sub)
	} else {
		pat = c.lowerPatternUnadjusted(p)
	}
	for i := len(adjustments) - 1; i >= 0; i-- {
		adj := adjustments[i]
		var kind thir.PatKind
		switch adj.Kind {
		case ty.PatBuiltinDeref:
			kind = &thir.PatDeref{Pin: hir.NotPinned, Subpattern: pat}
		case ty.PatOverloadedDeref:
			kind = &thir.PatDerefPattern{Subpattern: pat, Borrow: c.tr.DerefPatBorrowMode(adj.Source, p)}
		case ty.PatPinDeref:
			kind = &thir.PatDeref{Pin: hir.Pinned, Subpattern: pat}
		}
		pat = c.a.pat.New(thir.Pat{Span: pat.Span, Ty: adj.Source, Kind: kind})
	}
	return pat
}

func (c *cx) lowerPatternUnadjusted(p *hir.Pat) *thir.Pat {
	t := c.tr.NodeType(p.HirId)
	span := p.Span
	var kind thir.PatKind
	switch k := p.Kind.(type) {
	case *hir.PatMissing:
		kind = &thir.PatMissing{}
	case *hir.PatWild:
		kind = &thir.PatWild{}
	case *hir.PatNever:
		kind = &thir.PatNever{}
	case *hir.PatExpr:
		return c.lowerPatExpr(p, k)
	case *hir.PatRange:
		return c.lowerPatternRange(p, k)
	case *hir.PatDeref:
		kind = &thir.PatDerefPattern{Subpattern: c.lowerPattern(k.Sub), Borrow: c.tr.DerefPatBorrowMode(t, k.Sub)}
	case *hir.PatRef:
		kind = &thir.PatDeref{Pin: k.Pinned, Subpattern: c.lowerPattern(k.Sub)}
	case *hir.PatSlice:
		return c.sliceOrArrayPattern(p, k)
	case *hir.PatTuple:
		if t.Kind() != ty.Tuple {
			base.Bugf("thirbuild: unexpected type %v for tuple pattern", t)
		}
		kind = &thir.PatLeaf{Subpatterns: c.lowerTupleSubpats(k.Pats, t.TupleFields().Len(), k.DotDot)}
	case *hir.PatBinding:
		return c.lowerBinding(p, k, t)
	case *hir.PatTupleStruct:
		res := c.tr.QPathRes(k.QPath, p.HirId)
		if t.Kind() != ty.Adt {
			base.Bugf("thirbuild: tuple struct pattern of non-ADT type %v", t)
		}
		v := variantOfRes(c, t.AdtDef(), res)
		return c.lowerVariantOrLeaf(p, nil, res, c.lowerTupleSubpats(k.Pats, len(v.Fields), k.DotDot))
	case *hir.PatStruct:
		res := c.tr.QPathRes(k.QPath, p.HirId)
		subs := c.a.fieldPats.Make(len(k.Fields))
		for i, f := range k.Fields {
			sub := c.lowerPattern(f.Pat)
			if b, ok := sub.Kind.(*thir.PatBinding); ok {
				b.IsShorthand = f.IsShorthand
			}
			subs[i] = thir.FieldPat{Field: c.tr.FieldIndex(f.HirId), Pattern: *sub}
		}
		return c.lowerVariantOrLeaf(p, nil, res, subs)
	case *hir.PatOr:
		kind = &thir.PatOr{Pats: c.lowerPatterns(k.Pats)}
	case *hir.PatGuard:
		kind = &thir.PatGuard{Subpattern: c.lowerPattern(k.Sub), Condition: c.mirrorExpr(k.Cond)}
	case *hir.PatErr:
		base.Bugf("thirbuild: cannot lower an error pattern")
	default:
		base.Bugf("thirbuild: unexpected pattern %T", p.Kind)
	}
	return c.a.pat.New(thir.Pat{Span: span, Ty: t, Kind: kind})
}

func (c *cx) lowerBinding(p *hir.Pat, k *hir.PatBinding, t *ty.Ty) *thir.Pat {
	span := p.Span
	// The span ends at the identifier when it lies inside the pattern.
	if is := k.Ident.Span; is.Ctxt == span.Ctxt && span.Lo <= is.Lo && is.Hi <= span.Hi {
		span.Hi = is.Hi
	}
	mode, ok := c.tr.PatBindingModes().Get(p.HirId)
	if !ok {
		base.Bugf("thirbuild: missing binding mode for %v", p.HirId)
	}
	// A `ref x` pattern has x's type &T; the pattern matches a T.
	patTy := t
	if mode.ByRef.Yes {
		rt := t
		if mode.ByRef.Pinned == hir.Pinned {
			rt = pinnedTy(t)
		}
		if rt.Kind() != ty.Ref {
			base.Bugf("thirbuild: `ref %s` has wrong type %v", k.Ident.Name, t)
		}
		patTy = rt.Elem()
	}
	b := c.a.patBinding.New(thir.PatBinding{
		Mode:      mode,
		Name:      k.Ident.Name,
		Var:       thir.LocalVarId{HirId: k.VarHirId},
		Ty:        t,
		IsPrimary: k.VarHirId == p.HirId,
	})
	if k.Sub != nil {
		b.Subpattern = c.lowerPattern(k.Sub)
	}
	return c.a.pat.New(thir.Pat{Ty: patTy, Span: span, Kind: b})
}

func (c *cx) lowerTupleSubpats(pats []*hir.Pat, expectedLen int, gap hir.DotDotPos) []thir.FieldPat {
	out := c.a.fieldPats.Make(len(pats))
	hir.EnumerateAndAdjust(len(pats), expectedLen, gap, func(field, i int) {
		out[i] = thir.FieldPat{Field: field, Pattern: *c.lowerPattern(pats[i])}
	})
	return out
}

func (c *cx) lowerPatterns(pats []*hir.Pat) []thir.Pat {
	out := c.a.pats.Make(len(pats))
	for i, p := range pats {
		out[i] = *c.lowerPattern(p)
	}
	return out
}

func (c *cx) sliceOrArrayPattern(p *hir.Pat, k *hir.PatSlice) *thir.Pat {
	t := c.tr.NodeType(p.HirId)
	prefix := c.lowerPatterns(k.Before)
	var slice *thir.Pat
	if k.Slice != nil {
		slice = c.lowerPattern(k.Slice)
	}
	suffix := c.lowerPatterns(k.After)
	var kind thir.PatKind
	switch t.Kind() {
	case ty.Slice:
		kind = &thir.PatSlice{Prefix: prefix, Slice: slice, Suffix: suffix}
	case ty.Array:
		n, ok := t.ArrayLen().TryToTargetUsize()
		if !ok || n < uint64(len(prefix)+len(suffix)) {
			base.Bugf("thirbuild: array pattern of type %v with indefinite or short length", t)
		}
		kind = &thir.PatArray{Prefix: prefix, Slice: slice, Suffix: suffix}
	default:
		base.Bugf("thirbuild: bad slice pattern type %v", t)
	}
	return c.a.pat.New(thir.Pat{Ty: t, Span: p.Span, Kind: kind})
}

// variantOfRes is rustc AdtDef::variant_of_res.
func variantOfRes(c *cx, adt *ty.AdtDef, res hir.Res) *ty.VariantDef {
	if res.Kind == hir.ResDef {
		switch res.Def.Tag {
		case base.DefVariant:
			return adt.VariantWithId(res.DefId)
		case base.DefCtor:
			return adt.Variant(adt.VariantIndexWithCtorId(res.DefId))
		}
	}
	return adt.NonEnumVariant()
}

// lowerVariantOrLeaf lowers a struct, tuple-struct or path pattern to a
// Variant (enums) or Leaf pattern; expr is the path expression of a path
// pattern.
func (c *cx) lowerVariantOrLeaf(p *hir.Pat, expr *hir.PatExpr, res hir.Res, subs []thir.FieldPat) *thir.Pat {
	id, span := p.HirId, p.Span
	if expr != nil {
		id, span = expr.HirId, expr.Span
	}
	t := c.tr.NodeType(id)
	if res.Kind == hir.ResDef && res.Def.Tag == base.DefCtor && res.Def.CtorOf == base.CtorOfVariant {
		res = hir.DefRes(hir.Kind(base.DefVariant), c.tcx.Parent(res.DefId))
	}
	var kind thir.PatKind
	switch {
	case res.Kind == hir.ResDef && res.Def.Tag == base.DefVariant:
		adt := c.tcx.AdtDef(c.tcx.Parent(res.DefId))
		if !adt.IsEnum() {
			kind = &thir.PatLeaf{Subpatterns: subs}
			break
		}
		var args ty.GenericArgs
		switch t.Kind() {
		case ty.FnDef, ty.Adt:
			args = t.Args()
		default:
			base.Bugf("thirbuild: inappropriate type %v for variant pattern", t)
		}
		kind = c.a.patVariant.New(thir.PatVariant{AdtDef: adt, Args: args, VariantIndex: adt.VariantIndexWithId(res.DefId), Subpatterns: subs})
	case res.Kind == hir.ResDef && (res.Def.Tag == base.DefStruct || res.Def.Tag == base.DefCtor ||
		res.Def.Tag == base.DefUnion || res.Def.Tag == base.DefTyAlias || res.Def.Tag == base.DefAssocTy),
		res.Kind == hir.ResSelfTyParam, res.Kind == hir.ResSelfTyAlias, res.Kind == hir.ResSelfCtor:
		kind = &thir.PatLeaf{Subpatterns: subs}
	default:
		base.Bugf("thirbuild: path %v is not valid in a pattern", res)
	}
	return c.a.pat.New(thir.Pat{Ty: t, Span: span, Kind: kind})
}

// lowerPatExpr lowers a path or (negated) literal pattern.
func (c *cx) lowerPatExpr(p *hir.Pat, e *hir.PatExpr) *thir.Pat {
	switch k := e.Kind.(type) {
	case *hir.PatExprPath:
		return c.lowerPath(p, e, k.QPath)
	case *hir.PatExprLit:
		// The pattern's type (not the literal's) is used, so that `b"..."`
		// matching a `&[u8]` becomes a slice pattern (slices and arrays
		// share their valtree representation).
		patTy := c.tr.NodeType(p.HirId)
		vt, _, ok := LitToConst(c.tcx, &k.Lit, patTy, k.Negated, c.derefPatterns())
		if !ok {
			base.Bugf("thirbuild: literal pattern does not match type %v", patTy)
		}
		return c.valtreeToPat(e.HirId, k.Lit.Span, patTy, vt)
	}
	base.Bugf("thirbuild: unexpected pattern expression %T", e.Kind)
	return nil
}

func (c *cx) derefPatterns() bool {
	return c.tcx.FeatureEnabled(c.bodyOwner.Krate, "deref_patterns")
}

// lowerPath lowers a path pattern: a constant is evaluated and expanded by
// const_to_pat; anything else is a unit struct or variant.
func (c *cx) lowerPath(p *hir.Pat, e *hir.PatExpr, qpath hir.QPath) *thir.Pat {
	id, span := e.HirId, e.Span
	t := c.tr.NodeType(id)
	res := c.tr.QPathRes(qpath, id)
	if res.Kind != hir.ResDef || (res.Def.Tag != base.DefConst && res.Def.Tag != base.DefAssocConst) {
		return c.lowerVariantOrLeaf(p, e, res, nil)
	}
	uv := ty.UnevaluatedConst{Def: res.DefId, Args: c.tr.NodeArgs(id)}
	return c.constToPat(uv, t, id, span)
}

// lowerPatternRange lowers `lo..hi`, `lo..=hi`, `lo..` and `..=hi`.
func (c *cx) lowerPatternRange(p *hir.Pat, k *hir.PatRange) *thir.Pat {
	t := c.tr.NodeType(p.HirId)
	if k.Lo == nil && k.Hi == nil {
		base.Bugf("thirbuild: twice-open range pattern")
	}
	endpoint := func(e *hir.PatExpr, open thir.PatRangeBoundaryKind) thir.PatRangeBoundary {
		if e == nil {
			return thir.PatRangeBoundary{Kind: open}
		}
		ep := c.lowerPatExpr(p, e)
		pc, ok := ep.Kind.(*thir.PatConstant)
		if !ok {
			base.Bugf("thirbuild: bad range pattern endpoint %T", ep.Kind)
		}
		return thir.FiniteBoundary(pc.Value.ValTree())
	}
	lo := endpoint(k.Lo, thir.BoundaryNegInfinity)
	hi := endpoint(k.Hi, thir.BoundaryPosInfinity)
	cmp, ordered := lo.CompareWith(hi, t)
	var kind thir.PatKind = &thir.PatRange{Lo: lo, Hi: hi, End: k.End, Ty: t}
	switch {
	case ordered && cmp < 0:
	case ordered && cmp == 0 && k.End == hir.RangeIncluded && lo.IsFinite() && hi.IsFinite():
		// `x..=x` is the constant x.
		kind = &thir.PatConstant{Value: ty.NewValueConst(t, lo.Value)}
	case ordered && cmp == 0 && k.End == hir.RangeIncluded:
		// `..=MIN` or `MAX..`.
	default:
		base.Bugf("thirbuild: empty range pattern")
	}
	return c.a.pat.New(thir.Pat{Ty: t, Span: p.Span, Kind: kind})
}

// constToPat evaluates a named constant used as a pattern and expands its
// value (rustc ConstToPat::alias_to_pat). The PartialEq / structural-match
// checks only reject invalid programs and are not ported.
func (c *cx) constToPat(uv ty.UnevaluatedConst, t *ty.Ty, id hir.HirId, span base.Span) *thir.Pat {
	vt, badTy, err := c.tcx.ConstEvalResolveForTypeck(c.typingEnv, uv, span)
	switch {
	case err != nil:
		base.Bugf("thirbuild: could not evaluate constant pattern %v: %v", uv.Def, err)
	case badTy != nil:
		base.Bugf("thirbuild: constant pattern %v of type %v has no value tree", uv.Def, badTy)
	}
	if t.HasParam() {
		base.Bugf("thirbuild: constant pattern depends on generic parameters")
	}
	return c.valtreeToPat(id, span, t, vt)
}

// valtreeToPat expands a value tree of type t into a pattern (rustc
// ConstToPat::valtree_to_pat).
func (c *cx) valtreeToPat(id hir.HirId, span base.Span, t *ty.Ty, vt ty.ValTree) *thir.Pat {
	fields := func(cs []*ty.Const) []thir.FieldPat {
		out := c.a.fieldPats.Make(len(cs))
		for i, f := range cs {
			out[i] = thir.FieldPat{Field: i, Pattern: *c.valtreeToPat(id, span, f.Ty(), f.ValTree())}
		}
		return out
	}
	elems := func(cs []*ty.Const) []thir.Pat {
		out := c.a.pats.Make(len(cs))
		for i, f := range cs {
			out[i] = *c.valtreeToPat(id, span, f.Ty(), f.ValTree())
		}
		return out
	}
	var kind thir.PatKind
	switch t.Kind() {
	case ty.Adt:
		adt := t.AdtDef()
		if adt.IsEnum() {
			br := vt.Branch()
			vidx, _ := br[0].TryToScalar()
			kind = c.a.patVariant.New(thir.PatVariant{AdtDef: adt, Args: t.Args(), VariantIndex: int(vidx.Data().Lo), Subpatterns: fields(br[1:])})
		} else {
			if adt.IsUnion() {
				base.Bugf("thirbuild: union constant in pattern")
			}
			kind = &thir.PatLeaf{Subpatterns: fields(vt.Branch())}
		}
	case ty.Tuple:
		kind = &thir.PatLeaf{Subpatterns: fields(vt.Branch())}
	case ty.Slice:
		kind = &thir.PatSlice{Prefix: elems(vt.Branch())}
	case ty.Array:
		kind = &thir.PatArray{Prefix: elems(vt.Branch())}
	case ty.Str:
		// `&str` constants are a Deref of a `str` constant.
		kind = &thir.PatConstant{Value: ty.NewValueConst(t, vt)}
	case ty.Ref:
		// References share the valtree of their pointee.
		kind = &thir.PatDeref{Pin: hir.NotPinned, Subpattern: c.valtreeToPat(id, span, t.Elem(), vt)}
	case ty.Float:
		if isNaN(vt.Leaf(), t.FloatTy()) {
			base.Bugf("thirbuild: NaN constant in pattern")
		}
		kind = &thir.PatConstant{Value: ty.NewValueConst(t, vt)}
	case ty.Pat, ty.Bool, ty.Char, ty.Int, ty.Uint, ty.RawPtr:
		kind = &thir.PatConstant{Value: ty.NewValueConst(t, vt)}
	default:
		base.Bugf("thirbuild: constant of type %v in pattern", t)
	}
	return c.a.pat.New(thir.Pat{Ty: t, Span: span, Kind: kind})
}

func isNaN(s ty.ScalarInt, f ty.FloatTy) bool {
	var exp, mant uint
	switch f {
	case ty.F16:
		exp, mant = 5, 10
	case ty.F32:
		exp, mant = 8, 23
	case ty.F64:
		exp, mant = 11, 52
	default:
		exp, mant = 15, 112
	}
	bits := s.Data()
	e := bits.Shr(mant).And(lowMask(exp))
	return e == lowMask(exp) && !bits.And(lowMask(mant)).IsZero()
}
