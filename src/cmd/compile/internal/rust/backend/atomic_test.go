package backend

import (
	"fmt"
	"testing"
)

func atomicCases() []opCase {
	var cs []opCase
	for _, t := range []Type{I8, I16, I32, I64} {
		t := t
		m := mask(t)
		s := func(x uint64) int64 { return sx(t, x) }
		// Each case keeps the operand in a stack slot, applies the atomic
		// operation and returns (operation result, memory afterwards).
		withSlot := func(name string, f func(fb *FunctionBuilder, p, a, b Value) Value, ev func(a, b uint64) (uint64, uint64)) {
			cs = append(cs, opCase{name: name + t.String(), args: []Type{t, t}, results: []Type{t, t},
				build: func(fb *FunctionBuilder, a []Value) []Value {
					slot := fb.CreateStackSlot(t.Size(), t.Size())
					p := fb.StackAddr(slot, 0)
					fb.Store(a[0], p, 0)
					r := f(fb, p, a[0], a[1])
					return []Value{r, fb.Load(t, p, 0)}
				},
				eval: func(a []uint64) []uint64 { r, mem := ev(a[0], a[1]); return []uint64{r & m, mem & m} }})
		}
		for _, ord := range []Ordering{Relaxed, SeqCst} {
			ord := ord
			withSlot(fmt.Sprintf("load%d", ord), func(fb *FunctionBuilder, p, a, b Value) Value { return fb.AtomicLoad(t, p, ord) },
				func(a, b uint64) (uint64, uint64) { return a, a })
			withSlot(fmt.Sprintf("store%d", ord), func(fb *FunctionBuilder, p, a, b Value) Value {
				fb.AtomicStore(b, p, ord)
				return fb.AtomicLoad(t, p, Acquire)
			}, func(a, b uint64) (uint64, uint64) { return b, b })
		}
		withSlot("volatile", func(fb *FunctionBuilder, p, a, b Value) Value {
			fb.VolatileStore(b, p)
			return fb.VolatileLoad(t, p)
		}, func(a, b uint64) (uint64, uint64) { return b, b })
		rmw := func(name string, op AtomicRMWOp, ev func(a, b uint64) uint64) {
			withSlot(name, func(fb *FunctionBuilder, p, a, b Value) Value { return fb.AtomicRMW(op, p, b, SeqCst) },
				func(a, b uint64) (uint64, uint64) { return a, ev(a, b) })
		}
		rmw("xchg", AtomicXchg, func(a, b uint64) uint64 { return b })
		rmw("add", AtomicAdd, func(a, b uint64) uint64 { return a + b })
		rmw("sub", AtomicSub, func(a, b uint64) uint64 { return a - b })
		rmw("and", AtomicAnd, func(a, b uint64) uint64 { return a & b })
		rmw("nand", AtomicNand, func(a, b uint64) uint64 { return ^(a & b) })
		rmw("or", AtomicOr, func(a, b uint64) uint64 { return a | b })
		rmw("xor", AtomicXor, func(a, b uint64) uint64 { return a ^ b })
		rmw("smax", AtomicSMax, func(a, b uint64) uint64 { return uint64(max(s(a), s(b))) })
		rmw("smin", AtomicSMin, func(a, b uint64) uint64 { return uint64(min(s(a), s(b))) })
		rmw("umax", AtomicUMax, func(a, b uint64) uint64 { return max(a, b) })
		rmw("umin", AtomicUMin, func(a, b uint64) uint64 { return min(a, b) })
		// Compare-exchange expecting b: succeeds iff a == b; new value is a^b+1.
		cs = append(cs, opCase{name: "cmpxchg" + t.String(), args: []Type{t, t}, results: []Type{t, I8, t},
			build: func(fb *FunctionBuilder, a []Value) []Value {
				slot := fb.CreateStackSlot(t.Size(), t.Size())
				p := fb.StackAddr(slot, 0)
				fb.Store(a[0], p, 0)
				nv := fb.Iadd(fb.Bxor(a[0], a[1]), fb.Iconst(t, 1))
				old, ok := fb.AtomicCmpXchg(p, a[1], nv, SeqCst, Relaxed)
				fb.Fence(SeqCst)
				fb.Fence(Acquire)
				fb.SpinLoopHint()
				return []Value{old, ok, fb.Load(t, p, 0)}
			},
			eval: func(a []uint64) []uint64 {
				if a[0] == a[1] {
					return []uint64{a[0], 1, (a[0] ^ a[1] + 1) & m}
				}
				return []uint64{a[0], 0, a[0]}
			}})
	}
	return cs
}

func TestAtomics(t *testing.T) {
	cs := atomicCases()
	for _, ft := range []Type{F32, F64} {
		ft := ft
		cs = append(cs, opCase{name: "volatile" + ft.String(), args: []Type{ft}, results: []Type{ft},
			build: func(fb *FunctionBuilder, a []Value) []Value {
				slot := fb.CreateStackSlot(8, 8)
				fb.VolatileStore(a[0], fb.StackAddr(slot, 0))
				return []Value{fb.VolatileLoad(ft, fb.StackAddr(slot, 0))}
			},
			eval: func(a []uint64) []uint64 { return []uint64{a[0]} }})
	}
	runOpSuite(t, cs)
}

// TestAtomicsThreads hammers shared counters from several threads.
func TestAtomicsThreads(t *testing.T) {
	m := NewModule(Options{})
	printf := m.DeclareFunc("printf", sigPrintf, Global, Default)
	fmtD := cstring(t, m, "fmt_d", "%lld\n")
	shared := m.DeclareData("shared", Local, Default)
	m.DefineData(shared, DataDef{Size: 64, Align: 64, Writable: true, ZeroInit: true})
	sigWorker := NewSignature(CCall, []Param{Scalar(Ptr)}, []Type{Ptr}, false)
	worker := m.DeclareFunc("worker", sigWorker, Local, Default)
	const iters = 200000
	const threads = 8
	{
		fb := m.NewFunction(worker)
		base := fb.SymbolAddr(shared, 0)
		i := fb.DeclareVar(I64)
		fb.Def(i, fb.Iconst(I64, 0))
		head, body, done := fb.CreateBlock(), fb.CreateBlock(), fb.CreateBlock()
		fb.Jump(head)
		fb.SwitchToBlock(head)
		fb.Brif(fb.Icmp(IntULt, fb.Use(i), fb.Iconst(I64, iters)), body, done)
		fb.SwitchToBlock(body)
		fb.AtomicRMW(AtomicAdd, base, fb.Iconst(I64, 1), SeqCst)                     // 64-bit XADD
		fb.AtomicRMW(AtomicAdd, fb.SymbolAddr(shared, 8), fb.Iconst(I16, 1), SeqCst) // 16-bit CAS loop
		fb.AtomicRMW(AtomicSub, fb.SymbolAddr(shared, 16), fb.Iconst(I32, 3), AcqRel)
		fb.AtomicRMW(AtomicUMax, fb.SymbolAddr(shared, 24), fb.Use(i), SeqCst)
		fb.AtomicRMW(AtomicXor, fb.SymbolAddr(shared, 32), fb.Iconst(I8, 1), SeqCst)
		// Spin-lock protected non-atomic increment.
		lock := fb.SymbolAddr(shared, 40)
		spin, got := fb.CreateBlock(), fb.CreateBlock()
		fb.Jump(spin)
		fb.SwitchToBlock(spin)
		fb.SpinLoopHint()
		_, ok := fb.AtomicCmpXchg(lock, fb.Iconst(I8, 0), fb.Iconst(I8, 1), Acquire, Relaxed)
		fb.Brif(ok, got, spin)
		fb.SwitchToBlock(got)
		pc := fb.SymbolAddr(shared, 48)
		fb.Store(fb.Iadd(fb.Load(I64, pc, 0), fb.Iconst(I64, 1)), pc, 0)
		fb.AtomicStore(fb.Iconst(I8, 0), lock, Release)
		fb.Def(i, fb.Iadd(fb.Use(i), fb.Iconst(I64, 1)))
		fb.Jump(head)
		fb.SwitchToBlock(done)
		fb.Return(fb.Iconst(Ptr, 0))
		finish(t, fb)
	}
	pthreadCreate := m.DeclareFunc("pthread_create", NewSignature(CCall, []Param{Scalar(Ptr), Scalar(Ptr), Scalar(Ptr), Scalar(Ptr)}, []Type{I32}, false), Global, Default)
	pthreadJoin := m.DeclareFunc("pthread_join", NewSignature(CCall, []Param{Scalar(I64), Scalar(Ptr)}, []Type{I32}, false), Global, Default)
	mainSym := m.DeclareFunc("main", sigMain, Global, Default)
	fb := m.NewFunction(mainSym)
	tids := fb.CreateStackSlot(8*threads, 8)
	for k := range threads {
		fb.Call(pthreadCreate, fb.StackAddr(tids, int64(8*k)), fb.Iconst(Ptr, 0), fb.SymbolAddr(worker, 0), fb.Iconst(Ptr, 0))
	}
	for k := range threads {
		fb.Call(pthreadJoin, fb.Load(I64, fb.StackAddr(tids, int64(8*k)), 0), fb.Iconst(Ptr, 0))
	}
	base := fb.SymbolAddr(shared, 0)
	printI64(t, fb, printf, fmtD, fb.Load(I64, base, 0))
	printI64(t, fb, printf, fmtD, fb.Uextend(I64, fb.Load(I16, base, 8)))
	printI64(t, fb, printf, fmtD, fb.Sextend(I64, fb.Load(I32, base, 16)))
	printI64(t, fb, printf, fmtD, fb.Load(I64, base, 24))
	printI64(t, fb, printf, fmtD, fb.Uextend(I64, fb.Load(I8, base, 32)))
	printI64(t, fb, printf, fmtD, fb.Load(I64, base, 48))
	fb.Return(fb.Iconst(I32, 0))
	finish(t, fb)
	p := newProgram(t)
	p.addModule(m)
	p.ldflags = append(p.ldflags, "-lpthread")
	p.expect(fmt.Sprintf("%d\n%d\n%d\n%d\n%d\n%d\n", threads*iters, (threads*iters)%65536, -3*threads*iters, iters-1, 0, threads*iters), 0)
}
