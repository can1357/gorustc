package mono

import (
	"bytes"
	"cmd/compile/internal/rust/codec"
	"fmt"
	"slices"
	"strings"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/session"
	"cmd/compile/internal/rust/ty"
)

// exportWorld builds crates app (root), dep, compiler_builtins and both
// panic runtimes with the attribute roots rustc's linked_symbols keeps.
func exportWorld(t *testing.T, kind session.CrateType) (*env, config) {
	e := newEnv(t, kind, "app", "dep", "compiler_builtins", "panic_abort", "panic_unwind")
	e.crateAttr(2, "compiler_builtins")
	e.crateAttr(3, "panic_runtime")
	e.crateAttr(4, "panic_runtime")
	e.crateAttr(1, "needs_allocator")
	e.crateAttr(1, "default_lib_allocator")
	dropGlueLang(e)
	fn := func(c base.CrateNum, name string, attr string, a *middle.CodegenFnAttrs) base.DefId {
		d, _ := e.fn(c, name)
		e.body(d).ret()
		if attr != "" {
			e.attr(d, attr, a)
		}
		return d
	}
	fn(1, "exported_c", "no_mangle", &middle.CodegenFnAttrs{Flags: middle.AttrNoMangle, SymbolName: "exported_c"})
	fn(1, "__rdl_alloc", "rustc_std_internal_symbol", &middle.CodegenFnAttrs{Flags: middle.AttrRustcStdInternalSymbol})
	fn(1, "weak_fn", "linkage", &middle.CodegenFnAttrs{Linkage: middle.LinkageWeakAny})
	fn(1, "plain", "", nil)
	fn(1, "inline_only", "inline", &middle.CodegenFnAttrs{Inline: middle.InlineHint})
	// `#[used] #[link_section = ".init_array"] static CTOR: fn() = ctor_fn;`
	ctorFn := fn(1, "ctor_fn", "", nil)
	fnPtr := ty.NewFnPtr(ty.NewFnSig(nil, ty.Types.Unit, false, ty.Safe, ty.AbiRust))
	ctor := e.static(1, "CTOR", fnPtr, e.memWithPtrs(e.fnAlloc(ty.NewInstance(ctorFn, ty.GenericArgs{}))))
	e.attr(ctor, "used", &middle.CodegenFnAttrs{Flags: middle.AttrUsedCompiler, LinkSection: ".init_array"})
	// A generic #[no_mangle]-less export candidate is never a root.
	g, _ := e.fn(1, "generic_internal", "T")
	e.attr(g, "rustc_std_internal_symbol", &middle.CodegenFnAttrs{Flags: middle.AttrRustcStdInternalSymbol})
	fn(2, "__udivti3", "no_mangle", &middle.CodegenFnAttrs{Flags: middle.AttrNoMangle, SymbolName: "__udivti3", Linkage: middle.LinkageWeakAny})
	fn(3, "__rust_start_panic_abort", "rustc_std_internal_symbol", &middle.CodegenFnAttrs{Flags: middle.AttrRustcStdInternalSymbol})
	fn(4, "__rust_start_panic_unwind", "rustc_std_internal_symbol", &middle.CodegenFnAttrs{Flags: middle.AttrRustcStdInternalSymbol})
	fn(0, "app_export", "export_name", &middle.CodegenFnAttrs{SymbolName: "app_export_sym"})
	e.static(0, "PLAIN", ty.Types.U8, nil)
	return e, config{}
}

var commonExportItems = []string{
	"fn dep::exported_c", "fn dep::__rdl_alloc", "fn dep::weak_fn", "fn dep::ctor_fn", "static dep::CTOR",
	"fn panic_abort::__rust_start_panic_abort",
	"fn app_export", "static PLAIN",
}

func TestExportedRootsCdylib(t *testing.T) {
	e, cfg := exportWorld(t, session.CrateCdylib)
	p := collectAndPartition(e.tcx, cfg)
	e.wantItems(&Collection{Items: p.AllMonoItems}, commonExportItems...)
	// `#[linkage]` alone is an extern indicator: weak_fn is exported too.
	if want := []string{"app_export_sym", "exported_c", "sym:dep::weak_fn"}; !slices.Equal(p.ExportedSymbols, want) {
		t.Errorf("exported = %v, want %v", p.ExportedSymbols, want)
	}
	if p.HasEntry {
		t.Errorf("cdylib has an entry")
	}
	// Linkage and visibility.
	for _, cgu := range p.CodegenUnits {
		for _, it := range cgu.Items {
			d := cgu.Data[it]
			s := e.tcx.MonoItemString(it)
			wantVis := mir.VisibilityHidden
			if s == "fn dep::exported_c" || s == "fn app_export" || s == "fn dep::weak_fn" {
				wantVis = mir.VisibilityDefault
			}
			if d.Visibility != wantVis {
				t.Errorf("%s: visibility %d, want %d", s, d.Visibility, wantVis)
			}
			wantLink := mir.LinkageExternal
			if s == "fn dep::weak_fn" || s == "fn compiler_builtins::__udivti3" {
				wantLink = mir.LinkageWeakAny
			}
			if d.Linkage != wantLink {
				t.Errorf("%s: linkage %d, want %d", s, d.Linkage, wantLink)
			}
		}
	}
	if p.Allocator.Kind != middle.AllocatorDefault || p.Allocator.ErrorHandlerKind != middle.AllocatorDefault || len(p.Allocator.Methods) != 5 {
		t.Errorf("allocator = %+v", p.Allocator)
	}
}

func TestExportedRootsBin(t *testing.T) {
	e, cfg := exportWorld(t, session.CrateBin)
	start, _ := e.fn(1, "lang_start", "T")
	e.lang.Set(middle.LangItemStart, start)
	e.body(start).ret()
	main, _ := e.fn(0, "main")
	e.body(main).ret()
	e.sigs[main] = ty.NewFnSig(nil, ty.Types.I32, false, ty.Safe, ty.AbiRust)
	cfg.entryFn = func(*middle.Ctxt) (base.DefId, bool) { return main, true }
	p := collectAndPartition(e.tcx, cfg)
	e.wantItems(&Collection{Items: p.AllMonoItems}, append(slices.Clone(commonExportItems), "fn main", "fn dep::lang_start::<i32>")...)
	if len(p.ExportedSymbols) != 0 {
		t.Errorf("bin exports %v", p.ExportedSymbols)
	}
	if !p.HasEntry || p.EntryFn != main || e.tcx.InstanceString(p.StartInstance) != "dep::lang_start::<i32>" {
		t.Errorf("entry = %v %v %s", p.HasEntry, p.EntryFn, e.tcx.InstanceString(p.StartInstance))
	}
	for _, cgu := range p.CodegenUnits {
		for _, it := range cgu.Items {
			if cgu.Data[it].Visibility != mir.VisibilityHidden {
				t.Errorf("%s is not hidden in a bin", e.tcx.MonoItemString(it))
			}
		}
	}
}

func TestPanicUnwindRuntimeSelected(t *testing.T) {
	e, cfg := exportWorld(t, session.CrateCdylib)
	e.sess.Opts.Panic = session.PanicUnwind
	c := e.collect(cfg)
	got := e.itemStrings(c)
	if !slices.Contains(got, "fn panic_unwind::__rust_start_panic_unwind") || slices.Contains(got, "fn panic_abort::__rust_start_panic_abort") {
		t.Errorf("wrong panic runtime:\n%s", strings.Join(got, "\n"))
	}
}

func TestExternalSymbolsAndGlobalAllocator(t *testing.T) {
	e, main, cfg := binEnv(t)
	e.crateAttr(1, "needs_allocator")
	// `#[global_allocator]` expansion: a std-internal `__rust_alloc`.
	ga, _ := e.fn(0, "__rust_alloc")
	e.body(ga).ret()
	e.attr(ga, "rustc_std_internal_symbol", &middle.CodegenFnAttrs{Flags: middle.AttrRustcStdInternalSymbol})
	fm := e.free(e.def(e.roots[0], ty.DPForeignMod, "", base.DefForeignMod))
	puts := e.def(fm, ty.DPValueNs, "puts", base.DefFn)
	e.typeOf[puts] = fnTy(puts)
	e.cgAttrs[puts] = &middle.CodegenFnAttrs{Flags: middle.AttrForeignItem, SymbolName: "puts"}
	weak := e.def(fm, ty.DPValueNs, "statx", base.DefStatic)
	e.typeOf[weak] = ty.Types.Usize
	e.cgAttrs[weak] = &middle.CodegenFnAttrs{Flags: middle.AttrForeignItem, SymbolName: "statx", ImportLinkage: middle.LinkageExternalWeak}
	e.body(main).call(fnOp(puts)).assign(ty.Types.Usize, &mir.Use{Operand: ptrConst(e.staticAlloc(weak), ty.NewImmRef(ty.Types.Usize))}).ret()
	p := collectAndPartition(e.tcx, cfg)
	want := []middle.ExternalSymbol{{Name: "puts", Def: puts}, {Name: "statx", Def: weak, IsStatic: true, Weak: true}}
	if !slices.Equal(p.ExternalSymbols, want) {
		t.Errorf("external = %+v", p.ExternalSymbols)
	}
	if p.Allocator.Kind != middle.AllocatorGlobal || p.Allocator.ErrorHandlerKind != middle.AllocatorDefault || len(p.Allocator.Methods) != 1 {
		t.Errorf("allocator = %+v", p.Allocator)
	}
}

func TestPrintMonoItems(t *testing.T) {
	e, main, cfg := binEnv(t)
	f, _ := e.fn(0, "f", "T")
	e.body(f).ret()
	e.body(main).call(fnOp(f, ty.Types.Bool)).ret()
	e.static(0, "S", ty.Types.U8, nil)
	var b bytes.Buffer
	if err := PrintMonoItems(e.tcx, &b, collectAndPartition(e.tcx, cfg)); err != nil {
		t.Fatal(err)
	}
	var items []string
	for _, l := range strings.Split(strings.TrimSpace(b.String()), "\n") {
		if !strings.HasPrefix(l, "MONO_ITEM ") || !strings.Contains(l, " @@ cgu.") || !strings.HasSuffix(l, "[External]") {
			t.Errorf("bad line %q", l)
		}
		items = append(items, strings.TrimPrefix(l[:strings.Index(l, " @@")], "MONO_ITEM "))
	}
	if want := []string{"fn core::lang_start::<()>", "fn f::<bool>", "fn main", "static S"}; !slices.Equal(items, want) {
		t.Errorf("items = %v, want %v", items, want)
	}
}

// bigWorld builds a call DAG of generic functions with drop glue, vtables
// and statics, large enough to exercise parallel scheduling.
func bigWorld(t *testing.T) (*env, config) {
	e, main, cfg := binEnv(t)
	dg := dropGlueLang(e)
	s := ty.NewAdt(e.strct(0, "S"), ty.GenericArgs{})
	e.needsDrop[s] = true
	dynSub, _, _ := vtableWorld(e, s)
	e.shim(ty.InstanceKind{Tag: ty.InstDropGlue, Def: dg, Ty: s}).ret()
	const n = 60
	defs := make([]base.DefId, n)
	params := make([]*ty.Ty, n)
	for i := range defs {
		d, p := e.fn(0, fmt.Sprintf("g%d", i), "T")
		defs[i], params[i] = d, p[0]
	}
	unsize := mir.PointerCoercionCast(ty.PointerCoercion{Kind: ty.Unsize}, mir.CoercionImplicit)
	for i, d := range defs {
		b := e.body(d)
		if i > 0 {
			b.call(fnOp(defs[i-1], params[i]))
		}
		if i%3 == 0 && i > 0 {
			b.call(fnOp(defs[i/2], ty.NewImmRef(params[i])))
		}
		if i%7 == 0 {
			l := b.local(ty.NewImmRef(s))
			b.assign(ty.NewImmRef(dynSub), &mir.Cast{Kind: unsize, Operand: mir.CopyOf(mir.PlaceFromLocal(l)), Ty: ty.NewImmRef(dynSub)})
			b.drop(s)
		}
		b.ret()
	}
	mb := e.body(main)
	for _, t := range []*ty.Ty{ty.Types.I32, ty.Types.U8, ty.Types.Bool, s} {
		mb.call(fnOp(defs[n-1], t))
	}
	mb.ret()
	for i := range 10 {
		st := e.static(0, fmt.Sprintf("ST%d", i), ty.Types.U8, nil)
		e.statics[st] = e.memWithPtrs(e.fnAlloc(ty.NewInstance(defs[i*5], ty.NewArgsFromTys(ty.Types.U16))))
	}
	return e, cfg
}

func TestDeterminismUnderShuffledScheduling(t *testing.T) {
	e, cfg := bigWorld(t)
	render := func(cfg config) string {
		p := collectAndPartition(e.tcx, cfg)
		var b bytes.Buffer
		if err := PrintMonoItems(e.tcx, &b, p); err != nil {
			t.Fatal(err)
		}
		col := e.collect(cfg)
		for _, it := range col.Items {
			fmt.Fprintf(&b, "%s <-", e.tcx.MonoItemString(it))
			for _, u := range col.Usage.UserItems(it) {
				fmt.Fprintf(&b, " %s", e.tcx.MonoItemString(u))
			}
			b.WriteByte('\n')
		}
		return b.String()
	}
	base := render(config{entryFn: cfg.entryFn, workers: 1})
	if n := strings.Count(base, "MONO_ITEM"); n < 200 {
		t.Fatalf("world too small: %d items", n)
	}
	for i := range 100 {
		c := config{entryFn: cfg.entryFn, workers: 1 + i%8, shuffleSeed: int64(i + 1)}
		if got := render(c); got != base {
			t.Fatalf("run %d (workers %d) differs:\n%s\n---\n%s", i, c.workers, got, base)
		}
	}
}

func TestCrossCrateInlinable(t *testing.T) {
	e := newEnv(t, session.CrateBin, "app")
	ctor := e.tcx.CreateDef(e.roots[0], ty.DefPathData{Kind: ty.DPCtor}, middle.DefData{Kind: base.DefCtor})
	exported, _ := e.fn(0, "exported")
	e.cgAttrs[exported] = &middle.CodegenFnAttrs{Flags: middle.AttrNoMangle, SymbolName: "exported"}
	intr, _ := e.fn(0, "intr")
	e.intrinsics[intr] = &ty.IntrinsicDef{Name: "intr"}
	st := e.static(0, "S", ty.Types.U8, nil)
	for d, want := range map[base.DefId]bool{ctor: true, exported: false, intr: true, st: false} {
		if got := crossCrateInlinable(e.tcx, d); got != want {
			t.Errorf("cross_crate_inlinable(%s) = %v, want %v", e.tcx.DefPathStr(d), got, want)
		}
	}
	if isTriviallyPureCloneCopy(ty.NewMutRef(ty.Types.U8)) || !isTriviallyPureCloneCopy(ty.NewTup(ty.Types.U8, ty.Types.Bool)) {
		t.Errorf("isTriviallyPureCloneCopy")
	}
}

func TestCompilerBuiltinsAreLazy(t *testing.T) {
	e, main, cfg := binEnv(t, "compiler_builtins")
	e.crateAttr(2, "compiler_builtins")
	builtin := func(name string, a *middle.CodegenFnAttrs) base.DefId {
		d, _ := e.fn(2, name)
		e.body(d).ret()
		e.attr(d, "no_mangle", a)
		return d
	}
	nm := func(sym string) *middle.CodegenFnAttrs {
		return &middle.CodegenFnAttrs{Flags: middle.AttrNoMangle, SymbolName: sym, Linkage: middle.LinkageWeakAny}
	}
	helper, _ := e.fn(2, "helper")
	e.body(helper).ret()
	udiv := builtin("__udivti3", nm("__udivti3"))
	e.body(udiv).call(fnOp(helper)).ret()
	builtin("__referenced", nm("__referenced"))
	builtin("__unreferenced", nm("__unreferenced"))
	probe, _ := e.fn(2, "__rust_probestack")
	e.attr(probe, "rustc_std_internal_symbol", &middle.CodegenFnAttrs{Flags: middle.AttrRustcStdInternalSymbol | middle.AttrNaked})
	used := e.static(2, "USED", ty.Types.U8, nil)
	e.attr(used, "used", &middle.CodegenFnAttrs{Flags: middle.AttrUsedCompiler})
	e.libcalls = []string{"__udivti3", "memcpy"}
	// extern "C" { fn __referenced(); } in the root crate.
	fm := e.free(e.def(e.roots[0], ty.DPForeignMod, "", base.DefForeignMod))
	ext := e.def(fm, ty.DPValueNs, "__referenced", base.DefFn)
	e.typeOf[ext] = fnTy(ext)
	e.cgAttrs[ext] = &middle.CodegenFnAttrs{Flags: middle.AttrForeignItem, SymbolName: "__referenced"}
	e.body(main).call(fnOp(ext)).ret()
	p := collectAndPartition(e.tcx, cfg)
	e.wantItems(&Collection{Items: p.AllMonoItems}, want(
		"fn compiler_builtins::__udivti3", "fn compiler_builtins::helper",
		"fn compiler_builtins::__referenced", "static compiler_builtins::USED")...)
	// The referenced builtin is defined here, so it is not external.
	if len(p.ExternalSymbols) != 0 {
		t.Errorf("external = %+v", p.ExternalSymbols)
	}
}

func TestItemRecords(t *testing.T) {
	e, main, cfg := binEnv(t)
	f, _ := e.fn(0, "f", "T")
	e.body(f).ret()
	fm := e.free(e.def(e.roots[0], ty.DPForeignMod, "", base.DefForeignMod))
	puts := e.def(fm, ty.DPValueNs, "puts", base.DefFn)
	e.typeOf[puts] = fnTy(puts)
	e.cgAttrs[puts] = &middle.CodegenFnAttrs{Flags: middle.AttrForeignItem, SymbolName: "puts"}
	e.body(main).call(fnOp(f, ty.Types.U8)).call(fnOp(puts)).call(fnOp(f, ty.Types.U8)).ret()
	middle.DefPathHashQuery.ProvideFor(e.tcx, func(_ *middle.Ctxt, d base.DefId) uint64 { return uint64(d.Index)<<8 | uint64(d.Krate) })
	c := e.collect(cfg)
	recs := c.Records(e.tcx)
	var mainRec ItemRecord
	for _, r := range recs {
		if r.Symbol == "sym:main" {
			mainRec = r
		}
	}
	if !slices.Equal(mainRec.Used, []string{"sym:f::<u8>"}) || len(mainRec.Foreign) != 1 || mainRec.Foreign[0] != (ForeignRef{Symbol: "puts"}) {
		t.Fatalf("main record = %+v", mainRec)
	}
	if mainRec.DefPathHash != uint64(main.Index)<<8 {
		t.Errorf("def path hash = %x", mainRec.DefPathHash)
	}
	seen := map[[16]byte]string{}
	for _, r := range recs {
		if r.Hash == ([16]byte{}) || seen[r.Hash] != "" {
			t.Errorf("identity of %s = %x (also %q)", r.Symbol, r.Hash, seen[r.Hash])
		}
		seen[r.Hash] = r.Symbol
	}
	var w codec.Writer
	for i := range recs {
		recs[i].Encode(&w)
	}
	rd := codec.NewReader(w.Bytes())
	for i := range recs {
		got := DecodeItemRecord(rd)
		if fmt.Sprint(got) != fmt.Sprint(recs[i]) {
			t.Errorf("roundtrip %d: %+v != %+v", i, got, recs[i])
		}
	}
	if !rd.Done() {
		t.Errorf("trailing bytes")
	}
}
