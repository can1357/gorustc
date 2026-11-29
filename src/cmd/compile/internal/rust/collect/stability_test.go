package collect

import (
	"strings"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/syntax"
)

// stabStr renders a stability as the probes report it.
func stabStr(s *middle.Stability) string {
	if s.IsUnstable() {
		return s.Feature
	}
	return "stable"
}

// TestStabilityProbe mirrors testdata/attrs/stab_lib.rs and fu_lib.rs; the
// expected (in)stability of each use is what rustc reported (stab.out,
// fu.out).
func TestStabilityProbe(t *testing.T) {
	p := newAttrsProg(t,
		attrsCrate{name: "stab_lib", features: []string{"staged_api", "rustc_attrs"},
			attrs: `#![stable(feature = "probe_root", since = "1.0.0")]`},
		attrsCrate{name: "fu_lib", sysroot: true})
	r := p.root(0)
	umod := p.def(r, base.DefMod, "umod", `#[unstable(feature = "umod", issue = "none")]`)
	inner := p.def(umod, base.DefFn, "inner", ``)
	innerS := p.def(umod, base.DefStruct, "InnerS", ``)
	innerF := p.def(innerS, base.DefField, "f", ``)
	smod := p.def(r, base.DefMod, "smod", `#[stable(feature = "smod", since = "1.0.0")]`)
	st := p.def(smod, base.DefStruct, "St", `#[stable(feature = "s_struct", since = "1.0.0")]`)
	stField := p.def(st, base.DefField, "field", `#[stable(feature = "s_struct", since = "1.0.0")]`)
	en := p.def(smod, base.DefEnum, "En", `#[stable(feature = "s_enum", since = "1.0.0")]`)
	v1 := p.def(en, base.DefVariant, "V1", `#[stable(feature = "s_enum", since = "1.0.0")]`)
	v1ctor := p.defWith(v1, middle.DefData{Kind: base.DefCtor, CtorOf: base.CtorOfVariant, CtorKind: base.CtorConst}, "", ``)
	v2 := p.def(en, base.DefVariant, "V2", `#[unstable(feature = "v2", issue = "none")]`)
	v2ctor := p.defWith(v2, middle.DefData{Kind: base.DefCtor, CtorOf: base.CtorOfVariant, CtorKind: base.CtorConst}, "", ``)
	p.def(smod, base.DefFn, "old", `#[unstable(feature = "u_old", issue = "none")]`)
	implied := p.def(smod, base.DefFn, "implied", `#[unstable(feature = "u_implied", issue = "none", implied_by = "u_old")]`)
	cfn := p.def(smod, base.DefFn, "cfn", `#[stable(feature = "s_cfn", since = "1.0.0")] #[rustc_const_unstable(feature = "cu1", issue = "none")]`)
	p.simpleFn(cfn, hir.FnHeader{Constness: hir.ConstnessConst})
	ustruct := p.def(smod, base.DefStruct, "UStruct", `#[unstable(feature = "u_ustruct", issue = "none")]`)
	ug := p.def(ustruct, base.DefField, "g", ``)

	fr := p.root(1)
	unmarked := p.def(fr, base.DefFn, "unmarked", ``)
	fm := p.def(fr, base.DefMod, "m", ``)
	nested := p.def(fm, base.DefFn, "nested", ``)

	tcx := p.tcx
	// Lines are "probe name... feature"; probe names may contain spaces.
	want := map[string]string{}
	for _, l := range append(attrsReadOut(t, "stab.out"), attrsReadOut(t, "fu.out")...) {
		i := strings.LastIndexByte(l, ' ')
		want[l[:i]] = l[i+1:]
	}
	check := func(probe string, got string) {
		t.Helper()
		if w, ok := want[probe]; !ok || w != got {
			t.Errorf("%s: %s, rustc %q", probe, got, w)
		}
	}
	check("umod::inner", stabStr(tcx.LookupStability(inner)))
	check("smod::St", stabStr(tcx.LookupStability(st)))
	check("smod::St", stabStr(tcx.LookupStability(stField)))
	check("smod::En::V1", stabStr(tcx.LookupStability(v1)))
	check("smod::En::V1", stabStr(tcx.LookupStability(v1ctor)))
	check("smod::En::V2", stabStr(tcx.LookupStability(v2)))
	check("smod::En::V2", stabStr(tcx.LookupStability(v2ctor)))
	check("smod::implied", stabStr(tcx.LookupStability(implied)))
	check("smod::cfn", stabStr(tcx.LookupStability(cfn)))
	check("smod::UStruct", stabStr(tcx.LookupStability(ustruct)))
	check("smod::UStruct", stabStr(tcx.LookupStability(ug)))
	if want["const smod::cfn"] != "const-unstable" || !tcx.LookupConstStability(cfn).IsUnstable() ||
		tcx.LookupConstStability(cfn).Feature != "cu1" {
		t.Errorf("const stability of cfn: %+v (rustc %q)", tcx.LookupConstStability(cfn), want["const smod::cfn"])
	}
	check("unmarked", stabStr(tcx.LookupStability(unmarked)))
	check("m::nested", stabStr(tcx.LookupStability(nested)))

	if s := tcx.LookupStability(implied); s.ImpliedBy != "u_old" {
		t.Errorf("implied_by = %q", s.ImpliedBy)
	}
	if s := tcx.LookupStability(innerF); stabStr(s) != "umod" {
		t.Errorf("field of unstable module: %v", stabStr(s))
	}
	if s := tcx.LookupStability(unmarked); !s.ForceUnstable {
		t.Error("rustc_private stability not marked ForceUnstable")
	}
	if s := tcx.LookupStability(r); s == nil || s.Level != middle.Stable || s.Feature != "probe_root" {
		t.Errorf("crate root stability %+v", s)
	}
}

// TestStabilityRules covers the inheritance rules not visible in the probe.
func TestStabilityRules(t *testing.T) {
	p := newAttrsProg(t,
		attrsCrate{name: "plain"},
		attrsCrate{name: "staged", features: []string{"staged_api"}},
		attrsCrate{name: "sys", sysroot: true},
		attrsCrate{name: "sys_staged", sysroot: true, features: []string{"staged_api"}})
	tcx := p.tcx

	// No staged_api, no -Zforce-unstable-if-unmarked: nothing.
	pf := p.def(p.root(0), base.DefFn, "f", `#[unstable(feature = "x", issue = "none")]`)
	if s := tcx.LookupStability(pf); s != nil {
		t.Errorf("non-staged crate stability %+v", s)
	}

	r := p.root(1)
	stable := p.def(r, base.DefStruct, "S", `#[stable(feature = "s", since = "1.0.0")]`)
	unstable := p.def(r, base.DefTrait, "U", `#[unstable(feature = "u", issue = "1")]`)
	// Generic params never inherit.
	tp := p.def(unstable, base.DefTyParam, "T", ``)
	if s := tcx.LookupStability(tp); s != nil {
		t.Errorf("type param inherited %+v", s)
	}
	// An unmarked item under a stable parent is unmarked (rustc reports a
	// missing-stability error for exported ones).
	impl := p.defWith(r, middle.DefData{Kind: base.DefImpl, ImplOfTrait: true}, "", ``)
	implFn := p.def(impl, base.DefAssocFn, "m", ``)
	if s := tcx.LookupStability(implFn); s != nil {
		t.Errorf("impl item under unmarked impl %+v", s)
	}
	// Items of an unstable trait inherit; trait impls can be unstable too.
	tfn := p.def(unstable, base.DefAssocFn, "m", ``)
	if s := tcx.LookupStability(tfn); stabStr(s) != "u" {
		t.Errorf("trait item %v", stabStr(s))
	}
	uimpl := p.defWith(r, middle.DefData{Kind: base.DefImpl, ImplOfTrait: true}, "", `#[unstable(feature = "ui", issue = "none")]`)
	uimplFn := p.def(uimpl, base.DefAssocFn, "m", ``)
	if s := tcx.LookupStability(uimplFn); stabStr(s) != "ui" {
		t.Errorf("unstable impl item %v", stabStr(s))
	}
	// A struct's ctor inherits the struct's stable stability.
	ctor := p.defWith(stable, middle.DefData{Kind: base.DefCtor, CtorOf: base.CtorOfStruct, CtorKind: base.CtorFn}, "", ``)
	if s := tcx.LookupStability(ctor); s == nil || s.Level != middle.Stable {
		t.Errorf("ctor %+v", s)
	}
	// A staged crate root without attribute: nil unless sysroot.
	if s := tcx.LookupStability(r); s != nil {
		t.Errorf("unmarked staged root %+v", s)
	}
	if s := tcx.LookupStability(p.root(3)); s != forceUnstable {
		t.Errorf("unmarked staged sysroot root %+v", s)
	}

	// Const stability inherits regular instability for const fns.
	ucf := p.def(unstable, base.DefAssocFn, "cf", ``)
	p.owners[ucf] = newAttrsHB(ucf).finish(&hir.TraitItem{OwnerId: ucf, Ident: base.Ident{Name: "cf"}, Generics: hir.EmptyGenerics,
		Kind: &hir.TraitItemFn{Sig: hir.FnSig{Header: hir.FnHeader{Constness: hir.ConstnessConst}, Decl: &hir.FnDecl{Splatted: -1}}}})
	if s := tcx.LookupConstStability(ucf); stabStr(s) != "u" {
		t.Errorf("const fn in unstable trait: %v", stabStr(s))
	}
	// Non-const fns do not, but items of a const-unstable impl inherit.
	cimpl := p.defWith(r, middle.DefData{Kind: base.DefImpl, ImplOfTrait: true}, "", `#[rustc_const_unstable(feature = "ci", issue = "none")]`)
	cimplFn := p.def(cimpl, base.DefAssocFn, "m", ``)
	ib := newAttrsHB(cimplFn)
	ibody := ib.body(nil, ib.tup())
	p.owners[cimplFn] = ib.finish(&hir.ImplItem{OwnerId: cimplFn, Ident: base.Ident{Name: "m"}, Generics: hir.EmptyGenerics,
		Kind: &hir.ImplItemFn{Sig: hir.FnSig{Decl: &hir.FnDecl{Splatted: -1}}, Body: ibody}})
	if s := tcx.LookupConstStability(cimplFn); stabStr(s) != "ci" {
		t.Errorf("item of const-unstable impl: %v", stabStr(s))
	}
	if s := tcx.LookupConstStability(stable); s != nil {
		t.Errorf("const stability of struct %+v", s)
	}
	if s := tcx.LookupConstStability(p.def(r, base.DefFn, "cs", `#[rustc_const_stable(feature = "cs", since = "1.0.0")]`)); s == nil || s.Level != middle.Stable {
		t.Errorf("rustc_const_stable %+v", s)
	}

	// Sysroot crate without staged_api: const fns under rustc_private
	// parents are const-unstable.
	sr := p.root(2)
	sf := p.def(sr, base.DefFn, "sf", ``)
	p.simpleFn(sf, hir.FnHeader{Constness: hir.ConstnessConst})
	if s := tcx.LookupConstStability(sf); stabStr(s) != "rustc_private" {
		t.Errorf("sysroot const fn: %v", stabStr(s))
	}
	nf := p.def(sr, base.DefFn, "nf", ``)
	p.simpleFn(nf, hir.FnHeader{})
	if s := tcx.LookupConstStability(nf); s != nil {
		t.Errorf("sysroot non-const fn const stability %+v", s)
	}

	// The const-unstable attribute generated by #[derive_const].
	gen := &syntax.Attribute{Kind: syntax.AttrGenerated, Generated: syntax.GeneratedAttr{Kind: syntax.GenRustcConstUnstableDerived}}
	if s := ParseConstStability([]*syntax.Attribute{gen}); stabStr(s) != "derive_const" {
		t.Errorf("derive_const: %v", stabStr(s))
	}
	if s := ParseStability(attrsParse(t, `#[unstable(feature = "a", reason = "r", issue = "12", old_name = "b")] #[stable(feature = "c", since = "1.0.0")]`)); stabStr(s) != "a" {
		t.Errorf("first stability attribute wins: %v", stabStr(s))
	}
}
