package codegen

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/session"
	"cmd/compile/internal/rust/ty"
)

// End-to-end tests of unwinding (session panic=unwind): calls with
// UnwindCleanup edges become invokes whose landing pads run cleanup blocks
// ending in UnwindResume; a foreign exception (custom exception class)
// raised by a C helper with _Unwind_RaiseException unwinds through the
// generated frames and is caught at the top by a C++ `catch (...)`. The
// personality routine `rust_eh_personality` is a minimal C implementation
// that understands the LSDAs the backend emits.

// unwindRtC is the C runtime of the unwinding tests.
const unwindRtC = `
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <unwind.h>

#define TEST_CLASS 0x474f525553540000ULL /* "GORUST\0\0" */

static const unsigned char *uleb(const unsigned char *p, uint64_t *v) {
	uint64_t r = 0; int s = 0; unsigned char c;
	do { c = *p++; r |= (uint64_t)(c & 0x7f) << s; s += 7; } while (c & 0x80);
	*v = r; return p;
}

// rust_eh_personality: call sites with a landing pad and an action are
// handlers (catch-all), those without an action are cleanups.
_Unwind_Reason_Code rust_eh_personality(int version, _Unwind_Action actions, uint64_t cls,
		struct _Unwind_Exception *exc, struct _Unwind_Context *ctx) {
	const unsigned char *p = _Unwind_GetLanguageSpecificData(ctx);
	if (!p) return _URC_CONTINUE_UNWIND;
	int before = 0;
	uintptr_t ip = _Unwind_GetIPInfo(ctx, &before);
	if (!before) ip--;
	uintptr_t start = _Unwind_GetRegionStart(ctx);
	uint64_t v, len;
	p++; /* LPStart: omitted */
	if (*p++ != 0xff) p = uleb(p, &v); /* TType offset */
	p++; /* call-site encoding: uleb128 */
	p = uleb(p, &len);
	const unsigned char *end = p + len;
	while (p < end) {
		uint64_t cs, cl, lp, action;
		p = uleb(p, &cs); p = uleb(p, &cl); p = uleb(p, &lp); p = uleb(p, &action);
		if (ip < start + cs || ip >= start + cs + cl) continue;
		if (lp == 0) return _URC_CONTINUE_UNWIND;
		if (actions & _UA_SEARCH_PHASE) return action ? _URC_HANDLER_FOUND : _URC_CONTINUE_UNWIND;
		_Unwind_SetGR(ctx, __builtin_eh_return_data_regno(0), (uintptr_t)exc);
		_Unwind_SetGR(ctx, __builtin_eh_return_data_regno(1), action);
		_Unwind_SetIP(ctx, start + lp);
		return _URC_INSTALL_CONTEXT;
	}
	printf("personality: call site not found\n");
	abort();
}

static void cleanup_exc(_Unwind_Reason_Code r, struct _Unwind_Exception *e) {
	printf("exception freed\n");
	free(e);
}

// raise_foreign raises a foreign exception if code != 0.
void raise_foreign(long code) {
	if (code == 0) return;
	struct _Unwind_Exception *e = calloc(1, sizeof *e);
	e->exception_class = TEST_CLASS;
	e->exception_cleanup = cleanup_exc;
	printf("raise %ld\n", code);
	_Unwind_Reason_Code r = _Unwind_RaiseException(e);
	printf("raise failed: %d\n", r);
	exit(3);
}
`

// unwindCatchCC catches every exception, foreign ones included.
const unwindCatchCC = `
#include <cstdio>
extern "C" long rt_try(void (*f)(long), long arg) {
	try {
		f(arg);
		return 0;
	} catch (...) {
		std::printf("caught\n");
		return 1;
	}
}
`

// unwindRuntime compiles the C and C++ helpers into w's program.
func unwindRuntime(w *world) {
	w.t.Helper()
	aggCObj(w, "rt", unwindRtC)
	dir := w.t.TempDir()
	src, obj := filepath.Join(dir, "catch.cc"), filepath.Join(dir, "catch.o")
	if err := os.WriteFile(src, []byte(unwindCatchCC), 0o644); err != nil {
		w.t.Fatal(err)
	}
	if out, err := exec.Command("c++", "-c", "-O1", "-o", obj, src).CombinedOutput(); err != nil {
		w.t.Skipf("no C++ compiler: %v\n%s", err, out)
	}
	lib, err := exec.Command("c++", "-print-file-name=libstdc++.so").Output()
	if err != nil {
		w.t.Fatalf("locating libstdc++: %v", err)
	}
	w.extraObjs = append(w.extraObjs, obj, strings.TrimSpace(string(lib)))
}

// unwindWorld is a world with panic=unwind, a trait environment and the
// unwinding runtime.
type unwindWorld struct {
	w      *world
	d      *dynEnv
	printf base.DefId
	exit   base.DefId
	raise  base.DefId
	try    base.DefId
	runPtr *ty.Ty
}

func newUnwindWorld(t *testing.T, strategy session.PanicStrategy) *unwindWorld {
	w, d := dynWorld(t)
	w.tcx.Sess().Opts.Panic = strategy
	unwindRuntime(w)
	u := &unwindWorld{w: w, d: d, printf: w.printfDecl(), exit: aggExitDecl(w)}
	i64 := ty.Types.I64
	u.raise = w.foreignFn("raise_foreign", false, ty.Types.Unit, i64)
	w.mu.Lock()
	w.sigs[u.raise] = ty.NewFnSig([]*ty.Ty{i64}, ty.Types.Unit, false, ty.Unsafe, ty.AbiCUnwind)
	w.mu.Unlock()
	u.runPtr = ty.NewFnPtr(ty.NewFnSig([]*ty.Ty{i64}, ty.Types.Unit, false, ty.Safe, ty.AbiCUnwind))
	u.try = w.foreignFn("rt_try", false, i64, u.runPtr, i64)
	return u
}

// main defines `main` calling rt_try(run, arg) for each arg and printing
// the results.
func (u *unwindWorld) main(run base.DefId, args ...int64) {
	w := u.w
	main := w.cMain()
	b := w.body(ty.Types.I32)
	cur := b.bb()
	for _, a := range args {
		f := b.aggTmp(cur, u.runPtr, aggCoerce(ty.ReifyFnPointer, w.fnOp(run), u.runPtr))
		r := b.tmp(ty.Types.I64)
		next := b.bb()
		b.call(cur, w.fnOp(u.try), pl(r), next, cp(f), ci(ty.Types.I64, a))
		pr := b.printer(u.printf, next)
		pr.printf("try %ld -> %ld\n", ci(ty.Types.I64, a), cp(r))
		cur = pr.cur
	}
	b.aggRetI32(cur, 0)
	w.define(main, b.finish(main))
}

// runDecl declares `extern "C-unwind" fn name(x: i64)`.
func (u *unwindWorld) runDecl(name string) base.DefId {
	return u.w.fnDecl(name, ty.AbiCUnwind, ty.Types.Unit, ty.Types.I64)
}

// buildCleanupChain defines `inner(x: i64)` (Rust ABI) calling
// raise_foreign(x) with a cleanup printing a value computed before the
// call, and `run(x)` calling inner(x * 10) under a cleanup of its own.
func (u *unwindWorld) buildCleanupChain() base.DefId {
	w := u.w
	i64 := ty.Types.I64
	inner := w.fnDecl("inner", ty.AbiRust, ty.Types.Unit, i64)
	{
		b := w.body(ty.Types.Unit, i64)
		bb, ok, cl := b.bb(), b.bb(), b.cleanupBB()
		y := b.aggTmp(bb, i64, binop(mir.BinAdd, cp(b.arg(0)), ci(i64, 5)))
		b.aggCallAt(bb, base.Span{}, w.fnOp(u.raise), pl(b.tmp(ty.Types.Unit)), ok, mir.UnwindActionCleanup(cl), cp(b.arg(0)))
		pr := b.printer(u.printf, ok)
		pr.printf("inner ok %ld\n", cp(y))
		b.ret(pr.cur)
		u.cleanupPrint(b, cl, "cleanup inner %ld\n", cp(y))
		w.define(inner, b.finish(inner))
	}
	run := u.runDecl("run")
	{
		b := w.body(ty.Types.Unit, i64)
		bb, ok, cl := b.bb(), b.bb(), b.cleanupBB()
		x := b.aggTmp(bb, i64, binop(mir.BinMul, cp(b.arg(0)), ci(i64, 10)))
		b.aggCallAt(bb, base.Span{}, w.fnOp(inner), pl(b.tmp(ty.Types.Unit)), ok, mir.UnwindActionCleanup(cl), cp(x))
		pr := b.printer(u.printf, ok)
		pr.printf("run ok\n")
		b.ret(pr.cur)
		u.cleanupPrint(b, cl, "cleanup run %ld\n", cp(b.arg(0)))
		w.define(run, b.finish(run))
	}
	return run
}

// cleanupPrint fills cleanup block cl with a printf (in cleanup blocks
// whose calls terminate on unwind) followed by UnwindResume.
func (u *unwindWorld) cleanupPrint(b *bodyB, cl mir.BasicBlock, format string, args ...mir.Operand) {
	next := b.cleanupBB()
	all := append([]mir.Operand{u.w.cstr(format)}, args...)
	b.aggCallAt(cl, base.Span{}, u.w.fnOp(u.printf), pl(b.tmp(ty.Types.I32)), next, mir.UnwindActionTerminate(mir.TerminateInCleanup), all...)
	b.term(next, &mir.UnwindResume{})
}

// TestUnwindCleanupResume: a foreign exception unwinds through two
// generated frames, running each cleanup block (values computed before
// the invoke stay live in the landing pads) before the C++ catch.
func TestUnwindCleanupResume(t *testing.T) {
	u := newUnwindWorld(t, session.PanicUnwind)
	u.main(u.buildCleanupChain(), 0, 3, 0)
	u.w.expect("inner ok 5\nrun ok\ntry 0 -> 0\n"+
		"raise 30\ncleanup inner 35\ncleanup run 3\ncaught\nexception freed\ntry 3 -> 1\n"+
		"inner ok 5\nrun ok\ntry 0 -> 0\n", 0)
}

// TestUnwindAbortStrategy: with panic=abort the same MIR has no landing
// pads: the exception passes through without running cleanups.
func TestUnwindAbortStrategy(t *testing.T) {
	u := newUnwindWorld(t, session.PanicAbort)
	u.main(u.buildCleanupChain(), 2)
	u.w.expect("raise 20\ncaught\nexception freed\ntry 2 -> 1\n", 0)
}

// TestUnwindDropInCleanup: cleanup blocks that drop locals (Drop
// terminators calling drop glue, in reverse order) before resuming, and
// the normal-path drops.
func TestUnwindDropInCleanup(t *testing.T) {
	u := newUnwindWorld(t, session.PanicUnwind)
	w, d := u.w, u.d
	i32, i64 := ty.Types.I32, ty.Types.I64
	w.setLang(middle.LangItemPanicInCleanup, aggStub(w, u.printf, u.exit, "panic_in_cleanup", "panic in a destructor during cleanup\n", 134))
	noisy := w.structTy("Noisy", ty.ReprOptions{}, i32)
	drop := w.fnDecl("Noisy_drop", ty.AbiRust, ty.Types.Unit, ty.NewMutRef(noisy))
	{
		b := w.body(ty.Types.Unit, ty.NewMutRef(noisy))
		pr := b.printer(u.printf, b.bb())
		pr.printf("drop %d\n", cp(b.arg(0), deref, fld(0, i32)))
		b.ret(pr.cur)
		w.define(drop, b.finish(drop))
	}
	d.dropImpl(noisy, drop)
	d.defineDropGlue(noisy, func(b *bodyB, bb mir.BasicBlock, self mir.Local) mir.BasicBlock {
		r := b.aggTmp(bb, ty.NewMutRef(noisy), aggRefMut(pl(self, deref)))
		next := b.bb()
		b.call(bb, w.fnOp(drop), pl(b.tmp(ty.Types.Unit)), next, mv(r))
		return next
	})
	run := u.runDecl("run")
	{
		b := w.body(ty.Types.Unit, i64)
		bb, ok := b.bb(), b.bb()
		a := b.aggTmp(bb, noisy, aggAdt(noisy, 0, ci(i32, 1)))
		bv := b.aggTmp(bb, noisy, aggAdt(noisy, 0, ci(i32, 2)))
		cl1, cl2, res := b.cleanupBB(), b.cleanupBB(), b.cleanupBB()
		b.aggCallAt(bb, base.Span{}, w.fnOp(u.raise), pl(b.tmp(ty.Types.Unit)), ok, mir.UnwindActionCleanup(cl1), cp(b.arg(0)))
		b.term(cl1, &mir.Drop{Place: pl(bv), Target: cl2, Unwind: mir.UnwindActionTerminate(mir.TerminateInCleanup), Drop: mir.NoBlock})
		b.term(cl2, &mir.Drop{Place: pl(a), Target: res, Unwind: mir.UnwindActionTerminate(mir.TerminateInCleanup), Drop: mir.NoBlock})
		b.term(res, &mir.UnwindResume{})
		pr := b.printer(u.printf, ok)
		pr.printf("ok\n")
		n1 := b.bb()
		b.term(pr.cur, &mir.Drop{Place: pl(bv), Target: n1, Unwind: mir.UnwindActionCleanup(cl2), Drop: mir.NoBlock})
		n2 := b.dropTerm(n1, pl(a))
		b.ret(n2)
		w.define(run, b.finish(run))
	}
	u.main(run, 0, 4)
	w.expect("ok\ndrop 2\ndrop 1\ntry 0 -> 0\nraise 4\ndrop 2\ndrop 1\ncaught\nexception freed\ntry 4 -> 1\n", 0)
}

// TestUnwindTerminate: a call whose unwind action is Terminate calls the
// panic_cannot_unwind lang item when the callee unwinds.
func TestUnwindTerminate(t *testing.T) {
	u := newUnwindWorld(t, session.PanicUnwind)
	w := u.w
	w.setLang(middle.LangItemPanicCannotUnwind, aggStub(w, u.printf, u.exit, "panic_cannot_unwind", "panic in a function that cannot unwind\n", 134))
	run := u.runDecl("run")
	{
		b := w.body(ty.Types.Unit, ty.Types.I64)
		bb, ok := b.bb(), b.bb()
		b.aggCallAt(bb, base.Span{}, w.fnOp(u.raise), pl(b.tmp(ty.Types.Unit)), ok, mir.UnwindActionTerminate(mir.TerminateAbi), cp(b.arg(0)))
		pr := b.printer(u.printf, ok)
		pr.printf("ok\n")
		b.ret(pr.cur)
		w.define(run, b.finish(run))
	}
	u.main(run, 0, 1)
	w.expect("ok\ntry 0 -> 0\nraise 1\npanic in a function that cannot unwind\n", 134)
}

// TestUnwindTerminateInCleanup: an UnwindTerminate terminator in a cleanup
// block calls panic_in_cleanup.
func TestUnwindTerminateInCleanup(t *testing.T) {
	u := newUnwindWorld(t, session.PanicUnwind)
	w := u.w
	w.setLang(middle.LangItemPanicInCleanup, aggStub(w, u.printf, u.exit, "panic_in_cleanup", "panic in a destructor during cleanup\n", 134))
	run := u.runDecl("run")
	{
		b := w.body(ty.Types.Unit, ty.Types.I64)
		bb, ok, cl := b.bb(), b.bb(), b.cleanupBB()
		b.aggCallAt(bb, base.Span{}, w.fnOp(u.raise), pl(b.tmp(ty.Types.Unit)), ok, mir.UnwindActionCleanup(cl), cp(b.arg(0)))
		b.ret(ok)
		b.term(cl, &mir.UnwindTerminate{Reason: mir.TerminateInCleanup})
		w.define(run, b.finish(run))
	}
	u.main(run, 0, 5)
	w.expect("try 0 -> 0\nraise 5\npanic in a destructor during cleanup\n", 134)
}
