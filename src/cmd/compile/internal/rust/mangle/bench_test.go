package mangle

import (
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/ty"
)

// benchInstances builds n distinct instances of four shapes over nested
// generic types of the test crate.
func benchInstances(tb testing.TB, h *harness, n int) []ty.Instance {
	p := h.defs["mangle_test::p"]
	two := h.defs["mangle_test::two"]
	get := h.defs["mangle_test::{impl#15}::get"]
	clo := h.defs["mangle_test::gen_closure::{closure#0}"]
	w := h.info[h.defs["mangle_test::W"]].adt
	pair := h.info[h.defs["mangle_test::Pair"]].adt
	en := h.info[h.defs["mangle_test::En"]].adt
	arr := h.info[h.defs["mangle_test::Arr"]].adt
	vec := h.mustType(tb, "alloc::vec::Vec<mangle_test::W<u8>>")
	wrap := func(a *ty.Ty) *ty.Ty { return ty.NewAdt(w, ty.NewArgsFromTys(a)) }
	insts := make([]ty.Instance, 0, n)
	for i := range n {
		arrTy := ty.NewAdt(arr, ty.NewArgs(ty.ConstArg(ty.NewUsizeConst(uint64(i%7)))))
		inner := ty.NewTup(ty.NewAdt(en, ty.NewArgsFromTys(ty.Types.U16)), vec, arrTy)
		t := ty.NewAdt(pair, ty.NewArgsFromTys(wrap(ty.NewArrayUsize(ty.Types.U8, uint64(i))), inner))
		switch i % 4 {
		case 0:
			insts = append(insts, ty.NewInstance(p, ty.NewArgsFromTys(t)))
		case 1:
			insts = append(insts, ty.NewInstance(two, ty.NewArgsFromTys(t, wrap(wrap(t)))))
		case 2:
			insts = append(insts, ty.NewInstance(get, ty.NewArgsFromTys(wrap(ty.Types.U8), t)))
		case 3:
			u := ty.Types.Unit
			insts = append(insts, ty.NewInstance(clo, ty.NewArgsFromTys(t, u, u, u)))
		}
	}
	return insts
}

// BenchmarkMangle100k mangles 100,000 distinct instances per iteration
// (bypassing the symbol_name memo); ns/inst and allocs/inst are per
// instance.
func BenchmarkMangle100k(b *testing.B) {
	_, order := loadRustcSymbols(b)
	src := readCases(b)
	h := newCaseHarness(b, stableIDsFromSymbols(order, crateNames(src)))
	const n = 100000
	insts := benchInstances(b, h, n)
	tcx := h.tcx
	total := 0
	for _, in := range insts {
		total += len(SymbolNameForInstanceInCrate(tcx, in, WholeProgramCrate))
	}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		for _, in := range insts {
			SymbolNameForInstanceInCrate(tcx, in, WholeProgramCrate)
		}
	}
	b.StopTimer()
	b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N)/n, "ns/inst")
	b.ReportMetric(float64(total)/n, "bytes/sym")
	allocs := testing.AllocsPerRun(1, func() {
		for _, in := range insts[:1000] {
			SymbolNameForInstanceInCrate(tcx, in, WholeProgramCrate)
		}
	})
	b.ReportMetric(allocs/1000, "allocs/inst")
}

// BenchmarkTypeIdHash hashes the type arguments of 100,000 instances.
func BenchmarkTypeIdHash(b *testing.B) {
	_, order := loadRustcSymbols(b)
	src := readCases(b)
	h := newCaseHarness(b, stableIDsFromSymbols(order, crateNames(src)))
	insts := benchInstances(b, h, 100000)
	var sink base.Uint128
	b.ReportAllocs()
	for b.Loop() {
		for _, in := range insts {
			sink = TypeIdHash(h.tcx, in.Args.At(0).ExpectTy())
		}
	}
	_ = sink
}
