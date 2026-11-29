package lower

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/syntax"
)

// This file ports rustc_ast_lowering/src/path.rs.

// paramMode is rustc's ParamMode.
type paramMode uint8

const (
	paramExplicit paramMode = iota
	paramOptional
)

// genericArgsMode is rustc's GenericArgsMode.
type genericArgsMode uint8

const (
	argsParenSugar genericArgsMode = iota
	argsReturnTypeNotation
	argsErr
	argsSilence
)

// genericArgsCtor is rustc's GenericArgsCtor.
type genericArgsCtor struct {
	args          []hir.GenericArg
	constraints   []*hir.AssocItemConstraint
	parenthesized hir.GenericArgsParentheses
	span          base.Span
}

func (g *genericArgsCtor) isEmpty() bool {
	return len(g.args) == 0 && len(g.constraints) == 0 && g.parenthesized == hir.ParenNo
}

func (g *genericArgsCtor) intoGenericArgs(a *hir.Arena) *hir.GenericArgs {
	return alloc(a.NewGenericArgs(), hir.GenericArgs{Args: g.args, Constraints: g.constraints, Parenthesized: g.parenthesized, SpanExt: g.span})
}

// lowerQPath lowers a possibly qualified path, splitting off the segments
// left to type checking into type-relative paths.
func (lc *loweringContext) lowerQPath(id syntax.NodeId, qself *syntax.QSelf, p *syntax.Path, pm paramMode,
	allowRTN bool, itctx implTraitContext, modifiers *syntax.TraitBoundModifiers) hir.QPath {
	qselfPosition := -1
	var hqself *hir.Ty
	if qself != nil {
		qselfPosition = qself.Position
		hqself = lc.lowerTy(qself.Ty, disallowed(posPath))
	}

	pr, ok := lc.getPartialRes(id)
	if !ok {
		pr = PartialRes{Base: Res{R: hir.ErrRes}}
	}
	baseRes := pr.Base.R
	unresolved := pr.UnresolvedSegments
	res := lc.lowerRes(pr.Base)

	if modifiers != nil && modifiers.Asyncness.Async {
		if res.IsDef(base.DefTrait) {
			if async, ok := lc.mapTraitToAsyncTrait(res.DefId); ok {
				res = hir.DefRes(hir.Kind(base.DefTrait), async)
			} else {
				base.Bugf("`async` bound modifier only allowed on `Fn`/`FnMut`/`FnOnce` traits")
			}
		}
	}
	boundModifier := false
	if res.IsDef(base.DefTrait) {
		if li, ok := lc.tcx.AsLangItem(res.DefId); ok {
			switch li {
			case middle.LangItemAsyncFn, middle.LangItemAsyncFnMut, middle.LangItemAsyncFnOnce:
				boundModifier = true
			}
		}
	}

	itctxAt := func(i int) implTraitContext {
		if i+1 == len(p.Segments) {
			return itctx
		}
		return disallowed(posPath)
	}

	pathSpanLo := shrinkToLo(p.Span)
	projStart := len(p.Segments) - unresolved
	segments := lc.a.SlicePPathSegment(projStart)[:0]
	for i := range projStart {
		seg := &p.Segments[i]
		segPM := pm
		if qselfPosition >= 0 && pm == paramOptional && i < qselfPosition {
			segPM = paramExplicit
		}
		var gam genericArgsMode
		switch {
		case baseRes.IsDef(base.DefTrait) && i+1 == projStart:
			gam = argsParenSugar
		case (baseRes.IsDef(base.DefAssocFn) || baseRes.IsDef(base.DefAssocConst) || baseRes.IsDef(base.DefAssocTy)) && i+2 == projStart:
			gam = argsParenSugar
		case baseRes.IsDef(base.DefAssocFn) && i+1 == projStart:
			if allowRTN {
				gam = argsReturnTypeNotation
			} else {
				gam = argsErr
			}
		case baseRes.Kind == hir.ResErr:
			gam = argsSilence
		default:
			gam = argsErr
		}
		segments = append(segments, lc.lowerPathSegment(p.Span, seg, segPM, gam, itctxAt(i), boundModifier))
	}
	pathSpan := pathSpanLo
	if projStart > 0 {
		pathSpan = pathSpanLo.To(p.Segments[projStart-1].Span())
	}
	path := alloc(lc.a.NewPath(), hir.Path{Res: res, Segments: segments, Span: pathSpan})
	if boundModifier {
		path.Span = lc.markSpanWithReason(base.DesugaringBoundModifier, path.Span)
	}

	if unresolved == 0 {
		return alloc(lc.a.NewQPathResolved(), hir.QPathResolved{QSelf: hqself, Path: path})
	}

	var ty *hir.Ty
	if len(path.Segments) == 0 {
		if hqself == nil {
			base.Bugf("missing QSelf for <T>::...")
		}
		ty = hqself
	} else {
		newId := lc.nextId()
		ty = lc.tyPath(newId, path.Span, alloc(lc.a.NewQPathResolved(), hir.QPathResolved{QSelf: hqself, Path: path}))
	}
	for i := projStart; i < len(p.Segments); i++ {
		seg := &p.Segments[i]
		gam := argsErr
		if i+1 == len(p.Segments) && allowRTN {
			gam = argsReturnTypeNotation
		}
		hseg := lc.lowerPathSegment(p.Span, seg, pm, gam, itctxAt(i), false)
		qpath := alloc(lc.a.NewQPathTypeRelative(), hir.QPathTypeRelative{QSelf: ty, Segment: hseg})
		if i == len(p.Segments)-1 {
			return qpath
		}
		newId := lc.nextId()
		ty = lc.tyPath(newId, pathSpanLo.To(seg.Span()), qpath)
	}
	base.Bugf("lower_qpath: no final extension segment")
	return nil
}

// lowerUsePath lowers the prefix of a `use` tree.
func (lc *loweringContext) lowerUsePath(res hir.PerNS[hir.Res], p *syntax.Path, pm paramMode) *hir.UsePath {
	segs := lc.a.SlicePPathSegment(len(p.Segments))
	for i := range p.Segments {
		segs[i] = lc.lowerPathSegment(p.Span, &p.Segments[i], pm, argsErr, disallowed(posPath), false)
	}
	return alloc(lc.a.NewUsePath(), hir.UsePath{Res: res, Segments: segs, Span: p.Span})
}

// lowerPathSegment lowers one segment with its generic arguments.
func (lc *loweringContext) lowerPathSegment(pathSpan base.Span, seg *syntax.PathSegment, pm paramMode,
	gam genericArgsMode, itctx implTraitContext, boundModifier bool) *hir.PathSegment {
	res := lc.expectFullRes(seg.ID)
	hirId := lc.lowerNodeId(seg.ID)

	var ga genericArgsCtor
	inferArgs := false
	switch args := seg.Args.(type) {
	case nil:
		ga = genericArgsCtor{parenthesized: hir.ParenNo, span: shrinkToHi(pathSpan)}
		inferArgs = pm == paramOptional
	case *syntax.AngleBracketedArgs:
		ga, inferArgs = lc.lowerAngleBracketedParameterData(args, pm, itctx)
	case *syntax.ParenthesizedArgs:
		switch gam {
		case argsParenSugar, argsSilence:
			ga = lc.lowerParenthesizedParameterData(args, itctx, boundModifier, hirId)
		case argsReturnTypeNotation:
			base.Bugf("malformed return type notation in path")
		default:
			base.Bugf("parenthesized type parameters may only be used with a `Fn` trait")
		}
	case *syntax.ParenthesizedElidedArgs:
		if gam != argsReturnTypeNotation && gam != argsSilence {
			base.Bugf("return type notation not allowed in this position")
		}
		ga = genericArgsCtor{parenthesized: hir.ParenReturnTypeNotation, span: args.Span}
	}
	out := alloc(lc.a.NewPathSegment(), hir.PathSegment{
		Ident:              seg.Ident,
		HirId:              hirId,
		Res:                lc.lowerRes(res),
		InferArgs:          inferArgs,
		LifetimeArgsElided: !hasLifetimeArg(seg.Args),
	})
	if !(ga.isEmpty() && spanIsEmpty(ga.span)) {
		out.Args = ga.intoGenericArgs(lc.a)
	}
	return out
}

func (lc *loweringContext) lowerAngleBracketedParameterData(data *syntax.AngleBracketedArgs, pm paramMode,
	itctx implTraitContext) (genericArgsCtor, bool) {
	nArgs := 0
	for _, a := range data.Args {
		switch a.(type) {
		case *syntax.Ty, *syntax.AnonConst:
			nArgs++
		}
	}
	hasNonLtArgs := nArgs > 0
	var args []hir.GenericArg
	if nArgs > 0 {
		args = lc.a.SliceGenericArg(nArgs)[:0]
	}
	for _, a := range data.Args {
		switch a := a.(type) {
		case *syntax.Ty:
			args = append(args, lc.lowerGenericArgTy(a, itctx))
		case *syntax.AnonConst:
			args = append(args, lc.lowerGenericArgConst(a))
		}
	}
	var constraints []*hir.AssocItemConstraint
	for _, a := range data.Args {
		if c, ok := a.(*syntax.AssocItemConstraint); ok {
			constraints = append(constraints, lc.lowerAssocItemConstraint(c, itctx))
		}
	}
	return genericArgsCtor{args: args, constraints: constraints, parenthesized: hir.ParenNo, span: data.Span},
		!hasNonLtArgs && pm == paramOptional
}

func (lc *loweringContext) lowerParenthesizedParameterData(data *syntax.ParenthesizedArgs, itctx implTraitContext,
	boundModifier bool, segHirId hir.HirId) genericArgsCtor {
	for _, in := range data.Inputs {
		lc.lowerAttrs(segHirId.Local, in.Attrs)
	}
	inputs := lc.a.SlicePTy(len(data.Inputs))
	for i, in := range data.Inputs {
		inputs[i] = lc.lowerTy(in.Ty, disallowed(posFnTraitParam))
	}
	var outputTy *hir.Ty
	switch {
	case data.Output.Ty != nil && itctx.kind == itOpaque:
		if lc.feature("impl_trait_in_fn_trait_return") {
			outputTy = lc.lowerTy(data.Output.Ty, itctx)
		} else {
			outputTy = lc.lowerTy(data.Output.Ty, featureGated(posFnTraitReturn))
		}
	case data.Output.Ty != nil:
		outputTy = lc.lowerTy(data.Output.Ty, disallowed(posFnTraitReturn))
	default:
		outputTy = lc.tyTup(data.Span, nil)
	}
	args := []hir.GenericArg{lc.tyTup(data.InputsSpan, inputs)}
	outputSpan := outputTy.Span
	if boundModifier {
		outputSpan = lc.markSpanWithReason(base.DesugaringBoundModifier, outputSpan)
	}
	constraint := lc.assocTyBinding("Output", outputSpan, outputTy)
	return genericArgsCtor{
		args:          args,
		constraints:   []*hir.AssocItemConstraint{constraint},
		parenthesized: hir.ParenSugar,
		span:          data.InputsSpan,
	}
}

// assocTyBinding builds `Name = ty`.
func (lc *loweringContext) assocTyBinding(name string, sp base.Span, ty *hir.Ty) *hir.AssocItemConstraint {
	return alloc(lc.a.NewAssocItemConstraint(), hir.AssocItemConstraint{
		HirId: lc.nextId(),
		Span:  sp,
		Ident: base.Ident{Name: name},
		Kind:  alloc(lc.a.NewConstraintEquality(), hir.ConstraintEquality{Term: ty}),
	})
}

// mapTraitToAsyncTrait maps Fn/FnMut/FnOnce to AsyncFn/AsyncFnMut/AsyncFnOnce.
func (lc *loweringContext) mapTraitToAsyncTrait(def base.DefId) (base.DefId, bool) {
	li, ok := lc.tcx.AsLangItem(def)
	if !ok {
		return base.NoDef, false
	}
	switch li {
	case middle.LangItemFn:
		return lc.tcx.LangItem(middle.LangItemAsyncFn)
	case middle.LangItemFnMut:
		return lc.tcx.LangItem(middle.LangItemAsyncFnMut)
	case middle.LangItemFnOnce:
		return lc.tcx.LangItem(middle.LangItemAsyncFnOnce)
	}
	return base.NoDef, false
}

// hasLifetimeArg reports whether args contain a written lifetime argument.
func hasLifetimeArg(args syntax.GenericArgs) bool {
	if ab, ok := args.(*syntax.AngleBracketedArgs); ok {
		for _, a := range ab.Args {
			if _, ok := a.(*syntax.Lifetime); ok {
				return true
			}
		}
	}
	return false
}
