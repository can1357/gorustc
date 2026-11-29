package collect

import (
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/ty"
)

func TestIntrinsicRaw(t *testing.T) {
	p := newAttrsProg(t, attrsCrate{name: "core", features: []string{"intrinsics"}}, attrsCrate{name: "user"})
	r := p.root(0)
	// #[rustc_intrinsic] pub fn size_of<T>() -> usize; (no body)
	sizeOf := p.def(r, base.DefFn, "size_of", `#[rustc_intrinsic] #[rustc_intrinsic_const_stable_indirect]`)
	b := newAttrsHB(sizeOf)
	p.fnItem(sizeOf, b, hir.FnHeader{Constness: hir.ConstnessConst}, nil, nil)
	// #[rustc_intrinsic] pub fn ub_checks() -> bool { cfg!(ub_checks) }
	ub := p.def(r, base.DefFn, "ub_checks", `#[rustc_intrinsic] #[inline]`)
	p.simpleFn(ub, hir.FnHeader{})
	// An intrinsic that is not a free fn must be overridden.
	impl := p.def(r, base.DefImpl, "", ``)
	assoc := p.def(impl, base.DefAssocFn, "assoc_intrinsic", `#[rustc_intrinsic]`)
	ab := newAttrsHB(assoc)
	abody := ab.body(nil, ab.tup())
	p.owners[assoc] = ab.finish(&hir.ImplItem{OwnerId: assoc, Ident: base.Ident{Name: "assoc_intrinsic"}, Generics: hir.EmptyGenerics,
		Kind: &hir.ImplItemFn{Sig: hir.FnSig{Decl: &hir.FnDecl{Splatted: -1}}, Body: abody}})
	plain := p.def(r, base.DefFn, "plain", ``)
	// Without #![feature(intrinsics)] the attribute is ignored.
	user := p.def(p.root(1), base.DefFn, "user_intrinsic", `#[rustc_intrinsic]`)

	cases := []struct {
		def  base.DefId
		want *ty.IntrinsicDef
	}{
		{sizeOf, &ty.IntrinsicDef{Name: "size_of", MustBeOverridden: true, ConstStableIndirect: true}},
		{ub, &ty.IntrinsicDef{Name: "ub_checks"}},
		{assoc, &ty.IntrinsicDef{Name: "assoc_intrinsic", MustBeOverridden: true}},
		{plain, nil},
		{user, nil},
	}
	for _, c := range cases {
		got := p.tcx.Intrinsic(c.def)
		if (got == nil) != (c.want == nil) || (got != nil && *got != *c.want) {
			t.Errorf("%s: %+v, want %+v", p.tcx.ItemName(c.def), got, c.want)
		}
	}
	if !p.tcx.IsIntrinsic(sizeOf, "size_of") || p.tcx.IsIntrinsic(plain, "plain") {
		t.Error("IsIntrinsic")
	}
}
