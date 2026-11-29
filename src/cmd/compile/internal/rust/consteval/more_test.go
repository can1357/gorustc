package consteval

import (
	"encoding/binary"
	"strings"
	"sync"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/ty"
)

func TestStructTupleFields(t *testing.T) {
	e := newTestEnv(t)
	tt := e.types()
	ptT := adtTy(tt.pt)
	i64, u8 := ty.Types.I64, ty.Types.U8
	// const Y: i64 = { let p = Pt { x: -1, y: -5, z: 7 }; let t = (p, 3u8); t.0.y * (t.1 as i64) }
	k, f := e.newConst(i64)
	p, tp, z := f.tmp(ptT), f.tmp(ty.NewTup(ptT, u8)), f.tmp(i64)
	f.block(ret(),
		asg(pl(p), adtAgg(tt.pt, 0, nil, cint(-1, ty.Types.I16), cint(-5, i64), cint(7, u8))),
		asg(pl(tp), tuple(mv(pl(p)), cint(3, u8))),
		asg(pl(z), cast(mir.CastIntToInt, cp(fld(pl(tp), 1, u8)), i64)),
		asg(pl(0), bin(mir.BinMul, cp(fld(fld(pl(tp), 0, ptT), 1, i64)), cp(pl(z)))))
	f.done()
	if got := intOf(t, e.eval(k)); int64(got.Lo) != -15 {
		t.Fatalf("t.0.y * t.1 = %d", int64(got.Lo))
	}
	// A struct constant stays in memory with rustc's field order (y first).
	k, f = e.newConst(ptT)
	f.block(ret(), asg(pl(0), adtAgg(tt.pt, 0, nil, cint(-1, ty.Types.I16), cint(-5, i64), cint(7, u8))))
	f.done()
	m := e.memOf(e.eval(k))
	if int64(binary.LittleEndian.Uint64(m)) != -5 || int16(binary.LittleEndian.Uint16(m[8:])) != -1 || m[10] != 7 {
		t.Fatalf("Pt bytes = %v", m[:16])
	}
}

// TestClosureRustCall calls a closure through `Fn::call(&c, (x,))`: the
// rust-call argument tuple is untupled into the closure body's arguments.
func TestClosureRustCall(t *testing.T) {
	e := newTestEnv(t)
	u32 := ty.Types.U32
	clo := e.def(e.root, "{closure}", base.DefClosure)
	upvars := ty.NewTup(u32)
	sig := ty.NewFnPtr(ty.NewFnSig([]*ty.Ty{ty.NewTup(u32)}, u32, false, ty.Safe, ty.AbiRustCall))
	cargs := ty.NewClosureArgs(ty.GenericArgs{}, ty.FromClosureKind(ty.ClosureFn), sig, upvars).Args
	cloT := ty.NewClosure(clo, cargs)
	// closure body: |x| self.0 + x
	body := e.newBody(clo, u32, ty.NewImmRef(cloT), u32)
	body.block(ret(), asg(pl(0), bin(mir.BinAdd, cp(fld(deref(pl(1)), 0, u32)), cp(pl(2)))))
	body.done()
	fnTrait := e.def(e.root, "Fn", base.DefTrait)
	call := e.def(fnTrait, "call", base.DefAssocFn)
	e.sigs[call] = ty.NewFnSig([]*ty.Ty{ty.NewImmRef(ty.Types.SelfParam), ty.NewParam(1, "Args")}, u32, false, ty.Safe, ty.AbiRustCall)
	e.resolve[call] = func(args ty.GenericArgs) (ty.Instance, bool) { return ty.NewInstance(clo, cargs), true }
	k, f := e.newConst(u32)
	c, r, a := f.tmp(cloT), f.tmp(ty.NewImmRef(cloT)), f.tmp(ty.NewTup(u32))
	f.block(callT(fnOperand(call, ty.TypeArg(cloT), ty.TypeArg(ty.NewTup(u32))), pl(0), 1, cp(pl(r)), mv(pl(a))),
		asg(pl(c), &mir.Aggregate{Kind: &mir.AggregateKind{Kind: mir.AggClosure, Def: clo, Args: cargs, ActiveField: mir.NoField}, Operands: []mir.Operand{cint(40, u32)}}),
		asg(pl(r), ref(pl(c))),
		asg(pl(a), tuple(cint(2, u32))))
	f.block(ret())
	f.done()
	if got := intOf(t, e.eval(k)); got.Lo != 42 {
		t.Fatalf("closure call = %d", got.Lo)
	}
}

func callT(fn mir.Operand, dest mir.Place, target mir.BasicBlock, args ...mir.Operand) mir.TerminatorKind {
	return call(fn, dest, target, args...)
}

func TestTailCall(t *testing.T) {
	e := newTestEnv(t)
	u64 := ty.Types.U64
	// fn sum(n, acc) -> u64 { if n == 0 { acc } else { become sum(n-1, acc+n) } }
	sum, f := e.newFn("sum", u64, u64, u64)
	c, n1, a1 := f.tmp(ty.Types.Bool), f.tmp(u64), f.tmp(u64)
	f.block(switchInt(cp(pl(c)), []uint64{0}, []mir.BasicBlock{2}, 1), asg(pl(c), bin(mir.BinEq, cp(pl(1)), cint(0, u64))))
	f.block(ret(), asg(pl(0), use(cp(pl(2)))))
	tc := &mir.TailCall{Func: fnOperand(sum), Args: []mir.Spanned[mir.Operand]{{Node: mv(pl(n1))}, {Node: mv(pl(a1))}}}
	f.block(tc, asg(pl(n1), bin(mir.BinSub, cp(pl(1)), cint(1, u64))), asg(pl(a1), bin(mir.BinAdd, cp(pl(2)), cp(pl(1)))))
	f.done()
	k := e.callConst(u64, fnOperand(sum), cint(10000, u64), cint(0, u64))
	if got := intOf(t, e.eval(k)); got.Lo != 50005000 {
		t.Fatalf("sum(10000) = %d", got.Lo)
	}
}

func TestPromoted(t *testing.T) {
	e := newTestEnv(t)
	u32 := ty.Types.U32
	// const P: &u32 = &(6 * 7) via promoted[0].
	k, f := e.newConst(ty.NewImmRef(u32))
	pb := e.newBody(k, ty.NewImmRef(u32))
	tmp := pb.tmp(u32)
	pb.block(ret(), asg(pl(tmp), bin(mir.BinMul, cint(6, u32), cint(7, u32))), asg(pl(0), ref(pl(tmp))))
	pb.body.Source.Promoted = mir.SomePromoted(0)
	e.promoted[k] = []*mir.Body{pb.body}
	prom := mir.ConstantOf(&mir.ConstOperand{Const: mir.UnevaluatedOf(mir.UnevaluatedConst{Def: k, Promoted: mir.SomePromoted(0)}, ty.NewImmRef(u32))})
	f.block(ret(), asg(pl(0), use(prom)))
	f.done()
	_, m := e.evalAlloc(k)
	var rel []Reloc
	Relocations(e.tcx, m, func(r Reloc) { rel = append(rel, r) })
	if len(rel) != 1 || binary.LittleEndian.Uint32(rel[0].Target.Memory.Bytes) != 42 {
		t.Fatalf("promoted reference: %+v", rel)
	}
}

func TestTooGeneric(t *testing.T) {
	e := newTestEnv(t)
	us := ty.Types.Usize
	sizeOfI := e.newIntrinsic("size_of", 1, us)
	// impl<T> X<T> { const SZ: usize = size_of::<T>(); }
	k := e.def(e.root, "SZ", base.DefAssocConst)
	tp := e.tcx.CreateDef(k, ty.DefPathData{Kind: ty.DPTypeNs, Name: "T"}, middle.DefData{Kind: base.DefTyParam})
	e.generics[k] = ty.NewGenerics(base.NoDef, 0, []ty.GenericParamDef{{Name: "T", Def: tp, Index: 0, Kind: ty.TypeParamKind}}, false)
	e.typeOf[k] = us
	f := e.newBody(k, us)
	f.block(call(fnOperand(sizeOfI, ty.TypeArg(ty.NewParam(0, "T"))), pl(0), 1))
	f.block(ret())
	f.done()
	generic := mir.GlobalIdInEnv{Env: ty.FullyMonomorphized, Id: mir.GlobalId{Instance: ty.NewInstance(k, ty.NewArgsFromTys(ty.NewParam(0, "T")))}}
	r := middle.EvalToConstValueRawQuery.Get(e.tcx, generic)
	if r.Err == nil || r.Err.Kind != mir.TooGeneric {
		t.Fatalf("generic const: %+v", r)
	}
	mono := mir.GlobalIdInEnv{Env: ty.FullyMonomorphized, Id: mir.GlobalId{Instance: ty.NewInstance(k, ty.NewArgsFromTys(ty.Types.U128))}}
	r = middle.EvalToConstValueRawQuery.Get(e.tcx, mono)
	if r.Err != nil || intOf(t, r.Value).Lo != 16 {
		t.Fatalf("SZ::<u128> = %+v", r)
	}
}

func TestPanicIsError(t *testing.T) {
	e := newTestEnv(t)
	strRef := ty.NewImmRef(ty.Types.Str)
	bp, f := e.newFn("begin_panic", ty.Types.Never, strRef)
	f.block(&mir.Unreachable{})
	f.done()
	e.langs.Set(middle.LangItemBeginPanic, bp)
	k, f := e.newConst(ty.Types.U32)
	f.block(call(fnOperand(bp), pl(f.tmp(ty.Types.Never)), mir.NoBlock, e.bytesConst("boom", strRef)))
	f.done()
	err := e.evalErr(k)
	if err == nil || err.Kind != mir.Reported || err.Msg != "evaluation panicked: boom" {
		t.Fatalf("panic error = %+v", err)
	}
	// An overflow assertion reports rustc's message.
	u8 := ty.Types.U8
	k, f = e.newConst(u8)
	r := f.tmp(ty.NewTup(u8, ty.Types.Bool))
	f.block(assertK(cp(fld(pl(r), 1, ty.Types.Bool)), mir.AssertKind{Kind: mir.AssertOverflow, Op: mir.BinAdd, A: cint(255, u8), B: cint(1, u8)}, 1),
		asg(pl(r), bin(mir.BinAddWithOverflow, cint(255, u8), cint(1, u8))))
	f.block(ret(), asg(pl(0), use(cp(fld(pl(r), 0, u8)))))
	f.done()
	err = e.evalErr(k)
	if err == nil || err.Msg != "attempt to compute `u8::MAX + 1_u8`, which would overflow" {
		t.Fatalf("overflow error = %+v", err)
	}
	// Division by zero via the MIR operator.
	k, f = e.newConst(u8)
	f.block(ret(), asg(pl(0), bin(mir.BinDiv, cint(1, u8), cint(0, u8))))
	f.done()
	if err := e.evalErr(k); err == nil || !strings.Contains(err.Msg, "zero") {
		t.Fatalf("division by zero error = %+v", err)
	}
}

func TestDeterministicInterning(t *testing.T) {
	e := newTestEnv(t)
	u32 := ty.Types.U32
	arr := ty.NewArrayUsize(u32, 3)
	k, f := e.newConst(arr)
	f.block(ret(), asg(pl(0), array(u32, cint(1, u32), cint(2, u32), cint(3, u32))))
	f.done()
	var wg sync.WaitGroup
	ids := make([]mir.AllocId, 8)
	for i := range ids {
		wg.Add(1)
		go func(tcx *middle.Ctxt) {
			defer wg.Done()
			ids[i] = middle.EvalToConstValueRawQuery.Get(tcx, gid(k)).Value.AllocId
		}(e.tcx.Fork())
	}
	wg.Wait()
	for _, id := range ids {
		if id != ids[0] || id == 0 {
			t.Fatalf("evaluations returned different allocations: %v", ids)
		}
	}
	// Equal string literals share memory.
	a := e.bytesConst("same", ty.NewImmRef(ty.Types.Str))
	b := e.bytesConst("same", ty.NewImmRef(ty.Types.Str))
	if a.Const.Const.Val.AllocId != b.Const.Const.Val.AllocId {
		t.Fatalf("string literals not deduplicated")
	}
}

func TestStaticMutability(t *testing.T) {
	e := newTestEnv(t)
	u32 := ty.Types.U32
	cell := e.adt("Cell", ty.AdtStruct, 0, ty.ReprOptions{}, ty.AdtIsUnsafeCell, variantSpec{name: "Cell", fields: fs(u32)})
	cellT := adtTy(cell)
	e.notFreeze[cellT] = true
	s1, f := e.newStatic(cellT, false)
	f.block(ret(), asg(pl(0), adtAgg(cell, 0, nil, cint(3, u32))))
	f.done()
	a, err := e.tcx.EvalStaticInitializer(s1)
	if err != nil || a.Mutability != ty.Mut {
		t.Fatalf("interior-mutable static: %+v %v", a, err)
	}
	// static mut M: &mut u32 = &mut 5 (inner allocation is mutable too).
	s2, f := e.newStatic(ty.NewMutRef(u32), true)
	x := f.tmp(u32)
	f.block(ret(), asg(pl(x), use(cint(5, u32))), asg(pl(0), refMut(pl(x))))
	f.done()
	// The root frame's locals outlive the evaluation, so the referent is
	// interned, and mutably for a `static mut`.
	m, err := e.tcx.EvalStaticInitializer(s2)
	if err != nil || m.Mutability != ty.Mut {
		t.Fatalf("static mut M: %+v %v", m, err)
	}
	var rel []Reloc
	Relocations(e.tcx, m, func(r Reloc) { rel = append(rel, r) })
	if len(rel) != 1 || rel[0].Target.Kind != mir.GlobalMemory || rel[0].Target.Memory.Mutability != ty.Mut ||
		binary.LittleEndian.Uint32(rel[0].Target.Memory.Bytes) != 5 {
		t.Fatalf("static mut M relocations: %+v", rel)
	}
	// A const reading a mutable static is an error.
	s3, f := e.newStatic(u32, true)
	f.block(ret(), asg(pl(0), use(cint(9, u32))))
	f.done()
	id := e.tcx.AllocMap().ReserveAndSetStaticAlloc(s3)
	k, f := e.newConst(u32)
	r := f.tmp(ty.NewImmRef(u32))
	f.block(ret(), asg(pl(r), use(mir.ConstFromScalar(ty.NewImmRef(u32), mir.ScalarFromPointer(mir.Pointer{Prov: mir.ProvenanceOf(id)}), base.Span{}))), asg(pl(0), use(cp(deref(pl(r))))))
	f.done()
	if err := e.evalErr(k); err == nil || !strings.Contains(err.Msg, "mutable global memory") {
		t.Fatalf("const reading static mut: %v", err)
	}
}

// TestSharedRefProvenance: `&` of a Freeze place yields immutable
// provenance (printed `<imm>` in allocation dumps), `&` of an UnsafeCell
// only shared-ref provenance (rustc retag_ptr_value).
func TestSharedRefProvenance(t *testing.T) {
	e := newTestEnv(t)
	u32 := ty.Types.U32
	cell := e.adt("Cell", ty.AdtStruct, 0, ty.ReprOptions{}, ty.AdtIsUnsafeCell, variantSpec{name: "Cell", fields: fs(u32)})
	e.notFreeze[adtTy(cell)] = true
	for _, tc := range []struct {
		pointee *ty.Ty
		val     mir.Rvalue
		imm     bool
	}{
		{u32, use(cint(5, u32)), true},
		{adtTy(cell), adtAgg(cell, 0, nil, cint(5, u32)), false},
	} {
		k, f := e.newConst(ty.NewImmRef(tc.pointee))
		x := f.tmp(tc.pointee)
		f.block(ret(), asg(pl(x), tc.val), asg(pl(0), ref(pl(x))))
		f.done()
		v := e.eval(k)
		if v.Kind != mir.ConstValScalar {
			t.Fatalf("&T const is %+v", v)
		}
		p := v.Scalar.Ptr.Prov
		if p.Immutable() != tc.imm || !p.SharedRef() {
			t.Errorf("&%v: immutable=%v shared=%v, want immutable=%v", tc.pointee, p.Immutable(), p.SharedRef(), tc.imm)
		}
	}
}

// TestDirectTagWiderThanSigned: `enum B { _A = 64, _B = 128 }` has an
// isize discriminant but an unsigned u8 tag (64..=128); tag 128 must not
// be sign-extended (`B::_B as usize` is 128).
func TestDirectTagWiderThanSigned(t *testing.T) {
	e := newTestEnv(t)
	d64, d128 := base.U128From64(64), base.U128From64(128)
	b := e.adt("B", ty.AdtEnum, 0, ty.ReprOptions{}, 0, variantSpec{name: "_A", discr: &d64}, variantSpec{name: "_B", discr: &d128})
	bt := adtTy(b)
	k, f := e.newConst(ty.Types.Isize)
	x := f.tmp(bt)
	f.block(ret(), asg(pl(x), adtAgg(b, 1, nil)), asg(pl(0), &mir.Discriminant{Place: pl(x)}))
	f.done()
	if got := intOf(t, e.eval(k)); got.Lo != 128 {
		t.Errorf("discriminant of B::_B = %#x, want 128", got.Lo)
	}
}
