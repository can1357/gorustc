package mangle

import (
	"strings"
	"sync"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/ty"
)

func (h *harness) mustType(t testing.TB, src string) *ty.Ty {
	t.Helper()
	toks, err := lex(src)
	if err != nil {
		t.Fatal(err)
	}
	ty, rest, err := h.parseType(toks, scope{})
	if err != nil || len(rest) > 0 {
		t.Fatalf("type %q: %v (rest %v)", src, err, rest)
	}
	return ty
}

var typeIdTypes = []string{
	"u8", "(u8, u16)", "mangle_test::Pair<u8, u16>", "&u8", "*const u8", "&mut u8", "*mut u8",
	"[u8; 3]", "[u8; 4]", "[u8]", "mangle_test::Arr<3>", "mangle_test::Arr<4>",
	"fn(u8)", "unsafe fn(u8)", "extern \"C\" fn(u8)", "fn(u8) -> u8", "unsafe extern \"C\" fn(u8, ...)",
	"dyn core::any::Any", "dyn core::any::Any + core::marker::Send", "dyn core::marker::Send",
	"mangle_test::W<u8>", "mangle_test::W<i8>", "mangle_test::W<mangle_test::W<u8>>",
	"mangle_test::m1::m2::Deep", "mangle_test::S0", "mangle_test::outer_impl::Local",
	"alloc::vec::Vec<u8>", "alloc::vec::Vec<u8, alloc::alloc::Global>", "alloc::boxed::Box<str>",
	"mangle_test::roots_closures::{closure#0}", "mangle_test::roots_closures::{closure#1}",
	"mangle_test::gen_closure::{closure#0}<u8>", "mangle_test::gen_closure::{closure#0}<u16>",
	"mangle_test::f0", "mangle_test::f1", "mangle_test::id<u8>", "mangle_test::id<i8>",
	"pat(u32 is 1..=4294967295)", "pat(u32 is 0..=4294967294)", "*const mangle_test::{extern#0}::Opaque",
	"(u8,)", "((u8,),)", "()", "!", "str", "char", "f32", "f64", "i128", "u128",
}

// TestTypeIdHash checks that TypeIdHash depends on type structure, paths
// and crate identities only: equal for types built independently in a
// compilation with different crate numbering and interning, different for
// near misses, and different for same-named types of different crates.
func TestTypeIdHash(t *testing.T) {
	_, order := loadRustcSymbols(t)
	src := readCases(t)
	ids := stableIDsFromSymbols(order, crateNames(src))
	h1 := newCaseHarness(t, ids)

	// The same program with every crate renumbered.
	reordered := strings.Replace(src, "crate mangle_test local\ncrate core\ncrate alloc\n", "crate core\ncrate alloc\ncrate mangle_test local\n", 1)
	if reordered == src {
		t.Fatal("crate lines not found")
	}
	h2 := newHarness()
	if err := h2.parse(reordered, ids); err != nil {
		t.Fatal(err)
	}
	middle.TypeIdHashQuery.ProvideFor(h2.tcx, TypeIdHash)

	seen := map[base.Uint128]string{}
	for _, s := range typeIdTypes {
		t1, t2 := h1.mustType(t, s), h2.mustType(t, s)
		if t1 == t2 && strings.Contains(s, "::") {
			t.Fatalf("%s: types of both compilations are identical; the test needs distinct DefIds", s)
		}
		a, b := TypeIdHash(h1.tcx, t1), h2.tcx.TypeIdHash(t2)
		if a != b {
			t.Errorf("%s: %v in one compilation, %v in the other", s, a, b)
		}
		if prev, ok := seen[a]; ok && h1.mustType(t, prev) != t1 {
			t.Errorf("%s and %s collide", prev, s)
		}
		seen[a] = s
	}
	// Vec<u8> spelled with its default allocator is the same type.
	if TypeIdHash(h1.tcx, h1.mustType(t, "alloc::vec::Vec<u8>")) != TypeIdHash(h1.tcx, h1.mustType(t, "alloc::vec::Vec<u8, alloc::alloc::Global>")) {
		t.Error("Vec<u8> and Vec<u8, Global> differ")
	}

	// Every type argument of every instance hashes uniquely.
	byHash := map[base.Uint128]*ty.Ty{}
	for _, c := range h1.insts {
		for _, a := range c.inst.Args.Slice() {
			typ := a.Ty()
			if typ == nil || typ.Flags()&(ty.HasParam|ty.HasAlias) != 0 {
				continue
			}
			k := TypeIdHash(h1.tcx, typ)
			if prev, ok := byHash[k]; ok && prev != typ {
				t.Errorf("collision between %v and %v", prev, typ)
			}
			byHash[k] = typ
		}
	}

	// Same-named types in different crates, and crates of the same name
	// with different StableIDs.
	const two = "crate a local\ncrate b\nstruct a::m::S;\nstruct b::m::S;\n"
	ha := newHarness()
	if err := ha.parse(two, map[string]uint64{"a": 11, "b": 22}); err != nil {
		t.Fatal(err)
	}
	hb := newHarness()
	if err := hb.parse(two, map[string]uint64{"a": 12, "b": 22}); err != nil {
		t.Fatal(err)
	}
	as, bs := TypeIdHash(ha.tcx, ha.mustType(t, "a::m::S")), TypeIdHash(ha.tcx, ha.mustType(t, "b::m::S"))
	if as == bs {
		t.Error("a::m::S and b::m::S collide")
	}
	if TypeIdHash(hb.tcx, hb.mustType(t, "a::m::S")) == as {
		t.Error("a::m::S does not depend on the crate's StableID")
	}
	if TypeIdHash(hb.tcx, hb.mustType(t, "b::m::S")) != bs {
		t.Error("b::m::S differs between compilations with equal StableIDs")
	}
}

// TestConcurrentMangling mangles every case from several goroutines at once
// (without the query memo) and compares with a sequential run.
func TestConcurrentMangling(t *testing.T) {
	_, order := loadRustcSymbols(t)
	src := readCases(t)
	h := newCaseHarness(t, stableIDsFromSymbols(order, crateNames(src)))
	want := make([]string, len(h.insts))
	for i, c := range h.insts {
		want[i] = SymbolNameForInstanceInCrate(h.tcx, c.inst, h.local)
	}
	var wg sync.WaitGroup
	for g := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			tcx := h.tcx.Fork()
			for k := range h.insts {
				i := (k + g*37) % len(h.insts)
				if got := SymbolNameForInstanceInCrate(tcx, h.insts[i].inst, h.local); got != want[i] {
					t.Errorf("goroutine %d: line %d: %s != %s", g, h.insts[i].line, got, want[i])
				}
				if typ := h.insts[i].inst.Args; typ.Len() > 0 && typ.At(0).Ty() != nil && typ.Flags()&(ty.HasParam|ty.HasAlias) == 0 {
					TypeIdHash(tcx, typ.At(0).Ty())
				}
			}
		}()
	}
	wg.Wait()
}
