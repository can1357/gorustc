package mono

import (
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

func TestLibraryImageRoots(t *testing.T) {
	e := newEnv(t, session.CrateBin, "app", "core", "panic_abort")
	e.crateAttr(2, "panic_runtime")
	dropGlueLang(e)
	g, gT := e.fn(1, "g", "T")
	e.body(g, gT[0]).ret()
	f, _ := e.fn(1, "f")
	e.body(f).call(fnOp(g, ty.Types.U8)).ret()
	ct, _ := e.fn(1, "comptime_only")
	e.attr(ct, "rustc_comptime", nil)
	// trait Tr { fn req(); fn provided() {} } impl Tr for S { fn req() {} }
	s := ty.NewAdt(e.strct(1, "S"), ty.GenericArgs{})
	e.needsDrop[s] = true
	tr, trM := e.trait(1, "Tr", "req", "provided")
	e.defaultness[trM[1]] = ty.Defaultness{Default: true, HasValue: true}
	impl, implM := e.impl(1, tr, s, "req")
	e.implementors[impl] = map[base.DefId]base.DefId{trM[0]: implM[0]}
	e.body(implM[0]).ret()
	e.body(trM[1]).ret()
	e.static(1, "ST", ty.Types.U8, nil)
	pr, _ := e.fn(2, "__rust_start_panic")
	e.body(pr).ret()
	appFn, _ := e.fn(0, "app_fn")
	e.body(appFn).ret()
	// An item the compiler cannot handle yet and its users are omitted.
	bad, _ := e.fn(1, "bad")
	user, _ := e.fn(1, "user")
	e.body(user).call(fnOp(bad)).call(fnOp(g, ty.Types.U16)).ret()
	// An ICE in an item's collection isolates it the same way.
	ice, _ := e.fn(1, "ice")
	iceUser, _ := e.fn(1, "ice_user")
	e.body(iceUser).call(fnOp(ice)).ret()
	middle.OptimizedMirQuery.ProvideFor(e.tcx, func(tcx *middle.Ctxt, d base.DefId) *mir.Body {
		switch d {
		case bad:
			base.Unsupportedf(base.Span{}, "test gap")
		case ice:
			base.Bugf("test invariant")
		}
		return e.mirs[d]
	})

	p := collectAndPartition(e.tcx, config{image: middle.NewLibraryImageKey([]base.CrateNum{1, 2}), hasImage: true})
	e.wantItems(&Collection{Items: p.AllMonoItems},
		"fn core::f", "fn core::g::<u8>", "fn <core::S as core::Tr>::req", "fn <core::S as core::Tr>::provided",
		"fn core::drop_glue::<core::S> - shim(Some(core::S))", "static core::ST", "fn core::g::<u16>")
	var excluded []string
	for _, x := range p.ImageExcluded {
		reason, _, _ := strings.Cut(x.Reason, "\n")
		excluded = append(excluded, fmt.Sprintf("%s: %s [%s internal=%v]", x.Symbol, reason, x.Stage, x.Internal))
		if slices.Contains(p.ExportedSymbols, x.Symbol) {
			t.Errorf("excluded %s is exported", x.Symbol)
		}
	}
	want := []string{
		"sym:core::bad: test gap [collect internal=false]",
		"sym:core::ice: internal compiler error: test invariant [collect internal=true]",
		"sym:core::ice_user: uses fn core::ice [collect internal=false]",
		"sym:core::user: uses fn core::bad [collect internal=false]",
	}
	if !slices.Equal(excluded, want) {
		t.Errorf("excluded = %q, want %q", excluded, want)
	}
	// The closure later stages use when they exclude more items.
	var users []string
	for _, u := range p.ImageUsersOf([]mir.MonoItem{mir.MonoFnItem(ty.NewInstance(g, ty.NewArgsFromTys(ty.Types.U8)))}) {
		users = append(users, e.tcx.MonoItemString(u.Item)+" uses "+e.tcx.MonoItemString(u.Uses))
	}
	if want := []string{"fn core::f uses fn core::g::<u8>"}; !slices.Equal(users, want) {
		t.Errorf("image users = %q, want %q", users, want)
	}

	// Strict mode: an ICE stays fatal.
	t.Setenv("GORUSTC_SYSROOT_STRICT", "1")
	func() {
		defer func() {
			if r := recover(); r == nil {
				t.Errorf("strict image collection survived an ICE")
			}
		}()
		collectAndPartition(e.tcx, config{image: middle.NewLibraryImageKey([]base.CrateNum{2, 1}), hasImage: true})
	}()
	var syms []string
	for _, it := range p.AllMonoItems {
		syms = append(syms, e.tcx.MonoItemSymbolName(it))
	}
	slices.Sort(syms)
	if !slices.Equal(p.ExportedSymbols, syms) {
		t.Errorf("exported = %v, want all %v", p.ExportedSymbols, syms)
	}
	if p.HasEntry || p.Allocator.Kind != middle.AllocatorNone {
		t.Errorf("image has entry or allocator: %+v", p)
	}
}

func TestBoundaryAwareCollection(t *testing.T) {
	e, main, cfg := binEnv(t, "panic_abort")
	e.crateAttr(2, "panic_runtime")
	h, _ := e.fn(1, "h")
	inner, _ := e.fn(1, "inner")
	e.body(inner).ret()
	e.body(h).call(fnOp(inner)).ret()
	k, _ := e.fn(0, "k")
	e.body(k).call(fnOp(h)).ret()
	e.body(main).call(fnOp(h)).call(fnOp(k)).ret()
	sp, _ := e.fn(2, "__rust_start_panic")
	e.body(sp).ret()
	e.attr(sp, "rustc_std_internal_symbol", &middle.CodegenFnAttrs{Flags: middle.AttrRustcStdInternalSymbol, SymbolName: "__rust_start_panic"})
	e.imageExports = symbolSet{"sym:core::h": true, "sym:core::lang_start::<()>": true}
	p := collectAndPartition(e.tcx, cfg)
	e.wantItems(&Collection{Items: p.AllMonoItems}, "fn main", "fn k", "fn panic_abort::__rust_start_panic")
	if want := []string{"sym:core::h", "sym:core::lang_start::<()>"}; !slices.Equal(p.ImageImports, want) {
		t.Errorf("image imports = %v, want %v", p.ImageImports, want)
	}
	// The panic runtime's std-internal items are exported for the image.
	if want := []string{"__rust_start_panic"}; !slices.Equal(p.ExportedSymbols, want) {
		t.Errorf("exported = %v, want %v", p.ExportedSymbols, want)
	}
}
