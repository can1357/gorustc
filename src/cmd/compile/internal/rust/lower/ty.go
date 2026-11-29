package lower

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/syntax"
)

// This file ports the type, bound, generic-argument and const-argument
// parts of rustc_ast_lowering/src/lib.rs.

// itCtxKind is the variant of rustc's ImplTraitContext.
type itCtxKind uint8

const (
	itUniversal itCtxKind = iota
	itOpaque
	itInBinding
	itFeatureGated
	itDisallowed
)

// implTraitPosition is rustc's ImplTraitPosition (for error messages).
type implTraitPosition uint8

const (
	posPath implTraitPosition = iota
	posVariable
	posTrait
	posBound
	posGeneric
	posExternFnParam
	posClosureParam
	posPointerParam
	posFnTraitParam
	posExternFnReturn
	posClosureReturn
	posPointerReturn
	posFnTraitReturn
	posGenericDefault
	posConstTy
	posStaticTy
	posAssocTy
	posFieldTy
	posCast
	posImplSelf
	posOffsetOf
)

var posNames = [...]string{"paths", "the type of variable bindings", "traits", "bounds", "generics",
	"`extern fn` parameters", "closure parameters", "`fn` pointer parameters",
	"the parameters of `Fn` trait bounds", "`extern fn` return types", "closure return types",
	"`fn` pointer return types", "the return type of `Fn` trait bounds", "generic parameter defaults",
	"const types", "static types", "associated types", "field types", "cast expression types",
	"impl headers", "`offset_of!` parameters"}

// implTraitContext is rustc's ImplTraitContext: what `impl Trait` means
// in the subtree being lowered.
type implTraitContext struct {
	kind   itCtxKind
	origin hir.OpaqueTyOrigin // itOpaque
	pos    implTraitPosition  // itFeatureGated, itDisallowed
}

func disallowed(p implTraitPosition) implTraitContext {
	return implTraitContext{kind: itDisallowed, pos: p}
}

func featureGated(p implTraitPosition) implTraitContext {
	return implTraitContext{kind: itFeatureGated, pos: p}
}

func opaqueCtx(origin hir.OpaqueTyOrigin) implTraitContext {
	return implTraitContext{kind: itOpaque, origin: origin}
}

var universalCtx = implTraitContext{kind: itUniversal}

// fnDeclKind is rustc's FnDeclKind.
type fnDeclKind uint8

const (
	fnKindFn fnDeclKind = iota
	fnKindInherent
	fnKindExternFn
	fnKindClosure
	fnKindPointer
	fnKindTrait
	fnKindImpl
)

// ---- types ----

func (lc *loweringContext) ty(sp base.Span, kind hir.TyKind) *hir.Ty {
	return alloc(lc.a.NewTy(), hir.Ty{HirId: lc.nextId(), Kind: kind, Span: sp})
}

func (lc *loweringContext) tyTup(sp base.Span, tys []*hir.Ty) *hir.Ty {
	return lc.ty(sp, alloc(lc.a.NewTyTup(), hir.TyTup{Elems: tys}))
}

// lowerTy lowers a type (rustc's lower_ty).
func (lc *loweringContext) lowerTy(t *syntax.Ty, itctx implTraitContext) *hir.Ty {
	var kind hir.TyKind
	switch k := t.Kind.(type) {
	case *syntax.TyInfer:
		kind = alloc(lc.a.NewTyInfer(), hir.TyInfer{})
	case *syntax.TySlice:
		kind = alloc(lc.a.NewTySlice(), hir.TySlice{Elem: lc.lowerTy(k.Elem, itctx)})
	case *syntax.TyPtr:
		kind = alloc(lc.a.NewTyPtr(), hir.TyPtr{Elem: lc.lowerTy(k.Elem, itctx), Mutbl: hir.Mutability(k.Mut)})
	case *syntax.TyRef:
		kind = alloc(lc.a.NewTyRef(), hir.TyRef{Elem: lc.lowerTy(k.Elem, itctx), Mutbl: hir.Mutability(k.Mut), Lifetime: lowerRefLifetime(k.Lifetime)})
	case *syntax.TyPinnedRef:
		ref := alloc(lc.a.NewTyRef(), hir.TyRef{Elem: lc.lowerTy(k.Elem, itctx), Mutbl: hir.Mutability(k.Mut), Lifetime: lowerRefLifetime(k.Lifetime)})
		arg := alloc(lc.a.NewTy(), hir.Ty{Kind: ref, Span: t.Span, HirId: lc.nextId()})
		args := alloc(lc.a.NewGenericArgs(), hir.GenericArgs{Args: []hir.GenericArg{arg}, Parenthesized: hir.ParenNo, SpanExt: t.Span})
		kind = alloc(lc.a.NewTyPath(), hir.TyPath{QPath: lc.makeLangItemQPath(middle.LangItemPin, t.Span, args)})
	case *syntax.FnPtrTy:
		hirId := lc.lowerNodeId(t.ID)
		lc.lowerLifetimeBinder(k.GenericParams)
		fk := alloc(lc.a.NewFnPtrTy(), hir.FnPtrTy{
			Safety:      lowerSafety(k.Safety, hir.Safe),
			Abi:         lc.lowerExtern(k.Ext),
			Decl:        lc.lowerFnDecl(k.Decl, t.ID, hirId, fnKindPointer, nil, true),
			ParamIdents: lowerFnParamsToIdents(k.Decl),
		})
		return alloc(lc.a.NewTy(), hir.Ty{Kind: fk, Span: t.Span, HirId: hirId})
	case *syntax.UnsafeBinderTy:
		lc.lowerLifetimeBinder(k.GenericParams)
		kind = alloc(lc.a.NewUnsafeBinderTy(), hir.UnsafeBinderTy{Inner: lc.lowerTy(k.InnerTy, itctx)})
	case *syntax.TyNever:
		kind = alloc(lc.a.NewTyNever(), hir.TyNever{})
	case *syntax.TyTup:
		elems := lc.a.SlicePTy(len(k.Elems))
		for i, e := range k.Elems {
			elems[i] = lc.lowerTy(e, itctx)
		}
		kind = alloc(lc.a.NewTyTup(), hir.TyTup{Elems: elems})
	case *syntax.TyParen:
		return lc.lowerTy(k.Ty, itctx)
	case *syntax.TyPath:
		return lc.lowerPathTy(t, k.QSelf, &k.Path, paramExplicit, itctx)
	case *syntax.TyImplicitSelf:
		hirId := lc.nextId()
		res := lc.lowerRes(lc.expectFullRes(t.ID))
		kind = alloc(lc.a.NewTyPath(), hir.TyPath{QPath: alloc(lc.a.NewQPathResolved(), hir.QPathResolved{Path: alloc(lc.a.NewPath(), hir.Path{
			Res:      res,
			Segments: lc.oneSegment(lc.pathSegment(base.Ident{Name: syntax.KwSelfUpper}, hirId, res)),
			Span:     t.Span,
		})})})
	case *syntax.TyArray:
		kind = alloc(lc.a.NewTyArray(), hir.TyArray{Elem: lc.lowerTy(k.Elem, itctx), Len: lc.lowerArrayLengthToConstArg(k.Len)})
	case *syntax.TyTraitObject:
		var bounds []*hir.PolyTraitRef
		lc.withDynTypeScope(true, func() {
			for _, b := range k.Bounds {
				if p, ok := b.(*syntax.PolyTraitRef); ok {
					bounds = append(bounds, lc.lowerPolyTraitRef(p, itctx))
				}
			}
		})
		kind = alloc(lc.a.NewTyTraitObject(), hir.TyTraitObject{Bounds: bounds, Syntax: hir.TraitObjectSyntax(k.Syntax)})
	case *syntax.TyImplTrait:
		switch itctx.kind {
		case itOpaque:
			kind = lc.lowerOpaqueImplTrait(t.Span, itctx.origin, k.ID, k.Bounds, itctx)
		case itUniversal:
			def := lc.localDefId(k.ID)
			ident := base.Ident{Name: lc.tcx.ItemName(def), Span: t.Span}
			param, pred, path := lc.lowerUniversalParamAndBounds(k.ID, t.Span, ident, k.Bounds)
			lc.implTraitDefs = append(lc.implTraitDefs, param)
			if pred != nil {
				lc.implTraitBounds = append(lc.implTraitBounds, pred)
			}
			kind = path
		case itInBinding:
			kind = alloc(lc.a.NewTyTraitAscription(), hir.TyTraitAscription{Bounds: lc.lowerParamBounds(k.Bounds, itctx)})
		case itFeatureGated, itDisallowed:
			base.Bugf("lower: `impl Trait` is not allowed in %s", posNames[itctx.pos])
		}
	case *syntax.TyPat:
		kind = alloc(lc.a.NewTyPattern(), hir.TyPattern{Base: lc.lowerTy(k.Ty, itctx), Pat: lc.lowerTyPat(k.Pat, k.Ty.Span)})
	case *syntax.TyFieldOf:
		fo := alloc(lc.a.NewTyFieldOf(), hir.TyFieldOf{Base: lc.lowerTy(k.Ty, itctx), Field: k.Field})
		if k.Variant.Name != "" {
			v := k.Variant
			fo.Variant = &v
		}
		kind = fo
	case *syntax.TyView:
		kind = alloc(lc.a.NewTyView(), hir.TyView{Base: lc.lowerTy(k.Ty, itctx), Fields: k.Fields})
	case *syntax.TyGcaMacro:
		base.Unsupportedf(t.Span, "`gca!()` constants in type position")
	case *syntax.MacCall:
		base.Bugf("lower: unexpanded type macro")
	case *syntax.TyCVarArgs:
		base.Bugf("lower: `...` outside a C-variadic parameter list")
	default:
		base.Bugf("lower: unknown type kind %T", t.Kind)
	}
	return alloc(lc.a.NewTy(), hir.Ty{Kind: kind, Span: t.Span, HirId: lc.lowerNodeId(t.ID)})
}

func (lc *loweringContext) lowerPathTy(t *syntax.Ty, qself *syntax.QSelf, path *syntax.Path, pm paramMode,
	itctx implTraitContext) *hir.Ty {
	if qself == nil {
		if r, ok := lc.fullRes(t.ID); ok && (r.R.IsDef(base.DefTrait) || r.R.IsDef(base.DefTraitAlias)) {
			var bound *hir.PolyTraitRef
			lc.withDynTypeScope(true, func() {
				bound = lc.lowerPolyTraitRef(&syntax.PolyTraitRef{
					TraitRef: syntax.TraitRef{Path: *path, RefID: t.ID},
					Span:     t.Span,
				}, itctx)
			})
			kind := alloc(lc.a.NewTyTraitObject(), hir.TyTraitObject{Bounds: []*hir.PolyTraitRef{bound}, Syntax: hir.TraitObjectNone})
			return alloc(lc.a.NewTy(), hir.Ty{Kind: kind, Span: t.Span, HirId: lc.nextId()})
		}
	}
	id := lc.lowerNodeId(t.ID)
	qpath := lc.lowerQPath(t.ID, qself, path, pm, true, itctx, nil)
	return lc.tyPath(id, t.Span, qpath)
}

// tyPath builds a path type, turning bare trait paths into trait objects.
func (lc *loweringContext) tyPath(hirId hir.HirId, sp base.Span, qpath hir.QPath) *hir.Ty {
	var kind hir.TyKind
	if r, ok := qpath.(*hir.QPathResolved); ok && r.QSelf == nil &&
		(r.Path.Res.IsDef(base.DefTrait) || r.Path.Res.IsDef(base.DefTraitAlias)) {
		principal := alloc(lc.a.NewPolyTraitRef(), hir.PolyTraitRef{TraitRef: alloc(lc.a.NewTraitRef(), hir.TraitRef{Path: r.Path, HirRefId: hirId}), Span: sp})
		hirId = lc.nextId()
		kind = alloc(lc.a.NewTyTraitObject(), hir.TyTraitObject{Bounds: []*hir.PolyTraitRef{principal}, Syntax: hir.TraitObjectNone})
	} else {
		kind = alloc(lc.a.NewTyPath(), hir.TyPath{QPath: qpath})
	}
	return alloc(lc.a.NewTy(), hir.Ty{HirId: hirId, Kind: kind, Span: sp})
}

// lowerLifetimeBinder lowers a `for<..>` binder: lifetimes are erased, so
// only non-lifetime binders (unsupported) matter.
func (lc *loweringContext) lowerLifetimeBinder(params []*syntax.GenericParam) {
	for _, p := range params {
		if _, ok := p.Kind.(*syntax.GenericParamLifetime); !ok {
			base.Unsupportedf(p.Ident.Span, "non-lifetime binders (`for<%s>`)", p.Ident.Name)
		}
	}
}

func (lc *loweringContext) lowerOpaqueImplTrait(sp base.Span, origin hir.OpaqueTyOrigin, nodeId syntax.NodeId,
	bounds []syntax.GenericBound, itctx implTraitContext) hir.TyKind {
	opaqueSpan := lc.markSpanWithReason(base.DesugaringOpaqueTy, sp)
	return lc.lowerOpaqueInner(nodeId, origin, opaqueSpan, func() []*hir.PolyTraitRef {
		return lc.lowerParamBounds(bounds, itctx)
	})
}

func (lc *loweringContext) lowerOpaqueInner(nodeId syntax.NodeId, origin hir.OpaqueTyOrigin, opaqueSpan base.Span,
	lowerBounds func() []*hir.PolyTraitRef) hir.TyKind {
	def := lc.localDefId(nodeId)
	hirId := lc.lowerNodeId(nodeId)
	bounds := lowerBounds()
	return alloc(lc.a.NewOpaqueTy(), hir.OpaqueTy{HirId: hirId, DefId: def, Bounds: bounds, Origin: origin, Span: opaqueSpan})
}

func lowerFnParamsToIdents(decl *syntax.FnDecl) []*base.Ident {
	var out []*base.Ident
	for _, p := range decl.Inputs {
		if _, ok := p.ConstParamIdent(); ok {
			continue
		}
		switch k := p.Pat.Kind.(type) {
		case *syntax.PatMissing:
			out = append(out, nil)
		case *syntax.PatIdent:
			id := k.Ident
			out = append(out, &id)
		case *syntax.PatWild:
			out = append(out, &base.Ident{Name: syntax.KwUnderscore, Span: p.Pat.Span})
		default:
			out = append(out, nil)
		}
	}
	return out
}

// lowerFnDecl lowers a function declaration (rustc's lower_fn_decl).
// Argument-position const params are moved into constDefs.
func (lc *loweringContext) lowerFnDecl(decl *syntax.FnDecl, fnNodeId syntax.NodeId, fnHirId hir.HirId, kind fnDeclKind,
	coro *syntax.CoroutineMarker, discardParams bool) *hir.FnDecl {
	cVariadic := decl.CVariadic()
	splatted := -1
	for i, in := range decl.Inputs {
		if i >= 255 {
			break
		}
		if hasAttr(in.Attrs, "rustc_splat") {
			splatted = i
			break
		}
	}
	inputCount := len(decl.Inputs)
	if cVariadic {
		splatted = -1
		inputCount--
	}
	var inputs []*hir.Ty
	for idx, param := range decl.Inputs[:inputCount] {
		if ident, ok := param.ConstParamIdent(); ok {
			switch kind {
			case fnKindFn, fnKindInherent, fnKindImpl, fnKindTrait:
			default:
				base.Bugf("const args only allowed for free/inherent/impl/trait methods")
			}
			ty := lc.lowerTy(param.Ty, disallowed(posGenericDefault))
			hirId := lc.lowerNodeId(param.ID)
			gp := alloc(lc.a.NewGenericParam(), hir.GenericParam{
				HirId: hirId,
				DefId: lc.localDefId(param.ID),
				Name:  ident,
				Span:  param.Span,
				Kind:  alloc(lc.a.NewGenericParamConst(), hir.GenericParamConst{Ty: ty, HasArgPos: true, ArgPos: uint16(idx)}),
			})
			lc.lowerAttrs(hirId.Local, param.Attrs)
			lc.constDefs = append(lc.constDefs, gp)
			continue
		}
		if discardParams {
			lc.lowerAttrs(fnHirId.Local, param.Attrs)
		}
		var itctx implTraitContext
		switch kind {
		case fnKindFn, fnKindInherent, fnKindImpl, fnKindTrait:
			itctx = universalCtx
		case fnKindExternFn:
			itctx = disallowed(posExternFnParam)
		case fnKindClosure:
			itctx = disallowed(posClosureParam)
		case fnKindPointer:
			itctx = disallowed(posPointerParam)
		}
		inputs = append(inputs, lc.lowerTy(param.Ty, itctx))
	}

	var output hir.FnRetTy
	if coro != nil {
		output = lc.lowerCoroutineFnRetTy(&decl.Output, lc.owner, coro, kind)
	} else if decl.Output.Ty != nil {
		var itctx implTraitContext
		switch kind {
		case fnKindFn, fnKindInherent:
			itctx = opaqueCtx(hir.OpaqueTyOrigin{Kind: hir.OriginFnReturn, Parent: lc.owner})
		case fnKindTrait:
			itctx = opaqueCtx(hir.OpaqueTyOrigin{Kind: hir.OriginFnReturn, Parent: lc.owner, InTraitOrImpl: hir.RpitTrait})
		case fnKindImpl:
			itctx = opaqueCtx(hir.OpaqueTyOrigin{Kind: hir.OriginFnReturn, Parent: lc.owner, InTraitOrImpl: hir.RpitTraitImpl})
		case fnKindExternFn:
			itctx = disallowed(posExternFnReturn)
		case fnKindClosure:
			itctx = disallowed(posClosureReturn)
		case fnKindPointer:
			itctx = disallowed(posPointerReturn)
		}
		output = hir.FnRetTy{Ty: lc.lowerTy(decl.Output.Ty, itctx)}
	} else {
		output = hir.FnRetTy{DefaultSpan: decl.Output.Span}
	}

	implicitSelf := hir.ImplicitSelfNone
	if len(decl.Inputs) > 0 {
		arg := decl.Inputs[0]
		isMutablePat := false
		if pi, ok := arg.Pat.Kind.(*syntax.PatIdent); ok && pi.Binding.Mut == syntax.MutMut {
			isMutablePat = true
		}
		switch t := arg.Ty.Kind.(type) {
		case *syntax.TyImplicitSelf:
			if isMutablePat {
				implicitSelf = hir.ImplicitSelfMut
			} else {
				implicitSelf = hir.ImplicitSelfImm
			}
		case *syntax.TyRef:
			if t.Elem.IsImplicitSelf() {
				implicitSelf = refSelfKind(t.Mut)
			}
		case *syntax.TyPinnedRef:
			if t.Elem.IsImplicitSelf() {
				implicitSelf = refSelfKind(t.Mut)
			}
		}
	}
	if splatted >= len(inputs) {
		splatted = -1
	}
	return alloc(lc.a.NewFnDecl(), hir.FnDecl{Inputs: inputs, Output: output, ImplicitSelf: implicitSelf, CVariadic: cVariadic, Splatted: splatted})
}

func refSelfKind(m syntax.Mutability) hir.ImplicitSelfKind {
	if m == syntax.MutMut {
		return hir.ImplicitSelfRefMut
	}
	return hir.ImplicitSelfRefImm
}

// lowerCoroutineFnRetTy turns `-> T` of an async/gen fn into
// `-> impl Future<Output = T>` (or Iterator/AsyncIterator `Item = T`).
func (lc *loweringContext) lowerCoroutineFnRetTy(output *syntax.FnRetTy, fnDef base.DefId, coro *syntax.CoroutineMarker,
	kind fnDeclKind) hir.FnRetTy {
	sp := output.RetSpan()
	opaqueSpan := lc.markSpanWithReason(base.DesugaringAsync, sp)
	var inTraitOrImpl hir.RpitContext
	switch kind {
	case fnKindTrait:
		inTraitOrImpl = hir.RpitTrait
	case fnKindImpl:
		inTraitOrImpl = hir.RpitTraitImpl
	case fnKindFn, fnKindInherent:
	default:
		base.Bugf("lower: coroutine return type for %d", kind)
	}
	opaque := lc.lowerOpaqueInner(coro.ReturnImplTraitID,
		hir.OpaqueTyOrigin{Kind: hir.OriginAsyncFn, Parent: fnDef, InTraitOrImpl: inTraitOrImpl}, opaqueSpan,
		func() []*hir.PolyTraitRef {
			b := lc.lowerCoroutineFnOutputTypeToBound(output, coro, opaqueSpan,
				opaqueCtx(hir.OpaqueTyOrigin{Kind: hir.OriginFnReturn, Parent: fnDef, InTraitOrImpl: inTraitOrImpl}))
			return []*hir.PolyTraitRef{b}
		})
	return hir.FnRetTy{Ty: lc.ty(opaqueSpan, opaque)}
}

func (lc *loweringContext) lowerCoroutineFnOutputTypeToBound(output *syntax.FnRetTy, coro *syntax.CoroutineMarker,
	opaqueSpan base.Span, itctx implTraitContext) *hir.PolyTraitRef {
	var outputTy *hir.Ty
	if output.Ty != nil {
		outputTy = lc.lowerTy(output.Ty, itctx)
	} else {
		outputTy = lc.tyTup(output.Span, nil)
	}
	name, trait := "Output", middle.LangItemFuture
	switch coro.Kind {
	case syntax.CoroutineGen:
		name, trait = "Item", middle.LangItemIterator
	case syntax.CoroutineAsyncGen:
		name, trait = "Item", middle.LangItemAsyncIterator
	}
	args := alloc(lc.a.NewGenericArgs(), hir.GenericArgs{
		Constraints:   []*hir.AssocItemConstraint{lc.assocTyBinding(name, opaqueSpan, outputTy)},
		Parenthesized: hir.ParenNo,
	})
	path := lc.makeLangItemPath(trait, opaqueSpan, args)
	return alloc(lc.a.NewPolyTraitRef(), hir.PolyTraitRef{TraitRef: alloc(lc.a.NewTraitRef(), hir.TraitRef{Path: path, HirRefId: lc.nextId()}), Span: opaqueSpan})
}

// ---- bounds ----

// lowerParamBounds lowers trait bounds; outlives bounds and `use<..>` are
// erased.
func (lc *loweringContext) lowerParamBounds(bounds []syntax.GenericBound, itctx implTraitContext) []*hir.PolyTraitRef {
	var out []*hir.PolyTraitRef
	for _, b := range bounds {
		if p, ok := b.(*syntax.PolyTraitRef); ok {
			out = append(out, lc.lowerPolyTraitRef(p, itctx))
		}
	}
	return out
}

// hasLifetimeBound reports whether bounds contain an outlives bound.
func hasLifetimeBound(bounds []syntax.GenericBound) bool {
	for _, b := range bounds {
		if _, ok := b.(*syntax.Lifetime); ok {
			return true
		}
	}
	return false
}

func (lc *loweringContext) lowerPolyTraitRef(p *syntax.PolyTraitRef, itctx implTraitContext) *hir.PolyTraitRef {
	lc.lowerLifetimeBinder(p.BoundGenericParams)
	tr := lc.lowerTraitRef(p.Modifiers, &p.TraitRef, itctx)
	return alloc(lc.a.NewPolyTraitRef(), hir.PolyTraitRef{Modifiers: lowerTraitBoundModifiers(p.Modifiers), TraitRef: tr, Span: p.Span})
}

func (lc *loweringContext) lowerTraitRef(mods syntax.TraitBoundModifiers, p *syntax.TraitRef, itctx implTraitContext) *hir.TraitRef {
	qp := lc.lowerQPath(p.RefID, nil, &p.Path, paramExplicit, false, itctx, &mods)
	r, ok := qp.(*hir.QPathResolved)
	if !ok || r.QSelf != nil {
		base.Bugf("lower_trait_ref: unexpected QPath %T", qp)
	}
	return alloc(lc.a.NewTraitRef(), hir.TraitRef{Path: r.Path, HirRefId: lc.lowerNodeId(p.RefID)})
}

func lowerTraitBoundModifiers(m syntax.TraitBoundModifiers) hir.TraitBoundModifiers {
	return hir.TraitBoundModifiers{Constness: hir.BoundConstness(m.Constness.Kind), Polarity: hir.BoundPolarity(m.Polarity.Kind)}
}

// ---- generic args ----

func (lc *loweringContext) lowerGenericArgTy(ty *syntax.Ty, itctx implTraitContext) hir.GenericArg {
	if ty.IsMaybeParenthesisedInfer() {
		return alloc(lc.a.NewInferArg(), hir.InferArg{HirId: lc.lowerNodeId(ty.ID), Span: ty.Span, Kind: hir.InferTypeOrConst})
	}
	switch k := ty.Kind.(type) {
	case *syntax.TyPath:
		if k.QSelf == nil && k.Path.IsSingleArglessIdent() {
			if r, ok := lc.fullRes(ty.ID); ok && !r.R.MatchesNs(base.TypeNS) {
				return lc.lowerConstPathToConstArg(nil, &k.Path, r, ty.ID, ty.Span)
			}
		}
	case *syntax.TyGcaMacro:
		base.Unsupportedf(ty.Span, "`gca!()` generic arguments")
	}
	return lc.lowerTy(ty, itctx)
}

func (lc *loweringContext) lowerGenericArgConst(c *syntax.AnonConst) hir.GenericArg {
	ct := lc.lowerAnonConstToConstArg(c)
	if _, ok := ct.Kind.(*hir.ConstArgInfer); ok {
		return alloc(lc.a.NewInferArg(), hir.InferArg{HirId: ct.HirId, Span: ct.Span, Kind: hir.InferConst})
	}
	return ct
}

// lowerAssocItemConstraint lowers `A = T`, `A: Bound` and `A<..> = T`.
func (lc *loweringContext) lowerAssocItemConstraint(c *syntax.AssocItemConstraint, itctx implTraitContext) *hir.AssocItemConstraint {
	var genArgs *hir.GenericArgs
	switch ga := c.GenArgs.(type) {
	case nil:
	case *syntax.AngleBracketedArgs:
		ctor, _ := lc.lowerAngleBracketedParameterData(ga, paramExplicit, itctx)
		genArgs = ctor.intoGenericArgs(lc.a)
	case *syntax.ParenthesizedArgs:
		base.Bugf("parenthesized generic arguments on associated item constraint")
	case *syntax.ParenthesizedElidedArgs:
		genArgs = alloc(lc.a.NewGenericArgs(), hir.GenericArgs{Parenthesized: hir.ParenReturnTypeNotation, SpanExt: ga.Span})
	}
	var kind hir.AssocItemConstraintKind
	switch k := c.Kind.(type) {
	case *syntax.AssocConstraintEquality:
		switch t := k.Term.(type) {
		case *syntax.Ty:
			kind = alloc(lc.a.NewConstraintEquality(), hir.ConstraintEquality{Term: lc.lowerTy(t, itctx)})
		case *syntax.AnonConst:
			kind = alloc(lc.a.NewConstraintEquality(), hir.ConstraintEquality{Term: lc.lowerAnonConstToConstArg(t)})
		}
	case *syntax.AssocConstraintBound:
		if lc.isInDynType {
			base.Bugf("associated type bounds are not allowed in `dyn` types")
		}
		kind = alloc(lc.a.NewConstraintBound(), hir.ConstraintBound{Bounds: lc.lowerParamBounds(k.Bounds, itctx)})
	}
	return alloc(lc.a.NewAssocItemConstraint(), hir.AssocItemConstraint{
		HirId:   lc.lowerNodeId(c.ID),
		Ident:   c.Ident,
		GenArgs: genArgs,
		Kind:    kind,
		Span:    c.Span,
	})
}

// ---- const args ----

func (lc *loweringContext) checkNoGca(sp base.Span) {
	for _, f := range [...]string{"gca", "gca_macroless_args", "gca_min_const_items", "gca_adts"} {
		if lc.feature(f) {
			base.Unsupportedf(sp, "generic const argument feature `%s`", f)
		}
	}
}

// canLowerPathToConstArgDirect is rustc's check in the stable context: a
// plain path to a const parameter.
func canLowerPathToConstArgDirect(qself *syntax.QSelf, path *syntax.Path, res Res, ok bool) bool {
	return ok && qself == nil && path.IsSingleArglessIdent() && res.R.IsDef(base.DefConstParam)
}

func (lc *loweringContext) lowerConstPathToConstArg(qself *syntax.QSelf, path *syntax.Path, res Res, id syntax.NodeId,
	sp base.Span) *hir.ConstArg {
	lc.checkNoGca(sp)
	if canLowerPathToConstArgDirect(qself, path, res, true) {
		return lc.lowerPathToConstArgDirect(id, id, qself, path, sp)
	}
	def := lc.syntheticDefId(SyntheticConstPathArg, id)
	hirId := lc.nextId()
	pathExpr := &syntax.Expr{ID: id, Kind: &syntax.ExprPath{QSelf: qself, Path: *path}, Span: sp}
	var ct *hir.AnonConst
	lc.withNewScopes(func() {
		ct = alloc(lc.a.NewAnonConst(), hir.AnonConst{DefId: def, HirId: hirId, Body: lc.lowerConstBody(pathExpr.Span, pathExpr), Span: sp})
	})
	return alloc(lc.a.NewConstArg(), hir.ConstArg{HirId: lc.nextId(), Kind: alloc(lc.a.NewConstArgAnon(), hir.ConstArgAnon{Anon: ct}), Span: sp})
}

func (lc *loweringContext) lowerPathToConstArgDirect(id, hirNode syntax.NodeId, qself *syntax.QSelf, path *syntax.Path,
	sp base.Span) *hir.ConstArg {
	qpath := lc.lowerQPath(id, qself, path, paramExplicit, false, disallowed(posPath), nil)
	return alloc(lc.a.NewConstArg(), hir.ConstArg{HirId: lc.lowerNodeId(hirNode), Kind: alloc(lc.a.NewConstArgPath(), hir.ConstArgPath{QPath: qpath}), Span: sp})
}

func (lc *loweringContext) lowerArrayLengthToConstArg(c *syntax.AnonConst) *hir.ConstArg {
	if _, ok := c.Value.PeelParens().Kind.(*syntax.ExprUnderscore); ok {
		return alloc(lc.a.NewConstArg(), hir.ConstArg{HirId: lc.lowerNodeId(c.ID), Kind: alloc(lc.a.NewConstArgInfer(), hir.ConstArgInfer{}), Span: c.Value.Span})
	}
	return lc.lowerAnonConstToConstArg(c)
}

// lowerAnonConstToConstArg lowers a const argument: a plain const-param
// path directly, anything else as an anon const.
func (lc *loweringContext) lowerAnonConstToConstArg(anon *syntax.AnonConst) *hir.ConstArg {
	lc.checkNoGca(anon.Value.Span)
	expr := anon.Value.MaybeUnwrapBlock()
	if p, ok := expr.Kind.(*syntax.ExprPath); ok {
		r, rok := lc.fullRes(expr.ID)
		if canLowerPathToConstArgDirect(p.QSelf, &p.Path, r, rok) {
			return lc.lowerPathToConstArgDirect(expr.ID, anon.ID, p.QSelf, &p.Path, expr.Span)
		}
	}
	ac := lc.lowerAnonConstToAnonConst(anon, anon.Value.Span)
	return alloc(lc.a.NewConstArg(), hir.ConstArg{HirId: lc.nextId(), Kind: alloc(lc.a.NewConstArgAnon(), hir.ConstArgAnon{Anon: ac}), Span: anon.Value.Span})
}

func (lc *loweringContext) lowerAnonConstToAnonConst(c *syntax.AnonConst, sp base.Span) *hir.AnonConst {
	var out *hir.AnonConst
	lc.withNewScopes(func() {
		var def base.DefId
		var hirId hir.HirId
		if d, ok := lc.synthAnon[c]; ok {
			def, hirId = d, lc.nextId()
		} else {
			def = lc.localDefId(c.ID)
			hirId = lc.lowerNodeId(c.ID)
		}
		out = alloc(lc.a.NewAnonConst(), hir.AnonConst{DefId: def, HirId: hirId, Body: lc.lowerConstBody(c.Value.Span, c.Value), Span: sp})
	})
	return out
}

func (lc *loweringContext) lowerConstItemRhs(body *syntax.Expr, sp base.Span) *hir.ConstItemRhs {
	if lc.feature("gca_min_const_items") {
		base.Unsupportedf(sp, "`gca_min_const_items` const item bodies")
	}
	return alloc(lc.a.NewConstItemRhs(), hir.ConstItemRhs{Body: lc.lowerConstBody(sp, body)})
}

// ---- generic params and generics ----

// lowerGenericParams lowers the type and const parameters of a list
// (lifetime parameters are erased).
func (lc *loweringContext) lowerGenericParams(params []*syntax.GenericParam) []*hir.GenericParam {
	var out []*hir.GenericParam
	for _, p := range params {
		if _, ok := p.Kind.(*syntax.GenericParamLifetime); ok {
			continue
		}
		out = append(out, lc.lowerGenericParam(p))
	}
	return out
}

func (lc *loweringContext) lowerGenericParam(p *syntax.GenericParam) *hir.GenericParam {
	var kind hir.GenericParamKind
	switch k := p.Kind.(type) {
	case *syntax.GenericParamType:
		gk := alloc(lc.a.NewGenericParamType(), hir.GenericParamType{})
		if k.Default != nil {
			gk.Default = lc.lowerTy(k.Default, disallowed(posGenericDefault))
		}
		kind = gk
	case *syntax.GenericParamConst:
		ck := alloc(lc.a.NewGenericParamConst(), hir.GenericParamConst{Ty: lc.lowerTy(k.Ty, disallowed(posGenericDefault))})
		if k.Default != nil {
			ck.Default = lc.lowerAnonConstToConstArg(k.Default)
		}
		kind = ck
	}
	hirId := lc.lowerNodeId(p.ID)
	gp := alloc(lc.a.NewGenericParam(), hir.GenericParam{
		HirId:       hirId,
		DefId:       lc.localDefId(p.ID),
		Name:        p.Ident,
		Span:        p.Span(),
		PureWrtDrop: hasAttr(p.Attrs, "may_dangle"),
		Kind:        kind,
	})
	if p.ColonSpan.Ok {
		gp.ColonSpan = p.ColonSpan.Span
	}
	lc.lowerAttrs(hirId.Local, p.Attrs)
	return gp
}

func (lc *loweringContext) lowerUniversalParamAndBounds(nodeId syntax.NodeId, sp base.Span, ident base.Ident,
	bounds []syntax.GenericBound) (*hir.GenericParam, *hir.WherePredicate, hir.TyKind) {
	def := lc.localDefId(nodeId)
	param := alloc(lc.a.NewGenericParam(), hir.GenericParam{
		HirId: lc.lowerNodeId(nodeId),
		DefId: def,
		Name:  ident,
		Span:  sp,
		Kind:  alloc(lc.a.NewGenericParamType(), hir.GenericParamType{Synthetic: true}),
	})
	pred := lc.lowerGenericBoundPredicate(ident, nodeId, true, bounds, syntax.OptSpan{}, sp, universalCtx, hir.OriginImplTrait)
	hirId := lc.nextId()
	res := hir.DefRes(hir.Kind(base.DefTyParam), def)
	ty := alloc(lc.a.NewTyPath(), hir.TyPath{QPath: alloc(lc.a.NewQPathResolved(), hir.QPathResolved{Path: alloc(lc.a.NewPath(), hir.Path{
		Span:     sp,
		Res:      res,
		Segments: lc.oneSegment(lc.pathSegment(ident, hirId, res)),
	})})})
	return param, pred, ty
}

// lowerGenericBoundPredicate turns the inline bounds of a type parameter
// into a where predicate; nil when no trait bound survives lifetime
// erasure (or for lifetime and const parameters).
func (lc *loweringContext) lowerGenericBoundPredicate(ident base.Ident, id syntax.NodeId, isType bool,
	bounds []syntax.GenericBound, colon syntax.OptSpan, parentSpan base.Span, itctx implTraitContext,
	origin hir.PredicateOrigin) *hir.WherePredicate {
	// Lifetime parameters' bounds are region predicates (erased); a type
	// parameter keeps its predicate even when every bound is an (erased)
	// lifetime, as rustc allocates its HirIds.
	if !isType || len(bounds) == 0 {
		return nil
	}
	hbounds := lc.lowerParamBounds(bounds, itctx)
	paramSpan := ident.Span
	span := shrinkToHi(paramSpan)
	if colon.Ok {
		span = colon.Span
	}
	for _, b := range hbounds {
		if bs, ok := findAncestorInside(b.Span, parentSpan); ok {
			span = span.To(bs)
		}
	}
	hirId := lc.nextId()
	def := lc.localDefId(id)
	segId := lc.nextId()
	res := hir.DefRes(hir.Kind(base.DefTyParam), def)
	path := alloc(lc.a.NewPath(), hir.Path{Span: paramSpan, Res: res, Segments: lc.oneSegment(lc.pathSegment(ident, segId, res))})
	tyId := lc.nextId()
	bounded := lc.tyPath(tyId, paramSpan, alloc(lc.a.NewQPathResolved(), hir.QPathResolved{Path: path}))
	return alloc(lc.a.NewWherePredicate(), hir.WherePredicate{HirId: hirId, Span: span, Origin: origin, BoundedTy: bounded, Bounds: hbounds,
		HasLifetimeBounds: hasLifetimeBound(bounds)})
}

func (lc *loweringContext) lowerWherePredicate(pred *syntax.WherePredicate) *hir.WherePredicate {
	bp, ok := pred.Kind.(*syntax.WhereBoundPredicate)
	if !ok {
		return nil // region predicates are erased with lifetimes
	}
	hirId := lc.lowerNodeId(pred.ID)
	lc.lowerAttrs(hirId.Local, pred.Attrs)
	lc.lowerLifetimeBinder(bp.BoundGenericParams)
	bounded := lc.lowerTy(bp.BoundedTy, disallowed(posBound))
	bounds := lc.lowerParamBounds(bp.Bounds, disallowed(posBound))
	return alloc(lc.a.NewWherePredicate(), hir.WherePredicate{HirId: hirId, Span: pred.Span, Origin: hir.OriginWhereClause, BoundedTy: bounded, Bounds: bounds,
		HasLifetimeBounds: hasLifetimeBound(bp.Bounds)})
}

// lowerGenerics lowers generics around f, which lowers the item's other
// parts; universal `impl Trait` params and argument const params that f
// produces are appended (rustc's lower_generics).
func (lc *loweringContext) lowerGenerics(g *syntax.Generics, itctx implTraitContext, f func()) *hir.Generics {
	if len(lc.implTraitDefs) != 0 || len(lc.implTraitBounds) != 0 || len(lc.constDefs) != 0 {
		base.Bugf("lower: nested lower_generics")
	}
	var preds []*hir.WherePredicate
	for _, p := range g.Params {
		_, isType := p.Kind.(*syntax.GenericParamType)
		if wp := lc.lowerGenericBoundPredicate(p.Ident, p.ID, isType, p.Bounds, p.ColonSpan, g.Span, itctx,
			hir.OriginGenericParam); wp != nil {
			preds = append(preds, wp)
		}
	}
	for _, wp := range g.WhereClause.Predicates {
		if hp := lc.lowerWherePredicate(wp); hp != nil {
			preds = append(preds, hp)
		}
	}
	params := lc.lowerGenericParams(g.Params)
	out := alloc(lc.a.NewGenerics(), hir.Generics{
		HasWhereClausePredicates: len(g.WhereClause.Predicates) > 0,
		WhereClauseSpan:          g.WhereClause.Span,
		Span:                     g.Span,
		// Callers lowering fns and impls refine this.
		EarlyBoundLifetimes: len(explicitLifetimeParams(g)),
	})
	f()
	params = append(params, lc.constDefs...)
	lc.constDefs = nil
	params = append(params, lc.implTraitDefs...)
	lc.implTraitDefs = nil
	preds = append(preds, lc.implTraitBounds...)
	lc.implTraitBounds = nil
	out.Params = params
	out.Predicates = preds
	return out
}

// ---- pattern types ----

func (lc *loweringContext) lowerTyPat(p *syntax.TyPattern, baseType base.Span) *hir.TyPat {
	hirId := lc.lowerNodeId(p.ID)
	var kind hir.TyPatKind
	switch k := p.Kind.(type) {
	case *syntax.TyPatRange:
		var start, end *hir.ConstArg
		if k.Start != nil {
			start = lc.lowerAnonConstToConstArg(k.Start)
		} else {
			start = lc.lowerTyPatRangeEnd(p.ID, SyntheticPatTyRangeMin, middle.LangItemRangeMin, shrinkToLo(k.EndSpan), baseType)
		}
		if k.End != nil {
			if k.EndKind.IsIncluded() {
				end = lc.lowerAnonConstToConstArg(k.End)
			} else {
				end = lc.lowerExcludedRangeEnd(k.End)
			}
		} else {
			end = lc.lowerTyPatRangeEnd(p.ID, SyntheticPatTyRangeMax, middle.LangItemRangeMax, shrinkToHi(k.EndSpan), baseType)
		}
		kind = alloc(lc.a.NewTyPatRange(), hir.TyPatRange{Start: start, End: end})
	case *syntax.TyPatNotNull:
		kind = alloc(lc.a.NewTyPatNotNull(), hir.TyPatNotNull{})
	case *syntax.TyPatOr:
		pats := lc.a.SlicePTyPat(len(k.Pats))
		for i, q := range k.Pats {
			pats[i] = lc.lowerTyPat(q, baseType)
		}
		kind = alloc(lc.a.NewTyPatOr(), hir.TyPatOr{Pats: pats})
	}
	return alloc(lc.a.NewTyPat(), hir.TyPat{HirId: hirId, Kind: kind, Span: p.Span})
}

func (lc *loweringContext) lowerExcludedRangeEnd(e *syntax.AnonConst) *hir.ConstArg {
	sp := e.Value.Span
	unstable := lc.markSpanWithReason(base.DesugaringPatTyRange, sp)
	var ac *hir.AnonConst
	lc.withNewScopes(func() {
		def := lc.localDefId(e.ID)
		hirId := lc.lowerNodeId(e.ID)
		body := lc.lowerBody(func() ([]*hir.Param, *hir.Expr) {
			kind := alloc(lc.a.NewExprPath(), hir.ExprPath{QPath: lc.makeLangItemQPath(middle.LangItemRangeSub, unstable, nil)})
			fnDef := alloc(lc.a.NewExpr(), hir.Expr{HirId: lc.nextId(), Kind: kind, Span: sp})
			args := []*hir.Expr{lc.lowerExpr(e.Value)}
			return nil, alloc(lc.a.NewExpr(), hir.Expr{HirId: lc.nextId(), Kind: alloc(lc.a.NewExprCall(), hir.ExprCall{Fn: fnDef, Args: args}), Span: sp})
		})
		ac = alloc(lc.a.NewAnonConst(), hir.AnonConst{DefId: def, HirId: hirId, Body: body, Span: sp})
	})
	return alloc(lc.a.NewConstArg(), hir.ConstArg{HirId: lc.nextId(), Kind: alloc(lc.a.NewConstArgAnon(), hir.ConstArgAnon{Anon: ac}), Span: sp})
}

func (lc *loweringContext) lowerTyPatRangeEnd(patId syntax.NodeId, which SyntheticConst, item middle.LangItem, sp, baseType base.Span) *hir.ConstArg {
	def := lc.syntheticDefId(which, patId)
	hirId := lc.nextId()
	unstable := lc.markSpanWithReason(base.DesugaringPatTyRange, sp)
	bsp := baseType
	pathExpr := alloc(lc.a.NewExpr(), hir.Expr{HirId: lc.nextId(), Span: bsp})
	pathExpr.Kind = alloc(lc.a.NewExprPath(), hir.ExprPath{QPath: lc.makeLangItemQPath(item, unstable, nil)})
	var ct *hir.AnonConst
	lc.withNewScopes(func() {
		ct = alloc(lc.a.NewAnonConst(), hir.AnonConst{DefId: def, HirId: hirId, Body: lc.lowerBody(func() ([]*hir.Param, *hir.Expr) { return nil, pathExpr }), Span: bsp})
	})
	return alloc(lc.a.NewConstArg(), hir.ConstArg{Kind: alloc(lc.a.NewConstArgAnon(), hir.ConstArgAnon{Anon: ct}), HirId: lc.nextId(), Span: bsp})
}

// lowerRefLifetime records how a reference type's lifetime was written.
func lowerRefLifetime(l *syntax.Lifetime) hir.RefLifetime {
	switch {
	case l == nil:
		return hir.RefLifetime{Kind: hir.RefLtElided}
	case l.Ident.Name == syntax.KwUnderscoreLifetime:
		return hir.RefLifetime{Kind: hir.RefLtUnderscore}
	case l.Ident.Name == syntax.KwStaticLifetime:
		return hir.RefLifetime{Kind: hir.RefLtStatic}
	}
	return hir.RefLifetime{Kind: hir.RefLtNamed, Name: l.Ident}
}
