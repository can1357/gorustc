package consteval

import (
	"encoding/binary"
	"math"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/ty"
)

// memOf returns the bytes of the memory behind a ConstValue::Indirect.
func (e *testEnv) memOf(v mir.ConstValue) []byte {
	e.t.Helper()
	if v.Kind != mir.ConstValIndirect {
		e.t.Fatalf("value %+v is not indirect", v)
	}
	return e.tcx.GlobalAlloc(v.AllocId).Memory.Bytes[v.Offset:]
}

// factFn: fn fact(n: u64) -> u64 { let mut r = 1; let mut i = 1;
// while i <= n { r = r * i; i = i + 1; } r }
func (e *testEnv) factFn() base.DefId {
	u64 := ty.Types.U64
	d, f := e.newFn("fact", u64, u64)
	r, i, c := f.tmp(u64), f.tmp(u64), f.tmp(ty.Types.Bool)
	f.block(gotoB(1), asg(pl(r), use(cint(1, u64))), asg(pl(i), use(cint(1, u64))))
	f.block(switchInt(cp(pl(c)), []uint64{0}, []mir.BasicBlock{3}, 2), asg(pl(c), bin(mir.BinLe, cp(pl(i)), cp(pl(1)))))
	f.block(gotoB(1), asg(pl(r), bin(mir.BinMul, cp(pl(r)), cp(pl(i)))), asg(pl(i), bin(mir.BinAdd, cp(pl(i)), cint(1, u64))))
	f.block(ret(), asg(pl(0), use(cp(pl(r)))))
	f.done()
	return d
}

// callConst builds `const C: ret = fn(args...)`.
func (e *testEnv) callConst(ret *ty.Ty, fn mir.Operand, args ...mir.Operand) base.DefId {
	c, f := e.newConst(ret)
	f.block(call(fn, pl(0), 1, args...))
	f.block(ret0())
	f.done()
	return c
}

func ret0() mir.TerminatorKind { return ret() }

func TestFactorialLoop(t *testing.T) {
	e := newTestEnv(t)
	c := e.callConst(ty.Types.U64, fnOperand(e.factFn()), cint(20, ty.Types.U64))
	if got := intOf(t, e.eval(c)); got.Lo != 2432902008176640000 {
		t.Fatalf("fact(20) = %d", got.Lo)
	}
}

// fib(n: u32) -> u32 { if n < 2 { n } else { fib(n-1) + fib(n-2) } }
func TestFibonacciRecursion(t *testing.T) {
	e := newTestEnv(t)
	u32 := ty.Types.U32
	fib, f := e.newFn("fib", u32, u32)
	c, a, b, t1, t2 := f.tmp(ty.Types.Bool), f.tmp(u32), f.tmp(u32), f.tmp(u32), f.tmp(u32)
	f.block(switchInt(cp(pl(c)), []uint64{0}, []mir.BasicBlock{2}, 1), asg(pl(c), bin(mir.BinLt, cp(pl(1)), cint(2, u32))))
	f.block(ret(), asg(pl(0), use(cp(pl(1)))))
	f.block(call(fnOperand(fib), pl(t1), 3, cp(pl(a))), asg(pl(a), bin(mir.BinSub, cp(pl(1)), cint(1, u32))))
	f.block(call(fnOperand(fib), pl(t2), 4, cp(pl(b))), asg(pl(b), bin(mir.BinSub, cp(pl(1)), cint(2, u32))))
	f.block(ret(), asg(pl(0), bin(mir.BinAdd, cp(pl(t1)), cp(pl(t2)))))
	f.done()
	k := e.callConst(u32, fnOperand(fib), cint(20, u32))
	if got := intOf(t, e.eval(k)); got.Lo != 6765 {
		t.Fatalf("fib(20) = %d", got.Lo)
	}
}

// const T: [u32; 16] = { let mut a = [0; 16]; let mut i = 0;
// while i < 16 { a[i] = (i as u32) * (i as u32); i += 1 } a }
func TestConstTableLoop(t *testing.T) {
	e := newTestEnv(t)
	u32, us := ty.Types.U32, ty.Types.Usize
	arr := ty.NewArrayUsize(u32, 16)
	k, f := e.newConst(arr)
	a, i, c, v := f.tmp(arr), f.tmp(us), f.tmp(ty.Types.Bool), f.tmp(u32)
	f.block(gotoB(1), asg(pl(a), &mir.Repeat{Operand: cint(0, u32), Count: ty.NewUsizeConst(16)}), asg(pl(i), use(cint(0, us))))
	f.block(switchInt(cp(pl(c)), []uint64{0}, []mir.BasicBlock{3}, 2), asg(pl(c), bin(mir.BinLt, cp(pl(i)), cint(16, us))))
	f.block(gotoB(1),
		asg(pl(v), cast(mir.CastIntToInt, cp(pl(i)), u32)),
		asg(pl(v), bin(mir.BinMul, cp(pl(v)), cp(pl(v)))),
		asg(idx(pl(a), i), use(cp(pl(v)))),
		asg(pl(i), bin(mir.BinAdd, cp(pl(i)), cint(1, us))))
	f.block(ret(), asg(pl(0), use(cp(pl(a)))))
	f.done()
	m := e.memOf(e.eval(k))
	for j := range 16 {
		if got := binary.LittleEndian.Uint32(m[4*j:]); got != uint32(j*j) {
			t.Fatalf("T[%d] = %d", j, got)
		}
	}
}

// testTypes defines the ADTs several tests use.
type testTypes struct {
	opt *ty.AdtDef // enum Opt<T> { None, Some(T) }
	e3  *ty.AdtDef // enum E3 { A(u8), B(u32), C }
	nz  *ty.AdtDef // struct NZ(u32 is 1..)
	s   *ty.AdtDef // struct S(u32)
	pt  *ty.AdtDef // struct Pt { x: i16, y: i64, z: u8 }
}

func (e *testEnv) types() *testTypes {
	t0 := ty.NewParam(0, "T0")
	u32 := ty.Types.U32
	pat := ty.NewPat(u32, ty.NewRangePattern(ty.NewIntConst(u32, base.U128From64(1)), ty.NewIntConst(u32, base.U128From64(math.MaxUint32))))
	return &testTypes{
		opt: e.adt("Opt", ty.AdtEnum, 1, ty.ReprOptions{}, 0, variantSpec{name: "None"}, variantSpec{name: "Some", fields: fs(t0)}),
		e3: e.adt("E3", ty.AdtEnum, 0, ty.ReprOptions{}, 0, variantSpec{name: "A", fields: fs(ty.Types.U8)},
			variantSpec{name: "B", fields: fs(u32)}, variantSpec{name: "C"}),
		nz: e.adt("NZ", ty.AdtStruct, 0, ty.ReprOptions{}, 0, variantSpec{name: "NZ", fields: fs(pat)}),
		s:  e.adt("S", ty.AdtStruct, 0, ty.ReprOptions{}, 0, variantSpec{name: "S", fields: fs(u32)}),
		pt: e.adt("Pt", ty.AdtStruct, 0, ty.ReprOptions{}, 0, variantSpec{name: "Pt", fields: []fieldSpec{{"x", ty.Types.I16}, {"y", ty.Types.I64}, {"z", ty.Types.U8}}}),
	}
}

func TestEnumDirectTag(t *testing.T) {
	e := newTestEnv(t)
	tt := e.types()
	e3 := adtTy(tt.e3)
	isz := ty.Types.Isize
	// const D: isize = discriminant(E3::B(7)); const F: u32 = (E3::B(7) as B).0
	k, f := e.newConst(isz)
	x := f.tmp(e3)
	f.block(ret(), asg(pl(x), adtAgg(tt.e3, 1, nil, cint(7, ty.Types.U32))), asg(pl(0), &mir.Discriminant{Place: pl(x)}))
	f.done()
	if got := intOf(t, e.eval(k)); got.Lo != 1 {
		t.Fatalf("discriminant(E3::B) = %d", got.Lo)
	}
	k2, f := e.newConst(ty.Types.U32)
	x = f.tmp(e3)
	f.block(ret(), asg(pl(x), adtAgg(tt.e3, 1, nil, cint(7, ty.Types.U32))),
		asg(pl(0), use(cp(fld(pl(x).ProjectDeeper(mir.DowncastElem("B", 1)), 0, ty.Types.U32)))))
	f.done()
	if got := intOf(t, e.eval(k2)); got.Lo != 7 {
		t.Fatalf("(E3::B(7) as B).0 = %d", got.Lo)
	}
	k3, f := e.newConst(isz)
	x = f.tmp(e3)
	f.block(ret(), asg(pl(x), adtAgg(tt.e3, 2, nil)), asg(pl(0), &mir.Discriminant{Place: pl(x)}))
	f.done()
	if got := intOf(t, e.eval(k3)); got.Lo != 2 {
		t.Fatalf("discriminant(E3::C) = %d", got.Lo)
	}
}

func TestNicheLayouts(t *testing.T) {
	e := newTestEnv(t)
	tt := e.types()
	u8, isz := ty.Types.U8, ty.Types.Isize
	nzT := adtTy(tt.nz)
	// Option<&u8>: Some(&x) has discriminant 1 and derefs to x.
	optRef := adtTy(tt.opt, ty.NewImmRef(u8))
	k, f := e.newConst(u8)
	x, r, o := f.tmp(u8), f.tmp(ty.NewImmRef(u8)), f.tmp(optRef)
	someR := pl(o).ProjectDeeper(mir.DowncastElem("Some", 1))
	f.block(gotoB(1), asg(pl(x), use(cint(5, u8))), asg(pl(r), ref(pl(x))), asg(pl(o), adtAgg(tt.opt, 1, []*ty.Ty{ty.NewImmRef(u8)}, cp(pl(r)))))
	d := f.tmp(isz)
	f.block(ret(), asg(pl(d), &mir.Discriminant{Place: pl(o)}),
		asg(pl(0), use(cp(deref(fld(someR, 0, ty.NewImmRef(u8)))))))
	f.done()
	if got := intOf(t, e.eval(k)); got.Lo != 5 {
		t.Fatalf("*Some(&5).0 = %d", got.Lo)
	}
	// Option<NZ>: None is 0, Some(NZ(9)) is 9 in memory.
	optNZ := adtTy(tt.opt, nzT)
	kn, f := e.newConst(optNZ)
	f.block(ret(), asg(pl(0), adtAgg(tt.opt, 0, []*ty.Ty{nzT})))
	f.done()
	if got := intOf(t, e.eval(kn)); got.Lo != 0 {
		t.Fatalf("None::<NZ> = %d", got.Lo)
	}
	ks, f := e.newConst(optNZ)
	n := f.tmp(nzT)
	f.block(ret(), asg(pl(n), adtAgg(tt.nz, 0, nil, cint(9, e.typeOf[tt.nz.Variants[0].Fields[0].Did]))), asg(pl(0), adtAgg(tt.opt, 1, []*ty.Ty{nzT}, cp(pl(n)))))
	f.done()
	if got := intOf(t, e.eval(ks)); got.Lo != 9 {
		t.Fatalf("Some(NZ(9)) = %d", got.Lo)
	}
	kd, f := e.newConst(isz)
	o2 := f.tmp(optNZ)
	f.block(ret(), asg(pl(o2), use(mir.ConstFromScalar(optNZ, mir.ScalarFromUint(base.U128From64(9), 4), base.Span{}))), asg(pl(0), &mir.Discriminant{Place: pl(o2)}))
	f.done()
	if got := intOf(t, e.eval(kd)); got.Lo != 1 {
		t.Fatalf("discriminant(Some(NZ(9))) = %d", got.Lo)
	}
	// Option<Option<bool>>: Some(Some(true)) = 1, Some(None) = 2, None = 255
	// (rustc reserves the niche value closest to zero).
	ob := adtTy(tt.opt, ty.Types.Bool)
	oob := adtTy(tt.opt, ob)
	for _, c := range []struct {
		build func(f *fb, dst mir.Place)
		want  uint64
	}{
		{func(f *fb, dst mir.Place) {
			in := f.tmp(ob)
			f.body.BasicBlocks.Mut()[0].Statements = append(f.body.BasicBlocks.Mut()[0].Statements,
				asg(pl(in), adtAgg(tt.opt, 1, []*ty.Ty{ty.Types.Bool}, cbool(true))), asg(dst, adtAgg(tt.opt, 1, []*ty.Ty{ob}, cp(pl(in)))))
		}, 1},
		{func(f *fb, dst mir.Place) {
			in := f.tmp(ob)
			f.body.BasicBlocks.Mut()[0].Statements = append(f.body.BasicBlocks.Mut()[0].Statements,
				asg(pl(in), adtAgg(tt.opt, 0, []*ty.Ty{ty.Types.Bool})), asg(dst, adtAgg(tt.opt, 1, []*ty.Ty{ob}, cp(pl(in)))))
		}, 2},
		{func(f *fb, dst mir.Place) {
			f.body.BasicBlocks.Mut()[0].Statements = append(f.body.BasicBlocks.Mut()[0].Statements, asg(dst, adtAgg(tt.opt, 0, []*ty.Ty{ob})))
		}, 255},
	} {
		k, f := e.newConst(u8)
		v := f.tmp(oob)
		f.block(ret())
		c.build(f, pl(v))
		f.body.BasicBlocks.Mut()[0].Statements = append(f.body.BasicBlocks.Mut()[0].Statements, asg(pl(0), cast(mir.CastTransmute, cp(pl(v)), u8)))
		f.done()
		if got := intOf(t, e.eval(k)); got.Lo != c.want {
			t.Errorf("Option<Option<bool>> encoding = %d, want %d", got.Lo, c.want)
		}
		// Reading the discriminants back.
		kd, f := e.newConst(isz)
		v = f.tmp(oob)
		f.block(ret())
		c.build(f, pl(v))
		f.body.BasicBlocks.Mut()[0].Statements = append(f.body.BasicBlocks.Mut()[0].Statements, asg(pl(0), &mir.Discriminant{Place: pl(v)}))
		f.done()
		wantD := uint64(1)
		if c.want == 255 {
			wantD = 0
		}
		if got := intOf(t, e.eval(kd)); got.Lo != wantD {
			t.Errorf("discriminant of Option<Option<bool>> %d = %d", c.want, got.Lo)
		}
	}
}

func TestPointerArithmetic(t *testing.T) {
	e := newTestEnv(t)
	u16, us, isz := ty.Types.U16, ty.Types.Usize, ty.Types.Isize
	arr := ty.NewArrayUsize(u16, 4)
	pt := ty.NewImmPtr(u16)
	offFrom := e.newIntrinsic("ptr_offset_from", 1, isz, ty.NewImmPtr(ty.NewParam(0, "T0")), ty.NewImmPtr(ty.NewParam(0, "T0")))
	// let a = [1, 2, 3, 4]; let p0 = &raw const a[0]; let p2 = p0.offset(2);
	// (*p2, ptr_offset_from(p2, p0))
	k, f := e.newConst(ty.NewTup(u16, isz))
	a, p0, p2, v, d := f.tmp(arr), f.tmp(pt), f.tmp(pt), f.tmp(u16), f.tmp(isz)
	f.block(call(fnOperand(offFrom, ty.TypeArg(u16)), pl(d), 1, cp(pl(p2)), cp(pl(p0))),
		asg(pl(a), array(u16, cint(1, u16), cint(2, u16), cint(3, u16), cint(4, u16))),
		asg(pl(p0), rawPtr(pl(a).ProjectDeeper(mir.ConstantIndexElem(0, 4, false)))),
		asg(pl(p2), bin(mir.BinOffset, cp(pl(p0)), cint(2, us))),
		asg(pl(v), use(cp(deref(pl(p2))))))
	f.block(ret(), asg(pl(0), tuple(cp(pl(v)), cp(pl(d)))))
	f.done()
	_, m := e.evalAlloc(k)
	if binary.LittleEndian.Uint16(m.Bytes[8:]) != 3 && binary.LittleEndian.Uint16(m.Bytes[0:]) != 3 {
		t.Fatalf("*p2 bytes = %v", m.Bytes)
	}
	lay, _ := e.tcx.LayoutOf(ty.FullyMonomorphized, ty.NewTup(u16, isz))
	if got := binary.LittleEndian.Uint16(m.Bytes[lay.Fields.Offset(0):]); got != 3 {
		t.Fatalf("*p0.offset(2) = %d", got)
	}
	if got := binary.LittleEndian.Uint64(m.Bytes[lay.Fields.Offset(1):]); got != 2 {
		t.Fatalf("ptr_offset_from = %d", got)
	}
}

// strConst returns a constant operand `&'static str` / `&[u8]` for b.
func (e *testEnv) bytesConst(b string, t *ty.Ty) mir.Operand {
	id := e.tcx.AllocMap().ReserveAndSetMemoryDedup(mir.AllocationFromBytes([]byte(b), 1, ty.Immut), 0)
	return mir.ConstantOf(&mir.ConstOperand{Const: mir.ValConst(mir.SliceValue(id, uint64(len(b))), t)})
}

func TestSlicesAndStr(t *testing.T) {
	e := newTestEnv(t)
	us := ty.Types.Usize
	strRef := ty.NewImmRef(ty.Types.Str)
	sliceRef := ty.NewImmRef(ty.Types.U8Slice)
	// const L: usize = PtrMetadata("hello")
	k, f := e.newConst(us)
	s := f.tmp(strRef)
	f.block(ret(), asg(pl(s), use(e.bytesConst("hello", strRef))), asg(pl(0), un(mir.UnPtrMetadata, cp(pl(s)))))
	f.done()
	if got := intOf(t, e.eval(k)); got.Lo != 5 {
		t.Fatalf("len = %d", got.Lo)
	}
	// const B: u8 = b"hello"[1]
	k, f = e.newConst(ty.Types.U8)
	s, i := f.tmp(sliceRef), f.tmp(us)
	f.block(ret(), asg(pl(s), use(e.bytesConst("hello", sliceRef))), asg(pl(i), use(cint(1, us))), asg(pl(0), use(cp(idx(deref(pl(s)), i)))))
	f.done()
	if got := intOf(t, e.eval(k)); got.Lo != 'e' {
		t.Fatalf("b\"hello\"[1] = %c", rune(got.Lo))
	}
	// const S: &str = "hello": a wide pointer with provenance.
	k, f = e.newConst(strRef)
	f.block(ret(), asg(pl(0), use(e.bytesConst("hello", strRef))))
	f.done()
	_, m := e.evalAlloc(k)
	var rel []Reloc
	Relocations(e.tcx, m, func(r Reloc) { rel = append(rel, r) })
	if len(rel) != 1 || rel[0].Offset != 0 || rel[0].Target.Kind != mir.GlobalMemory || string(rel[0].Target.Memory.Bytes) != "hello" {
		t.Fatalf("relocations of S: %+v", rel)
	}
	if binary.LittleEndian.Uint64(m.Bytes[8:]) != 5 {
		t.Fatalf("len field of S = %d", binary.LittleEndian.Uint64(m.Bytes[8:]))
	}
	// Subslice: b"hello"[1..] has length 4 and starts with 'e'.
	k, f = e.newConst(ty.NewTup(us, ty.Types.U8))
	s, r := f.tmp(sliceRef), f.tmp(sliceRef)
	f.block(ret(), asg(pl(s), use(e.bytesConst("hello", sliceRef))),
		asg(pl(r), ref(deref(pl(s)).ProjectDeeper(mir.SubsliceElem(1, 0, true)))),
		asg(pl(0), tuple(mv(pl(f.tmp(us))), cp(deref(pl(r)).ProjectDeeper(mir.ConstantIndexElem(0, 1, false))))))
	// patch the first tuple field to the metadata
	bd := &f.body.BasicBlocks.Mut()[0]
	lenL := mir.Local(len(f.body.LocalDecls) - 1)
	bd.Statements = append(bd.Statements[:2], asg(pl(lenL), un(mir.UnPtrMetadata, cp(pl(r)))), bd.Statements[2])
	f.done()
	_, m = e.evalAlloc(k)
	lay, _ := e.tcx.LayoutOf(ty.FullyMonomorphized, ty.NewTup(us, ty.Types.U8))
	if n := binary.LittleEndian.Uint64(m.Bytes[lay.Fields.Offset(0):]); n != 4 || m.Bytes[lay.Fields.Offset(1)] != 'e' {
		t.Fatalf("subslice: len %d first %c", n, m.Bytes[lay.Fields.Offset(1)])
	}
}

func TestTransmute(t *testing.T) {
	e := newTestEnv(t)
	u32 := ty.Types.U32
	k, f := e.newConst(u32)
	f.block(ret(), asg(pl(0), cast(mir.CastTransmute, cbits(base.U128From64(uint64(math.Float32bits(1.0))), ty.Types.F32), u32)))
	f.done()
	if got := intOf(t, e.eval(k)); got.Lo != 0x3f800000 {
		t.Fatalf("transmute(1.0f32) = %#x", got.Lo)
	}
	arr := ty.NewArrayUsize(ty.Types.U8, 4)
	k, f = e.newConst(u32)
	a := f.tmp(arr)
	f.block(ret(), asg(pl(a), array(ty.Types.U8, cint(1, ty.Types.U8), cint(2, ty.Types.U8), cint(3, ty.Types.U8), cint(4, ty.Types.U8))),
		asg(pl(0), cast(mir.CastTransmute, cp(pl(a)), u32)))
	f.done()
	if got := intOf(t, e.eval(k)); got.Lo != 0x04030201 {
		t.Fatalf("transmute([1,2,3,4]) = %#x", got.Lo)
	}
	// (u32, u32) -> u64 goes through memory.
	k, f = e.newConst(ty.Types.U64)
	p := f.tmp(ty.NewTup(u32, u32))
	f.block(ret(), asg(pl(p), tuple(cint(1, u32), cint(2, u32))), asg(pl(0), cast(mir.CastTransmute, cp(pl(p)), ty.Types.U64)))
	f.done()
	if got := intOf(t, e.eval(k)); got.Lo != 0x0000000200000001 {
		t.Fatalf("transmute((1u32, 2u32)) = %#x", got.Lo)
	}
}

func TestStatics(t *testing.T) {
	e := newTestEnv(t)
	u32 := ty.Types.U32
	// static A: u32 = 5;
	sa, f := e.newStatic(u32, false)
	f.block(ret(), asg(pl(0), use(cint(5, u32))))
	f.done()
	// static B: &u32 = &A;
	aID := e.tcx.AllocMap().ReserveAndSetStaticAlloc(sa)
	refA := mir.ConstFromScalar(ty.NewImmRef(u32), mir.ScalarFromPointer(mir.Pointer{Prov: mir.ProvenanceOf(aID)}), base.Span{})
	sb, f := e.newStatic(ty.NewImmRef(u32), false)
	f.block(ret(), asg(pl(0), use(refA)))
	f.done()
	// static C: u32 = *B + 1;
	bID := e.tcx.AllocMap().ReserveAndSetStaticAlloc(sb)
	refB := mir.ConstFromScalar(ty.NewImmRef(ty.NewImmRef(u32)), mir.ScalarFromPointer(mir.Pointer{Prov: mir.ProvenanceOf(bID)}), base.Span{})
	sc, f := e.newStatic(u32, false)
	tmp := f.tmp(ty.NewImmRef(ty.NewImmRef(u32)))
	f.block(ret(), asg(pl(tmp), use(refB)), asg(pl(0), bin(mir.BinAdd, cp(deref(deref(pl(tmp)))), cint(1, u32))))
	f.done()
	// fn f() -> u32 { 7 }; static F: fn() -> u32 = f;
	fd, ff := e.newFn("seven", u32)
	ff.block(ret(), asg(pl(0), use(cint(7, u32))))
	ff.done()
	fnPtrTy := ty.NewFnPtr(ty.NewFnSig(nil, u32, false, ty.Safe, ty.AbiRust))
	sf, f := e.newStatic(fnPtrTy, false)
	f.block(ret(), asg(pl(0), coerce(ty.ReifyFnPointer, fnOperand(fd), fnPtrTy)))
	f.done()
	// const G: u32 = F(): calling through the static's fn pointer.
	fID := e.tcx.AllocMap().ReserveAndSetStaticAlloc(sf)
	k, f := e.newConst(u32)
	fp := f.tmp(fnPtrTy)
	f.block(call(cp(pl(fp)), pl(0), 1), asg(pl(fp), use(cp(deref(pl(f.tmp(ty.NewImmRef(fnPtrTy))))))))
	bd := &f.body.BasicBlocks.Mut()[0]
	rl := mir.Local(len(f.body.LocalDecls) - 1)
	bd.Statements = append([]mir.Statement{asg(pl(rl), use(mir.ConstFromScalar(ty.NewImmRef(fnPtrTy), mir.ScalarFromPointer(mir.Pointer{Prov: mir.ProvenanceOf(fID)}), base.Span{})))}, bd.Statements...)
	f.block(ret())
	f.done()

	a, err := e.tcx.EvalStaticInitializer(sa)
	if err != nil || binary.LittleEndian.Uint32(a.Bytes) != 5 {
		t.Fatalf("A = %v %v", a, err)
	}
	b, err := e.tcx.EvalStaticInitializer(sb)
	if err != nil {
		t.Fatal(err)
	}
	var rel []Reloc
	Relocations(e.tcx, b, func(r Reloc) { rel = append(rel, r) })
	if len(rel) != 1 || rel[0].Target.Kind != mir.GlobalStatic || rel[0].Target.Def != sa {
		t.Fatalf("B relocations: %+v", rel)
	}
	c, err := e.tcx.EvalStaticInitializer(sc)
	if err != nil || binary.LittleEndian.Uint32(c.Bytes) != 6 {
		t.Fatalf("C = %v %v", c, err)
	}
	fa, err := e.tcx.EvalStaticInitializer(sf)
	if err != nil {
		t.Fatal(err)
	}
	rel = nil
	Relocations(e.tcx, fa, func(r Reloc) { rel = append(rel, r) })
	if len(rel) != 1 || rel[0].Target.Kind != mir.GlobalFunction || rel[0].Target.Instance.DefId() != fd {
		t.Fatalf("F relocations: %+v", rel)
	}
	if got := intOf(t, e.eval(k)); got.Lo != 7 {
		t.Fatalf("F() = %d", got.Lo)
	}
	if fa.Mutability != ty.Immut {
		t.Fatalf("immutable Freeze static interned as %v", fa.Mutability)
	}
}

// dynSetup defines `trait Tr { fn get(&self) -> u32; }` implemented by S
// with `fn get(&self) -> u32 { self.0 }`.
func (e *testEnv) dynSetup(tt *testTypes) (trait, method base.DefId, dynTy *ty.Ty, impl base.DefId) {
	u32 := ty.Types.U32
	sT := adtTy(tt.s)
	trait = e.def(e.root, "Tr", base.DefTrait)
	method = e.def(trait, "get", base.DefAssocFn)
	dynTy = ty.NewDynamic(ty.NewExistentialPredicates(ty.ExistentialPredicate{Kind: ty.ExTrait, Def: trait}))
	impl, f := e.newFn("S_get", u32, ty.NewImmRef(sT))
	f.block(ret(), asg(pl(0), use(cp(fld(deref(pl(1)), 0, u32)))))
	f.done()
	e.sigs[method] = ty.NewFnSig([]*ty.Ty{ty.NewImmRef(ty.Types.SelfParam)}, u32, false, ty.Safe, ty.AbiRust)
	e.vtables[ty.NewTraitRef(trait, ty.TypeArg(sT))] = append(middle.CommonVtableEntries(),
		middle.VtblEntry{Kind: middle.VtblMethod, Instance: ty.NewInstance(impl, ty.GenericArgs{})})
	e.resolve[method] = func(args ty.GenericArgs) (ty.Instance, bool) {
		if args.TypeAt(0).Kind() == ty.Dynamic {
			return ty.Instance{Def: ty.InstanceKind{Tag: ty.InstVirtual, Def: method, Index: 3}, Args: args}, true
		}
		return ty.NewInstance(impl, ty.GenericArgs{}), true
	}
	return
}

func TestVtableAndVirtualCall(t *testing.T) {
	e := newTestEnv(t)
	tt := e.types()
	u32 := ty.Types.U32
	sT := adtTy(tt.s)
	_, method, dynTy, impl := e.dynSetup(tt)
	vsize := e.newIntrinsic("vtable_size", 0, ty.Types.Usize, ty.NewImmPtr(ty.Types.Unit))
	// const V: (u32, usize) = { let s = S(41); let d: &dyn Tr = &s; (Tr::get(d), vtable_size(metadata)) }
	k, f := e.newConst(u32)
	s, r, d := f.tmp(sT), f.tmp(ty.NewImmRef(sT)), f.tmp(ty.NewImmRef(dynTy))
	f.block(call(fnOperand(method, ty.TypeArg(dynTy)), pl(0), 1, cp(pl(d))),
		asg(pl(s), adtAgg(tt.s, 0, nil, cint(41, u32))),
		asg(pl(r), ref(pl(s))),
		asg(pl(d), coerce(ty.Unsize, cp(pl(r)), ty.NewImmRef(dynTy))))
	f.block(ret())
	f.done()
	if got := intOf(t, e.eval(k)); got.Lo != 41 {
		t.Fatalf("virtual call = %d", got.Lo)
	}
	// The vtable memory: [null drop, size 4, align 4, &S_get].
	vid := e.tcx.VtableAllocation(sT, ty.ExistentialTraitRef{Def: dynTy.Preds().Slice()[0].Def}, true)
	vm := e.tcx.GlobalAlloc(vid).Memory
	if binary.LittleEndian.Uint64(vm.Bytes[8:]) != 4 || binary.LittleEndian.Uint64(vm.Bytes[16:]) != 4 {
		t.Fatalf("vtable size/align: %v", vm.Bytes)
	}
	var rel []Reloc
	Relocations(e.tcx, vm, func(r Reloc) { rel = append(rel, r) })
	if len(rel) != 1 || rel[0].Offset != 24 || rel[0].Target.Kind != mir.GlobalFunction || rel[0].Target.Instance.DefId() != impl {
		t.Fatalf("vtable relocations: %+v", rel)
	}
	// vtable_size through the metadata of the wide pointer.
	k, f = e.newConst(ty.Types.Usize)
	s, r, d = f.tmp(sT), f.tmp(ty.NewImmRef(sT)), f.tmp(ty.NewImmRef(dynTy))
	m := f.tmp(ty.NewImmPtr(ty.Types.Unit))
	f.block(call(fnOperand(vsize), pl(0), 1, cp(pl(m))),
		asg(pl(s), adtAgg(tt.s, 0, nil, cint(1, u32))),
		asg(pl(r), ref(pl(s))),
		asg(pl(d), coerce(ty.Unsize, cp(pl(r)), ty.NewImmRef(dynTy))),
		asg(pl(m), cast(mir.CastTransmute, un(mir.UnPtrMetadata, cp(pl(d))).(*mir.UnaryOp).Operand, ty.NewImmPtr(ty.Types.Unit))))
	// Replace the bogus last statement by metadata extraction + transmute.
	dm := f.tmp(ty.Types.Usize)
	_ = dm
	bd := &f.body.BasicBlocks.Mut()[0]
	meta := f.tmp(ty.NewImmRef(ty.NewArrayUsize(ty.Types.Usize, 3)))
	bd.Statements[3] = asg(pl(meta), un(mir.UnPtrMetadata, cp(pl(d))))
	bd.Statements = append(bd.Statements, asg(pl(m), cast(mir.CastTransmute, cp(pl(meta)), ty.NewImmPtr(ty.Types.Unit))))
	f.block(ret())
	f.done()
	if got := intOf(t, e.eval(k)); got.Lo != 4 {
		t.Fatalf("vtable_size = %d", got.Lo)
	}
}

func TestDropGlue(t *testing.T) {
	e := newTestEnv(t)
	u32 := ty.Types.U32
	dAdt := e.adt("D", ty.AdtStruct, 0, ty.ReprOptions{}, 0, variantSpec{name: "D", fields: []fieldSpec{{"p", ty.NewMutRef(u32)}}})
	dT := adtTy(dAdt)
	e.needsDrop[dT] = true
	// drop_glue::<D>(_1: &mut D) { (*(*_1).p) = 42 }
	glue := e.newBody(e.dropGlue, ty.Types.Unit, ty.NewMutRef(dT))
	p := glue.tmp(ty.NewMutRef(u32))
	glue.block(ret(), asg(pl(p), use(cp(fld(deref(pl(1)), 0, ty.NewMutRef(u32))))), asg(deref(pl(p)), use(cint(42, u32))))
	e.shims[ty.InstanceKind{Tag: ty.InstDropGlue, Def: e.dropGlue, Ty: dT}] = glue.body
	// const C: u32 = { let mut x = 0; drop(D { p: &mut x }); x }
	k, f := e.newConst(u32)
	x, r, d := f.tmp(u32), f.tmp(ty.NewMutRef(u32)), f.tmp(dT)
	f.block(&mir.Drop{Place: pl(d), Target: 1, Unwind: mir.UnwindActionContinue, Drop: mir.NoBlock},
		asg(pl(x), use(cint(0, u32))), asg(pl(r), refMut(pl(x))), asg(pl(d), adtAgg(dAdt, 0, nil, mv(pl(r)))))
	f.block(ret(), asg(pl(0), use(cp(pl(x)))))
	f.done()
	if got := intOf(t, e.eval(k)); got.Lo != 42 {
		t.Fatalf("after drop x = %d", got.Lo)
	}
}
