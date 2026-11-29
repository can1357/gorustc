package collect

import (
	"fmt"
	"slices"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/ty"
)

// nmSymbol renders the symbol `nm` shows for an item with codegen
// attributes a, as normalised by regen.sh: std-internal symbols are
// `__rustc_internal:<len><name>` (except rust_eh_personality, which
// symbol mangling leaves alone), other explicit names verbatim.
func nmSymbol(tcx *middle.Ctxt, def base.DefId, a *middle.CodegenFnAttrs) string {
	name := a.SymbolName
	if a.Has(middle.AttrRustcStdInternalSymbol) {
		if name == "" {
			name = tcx.ItemName(def)
		}
		if name != "rust_eh_personality" {
			return fmt.Sprintf("__rustc_internal:%d%s", len(name), name)
		}
	}
	return name
}

// cgString renders codegen attributes for comparison, following the
// PatchableFunctionEntry pointer.
func cgString(a *middle.CodegenFnAttrs) string {
	c := *a
	pfe := c.PatchableFunctionEntry
	c.PatchableFunctionEntry = nil
	if pfe != nil {
		return fmt.Sprintf("%+v pfe=%+v", c, *pfe)
	}
	return fmt.Sprintf("%+v", c)
}

// nmKind renders the `nm` symbol type an item with attributes a gets.
func nmKind(tcx *middle.Ctxt, def base.DefId, a *middle.CodegenFnAttrs) string {
	switch {
	case a.Has(middle.AttrForeignItem) && a.ImportLinkage == middle.LinkageExternalWeak:
		return "w"
	case a.Has(middle.AttrForeignItem):
		return "U"
	case tcx.IsStatic(def):
		return "R"
	case a.Linkage == middle.LinkageWeakAny:
		return "W"
	}
	return "T"
}

// TestCodegenAttrsSymbols mirrors testdata/attrs/syms.rs and weak.rs: the
// symbol name, kind and section derived from codegen_fn_attrs must match
// what rustc emitted (syms.out, weak.out).
func TestCodegenAttrsSymbols(t *testing.T) {
	p := newAttrsProg(t, attrsCrate{name: "syms", features: []string{"linkage", "rustc_attrs"}},
		attrsCrate{name: "weak", features: []string{"lang_items"}, attrs: `#![no_std]`})
	r := p.root(0)
	fm := p.def(r, base.DefForeignMod, "", "")
	cases := []struct {
		def  base.DefId
		want middle.CodegenFnAttrs
	}{
		{p.def(r, base.DefFn, "nm_fn", `#[unsafe(no_mangle)]`),
			middle.CodegenFnAttrs{Flags: middle.AttrNoMangle, SymbolName: "nm_fn"}},
		{p.def(r, base.DefFn, "en_fn", `#[unsafe(export_name = "exported_sym")]`),
			middle.CodegenFnAttrs{SymbolName: "exported_sym"}},
		{p.def(r, base.DefFn, "both_fn", `#[unsafe(no_mangle)] #[unsafe(export_name = "both_export")]`),
			middle.CodegenFnAttrs{Flags: middle.AttrNoMangle, SymbolName: "both_export"}},
		{p.def(r, base.DefFn, "both_fn2", `#[unsafe(export_name = "both_export2")] #[unsafe(no_mangle)]`),
			middle.CodegenFnAttrs{Flags: middle.AttrNoMangle, SymbolName: "both_export2"}},
		{p.def(r, base.DefFn, "sect_fn", `#[unsafe(no_mangle)] #[unsafe(link_section = ".text.custom")]`),
			middle.CodegenFnAttrs{Flags: middle.AttrNoMangle, SymbolName: "sect_fn", LinkSection: ".text.custom"}},
		{p.def(r, base.DefFn, "weak_fn", `#[unsafe(no_mangle)] #[linkage = "weak"]`),
			middle.CodegenFnAttrs{Flags: middle.AttrNoMangle, SymbolName: "weak_fn", Linkage: middle.LinkageWeakAny}},
		{p.def(r, base.DefStatic, "USED_STATIC", `#[unsafe(no_mangle)] #[used]`),
			middle.CodegenFnAttrs{Flags: middle.AttrNoMangle | middle.AttrUsedLinker, SymbolName: "USED_STATIC"}},
		{p.def(r, base.DefStatic, "SECT_STATIC", `#[unsafe(no_mangle)] #[unsafe(link_section = ".data.custom")]`),
			middle.CodegenFnAttrs{Flags: middle.AttrNoMangle, SymbolName: "SECT_STATIC", LinkSection: ".data.custom"}},
		{p.def(r, base.DefFn, "internal_fn", `#[rustc_std_internal_symbol]`),
			middle.CodegenFnAttrs{Flags: middle.AttrRustcStdInternalSymbol}},
		{p.def(fm, base.DefFn, "renamed_c", `#[link_name = "real_c_name"]`),
			middle.CodegenFnAttrs{Flags: middle.AttrForeignItem, SymbolName: "real_c_name"}},
		{p.def(fm, base.DefFn, "plain_c", ``),
			middle.CodegenFnAttrs{Flags: middle.AttrForeignItem, SymbolName: "plain_c"}},
		{p.def(fm, base.DefStatic, "weak_static", `#[linkage = "extern_weak"]`),
			middle.CodegenFnAttrs{Flags: middle.AttrForeignItem, SymbolName: "weak_static", ImportLinkage: middle.LinkageExternalWeak}},
		{p.def(fm, base.DefFn, "internal_decl", `#[rustc_std_internal_symbol]`),
			middle.CodegenFnAttrs{Flags: middle.AttrForeignItem | middle.AttrRustcStdInternalSymbol}},
		// weak.rs: weak lang items.
		{p.def(p.root(1), base.DefFn, "ph", `#[panic_handler]`),
			middle.CodegenFnAttrs{Flags: middle.AttrRustcStdInternalSymbol, SymbolName: "rust_begin_unwind"}},
		{p.def(p.root(1), base.DefFn, "pers", `#[lang = "eh_personality"]`),
			middle.CodegenFnAttrs{Flags: middle.AttrRustcStdInternalSymbol, SymbolName: "rust_eh_personality"}},
	}
	syms := map[string]bool{}
	for _, l := range append(attrsReadOut(t, "syms.out"), attrsReadOut(t, "weak.out")...) {
		syms[l] = true
	}
	for _, c := range cases {
		name := p.tcx.ItemName(c.def)
		got := p.tcx.CodegenFnAttrs(c.def)
		if cgString(got) != cgString(&c.want) {
			t.Errorf("%s: codegen attrs\n got %+v\nwant %+v", name, *got, c.want)
			continue
		}
		line := nmKind(p.tcx, c.def, got) + " " + nmSymbol(p.tcx, c.def, got)
		if !syms[line] {
			t.Errorf("%s: rustc emitted no %q", name, line)
		}
		if got.LinkSection != "" && !syms["section "+got.SymbolName+" "+got.LinkSection] {
			t.Errorf("%s: rustc did not place it in %s", name, got.LinkSection)
		}
	}
	// _rust_extern_with_linkage_ is the private static rustc creates for
	// an extern_weak foreign static.
	if !syms["d _rust_extern_with_linkage_weak_static"] {
		t.Error("syms.out lacks the extern_weak indirection static")
	}
}

// TestCodegenAttrsFlags covers attributes without symbol effects.
func TestCodegenAttrsFlags(t *testing.T) {
	p := newAttrsProg(t, attrsCrate{name: "a", features: []string{"extern_item_impls"}})
	r := p.root(0)
	fm := p.def(r, base.DefForeignMod, "", "")
	cases := []struct {
		def  base.DefId
		want middle.CodegenFnAttrs
	}{
		{p.def(r, base.DefFn, "plain", ``), middle.CodegenFnAttrs{}},
		{p.def(r, base.DefFn, "cold", `#[cold] #[inline(never)]`), middle.CodegenFnAttrs{Flags: middle.AttrCold, Inline: middle.InlineNever}},
		{p.def(r, base.DefFn, "naked", `#[unsafe(naked)] #[inline]`), middle.CodegenFnAttrs{Flags: middle.AttrNaked, Inline: middle.InlineNever}},
		{p.def(r, base.DefFn, "nounwind", `#[rustc_nounwind] #[track_caller]`),
			middle.CodegenFnAttrs{Flags: middle.AttrNeverUnwind | middle.AttrTrackCaller}},
		{p.def(fm, base.DefFn, "errno", `#[unsafe(ffi_const)] #[link_name = "__errno_location"]`),
			middle.CodegenFnAttrs{Flags: middle.AttrFfiConst | middle.AttrForeignItem, SymbolName: "__errno_location"}},
		{p.def(fm, base.DefFn, "strlen", `#[unsafe(ffi_pure)] #[unsafe(no_mangle)] #[link_name = "my_strlen"]`),
			middle.CodegenFnAttrs{Flags: middle.AttrFfiPure | middle.AttrNoMangle | middle.AttrForeignItem, SymbolName: "my_strlen"}},
		{p.def(r, base.DefStatic, "TLS", `#[thread_local]`), middle.CodegenFnAttrs{Flags: middle.AttrThreadLocal}},
		{p.def(fm, base.DefFn, "__rust_alloc", `#[rustc_allocator] #[rustc_nounwind] #[rustc_std_internal_symbol]`),
			middle.CodegenFnAttrs{Flags: middle.AttrAllocator | middle.AttrNeverUnwind | middle.AttrRustcStdInternalSymbol | middle.AttrForeignItem}},
		{p.def(fm, base.DefFn, "__rust_dealloc", `#[rustc_deallocator]`),
			middle.CodegenFnAttrs{Flags: middle.AttrDeallocator | middle.AttrForeignItem, SymbolName: "__rust_dealloc"}},
		{p.def(fm, base.DefFn, "__rust_realloc", `#[rustc_reallocator]`),
			middle.CodegenFnAttrs{Flags: middle.AttrReallocator | middle.AttrForeignItem, SymbolName: "__rust_realloc"}},
		{p.def(fm, base.DefFn, "__rust_alloc_zeroed", `#[rustc_allocator_zeroed]`),
			middle.CodegenFnAttrs{Flags: middle.AttrAllocatorZeroed | middle.AttrForeignItem, SymbolName: "__rust_alloc_zeroed"}},
		{p.def(r, base.DefFn, "aligned", `#[rustc_align(16)] #[rustc_align(64)] #[optimize(size)]`),
			middle.CodegenFnAttrs{Alignment: 64, Optimize: middle.OptimizeSize}},
		{p.def(r, base.DefStatic, "ASTATIC", `#[rustc_align_static(32)] #[used(compiler)]`),
			middle.CodegenFnAttrs{Alignment: 32, Flags: middle.AttrUsedCompiler}},
		{p.def(r, base.DefFn, "force", `#[rustc_force_inline]`), middle.CodegenFnAttrs{Inline: middle.InlineForce}},
		{p.def(r, base.DefFn, "local_weak", `#[linkage = "weak_odr"] #[linkage = "weak"]`), middle.CodegenFnAttrs{Linkage: middle.LinkageWeakODR}},
		{p.def(r, base.DefFn, "nm_ordinary", `#[no_mangle]`), middle.CodegenFnAttrs{Flags: middle.AttrNoMangle, SymbolName: "nm_ordinary"}},
		{p.def(r, base.DefFn, "pfe", `#[patchable_function_entry(prefix_nops = 1, entry_nops = 2)]`),
			middle.CodegenFnAttrs{PatchableFunctionEntry: &middle.PatchableFunctionEntry{Prefix: 1, Entry: 2, HasPrefix: true, HasEntry: true}}},
		// #[link_name] does nothing on non-foreign items.
		{p.def(r, base.DefFn, "ln_local", `#[link_name = "ignored"]`), middle.CodegenFnAttrs{}},
		{p.def(r, base.DefFn, "offload", `#[rustc_offload_kernel]`), middle.CodegenFnAttrs{Flags: middle.AttrOffloadKernel}},
	}
	// Inlining hints look at the body (async fns move them to the body
	// coroutine), so the fns need HIR.
	for _, c := range cases {
		if p.tcx.DefKind(c.def) == base.DefFn && !p.tcx.IsForeignItem(c.def) {
			p.simpleFn(c.def, hir.FnHeader{})
		}
	}
	for _, c := range cases {
		got := p.tcx.CodegenFnAttrs(c.def)
		if cgString(got) != cgString(&c.want) {
			t.Errorf("%s: codegen attrs\n got %+v\nwant %+v", p.tcx.ItemName(c.def), *got, c.want)
		}
	}
	if p.tcx.CodegenFnAttrs(cases[0].def) != middle.EmptyCodegenFnAttrs {
		t.Error("attribute-less fn does not share EmptyCodegenFnAttrs")
	}
	eii := p.def(r, base.DefFn, "eii_decl", ``)
	p.items[0].Eiis = append(p.items[0].Eiis, eii)
	attrsMustUnsupported(t, func() { p.tcx.CodegenFnAttrs(eii) })
	eiiForeign := p.def(fm, base.DefFn, "eii_foreign", `#[rustc_eii_foreign_item]`)
	attrsMustUnsupported(t, func() { p.tcx.CodegenFnAttrs(eiiForeign) })
}

// TestCodegenAttrsInheritance covers track_caller and rustc_align
// inheritance from trait methods (validated by tc.out), closure
// target_feature/optimize inheritance (tf.out) and crate-level
// no_builtins (nob.out).
func TestCodegenAttrsInheritance(t *testing.T) {
	p := newAttrsProg(t, attrsCrate{name: "tf", features: []string{"stmt_expr_attributes", "closure_track_caller"}},
		attrsCrate{name: "nob", attrs: `#![no_builtins]`})
	r := p.root(0)

	// trait Loc { #[track_caller] #[rustc_align(32)] fn loc(&self); }
	// impl Loc for S { fn loc(&self) {} }
	trait := p.def(r, base.DefTrait, "Loc", "")
	tloc := p.def(trait, base.DefAssocFn, "loc", `#[track_caller] #[rustc_align(32)]`)
	impl := p.defWith(r, middle.DefData{Kind: base.DefImpl, ImplOfTrait: true}, "", "")
	iloc := p.def(impl, base.DefAssocFn, "loc", "")
	p.assoc[iloc] = &ty.AssocItem{Def: iloc, Kind: ty.AssocFn, Name: "loc", Container: ty.ContainerTraitImpl, TraitItem: tloc}
	got := p.tcx.CodegenFnAttrs(iloc)
	tc := attrsOutMap(t, "tc.out")
	if got.Has(middle.AttrTrackCaller) != (tc["inherited"] == "true") || got.Alignment != 32 {
		t.Errorf("impl method: %+v (rustc inherited: %s)", *got, tc["inherited"])
	}
	// An inherent method does not consult associated_item.
	inh := p.def(r, base.DefImpl, "", "")
	if a := p.tcx.CodegenFnAttrs(p.def(inh, base.DefAssocFn, "m", "")); a != middle.EmptyCodegenFnAttrs {
		t.Errorf("inherent method attrs %+v", *a)
	}

	// #[target_feature(enable = "avx2")] unsafe fn tf_outer() {
	//     let plain = || ..; let always = #[inline(always)] || ..; }
	tfOuter := p.def(r, base.DefFn, "tf_outer", `#[target_feature(enable = "avx2")] #[unsafe(no_mangle)]`)
	plain := p.def(tfOuter, base.DefClosure, "", "")
	always := p.def(tfOuter, base.DefClosure, "", `#[inline(always)]`)
	tcClo := p.def(tfOuter, base.DefClosure, "", `#[track_caller]`)
	b := newAttrsHB(tfOuter)
	value := b.tup(b.closure(plain, nil, b.tup()), b.closure(always, nil, b.tup()), b.closure(tcClo, nil, b.tup()))
	p.fnItem(tfOuter, b, hir.FnHeader{Safety: hir.HeaderSafety{Safety: hir.Unsafe}}, nil, value)

	// #[optimize(size)] fn opt_outer() { let c = || ..; }
	optOuter := p.def(r, base.DefFn, "opt_outer", `#[optimize(size)] #[unsafe(no_mangle)]`)
	optClo := p.def(optOuter, base.DefClosure, "", "")

	// A safe #[target_feature] fn.
	safeTF := p.def(r, base.DefFn, "safe_tf", `#[target_feature(enable = "avx2")]`)
	p.simpleFn(safeTF, hir.FnHeader{Safety: hir.HeaderSafety{SafeTargetFeatures: true}})
	if a := p.tcx.CodegenFnAttrs(safeTF); !a.SafeTargetFeatures {
		t.Error("safe target-feature fn")
	}
	if a := p.tcx.CodegenFnAttrs(tfOuter); a.SafeTargetFeatures {
		t.Error("unsafe target-feature fn marked safe")
	}

	tfOut := attrsOutMap(t, "tf.out")
	nobOut := attrsOutMap(t, "nob.out")
	irAttrs := func(a *middle.CodegenFnAttrs) string {
		var fs []string
		if slices.ContainsFunc(a.TargetFeatures, func(f middle.TargetFeature) bool { return f.Name == "avx2" }) {
			fs = append(fs, "avx2")
		}
		if a.Optimize == middle.OptimizeSize {
			fs = append(fs, "optsize")
		}
		if a.Has(middle.AttrNoBuiltins) {
			fs = append(fs, "no-builtins")
		}
		if a.Inline == middle.InlineAlways {
			fs = append(fs, "alwaysinline")
		}
		if len(fs) == 0 {
			return "-"
		}
		return fmt.Sprint(fs)[1 : len(fmt.Sprint(fs))-1]
	}
	nobFn := p.def(p.root(1), base.DefFn, "nob_fn", `#[unsafe(no_mangle)]`)
	for _, c := range []struct {
		name string
		def  base.DefId
		out  map[string]string
	}{
		{"tf_outer", tfOuter, tfOut},
		{"tf_outer::{closure#0}", plain, tfOut},
		{"tf_outer::{closure#1}", always, tfOut},
		{"opt_outer", optOuter, tfOut},
		{"opt_outer::{closure#0}", optClo, tfOut},
		{"nob_fn", nobFn, nobOut},
	} {
		want, ok := c.out[c.name]
		if !ok {
			t.Errorf("%s: missing from rustc output", c.name)
		}
		if got := irAttrs(p.tcx.CodegenFnAttrs(c.def)); got != want {
			t.Errorf("%s: attrs %q, rustc %q", c.name, got, want)
		}
	}
	if a := p.tcx.CodegenFnAttrs(tcClo); a.Has(middle.AttrTrackCaller) != (tc["closure"] == "true") {
		t.Errorf("track_caller closure: %+v", *a)
	}
	if a := p.tcx.CodegenFnAttrs(tfOuter); a.Has(middle.AttrNoBuiltins) {
		t.Error("no_builtins leaked into another crate")
	}
}

// TestCodegenAttrsCoroutines covers the inline/cold handling of async fns
// and their body coroutines.
func TestCodegenAttrsCoroutines(t *testing.T) {
	p := newAttrsProg(t, attrsCrate{name: "a"})
	r := p.root(0)
	// #[inline(never)] #[cold] async fn f() {}: the body is a closure
	// expression of a desugared coroutine.
	f := p.def(r, base.DefFn, "f", `#[inline(never)] #[cold]`)
	coro := p.def(f, base.DefClosure, "", "")
	p.coro[coro] = ty.CoroutineKind{Tag: ty.DesugaredCoroutine, Desugaring: ty.DesugarAsync, Source: ty.SourceFn}
	b := newAttrsHB(f)
	p.fnItem(f, b, hir.FnHeader{}, nil, b.closure(coro, nil, b.tup()))
	if a := p.tcx.CodegenFnAttrs(f); a.Inline != middle.InlineNone || !a.Has(middle.AttrCold) {
		t.Errorf("async fn constructor: %+v", *a)
	}
	if a := p.tcx.CodegenFnAttrs(coro); a.Inline != middle.InlineNever || !a.Has(middle.AttrCold) {
		t.Errorf("async fn body coroutine: %+v", *a)
	}

	// #[target_feature] async fn: the body coroutine inherits the features
	// even if #[inline(always)] (it is never inlined into its constructor).
	g := p.def(r, base.DefFn, "g", `#[target_feature(enable = "avx2")] #[inline(always)]`)
	gcoro := p.def(g, base.DefClosure, "", "")
	p.coro[gcoro] = ty.CoroutineKind{Tag: ty.DesugaredCoroutine, Desugaring: ty.DesugarAsync, Source: ty.SourceFn}
	b = newAttrsHB(g)
	p.fnItem(g, b, hir.FnHeader{Safety: hir.HeaderSafety{Safety: hir.Unsafe}}, nil, b.closure(gcoro, nil, b.tup()))
	if a := p.tcx.CodegenFnAttrs(gcoro); a.Inline != middle.InlineAlways || len(a.TargetFeatures) != 1 {
		t.Errorf("tf async body coroutine: %+v", *a)
	}
	// #[rustc_force_inline] is not propagated to the body coroutine.
	h := p.def(r, base.DefFn, "h", `#[rustc_force_inline]`)
	hcoro := p.def(h, base.DefClosure, "", "")
	p.coro[hcoro] = ty.CoroutineKind{Tag: ty.DesugaredCoroutine, Desugaring: ty.DesugarAsync, Source: ty.SourceFn}
	b = newAttrsHB(h)
	p.fnItem(h, b, hir.FnHeader{}, nil, b.closure(hcoro, nil, b.tup()))
	if a := p.tcx.CodegenFnAttrs(hcoro); a.Inline != middle.InlineNone {
		t.Errorf("force inline propagated: %+v", *a)
	}
}
