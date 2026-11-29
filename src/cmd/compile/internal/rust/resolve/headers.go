package resolve

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/syntax"
	"cmd/compile/internal/rust/ty"
)

// Providers of impl_headers and assoc_item_header: header-level facts of
// impls and associated items taken from the AST and the isolated
// resolution of header paths, so that computing impl indexes and
// associated items never lowers whole owners.

// implHeaders returns every impl of the crate in hir_crate_items order
// (rustc's trait_impls insertion order: the expanded crate's item walk).
func (r *Resolver) implHeaders(tcx *middle.Ctxt) []middle.ImplHeader {
	out := make([]middle.ImplHeader, 0, len(r.implDefs))
	for _, impl := range r.freeItemsOrder(tcx) {
		if tcx.DefKind(impl) != base.DefImpl {
			continue
		}
		h := middle.ImplHeader{Impl: impl, Trait: base.NoDef}
		if tr, ok := r.ImplTraitDefId(tcx, impl); ok {
			h.Trait = tr
		}
		h.SelfTyKind, h.SelfTy = r.implSelfTy(tcx, impl)
		out = append(out, h)
	}
	return out
}

// implSelfTy simplifies an impl's self type from its syntax and the
// resolution of its head path, as ty.SimplifyType(type_of(impl),
// TreatParamsInstantiateWithInfer) would; ImplSelfTyUnknown when only
// type_of can tell.
func (r *Resolver) implSelfTy(tcx *middle.Ctxt, impl base.DefId) (middle.ImplSelfTyKind, ty.SimplifiedType) {
	k := r.Owner(impl).Item.Kind.(*syntax.Impl)
	simp := func(s ty.SimplifiedType) (middle.ImplSelfTyKind, ty.SimplifiedType) {
		return middle.ImplSelfTySimplified, s
	}
	switch t := k.SelfTy.Kind.(type) {
	case *syntax.TyRef:
		return simp(ty.SimplifiedType{Kind: ty.SimpRef, Sub: uint8(mutability(t.Mut))})
	case *syntax.TyPtr:
		return simp(ty.SimplifiedType{Kind: ty.SimpPtr, Sub: uint8(mutability(t.Mut))})
	case *syntax.TyArray:
		return simp(ty.SimplifiedType{Kind: ty.SimpArray})
	case *syntax.TySlice:
		return simp(ty.SimplifiedType{Kind: ty.SimpSlice})
	case *syntax.TyTup:
		return simp(ty.SimplifiedType{Kind: ty.SimpTuple, N: len(t.Elems)})
	case *syntax.TyNever:
		return simp(ty.SimplifiedType{Kind: ty.SimpNever})
	case *syntax.FnPtrTy:
		n := len(t.Decl.Inputs)
		if n > 0 {
			// rustc's FnSig inputs exclude the C-variadic `...`.
			if _, ok := t.Decl.Inputs[n-1].Ty.Kind.(*syntax.TyCVarArgs); ok {
				n--
			}
		}
		return simp(ty.SimplifiedType{Kind: ty.SimpFunction, N: n})
	case *syntax.TyPath:
		if t.QSelf != nil {
			return middle.ImplSelfTyUnknown, ty.SimplifiedType{}
		}
		pr, ok := r.ImplSelfTyHeadRes(tcx, impl)
		if !ok || pr.UnresolvedSegments != 0 {
			return middle.ImplSelfTyUnknown, ty.SimplifiedType{}
		}
		res := pr.Base.R
		switch res.Kind {
		case hir.ResPrimTy:
			return simp(simplifyPrim(res.Prim))
		case hir.ResDef:
			switch res.Def.Tag {
			case base.DefStruct, base.DefEnum, base.DefUnion:
				return simp(ty.SimplifiedType{Kind: ty.SimpAdt, Def: res.DefId})
			case base.DefForeignTy:
				return simp(ty.SimplifiedType{Kind: ty.SimpForeign, Def: res.DefId})
			case base.DefTyParam:
				return middle.ImplSelfTyBlanket, ty.SimplifiedType{}
			}
		}
	}
	// Type aliases, `Self`, qualified paths, trait objects, `_`, macros,
	// parenthesized types: only type_of can tell.
	return middle.ImplSelfTyUnknown, ty.SimplifiedType{}
}

func mutability(m syntax.Mutability) ty.Mutability {
	if m == syntax.MutMut {
		return ty.Mut
	}
	return ty.Immut
}

// simplifyPrim is ty.SimplifyType of a primitive type.
func simplifyPrim(p hir.PrimTy) ty.SimplifiedType {
	switch {
	case p >= hir.PrimI8 && p <= hir.PrimIsize:
		sub := [...]ty.IntTy{ty.I8, ty.I16, ty.I32, ty.I64, ty.I128, ty.Isize}[p-hir.PrimI8]
		return ty.SimplifiedType{Kind: ty.SimpInt, Sub: uint8(sub)}
	case p >= hir.PrimU8 && p <= hir.PrimUsize:
		sub := [...]ty.UintTy{ty.U8, ty.U16, ty.U32, ty.U64, ty.U128, ty.Usize}[p-hir.PrimU8]
		return ty.SimplifiedType{Kind: ty.SimpUint, Sub: uint8(sub)}
	case p >= hir.PrimF16 && p <= hir.PrimF128:
		sub := [...]ty.FloatTy{ty.F16, ty.F32, ty.F64, ty.F128}[p-hir.PrimF16]
		return ty.SimplifiedType{Kind: ty.SimpFloat, Sub: uint8(sub)}
	case p == hir.PrimBool:
		return ty.SimplifiedType{Kind: ty.SimpBool}
	case p == hir.PrimChar:
		return ty.SimplifiedType{Kind: ty.SimpChar}
	}
	return ty.SimplifiedType{Kind: ty.SimpStr}
}

// assocItemHeader returns the header facts of a trait or impl item.
func (r *Resolver) assocItemHeader(tcx *middle.Ctxt, def base.DefId) middle.AssocItemHeader {
	info := r.Owner(def)
	if info == nil || info.Assoc == nil {
		base.Bugf("resolve: %s is not an associated item", tcx.DefPathDebugStr(def))
	}
	it := info.Assoc
	trait := info.AssocCtxt == syntax.AssocTrait
	h := middle.AssocItemHeader{TraitItem: base.NoDef}
	var d syntax.Defaultness
	hasValue := false
	switch k := it.Kind.(type) {
	case *syntax.Fn:
		h.Kind, h.Name, d, hasValue = ty.AssocFn, k.Ident.Name, k.Defaultness, k.Body != nil || k.Lazy != nil
		h.HasSelf = k.Sig.Decl.HasSelf()
		h.RpitOpaques = r.rpitOpaques(k)
	case *syntax.ConstItem:
		h.Kind, h.Name, d, hasValue = ty.AssocConst, k.Ident.Name, k.Defaultness, k.Body != nil || k.Lazy != nil
	case *syntax.TyAlias:
		h.Kind, h.Name, d, hasValue = ty.AssocType, k.Ident.Name, k.Defaultness, k.Ty != nil
	default:
		base.Unsupportedf(it.Span, "header of associated item kind %T", k)
	}
	switch {
	case trait:
		// Trait items are `default` unless final (lower lowerTraitItem).
		if _, isFn := it.Kind.(*syntax.Fn); d.Kind == syntax.DefaultnessFinal && !isFn {
			d.Kind = syntax.DefaultnessImplicit
		}
		implicit := hir.DefaultnessDefault
		if hasValue {
			implicit = hir.DefaultnessDefaultWithValue
		}
		h.Defaultness = lowerDefaultness(d, hasValue, implicit)
	case tcx.IsTraitImpl(tcx.Parent(def)):
		h.Defaultness = lowerDefaultness(d, true, hir.DefaultnessFinal)
		// The implemented trait item, found hygienically (rustc
		// check_trait_item), not by name.
		if ti, ok := r.ImplItemTraitItem(tcx, def); ok {
			h.TraitItem = ti
		}
		if f, ok := it.Kind.(*syntax.Fn); ok && isPinDropSugar(f) {
			// Lowering renames `fn drop(&pin mut self)` (lowerImplItem).
			h.Name = "pin_drop"
		}
	default:
		h.Defaultness = hir.DefaultnessFinal
	}
	return h
}

// lowerDefaultness mirrors lowering's conversion of written defaultness.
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

// rpitOpaques returns the opaque types of fn f's return type, the async
// fn opaque first, then `impl Trait` types outer before nested.
func (r *Resolver) rpitOpaques(f *syntax.Fn) []base.DefId {
	var out []base.DefId
	if cm := f.Sig.Header.CoroutineMarker; cm != nil {
		if d, ok := r.OptLocalDefId(cm.ReturnImplTraitID); ok {
			out = append(out, d)
		}
	}
	if t := f.Sig.Decl.Output.Ty; t != nil {
		v := &opaqueFinder{r: r, out: out}
		v.VisitTy(v, t)
		out = v.out
	}
	return out
}

type opaqueFinder struct {
	syntax.DefaultVisitor
	r   *Resolver
	out []base.DefId
}

func (v *opaqueFinder) VisitTy(_ syntax.Visitor, t *syntax.Ty) {
	if k, ok := t.Kind.(*syntax.TyImplTrait); ok {
		if d, ok := v.r.OptLocalDefId(k.ID); ok && v.r.tcx.DefKind(d) == base.DefOpaqueTy {
			v.out = append(v.out, d)
		}
	}
	syntax.WalkTy(v, t)
}

// Bodies and anonymous constants hold no return-position opaque types.
func (v *opaqueFinder) VisitAnonConst(syntax.Visitor, *syntax.AnonConst) {}

// isPinDropSugar reports `fn drop(&pin mut self)` (rustc's
// Fn::is_pin_drop_sugar).
func isPinDropSugar(f *syntax.Fn) bool {
	if f.Ident.Name != "drop" || len(f.Sig.Decl.Inputs) != 1 {
		return false
	}
	es, ok := f.Sig.Decl.Inputs[0].ToSelf()
	return ok && es.Kind == syntax.SelfPinned && es.Mut == syntax.MutMut
}
