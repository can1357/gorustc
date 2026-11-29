package codegen

import (
	"testing"

	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/ty"
)

// tlsHelper drives the Rust functions from C threads: per-thread values of
// an initialized TLS static, a zero-initialized (.tbss) one, and a TLS
// static whose initializer holds a relocation.
const tlsHelper = `
#include <pthread.h>
#include <stdio.h>
#include <stdint.h>
extern uint64_t tls_bump(uint64_t k);
extern uint64_t tls_zero_bump(void);
extern const char *tls_name(void);
extern uint64_t tls_foreign(void);
__thread uint64_t c_tls = 5;
static void *child(void *arg) {
	(void)arg;
	for (int i = 0; i < 3; i++) printf("child %llu\n", (unsigned long long)tls_bump(1));
	printf("child zero %llu %s\n", (unsigned long long)tls_zero_bump(), tls_name());
	return 0;
}
int main(void) {
	printf("main %llu\n", (unsigned long long)tls_bump(10));
	printf("main zero %llu\n", (unsigned long long)tls_zero_bump());
	pthread_t th;
	pthread_create(&th, 0, child, 0);
	pthread_join(th, 0);
	printf("main %llu\n", (unsigned long long)tls_bump(10));
	printf("main zero %llu %s\n", (unsigned long long)tls_zero_bump(), tls_name());
	c_tls = 9;
	printf("foreign %llu\n", (unsigned long long)tls_foreign());
	return 0;
}
`

// TestThreadLocalStatics: #[thread_local] statics in .tdata/.tbss, read
// and written through ThreadLocalRef from two threads.
func TestThreadLocalStatics(t *testing.T) {
	w := newWorld(t)
	u64 := ty.Types.U64
	cstr := ty.NewImmPtr(ty.Types.U8)
	tlsAttrs := &middle.CodegenFnAttrs{Flags: middle.AttrThreadLocal}

	init := mir.NewAllocation(8, 8, true, ty.Immut)
	putU64(init.Bytes, 100)
	counter := w.static("TLS_COUNTER", u64, true, init)
	w.setAttrs(counter, tlsAttrs)
	zero := w.static("TLS_ZERO", u64, true, mir.NewAllocation(8, 8, true, ty.Immut))
	w.setAttrs(zero, tlsAttrs)
	nameAlloc := mir.NewAllocation(8, 8, true, ty.Immut)
	nameAlloc.Provenance.InsertPtr(0, mir.ProvenanceOf(w.memAlloc([]byte("tls-str\x00"), 1)))
	name := w.static("TLS_NAME", cstr, true, nameAlloc)
	w.setAttrs(name, tlsAttrs)

	// extern "C" fn tls_bump(k: u64) -> u64 { TLS_COUNTER += k; TLS_COUNTER }
	bump := w.fnDecl("tls_bump", ty.AbiC, u64, u64)
	{
		b := w.body(u64, u64)
		bb := b.bb()
		p := b.tmp(ty.NewMutPtr(u64))
		b.assign(bb, pl(p), &mir.ThreadLocalRef{Def: counter})
		b.assign(bb, pl(p, deref), binop(mir.BinAdd, cp(p, deref), cp(b.arg(0))))
		b.assign(bb, pl(0), use_(cp(p, deref)))
		b.ret(bb)
		w.define(bump, b.finish(bump))
	}
	zbump := w.fnDecl("tls_zero_bump", ty.AbiC, u64)
	{
		b := w.body(u64)
		bb := b.bb()
		p := b.tmp(ty.NewMutPtr(u64))
		b.assign(bb, pl(p), &mir.ThreadLocalRef{Def: zero})
		b.assign(bb, pl(p, deref), binop(mir.BinAdd, cp(p, deref), ci(u64, 1)))
		b.assign(bb, pl(0), use_(cp(p, deref)))
		b.ret(bb)
		w.define(zbump, b.finish(zbump))
	}
	nm := w.fnDecl("tls_name", ty.AbiC, cstr)
	{
		b := w.body(cstr)
		bb := b.bb()
		p := b.tmp(ty.NewMutPtr(cstr))
		b.assign(bb, pl(p), &mir.ThreadLocalRef{Def: name})
		b.assign(bb, pl(0), use_(cp(p, deref)))
		b.ret(bb)
		w.define(nm, b.finish(nm))
	}
	// extern "C" { #[thread_local] static c_tls: u64; } read by tls_foreign.
	ctls := stForeign(w, "c_tls", u64, middle.LinkageNone)
	w.setAttrs(ctls, &middle.CodegenFnAttrs{Flags: middle.AttrForeignItem | middle.AttrThreadLocal, SymbolName: "c_tls"})
	fr := w.fnDecl("tls_foreign", ty.AbiC, u64)
	{
		b := w.body(u64)
		bb := b.bb()
		p := b.tmp(ty.NewImmPtr(u64))
		b.assign(bb, pl(p), &mir.ThreadLocalRef{Def: ctls})
		b.assign(bb, pl(0), use_(cp(p, deref)))
		b.ret(bb)
		w.define(fr, b.finish(fr))
	}
	ciCompile(t, w, tlsHelper)
	w.expect("main 110\nmain zero 1\nchild 101\nchild 102\nchild 103\nchild zero 1 tls-str\nmain 120\nmain zero 2 tls-str\nforeign 9\n", 0)
}
