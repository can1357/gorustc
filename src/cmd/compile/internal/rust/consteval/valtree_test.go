package consteval

import (
	"bytes"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/ty"
)

// valueBytes flattens a constant of type t into its bytes, following
// references (relocations) recursively, for comparing round trips.
func (e *testEnv) valueBytes(v mir.ConstValue, t *ty.Ty) []byte {
	e.t.Helper()
	l, err := e.tcx.LayoutOf(ty.FullyMonomorphized, t)
	if err != nil {
		e.t.Fatal(err)
	}
	switch v.Kind {
	case mir.ConstValZeroSized:
		return nil
	case mir.ConstValScalar:
		if v.Scalar.IsPtr {
			pointee, _ := t.BuiltinDeref(true)
			a := e.tcx.GlobalAlloc(v.Scalar.Ptr.Prov.AllocId()).Memory
			pl, _ := e.tcx.LayoutOf(ty.FullyMonomorphized, pointee)
			return append([]byte("&"), e.memBytes(a, v.Scalar.Ptr.Offset, uint64(pl.Size))...)
		}
		d := v.Scalar.Int.Data()
		var b [16]byte
		for i := range 16 {
			if i < 8 {
				b[i] = byte(d.Lo >> (8 * i))
			} else {
				b[i] = byte(d.Hi >> (8 * (i - 8)))
			}
		}
		return b[:v.Scalar.Int.Size()]
	case mir.ConstValSlice:
		a := e.tcx.GlobalAlloc(v.AllocId).Memory
		out := append([]byte("*"), a.Bytes...)
		for i := range 8 {
			out = append(out, byte(v.Meta>>(8*i)))
		}
		return out
	}
	return e.memBytes(e.tcx.GlobalAlloc(v.AllocId).Memory, v.Offset, uint64(l.Size))
}

// memBytes returns size bytes at off, with each pointer replaced by the
// bytes of its target allocation.
func (e *testEnv) memBytes(a *mir.Allocation, off, size uint64) []byte {
	var out []byte
	i := off
	for i < off+size {
		if p, ok := a.Provenance.GetPtr(i); ok {
			t := e.tcx.GlobalAlloc(p.AllocId()).Memory
			out = append(out, '*')
			out = append(out, t.Bytes...)
			i += mir.PointerSize
			continue
		}
		if a.Init.Get(i) {
			out = append(out, a.Bytes[i])
		} else {
			out = append(out, '?')
		}
		i++
	}
	return out
}

func TestValTreeRoundTrips(t *testing.T) {
	e := newTestEnv(t)
	tt := e.types()
	u8, u32, i64 := ty.Types.U8, ty.Types.U32, ty.Types.I64
	strRef := ty.NewImmRef(ty.Types.Str)
	sliceRef := ty.NewImmRef(ty.Types.U8Slice)
	ptT, e3 := adtTy(tt.pt), adtTy(tt.e3)
	optU32 := adtTy(tt.opt, u32)
	nzT := adtTy(tt.nz)
	pat := e.typeOf[tt.nz.Variants[0].Fields[0].Did]
	ordAdt := e.adt("Ord", ty.AdtEnum, 0, ty.ReprOptions{}, 0, variantSpec{name: "Relaxed"}, variantSpec{name: "SeqCst"})
	ordT := adtTy(ordAdt)
	type tc struct {
		name  string
		t     *ty.Ty
		build func(f *fb)
	}
	cases := []tc{
		{"u32", u32, func(f *fb) { f.block(ret(), asg(pl(0), use(cint(77, u32)))) }},
		{"i64", i64, func(f *fb) { f.block(ret(), asg(pl(0), use(cint(-3, i64)))) }},
		{"u128", ty.Types.U128, func(f *fb) {
			f.block(ret(), asg(pl(0), use(cbits(base.Uint128{Hi: 1 << 63, Lo: 5}, ty.Types.U128))))
		}},
		{"bool", ty.Types.Bool, func(f *fb) { f.block(ret(), asg(pl(0), use(cbool(true)))) }},
		{"char", ty.Types.Char, func(f *fb) { f.block(ret(), asg(pl(0), use(cint('λ', ty.Types.Char)))) }},
		{"f64", ty.Types.F64, func(f *fb) { f.block(ret(), asg(pl(0), use(cbits(base.U128From64(0x400921fb54442d18), ty.Types.F64)))) }},
		{"&str", strRef, func(f *fb) { f.block(ret(), asg(pl(0), use(f.e.bytesConst("hello", strRef)))) }},
		{"&[u8]", sliceRef, func(f *fb) { f.block(ret(), asg(pl(0), use(f.e.bytesConst("\x01\x02\x03", sliceRef)))) }},
		{"&[u8] empty", sliceRef, func(f *fb) { f.block(ret(), asg(pl(0), use(f.e.bytesConst("", sliceRef)))) }},
		{"[u32; 3]", ty.NewArrayUsize(u32, 3), func(f *fb) {
			f.block(ret(), asg(pl(0), array(u32, cint(1, u32), cint(2, u32), cint(3, u32))))
		}},
		{"(u8, i64, bool)", ty.NewTup(u8, i64, ty.Types.Bool), func(f *fb) {
			f.block(ret(), asg(pl(0), tuple(cint(1, u8), cint(-2, i64), cbool(true))))
		}},
		{"()", ty.Types.Unit, func(f *fb) { f.block(ret(), asg(pl(0), tuple())) }},
		{"Pt", ptT, func(f *fb) {
			f.block(ret(), asg(pl(0), adtAgg(tt.pt, 0, nil, cint(-1, ty.Types.I16), cint(9, i64), cint(7, u8))))
		}},
		{"S (scalar struct)", adtTy(tt.s), func(f *fb) { f.block(ret(), asg(pl(0), adtAgg(tt.s, 0, nil, cint(5, u32)))) }},
		{"E3::B", e3, func(f *fb) { f.block(ret(), asg(pl(0), adtAgg(tt.e3, 1, nil, cint(500, u32)))) }},
		{"E3::C", e3, func(f *fb) { f.block(ret(), asg(pl(0), adtAgg(tt.e3, 2, nil))) }},
		{"Opt<u32>::Some", optU32, func(f *fb) { f.block(ret(), asg(pl(0), adtAgg(tt.opt, 1, []*ty.Ty{u32}, cint(8, u32)))) }},
		{"Opt<u32>::None", optU32, func(f *fb) { f.block(ret(), asg(pl(0), adtAgg(tt.opt, 0, []*ty.Ty{u32}))) }},
		{"Ord::SeqCst", ordT, func(f *fb) { f.block(ret(), asg(pl(0), adtAgg(ordAdt, 1, nil))) }},
		{"NZ", nzT, func(f *fb) { f.block(ret(), asg(pl(0), adtAgg(tt.nz, 0, nil, cint(3, pat)))) }},
		{"&Pt", ty.NewImmRef(ptT), func(f *fb) {
			p := f.tmp(ptT)
			f.block(ret(), asg(pl(p), adtAgg(tt.pt, 0, nil, cint(1, ty.Types.I16), cint(2, i64), cint(3, u8))), asg(pl(0), ref(pl(p))))
		}},
		{"*const u8 (integer)", ty.NewImmPtr(u8), func(f *fb) {
			f.block(ret(), asg(pl(0), cast(mir.CastPointerWithExposedProvenance, cint(4096, ty.Types.Usize), ty.NewImmPtr(u8))))
		}},
		{"(&str, [Opt<u32>; 2])", ty.NewTup(strRef, ty.NewArrayUsize(optU32, 2)), func(f *fb) {
			a := f.tmp(ty.NewArrayUsize(optU32, 2))
			x, y := f.tmp(optU32), f.tmp(optU32)
			f.block(ret(), asg(pl(x), adtAgg(tt.opt, 1, []*ty.Ty{u32}, cint(1, u32))), asg(pl(y), adtAgg(tt.opt, 0, []*ty.Ty{u32})),
				asg(pl(a), array(optU32, cp(pl(x)), cp(pl(y)))), asg(pl(0), tuple(f.e.bytesConst("ab", strRef), cp(pl(a)))))
		}},
	}
	for _, c := range cases {
		k, f := e.newConst(c.t)
		c.build(f)
		f.done()
		direct := e.eval(k)
		vt, bad, err := e.tcx.ConstEvalGlobalIdForTypeck(ty.FullyMonomorphized, gid(k).Id, base.Span{})
		if err != nil || bad != nil {
			t.Errorf("%s: valtree: %v %v", c.name, err, bad)
			continue
		}
		back := e.tcx.ValTreeToConstVal(ty.NewValueConst(c.t, vt))
		if a, b := e.valueBytes(direct, c.t), e.valueBytes(back, c.t); !bytes.Equal(a, b) {
			t.Errorf("%s: round trip %q != %q", c.name, b, a)
		}
	}
	// Enum value trees: (variant index, fields...).
	k, f := e.newConst(e3)
	f.block(ret(), asg(pl(0), adtAgg(tt.e3, 1, nil, cint(500, u32))))
	f.done()
	vt, _, _ := e.tcx.ConstEvalGlobalIdForTypeck(ty.FullyMonomorphized, gid(k).Id, base.Span{})
	br := vt.Branch()
	if len(br) != 2 || br[0].ValTree().Leaf().Data().Lo != 1 || br[1].ValTree().Leaf().Data().Lo != 500 {
		t.Errorf("E3::B(500) valtree = %v", vt)
	}
	// No valtree: fn pointers and unions.
	fd, ff := e.newFn("g", u32)
	ff.block(ret(), asg(pl(0), use(cint(1, u32))))
	ff.done()
	fnPtr := ty.NewFnPtr(ty.NewFnSig(nil, u32, false, ty.Safe, ty.AbiRust))
	k, f = e.newConst(fnPtr)
	f.block(ret(), asg(pl(0), coerce(ty.ReifyFnPointer, fnOperand(fd), fnPtr)))
	f.done()
	if _, bad, err := e.tcx.ConstEvalGlobalIdForTypeck(ty.FullyMonomorphized, gid(k).Id, base.Span{}); err != nil || bad != fnPtr {
		t.Errorf("fn pointer valtree: bad=%v err=%v", bad, err)
	}
	un := e.adt("U", ty.AdtUnion, 0, ty.ReprOptions{}, 0, variantSpec{name: "U", fields: fs(u32)})
	k, f = e.newConst(adtTy(un))
	f.block(ret(), asg(pl(0), &mir.Aggregate{Kind: &mir.AggregateKind{Kind: mir.AggAdt, Def: un.Did, ActiveField: 0}, Operands: []mir.Operand{cint(1, u32)}}))
	f.done()
	if _, bad, err := e.tcx.ConstEvalGlobalIdForTypeck(ty.FullyMonomorphized, gid(k).Id, base.Span{}); err != nil || bad != adtTy(un) {
		t.Errorf("union valtree: bad=%v err=%v", bad, err)
	}
	// tag_for_variant: Opt<NZ>::None has tag 0 in the niche, Some has none.
	tag, ok := e.tcx.TagForVariant(ty.FullyMonomorphized, adtTy(tt.opt, nzT), 0)
	if !ok || tag.Data().Lo != 0 {
		t.Errorf("tag_for_variant(Opt<NZ>, None) = %v %v", tag, ok)
	}
	if _, ok := e.tcx.TagForVariant(ty.FullyMonomorphized, adtTy(tt.opt, nzT), 1); ok {
		t.Errorf("tag_for_variant(Opt<NZ>, Some) has a tag")
	}
	_ = middle.LangItemOption
}
