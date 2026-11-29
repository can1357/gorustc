package collect

import (
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
)

// TestCodegenRoots checks the rows of crate_codegen_roots for each kind of
// attribute-rooted item.
func TestCodegenRoots(t *testing.T) {
	p := newAttrsProg(t, attrsCrate{name: "roots", features: []string{"linkage", "rustc_attrs"}})
	tcx := p.tcx
	r := p.root(0)
	type row struct {
		def  base.DefId
		want middle.RootItem
		fn   bool
	}
	nm := p.def(r, base.DefFn, "nm", `#[unsafe(no_mangle)]`)
	en := p.def(r, base.DefFn, "en", `#[unsafe(export_name = "exported")]`)
	used := p.def(r, base.DefStatic, "USED", `#[used]`)
	lk := p.def(r, base.DefFn, "lk", `#[unsafe(no_mangle)] #[linkage = "weak"]`)
	si := p.def(r, base.DefFn, "si", `#[rustc_std_internal_symbol]`)
	gen := p.def(r, base.DefFn, "gen", `#[unsafe(no_mangle)]`)
	asm := p.def(r, base.DefGlobalAsm, "", ``)
	plain := p.def(r, base.DefStatic, "PLAIN", ``)
	plainFn := p.def(r, base.DefFn, "plain_fn", ``)
	rows := []row{
		{nm, middle.RootItem{Def: nm, Role: middle.RootExtern}, true},
		{en, middle.RootItem{Def: en, Symbol: "exported", Role: middle.RootExtern}, true},
		{used, middle.RootItem{Def: used, Role: middle.RootUsed}, false},
		{lk, middle.RootItem{Def: lk, Linkage: middle.LinkageWeakAny, Role: middle.RootExtern}, true},
		{si, middle.RootItem{Def: si, Role: middle.RootExtern | middle.RootStdInternal}, true},
		{gen, middle.RootItem{Def: gen, Generic: true, Role: middle.RootExtern}, true},
		{asm, middle.RootItem{Def: asm, Role: middle.RootGlobalAsm}, false},
		{plain, middle.RootItem{Def: plain}, false},
	}
	items := []base.DefId{}
	for _, rw := range rows {
		items = append(items, rw.def)
		if rw.fn {
			p.simpleFn(rw.def, hir.FnHeader{})
		}
	}
	p.simpleFn(plainFn, hir.FnHeader{})
	items = append(items, plainFn) // omitted: no extern indicator, not used
	middle.CrateCodegenAttrItemsQuery.ProvideFor(tcx, func(_ *middle.Ctxt, _ base.CrateNum) []base.DefId { return items })
	middle.DefHasTypeOrConstParamsQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) bool { return d == gen })
	middle.CrateCodegenRootsQuery.ProvideFor(tcx, CodegenRoots)

	got := tcx.CrateCodegenRoots(0)
	if len(got) != len(rows) {
		t.Fatalf("got %d rows, want %d: %+v", len(got), len(rows), got)
	}
	for i, rw := range rows {
		g := got[i]
		w := rw.want
		if rw.def != asm && rw.def != en {
			w.Symbol = tcx.CodegenFnAttrs(rw.def).SymbolName
		}
		if g != w {
			t.Errorf("row %d (%s): got %+v, want %+v", i, tcx.DefPathDebugStr(rw.def), g, rw.want)
		}
	}
}
