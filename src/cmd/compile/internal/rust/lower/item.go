package lower

import (
	"fmt"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/syntax"
)

// This file ports rustc_ast_lowering/src/item.rs.

func (lc *loweringContext) lowerMod(items []*syntax.Item, spans syntax.ModSpans) *hir.Mod {
	ids := make([]hir.ItemId, len(items))
	for i, it := range items {
		ids[i] = lc.lowerItemRef(it)
	}
	return alloc(lc.a.NewMod(), hir.Mod{Spans: hir.ModSpans{InnerSpan: spans.InnerSpan, InjectUseSpan: spans.InjectUseSpan}, ItemIds: ids})
}

func (lc *loweringContext) lowerItemRef(i *syntax.Item) hir.ItemId {
	return hir.ItemId{OwnerId: lc.localDefId(i.ID)}
}

func (lc *loweringContext) lowerItem(i *syntax.Item) *hir.Item {
	visSpan := i.Vis.Span
	attrs := lc.lowerAttrs(0, i.Attrs)
	kind := lc.lowerItemKind(i, attrs, visSpan)
	eii := false
	switch k := i.Kind.(type) {
	case *syntax.Fn:
		eii = k.EiiImpl != nil
	case *syntax.StaticItem:
		eii = k.EiiImpl != nil
	case *syntax.ItemMacroDef:
		eii = k.Def.EiiDeclaration != nil
	}
	return alloc(lc.a.NewItem(), hir.Item{OwnerId: lc.owner, Kind: kind, VisSpan: visSpan, Span: i.Span, Eii: eii})
}

// addTyAliasWhereClause merges the where clause after a type alias's type
// into its generics (rustc's add_ty_alias_where_clause).
func addTyAliasWhereClause(g syntax.Generics, after *syntax.WhereClause, preferFirst bool) syntax.Generics {
	preds := make([]*syntax.WherePredicate, 0, len(g.WhereClause.Predicates)+len(after.Predicates))
	preds = append(preds, g.WhereClause.Predicates...)
	preds = append(preds, after.Predicates...)
	type wc struct {
		has bool
		sp  base.Span
	}
	before, aft := wc{g.WhereClause.HasWhereToken, g.WhereClause.Span}, wc{after.HasWhereToken, after.Span}
	if !preferFirst {
		before, aft = aft, before
	}
	pick := aft
	if before.has || !aft.has {
		pick = before
	}
	g.WhereClause = syntax.WhereClause{HasWhereToken: pick.has, Predicates: preds, Span: pick.sp}
	return g
}

func (lc *loweringContext) lowerItemKind(i *syntax.Item, attrs []*syntax.Attribute, visSpan base.Span) hir.ItemKind {
	span := i.Span
	switch k := i.Kind.(type) {
	case *syntax.ItemExternCrate:
		return alloc(lc.a.NewItemExternCrate(), hir.ItemExternCrate{OrigName: k.OrigName, Ident: k.Ident})
	case *syntax.ItemUse:
		return lc.lowerUseTree(&k.Tree, i.ID, attrs)
	case *syntax.StaticItem:
		ty := lc.lowerTy(k.Ty, disallowed(posStaticTy))
		body := lc.lowerConstBody(span, lc.constInit(k.Expr, k.Lazy))
		lc.lowerDefineOpaque(k.DefineOpaque)
		return alloc(lc.a.NewItemStatic(), hir.ItemStatic{Mutbl: hir.Mutability(k.Mutability), Ident: k.Ident, Ty: ty, Body: body})
	case *syntax.ConstItem:
		var ty *hir.Ty
		var rhs *hir.ConstItemRhs
		g := lc.lowerGenerics(&k.Generics, disallowed(posGeneric), func() {
			ty = lc.lowerTy(k.Ty, disallowed(posConstTy))
			rhs = lc.lowerConstItemRhs(lc.constInit(k.Body, k.Lazy), span)
		})
		lc.lowerDefineOpaque(k.DefineOpaque)
		return alloc(lc.a.NewItemConst(), hir.ItemConst{Ident: k.Ident, Generics: g, Ty: ty, Rhs: rhs})
	case *syntax.ConstBlockItem:
		ty := lc.tyTup(base.Span{}, nil)
		bodyExpr := alloc(lc.a.NewExpr(), hir.Expr{HirId: lc.lowerNodeId(k.ID)})
		bodyExpr.Kind = alloc(lc.a.NewExprBlock(), hir.ExprBlock{Block: lc.lowerBlock(k.Block, false)})
		bodyExpr.Span = k.Span
		body := lc.recordBody(nil, bodyExpr)
		return alloc(lc.a.NewItemConst(), hir.ItemConst{
			Ident:    base.Ident{Name: syntax.KwUnderscore},
			Generics: hir.EmptyGenerics,
			Ty:       ty,
			Rhs:      alloc(lc.a.NewConstItemRhs(), hir.ConstItemRhs{Body: body}),
		})
	case *syntax.Fn:
		var out *hir.ItemFn
		fnBody := lc.fnBody(k)
		lc.withNewScopes(func() {
			marker := k.Sig.Header.CoroutineMarker
			bodyId := lc.lowerMaybeCoroutineBody(k.Sig.Span, span, hir.MakeOwnerHirId(lc.owner), k.Sig.Decl, marker,
				fnBody, attrs, k.Contract)
			var decl *hir.FnDecl
			g := lc.lowerGenerics(&k.Generics, universalCtx, func() {
				decl = lc.lowerFnDecl(k.Sig.Decl, i.ID, hir.MakeOwnerHirId(lc.owner), fnKindFn, marker, fnBody == nil)
			})
			g.EarlyBoundLifetimes = lc.earlyBoundFnLifetimes(&k.Generics, k.Sig.Decl, marker, false)
			sig := hir.FnSig{Decl: decl, Header: lc.lowerFnHeader(&k.Sig.Header, hir.Safe, attrs), Span: k.Sig.Span}
			lc.lowerDefineOpaque(k.DefineOpaque)
			out = alloc(lc.a.NewItemFn(), hir.ItemFn{Ident: k.Ident, Sig: sig, Generics: g, Body: bodyId, HasBody: fnBody != nil})
		})
		return out
	case *syntax.ItemMod:
		if !k.Loaded && !k.Inline {
			base.Bugf("lower: `mod %s;` was never loaded", k.Ident.Name)
		}
		return alloc(lc.a.NewItemMod(), hir.ItemMod{Ident: k.Ident, Mod: lc.lowerMod(k.Items, k.Spans)})
	case *syntax.ForeignMod:
		abi := hir.AbiC
		if k.Abi != nil {
			abi = lc.lowerAbi(k.Abi)
		}
		ids := make([]hir.ForeignItemId, len(k.Items))
		for j, fi := range k.Items {
			ids[j] = hir.ForeignItemId{OwnerId: lc.localDefId(fi.ID)}
		}
		return alloc(lc.a.NewItemForeignMod(), hir.ItemForeignMod{Abi: abi, Items: ids})
	case *syntax.InlineAsm:
		asm := lc.lowerInlineAsm(span, k)
		fake := lc.lowerBody(func() ([]*hir.Param, *hir.Expr) { return nil, lc.expr(span, asm) })
		return alloc(lc.a.NewItemGlobalAsm(), hir.ItemGlobalAsm{Asm: asm, FakeBody: fake})
	case *syntax.TyAlias:
		g0 := addTyAliasWhereClause(k.Generics, &k.AfterWhereClause, true)
		var ty *hir.Ty
		g := lc.lowerGenerics(&g0, disallowed(posGeneric), func() {
			if k.Ty == nil {
				base.Bugf("lower: type alias without type")
			}
			ty = lc.lowerTy(k.Ty, opaqueCtx(hir.OpaqueTyOrigin{Kind: hir.OriginTyAlias, Parent: lc.owner}))
		})
		return alloc(lc.a.NewItemTyAlias(), hir.ItemTyAlias{Ident: k.Ident, Generics: g, Ty: ty})
	case *syntax.ItemEnum:
		var variants []*hir.Variant
		g := lc.lowerGenerics(&k.Generics, disallowed(posGeneric), func() {
			variants = lc.a.SlicePVariant(len(k.Def.Variants))
			for j, v := range k.Def.Variants {
				variants[j] = lc.lowerVariant(v)
			}
		})
		return alloc(lc.a.NewItemEnum(), hir.ItemEnum{Ident: k.Ident, Generics: g, Def: hir.EnumDef{Variants: variants}})
	case *syntax.ItemStruct:
		var data *hir.VariantData
		g := lc.lowerGenerics(&k.Generics, disallowed(posGeneric), func() {
			data = lc.lowerVariantData(0, &k.Data)
		})
		return alloc(lc.a.NewItemStruct(), hir.ItemStruct{Ident: k.Ident, Generics: g, Data: data})
	case *syntax.ItemUnion:
		var data *hir.VariantData
		g := lc.lowerGenerics(&k.Generics, disallowed(posGeneric), func() {
			data = lc.lowerVariantData(0, &k.Data)
		})
		return alloc(lc.a.NewItemUnion(), hir.ItemUnion{Ident: k.Ident, Generics: g, Data: data})
	case *syntax.Impl:
		var ofTrait *hir.TraitImplHeader
		var selfTy *hir.Ty
		g := lc.lowerGenerics(&k.Generics, universalCtx, func() {
			if k.OfTrait != nil {
				ofTrait = lc.lowerTraitImplHeader(k.OfTrait)
			}
			selfTy = lc.lowerTy(k.SelfTy, disallowed(posImplSelf))
		})
		g.EarlyBoundLifetimes += implHeaderFreshLifetimes(k)
		items := lc.a.SliceImplItemId(len(k.Items))
		for j, it := range k.Items {
			items[j] = hir.ImplItemId{OwnerId: lc.localDefId(it.ID)}
		}
		return alloc(lc.a.NewImpl(), hir.Impl{Generics: g, OfTrait: ofTrait, SelfTy: selfTy, Items: items, Constness: lowerConstness(attrs, k.Constness)})
	case *syntax.Trait:
		constness := lowerConstness(attrs, k.Constness)
		restr := lc.lowerRestrictionKind(&k.ImplRestriction.Kind, k.ImplRestriction.Span)
		var bounds []*hir.PolyTraitRef
		var items []hir.TraitItemId
		var safety hir.Safety
		g := lc.lowerGenerics(&k.Generics, disallowed(posGeneric), func() {
			bounds = lc.lowerParamBounds(k.Bounds, disallowed(posBound))
			items = make([]hir.TraitItemId, len(k.Items))
			for j, it := range k.Items {
				items[j] = hir.TraitItemId{OwnerId: lc.localDefId(it.ID)}
			}
			safety = lowerSafety(k.Safety, hir.Safe)
		})
		isAuto := hir.IsAutoNo
		if k.IsAuto {
			isAuto = hir.IsAutoYes
		}
		return alloc(lc.a.NewItemTrait(), hir.ItemTrait{ImplRestriction: restr, Constness: constness, IsAuto: isAuto, Safety: safety,
			Ident: k.Ident, Generics: g, Bounds: bounds, Items: items})
	case *syntax.TraitAlias:
		constness := lowerConstness(attrs, k.Constness)
		var bounds []*hir.PolyTraitRef
		g := lc.lowerGenerics(&k.Generics, disallowed(posGeneric), func() {
			bounds = lc.lowerParamBounds(k.Bounds, disallowed(posBound))
		})
		return alloc(lc.a.NewItemTraitAlias(), hir.ItemTraitAlias{Constness: constness, Ident: k.Ident, Generics: g, Bounds: bounds})
	case *syntax.ItemMacroDef:
		d := lc.tcx.DefData(lc.owner)
		if d.Kind != base.DefMacro {
			base.Bugf("lower: macro item %v has DefKind %v", lc.owner, d.Kind)
		}
		def := k.Def
		def.EiiDeclaration = nil
		return alloc(lc.a.NewItemMacro(), hir.ItemMacro{Ident: k.Ident, Def: &def, Kinds: hir.MacroKindsOf(d.MacroKind)})
	case *syntax.Delegation:
		base.Unsupportedf(span, "delegation items (`reuse`)")
	case *syntax.TestBinderConstraints:
		base.Unsupportedf(span, "`rustc_test_binder` items")
	case *syntax.MacCall, *syntax.DelegationMac:
		base.Bugf("lower: macros should have been expanded by now")
	}
	base.Bugf("lower: unknown item kind %T", i.Kind)
	return nil
}

// lowerUseTree lowers a use tree; nested trees stay in the same owner with
// their own HirIds and DefIds.
func (lc *loweringContext) lowerUseTree(tree *syntax.UseTree, id syntax.NodeId, attrs []*syntax.Attribute) *hir.UseTree {
	switch tree.Kind {
	case syntax.UseTreeSimple:
		ident := tree.Ident()
		path := tree.Prefix
		if n := len(path.Segments); n > 1 && path.Segments[n-1].Ident.Name == syntax.KwSelfLower {
			path.Segments = path.Segments[:n-1]
			if tree.Rename.Name == "" {
				ident = path.Segments[n-2].Ident
			}
		}
		res := lc.lowerImportRes(id)
		up := lc.lowerUsePath(res, &path, paramExplicit)
		return alloc(lc.a.NewUseTree(), hir.UseTree{Prefix: up, Kind: hir.UseSingle, Ident: ident})
	case syntax.UseTreeGlob:
		res := lc.lowerRes(lc.expectFullRes(id)).InNamespace()
		up := lc.lowerUsePath(res, &tree.Prefix, paramExplicit)
		return alloc(lc.a.NewUseTree(), hir.UseTree{Prefix: up, Kind: hir.UseGlob})
	}
	res := lc.lowerRes(lc.expectFullRes(id)).InNamespace()
	prefix := lc.lowerUsePath(res, &tree.Prefix, paramExplicit)
	nested := make([]hir.NestedUseTree, len(tree.Nested))
	for j := range tree.Nested {
		n := &tree.Nested[j]
		hirId := lc.lowerNodeId(n.ID)
		def := lc.localDefId(n.ID)
		if len(attrs) != 0 {
			lc.setAttrs(hirId.Local, attrs)
		}
		nested[j] = hir.NestedUseTree{Tree: lc.lowerUseTree(&n.Tree, n.ID, attrs), HirId: hirId, DefId: def}
	}
	return alloc(lc.a.NewUseTree(), hir.UseTree{Prefix: prefix, Kind: hir.UseNested, Nested: nested})
}

func (lc *loweringContext) lowerForeignItem(i *syntax.ForeignItem) *hir.ForeignItem {
	hirId := hir.MakeOwnerHirId(lc.owner)
	attrs := lc.lowerAttrs(0, i.Attrs)
	var ident base.Ident
	var kind hir.ForeignItemKind
	switch k := i.Kind.(type) {
	case *syntax.Fn:
		var decl *hir.FnDecl
		var idents []*base.Ident
		g := lc.lowerGenerics(&k.Generics, universalCtx, func() {
			decl = lc.lowerFnDecl(k.Sig.Decl, i.ID, hirId, fnKindExternFn, nil, true)
			idents = lowerFnParamsToIdents(k.Sig.Decl)
		})
		g.EarlyBoundLifetimes = lc.earlyBoundFnLifetimes(&k.Generics, k.Sig.Decl, nil, false)
		header := lc.lowerFnHeader(&k.Sig.Header, hir.Unsafe, attrs)
		ident = k.Ident
		kind = alloc(lc.a.NewForeignItemFn(), hir.ForeignItemFn{Sig: hir.FnSig{Header: header, Decl: decl, Span: k.Sig.Span}, ParamIdents: idents, Generics: g})
	case *syntax.StaticItem:
		ty := lc.lowerTy(k.Ty, disallowed(posStaticTy))
		ident = k.Ident
		kind = alloc(lc.a.NewForeignItemStatic(), hir.ForeignItemStatic{Ty: ty, Mutbl: hir.Mutability(k.Mutability), Safety: lowerSafety(k.Safety, hir.Unsafe)})
	case *syntax.TyAlias:
		ident = k.Ident
		kind = alloc(lc.a.NewForeignItemType(), hir.ForeignItemType{})
	default:
		base.Bugf("lower: unexpected foreign item kind %T", i.Kind)
	}
	return alloc(lc.a.NewForeignItem(), hir.ForeignItem{OwnerId: lc.owner, Ident: ident, Kind: kind, VisSpan: i.Vis.Span, Span: i.Span})
}

func (lc *loweringContext) lowerVariant(v *syntax.Variant) *hir.Variant {
	hirId := lc.lowerNodeId(v.ID)
	lc.lowerAttrs(hirId.Local, v.Attrs)
	out := alloc(lc.a.NewVariant(), hir.Variant{HirId: hirId, DefId: lc.localDefId(v.ID)})
	out.Data = lc.lowerVariantData(hirId.Local, &v.Data)
	if v.DisrExpr != nil {
		out.DisrExpr = lc.lowerAnonConstToAnonConst(v.DisrExpr, v.DisrExpr.Value.Span)
	}
	out.Ident = v.Ident
	out.Span = v.Span
	return out
}

func (lc *loweringContext) lowerVariantData(parent hir.ItemLocalId, vd *syntax.VariantData) *hir.VariantData {
	switch vd.Kind {
	case syntax.VariantStruct:
		fields := lc.a.SlicePFieldDef(len(vd.Fields))
		for j, f := range vd.Fields {
			fields[j] = lc.lowerFieldDef(j, f)
		}
		return alloc(lc.a.NewVariantData(), hir.VariantData{Kind: hir.VariantStruct, Fields: fields})
	case syntax.VariantTuple:
		ctorId := lc.lowerNodeId(vd.CtorID)
		lc.aliasAttrs(ctorId.Local, parent)
		fields := lc.a.SlicePFieldDef(len(vd.Fields))
		for j, f := range vd.Fields {
			fields[j] = lc.lowerFieldDef(j, f)
		}
		return alloc(lc.a.NewVariantData(), hir.VariantData{Kind: hir.VariantTuple, Fields: fields, CtorId: ctorId, CtorDef: lc.localDefId(vd.CtorID)})
	}
	ctorId := lc.lowerNodeId(vd.CtorID)
	lc.aliasAttrs(ctorId.Local, parent)
	return alloc(lc.a.NewVariantData(), hir.VariantData{Kind: hir.VariantUnit, CtorId: ctorId, CtorDef: lc.localDefId(vd.CtorID)})
}

func (lc *loweringContext) lowerFieldDef(index int, f *syntax.FieldDef) *hir.FieldDef {
	ty := lc.lowerTy(f.Ty, disallowed(posFieldTy))
	hirId := lc.lowerNodeId(f.ID)
	lc.lowerAttrs(hirId.Local, f.Attrs)
	out := alloc(lc.a.NewFieldDef(), hir.FieldDef{Span: f.Span, HirId: hirId, DefId: lc.localDefId(f.ID), VisSpan: f.Vis.Span, Ty: ty, Safety: hir.Safe})
	if f.Ident.Name != "" {
		out.Ident = f.Ident
	} else {
		out.Ident = base.Ident{Name: fmt.Sprint(index), Span: f.Span}
	}
	if f.Extras != nil {
		out.MutRestriction = lc.lowerRestrictionKind(&f.Extras.MutRestriction.Kind, f.Extras.MutRestriction.Span)
		if f.Extras.Default != nil {
			out.Default = lc.lowerAnonConstToAnonConst(f.Extras.Default, f.Extras.Default.Value.Span)
		}
		out.Safety = lowerSafety(f.Extras.Safety, hir.Safe)
	}
	return out
}

func (lc *loweringContext) lowerTraitItem(i *syntax.AssocItem) *hir.TraitItem {
	hirId := hir.MakeOwnerHirId(lc.owner)
	attrs := lc.lowerAttrs(0, i.Attrs)
	var ident base.Ident
	var g *hir.Generics
	var kind hir.TraitItemKind
	var hasValue bool
	var defaultness syntax.Defaultness
	switch k := i.Kind.(type) {
	case *syntax.ConstItem:
		defaultness = k.Defaultness
		init := lc.constInit(k.Body, k.Lazy)
		g = lc.lowerGenerics(&k.Generics, disallowed(posGeneric), func() {
			ty := lc.lowerTy(k.Ty, disallowed(posConstTy))
			var rhs *hir.ConstItemRhs
			if init != nil {
				rhs = lc.lowerConstItemRhs(init, i.Span)
			}
			kind = alloc(lc.a.NewTraitItemConst(), hir.TraitItemConst{Ty: ty, Rhs: rhs})
		})
		if k.DefineOpaque != nil && init != nil {
			lc.lowerDefineOpaque(k.DefineOpaque)
		}
		ident, hasValue = k.Ident, init != nil
	case *syntax.Fn:
		defaultness = k.Defaultness
		marker := k.Sig.Header.CoroutineMarker
		fnBody := lc.fnBody(k)
		if fnBody == nil {
			idents := lowerFnParamsToIdents(k.Sig.Decl)
			var sig hir.FnSig
			g, sig = lc.lowerMethodSig(&k.Generics, &k.Sig, i.ID, hirId, fnKindTrait, marker, attrs, true)
			kind = alloc(lc.a.NewTraitItemFn(), hir.TraitItemFn{Sig: sig, Trait: hir.TraitFn{ParamIdents: idents}})
			ident = k.Ident
		} else {
			bodyId := lc.lowerMaybeCoroutineBody(k.Sig.Span, i.Span, hirId, k.Sig.Decl, marker, fnBody, attrs, k.Contract)
			var sig hir.FnSig
			g, sig = lc.lowerMethodSig(&k.Generics, &k.Sig, i.ID, hirId, fnKindTrait, marker, attrs, false)
			lc.lowerDefineOpaque(k.DefineOpaque)
			kind = alloc(lc.a.NewTraitItemFn(), hir.TraitItemFn{Sig: sig, Trait: hir.TraitFn{Provided: true, Body: bodyId}})
			ident, hasValue = k.Ident, true
		}
	case *syntax.TyAlias:
		defaultness = k.Defaultness
		g0 := addTyAliasWhereClause(k.Generics, &k.AfterWhereClause, false)
		g = lc.lowerGenerics(&g0, disallowed(posGeneric), func() {
			var ty *hir.Ty
			if k.Ty != nil {
				ty = lc.lowerTy(k.Ty, disallowed(posAssocTy))
			}
			kind = alloc(lc.a.NewTraitItemType(), hir.TraitItemType{Bounds: lc.lowerParamBounds(k.Bounds, disallowed(posGeneric)), Default: ty})
		})
		ident, hasValue = k.Ident, k.Ty != nil
	case *syntax.Delegation:
		base.Unsupportedf(i.Span, "delegation items (`reuse`)")
	default:
		base.Bugf("lower: macros should have been expanded by now")
	}
	if _, isFn := i.Kind.(*syntax.Fn); defaultness.Kind == syntax.DefaultnessFinal && !isFn {
		defaultness.Kind = syntax.DefaultnessImplicit
	}
	implicit := hir.DefaultnessDefault
	if hasValue {
		implicit = hir.DefaultnessDefaultWithValue
	}
	d := lowerDefaultness(defaultness, hasValue, implicit)
	return alloc(lc.a.NewTraitItem(), hir.TraitItem{OwnerId: lc.owner, Ident: ident, Generics: g, Kind: kind, Span: i.Span, Defaultness: d})
}

func (lc *loweringContext) lowerTraitImplHeader(h *syntax.TraitImplHeader) *hir.TraitImplHeader {
	safety := lowerSafety(h.Safety, hir.Safe)
	pol := hir.ImplPositive
	if h.Polarity.Negative {
		pol = hir.ImplNegative
	}
	d := lowerDefaultness(h.Defaultness, true, hir.DefaultnessFinal)
	tr := lc.lowerTraitRef(syntax.TraitBoundModifiers{}, &h.TraitRef, disallowed(posTrait))
	out := alloc(lc.a.NewTraitImplHeader(), hir.TraitImplHeader{Safety: safety, Polarity: pol, Defaultness: d, TraitRef: tr})
	if h.Defaultness.Kind != syntax.DefaultnessImplicit {
		out.DefaultnessSpan = h.Defaultness.Span
	}
	return out
}

func (lc *loweringContext) lowerImplItem(i *syntax.AssocItem) *hir.ImplItem {
	hirId := hir.MakeOwnerHirId(lc.owner)
	inTraitImpl := lc.tcx.IsTraitImpl(lc.tcx.Parent(lc.owner))
	var defaultness syntax.Defaultness
	switch k := i.Kind.(type) {
	case *syntax.ConstItem:
		defaultness = k.Defaultness
	case *syntax.Fn:
		defaultness = k.Defaultness
	case *syntax.TyAlias:
		defaultness = k.Defaultness
	}
	d := lowerDefaultness(defaultness, true, hir.DefaultnessFinal)
	attrs := lc.lowerAttrs(0, i.Attrs)
	var ident base.Ident
	var g *hir.Generics
	var kind hir.ImplItemKind
	switch k := i.Kind.(type) {
	case *syntax.ConstItem:
		ident = k.Ident
		g = lc.lowerGenerics(&k.Generics, disallowed(posGeneric), func() {
			ty := lc.lowerTy(k.Ty, disallowed(posConstTy))
			lc.lowerDefineOpaque(k.DefineOpaque)
			kind = alloc(lc.a.NewImplItemConst(), hir.ImplItemConst{Ty: ty, Rhs: lc.lowerConstItemRhs(lc.constInit(k.Body, k.Lazy), i.Span)})
		})
	case *syntax.Fn:
		marker := k.Sig.Header.CoroutineMarker
		fnBody := lc.fnBody(k)
		bodyId := lc.lowerMaybeCoroutineBody(k.Sig.Span, i.Span, hirId, k.Sig.Decl, marker, fnBody, attrs, k.Contract)
		fk := fnKindInherent
		if inTraitImpl {
			fk = fnKindImpl
		}
		var sig hir.FnSig
		g, sig = lc.lowerMethodSig(&k.Generics, &k.Sig, i.ID, hirId, fk, marker, attrs, fnBody == nil)
		lc.lowerDefineOpaque(k.DefineOpaque)
		ident = k.Ident
		kind = alloc(lc.a.NewImplItemFn(), hir.ImplItemFn{Sig: sig, Body: bodyId})
	case *syntax.TyAlias:
		ident = k.Ident
		g0 := addTyAliasWhereClause(k.Generics, &k.AfterWhereClause, false)
		g = lc.lowerGenerics(&g0, disallowed(posGeneric), func() {
			if k.Ty == nil {
				base.Bugf("lower: associated type without type in impl")
			}
			kind = alloc(lc.a.NewImplItemType(), hir.ImplItemType{Ty: lc.lowerTy(k.Ty, opaqueCtx(hir.OpaqueTyOrigin{Kind: hir.OriginTyAlias, Parent: lc.owner, InAssocTy: true}))})
		})
	case *syntax.Delegation:
		base.Unsupportedf(i.Span, "delegation items (`reuse`)")
	default:
		base.Bugf("lower: macros should have been expanded by now")
	}
	var implKind hir.ImplItemImplKind
	if inTraitImpl {
		r := lc.expectFullRes(i.ID)
		ti, ok := r.R.OptDefId()
		if !ok {
			base.Bugf("lower: could not resolve trait item being implemented by %s", ident.Name)
		}
		if f, isFn := i.Kind.(*syntax.Fn); isFn && isPinDropSugar(f) {
			ident = base.Ident{Name: "pin_drop", Span: ident.Span}
		}
		implKind = hir.ImplItemImplKind{Trait: true, Defaultness: d, TraitItemDefId: ti}
	} else {
		implKind = hir.ImplItemImplKind{VisSpan: i.Vis.Span}
	}
	return alloc(lc.a.NewImplItem(), hir.ImplItem{OwnerId: lc.owner, Ident: ident, Generics: g, ImplKind: implKind, Kind: kind, Span: i.Span})
}

// isPinDropSugar reports whether f is `fn drop(&pin mut self)` (rustc's
// Fn::is_pin_drop_sugar).
func isPinDropSugar(f *syntax.Fn) bool {
	if f.Ident.Name != "drop" || len(f.Sig.Decl.Inputs) != 1 {
		return false
	}
	es, ok := f.Sig.Decl.Inputs[0].ToSelf()
	return ok && es.Kind == syntax.SelfPinned && es.Mut == syntax.MutMut
}

func lowerDefaultness(d syntax.Defaultness, hasValue bool, implicit hir.Defaultness) hir.Defaultness {
	switch d.Kind {
	case syntax.DefaultnessDefault:
		if hasValue {
			return hir.DefaultnessDefaultWithValue
		}
		return hir.DefaultnessDefault
	case syntax.DefaultnessFinal:
		return hir.DefaultnessFinal
	}
	return implicit
}

func (lc *loweringContext) lowerMethodSig(g *syntax.Generics, sig *syntax.FnSig, nodeId syntax.NodeId, hirId hir.HirId,
	kind fnDeclKind, marker *syntax.CoroutineMarker, attrs []*syntax.Attribute, discard bool) (*hir.Generics, hir.FnSig) {
	header := lc.lowerFnHeader(&sig.Header, hir.Safe, attrs)
	var decl *hir.FnDecl
	hg := lc.lowerGenerics(g, universalCtx, func() {
		decl = lc.lowerFnDecl(sig.Decl, nodeId, hirId, kind, marker, discard)
	})
	hg.EarlyBoundLifetimes = lc.earlyBoundFnLifetimes(g, sig.Decl, marker, kind == fnKindTrait || kind == fnKindImpl)
	return hg, hir.FnSig{Header: header, Decl: decl, Span: sig.Span}
}

func (lc *loweringContext) lowerFnHeader(h *syntax.FnHeader, defaultSafety hir.Safety, attrs []*syntax.Attribute) hir.FnHeader {
	var async hir.IsAsync
	if m := h.CoroutineMarker; m != nil && m.Kind == syntax.CoroutineAsync {
		async = hir.IsAsync{Async: true, Span: m.Span}
	}
	safety := lowerSafety(h.Safety, defaultSafety)
	hs := hir.HeaderSafety{Safety: safety}
	if hasAttr(attrs, "target_feature") && safety.IsSafe() {
		hs = hir.HeaderSafety{SafeTargetFeatures: true}
	}
	return hir.FnHeader{Safety: hs, Asyncness: async, Constness: lowerConstness(attrs, h.Constness), Abi: lc.lowerExtern(h.Ext)}
}

func (lc *loweringContext) lowerAbi(s *syntax.StrLit) hir.ExternAbi {
	abi, ok := hir.ParseExternAbi(s.SymbolUnescaped)
	if !ok {
		base.Bugf("invalid ABI: found `%s`", s.SymbolUnescaped)
	}
	return abi
}

func (lc *loweringContext) lowerExtern(e syntax.Extern) hir.ExternAbi {
	switch e.Kind {
	case syntax.ExternImplicit:
		return hir.AbiC
	case syntax.ExternExplicit:
		return lc.lowerAbi(&e.Abi)
	}
	return hir.AbiRust
}

// lowerConstness lowers `const` and the `#[rustc_comptime]` attribute.
func lowerConstness(attrs []*syntax.Attribute, c syntax.Const) hir.Constness {
	if hasAttr(attrs, "rustc_comptime") && !c.Yes {
		return hir.ConstnessAlways
	}
	if c.Yes {
		return hir.ConstnessConst
	}
	return hir.ConstnessNot
}

func lowerSafety(s syntax.Safety, def hir.Safety) hir.Safety {
	switch s.Kind {
	case syntax.SafetyUnsafe:
		return hir.Unsafe
	case syntax.SafetySafe:
		return hir.Safe
	}
	return def
}

func (lc *loweringContext) lowerRestrictionKind(r *syntax.RestrictionKind, sp base.Span) *hir.Restriction {
	if !r.Restricted {
		return nil
	}
	res, ok := lc.fullRes(r.ID)
	did, isDef := res.R.OptDefId()
	if !ok || !isDef {
		base.Bugf("lower: unresolved restriction path")
	}
	segs := lc.a.SlicePPathSegment(len(r.Path.Segments))
	for j := range r.Path.Segments {
		segs[j] = lc.lowerPathSegment(r.Path.Span, &r.Path.Segments[j], paramExplicit, argsErr, disallowed(posPath), false)
	}
	return alloc(lc.a.NewRestriction(), hir.Restriction{Module: did, Segments: segs, Span: sp})
}

func (lc *loweringContext) lowerDefineOpaque(paths []syntax.OpaquePath) {
	if paths == nil {
		return
	}
	out := []hir.DefinedOpaque{}
	for _, p := range paths {
		r, ok := lc.fullRes(p.ID)
		did, isDef := r.R.OptDefId()
		if !ok || !isDef {
			base.Bugf("lower: unresolved `define_opaque` path")
		}
		out = append(out, hir.DefinedOpaque{Span: p.Path.Span, DefId: did})
	}
	lc.defineOpaque = out
}

// ---- bodies ----

func (lc *loweringContext) recordBody(params []*hir.Param, value *hir.Expr) hir.BodyId {
	b := alloc(lc.a.NewBody(), hir.Body{Params: params, Value: value})
	lc.bodies = append(lc.bodies, b)
	return b.Id()
}

// lowerBody lowers a body with fresh coroutine/task-context state.
func (lc *loweringContext) lowerBody(f func() ([]*hir.Param, *hir.Expr)) hir.BodyId {
	prevKind := lc.coroutineKind
	lc.coroutineKind = nil
	prevTask := lc.taskContext
	lc.taskContext = nil
	params, value := f()
	id := lc.recordBody(params, value)
	lc.taskContext = prevTask
	lc.coroutineKind = prevKind
	return id
}

func (lc *loweringContext) lowerParam(p *syntax.Param) *hir.Param {
	hirId := lc.lowerNodeId(p.ID)
	lc.lowerAttrs(hirId.Local, p.Attrs)
	return alloc(lc.a.NewParam(), hir.Param{HirId: hirId, Pat: lc.lowerPat(p.Pat), TySpan: p.Ty.Span, Span: p.Span})
}

func (lc *loweringContext) lowerFnBody(decl *syntax.FnDecl, contract *syntax.FnContract, body func() *hir.Expr) hir.BodyId {
	return lc.lowerBody(func() ([]*hir.Param, *hir.Expr) {
		var params []*hir.Param
		if len(decl.Inputs) > 0 {
			params = lc.a.SlicePParam(len(decl.Inputs))[:0]
		}
		for _, p := range decl.Inputs {
			if _, ok := p.ConstParamIdent(); ok {
				continue
			}
			params = append(params, lc.lowerParam(p))
		}
		if contract != nil {
			return params, lc.lowerContract(body, contract)
		}
		return params, body()
	})
}

func (lc *loweringContext) lowerConstBody(sp base.Span, e *syntax.Expr) hir.BodyId {
	return lc.lowerBody(func() ([]*hir.Param, *hir.Expr) {
		if e == nil {
			base.Bugf("lower: missing const body")
		}
		return nil, lc.lowerExpr(e)
	})
}

// lowerMaybeCoroutineBody lowers a fn body, wrapping async/gen fn bodies
// in their coroutine.
func (lc *loweringContext) lowerMaybeCoroutineBody(fnDeclSpan, span base.Span, fnId hir.HirId, decl *syntax.FnDecl,
	marker *syntax.CoroutineMarker, body *syntax.Block, attrs []*syntax.Attribute, contract *syntax.FnContract) hir.BodyId {
	if body == nil {
		return lc.lowerFnBody(decl, contract, func() *hir.Expr {
			if hasAttr(attrs, "rustc_intrinsic") {
				blk := alloc(lc.a.NewBlock(), hir.Block{HirId: lc.nextId(), Span: span})
				return alloc(lc.a.NewExpr(), hir.Expr{HirId: lc.nextId(), Kind: alloc(lc.a.NewExprLoop(), hir.ExprLoop{Body: blk, Source: hir.LoopLoop, Span: span}), Span: span})
			}
			return lc.expr(span, alloc(lc.a.NewExprErr(), hir.ExprErr{}))
		})
	}
	if marker == nil {
		return lc.lowerFnBody(decl, contract, func() *hir.Expr { return lc.lowerBlockExpr(body) })
	}
	// Contracts on async fns are ignored, as in rustc.
	return lc.lowerBody(func() ([]*hir.Param, *hir.Expr) {
		params, e := lc.lowerCoroutineBodyWithMovedArguments(decl, func() *hir.Expr { return lc.lowerBlockExpr(body) },
			fnDeclSpan, body.Span, marker, hir.CoroutineSourceFn)
		lc.maybeForwardTrackCaller(fnId, e.HirId)
		return params, e
	})
}

// lowerCoroutineBodyWithMovedArguments moves the arguments of an async/gen
// fn or closure into the coroutine body so that they are captured and
// dropped in order.
func (lc *loweringContext) lowerCoroutineBodyWithMovedArguments(decl *syntax.FnDecl, lowerBody func() *hir.Expr,
	fnDeclSpan, bodySpan base.Span, marker *syntax.CoroutineMarker, source hir.CoroutineSource) ([]*hir.Param, *hir.Expr) {
	var params []*hir.Param
	var stmts []*hir.Stmt
	index := 0
	for _, p := range decl.Inputs {
		if _, ok := p.ConstParamIdent(); ok {
			continue
		}
		param := lc.lowerParam(p)
		sp := param.Pat.Span
		var ident base.Ident
		simple := false
		switch k := param.Pat.Kind.(type) {
		case *hir.PatBinding:
			ident = k.Ident
			simple = !k.Mode.ByRef.Yes
		case *hir.PatWild:
			ident = base.Ident{Name: syntax.KwUnderscore}
		default:
			ident = base.Ident{Name: fmt.Sprintf("__arg%d", index)}
		}
		index++
		desugared := lc.markSpanWithReason(base.DesugaringAsync, sp)
		stmtAttrs := lc.attrs[param.HirId.Local]
		newPat, newId := lc.patIdent(desugared, ident)
		newParam := alloc(lc.a.NewParam(), hir.Param{HirId: param.HirId, Pat: newPat, TySpan: param.TySpan, Span: param.Span})
		if simple {
			e := lc.exprIdent(desugared, ident, newId)
			stmts = append(stmts, lc.stmtLetPat(stmtAttrs, desugared, e, param.Pat, hir.LocalAsyncFn))
		} else {
			movePat, moveId := lc.patIdentBindingMode(desugared, ident, hir.BindingMut)
			moveExpr := lc.exprIdent(desugared, ident, newId)
			moveStmt := lc.stmtLetPat(nil, desugared, moveExpr, movePat, hir.LocalAsyncFn)
			patExpr := lc.exprIdent(desugared, ident, moveId)
			patStmt := lc.stmtLetPat(stmtAttrs, desugared, patExpr, param.Pat, hir.LocalAsyncFn)
			stmts = append(stmts, moveStmt, patStmt)
		}
		params = append(params, newParam)
	}
	mkBody := func() *hir.Expr {
		user := lowerBody()
		desugared := lc.markSpanWithReason(base.DesugaringAsync, user.Span)
		user = lc.exprDropTemps(desugared, user)
		blk := lc.blockAll(desugared, stmts, user)
		return lc.exprBlock(blk)
	}
	var desugaring hir.CoroutineDesugaring
	switch marker.Kind {
	case syntax.CoroutineAsync:
		desugaring = hir.DesugaringAsync
	case syntax.CoroutineGen:
		desugaring = hir.DesugaringGen
	default:
		desugaring = hir.DesugaringAsyncGen
	}
	kind := lc.makeDesugaredCoroutineExpr(hir.CaptureByRef, marker.ClosureID, nil, fnDeclSpan, bodySpan, desugaring, source, mkBody)
	e := alloc(lc.a.NewExpr(), hir.Expr{HirId: lc.lowerNodeId(marker.ClosureID), Kind: kind, Span: bodySpan})
	return params, e
}

// maybeForwardTrackCaller copies `#[track_caller]` from an async fn or
// closure to its coroutine when `async_fn_track_caller` is enabled.
func (lc *loweringContext) maybeForwardTrackCaller(outer, inner hir.HirId) {
	if !lc.feature("async_fn_track_caller") {
		return
	}
	if a := findAttr(lc.attrs[outer.Local], "track_caller"); a != nil {
		lc.setAttrs(inner.Local, []*syntax.Attribute{a})
	}
}
