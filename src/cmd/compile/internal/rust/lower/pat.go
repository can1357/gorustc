package lower

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/syntax"
)

// This file ports rustc_ast_lowering/src/pat.rs (pattern types are in
// ty.go).

// lowerPat lowers a pattern (rustc's lower_pat_mut).
func (lc *loweringContext) lowerPat(pattern *syntax.Pat) *hir.Pat {
	patHirId := lc.lowerNodeId(pattern.ID)
	var node hir.PatKind
loop:
	for {
		switch k := pattern.Kind.(type) {
		case *syntax.PatMissing:
			node = alloc(lc.a.NewPatMissing(), hir.PatMissing{})
			break loop
		case *syntax.PatWild:
			node = alloc(lc.a.NewPatWild(), hir.PatWild{})
			break loop
		case *syntax.PatNever:
			node = alloc(lc.a.NewPatNever(), hir.PatNever{})
			break loop
		case *syntax.PatIdent:
			node = lc.lowerPatIdent(pattern, k.Binding, k.Ident, patHirId, func() *hir.Pat {
				if k.Sub == nil {
					return nil
				}
				return lc.lowerPat(k.Sub)
			})
			break loop
		case *syntax.PatExpr:
			node = lc.lowerExprWithinPat(k.Expr, false)
			break loop
		case *syntax.PatTupleStruct:
			qpath := lc.lowerQPath(pattern.ID, k.QSelf, &k.Path, paramOptional, false, disallowed(posPath), nil)
			pats, ddpos := lc.lowerPatTuple(k.Pats)
			node = alloc(lc.a.NewPatTupleStruct(), hir.PatTupleStruct{QPath: qpath, Pats: pats, DotDot: ddpos})
			break loop
		case *syntax.PatOr:
			pats := lc.a.SlicePPat(len(k.Pats))
			for i, p := range k.Pats {
				pats[i] = lc.lowerPat(p)
			}
			node = alloc(lc.a.NewPatOr(), hir.PatOr{Pats: pats})
			break loop
		case *syntax.PatPath:
			qpath := lc.lowerQPath(pattern.ID, k.QSelf, &k.Path, paramOptional, false, disallowed(posPath), nil)
			pe := alloc(lc.a.NewPatExpr(), hir.PatExpr{HirId: patHirId, Span: pattern.Span, Kind: alloc(lc.a.NewPatExprPath(), hir.PatExprPath{QPath: qpath})})
			return alloc(lc.a.NewPat(), hir.Pat{HirId: lc.nextId(), Kind: pe, Span: pattern.Span, DefaultBindingModes: true})
		case *syntax.PatStruct:
			qpath := lc.lowerQPath(pattern.ID, k.QSelf, &k.Path, paramOptional, false, disallowed(posPath), nil)
			fields := lc.a.SlicePPatField(len(k.Fields))
			for i, f := range k.Fields {
				hirId := lc.lowerNodeId(f.ID)
				lc.lowerAttrs(hirId.Local, f.Attrs)
				fields[i] = alloc(lc.a.NewPatField(), hir.PatField{HirId: hirId, Ident: f.Ident, Pat: lc.lowerPat(f.Pat), IsShorthand: f.IsShorthand, Span: f.Span})
			}
			node = alloc(lc.a.NewPatStruct(), hir.PatStruct{QPath: qpath, Fields: fields, HasRest: k.Rest.Rest, RestSpan: k.Rest.Span})
			break loop
		case *syntax.PatTuple:
			pats, ddpos := lc.lowerPatTuple(k.Pats)
			node = alloc(lc.a.NewPatTuple(), hir.PatTuple{Pats: pats, DotDot: ddpos})
			break loop
		case *syntax.PatDeref:
			node = alloc(lc.a.NewPatDeref(), hir.PatDeref{Sub: lc.lowerPat(k.Pat)})
			break loop
		case *syntax.PatRef:
			node = alloc(lc.a.NewPatRef(), hir.PatRef{Sub: lc.lowerPat(k.Pat), Pinned: hir.Pinnedness(k.Pinned), Mutbl: hir.Mutability(k.Mut)})
			break loop
		case *syntax.PatRange:
			r := alloc(lc.a.NewPatRange(), hir.PatRange{End: hir.RangeIncluded})
			if k.Start != nil {
				r.Lo = lc.lowerExprWithinPat(k.Start, true)
			}
			if k.End != nil {
				r.Hi = lc.lowerExprWithinPat(k.End, true)
			}
			if k.EndKind == syntax.RangeEndExcluded && k.End != nil {
				r.End = hir.RangeExcluded
			}
			node = r
			break loop
		case *syntax.PatGuard:
			sub := lc.lowerPat(k.Pat)
			node = alloc(lc.a.NewPatGuard(), hir.PatGuard{Sub: sub, Cond: lc.lowerExpr(k.Guard.Cond)})
			break loop
		case *syntax.PatSlice:
			node = lc.lowerPatSlice(k.Pats)
			break loop
		case *syntax.PatRest:
			base.Bugf("`..` patterns are not allowed here")
		case *syntax.PatParen:
			pattern = k.Pat
		case *syntax.MacCall:
			base.Bugf("lower: unexpanded pattern macro")
		default:
			base.Bugf("lower: unknown pattern kind %T", pattern.Kind)
		}
	}
	return alloc(lc.a.NewPat(), hir.Pat{HirId: patHirId, Kind: node, Span: pattern.Span, DefaultBindingModes: true})
}

func (lc *loweringContext) lowerPatTuple(pats []*syntax.Pat) ([]*hir.Pat, hir.DotDotPos) {
	elems := lc.a.SlicePPat(len(pats))[:0]
	rest := -1
	for idx, p := range pats {
		if p.IsRest() {
			if rest >= 0 {
				base.Bugf("`..` can only be used once per tuple pattern")
			}
			rest = idx
			continue
		}
		if pi, ok := p.Kind.(*syntax.PatIdent); ok && rest < 0 && pi.Sub != nil && pi.Sub.IsRest() {
			base.Bugf("`%s @` is not allowed in a tuple", pi.Ident.Name)
		}
		elems = append(elems, lc.lowerPat(p))
	}
	return elems, dotDot(rest)
}

// lowerPatSlice lowers `[a, b @ .., c]`.
func (lc *loweringContext) lowerPatSlice(pats []*syntax.Pat) hir.PatKind {
	var before, after []*hir.Pat
	var slice *hir.Pat
	lowerRestSub := func(p *syntax.Pat, pi *syntax.PatIdent) *hir.Pat {
		subHirId := lc.lowerNodeId(pi.Sub.ID)
		patHirId := lc.lowerNodeId(p.ID)
		node := lc.lowerPatIdent(p, pi.Binding, pi.Ident, patHirId, func() *hir.Pat {
			return alloc(lc.a.NewPat(), hir.Pat{HirId: subHirId, Kind: alloc(lc.a.NewPatWild(), hir.PatWild{}), Span: pi.Sub.Span, DefaultBindingModes: true})
		})
		return alloc(lc.a.NewPat(), hir.Pat{HirId: patHirId, Kind: node, Span: p.Span, DefaultBindingModes: true})
	}
	i := 0
	for ; i < len(pats); i++ {
		p := pats[i]
		if p.IsRest() {
			hirId := lc.lowerNodeId(p.ID)
			slice = alloc(lc.a.NewPat(), hir.Pat{HirId: hirId, Kind: alloc(lc.a.NewPatWild(), hir.PatWild{}), Span: p.Span, DefaultBindingModes: true})
			i++
			break
		}
		if pi, ok := p.Kind.(*syntax.PatIdent); ok && pi.Sub != nil && pi.Sub.IsRest() {
			slice = lowerRestSub(p, pi)
			i++
			break
		}
		before = append(before, lc.lowerPat(p))
	}
	for ; i < len(pats); i++ {
		p := pats[i]
		if p.IsRest() {
			base.Bugf("`..` can only be used once per slice pattern")
		}
		if pi, ok := p.Kind.(*syntax.PatIdent); ok && pi.Sub != nil && pi.Sub.IsRest() {
			base.Bugf("`..` can only be used once per slice pattern")
		}
		after = append(after, lc.lowerPat(p))
	}
	return alloc(lc.a.NewPatSlice(), hir.PatSlice{Before: before, Slice: slice, After: after})
}

// lowerPatIdent lowers an identifier pattern: a binding, or a path to a
// unit struct/variant/const when resolution says so.
func (lc *loweringContext) lowerPatIdent(p *syntax.Pat, bm syntax.BindingMode, ident base.Ident, hirId hir.HirId,
	lowerSub func() *hir.Pat) hir.PatKind {
	r, has := lc.getPartialRes(p.ID)
	if has && r.UnresolvedSegments != 0 {
		base.Bugf("lower: unresolved segments on an identifier pattern")
	}
	if !has || r.Base.R.Kind == hir.ResLocal {
		binding := hirId
		if has && r.Base.Binding != p.ID {
			l, ok := lc.identLabelToLocal[r.Base.Binding]
			if !ok {
				base.Bugf("lower: or-pattern binding %s refers to an unlowered binding", ident.Name)
			}
			binding = lc.localHirId(l)
		} else {
			lc.identLabelToLocal[p.ID] = hirId.Local
		}
		mode := hir.BindingMode{
			ByRef: hir.ByRef{Yes: bm.ByRef.Yes, Pinned: hir.Pinnedness(bm.ByRef.Pinned), Mutability: hir.Mutability(bm.ByRef.Mut)},
			Mut:   hir.Mutability(bm.Mut),
		}
		return alloc(lc.a.NewPatBinding(), hir.PatBinding{Mode: mode, VarHirId: binding, Ident: ident, Sub: lowerSub()})
	}
	res := lc.lowerRes(r.Base)
	seg := lc.pathSegment(ident, lc.nextId(), res)
	path := alloc(lc.a.NewPath(), hir.Path{Span: ident.Span, Res: res, Segments: []*hir.PathSegment{seg}})
	return alloc(lc.a.NewPatExpr(), hir.PatExpr{Kind: alloc(lc.a.NewPatExprPath(), hir.PatExprPath{QPath: alloc(lc.a.NewQPathResolved(), hir.QPathResolved{Path: path})}), HirId: lc.nextId(), Span: ident.Span})
}

// lowerExprWithinPat lowers a literal (possibly negated) or, in ranges, a
// path used as a pattern.
func (lc *loweringContext) lowerExprWithinPat(e *syntax.Expr, allowPaths bool) *hir.PatExpr {
	sp := e.Span
	var kind hir.PatExprKind
	switch k := e.Kind.(type) {
	case *syntax.ExprLit:
		kind = alloc(lc.a.NewPatExprLit(), hir.PatExprLit{Lit: lowerLit(k.Lit, sp)})
	case *syntax.ExprIncludedBytes:
		kind = alloc(lc.a.NewPatExprLit(), hir.PatExprLit{Lit: hir.Lit{Kind: hir.LitByteStr, Str: string(k.Bytes), Span: sp}})
	case *syntax.ExprPath:
		if !allowPaths {
			base.Bugf("arbitrary expressions aren't allowed in patterns")
		}
		kind = alloc(lc.a.NewPatExprPath(), hir.PatExprPath{QPath: lc.lowerQPath(e.ID, k.QSelf, &k.Path, paramOptional, false, disallowed(posPath), nil)})
	case *syntax.ExprUnary:
		lit, ok := k.Expr.Kind.(*syntax.ExprLit)
		if !ok || k.Op != syntax.UnNeg {
			base.Bugf("arbitrary expressions aren't allowed in patterns")
		}
		kind = alloc(lc.a.NewPatExprLit(), hir.PatExprLit{Lit: lowerLit(lit.Lit, sp), Negated: true})
	default:
		base.Bugf("arbitrary expressions aren't allowed in patterns")
	}
	return alloc(lc.a.NewPatExpr(), hir.PatExpr{HirId: lc.lowerNodeId(e.ID), Span: sp, Kind: kind})
}
