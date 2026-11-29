package consteval

import (
	"encoding/binary"
	"math"
	"strings"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/ty"
)

// simdType defines `#[repr(simd)] struct name<T>([T; n])` instantiated at
// elem.
func (e *testEnv) simdType(name string, elem *ty.Ty, n uint64) (*ty.AdtDef, *ty.Ty) {
	a := e.adt(name, ty.AdtStruct, 0, ty.ReprOptions{Flags: ty.ReprSimd}, 0, variantSpec{name: name, fields: fs(ty.NewArrayUsize(elem, n))})
	return a, adtTy(a)
}

// buildVec assigns `v = Name([lanes])` through a temporary array.
func (f *fb) buildVec(a *ty.AdtDef, elem *ty.Ty, n uint64, lanes ...mir.Operand) (mir.Local, []mir.Statement) {
	arr := f.tmp(ty.NewArrayUsize(elem, n))
	v := f.tmp(adtTy(a))
	return v, []mir.Statement{asg(pl(arr), array(elem, lanes...)), asg(pl(v), adtAgg(a, 0, nil, mv(pl(arr))))}
}

func u32s(vs ...int64) []mir.Operand {
	out := make([]mir.Operand, len(vs))
	for i, v := range vs {
		out[i] = cint(v, ty.Types.U32)
	}
	return out
}

func lanesU32(m []byte, n int) []uint32 {
	out := make([]uint32, n)
	for i := range out {
		out[i] = binary.LittleEndian.Uint32(m[4*i:])
	}
	return out
}

func eqU32(a []uint32, b ...uint32) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// TestSimdShuffleIdxConst: `const { SimdShuffleIdx([3, 0, 2, 1]) }` stays
// in memory as an indirect value whose bytes are the u32 lanes.
func TestSimdShuffleIdxConst(t *testing.T) {
	e := newTestEnv(t)
	a, vt := e.simdType("SimdShuffleIdx", ty.Types.U32, 4)
	k, f := e.newConst(vt)
	arr := f.tmp(ty.NewArrayUsize(ty.Types.U32, 4))
	f.block(ret(), asg(pl(arr), array(ty.Types.U32, u32s(3, 0, 2, 1)...)), asg(pl(0), adtAgg(a, 0, nil, cp(pl(arr)))))
	f.done()
	v := e.eval(k)
	if v.Kind != mir.ConstValIndirect {
		t.Fatalf("SimdShuffleIdx const is %+v, want indirect", v)
	}
	if got := lanesU32(e.memOf(v), 4); !eqU32(got, 3, 0, 2, 1) {
		t.Fatalf("lanes = %v", got)
	}
}

func TestSimdIntrinsics(t *testing.T) {
	e := newTestEnv(t)
	u32 := ty.Types.U32
	a, vt := e.simdType("u32x4", u32, 4)
	_, mt := e.simdType("m32x4", ty.Types.I32, 4)
	t0 := ty.NewParam(0, "T0")
	splat := e.newIntrinsic("simd_splat", 2, ty.NewParam(0, "T0"), ty.NewParam(1, "T1"))
	add := e.newIntrinsic("simd_add", 1, t0, t0, t0)
	shl := e.newIntrinsic("simd_shl", 1, t0, t0, t0)
	lt := e.newIntrinsic("simd_lt", 2, ty.NewParam(1, "T1"), t0, t0)
	sel := e.newIntrinsic("simd_select", 2, ty.NewParam(1, "T1"), t0, ty.NewParam(1, "T1"), ty.NewParam(1, "T1"))
	shuffle := e.newIntrinsic("simd_shuffle", 3, ty.NewParam(2, "T2"), t0, t0, ty.NewParam(1, "T1"))
	extract := e.newIntrinsic("simd_extract", 2, ty.NewParam(1, "T1"), t0, u32)
	insert := e.newIntrinsic("simd_insert", 2, t0, t0, u32, ty.NewParam(1, "T1"))
	reduceAdd := e.newIntrinsic("simd_reduce_add_ordered", 2, ty.NewParam(1, "T1"), t0, ty.NewParam(1, "T1"))
	bitmask := e.newIntrinsic("simd_bitmask", 2, ty.NewParam(1, "T1"), t0)
	reduceMax := e.newIntrinsic("simd_reduce_max", 2, ty.NewParam(1, "T1"), t0)
	castI := e.newIntrinsic("simd_cast", 2, ty.NewParam(1, "T1"), t0)
	_, ft := e.simdType("f32x4", ty.Types.F32, 4)

	// splat(7) + [1,2,3,4] = [8,9,10,11]
	k, f := e.newConst(vt)
	s := f.tmp(vt)
	v, st := f.buildVec(a, u32, 4, u32s(1, 2, 3, 4)...)
	f.block(call(fnOperand(splat, ty.TypeArg(vt), ty.TypeArg(u32)), pl(s), 1, cint(7, u32)), st...)
	f.block(call(fnOperand(add, ty.TypeArg(vt)), pl(0), 2, cp(pl(s)), cp(pl(v))))
	f.block(ret())
	f.done()
	if got := lanesU32(e.memOf(e.eval(k)), 4); !eqU32(got, 8, 9, 10, 11) {
		t.Errorf("splat+add = %v", got)
	}
	// A splat const item by itself.
	k, f = e.newConst(vt)
	f.block(call(fnOperand(splat, ty.TypeArg(vt), ty.TypeArg(u32)), pl(0), 1, cint(5, u32)))
	f.block(ret())
	f.done()
	if got := lanesU32(e.memOf(e.eval(k)), 4); !eqU32(got, 5, 5, 5, 5) {
		t.Errorf("splat = %v", got)
	}
	// select(lt([1,5,3,7], splat 4), [1,5,3,7], [10,20,30,40]) = [1,20,3,40]
	k, f = e.newConst(vt)
	x, sx := f.buildVec(a, u32, 4, u32s(1, 5, 3, 7)...)
	y, sy := f.buildVec(a, u32, 4, u32s(10, 20, 30, 40)...)
	four, m := f.tmp(vt), f.tmp(mt)
	f.block(call(fnOperand(splat, ty.TypeArg(vt), ty.TypeArg(u32)), pl(four), 1, cint(4, u32)), append(sx, sy...)...)
	f.block(call(fnOperand(lt, ty.TypeArg(vt), ty.TypeArg(mt)), pl(m), 2, cp(pl(x)), cp(pl(four))))
	f.block(call(fnOperand(sel, ty.TypeArg(mt), ty.TypeArg(vt)), pl(0), 3, cp(pl(m)), cp(pl(x)), cp(pl(y))))
	f.block(ret())
	f.done()
	if got := lanesU32(e.memOf(e.eval(k)), 4); !eqU32(got, 1, 20, 3, 40) {
		t.Errorf("select = %v", got)
	}
	// bitmask(lt(...)) = 0b0101
	k, f = e.newConst(ty.Types.U8)
	x, sx = f.buildVec(a, u32, 4, u32s(1, 5, 3, 7)...)
	four, m = f.tmp(vt), f.tmp(mt)
	f.block(call(fnOperand(splat, ty.TypeArg(vt), ty.TypeArg(u32)), pl(four), 1, cint(4, u32)), sx...)
	f.block(call(fnOperand(lt, ty.TypeArg(vt), ty.TypeArg(mt)), pl(m), 2, cp(pl(x)), cp(pl(four))))
	f.block(call(fnOperand(bitmask, ty.TypeArg(mt), ty.TypeArg(ty.Types.U8)), pl(0), 3, cp(pl(m))))
	f.block(ret())
	f.done()
	if got := intOf(t, e.eval(k)); got.Lo != 0b0101 {
		t.Errorf("bitmask = %b", got.Lo)
	}
	// shuffle([1,2,3,4], [5,6,7,8], idx [7,0,5,2]) = [8,1,6,3]; extract lane 2; insert
	ia, it := e.simdType("idx4", u32, 4)
	k, f = e.newConst(vt)
	x, sx = f.buildVec(a, u32, 4, u32s(1, 2, 3, 4)...)
	y, sy = f.buildVec(a, u32, 4, u32s(5, 6, 7, 8)...)
	ix, si := f.buildVec(ia, u32, 4, u32s(7, 0, 5, 2)...)
	sh := f.tmp(vt)
	f.block(call(fnOperand(shuffle, ty.TypeArg(vt), ty.TypeArg(it), ty.TypeArg(vt)), pl(sh), 1, cp(pl(x)), cp(pl(y)), cp(pl(ix))), append(append(sx, sy...), si...)...)
	f.block(call(fnOperand(insert, ty.TypeArg(vt), ty.TypeArg(u32)), pl(0), 2, cp(pl(sh)), cint(3, u32), cint(99, u32)))
	f.block(ret())
	f.done()
	if got := lanesU32(e.memOf(e.eval(k)), 4); !eqU32(got, 8, 1, 6, 99) {
		t.Errorf("shuffle+insert = %v", got)
	}
	k, f = e.newConst(u32)
	x, sx = f.buildVec(a, u32, 4, u32s(1, 2, 3, 4)...)
	f.block(call(fnOperand(extract, ty.TypeArg(vt), ty.TypeArg(u32)), pl(0), 1, cp(pl(x)), cint(2, u32)), sx...)
	f.block(ret())
	f.done()
	if got := intOf(t, e.eval(k)); got.Lo != 3 {
		t.Errorf("extract = %d", got.Lo)
	}
	k, f = e.newConst(u32)
	x, sx = f.buildVec(a, u32, 4, u32s(1, 2, 3, 4)...)
	f.block(call(fnOperand(extract, ty.TypeArg(vt), ty.TypeArg(u32)), pl(0), 1, cp(pl(x)), cint(4, u32)), sx...)
	f.block(ret())
	f.done()
	if err := e.evalErr(k); err == nil || !strings.Contains(err.Msg, "out-of-bounds") {
		t.Errorf("extract out of bounds: %v", err)
	}
	// reduce_add_ordered([1,2,3,4], 10) = 20; reduce_max = 4
	k, f = e.newConst(u32)
	x, sx = f.buildVec(a, u32, 4, u32s(1, 2, 3, 4)...)
	f.block(call(fnOperand(reduceAdd, ty.TypeArg(vt), ty.TypeArg(u32)), pl(0), 1, cp(pl(x)), cint(10, u32)), sx...)
	f.block(ret())
	f.done()
	if got := intOf(t, e.eval(k)); got.Lo != 20 {
		t.Errorf("reduce_add_ordered = %d", got.Lo)
	}
	k, f = e.newConst(u32)
	x, sx = f.buildVec(a, u32, 4, u32s(1, 9, 3, 4)...)
	f.block(call(fnOperand(reduceMax, ty.TypeArg(vt), ty.TypeArg(u32)), pl(0), 1, cp(pl(x))), sx...)
	f.block(ret())
	f.done()
	if got := intOf(t, e.eval(k)); got.Lo != 9 {
		t.Errorf("reduce_max = %d", got.Lo)
	}
	// shl overflow reports the lane.
	k, f = e.newConst(vt)
	x, sx = f.buildVec(a, u32, 4, u32s(1, 1, 1, 1)...)
	y, sy = f.buildVec(a, u32, 4, u32s(1, 2, 40, 3)...)
	f.block(call(fnOperand(shl, ty.TypeArg(vt)), pl(0), 1, cp(pl(x)), cp(pl(y))), append(sx, sy...)...)
	f.block(ret())
	f.done()
	if err := e.evalErr(k); err == nil || err.Msg != "overflowing shift by 40 in `simd_shl` in lane 2" {
		t.Errorf("simd_shl overflow: %v", err)
	}
	// simd_cast f32 -> u32: 2.9 -> 2; -1.0 is UB.
	fa := ft.AdtDef()
	f32 := func(v float32) mir.Operand { return cbits(base.U128From64(uint64(math.Float32bits(v))), ty.Types.F32) }
	k, f = e.newConst(vt)
	x, sx = f.buildVec(fa, ty.Types.F32, 4, f32(2.9), f32(0), f32(7.5), f32(4e9))
	f.block(call(fnOperand(castI, ty.TypeArg(ft), ty.TypeArg(vt)), pl(0), 1, cp(pl(x))), sx...)
	f.block(ret())
	f.done()
	if got := lanesU32(e.memOf(e.eval(k)), 4); !eqU32(got, 2, 0, 7, 4000000000) {
		t.Errorf("simd_cast = %v", got)
	}
	k, f = e.newConst(vt)
	x, sx = f.buildVec(fa, ty.Types.F32, 4, f32(1), f32(-1), f32(0), f32(0))
	f.block(call(fnOperand(castI, ty.TypeArg(ft), ty.TypeArg(vt)), pl(0), 1, cp(pl(x))), sx...)
	f.block(ret())
	f.done()
	if err := e.evalErr(k); err == nil || !strings.Contains(err.Msg, "cannot be represented") {
		t.Errorf("simd_cast(-1.0 as u32): %v", err)
	}
}
