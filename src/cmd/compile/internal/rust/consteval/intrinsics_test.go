package consteval

import (
	"encoding/binary"
	"strings"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/ty"
)

var p0 = ty.NewParam(0, "T0")

// intrinsicConst builds `const C: ret = name::<targs>(args)` after the
// statements pre (which may set up locals created through f).
func (e *testEnv) intrinsicConst(ret *ty.Ty, idef base.DefId, targs []ty.GenericArg, setup func(f *fb) ([]mir.Statement, []mir.Operand)) base.DefId {
	k, f := e.newConst(ret)
	stmts, args := setup(f)
	f.block(call(fnOperand(idef, targs...), pl(0), 1, args...), stmts...)
	f.block(ret0())
	f.done()
	return k
}

func noSetup(args ...mir.Operand) func(f *fb) ([]mir.Statement, []mir.Operand) {
	return func(*fb) ([]mir.Statement, []mir.Operand) { return nil, args }
}

func TestTypeIntrinsics(t *testing.T) {
	e := newTestEnv(t)
	tt := e.types()
	us := ty.Types.Usize
	sizeOfI := e.newIntrinsic("size_of", 1, us)
	alignOfI := e.newIntrinsic("align_of", 1, us)
	needsDropI := e.newIntrinsic("needs_drop", 1, ty.Types.Bool)
	variantCountI := e.newIntrinsic("variant_count", 1, us)
	offsetOfI := e.newIntrinsic("offset_of", 1, us, ty.Types.U32, ty.Types.U32)
	ptT := adtTy(tt.pt)
	e3 := adtTy(tt.e3)
	cases := []struct {
		name string
		k    base.DefId
		want uint64
	}{
		{"size_of::<Pt>", e.intrinsicConst(us, sizeOfI, []ty.GenericArg{ty.TypeArg(ptT)}, noSetup()), 16},
		{"align_of::<Pt>", e.intrinsicConst(us, alignOfI, []ty.GenericArg{ty.TypeArg(ptT)}, noSetup()), 8},
		{"size_of::<u128>", e.intrinsicConst(us, sizeOfI, []ty.GenericArg{ty.TypeArg(ty.Types.U128)}, noSetup()), 16},
		{"variant_count::<E3>", e.intrinsicConst(us, variantCountI, []ty.GenericArg{ty.TypeArg(e3)}, noSetup()), 3},
		{"variant_count::<u8>", e.intrinsicConst(us, variantCountI, []ty.GenericArg{ty.TypeArg(ty.Types.U8)}, noSetup()), 0},
		{"needs_drop::<u8>", e.intrinsicConst(ty.Types.Bool, needsDropI, []ty.GenericArg{ty.TypeArg(ty.Types.U8)}, noSetup()), 0},
		{"offset_of!(Pt, x)", e.intrinsicConst(us, offsetOfI, []ty.GenericArg{ty.TypeArg(ptT)}, noSetup(cint(0, ty.Types.U32), cint(0, ty.Types.U32))), 8},
		{"offset_of!(E3, B.0)", e.intrinsicConst(us, offsetOfI, []ty.GenericArg{ty.TypeArg(e3)}, noSetup(cint(1, ty.Types.U32), cint(0, ty.Types.U32))), 4},
	}
	for _, c := range cases {
		if got := intOf(t, e.eval(c.k)); got.Lo != c.want {
			t.Errorf("%s = %d, want %d", c.name, got.Lo, c.want)
		}
	}
}

func TestTypeIdAndName(t *testing.T) {
	e := newTestEnv(t)
	// struct TypeId { t: [*const (); 2] }
	tidAdt := e.adt("TypeId", ty.AdtStruct, 0, ty.ReprOptions{}, 0, variantSpec{name: "TypeId", fields: fs(ty.NewArrayUsize(ty.NewImmPtr(ty.Types.Unit), 2))})
	tidT := adtTy(tidAdt)
	typeID := e.newIntrinsic("type_id", 1, tidT)
	typeIDEq := e.newIntrinsic("type_id_eq", 0, ty.Types.Bool, tidT, tidT)
	typeName := e.newIntrinsic("type_name", 1, ty.NewImmRef(ty.Types.Str))
	mk := func(a, b *ty.Ty) base.DefId {
		k, f := e.newConst(ty.Types.Bool)
		x, y := f.tmp(tidT), f.tmp(tidT)
		f.block(call(fnOperand(typeID, ty.TypeArg(a)), pl(x), 1))
		f.block(call(fnOperand(typeID, ty.TypeArg(b)), pl(y), 2))
		f.block(call(fnOperand(typeIDEq), pl(0), 3, cp(pl(x)), cp(pl(y))))
		f.block(ret())
		f.done()
		return k
	}
	if got := intOf(t, e.eval(mk(ty.Types.U32, ty.Types.U32))); got.Lo != 1 {
		t.Errorf("TypeId::of::<u32>() == TypeId::of::<u32>() is false")
	}
	if got := intOf(t, e.eval(mk(ty.Types.U32, ty.Types.I32))); got.Lo != 0 {
		t.Errorf("TypeId::of::<u32>() == TypeId::of::<i32>() is true")
	}
	// A TypeId constant: two pointer chunks with GlobalTypeId provenance.
	k := e.intrinsicConst(tidT, typeID, []ty.GenericArg{ty.TypeArg(ty.Types.U64)}, noSetup())
	_, m := e.evalAlloc(k)
	h := e.tcx.TypeIdHash(ty.Types.U64)
	var rel []Reloc
	Relocations(e.tcx, m, func(r Reloc) { rel = append(rel, r) })
	if len(rel) != 2 || rel[0].Target.Kind != mir.GlobalTypeId || rel[0].Target.Ty != ty.Types.U64 || rel[0].Addend != h.Lo || rel[1].Addend != h.Hi {
		t.Fatalf("TypeId relocations: %+v", rel)
	}
	// type_name::<u32>() == "u32"
	k = e.intrinsicConst(ty.NewImmRef(ty.Types.Str), typeName, []ty.GenericArg{ty.TypeArg(ty.Types.U32)}, noSetup())
	_, m = e.evalAlloc(k)
	rel = nil
	Relocations(e.tcx, m, func(r Reloc) { rel = append(rel, r) })
	if len(rel) != 1 || string(rel[0].Target.Memory.Bytes) != "u32" || binary.LittleEndian.Uint64(m.Bytes[8:]) != 3 {
		t.Fatalf("type_name::<u32>: %+v", rel)
	}
}

func TestMemoryIntrinsics(t *testing.T) {
	e := newTestEnv(t)
	u8, u32, us := ty.Types.U8, ty.Types.U32, ty.Types.Usize
	arr := ty.NewArrayUsize(u32, 4)
	pT, mpT := ty.NewImmPtr(p0), ty.NewMutPtr(p0)
	copyI := e.newIntrinsic("copy", 1, ty.Types.Unit, pT, mpT, us)
	writeBytesI := e.newIntrinsic("write_bytes", 1, ty.Types.Unit, mpT, u8, us)
	compareI := e.newIntrinsic("compare_bytes", 0, ty.Types.I32, ty.NewImmPtr(u8), ty.NewImmPtr(u8), us)
	rawEqI := e.newIntrinsic("raw_eq", 1, ty.Types.Bool, ty.NewImmRef(p0), ty.NewImmRef(p0))
	blackBoxI := e.newIntrinsic("black_box", 1, p0, p0)
	arithI := e.newIntrinsic("arith_offset", 1, pT, pT, ty.Types.Isize)
	vloadI := e.newIntrinsic("volatile_load", 1, p0, pT)
	vstoreI := e.newIntrinsic("volatile_store", 1, ty.Types.Unit, mpT, p0)
	swapI := e.newIntrinsic("typed_swap_nonoverlapping", 1, ty.Types.Unit, mpT, mpT)
	sizeOfValI := e.newIntrinsic("size_of_val", 1, us, pT)
	alignOfValI := e.newIntrinsic("align_of_val", 1, us, pT)

	// copy + write_bytes + volatile + arith_offset on an array:
	// a = [1,2,3,4]; copy(&a[0], &mut a[1], 2) -> [1,1,2,4];
	// write_bytes(&mut a[3], 0xff, 1) -> [1,1,2,0xffffffff];
	// volatile_store(&mut a[0], 9); result = volatile_load(arith_offset(&a[0], 2)) + a[0] -> 2 + 9
	k, f := e.newConst(u32)
	a, p, q, r, v1, x := f.tmp(arr), f.tmp(ty.NewImmPtr(u32)), f.tmp(ty.NewMutPtr(u32)), f.tmp(ty.NewMutPtr(u32)), f.tmp(u32), f.tmp(ty.Types.Unit)
	ci := func(i uint64) mir.Place { return pl(a).ProjectDeeper(mir.ConstantIndexElem(i, 4, false)) }
	f.block(call(fnOperand(copyI, ty.TypeArg(u32)), pl(x), 1, cp(pl(p)), cp(pl(q)), cint(2, us)),
		asg(pl(a), array(u32, cint(1, u32), cint(2, u32), cint(3, u32), cint(4, u32))),
		asg(pl(p), rawPtr(ci(0))),
		asg(pl(q), &mir.RawPtr{Kind: mir.RawPtrMut, Place: ci(1)}),
		asg(pl(r), &mir.RawPtr{Kind: mir.RawPtrMut, Place: ci(3)}))
	f.block(call(fnOperand(writeBytesI, ty.TypeArg(u32)), pl(x), 2, cp(pl(r)), cint(0xff, u8), cint(1, us)))
	f.block(call(fnOperand(vstoreI, ty.TypeArg(u32)), pl(x), 3, mv(pl(f.tmp(ty.NewMutPtr(u32)))), cint(9, u32)),
		asg(pl(mir.Local(len(f.body.LocalDecls)-1)), &mir.RawPtr{Kind: mir.RawPtrMut, Place: ci(0)}))
	pp := f.tmp(ty.NewImmPtr(u32))
	f.block(call(fnOperand(arithI, ty.TypeArg(u32)), pl(pp), 4, cp(pl(p)), cint(2, ty.Types.Isize)))
	f.block(call(fnOperand(vloadI, ty.TypeArg(u32)), pl(v1), 5, cp(pl(pp))))
	f.block(ret(), asg(pl(0), bin(mir.BinAdd, cp(pl(v1)), cp(ci(0)))))
	f.done()
	if got := intOf(t, e.eval(k)); got.Lo != 11 {
		t.Errorf("memory intrinsics result = %d, want 11", got.Lo)
	}
	// Check the full array state with a second const returning it.
	k, f = e.newConst(arr)
	a, p, q, r = f.tmp(arr), f.tmp(ty.NewImmPtr(u32)), f.tmp(ty.NewMutPtr(u32)), f.tmp(ty.NewMutPtr(u32))
	x = f.tmp(ty.Types.Unit)
	f.block(call(fnOperand(copyI, ty.TypeArg(u32)), pl(x), 1, cp(pl(p)), cp(pl(q)), cint(2, us)),
		asg(pl(a), array(u32, cint(1, u32), cint(2, u32), cint(3, u32), cint(4, u32))),
		asg(pl(p), rawPtr(ci(0))),
		asg(pl(q), &mir.RawPtr{Kind: mir.RawPtrMut, Place: ci(1)}),
		asg(pl(r), &mir.RawPtr{Kind: mir.RawPtrMut, Place: ci(3)}))
	f.block(call(fnOperand(writeBytesI, ty.TypeArg(u32)), pl(x), 2, cp(pl(r)), cint(0xff, u8), cint(1, us)))
	f.block(ret(), asg(pl(0), use(cp(pl(a)))))
	f.done()
	m := e.memOf(e.eval(k))
	want := []uint32{1, 1, 2, 0xffffffff}
	for i, w := range want {
		if got := binary.LittleEndian.Uint32(m[4*i:]); got != w {
			t.Errorf("a[%d] = %#x, want %#x", i, got, w)
		}
	}

	// compare_bytes / raw_eq / black_box
	b1 := e.bytesConst("abcd", ty.NewImmRef(ty.Types.U8Slice))
	b2 := e.bytesConst("abce", ty.NewImmRef(ty.Types.U8Slice))
	// compare_bytes requires thin pointers: cast through raw slice pointers.
	k, f = e.newConst(ty.Types.I32)
	s1, s2 := f.tmp(ty.NewImmRef(ty.Types.U8Slice)), f.tmp(ty.NewImmRef(ty.Types.U8Slice))
	r1, r2 := f.tmp(ty.NewImmPtr(ty.Types.U8Slice)), f.tmp(ty.NewImmPtr(ty.Types.U8Slice))
	c1, c2 := f.tmp(ty.NewImmPtr(u8)), f.tmp(ty.NewImmPtr(u8))
	f.block(call(fnOperand(compareI), pl(0), 1, cp(pl(c1)), cp(pl(c2)), cint(4, us)),
		asg(pl(s1), use(b1)), asg(pl(s2), use(b2)),
		asg(pl(r1), cast(mir.CastPtrToPtr, cp(pl(s1)), ty.NewImmPtr(ty.Types.U8Slice))),
		asg(pl(r2), cast(mir.CastPtrToPtr, cp(pl(s2)), ty.NewImmPtr(ty.Types.U8Slice))),
		asg(pl(c1), cast(mir.CastPtrToPtr, cp(pl(r1)), ty.NewImmPtr(u8))),
		asg(pl(c2), cast(mir.CastPtrToPtr, cp(pl(r2)), ty.NewImmPtr(u8))))
	f.block(ret())
	f.done()
	if got := intOf(t, e.eval(k)); got.Lo != 0xffffffff {
		t.Errorf("compare_bytes(abcd, abce) = %#x, want -1", got.Lo)
	}
	k, f = e.newConst(ty.Types.Bool)
	x1, x2, rr1, rr2 := f.tmp(u32), f.tmp(u32), f.tmp(ty.NewImmRef(u32)), f.tmp(ty.NewImmRef(u32))
	bb := f.tmp(u32)
	f.block(call(fnOperand(blackBoxI, ty.TypeArg(u32)), pl(bb), 1, cint(77, u32)), asg(pl(x1), use(cint(77, u32))))
	f.block(call(fnOperand(rawEqI, ty.TypeArg(u32)), pl(0), 2, cp(pl(rr1)), cp(pl(rr2))),
		asg(pl(x2), use(cp(pl(bb)))), asg(pl(rr1), ref(pl(x1))), asg(pl(rr2), ref(pl(x2))))
	f.block(ret())
	f.done()
	if got := intOf(t, e.eval(k)); got.Lo != 1 {
		t.Errorf("raw_eq(&77, &black_box(77)) = %d", got.Lo)
	}
	// typed_swap_nonoverlapping, size_of_val / align_of_val on a slice
	k, f = e.newConst(ty.NewTup(u32, u32))
	sa, sb, pa, pb := f.tmp(u32), f.tmp(u32), f.tmp(ty.NewMutPtr(u32)), f.tmp(ty.NewMutPtr(u32))
	f.block(call(fnOperand(swapI, ty.TypeArg(u32)), pl(f.tmp(ty.Types.Unit)), 1, cp(pl(pa)), cp(pl(pb))),
		asg(pl(sa), use(cint(1, u32))), asg(pl(sb), use(cint(2, u32))),
		asg(pl(pa), &mir.RawPtr{Kind: mir.RawPtrMut, Place: pl(sa)}), asg(pl(pb), &mir.RawPtr{Kind: mir.RawPtrMut, Place: pl(sb)}))
	f.block(ret(), asg(pl(0), tuple(cp(pl(sa)), cp(pl(sb)))))
	f.done()
	if m := e.memOf(e.eval(k)); binary.LittleEndian.Uint32(m) != 2 || binary.LittleEndian.Uint32(m[4:]) != 1 {
		t.Errorf("after swap (a, b) = %v", m[:8])
	}
	sliceU32 := ty.NewSlice(u32)
	k, f = e.newConst(ty.NewTup(us, us))
	a = f.tmp(arr)
	sr, sp := f.tmp(ty.NewImmRef(sliceU32)), f.tmp(ty.NewImmPtr(sliceU32))
	sz, al := f.tmp(us), f.tmp(us)
	f.block(call(fnOperand(sizeOfValI, ty.TypeArg(sliceU32)), pl(sz), 1, cp(pl(sp))),
		asg(pl(a), array(u32, cint(1, u32), cint(2, u32), cint(3, u32), cint(4, u32))),
		asg(pl(sr), coerce(ty.Unsize, mir.Operand{}, ty.NewImmRef(sliceU32))))
	bd := &f.body.BasicBlocks.Mut()[0]
	ar := f.tmp(ty.NewImmRef(arr))
	bd.Statements[1] = asg(pl(ar), ref(pl(a)))
	bd.Statements = append(bd.Statements, asg(pl(sr), coerce(ty.Unsize, cp(pl(ar)), ty.NewImmRef(sliceU32))),
		asg(pl(sp), cast(mir.CastPtrToPtr, cp(pl(sr)), ty.NewImmPtr(sliceU32))))
	f.block(call(fnOperand(alignOfValI, ty.TypeArg(sliceU32)), pl(al), 2, cp(pl(sp))))
	f.block(ret(), asg(pl(0), tuple(cp(pl(sz)), cp(pl(al)))))
	f.done()
	_, mm := e.evalAlloc(k)
	if binary.LittleEndian.Uint64(mm.Bytes) != 16 || binary.LittleEndian.Uint64(mm.Bytes[8:]) != 4 {
		t.Errorf("size_of_val/align_of_val of [u32] (4) = %v", mm.Bytes)
	}
}

func TestArithIntrinsics(t *testing.T) {
	e := newTestEnv(t)
	u32, u8 := ty.Types.U32, ty.Types.U8
	exactDivI := e.newIntrinsic("exact_div", 1, p0, p0, p0)
	ctlzNZ := e.newIntrinsic("ctlz_nonzero", 1, u32, p0)
	statKnown := e.newIntrinsic("is_val_statically_known", 1, ty.Types.Bool, p0)
	k := e.intrinsicConst(u32, exactDivI, []ty.GenericArg{ty.TypeArg(u32)}, noSetup(cint(42, u32), cint(6, u32)))
	if got := intOf(t, e.eval(k)); got.Lo != 7 {
		t.Errorf("exact_div(42, 6) = %d", got.Lo)
	}
	k = e.intrinsicConst(u32, exactDivI, []ty.GenericArg{ty.TypeArg(u32)}, noSetup(cint(43, u32), cint(6, u32)))
	if err := e.evalErr(k); err == nil || !strings.Contains(err.Msg, "without remainder") {
		t.Errorf("exact_div(43, 6) error = %v", err)
	}
	k = e.intrinsicConst(u32, ctlzNZ, []ty.GenericArg{ty.TypeArg(u8)}, noSetup(cint(0, u8)))
	if err := e.evalErr(k); err == nil || err.Msg != "evaluation of constant failed: `ctlz_nonzero` called on 0" && !strings.Contains(err.Msg, "called on 0") {
		t.Errorf("ctlz_nonzero(0) error = %v", err)
	}
	k = e.intrinsicConst(ty.Types.Bool, statKnown, []ty.GenericArg{ty.TypeArg(u32)}, noSetup(cint(1, u32)))
	if got := intOf(t, e.eval(k)); got.Lo != 0 {
		t.Errorf("is_val_statically_known = %d", got.Lo)
	}
	// unchecked_add overflow through the MIR op is UB.
	k, f := e.newConst(u8)
	f.block(ret(), asg(pl(0), bin(mir.BinAddUnchecked, cint(200, u8), cint(100, u8))))
	f.done()
	if err := e.evalErr(k); err == nil || !strings.Contains(err.Msg, "unchecked_add") {
		t.Errorf("unchecked_add overflow error = %v", err)
	}
}

func TestValidityAndHeapIntrinsics(t *testing.T) {
	e := newTestEnv(t)
	u8, us := ty.Types.U8, ty.Types.Usize
	inhab := e.newIntrinsic("assert_inhabited", 1, ty.Types.Unit)
	zero := e.newIntrinsic("assert_zero_valid", 1, ty.Types.Unit)
	uninit := e.newIntrinsic("assert_mem_uninitialized_valid", 1, ty.Types.Unit)
	k := e.intrinsicConst(ty.Types.Unit, inhab, []ty.GenericArg{ty.TypeArg(u8)}, noSetup())
	if v := e.eval(k); v.Kind != mir.ConstValZeroSized {
		t.Errorf("assert_inhabited::<u8> = %+v", v)
	}
	k = e.intrinsicConst(ty.Types.Unit, zero, []ty.GenericArg{ty.TypeArg(ty.NewImmRef(u8))}, noSetup())
	if err := e.evalErr(k); err == nil || !strings.Contains(err.Msg, "attempted to zero-initialize type `&u8`") {
		t.Errorf("assert_zero_valid::<&u8> error = %v", err)
	}
	k = e.intrinsicConst(ty.Types.Unit, uninit, []ty.GenericArg{ty.TypeArg(ty.Types.Char)}, noSetup())
	if err := e.evalErr(k); err == nil || !strings.Contains(err.Msg, "uninitialized, which is invalid") {
		t.Errorf("assert_mem_uninitialized_valid::<char> error = %v", err)
	}
	k = e.intrinsicConst(ty.Types.Unit, uninit, []ty.GenericArg{ty.TypeArg(ty.Types.Bool)}, noSetup())
	if v := e.eval(k); v.Kind != mir.ConstValZeroSized {
		t.Errorf("assert_mem_uninitialized_valid::<bool> = %+v", v)
	}
	k = e.intrinsicConst(ty.Types.Unit, inhab, []ty.GenericArg{ty.TypeArg(ty.Types.Never)}, noSetup())
	if err := e.evalErr(k); err == nil || !strings.Contains(err.Msg, "attempted to instantiate uninhabited type `!`") {
		t.Errorf("assert_inhabited::<!> error = %v", err)
	}

	// const_allocate + write + const_make_global: a `&'static u32` to heap memory.
	alloc := e.newIntrinsic("const_allocate", 0, ty.NewMutPtr(u8), us, us)
	makeGlobal := e.newIntrinsic("const_make_global", 0, ty.NewImmPtr(u8), ty.NewMutPtr(u8))
	dealloc := e.newIntrinsic("const_deallocate", 0, ty.Types.Unit, ty.NewMutPtr(u8), us, us)
	cmp := e.newIntrinsic("ptr_guaranteed_cmp", 1, u8, ty.NewImmPtr(p0), ty.NewImmPtr(p0))
	u32 := ty.Types.U32
	kh, f := e.newConst(ty.NewImmRef(u32))
	p, q, g := f.tmp(ty.NewMutPtr(u8)), f.tmp(ty.NewMutPtr(u32)), f.tmp(ty.NewImmPtr(u8))
	f.block(call(fnOperand(alloc), pl(p), 1, cint(4, us), cint(4, us)))
	f.block(call(fnOperand(makeGlobal), pl(g), 2, cp(pl(p))),
		asg(pl(q), cast(mir.CastPtrToPtr, cp(pl(p)), ty.NewMutPtr(u32))),
		asg(deref(pl(q)), use(cint(0xdead, u32))))
	f.block(ret(), asg(pl(0), ref(deref(pl(f.tmp(ty.NewImmPtr(u32)))))))
	bd := &f.body.BasicBlocks.Mut()[2]
	gl := mir.Local(len(f.body.LocalDecls) - 1)
	bd.Statements = append([]mir.Statement{asg(pl(gl), cast(mir.CastPtrToPtr, cp(pl(g)), ty.NewImmPtr(u32)))}, bd.Statements...)
	f.done()
	_, m := e.evalAlloc(kh)
	var rel []Reloc
	Relocations(e.tcx, m, func(r Reloc) { rel = append(rel, r) })
	if len(rel) != 1 || rel[0].Target.Kind != mir.GlobalMemory || binary.LittleEndian.Uint32(rel[0].Target.Memory.Bytes) != 0xdead || rel[0].Target.Memory.Mutability != ty.Immut {
		t.Fatalf("heap const relocations: %+v", rel)
	}
	// const_allocate + const_deallocate leaves nothing; ptr_guaranteed_cmp of p with itself.
	kd, f := e.newConst(u8)
	p = f.tmp(ty.NewMutPtr(u8))
	pc := f.tmp(ty.NewImmPtr(u8))
	f.block(call(fnOperand(alloc), pl(p), 1, cint(8, us), cint(8, us)))
	f.block(call(fnOperand(cmp, ty.TypeArg(u8)), pl(0), 2, cp(pl(pc)), cint(0, ty.NewImmPtr(u8))), asg(pl(pc), cast(mir.CastPtrToPtr, cp(pl(p)), ty.NewImmPtr(u8))))
	f.block(call(fnOperand(dealloc), pl(f.tmp(ty.Types.Unit)), 3, cp(pl(p)), cint(8, us), cint(8, us)))
	f.block(ret())
	f.done()
	if got := intOf(t, e.eval(kd)); got.Lo != 0 {
		t.Errorf("ptr_guaranteed_cmp(heap ptr, null) = %d, want 0", got.Lo)
	}
}

func TestAtomicsWithEnumOrdering(t *testing.T) {
	e := newTestEnv(t)
	u32 := ty.Types.U32
	ordAdt := e.adt("AtomicOrdering", ty.AdtEnum, 0, ty.ReprOptions{}, 0,
		variantSpec{name: "Relaxed"}, variantSpec{name: "Release"}, variantSpec{name: "Acquire"}, variantSpec{name: "AcqRel"}, variantSpec{name: "SeqCst"})
	ordT := adtTy(ordAdt)
	seqCst := ty.NewValueConst(ordT, ty.BranchValTree(ty.NewValueConst(ty.Types.U32, ty.LeafValTree(ty.NewScalarInt(base.U128From64(4), 4)))))
	p1 := ty.NewParam(1, "T1")
	xadd := e.newIntrinsic("atomic_xadd", 2, p0, ty.NewMutPtr(p0), p1)
	load := e.newIntrinsic("atomic_load", 1, p0, ty.NewImmPtr(p0))
	cx := e.newIntrinsic("atomic_cxchg", 1, ty.NewTup(p0, ty.Types.Bool), ty.NewMutPtr(p0), p0, p0)
	fence := e.newIntrinsic("atomic_fence", 0, ty.Types.Unit)
	// let mut x = 5; xadd(&mut x, 3) (old 5); cxchg(&mut x, 8, 10) -> (8, true); fence; atomic_load(&x) + old
	k, f := e.newConst(u32)
	x, px, old, l := f.tmp(u32), f.tmp(ty.NewMutPtr(u32)), f.tmp(u32), f.tmp(u32)
	res := f.tmp(ty.NewTup(u32, ty.Types.Bool))
	f.block(call(fnOperand(xadd, ty.TypeArg(u32), ty.TypeArg(u32), ty.ConstArg(seqCst)), pl(old), 1, cp(pl(px)), cint(3, u32)),
		asg(pl(x), use(cint(5, u32))), asg(pl(px), &mir.RawPtr{Kind: mir.RawPtrMut, Place: pl(x)}))
	f.block(call(fnOperand(cx, ty.TypeArg(u32), ty.ConstArg(seqCst), ty.ConstArg(seqCst)), pl(res), 2, cp(pl(px)), cint(8, u32), cint(10, u32)))
	f.block(call(fnOperand(fence, ty.ConstArg(seqCst)), pl(f.tmp(ty.Types.Unit)), 3))
	f.block(call(fnOperand(load, ty.TypeArg(u32), ty.ConstArg(seqCst), ty.ConstArg(ty.NewBoolConst(false))), pl(l), 4, cp(pl(px))))
	f.block(ret(), asg(pl(0), bin(mir.BinAdd, cp(pl(l)), cp(pl(old)))))
	f.done()
	if got := intOf(t, e.eval(k)); got.Lo != 15 {
		t.Fatalf("atomics result = %d, want 15", got.Lo)
	}
}

func TestCallerLocation(t *testing.T) {
	e := newTestEnv(t)
	sm := e.tcx.Sess().Sources
	file := sm.AddFile("src/lib.rs", []byte("fn main() {\n    let l = Location::caller();\n}\n"), base.CrateNum(0), base.Edition2021)
	sp := base.Span{Lo: file.Start + 20, Hi: file.Start + 38}
	locAdt := e.adt("Location", ty.AdtStruct, 0, ty.ReprOptions{}, 0, variantSpec{name: "Location",
		fields: []fieldSpec{{"file", ty.NewImmRef(ty.Types.Str)}, {"line", ty.Types.U32}, {"col", ty.Types.U32}}})
	e.langs.Set(middle.LangItemPanicLocation, locAdt.Did)
	locRef := ty.NewImmRef(adtTy(locAdt))
	cl := e.newIntrinsic("caller_location", 0, locRef)
	k, f := e.newConst(locRef)
	f.block(call(fnOperand(cl), pl(0), 1))
	f.body.BasicBlocks.Mut()[0].Terminator.SourceInfo.Span = sp
	f.block(ret())
	f.done()
	_, m := e.evalAlloc(k)
	var rel []Reloc
	Relocations(e.tcx, m, func(r Reloc) { rel = append(rel, r) })
	if len(rel) != 1 {
		t.Fatalf("caller location relocations: %+v", rel)
	}
	loc := rel[0].Target.Memory
	lay, _ := e.tcx.LayoutOf(ty.FullyMonomorphized, adtTy(locAdt))
	line := binary.LittleEndian.Uint32(loc.Bytes[lay.Fields.Offset(1):])
	col := binary.LittleEndian.Uint32(loc.Bytes[lay.Fields.Offset(2):])
	var frel []Reloc
	Relocations(e.tcx, loc, func(r Reloc) { frel = append(frel, r) })
	fname := string(frel[0].Target.Memory.Bytes[:binary.LittleEndian.Uint64(loc.Bytes[lay.Fields.Offset(0)+8:])])
	if fname != "src/lib.rs" || line != 2 || col != 9 {
		t.Fatalf("caller location = %s:%d:%d", fname, line, col)
	}
	if b := frel[0].Target.Memory.Bytes; b[len(b)-1] != 0 {
		t.Fatalf("file name is not NUL-terminated: %q", b)
	}
}

func TestReflectionIntrinsics(t *testing.T) {
	e := newTestEnv(t)
	tt := e.types()
	us, u32 := ty.Types.Usize, ty.Types.U32
	tidAdt := e.adt("TypeId", ty.AdtStruct, 0, ty.ReprOptions{}, 0, variantSpec{name: "TypeId", fields: fs(ty.NewArrayUsize(ty.NewImmPtr(ty.Types.Unit), 2))})
	tidT := adtTy(tidAdt)
	optUs, optTid := adtTy(tt.opt, us), adtTy(tt.opt, tidT)
	typeID := e.newIntrinsic("type_id", 1, tidT)
	sizeOf := e.newIntrinsic("type_id_size_of", 0, optUs, tidT)
	pointsTo := e.newIntrinsic("type_id_points_to", 0, optTid, tidT)
	arrayLen := e.newIntrinsic("type_id_array_len", 0, us, tidT)
	typeIDEq := e.newIntrinsic("type_id_eq", 0, ty.Types.Bool, tidT, tidT)
	run := func(rt *ty.Ty, intr base.DefId, of *ty.Ty) base.DefId {
		k, f := e.newConst(rt)
		x := f.tmp(tidT)
		f.block(call(fnOperand(typeID, ty.TypeArg(of)), pl(x), 1))
		f.block(call(fnOperand(intr), pl(0), 2, cp(pl(x))))
		f.block(ret())
		f.done()
		return k
	}
	// size_of: Some(4) for u32, None for [u32].
	m := e.memOf(e.eval(run(optUs, sizeOf, u32)))
	if binary.LittleEndian.Uint64(m) != 1 || binary.LittleEndian.Uint64(m[8:]) != 4 {
		t.Errorf("type_id_size_of(u32) = %v", m)
	}
	m = e.memOf(e.eval(run(optUs, sizeOf, ty.NewSlice(u32))))
	if binary.LittleEndian.Uint64(m) != 0 {
		t.Errorf("type_id_size_of([u32]) = %v", m)
	}
	if got := intOf(t, e.eval(run(us, arrayLen, ty.NewArrayUsize(u32, 7)))); got.Lo != 7 {
		t.Errorf("type_id_array_len([u32; 7]) = %d", got.Lo)
	}
	// points_to(&u32) is Some(TypeId::of::<u32>()).
	k, f := e.newConst(ty.Types.Bool)
	x, o, y := f.tmp(tidT), f.tmp(optTid), f.tmp(tidT)
	f.block(call(fnOperand(typeID, ty.TypeArg(ty.NewImmRef(u32))), pl(x), 1))
	f.block(call(fnOperand(pointsTo), pl(o), 2, cp(pl(x))))
	f.block(call(fnOperand(typeID, ty.TypeArg(u32)), pl(y), 3))
	f.block(call(fnOperand(typeIDEq), pl(0), 4, cp(fld(mir.PlaceFromLocal(o).ProjectDeeper(mir.DowncastElem("Some", 1)), 0, tidT)), cp(pl(y))))
	f.block(ret())
	f.done()
	if got := intOf(t, e.eval(k)); got.Lo != 1 {
		t.Errorf("type_id_points_to(&u32) != Some(TypeId::of::<u32>())")
	}
}
