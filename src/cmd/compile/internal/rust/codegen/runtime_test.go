package codegen

import (
	"bytes"
	"fmt"
	"os/exec"
	"strings"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/mangle"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/ty"
)

// End-to-end tests of the synthesized runtime functions: the C `main`
// entry wrapper around a `lang_start`-shaped start function, and the
// allocator shim forwarding `__rust_*` to `__rdl_*`.

// TestRuntimeEntryWrapper: `main(argc, argv)` calls `lang_start(main:
// fn() -> i32, argc: isize, argv: *const *const u8, sigpipe: u8) ->
// isize`, which prints its arguments, calls the user main through the fn
// pointer and returns its result plus argc as the exit code.
func TestRuntimeEntryWrapper(t *testing.T) {
	w := aggWorld(t)
	printf := w.printfDecl()
	i32, isize, u8 := ty.Types.I32, ty.Types.Isize, ty.Types.U8
	argvTy := ty.NewImmPtr(ty.NewImmPtr(u8))
	mainTy := ty.NewFnPtr(ty.NewFnSig(nil, i32, false, ty.Safe, ty.AbiRust))
	// fn user_main() -> i32 { printf("user main"); 40 }
	userMain := w.fnDecl("user_main", ty.AbiRust, i32)
	{
		b := w.body(i32)
		pr := b.printer(printf, b.bb())
		pr.printf("user main\n")
		b.aggRetI32(pr.cur, 40)
		w.define(userMain, b.finish(userMain))
	}
	start := w.fnDecl("lang_start", ty.AbiRust, isize, mainTy, isize, argvTy, u8)
	w.setLang(middle.LangItemStart, start)
	{
		b := w.body(isize, mainTy, isize, argvTy, u8)
		bb := b.bb()
		pr := b.printer(printf, bb)
		pr.printf("argc %ld sigpipe %d\n", cp(b.arg(1)), b.aggI32(pr.cur, cp(b.arg(3)), u8))
		// for i in 1..argc { printf("argv %s", *argv.offset(i)) }
		i := b.aggTmp(pr.cur, isize, use_(ci(isize, 1)))
		head, body, done := b.bb(), b.bb(), b.bb()
		b.gotoBB(pr.cur, head)
		c := b.aggTmp(head, ty.Types.Bool, binop(mir.BinLt, cp(i), cp(b.arg(1))))
		b.term(head, mir.NewIf(mv(c), body, done))
		p := b.aggTmp(body, argvTy, binop(mir.BinOffset, cp(b.arg(2)), cp(i)))
		pr = b.printer(printf, body)
		pr.printf("argv %s\n", cp(p, deref))
		b.assign(pr.cur, pl(i), binop(mir.BinAdd, cp(i), ci(isize, 1)))
		b.gotoBB(pr.cur, head)
		r := b.tmp(i32)
		bb1 := b.bb()
		b.call(done, cp(b.arg(0)), pl(r), bb1)
		r64 := b.aggTmp(bb1, isize, aggCast(mir.CastIntToInt, cp(r), isize))
		b.assign(bb1, pl(0), binop(mir.BinAdd, cp(r64), cp(b.arg(1))))
		b.ret(bb1)
		w.define(start, b.finish(start))
	}
	w.hasEntry = true
	w.entry = userMain
	w.start = ty.Instance{Def: ty.Item(start)}
	exe, _ := w.build(Options{})
	var out bytes.Buffer
	cmd := exec.Command(exe, "alpha", "beta gamma")
	cmd.Stdout = &out
	err := cmd.Run()
	code := 0
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	want := "argc 3 sigpipe 0\nargv alpha\nargv beta gamma\nuser main\n"
	if out.String() != want || code != 43 {
		t.Fatalf("got exit %d, stdout:\n%s\nwant exit 43, stdout:\n%s", code, out.String(), want)
	}
}

// runtimeRustImport declares a foreign `extern "Rust"` function whose
// link name is the internal symbol of name.
func runtimeRustImport(w *world, name string, out *ty.Ty, inputs ...*ty.Ty) base.DefId {
	sym := mangle.MangleInternalSymbol(name)
	d := w.newDef(name, base.DefFn)
	w.mu.Lock()
	w.sigs[d] = ty.NewFnSig(inputs, out, false, ty.Unsafe, ty.AbiRust)
	w.typeOf[d] = ty.NewFnDef(d, ty.GenericArgs{})
	w.names[d] = sym
	w.attrs[d] = &middle.CodegenFnAttrs{Flags: middle.AttrForeignItem, SymbolName: sym}
	w.mu.Unlock()
	return d
}

// runtimeRdlC returns C definitions of std's `__rdl_*` allocator
// functions (under their mangled names) that print and call malloc.
func runtimeRdlC() string {
	sym := func(n string) string { return mangle.MangleInternalSymbol("__rdl_" + n) }
	return fmt.Sprintf(`
#include <stdio.h>
#include <stdlib.h>
void *rdl_alloc(size_t size, size_t align) __asm__(%q);
void rdl_dealloc(void *p, size_t size, size_t align) __asm__(%q);
void *rdl_realloc(void *p, size_t size, size_t align, size_t new_size) __asm__(%q);
void *rdl_alloc_zeroed(size_t size, size_t align) __asm__(%q);
void *rdl_alloc(size_t size, size_t align) {
	printf("rdl_alloc %%zu %%zu\n", size, align);
	return aligned_alloc(align, size);
}
void rdl_dealloc(void *p, size_t size, size_t align) {
	printf("rdl_dealloc %%zu %%zu\n", size, align);
	free(p);
}
void *rdl_realloc(void *p, size_t size, size_t align, size_t new_size) {
	printf("rdl_realloc %%zu %%zu %%zu\n", size, align, new_size);
	return realloc(p, new_size);
}
void *rdl_alloc_zeroed(size_t size, size_t align) {
	printf("rdl_alloc_zeroed %%zu %%zu\n", size, align);
	return calloc(1, size);
}
`, sym("alloc"), sym("dealloc"), sym("realloc"), sym("alloc_zeroed"))
}

// runtimeAllocatorMethods is rustc's ALLOCATOR_METHODS.
var runtimeAllocatorMethods = []middle.AllocatorMethod{
	{Name: "alloc", Inputs: []middle.AllocatorTy{middle.AllocTyLayout}, Output: middle.AllocTyResultPtr},
	{Name: "dealloc", Inputs: []middle.AllocatorTy{middle.AllocTyPtr, middle.AllocTyLayout}, Output: middle.AllocTyUnit},
	{Name: "realloc", Inputs: []middle.AllocatorTy{middle.AllocTyPtr, middle.AllocTyLayout, middle.AllocTyUsize}, Output: middle.AllocTyResultPtr},
	{Name: "alloc_zeroed", Inputs: []middle.AllocatorTy{middle.AllocTyLayout}, Output: middle.AllocTyResultPtr},
}

// TestRuntimeAllocatorShim: with the default allocator, `__rust_alloc`
// and friends (called with the Rust ABI) forward to the `__rdl_*` C
// functions, and `__rust_no_alloc_shim_is_unstable_v2` is defined.
func TestRuntimeAllocatorShim(t *testing.T) {
	w := aggWorld(t)
	printf := w.printfDecl()
	i32, i64, u := ty.Types.I32, ty.Types.I64, ty.Types.Usize
	bp := ty.NewMutPtr(ty.Types.U8)
	lp := ty.NewMutPtr(i64)
	alloc := runtimeRustImport(w, "__rust_alloc", bp, u, u)
	dealloc := runtimeRustImport(w, "__rust_dealloc", ty.Types.Unit, bp, u, u)
	realloc := runtimeRustImport(w, "__rust_realloc", bp, bp, u, u, u)
	zeroed := runtimeRustImport(w, "__rust_alloc_zeroed", bp, u, u)
	noShim := runtimeRustImport(w, "__rust_no_alloc_shim_is_unstable_v2", ty.Types.Unit)
	w.allocShim = middle.AllocatorShim{Kind: middle.AllocatorDefault, ErrorHandlerKind: middle.AllocatorDefault, Methods: runtimeAllocatorMethods}
	aggCObj(w, "rdl", runtimeRdlC())
	main := w.cMain()
	{
		b := w.body(i32)
		bb := b.bb()
		p, q, z := b.tmp(bp), b.tmp(bp), b.tmp(bp)
		b1, b2, b3, b4 := b.bb(), b.bb(), b.bb(), b.bb()
		b.call(bb, w.fnOp(noShim), pl(b.tmp(ty.Types.Unit)), b1)
		b.call(b1, w.fnOp(alloc), pl(p), b2, aggUsize(16), aggUsize(8))
		pi := b.aggTmp(b2, lp, aggCast(mir.CastPtrToPtr, cp(p), lp))
		b.assign(b2, pl(pi, deref), use_(ci(i64, 7)))
		pi1 := b.aggTmp(b2, lp, binop(mir.BinOffset, cp(pi), aggUsize(1)))
		b.assign(b2, pl(pi1, deref), use_(ci(i64, 9)))
		b.call(b2, w.fnOp(realloc), pl(q), b3, cp(p), aggUsize(16), aggUsize(8), aggUsize(32))
		b.call(b3, w.fnOp(zeroed), pl(z), b4, aggUsize(24), aggUsize(8))
		qi := b.aggTmp(b4, lp, aggCast(mir.CastPtrToPtr, cp(q), lp))
		qi1 := b.aggTmp(b4, lp, binop(mir.BinOffset, cp(qi), aggUsize(1)))
		zi := b.aggTmp(b4, lp, aggCast(mir.CastPtrToPtr, cp(z), lp))
		zi2 := b.aggTmp(b4, lp, binop(mir.BinOffset, cp(zi), aggUsize(2)))
		pr := b.printer(printf, b4)
		pr.printf("%ld %ld %ld\n", cp(qi, deref), cp(qi1, deref), cp(zi2, deref))
		b5, b6 := b.bb(), b.bb()
		b.call(pr.cur, w.fnOp(dealloc), pl(b.tmp(ty.Types.Unit)), b5, cp(q), aggUsize(32), aggUsize(8))
		b.call(b5, w.fnOp(dealloc), pl(b.tmp(ty.Types.Unit)), b6, cp(z), aggUsize(24), aggUsize(8))
		b.aggRetI32(b6, 0)
		w.define(main, b.finish(main))
	}
	_, res := w.build(Options{})
	nmArgs := append([]string{"--defined-only"}, res.Objects...)
	syms, err := exec.Command("nm", nmArgs...).Output()
	if err != nil {
		t.Fatalf("nm: %v", err)
	}
	for _, n := range []string{"__rust_no_alloc_shim_is_unstable_v2", "__rust_alloc", "__rust_dealloc", "__rust_realloc", "__rust_alloc_zeroed"} {
		if !strings.Contains(string(syms), mangle.MangleInternalSymbol(n)+"\n") {
			t.Errorf("%s (%s) is not defined", n, mangle.MangleInternalSymbol(n))
		}
	}
	w.expect("rdl_alloc 16 8\nrdl_realloc 16 8 32\nrdl_alloc_zeroed 24 8\n7 9 0\nrdl_dealloc 32 8\nrdl_dealloc 24 8\n", 0)
}
