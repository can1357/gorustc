package codegen

import (
	"fmt"
	"go/format"
	"math"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/ty"
)

// SIMD intrinsic tests. Every case is a call of one simd_* intrinsic on
// constant inputs whose result lanes are printed as 16 hex digits. The
// same cases are rendered as a Rust program for real rustc (native
// vector code); its output is the golden table simdGolden in
// simd_golden_test.go. Regenerate it with
//
//	GORUSTC_SIMD_ORACLE=$TC/bin/rustc go test -run TestSimdOracleGen cmd/compile/internal/rust/codegen

// sty is a type of a case: a lane type e with n lanes (a repr(simd)
// vector), a scalar (n == 0), an array [e; n] (arr), or unit (e == "").
type sty struct {
	e   string
	n   int
	arr bool
}

func vt(e string, n int) sty { return sty{e: e, n: n} }
func st(e string) sty        { return sty{e: e} }

// sarg kinds.
const (
	argVec    = iota // a vector of constant lanes
	argScalar        // a scalar constant
	argIdx           // a constant u32 index vector (simd_shuffle)
	argDyn           // a u32 index passed through a local (not a constant)
	argMem           // a pointer to an array local holding lanes (printed after the call)
	argPtrs          // a vector of pointers to elements of the array of the preceding argMem... (see mem)
)

// sarg is an argument of a case. Lanes are bit patterns. For argPtrs,
// lanes are element indices into the case's memory array.
type sarg struct {
	kind  int
	t     sty
	lanes []uint64
}

// scase is one intrinsic call.
type scase struct {
	name string
	intr string
	args []sarg
	out  sty
	// mem is the memory array (element type and lanes) argMem/argPtrs
	// point into; it is printed after the call.
	mem   *sarg
	align string // simd_masked_* alignment (Rust only)
}

// laneBits returns the width of lane type e.
func laneBits(e string) int {
	switch e {
	case "u8", "i8", "bool":
		return 8
	case "u16", "i16":
		return 16
	case "u32", "i32", "f32":
		return 32
	case "u128", "i128":
		return 128
	}
	return 64
}

func laneSigned(e string) bool { return e[0] == 'i' }
func laneFloat(e string) bool  { return e[0] == 'f' }

// simdTys maps lane names to types.
func simdLaneTy(e string) *ty.Ty {
	t := ty.Types
	return map[string]*ty.Ty{"u8": t.U8, "i8": t.I8, "u16": t.U16, "i16": t.I16, "u32": t.U32, "i32": t.I32,
		"u64": t.U64, "i64": t.I64, "u128": t.U128, "i128": t.I128, "usize": t.Usize, "isize": t.Isize, "f32": t.F32, "f64": t.F64, "bool": t.Bool}[e]
}

// ---------------------------------------------------------------------------
// Case generation

// sgen produces deterministic pseudo-random lanes mixed with edge values.
type sgen struct{ r *rand.Rand }

// lanes returns n lanes of type e; 128-bit lanes take two words (lo, hi)
// each.
func (g *sgen) lanes(e string, n int, f func(uint64) bool) []uint64 {
	bits := laneBits(e)
	if bits == 128 {
		edges := []uint64{0, 1, ^uint64(0), 1 << 63, ^uint64(0) >> 1}
		out := make([]uint64, 2*n)
		for i := range out {
			if g.r.IntN(3) == 0 {
				out[i] = edges[g.r.IntN(len(edges))]
			} else {
				out[i] = g.r.Uint64()
			}
		}
		return out
	}
	mask := ^uint64(0)
	if bits < 64 {
		mask = 1<<bits - 1
	}
	var edges []uint64
	switch {
	case e == "f32":
		for _, x := range []float32{0, float32(math.Copysign(0, -1)), 1.5, -2.5, 0.5, 3.5, -0.75, float32(math.Inf(1)), float32(math.Inf(-1)), 1e30, -1e30, 2147483520, 65535.5, 255.75, -1, 1e-40} {
			edges = append(edges, uint64(math.Float32bits(x)))
		}
		edges = append(edges, 0x7fc00000, 0xffc00001)
	case e == "f64":
		for _, x := range []float64{0, math.Copysign(0, -1), 2.5, -3.5, 0.5, 1e300, -1e300, math.Inf(1), 4294967296.5, -2147483648.75, 1e-310, 12345.678} {
			edges = append(edges, math.Float64bits(x))
		}
		edges = append(edges, 0x7ff8000000000000, 0xfff8000000000123)
	default:
		edges = []uint64{0, 1, mask, mask >> 1, (mask >> 1) + 1, 2}
	}
	out := make([]uint64, n)
	for i := range out {
		for {
			var x uint64
			switch {
			case g.r.IntN(3) == 0:
				x = edges[g.r.IntN(len(edges))]
			case e == "f32":
				x = uint64(math.Float32bits(float32(g.r.NormFloat64() * 1000)))
			case e == "f64":
				x = math.Float64bits(g.r.NormFloat64() * 1e6)
			default:
				x = g.r.Uint64() & mask
			}
			if f == nil || f(x) {
				out[i] = x
				break
			}
		}
	}
	return out
}

func (g *sgen) vec(e string, n int, f func(uint64) bool) sarg {
	return sarg{kind: argVec, t: vt(e, n), lanes: g.lanes(e, n, f)}
}

// mask returns a mask vector (lanes 0 or !0).
func (g *sgen) mask(e string, n int) sarg {
	w := laneWords(e)
	l := make([]uint64, w*n)
	m := ^uint64(0) >> (64 - min(64, laneBits(e)))
	for i := range n {
		if g.r.IntN(2) == 0 {
			for k := range w {
				l[w*i+k] = m
			}
		}
	}
	return sarg{kind: argVec, t: vt(e, n), lanes: l}
}

func scalarArg(e string, x uint64) sarg { return sarg{kind: argScalar, t: st(e), lanes: []uint64{x}} }

func f32b(x float32) uint64 { return uint64(math.Float32bits(x)) }

// simdCases returns all cases.
func simdCases() []scase {
	g := &sgen{rand.New(rand.NewPCG(1, 2))}
	var cs []scase
	add := func(name, intr string, out sty, args ...sarg) {
		cs = append(cs, scase{name: name, intr: intr, args: args, out: out})
	}
	nonzero := func(x uint64) bool { return x != 0 }
	small := func(w uint64) func(uint64) bool { return func(x uint64) bool { return x < w } }
	notNaN32 := func(x uint64) bool { return !math.IsNaN(float64(math.Float32frombits(uint32(x)))) }
	notMinNeg := func(bits int) func(uint64) bool {
		return func(x uint64) bool { return x != 0 && x != 1<<(bits-1) && x != 1<<bits-1 }
	}
	// Arithmetic.
	for _, v := range []sty{vt("u8", 16), vt("i32", 3), vt("i16", 8), vt("f32", 4), vt("f64", 2), vt("u8", 64), vt("i64", 2)} {
		for _, op := range []string{"add", "sub", "mul"} {
			add(fmt.Sprintf("%s_%sx%d", op, v.e, v.n), "simd_"+op, v, g.vec(v.e, v.n, nil), g.vec(v.e, v.n, nil))
		}
	}
	for _, v := range []sty{vt("i32", 4), vt("u16", 8), vt("u8", 64), vt("f32", 4), vt("f64", 2)} {
		f := notMinNeg(laneBits(v.e))
		if laneFloat(v.e) {
			f = nil
		}
		for _, op := range []string{"div", "rem"} {
			add(fmt.Sprintf("%s_%sx%d", op, v.e, v.n), "simd_"+op, v, g.vec(v.e, v.n, nil), g.vec(v.e, v.n, f))
		}
	}
	_ = nonzero
	for _, v := range []sty{vt("i64", 2), vt("i8", 16), vt("u32", 8), vt("u8", 64), vt("i16", 3)} {
		w := uint64(laneBits(v.e))
		for _, op := range []string{"shl", "shr"} {
			add(fmt.Sprintf("%s_%sx%d", op, v.e, v.n), "simd_"+op, v, g.vec(v.e, v.n, nil), g.vec(v.e, v.n, small(w)))
		}
		add(fmt.Sprintf("funnel_shl_%sx%d", v.e, v.n), "simd_funnel_shl", v, g.vec(v.e, v.n, nil), g.vec(v.e, v.n, nil), g.vec(v.e, v.n, small(w)))
		add(fmt.Sprintf("funnel_shr_%sx%d", v.e, v.n), "simd_funnel_shr", v, g.vec(v.e, v.n, nil), g.vec(v.e, v.n, nil), g.vec(v.e, v.n, small(w)))
	}
	for _, v := range []sty{vt("u32", 4), vt("i8", 32)} {
		for _, op := range []string{"and", "or", "xor"} {
			add(fmt.Sprintf("%s_%sx%d", op, v.e, v.n), "simd_"+op, v, g.vec(v.e, v.n, nil), g.vec(v.e, v.n, nil))
		}
	}
	for _, v := range []sty{vt("i32", 4), vt("f64", 2), vt("i8", 64)} {
		add(fmt.Sprintf("neg_%sx%d", v.e, v.n), "simd_neg", v, g.vec(v.e, v.n, nil))
	}
	for _, v := range []sty{vt("i8", 16), vt("u16", 8), vt("u8", 64), vt("i32", 4)} {
		add(fmt.Sprintf("saturating_add_%sx%d", v.e, v.n), "simd_saturating_add", v, g.vec(v.e, v.n, nil), g.vec(v.e, v.n, nil))
		add(fmt.Sprintf("saturating_sub_%sx%d", v.e, v.n), "simd_saturating_sub", v, g.vec(v.e, v.n, nil), g.vec(v.e, v.n, nil))
	}
	for _, v := range []sty{vt("u64", 2), vt("u8", 16)} {
		add(fmt.Sprintf("carryless_mul_%sx%d", v.e, v.n), "simd_carryless_mul", v, g.vec(v.e, v.n, nil), g.vec(v.e, v.n, nil))
	}
	// Comparisons.
	type cmpCase struct{ in, out sty }
	for _, c := range []cmpCase{{vt("u8", 16), vt("i8", 16)}, {vt("i32", 4), vt("i32", 4)}, {vt("f32", 4), vt("i32", 4)},
		{vt("f64", 2), vt("i64", 2)}, {vt("u16", 32), vt("i16", 32)}, {vt("i64", 3), vt("i64", 3)}} {
		for _, op := range []string{"eq", "ne", "lt", "le", "gt", "ge"} {
			a := g.vec(c.in.e, c.in.n, nil)
			b := g.vec(c.in.e, c.in.n, nil)
			for i := range b.lanes {
				if i%3 == 0 {
					b.lanes[i] = a.lanes[i]
				}
			}
			add(fmt.Sprintf("%s_%sx%d", op, c.in.e, c.in.n), "simd_"+op, c.out, a, b)
		}
	}
	// Select, bitmask.
	add("select_u8x16", "simd_select", vt("u8", 16), g.mask("i8", 16), g.vec("u8", 16, nil), g.vec("u8", 16, nil))
	add("select_f32x4", "simd_select", vt("f32", 4), g.mask("i32", 4), g.vec("f32", 4, nil), g.vec("f32", 4, nil))
	add("select_i16x64", "simd_select", vt("i16", 64), g.mask("i8", 64), g.vec("i16", 64, nil), g.vec("i16", 64, nil))
	add("select_bitmask_i32x4", "simd_select_bitmask", vt("i32", 4), scalarArg("u8", 0xa6), g.vec("i32", 4, nil), g.vec("i32", 4, nil))
	add("select_bitmask_u8x16", "simd_select_bitmask", vt("u8", 16), scalarArg("u16", 0x9c35), g.vec("u8", 16, nil), g.vec("u8", 16, nil))
	add("select_bitmask_u8x64", "simd_select_bitmask", vt("u8", 64), sarg{kind: argVec, t: sty{e: "u8", n: 8, arr: true}, lanes: g.lanes("u8", 8, nil)}, g.vec("u8", 64, nil), g.vec("u8", 64, nil))
	add("select_bitmask_f64x3", "simd_select_bitmask", vt("f64", 3), scalarArg("u8", 0xfa), g.vec("f64", 3, nil), g.vec("f64", 3, nil))
	add("bitmask_i8x16", "simd_bitmask", st("u16"), g.mask("i8", 16))
	add("bitmask_i32x4", "simd_bitmask", st("u8"), g.mask("i32", 4))
	add("bitmask_i8x64", "simd_bitmask", st("u64"), g.mask("i8", 64))
	add("bitmask_i16x8_arr", "simd_bitmask", sty{e: "u8", n: 1, arr: true}, g.mask("i16", 8))
	add("bitmask_i8x3", "simd_bitmask", st("u8"), g.mask("i8", 3))
	add("bitmask_i8x24_arr", "simd_bitmask", sty{e: "u8", n: 3, arr: true}, g.mask("i8", 24))
	// Shuffles, insert/extract, splat.
	idx := func(n int, max int) sarg {
		l := make([]uint64, n)
		for i := range l {
			l[i] = uint64(g.r.IntN(max))
		}
		return sarg{kind: argIdx, t: vt("u32", n), lanes: l}
	}
	add("shuffle_u8x16", "simd_shuffle", vt("u8", 16), g.vec("u8", 16, nil), g.vec("u8", 16, nil), idx(16, 32))
	add("shuffle_f32x4_2", "simd_shuffle", vt("f32", 2), g.vec("f32", 4, nil), g.vec("f32", 4, nil), idx(2, 8))
	add("shuffle_i16x8_16", "simd_shuffle", vt("i16", 16), g.vec("i16", 8, nil), g.vec("i16", 8, nil), idx(16, 16))
	add("insert_u16x8", "simd_insert", vt("u16", 8), g.vec("u16", 8, nil), scalarArg("u32", 3), scalarArg("u16", 0xbeef))
	add("insert_f64x2", "simd_insert", vt("f64", 2), g.vec("f64", 2, nil), scalarArg("u32", 1), scalarArg("f64", math.Float64bits(-7.25)))
	add("insert_dyn_u8x64", "simd_insert_dyn", vt("u8", 64), g.vec("u8", 64, nil), sarg{kind: argDyn, t: st("u32"), lanes: []uint64{37}}, scalarArg("u8", 0x5a))
	add("extract_f64x2", "simd_extract", st("f64"), g.vec("f64", 2, nil), scalarArg("u32", 1))
	add("extract_i8x16", "simd_extract", st("i8"), g.vec("i8", 16, nil), scalarArg("u32", 13))
	add("extract_dyn_u8x64", "simd_extract_dyn", st("u8"), g.vec("u8", 64, nil), sarg{kind: argDyn, t: st("u32"), lanes: []uint64{41}})
	add("extract_dyn_i32x4", "simd_extract_dyn", st("i32"), g.vec("i32", 4, nil), sarg{kind: argDyn, t: st("u32"), lanes: []uint64{2}})
	add("splat_u8x64", "simd_splat", vt("u8", 64), scalarArg("u8", 0xa5))
	add("splat_f32x3", "simd_splat", vt("f32", 3), scalarArg("f32", f32b(-1.5)))
	add("splat_i64x2", "simd_splat", vt("i64", 2), scalarArg("i64", 0x8000000000000001))
	// Casts.
	inRange32 := func(x uint64) bool {
		f := math.Float32frombits(uint32(x))
		return f > -2e9 && f < 2e9
	}
	add("cast_i32x4_f32x4", "simd_cast", vt("f32", 4), g.vec("i32", 4, nil))
	add("cast_f32x4_i32x4", "simd_cast", vt("i32", 4), g.vec("f32", 4, inRange32))
	add("cast_u8x16_i16x16", "simd_cast", vt("i16", 16), g.vec("u8", 16, nil))
	add("cast_i8x16_u32x16", "simd_cast", vt("u32", 16), g.vec("i8", 16, nil))
	add("cast_i64x2_i8x2", "simd_cast", vt("i8", 2), g.vec("i64", 2, nil))
	add("cast_f64x2_f32x2", "simd_cast", vt("f32", 2), g.vec("f64", 2, nil))
	add("cast_f32x4_f64x4", "simd_cast", vt("f64", 4), g.vec("f32", 4, nil))
	add("cast_u64x4_f32x4", "simd_cast", vt("f32", 4), g.vec("u64", 4, nil))
	add("cast_u64x2_f64x2", "simd_cast", vt("f64", 2), g.vec("u64", 2, nil))
	add("as_f32x16_u8x16", "simd_as", vt("u8", 16), g.vec("f32", 16, nil))
	add("as_f64x4_i32x4", "simd_as", vt("i32", 4), g.vec("f64", 4, nil))
	add("as_f32x32_i64x32", "simd_as", vt("i64", 32), g.vec("f32", 32, nil))
	add("as_f64x4_u64x4", "simd_as", vt("u64", 4), g.vec("f64", 4, nil))
	// Reductions.
	add("reduce_add_ordered_f32x4", "simd_reduce_add_ordered", st("f32"), g.vec("f32", 4, notNaN32), scalarArg("f32", f32b(0.25)))
	add("reduce_mul_ordered_f64x2", "simd_reduce_mul_ordered", st("f64"), g.vec("f64", 2, nil), scalarArg("f64", math.Float64bits(-1.5)))
	add("reduce_add_ordered_u8x64", "simd_reduce_add_ordered", st("u8"), g.vec("u8", 64, nil), scalarArg("u8", 7))
	add("reduce_add_unordered_u8x16", "simd_reduce_add_unordered", st("u8"), g.vec("u8", 16, nil))
	add("reduce_mul_unordered_i32x4", "simd_reduce_mul_unordered", st("i32"), g.vec("i32", 4, nil))
	add("reduce_add_unordered_i16x32", "simd_reduce_add_unordered", st("i16"), g.vec("i16", 32, nil))
	for _, v := range []sty{vt("u16", 8), vt("i64", 2), vt("i8", 64), vt("u32", 3)} {
		for _, op := range []string{"and", "or", "xor", "min", "max"} {
			add(fmt.Sprintf("reduce_%s_%s%d", op, v.e, v.n), "simd_reduce_"+op, st(v.e), g.vec(v.e, v.n, nil))
		}
	}
	for _, m := range []sarg{g.mask("i8", 16), g.mask("i32", 4), g.mask("i8", 64), {kind: argVec, t: vt("i32", 4), lanes: []uint64{0xffffffff, 0xffffffff, 0xffffffff, 0xffffffff}}, {kind: argVec, t: vt("i16", 8), lanes: make([]uint64, 8)}} {
		add(fmt.Sprintf("reduce_all_%s%d_%d", m.t.e, m.t.n, len(cs)), "simd_reduce_all", st("bool"), m)
		add(fmt.Sprintf("reduce_any_%s%d_%d", m.t.e, m.t.n, len(cs)), "simd_reduce_any", st("bool"), m)
	}
	// Bit manipulation.
	for _, v := range []sty{vt("u32", 4), vt("u16", 8), vt("u8", 16), vt("i64", 2), vt("u8", 64)} {
		for _, op := range []string{"bswap", "bitreverse", "ctlz", "cttz", "ctpop"} {
			add(fmt.Sprintf("%s_%sx%d", op, v.e, v.n), "simd_"+op, v, g.vec(v.e, v.n, nil))
		}
	}
	// Float math.
	for _, v := range []sty{vt("f32", 4), vt("f64", 2), vt("f32", 32)} {
		for _, op := range []string{"fabs", "fsqrt", "ceil", "floor", "trunc", "round", "round_ties_even", "fsin", "fcos", "fexp", "fexp2", "flog", "flog10", "flog2"} {
			add(fmt.Sprintf("%s_%sx%d", op, v.e, v.n), "simd_"+op, v, g.vec(v.e, v.n, nil))
		}
		add(fmt.Sprintf("fma_%sx%d", v.e, v.n), "simd_fma", v, g.vec(v.e, v.n, nil), g.vec(v.e, v.n, nil), g.vec(v.e, v.n, nil))
		add(fmt.Sprintf("relaxed_fma_%sx%d", v.e, v.n), "simd_relaxed_fma", v, g.vec(v.e, v.n, nil), g.vec(v.e, v.n, nil), g.vec(v.e, v.n, nil))
		a, b := g.vec(v.e, v.n, nil), g.vec(v.e, v.n, nil)
		for i := range a.lanes {
			// Avoid unspecified cases: two NaNs, and zeros of both signs.
			fa, fb := laneF(v.e, a.lanes[i]), laneF(v.e, b.lanes[i])
			if (math.IsNaN(fa) && math.IsNaN(fb)) || (fa == 0 && fb == 0) {
				b.lanes[i] = a.lanes[i] ^ 1
				if math.IsNaN(fa) || fa == 0 {
					b.lanes[i] = laneBitsOf(v.e, 2.5)
				}
			}
		}
		add(fmt.Sprintf("minimum_number_nsz_%sx%d", v.e, v.n), "simd_minimum_number_nsz", v, a, b)
		add(fmt.Sprintf("maximum_number_nsz_%sx%d", v.e, v.n), "simd_maximum_number_nsz", v, a, b)
	}
	// 128-bit lanes.
	for _, v := range []sty{vt("u128", 2), vt("i128", 3)} {
		for _, op := range []string{"add", "sub", "mul", "and", "xor", "shr"} {
			b := g.vec(v.e, v.n, nil)
			if op == "shr" {
				for i := range v.n {
					b.lanes[2*i], b.lanes[2*i+1] = b.lanes[2*i]&127, 0
				}
			}
			add(fmt.Sprintf("w%s_%sx%d", op, v.e, v.n), "simd_"+op, v, g.vec(v.e, v.n, nil), b)
		}
		if laneSigned(v.e) {
			add(fmt.Sprintf("wneg_%sx%d", v.e, v.n), "simd_neg", v, g.vec(v.e, v.n, nil))
		}
		add(fmt.Sprintf("wlt_%sx%d", v.e, v.n), "simd_lt", vt("i128", v.n), g.vec(v.e, v.n, nil), g.vec(v.e, v.n, nil))
		add(fmt.Sprintf("wselect_%sx%d", v.e, v.n), "simd_select", v, g.mask("i128", v.n), g.vec(v.e, v.n, nil), g.vec(v.e, v.n, nil))
		add(fmt.Sprintf("wsplat_%sx%d", v.e, v.n), "simd_splat", v, sarg{kind: argScalar, t: st(v.e), lanes: g.lanes(v.e, 1, nil)})
		add(fmt.Sprintf("wextract_%sx%d", v.e, v.n), "simd_extract", st(v.e), g.vec(v.e, v.n, nil), scalarArg("u32", 1))
		add(fmt.Sprintf("winsert_%sx%d", v.e, v.n), "simd_insert", v, g.vec(v.e, v.n, nil), scalarArg("u32", 0), sarg{kind: argScalar, t: st(v.e), lanes: g.lanes(v.e, 1, nil)})
		add(fmt.Sprintf("wreduce_add_%sx%d", v.e, v.n), "simd_reduce_add_unordered", st(v.e), g.vec(v.e, v.n, nil))
		add(fmt.Sprintf("wreduce_min_%sx%d", v.e, v.n), "simd_reduce_min", st(v.e), g.vec(v.e, v.n, nil))
		add(fmt.Sprintf("wreduce_max_%sx%d", v.e, v.n), "simd_reduce_max", st(v.e), g.vec(v.e, v.n, nil))
		add(fmt.Sprintf("wcast_%sx%d_u8", v.e, v.n), "simd_cast", vt("u8", v.n), g.vec(v.e, v.n, nil))
		add(fmt.Sprintf("wcast_i16x%d_%s", v.n, v.e), "simd_cast", v, g.vec("i16", v.n, nil))
		add(fmt.Sprintf("was_f64x%d_%s", v.n, v.e), "simd_as", v, g.vec("f64", v.n, nil))
		add(fmt.Sprintf("wcast_%sx%d_f32", v.e, v.n), "simd_cast", vt("f32", v.n), g.vec(v.e, v.n, nil))
	}
	add("wshuffle_u128x2_3", "simd_shuffle", vt("u128", 3), g.vec("u128", 2, nil), g.vec("u128", 2, nil), idx(3, 4))
	add("wbitmask_i128x4", "simd_bitmask", st("u8"), g.mask("i128", 4))
	add("wreduce_any_i128x2", "simd_reduce_any", st("bool"), g.mask("i128", 2))
	add("wselect_bitmask_u128x4", "simd_select_bitmask", vt("u128", 4), scalarArg("u8", 0x5), g.vec("u128", 4, nil), g.vec("u128", 4, nil))
	// Memory.
	memArr := func(e string, n int) *sarg {
		m := g.vec(e, n, nil)
		m.t.arr = true
		return &m
	}
	ptrs := func(n, m int) sarg {
		l := make([]uint64, n)
		for i := range l {
			l[i] = uint64(g.r.IntN(m))
		}
		return sarg{kind: argPtrs, lanes: l}
	}
	cs = append(cs,
		scase{name: "masked_load_f32x4", intr: "simd_masked_load", out: vt("f32", 4), mem: memArr("f32", 4), align: "Element",
			args: []sarg{g.mask("i32", 4), {kind: argMem}, g.vec("f32", 4, nil)}},
		scase{name: "masked_load_u8x64", intr: "simd_masked_load", out: vt("u8", 64), mem: memArr("u8", 64), align: "Unaligned",
			args: []sarg{g.mask("i8", 64), {kind: argMem}, g.vec("u8", 64, nil)}},
		scase{name: "masked_store_u16x8", intr: "simd_masked_store", out: sty{}, mem: memArr("u16", 8), align: "Element",
			args: []sarg{g.mask("i16", 8), {kind: argMem}, g.vec("u16", 8, nil)}},
		scase{name: "masked_store_i64x2", intr: "simd_masked_store", out: sty{}, mem: memArr("i64", 2), align: "Vector",
			args: []sarg{g.mask("i64", 2), {kind: argMem}, g.vec("i64", 2, nil)}},
		scase{name: "gather_i32x4", intr: "simd_gather", out: vt("i32", 4), mem: memArr("i32", 9),
			args: []sarg{g.vec("i32", 4, nil), ptrs(4, 9), g.mask("i64", 4)}},
		scase{name: "gather_f64x32", intr: "simd_gather", out: vt("f64", 32), mem: memArr("f64", 5),
			args: []sarg{g.vec("f64", 32, nil), ptrs(32, 5), g.mask("i8", 32)}},
		scase{name: "scatter_u8x16", intr: "simd_scatter", out: sty{}, mem: memArr("u8", 7),
			args: []sarg{g.vec("u8", 16, nil), ptrs(16, 7), g.mask("i8", 16)}},
		scase{name: "scatter_i16x4", intr: "simd_scatter", out: sty{}, mem: memArr("i16", 3),
			args: []sarg{g.vec("i16", 4, nil), ptrs(4, 3), g.mask("i16", 4)}},
	)
	return cs
}

// laneF returns a float lane as float64.
func laneF(e string, x uint64) float64 {
	if e == "f32" {
		return float64(math.Float32frombits(uint32(x)))
	}
	return math.Float64frombits(x)
}

func laneBitsOf(e string, f float64) uint64 {
	if e == "f32" {
		return uint64(math.Float32bits(float32(f)))
	}
	return math.Float64bits(f)
}

// ---------------------------------------------------------------------------
// MIR side

// simdProg extends intrProg with vector types and printing.
type simdProg struct {
	*intrProg
	vecs map[sty]*ty.Ty
}

// tyOf returns the type of s.
func (p *simdProg) tyOf(s sty) *ty.Ty {
	if s.e == "" {
		return ty.Types.Unit
	}
	e := simdLaneTy(s.e)
	switch {
	case s.n == 0:
		return e
	case s.arr:
		return ty.NewArrayUsize(e, uint64(s.n))
	}
	if t, ok := p.vecs[s]; ok {
		return t
	}
	t := p.w.structTy(fmt.Sprintf("V_%s_%d", s.e, s.n), ty.ReprOptions{Flags: ty.ReprSimd}, ty.NewArrayUsize(e, uint64(s.n)))
	p.vecs[s] = t
	return t
}

// ptrVecTy returns the vector of n pointers to e.
func (p *simdProg) ptrVecTy(e string, n int, mut bool) *ty.Ty {
	pt := ty.NewImmPtr(simdLaneTy(e))
	if mut {
		pt = ty.NewMutPtr(simdLaneTy(e))
	}
	key := sty{e: "*" + e + fmt.Sprint(mut), n: n}
	if t, ok := p.vecs[key]; ok {
		return t
	}
	t := p.w.structTy(fmt.Sprintf("P_%s_%d_%v", e, n, mut), ty.ReprOptions{Flags: ty.ReprSimd}, ty.NewArrayUsize(pt, uint64(n)))
	p.vecs[key] = t
	return t
}

// laneWords is the number of uint64 words of a lane of type e.
func laneWords(e string) int {
	if laneBits(e) == 128 {
		return 2
	}
	return 1
}

// laneConst returns the constant lane of type e at word i of words.
func laneConstAt(e string, words []uint64, i int) mir.Operand {
	v := base.U128From64(words[i])
	if laneWords(e) == 2 {
		v = base.Uint128{Lo: words[2*i], Hi: words[2*i+1]}
	}
	return mir.ConstFromScalar(simdLaneTy(e), mir.ScalarFromUint(v, uint8(laneBits(e)/8)), base.Span{})
}

// laneConst returns the constant lane x of type e (up to 64 bits).
func laneConst(e string, x uint64) mir.Operand { return laneConstAt(e, []uint64{x}, 0) }

// array builds an array local of constant lanes.
func (p *simdProg) array(e string, lanes []uint64) mir.Local {
	n := len(lanes) / laneWords(e)
	ops := make([]mir.Operand, n)
	for i := range ops {
		ops[i] = laneConstAt(e, lanes, i)
	}
	return p.assign(ty.NewArrayUsize(simdLaneTy(e), uint64(n)), aggArr(simdLaneTy(e), ops...))
}

// vector builds a vector local from an array local.
func (p *simdProg) vector(t *ty.Ty, arr mir.Local) mir.Local {
	return p.assign(t, aggAdt(t, 0, mv(arr)))
}

// printLane prints one lane operand of type e as 16 hex digits.
func (p *simdProg) printLane(op mir.Operand, e string) {
	switch e {
	case "f32":
		op = p.cast(op, mir.CastTransmute, ty.Types.U32)
	case "f64":
		op = p.cast(op, mir.CastTransmute, ty.Types.U64)
	case "bool":
		op = p.cast(op, mir.CastIntToInt, ty.Types.U8)
	case "u128", "i128":
		u := p.cast(op, mir.CastIntToInt, ty.Types.U128)
		hi := p.assign(ty.Types.U128, binop(mir.BinShr, u, ci(ty.Types.U32, 64)))
		p.print("%016llx%016llx ", p.u64(cp(hi)), p.u64(u))
		return
	}
	p.print("%016llx ", p.u64(op))
}

// printPlace prints the lanes of an array or vector local.
func (p *simdProg) printValue(l mir.Local, s sty) {
	switch {
	case s.e == "":
	case s.n == 0:
		p.printLane(cp(l), s.e)
	case s.arr:
		for i := range s.n {
			p.printLane(cp(l, mir.ConstantIndexElem(uint64(i), uint64(s.n), false)), s.e)
		}
	default:
		at := ty.NewArrayUsize(simdLaneTy(s.e), uint64(s.n))
		for i := range s.n {
			p.printLane(cp(l, mir.FieldElem(0, at), mir.ConstantIndexElem(uint64(i), uint64(s.n), false)), s.e)
		}
	}
}

// addCase generates the call and printing of c.
func (p *simdProg) addCase(c scase) {
	var ops []mir.Operand
	var mem mir.Local
	mut := c.intr == "simd_masked_store" || c.intr == "simd_scatter"
	if c.mem != nil {
		mem = p.array(c.mem.t.e, c.mem.lanes)
	}
	for _, a := range c.args {
		switch a.kind {
		case argVec:
			arr := p.array(a.t.e, a.lanes)
			if a.t.arr {
				ops = append(ops, cp(arr))
			} else {
				ops = append(ops, cp(p.vector(p.tyOf(a.t), arr)))
			}
		case argScalar:
			ops = append(ops, laneConstAt(a.t.e, a.lanes, 0))
		case argDyn:
			ops = append(ops, cp(p.assign(ty.Types.U32, use_(laneConst("u32", a.lanes[0])))))
		case argIdx:
			b := make([]byte, 4*len(a.lanes))
			for i, x := range a.lanes {
				putU32(b[4*i:], uint32(x))
			}
			id := p.w.memAlloc(b, 16)
			ops = append(ops, mir.ConstantOf(&mir.ConstOperand{Const: mir.ValConst(mir.IndirectValue(id, 0), p.tyOf(a.t))}))
		case argMem:
			el := simdLaneTy(c.mem.t.e)
			pt := ty.NewImmPtr(el)
			m := ty.Immut
			if mut {
				pt, m = ty.NewMutPtr(el), ty.Mut
			}
			ops = append(ops, cp(p.assign(pt, aggRaw(pl(mem, mir.ConstantIndexElem(0, uint64(c.mem.t.n), false)), m))))
		case argPtrs:
			el := simdLaneTy(c.mem.t.e)
			pt := ty.NewImmPtr(el)
			m := ty.Immut
			if mut {
				pt, m = ty.NewMutPtr(el), ty.Mut
			}
			var ps []mir.Operand
			for _, k := range a.lanes {
				ps = append(ps, cp(p.assign(pt, aggRaw(pl(mem, mir.ConstantIndexElem(k, uint64(c.mem.t.n), false)), m))))
			}
			arr := p.assign(ty.NewArrayUsize(pt, uint64(len(ps))), aggArr(pt, ps...))
			ops = append(ops, cp(p.vector(p.ptrVecTy(c.mem.t.e, len(ps), mut), arr)))
		}
	}
	var gargs []*ty.Ty
	for _, o := range ops {
		gargs = append(gargs, p.opTy(o))
	}
	r := p.icall(c.intr, gargs, p.tyOf(c.out), ops...)
	p.print(c.name + ": ")
	p.printValue(r, c.out)
	if c.mem != nil {
		p.print("| ")
		p.printValue(mem, c.mem.t)
	}
	p.print("\n")
}

// runSimdCases compiles the cases whose name has one of the prefixes and
// compares the output with the golden table.
func runSimdCases(t *testing.T, prefixes ...string) {
	p := &simdProg{intrProg: intrNewProg(t), vecs: map[sty]*ty.Ty{}}
	var want strings.Builder
	n := 0
	for _, c := range simdCases() {
		ok := false
		for _, pre := range prefixes {
			if strings.HasPrefix(c.name, pre) {
				ok = true
			}
		}
		if !ok {
			continue
		}
		g, have := simdGolden[c.name]
		if !have {
			t.Fatalf("no golden output for %s (regenerate simd_golden_test.go)", c.name)
		}
		p.addCase(c)
		want.WriteString(g + "\n")
		n++
	}
	if n == 0 {
		t.Fatalf("no cases for %v", prefixes)
	}
	p.expect(want.String(), 0)
}

func TestSimdArith(t *testing.T) {
	runSimdCases(t, "add_", "sub_", "mul_", "div_", "rem_", "neg_", "and_", "or_", "xor_")
}
func TestSimdShift(t *testing.T)      { runSimdCases(t, "shl_", "shr_", "funnel_") }
func TestSimdSaturating(t *testing.T) { runSimdCases(t, "saturating_", "carryless_") }
func TestSimdCompare(t *testing.T)    { runSimdCases(t, "eq_", "ne_", "lt_", "le_", "gt_", "ge_") }
func TestSimdSelectBitmask(t *testing.T) {
	runSimdCases(t, "select_", "bitmask_")
}
func TestSimdLanes(t *testing.T)  { runSimdCases(t, "shuffle_", "insert_", "extract_", "splat_") }
func TestSimdCast(t *testing.T)   { runSimdCases(t, "cast_", "as_") }
func TestSimdReduce(t *testing.T) { runSimdCases(t, "reduce_") }
func TestSimdBits(t *testing.T)   { runSimdCases(t, "bswap_", "bitreverse_", "ctlz_", "cttz_", "ctpop_") }
func TestSimdFloat(t *testing.T) {
	runSimdCases(t, "fabs_", "fsqrt_", "ceil_", "floor_", "trunc_", "round", "fsin_", "fcos_", "fexp", "flog", "fma_", "relaxed_fma_", "minimum_", "maximum_")
}
func TestSimdMemory(t *testing.T) { runSimdCases(t, "masked_", "gather_", "scatter_") }
func TestSimdWide(t *testing.T)   { runSimdCases(t, "w") }

// ---------------------------------------------------------------------------
// Rust oracle

// rustTy renders s as a Rust type.
func rustTy(s sty) string {
	switch {
	case s.e == "":
		return "()"
	case s.n == 0:
		return s.e
	case s.arr:
		return fmt.Sprintf("[%s; %d]", s.e, s.n)
	}
	return fmt.Sprintf("V<%s, %d>", s.e, s.n)
}

// rustLaneAt renders lane i of words.
func rustLaneAt(e string, words []uint64, i int) string {
	if laneWords(e) == 2 {
		x := fmt.Sprintf("0x%016x%016xu128", words[2*i+1], words[2*i])
		if e == "i128" {
			x = "(" + x + " as i128)"
		}
		return x
	}
	return rustLane(e, words[i])
}

// rustLane renders a lane constant.
func rustLane(e string, x uint64) string {
	switch {
	case e == "f32":
		return fmt.Sprintf("f32::from_bits(%#x)", uint32(x))
	case e == "f64":
		return fmt.Sprintf("f64::from_bits(%#x)", x)
	case e == "bool":
		return fmt.Sprint(x != 0)
	case laneSigned(e):
		return fmt.Sprintf("(%#xu%d as %s)", x, laneBits(e), e)
	}
	return fmt.Sprintf("%#x%s", x, e)
}

func rustLanes(e string, xs []uint64) string {
	var parts []string
	for i := range len(xs) / laneWords(e) {
		parts = append(parts, rustLaneAt(e, xs, i))
	}
	return "[" + strings.Join(parts, ", ") + "]"
}

// rustPrint renders the printing of value v of type s.
func rustPrint(v string, s sty) string {
	lane := func(x string) string {
		switch {
		case s.e == "f32" || s.e == "f64":
			return fmt.Sprintf("pl(%s.to_bits() as u64);", x)
		case s.e == "bool":
			return fmt.Sprintf("pl(%s as u64);", x)
		case laneBits(s.e) == 128:
			return fmt.Sprintf("pw(%s as u128);", x)
		case laneSigned(s.e):
			return fmt.Sprintf("pl(%s as i64 as u64);", x)
		}
		return fmt.Sprintf("pl(%s as u64);", x)
	}
	switch {
	case s.e == "":
		return ""
	case s.n == 0:
		return lane(v)
	case s.arr:
		return fmt.Sprintf("for x in %s { %s }", v, lane("x"))
	}
	return fmt.Sprintf("for x in core::ptr::read(&%s as *const _ as *const [%s; %d]) { %s }", v, s.e, s.n, lane("x"))
}

// rustOracle renders the cases as a Rust program.
func rustOracle(cs []scase) string {
	var b strings.Builder
	b.WriteString(`#![feature(core_intrinsics, repr_simd, adt_const_params)]
#![allow(internal_features, non_camel_case_types, unused_unsafe)]
use core::intrinsics::simd::*;
use core::hint::black_box as bb;
#[repr(simd)]
#[derive(Copy, Clone)]
struct V<T, const N: usize>([T; N]);
fn pl(x: u64) { print!("{:016x} ", x); }
fn pw(x: u128) { print!("{:032x} ", x); }
`)
	for i, c := range cs {
		fmt.Fprintf(&b, "#[inline(never)]\nunsafe fn case%d() {\n", i)
		if c.mem != nil {
			fmt.Fprintf(&b, "    let mut mem: %s = bb(%s);\n", rustTy(c.mem.t), rustLanes(c.mem.t.e, c.mem.lanes))
		}
		mut := c.intr == "simd_masked_store" || c.intr == "simd_scatter"
		var args []string
		for j, a := range c.args {
			name := fmt.Sprintf("a%d", j)
			switch a.kind {
			case argVec:
				if a.t.arr {
					fmt.Fprintf(&b, "    let %s: %s = bb(%s);\n", name, rustTy(a.t), rustLanes(a.t.e, a.lanes))
				} else {
					fmt.Fprintf(&b, "    let %s: %s = bb(V(%s));\n", name, rustTy(a.t), rustLanes(a.t.e, a.lanes))
				}
			case argScalar:
				if c.intr == "simd_insert" && j == 1 || c.intr == "simd_extract" && j == 1 {
					args = append(args, fmt.Sprintf("%du32", a.lanes[0]))
					continue
				}
				fmt.Fprintf(&b, "    let %s: %s = bb(%s);\n", name, a.t.e, rustLaneAt(a.t.e, a.lanes, 0))
			case argDyn:
				fmt.Fprintf(&b, "    let %s: u32 = bb(%d);\n", name, a.lanes[0])
			case argIdx:
				fmt.Fprintf(&b, "    const I%d: V<u32, %d> = V(%s);\n", j, len(a.lanes), rustLanes("u32", a.lanes))
				args = append(args, fmt.Sprintf("I%d", j))
				continue
			case argMem:
				if mut {
					fmt.Fprintf(&b, "    let %s = mem.as_mut_ptr();\n", name)
				} else {
					fmt.Fprintf(&b, "    let %s = mem.as_ptr();\n", name)
				}
			case argPtrs:
				var ps []string
				for _, k := range a.lanes {
					if mut {
						ps = append(ps, fmt.Sprintf("mem.as_mut_ptr().add(%d)", k))
					} else {
						ps = append(ps, fmt.Sprintf("mem.as_ptr().add(%d)", k))
					}
				}
				fmt.Fprintf(&b, "    let %s = bb(V([%s]));\n", name, strings.Join(ps, ", "))
			}
			args = append(args, name)
		}
		call := c.intr
		if c.align != "" {
			call += fmt.Sprintf("::<_, _, _, { SimdAlign::%s }>", c.align)
		}
		fmt.Fprintf(&b, "    let r: %s = %s(%s);\n", rustTy(c.out), call, strings.Join(args, ", "))
		fmt.Fprintf(&b, "    print!(\"%s: \");\n", c.name)
		if c.out.e != "" {
			fmt.Fprintf(&b, "    %s\n", rustPrint("r", c.out))
		}
		if c.mem != nil {
			fmt.Fprintf(&b, "    print!(\"| \");\n    %s\n", rustPrint("mem", c.mem.t))
		}
		b.WriteString("    println!();\n}\n")
	}
	b.WriteString("fn main() { unsafe {\n")
	for i := range cs {
		fmt.Fprintf(&b, "    case%d();\n", i)
	}
	b.WriteString("} }\n")
	return b.String()
}

// TestSimdOracleGen regenerates simd_golden_test.go with real rustc
// (GORUSTC_SIMD_ORACLE=path to rustc).
func TestSimdOracleGen(t *testing.T) {
	rustc := os.Getenv("GORUSTC_SIMD_ORACLE")
	if rustc == "" {
		t.Skip("GORUSTC_SIMD_ORACLE not set")
	}
	cs := simdCases()
	dir := t.TempDir()
	src := filepath.Join(dir, "oracle.rs")
	if err := os.WriteFile(src, []byte(rustOracle(cs)), 0o644); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(dir, "oracle")
	if out, err := exec.Command(rustc, "-O", "--edition=2024", "-o", exe, src).CombinedOutput(); err != nil {
		t.Fatalf("rustc: %v\n%s", err, out)
	}
	out, err := exec.Command(exe).Output()
	if err != nil {
		t.Fatalf("oracle: %v", err)
	}
	lines := strings.Split(strings.TrimSuffix(string(out), "\n"), "\n")
	sort.Strings(lines)
	var b strings.Builder
	b.WriteString("// Code generated by TestSimdOracleGen from real rustc; DO NOT EDIT.\n\npackage codegen\n\n// simdGolden is the output of each SIMD case under real rustc.\nvar simdGolden = map[string]string{\n")
	for _, l := range lines {
		name, _, _ := strings.Cut(l, ":")
		fmt.Fprintf(&b, "\t%q: %q,\n", name, l)
	}
	b.WriteString("}\n")
	golden, err := format.Source([]byte(b.String()))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("simd_golden_test.go", golden, 0o644); err != nil {
		t.Fatal(err)
	}
}
