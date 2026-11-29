package typeck

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/infer"
	"cmd/compile/internal/rust/ty"
)

// Opaque type handling at the end of type checking: the old-solver parts of
// rustc_hir_typeck/src/opaque_types.rs (the *_next functions belong to the
// new solver and are not ported), plus the HIR-typeck path of
// ProvisionalHiddenType::remap_generic_params_to_declaration_params and
// its ReverseMapper (rustc_middle/src/ty/{mod,opaque_types}.rs).

// detectOpaqueTypesAddedDuringWriteback asserts that resolving the results
// registered no new hidden types after visitOpaqueTypes inspected the
// storage (whose size was checked), then empties the storage (rustc
// detect_opaque_types_added_during_writeback).
func (fcx *FnCtxt) detectOpaqueTypesAddedDuringWriteback(checked infer.OpaqueTypeStorageEntries) {
	for _, e := range fcx.infcx.OpaqueTypesAddedSince(checked) {
		base.Bugf("typeck: unexpected cyclic definition of %v at %v", e.Key.Def, e.Hidden.Span)
	}
	fcx.infcx.TakeOpaqueTypes()
}

// remapGenericParamsToDeclarationParams maps hidden, the hidden type of the
// opaque use key, from the generics of the defining body to the opaque's
// own generics: each argument of key is replaced by the opaque's identity
// argument at the same position (rustc
// remap_generic_params_to_declaration_params, DefiningScopeKind::HirTypeck).
func remapGenericParamsToDeclarationParams(fcx *FnCtxt, key infer.OpaqueTypeKey, hidden *ty.Ty, span base.Span) ty.OpaqueHiddenType {
	idArgs := fcx.tcx.IdentityArgs(key.Def)
	m := make(map[ty.GenericArg]ty.GenericArg, key.Args.Len())
	// A later duplicate wins, as when rustc collects the zip into a map.
	for i := 0; i < key.Args.Len() && i < idArgs.Len(); i++ {
		m[key.Args.At(i)] = idArgs.At(i)
	}
	r := &reverseMapper{m: m, span: span}
	return ty.OpaqueHiddenType{Def: key.Def, Span: span, Ty: hidden.FoldWith(r)}
}

// reverseMapper replaces the generic parameters of the defining body by
// the opaque's parameters (rustc ReverseMapper). Without regions its
// closure-argument special case is plain folding.
type reverseMapper struct {
	m    map[ty.GenericArg]ty.GenericArg
	span base.Span
}

// FoldTy implements ty.TypeFolder.
func (r *reverseMapper) FoldTy(t *ty.Ty) *ty.Ty {
	if t.Kind() == ty.Param {
		a, ok := r.m[ty.TypeArg(t)]
		if !ok {
			base.Bugf("typeck: type parameter `%v` is part of concrete type but not used in parameter list for the `impl Trait` type alias at %v", t, r.span)
		}
		return a.ExpectTy()
	}
	return ty.SuperFoldTy(r, t)
}

// FoldConst implements ty.TypeFolder. Like rustc it does not recurse into
// non-parameter consts.
func (r *reverseMapper) FoldConst(c *ty.Const) *ty.Const {
	if c.Kind() == ty.ConstParam {
		a, ok := r.m[ty.ConstArg(c)]
		if !ok {
			base.Bugf("typeck: const parameter `%v` is part of concrete type but not used in parameter list for the `impl Trait` type alias at %v", c, r.span)
		}
		return a.ExpectConst()
	}
	return c
}
