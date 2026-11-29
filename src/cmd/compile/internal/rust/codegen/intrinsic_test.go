package codegen

import (
	"fmt"
	"math"
	"math/big"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/mangle"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/mirutil"
	"cmd/compile/internal/rust/session"
	"cmd/compile/internal/rust/ty"
)

// intrProg builds `extern "C" fn main() -> i32` as a straight sequence of
// intrinsic calls and printf calls.
type intrProg struct {
	t      *testing.T
	w      *world
	b      *bodyB
	cur    mir.BasicBlock
	printf base.DefId
	main   base.DefId
	sink   mir.Local
	n      int
	ordTy  *ty.Ty
}

func intrNewProg(t *testing.T) *intrProg {
	w := newWorld(t)
	p := &intrProg{t: t, w: w, printf: w.printfDecl(), main: w.cMain()}
	p.b = w.body(ty.Types.I32)
	p.cur = p.b.bb()
	p.sink = p.b.tmp(ty.Types.I32)
	intrSizedLang(w)
	return p
}

// intrSizedLang answers is_sized_raw structurally (aggIsSized): layouts
// of pointers to unsized types ask whether the pointee is sized.
func intrSizedLang(w *world) {
	middle.IsSizedRawQuery.ProvideFor(w.tcx, func(tcx *middle.Ctxt, k middle.TyInput) bool {
		return aggIsSized(tcx, k.Ty)
	})
}

// intrinsic declares a (monomorphic) intrinsic named name with generic
// arguments gargs and returns its callee operand.
func (p *intrProg) intrinsic(name string, gargs ty.GenericArgs, out *ty.Ty, inputs ...*ty.Ty) mir.Operand {
	p.n++
	w := p.w
	d := w.newDef(fmt.Sprintf("intr_%s_%d", name, p.n), base.DefFn)
	fnTy := ty.NewFnDef(d, gargs)
	w.mu.Lock()
	w.sigs[d] = ty.NewFnSig(inputs, out, false, ty.Unsafe, ty.AbiRust)
	w.typeOf[d] = fnTy
	w.intrinsics[d] = &ty.IntrinsicDef{Name: name, MustBeOverridden: true}
	w.mu.Unlock()
	return mir.ZeroSizedConstant(fnTy, base.Span{})
}

// opTy returns the type of an operand of main.
func (p *intrProg) opTy(op mir.Operand) *ty.Ty { return mirutil.OperandTy(p.w.tcx, p.b.locals, &op) }

// call calls fn and returns the destination local.
func (p *intrProg) call(fn mir.Operand, out *ty.Ty, args ...mir.Operand) mir.Local {
	dest := p.b.tmp(out)
	next := p.b.bb()
	p.b.call(p.cur, fn, pl(dest), next, args...)
	p.cur = next
	return dest
}

// icall calls intrinsic name; the parameter types are the argument types.
func (p *intrProg) icall(name string, gargs []*ty.Ty, out *ty.Ty, args ...mir.Operand) mir.Local {
	return p.icallG(name, ty.NewArgsFromTys(gargs...), out, args...)
}

func (p *intrProg) icallG(name string, gargs ty.GenericArgs, out *ty.Ty, args ...mir.Operand) mir.Local {
	var ins []*ty.Ty
	for _, a := range args {
		ins = append(ins, p.opTy(a))
	}
	return p.call(p.intrinsic(name, gargs, out, ins...), out, args...)
}

func (p *intrProg) assign(t *ty.Ty, rv mir.Rvalue) mir.Local {
	l := p.b.tmp(t)
	p.b.assign(p.cur, pl(l), rv)
	return l
}

func (p *intrProg) cast(op mir.Operand, k mir.CastKindTag, to *ty.Ty) mir.Operand {
	return cp(p.assign(to, &mir.Cast{Kind: mir.SimpleCast(k), Operand: op, Ty: to}))
}

// u64 converts an integer operand to u64 (sign-extending signed ones).
func (p *intrProg) u64(op mir.Operand) mir.Operand { return p.cast(op, mir.CastIntToInt, ty.Types.U64) }

func (p *intrProg) i64(op mir.Operand) mir.Operand { return p.cast(op, mir.CastIntToInt, ty.Types.I64) }

func (p *intrProg) addr(l mir.Local, elems ...mir.PlaceElem) mir.Operand {
	pt := mirutil.PlaceTyOf(p.w.tcx, p.b.locals, pl(l, elems...)).Ty
	return cp(p.assign(ty.NewMutPtr(pt), &mir.RawPtr{Kind: mir.RawPtrMut, Place: pl(l, elems...)}))
}

func (p *intrProg) ptrCast(op mir.Operand, to *ty.Ty) mir.Operand {
	return p.cast(op, mir.CastPtrToPtr, to)
}

func (p *intrProg) print(format string, args ...mir.Operand) {
	next := p.b.bb()
	all := append([]mir.Operand{p.w.cstr(format)}, args...)
	p.b.call(p.cur, p.w.fnOp(p.printf), pl(p.sink), next, all...)
	p.cur = next
}

// printX prints an integer of up to 64 bits as 16 hex digits.
func (p *intrProg) printX(op mir.Operand) { p.print("%016llx\n", p.u64(op)) }

// printX128 prints a 128-bit integer as 32 hex digits.
func (p *intrProg) printX128(op mir.Operand) {
	u := p.cast(op, mir.CastIntToInt, ty.Types.U128)
	hi := p.assign(ty.Types.U128, binop(mir.BinShr, u, ci(ty.Types.U32, 64)))
	p.print("%016llx%016llx\n", p.u64(cp(hi)), p.u64(u))
}

// printAny prints an integer value of type t.
func (p *intrProg) printAny(op mir.Operand, t *ty.Ty) {
	if intSize(t) == 16 {
		p.printX128(op)
	} else {
		p.printX(op)
	}
}

func (p *intrProg) finish() {
	p.b.assign(p.cur, pl(0), use_(ci(ty.Types.I32, 0)))
	p.b.ret(p.cur)
	p.w.define(p.main, p.b.finish(p.main))
}

func (p *intrProg) expect(want string, code int) {
	p.t.Helper()
	p.finish()
	got, c := p.w.run()
	if c != code {
		p.t.Errorf("exit code %d, want %d", c, code)
	}
	expectLines(p.t, got, want)
}

// ordering returns the AtomicOrdering const generic argument.
func (p *intrProg) ordering(o int) ty.GenericArg {
	if p.ordTy == nil {
		p.ordTy = p.w.enumTy("AtomicOrdering", ty.ReprOptions{}, nil, nil, nil, nil, nil)
	}
	idx := ty.NewValueConst(ty.Types.U32, ty.LeafValTree(ty.NewScalarInt(base.U128From64(uint64(o)), 4)))
	return ty.ConstArg(ty.NewValueConst(p.ordTy, ty.BranchValTree(idx)))
}

const (
	intrRelaxed = 0
	intrRelease = 1
	intrAcquire = 2
	intrAcqRel  = 3
	intrSeqCst  = 4
)

// intrConst returns a constant of integer type t from a big integer
// (two's complement).
func intrConst(t *ty.Ty, v *big.Int) mir.Operand {
	size := intSize(t)
	m := new(big.Int).Lsh(big.NewInt(1), uint(size)*8)
	u := new(big.Int).Mod(v, m)
	lo := new(big.Int).And(u, new(big.Int).SetUint64(^uint64(0))).Uint64()
	hi := new(big.Int).Rsh(u, 64).Uint64()
	return mir.ConstFromScalar(t, mir.ScalarFromUint(base.Uint128{Hi: hi, Lo: lo}, size), base.Span{})
}

// intrHex formats v modulo 2^bits as hex digits (16, or 32 for 128 bits).
func intrHex(v *big.Int, bits uint) string {
	m := new(big.Int).Lsh(big.NewInt(1), bits)
	u := new(big.Int).Mod(v, m)
	if bits == 128 {
		return fmt.Sprintf("%032x", u)
	}
	// Signed values print sign-extended to 64 bits by printX.
	return fmt.Sprintf("%016x", u)
}

// intrHexOf formats v of type t as printAny prints it.
func intrHexOf(v *big.Int, t *ty.Ty) string {
	bits := uint(intSize(t)) * 8
	if bits == 128 {
		return intrHex(v, 128)
	}
	m := new(big.Int).Lsh(big.NewInt(1), bits)
	u := new(big.Int).Mod(v, m)
	if t.Kind() == ty.Int && u.Bit(int(bits-1)) == 1 {
		u.Sub(u, m)
	}
	return intrHex(u, 64)
}

type intrIntTy struct {
	t      *ty.Ty
	bits   uint
	signed bool
}

var intrIntTys = []intrIntTy{
	{ty.Types.U8, 8, false}, {ty.Types.I8, 8, true}, {ty.Types.U16, 16, false}, {ty.Types.I16, 16, true},
	{ty.Types.U32, 32, false}, {ty.Types.I32, 32, true}, {ty.Types.U64, 64, false}, {ty.Types.I64, 64, true},
	{ty.Types.Usize, 64, false}, {ty.Types.U128, 128, false}, {ty.Types.I128, 128, true},
}

// intrSample returns a test value of the type with set bits in several
// bytes.
func intrSample(it intrIntTy, k int) *big.Int {
	v, _ := new(big.Int).SetString("f0e1d2c3b4a5968778695a4b3c2d1e0f", 16)
	v.Rsh(v, uint(k*5))
	v.Mod(v, new(big.Int).Lsh(big.NewInt(1), it.bits))
	return v
}

// intrBitsOf converts v (mod 2^bits) to its bit pattern.
func intrBitsOf(v *big.Int, n uint) []uint {
	m := new(big.Int).Mod(v, new(big.Int).Lsh(big.NewInt(1), n))
	out := make([]uint, n)
	for i := range n {
		out[i] = m.Bit(int(i))
	}
	return out
}

func intrFromBits(b []uint) *big.Int {
	v := new(big.Int)
	for i := len(b) - 1; i >= 0; i-- {
		v.Lsh(v, 1)
		v.Or(v, big.NewInt(int64(b[i])))
	}
	return v
}

// TestIntrBitManip: ctlz/cttz/ctpop/bswap/bitreverse/rotates at every
// width, including 128-bit values on halves.
func TestIntrBitManip(t *testing.T) {
	p := intrNewProg(t)
	u32 := ty.Types.U32
	var want strings.Builder
	for _, it := range intrIntTys {
		for k, v := range []*big.Int{intrSample(it, 0), intrSample(it, 3), big.NewInt(0)} {
			x := intrConst(it.t, v)
			b := intrBitsOf(v, it.bits)
			clz, ctz, pop := 0, 0, 0
			for i := int(it.bits) - 1; i >= 0 && b[i] == 0; i-- {
				clz++
			}
			for i := 0; i < int(it.bits) && b[i] == 0; i++ {
				ctz++
			}
			for _, x := range b {
				pop += int(x)
			}
			for _, name := range []string{"ctlz", "cttz", "ctpop"} {
				r := p.icall(name, []*ty.Ty{it.t}, u32, x)
				p.printX(cp(r))
			}
			fmt.Fprintf(&want, "%016x\n%016x\n%016x\n", clz, ctz, pop)
			if k != 2 {
				r := p.icall("ctlz_nonzero", []*ty.Ty{it.t}, u32, x)
				p.printX(cp(r))
				r = p.icall("cttz_nonzero", []*ty.Ty{it.t}, u32, x)
				p.printX(cp(r))
				fmt.Fprintf(&want, "%016x\n%016x\n", clz, ctz)
			}
			// bswap, bitreverse, rotate_left(5), rotate_right(5).
			n := int(it.bits)
			sw := make([]uint, n)
			rev := make([]uint, n)
			rl := make([]uint, n)
			rr := make([]uint, n)
			for i := range n {
				sw[(n/8-1-i/8)*8+i%8] = b[i]
				rev[n-1-i] = b[i]
				rl[(i+5)%n] = b[i]
				rr[(i-5+n)%n] = b[i]
			}
			for _, c := range []struct {
				name string
				res  []uint
			}{{"bswap", sw}, {"bitreverse", rev}} {
				r := p.icall(c.name, []*ty.Ty{it.t}, it.t, x)
				p.printAny(cp(r), it.t)
				want.WriteString(intrHexOf(intrFromBits(c.res), it.t) + "\n")
			}
			for _, c := range []struct {
				name string
				res  []uint
			}{{"rotate_left", rl}, {"rotate_right", rr}} {
				r := p.icall(c.name, []*ty.Ty{it.t}, it.t, x, ci(u32, 5))
				p.printAny(cp(r), it.t)
				want.WriteString(intrHexOf(intrFromBits(c.res), it.t) + "\n")
			}
		}
	}
	p.expect(want.String(), 0)
}

// intrWrap reduces v to the range of it.
func intrWrap(v *big.Int, it intrIntTy) *big.Int {
	m := new(big.Int).Lsh(big.NewInt(1), it.bits)
	u := new(big.Int).Mod(v, m)
	if it.signed && u.Bit(int(it.bits-1)) == 1 {
		u.Sub(u, m)
	}
	return u
}

func intrRange(it intrIntTy) (*big.Int, *big.Int) {
	if it.signed {
		hi := new(big.Int).Lsh(big.NewInt(1), it.bits-1)
		return new(big.Int).Neg(hi), hi.Sub(hi, big.NewInt(1))
	}
	hi := new(big.Int).Lsh(big.NewInt(1), it.bits)
	return big.NewInt(0), hi.Sub(hi, big.NewInt(1))
}

// TestIntrIntArith: saturating ops, integer_min/max, exact_div,
// disjoint_bitor, funnel shifts and carrying_mul_add at several widths.
func TestIntrIntArith(t *testing.T) {
	p := intrNewProg(t)
	u32 := ty.Types.U32
	var want strings.Builder
	line := func(v *big.Int, it intrIntTy) { want.WriteString(intrHexOf(v, it.t) + "\n") }
	for _, it := range intrIntTys {
		lo, hi := intrRange(it)
		big3 := new(big.Int).Sub(hi, big.NewInt(3))
		small := new(big.Int).Add(lo, big.NewInt(5))
		pairs := [][2]*big.Int{{big3, big.NewInt(10)}, {small, big.NewInt(-10)}, {big.NewInt(7), big.NewInt(5)}, {small, big3}}
		if !it.signed {
			pairs[1][1] = big.NewInt(10)
		}
		for _, pr := range pairs {
			a, b := pr[0], pr[1]
			if !it.signed && b.Sign() < 0 {
				continue
			}
			x, y := intrConst(it.t, a), intrConst(it.t, b)
			sat := func(v *big.Int) *big.Int {
				if v.Cmp(lo) < 0 {
					return lo
				}
				if v.Cmp(hi) > 0 {
					return hi
				}
				return v
			}
			r := p.icall("saturating_add", []*ty.Ty{it.t}, it.t, x, y)
			p.printAny(cp(r), it.t)
			line(sat(new(big.Int).Add(a, b)), it)
			r = p.icall("saturating_sub", []*ty.Ty{it.t}, it.t, x, y)
			p.printAny(cp(r), it.t)
			line(sat(new(big.Int).Sub(a, b)), it)
			r = p.icall("integer_min", []*ty.Ty{it.t}, it.t, x, y)
			p.printAny(cp(r), it.t)
			if a.Cmp(b) < 0 {
				line(a, it)
			} else {
				line(b, it)
			}
			r = p.icall("integer_max", []*ty.Ty{it.t}, it.t, x, y)
			p.printAny(cp(r), it.t)
			if a.Cmp(b) > 0 {
				line(a, it)
			} else {
				line(b, it)
			}
			// carrying_mul_add(a, b, a, b) -> (U, T).
			ut := map[uint]*ty.Ty{8: ty.Types.U8, 16: ty.Types.U16, 32: ty.Types.U32, 64: ty.Types.U64, 128: ty.Types.U128}[it.bits]
			if it.t == ty.Types.Usize {
				ut = ty.Types.Usize
			}
			tup := ty.NewTup(ut, it.t)
			r = p.icall("carrying_mul_add", []*ty.Ty{it.t, ut}, tup, x, y, x, y)
			p.printAny(cp(r, fld(0, ut)), ut)
			p.printAny(cp(r, fld(1, it.t)), it.t)
			wide := new(big.Int).Mul(a, b)
			wide.Add(wide, a).Add(wide, b)
			uit := intrIntTy{ut, it.bits, false}
			line(intrWrap(wide, uit), uit)
			line(intrWrap(new(big.Int).Rsh(wide, it.bits), it), it)
		}
		// exact_div, disjoint_bitor, funnel shifts.
		q := new(big.Int).Quo(intrWrap(intrSample(it, 2), it), big.NewInt(3))
		prod := new(big.Int).Mul(q, big.NewInt(3))
		r := p.icall("exact_div", []*ty.Ty{it.t}, it.t, intrConst(it.t, prod), intrConst(it.t, big.NewInt(3)))
		p.printAny(cp(r), it.t)
		line(q, it)
		mask := new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), it.bits/2), big.NewInt(1))
		x := new(big.Int).And(intrSample(it, 1), mask)
		y := new(big.Int).AndNot(intrSample(it, 4), mask)
		r = p.icall("disjoint_bitor", []*ty.Ty{it.t}, it.t, intrConst(it.t, x), intrConst(it.t, y))
		p.printAny(cp(r), it.t)
		line(new(big.Int).Or(x, y), it)
		fa, fb := intrSample(it, 0), intrSample(it, 5)
		for _, s := range []uint{0, 3, it.bits - 1} {
			ab := new(big.Int).Or(new(big.Int).Lsh(fa, it.bits), fb) // a:b
			shl := new(big.Int).Rsh(new(big.Int).Lsh(ab, s), it.bits)
			shr := new(big.Int).Rsh(ab, s)
			r = p.icall("unchecked_funnel_shl", []*ty.Ty{it.t}, it.t, intrConst(it.t, fa), intrConst(it.t, fb), ci(u32, int64(s)))
			p.printAny(cp(r), it.t)
			line(intrWrap(shl, it), it)
			r = p.icall("unchecked_funnel_shr", []*ty.Ty{it.t}, it.t, intrConst(it.t, fa), intrConst(it.t, fb), ci(u32, int64(s)))
			p.printAny(cp(r), it.t)
			line(intrWrap(shr, it), it)
		}
	}
	p.expect(want.String(), 0)
}

// TestIntrMirLowered: intrinsics MIR normally lowers, called directly.
func TestIntrMirLowered(t *testing.T) {
	p := intrNewProg(t)
	u8, i32, u64, u128 := ty.Types.U8, ty.Types.I32, ty.Types.U64, ty.Types.U128
	r := p.icall("add_with_overflow", []*ty.Ty{u8}, ty.NewTup(u8, ty.Types.Bool), ci(u8, 250), ci(u8, 10))
	p.print("%d %d\n", p.u64(cp(r, fld(0, u8))), p.u64(cp(r, fld(1, ty.Types.Bool))))
	r = p.icall("mul_with_overflow", []*ty.Ty{u128}, ty.NewTup(u128, ty.Types.Bool), cu128(u128, 1, 0), cu128(u128, 0, 3))
	p.printX128(cp(r, fld(0, u128)))
	p.printX(cp(r, fld(1, ty.Types.Bool)))
	r = p.icall("unchecked_shl", []*ty.Ty{u64, i32}, u64, ci(u64, 3), ci(i32, 40))
	p.printX(cp(r))
	r = p.icall("wrapping_sub", []*ty.Ty{u64}, u64, ci(u64, 3), ci(u64, 5))
	p.printX(cp(r))
	r = p.icall("unchecked_rem", []*ty.Ty{i32}, i32, ci(i32, -17), ci(i32, 5))
	p.print("%d\n", cp(r))
	r = p.icall("three_way_compare", []*ty.Ty{i32}, ty.Types.I8, ci(i32, 3), ci(i32, 5))
	p.print("%lld\n", p.i64(cp(r)))
	r = p.icall("three_way_compare", []*ty.Ty{u128}, ty.Types.I8, cu128(u128, 1, 0), cu128(u128, 0, 5))
	p.print("%lld\n", p.i64(cp(r)))
	r = p.icall("transmute", []*ty.Ty{ty.Types.F64, u64}, u64, cf64(1.5))
	p.printX(cp(r))
	e := p.w.enumTy("E", ty.ReprOptions{}, nil, []*ty.Ty{u64})
	ev := p.assign(e, &mir.Aggregate{Kind: &mir.AggregateKind{Kind: mir.AggAdt, Def: e.AdtDef().Did, Variant: 1, ActiveField: mir.NoField}, Operands: []mir.Operand{ci(u64, 9)}})
	er := p.assign(ty.NewImmRef(e), &mir.Ref{Kind: mir.BorrowShared, Place: pl(ev)})
	r = p.icall("discriminant_value", []*ty.Ty{e}, ty.Types.Isize, cp(er))
	p.printX(cp(r))
	// read_via_copy / write_via_move / aggregate_raw_ptr / ptr_metadata.
	arr := p.assign(ty.NewArrayUsize(u64, 3), &mir.Aggregate{Kind: &mir.AggregateKind{Kind: mir.AggArray, Ty: u64}, Operands: []mir.Operand{ci(u64, 4), ci(u64, 5), ci(u64, 6)}})
	pa := p.ptrCast(p.addr(arr), ty.NewMutPtr(u64))
	r = p.icall("write_via_move", []*ty.Ty{u64}, ty.Types.Unit, pa, ci(u64, 44))
	r = p.icall("read_via_copy", []*ty.Ty{u64}, u64, pa)
	p.printX(cp(r))
	sl := ty.NewImmPtr(ty.NewSlice(u64))
	r = p.icall("aggregate_raw_ptr", []*ty.Ty{sl, p.opTy(pa), ty.Types.Usize}, sl, pa, ci(ty.Types.Usize, 3))
	m := p.icall("ptr_metadata", []*ty.Ty{ty.NewSlice(u64), ty.Types.Usize}, ty.Types.Usize, cp(r))
	p.printX(cp(m))
	ub := p.icall("ub_checks", nil, ty.Types.Bool)
	p.printX(cp(ub))
	r = p.icall("is_val_statically_known", []*ty.Ty{i32}, ty.Types.Bool, ci(i32, 5))
	p.printX(cp(r))
	p.icall("assume", nil, ty.Types.Unit, cbool(true))
	p.icall("cold_path", nil, ty.Types.Unit)
	p.icallG("prefetch_read_data", ty.NewArgs(ty.TypeArg(u64), ty.ConstArg(ty.NewIntConst(i32, base.U128From64(3)))), ty.Types.Unit, pa)
	ubWant := 0
	if mirutil.RuntimeChecksValue(p.w.tcx, p.w.krate, mir.UbChecks) {
		ubWant = 1
	}
	p.expect(fmt.Sprintf("4 1\n00000000000000030000000000000000\n0000000000000000\n0000030000000000\nfffffffffffffffe\n-2\n-1\n1\n3ff8000000000000\n0000000000000001\n000000000000002c\n0000000000000003\n%016x\n0000000000000000\n", ubWant), 0)
}

// TestIntrAtomics: atomic intrinsics with const-generic orderings.
func TestIntrAtomics(t *testing.T) {
	p := intrNewProg(t)
	u32, i32, u64, usize := ty.Types.U32, ty.Types.I32, ty.Types.U64, ty.Types.Usize
	unit := ty.Types.Unit
	x := p.assign(u32, use_(ci(u32, 0)))
	px := p.addr(x)
	g := func(t *ty.Ty, ords ...int) ty.GenericArgs {
		as := []ty.GenericArg{ty.TypeArg(t)}
		for _, o := range ords {
			as = append(as, p.ordering(o))
		}
		return ty.NewArgs(as...)
	}
	vol := ty.ConstArg(ty.NewBoolConst(false))
	p.icallG("atomic_store", g(u32, intrSeqCst).Append(vol), unit, px, ci(u32, 5))
	r := p.icallG("atomic_load", g(u32, intrAcquire).Append(vol), u32, px)
	p.print("load %u\n", cp(r))
	tw := ty.NewArgs(ty.TypeArg(u32), ty.TypeArg(u32))
	rmw := func(name string, v int64, ord int) {
		r := p.icallG("atomic_"+name, tw.Append(p.ordering(ord)), u32, px, ci(u32, v))
		now := p.icallG("atomic_load", g(u32, intrRelaxed).Append(vol), u32, px)
		p.print(name+" %u %u\n", cp(r), cp(now))
	}
	rmw("xadd", 3, intrSeqCst)  // 5 -> 8
	rmw("xsub", 2, intrRelease) // 8 -> 6
	rmw("and", 3, intrAcqRel)   // 6 -> 2
	rmw("or", 12, intrRelaxed)  // 2 -> 14
	rmw("xor", 5, intrAcquire)  // 14 -> 11
	rmw("nand", 6, intrSeqCst)  // 11 -> ^2
	r = p.icallG("atomic_xchg", g(u32, intrSeqCst), u32, px, ci(u32, 6))
	p.print("xchg %u\n", cp(r))
	cx := ty.NewTup(u32, ty.Types.Bool)
	r = p.icallG("atomic_cxchg", g(u32, intrSeqCst, intrRelaxed), cx, px, ci(u32, 6), ci(u32, 10))
	p.print("cxchg %u %d\n", cp(r, fld(0, u32)), p.u64(cp(r, fld(1, ty.Types.Bool))))
	r = p.icallG("atomic_cxchgweak", g(u32, intrAcquire, intrAcquire), cx, px, ci(u32, 6), ci(u32, 11))
	p.print("cxchgweak %u %d\n", cp(r, fld(0, u32)), p.u64(cp(r, fld(1, ty.Types.Bool))))
	p.icallG("atomic_fence", ty.NewArgs(p.ordering(intrSeqCst)), unit)
	p.icallG("atomic_fence", ty.NewArgs(p.ordering(intrAcquire)), unit)
	p.icallG("atomic_singlethreadfence", ty.NewArgs(p.ordering(intrSeqCst)), unit)
	// Signed and unsigned min/max on i32.
	y := p.assign(i32, use_(ci(i32, -5)))
	py := p.addr(y)
	for _, c := range []struct {
		name string
		v    int64
	}{{"max", 3}, {"min", -9}, {"umax", -2}, {"umin", 7}} {
		r := p.icallG("atomic_"+c.name, g(i32, intrSeqCst), i32, py, ci(i32, c.v))
		now := p.icallG("atomic_load", g(i32, intrSeqCst).Append(vol), i32, py)
		p.print(c.name+" %d %d\n", cp(r), cp(now))
	}
	// 64-bit and pointer atomics.
	z := p.assign(u64, use_(ci(u64, 1<<40)))
	r = p.icallG("atomic_xadd", ty.NewArgs(ty.TypeArg(u64), ty.TypeArg(u64), p.ordering(intrSeqCst)), u64, p.addr(z), ci(u64, 1))
	p.print("xadd64 %llu %llu\n", cp(r), cp(z))
	bp := ty.NewMutPtr(ty.Types.U8)
	q := p.assign(bp, use_(p.ptrCast(px, bp)))
	pq := p.addr(q)
	old := p.icallG("atomic_xadd", ty.NewArgs(ty.TypeArg(bp), ty.TypeArg(usize), p.ordering(intrSeqCst)), bp, pq, ci(usize, 16))
	now := p.icallG("atomic_load", g(bp, intrSeqCst).Append(vol), bp, pq)
	d := p.icall("ptr_offset_from", []*ty.Ty{ty.Types.U8}, ty.Types.Isize, cp(now), cp(old))
	p.print("ptr %lld\n", cp(d))
	p.expect("load 5\nxadd 5 8\nxsub 8 6\nand 6 2\nor 2 14\nxor 14 11\nnand 11 4294967293\nxchg 4294967293\ncxchg 6 1\ncxchgweak 10 0\n"+
		"max -5 3\nmin 3 -9\numax -9 -2\numin -2 7\nxadd64 1099511627776 1099511627777\nptr 16\n", 0)
}

// TestIntrAtomicThreads: two threads increment one counter with
// atomic_xadd.
func TestIntrAtomicThreads(t *testing.T) {
	w := newWorld(t)
	printf := w.printfDecl()
	u64, i32, usize := ty.Types.U64, ty.Types.I32, ty.Types.Usize
	bp := ty.NewMutPtr(ty.Types.U8)
	p := &intrProg{t: t, w: w, printf: printf}
	const n = 200000
	// fn bump(counter: *mut u64) { for _ in 0..n { atomic_xadd(counter, 1) } }
	bump := w.fnDecl("bump", ty.AbiRust, ty.Types.Unit, ty.NewMutPtr(u64))
	{
		b := w.body(ty.Types.Unit, ty.NewMutPtr(u64))
		pb := &intrProg{t: t, w: w, b: b}
		pb.n = 100
		entry := b.bb()
		i := b.tmp(usize)
		b.assign(entry, pl(i), use_(ci(usize, 0)))
		head, body, done := b.bb(), b.bb(), b.bb()
		b.gotoBB(entry, head)
		c := b.tmp(ty.Types.Bool)
		b.assign(head, pl(c), binop(mir.BinLt, cp(i), ci(usize, n)))
		b.term(head, &mir.SwitchInt{Discr: cp(c), Targets: mir.NewSwitchTargets(u128s(0), []mir.BasicBlock{done}, body)})
		pb.cur = body
		pb.icallG("atomic_xadd", ty.NewArgs(ty.TypeArg(u64), ty.TypeArg(u64), p.ordering(intrSeqCst)), u64, cp(b.arg(0)), ci(u64, 1))
		b.assign(pb.cur, pl(i), binop(mir.BinAdd, cp(i), ci(usize, 1)))
		b.gotoBB(pb.cur, head)
		b.ret(done)
		w.define(bump, b.finish(bump))
	}
	// extern "C" fn worker(arg: *mut u8) -> *mut u8 { bump(arg as *mut u64); arg }
	worker := w.fnDecl("worker", ty.AbiC, bp, bp)
	{
		b := w.body(bp, bp)
		bb0, bb1 := b.bb(), b.bb()
		c := b.tmp(ty.NewMutPtr(u64))
		b.assign(bb0, pl(c), &mir.Cast{Kind: mir.SimpleCast(mir.CastPtrToPtr), Operand: cp(b.arg(0)), Ty: ty.NewMutPtr(u64)})
		u := b.tmp(ty.Types.Unit)
		b.call(bb0, w.fnOp(bump), pl(u), bb1, cp(c))
		b.assign(bb1, pl(0), use_(cp(b.arg(0))))
		b.ret(bb1)
		w.define(worker, b.finish(worker))
	}
	wsig := ty.NewFnPtr(ty.NewFnSig([]*ty.Ty{bp}, bp, false, ty.Safe, ty.AbiC))
	create := w.foreignFn("pthread_create", false, i32, ty.NewMutPtr(u64), bp, wsig, bp)
	join := w.foreignFn("pthread_join", false, i32, u64, ty.NewMutPtr(bp))
	p.main = w.cMain()
	p.b = w.body(i32)
	p.cur = p.b.bb()
	p.sink = p.b.tmp(i32)
	counter := p.assign(u64, use_(ci(u64, 0)))
	tid := p.assign(u64, use_(ci(u64, 0)))
	pc := p.addr(counter)
	fp := cp(p.assign(wsig, &mir.Cast{Kind: mir.PointerCoercionCast(ty.PointerCoercion{Kind: ty.ReifyFnPointer}, mir.CoercionAsCast), Operand: w.fnOp(worker), Ty: wsig}))
	rc := p.call(w.fnOp(create), i32, p.addr(tid), mir.ConstFromScalar(bp, mir.ScalarFromUint(base.Uint128{}, 8), base.Span{}), fp, p.ptrCast(pc, bp))
	p.call(w.fnOp(bump), ty.Types.Unit, pc)
	rj := p.call(w.fnOp(join), i32, cp(tid), mir.ConstFromScalar(ty.NewMutPtr(bp), mir.ScalarFromUint(base.Uint128{}, 8), base.Span{}))
	p.print("%d %d %llu\n", cp(rc), cp(rj), cp(counter))
	p.expect(fmt.Sprintf("0 0 %d\n", 2*n), 0)
}

// TestIntrMemory: copy/copy_nonoverlapping/write_bytes, compare_bytes,
// raw_eq, volatile accesses, typed swaps and pointer arithmetic.
func TestIntrMemory(t *testing.T) {
	p := intrNewProg(t)
	u8, u32, u64, usize, isize := ty.Types.U8, ty.Types.U32, ty.Types.U64, ty.Types.Usize, ty.Types.Isize
	unit := ty.Types.Unit
	arrTy := ty.NewArrayUsize(u32, 8)
	mk := func(vals ...int64) mir.Local {
		var ops []mir.Operand
		for _, v := range vals {
			ops = append(ops, ci(u32, v))
		}
		return p.assign(arrTy, &mir.Aggregate{Kind: &mir.AggregateKind{Kind: mir.AggArray, Ty: u32}, Operands: ops})
	}
	a := mk(1, 2, 3, 4, 5, 6, 7, 8)
	b := mk(0, 0, 0, 0, 0, 0, 0, 0)
	pu32 := ty.NewMutPtr(u32)
	pa := p.ptrCast(p.addr(a), pu32)
	pb := p.ptrCast(p.addr(b), pu32)
	dump := func(l mir.Local) {
		var ops []mir.Operand
		for i := range 8 {
			ops = append(ops, cp(l, mir.ConstantIndexElem(uint64(i), 8, false)))
		}
		p.print("%x %x %x %x %x %x %x %x\n", ops...)
	}
	p.icall("copy_nonoverlapping", []*ty.Ty{u32}, unit, pa, pb, ci(usize, 8))
	dump(b)
	pb1 := cp(p.icall("arith_offset", []*ty.Ty{u32}, pu32, pb, ci(isize, 1)))
	n := p.assign(usize, use_(ci(usize, 4)))
	p.icall("copy", []*ty.Ty{u32}, unit, pb, pb1, cp(n)) // b = 1 1 2 3 4 6 7 8
	dump(b)
	pb6 := cp(p.icall("arith_offset", []*ty.Ty{u32}, pu32, pb, ci(isize, 6)))
	p.icall("write_bytes", []*ty.Ty{u32}, unit, pb6, ci(u8, 0xab), ci(usize, 2))
	dump(b)
	p.icall("write_bytes", []*ty.Ty{u32}, unit, pb, ci(u8, 0x11), cp(p.assign(usize, use_(ci(usize, 1)))))
	dump(b)
	pb4 := cp(p.icall("arith_offset", []*ty.Ty{u32}, pu32, pb, ci(isize, 4)))
	pa2 := cp(p.icall("arith_offset", []*ty.Ty{u32}, pu32, pa, ci(isize, 2)))
	p.icall("volatile_copy_memory", []*ty.Ty{u32}, unit, pb4, pa2, ci(usize, 2))
	p.icall("volatile_copy_nonoverlapping_memory", []*ty.Ty{u32}, unit, pb6, pa, ci(usize, 1))
	p.icall("volatile_set_memory", []*ty.Ty{u32}, unit, pb1, ci(u8, 0), ci(usize, 1))
	dump(b) // 11111111 0 2 3 3 4 1 abababab
	bp := ty.NewImmPtr(u8)
	cmp := p.icall("compare_bytes", nil, ty.Types.I32, p.ptrCast(pa, bp), p.ptrCast(pb, bp), ci(usize, 4))
	cmp0 := p.icall("compare_bytes", nil, ty.Types.I32, p.ptrCast(pa2, bp), p.ptrCast(pa2, bp), ci(usize, 0))
	neg := p.assign(ty.Types.Bool, binop(mir.BinLt, cp(cmp), ci(ty.Types.I32, 0)))
	p.print("cmp %d %d\n", p.i64(cp(neg)), cp(cmp0))
	// raw_eq on 32 bytes (memcmp), 12 bytes (chunks) and 1 byte.
	refArr := ty.NewImmRef(arrTy)
	ra := cp(p.assign(refArr, &mir.Ref{Kind: mir.BorrowShared, Place: pl(a)}))
	rb := cp(p.assign(refArr, &mir.Ref{Kind: mir.BorrowShared, Place: pl(b)}))
	e1 := p.icall("raw_eq", []*ty.Ty{arrTy}, ty.Types.Bool, ra, ra)
	e2 := p.icall("raw_eq", []*ty.Ty{arrTy}, ty.Types.Bool, ra, rb)
	a12 := ty.NewArrayUsize(u32, 3)
	r12 := ty.NewImmPtr(a12)
	e3 := p.icall("raw_eq", []*ty.Ty{a12}, ty.Types.Bool, p.ptrCast(pb4, r12), p.ptrCast(pb4, r12))
	e4 := p.icall("raw_eq", []*ty.Ty{a12}, ty.Types.Bool, p.ptrCast(pb4, r12), p.ptrCast(pa2, r12))
	e5 := p.icall("raw_eq", []*ty.Ty{u8}, ty.Types.Bool, p.ptrCast(pb4, bp), p.ptrCast(pa2, bp))
	p.print("raw_eq %lld %lld %lld %lld %lld\n", p.u64(cp(e1)), p.u64(cp(e2)), p.u64(cp(e3)), p.u64(cp(e4)), p.u64(cp(e5)))
	// Volatile scalar, 128-bit and memory accesses.
	pu64 := ty.NewMutPtr(u64)
	p.icall("volatile_store", []*ty.Ty{u64}, unit, p.ptrCast(pb, pu64), ci(u64, 0x1122334455667788))
	v := p.icall("volatile_load", []*ty.Ty{u64}, u64, p.ptrCast(pb, pu64))
	pu128 := ty.NewMutPtr(ty.Types.U128)
	p.icall("unaligned_volatile_store", []*ty.Ty{ty.Types.U128}, unit, p.ptrCast(pb1, pu128), cu128(ty.Types.U128, 0x99, 0xaa))
	v128 := p.icall("unaligned_volatile_load", []*ty.Ty{ty.Types.U128}, ty.Types.U128, p.ptrCast(pb1, pu128))
	a3 := ty.NewArrayUsize(u32, 3)
	v3 := p.icall("volatile_load", []*ty.Ty{a3}, a3, p.ptrCast(pa, ty.NewMutPtr(a3)))
	p.icall("volatile_store", []*ty.Ty{a3}, unit, p.ptrCast(pb4, ty.NewMutPtr(a3)), cp(v3))
	p.print("vol %llx\n", cp(v))
	p.printX128(cp(v128))
	dump(b)
	// typed_swap_nonoverlapping of a scalar pair and of an array.
	pairTy := ty.NewTup(u64, u32)
	s1 := p.assign(pairTy, &mir.Aggregate{Kind: &mir.AggregateKind{Kind: mir.AggTuple}, Operands: []mir.Operand{ci(u64, 1), ci(u32, 2)}})
	s2 := p.assign(pairTy, &mir.Aggregate{Kind: &mir.AggregateKind{Kind: mir.AggTuple}, Operands: []mir.Operand{ci(u64, 3), ci(u32, 4)}})
	p.icall("typed_swap_nonoverlapping", []*ty.Ty{pairTy}, unit, p.addr(s1), p.addr(s2))
	p.print("swap %llu %u %llu %u\n", cp(s1, fld(0, u64)), cp(s1, fld(1, u32)), cp(s2, fld(0, u64)), cp(s2, fld(1, u32)))
	p.icall("typed_swap_nonoverlapping", []*ty.Ty{arrTy}, unit, p.addr(a), p.addr(b))
	dump(a)
	dump(b)
	p.icall("nontemporal_store", []*ty.Ty{u32}, unit, pb, ci(u32, 0x77))
	// Pointer differences, masks.
	d1 := p.icall("ptr_offset_from", []*ty.Ty{u32}, isize, pb6, pb1)
	d2 := p.icall("ptr_offset_from", []*ty.Ty{u32}, isize, pb1, pb6)
	pa3 := ty.NewMutPtr(ty.NewArrayUsize(u8, 3))
	d3b := p.icall("ptr_offset_from_unsigned", []*ty.Ty{ty.NewArrayUsize(u8, 3)}, usize, p.ptrCast(pb6, pa3), p.ptrCast(pb, pa3))
	pbb := p.ptrCast(pb, ty.NewMutPtr(u8))
	odd := cp(p.icall("arith_offset", []*ty.Ty{u8}, ty.NewMutPtr(u8), pbb, ci(isize, 3)))
	masked := p.icall("ptr_mask", []*ty.Ty{u8}, ty.NewMutPtr(u8), odd, ci(usize, ^3))
	d4 := p.icall("ptr_offset_from", []*ty.Ty{u8}, isize, cp(masked), pbb)
	p.print("off %lld %lld %llu %llu\n", cp(d1), cp(d2), cp(d4), cp(d3b))
	p.expect("1 2 3 4 5 6 7 8\n1 1 2 3 4 6 7 8\n1 1 2 3 4 6 abababab abababab\n11111111 1 2 3 4 6 abababab abababab\n"+
		"11111111 0 2 3 3 4 1 abababab\ncmp 1 0\nraw_eq 1 0 1 0 1\nvol 1122334455667788\n000000000000009900000000000000aa\n"+
		"55667788 aa 0 99 1 2 3 abababab\nswap 3 4 1 2\n55667788 aa 0 99 1 2 3 abababab\n1 2 3 4 5 6 7 8\noff 5 -5 0 8\n", 0)
}

// TestIntrSizeOfVal: size_of_val/align_of_val on a slice and a trait
// object (vtable from w.vtables), vtable_size
// and vtable_align.
func TestIntrSizeOfVal(t *testing.T) {
	p := intrNewProg(t)
	w := p.w
	u32, u64, usize := ty.Types.U32, ty.Types.U64, ty.Types.Usize
	arr := p.assign(ty.NewArrayUsize(u32, 5), &mir.Aggregate{Kind: &mir.AggregateKind{Kind: mir.AggArray, Ty: u32}, Operands: []mir.Operand{ci(u32, 1), ci(u32, 2), ci(u32, 3), ci(u32, 4), ci(u32, 5)}})
	slTy := ty.NewSlice(u32)
	ps := cp(p.assign(ty.NewImmPtr(slTy), &mir.Cast{Kind: mir.PointerCoercionCast(ty.PointerCoercion{Kind: ty.Unsize}, mir.CoercionImplicit), Operand: p.addr(arr), Ty: ty.NewImmPtr(slTy)}))
	s := p.icall("size_of_val", []*ty.Ty{slTy}, usize, ps)
	a := p.icall("align_of_val", []*ty.Ty{slTy}, usize, ps)
	p.print("slice %llu %llu\n", cp(s), cp(a))
	// dyn Tr for a 24-byte struct.
	tr := w.newDef("Tr", base.DefTrait)
	dyn := ty.NewDynamic(ty.NewExistentialPredicates(ty.ExistentialPredicate{Kind: ty.ExTrait, Def: tr}))
	big := w.structTy("Big", ty.ReprOptions{}, u64, u64, u32)
	vt := make([]byte, 24)
	putU64(vt[8:], 24)
	putU64(vt[16:], 8)
	w.vtables[middle.VtableAllocationKey{Ty: big, Principal: ty.ExistentialTraitRef{Def: tr}, HasPrincipal: true}] = w.memAlloc(vt, 8)
	bv := p.assign(big, &mir.Aggregate{Kind: &mir.AggregateKind{Kind: mir.AggAdt, Def: big.AdtDef().Did, ActiveField: mir.NoField}, Operands: []mir.Operand{ci(u64, 1), ci(u64, 2), ci(u32, 3)}})
	pd := cp(p.assign(ty.NewImmPtr(dyn), &mir.Cast{Kind: mir.PointerCoercionCast(ty.PointerCoercion{Kind: ty.Unsize}, mir.CoercionImplicit), Operand: p.addr(bv), Ty: ty.NewImmPtr(dyn)}))
	s = p.icall("size_of_val", []*ty.Ty{dyn}, usize, pd)
	a = p.icall("align_of_val", []*ty.Ty{dyn}, usize, pd)
	vp := ty.NewImmPtr(ty.Types.Unit)
	vtp := cp(p.icall("ptr_metadata", []*ty.Ty{dyn, vp}, vp, pd))
	vs := p.icall("vtable_size", nil, usize, vtp)
	va := p.icall("vtable_align", nil, usize, vtp)
	p.print("dyn %llu %llu %llu %llu\n", cp(s), cp(a), cp(vs), cp(va))
	p.expect("slice 20 4\ndyn 24 8 24 8\n", 0)
}

// TestIntrFloat: float intrinsics against bits printed by real rustc
// (nightly-2026-11-08, -O) for the same operations.
func TestIntrFloat(t *testing.T) {
	p := intrNewProg(t)
	f64, f32, i32 := ty.Types.F64, ty.Types.F32, ty.Types.I32
	nan := cf64(nanF64())
	x, y, z := cf64(2.5), cf64(-1.75), cf64(0.3)
	pr := func(l mir.Local) { p.printX(p.cast(cp(l), mir.CastTransmute, ty.Types.U64)) }
	pr32 := func(l mir.Local) { p.print("%08x\n", p.cast(cp(l), mir.CastTransmute, ty.Types.U32)) }
	g := []*ty.Ty{f64}
	un := func(name string, a mir.Operand) { pr(p.icall(name, g, f64, a)) }
	bin := func(name string, a, b mir.Operand) { pr(p.icall(name, g, f64, a, b)) }
	bin0 := func(name string, a, b mir.Operand) { pr(p.icall(name, nil, f64, a, b)) }
	un("sqrt", x)
	un("floor", y)
	un("ceil", y)
	un("trunc", y)
	un("round", x)
	un("round_ties_even", x)
	pr(p.icall("fma", g, f64, x, y, z))
	pr(p.icall("fmuladd", g, f64, x, y, z))
	pr(p.icall("powi", g, f64, x, ci(i32, 7)))
	bin("powf", x, z)
	un("exp", z)
	un("exp2", z)
	un("log", x)
	un("log10", x)
	un("log2", x)
	un("sin", x)
	un("cos", x)
	un("fabs", y)
	bin0("copysignf64", x, cf64(negZero()))
	bin0("minimumf64", cf64(negZero()), cf64(0))
	bin0("maximumf64", cf64(negZero()), cf64(0))
	bin0("minimumf64", nan, cf64(1))
	bin0("maximumf64", cf64(3), cf64(-4))
	bin0("minimum_number_nsz_f64", nan, cf64(1))
	bin0("maximum_number_nsz_f64", cf64(1), nan)
	bin0("minimum_number_nsz_f64", cf64(1), cf64(2))
	bin0("maximum_number_nsz_f64", cf64(1), cf64(2))
	a := intrF32(2.5)
	g32 := []*ty.Ty{f32}
	pr32(p.icall("sqrt", g32, f32, a))
	pr32(p.icall("sin", g32, f32, a))
	pr32(p.icall("powi", g32, f32, intrF32(1.5), ci(i32, 5)))
	pr32(p.icall("floor", g32, f32, intrF32(-2.5)))
	pr32(p.icall("minimumf32", nil, f32, a, intrF32(-2.5)))
	pr32(p.icall("exp", g32, f32, a))
	r1 := p.icall("float_to_int_unchecked", []*ty.Ty{f64, i32}, i32, cf64(-3.9))
	r2 := p.icall("float_to_int_unchecked", []*ty.Ty{f64, ty.Types.U8}, ty.Types.U8, cf64(3.9))
	p.print("%d %lld\n", cp(r1), p.i64(cp(r2)))
	for _, n := range []string{"fadd_fast", "fsub_fast", "fmul_fast", "fdiv_fast", "frem_fast"} {
		bin(n, x, y)
	}
	bin("fadd_algebraic", x, z)
	bin("frem_algebraic", x, z)
	want := "3ff94c583ada5b53 c000000000000000 bff0000000000000 bff0000000000000 4008000000000000 4000000000000000 c0104ccccccccccd c0104ccccccccccd 408312d000000000 3ff50fe6c94a6e58 3ff599058c8c1a96 3ff3b2c47bff8329 3fed5240f0e0e078 3fd977d95ec10c02 3ff5269e12f346e3 3fe326af0dcfcab1 bfe9a2f7ef858b7d 3ffc000000000000 c004000000000000 8000000000000000 0000000000000000 7ff8000000000000 4008000000000000 3ff0000000000000 3ff0000000000000 3ff0000000000000 4000000000000000 3fca62c2 3f193578 40f30000 c0400000 c0200000 4142eb7f -3 3 3fe8000000000000 4011000000000000 c011800000000000 bff6db6db6db6db7 3fe8000000000000 4006666666666666 3fb99999999999a0"
	want = strings.ReplaceAll(want, " ", "\n")
	want = strings.Replace(want, "-3\n3", "-3 3", 1)
	p.expect(want+"\n", 0)
}

func nanF64() float64  { return math.Float64frombits(0x7ff8000000000000) }
func negZero() float64 { return math.Float64frombits(1 << 63) }

// intrF32 returns an f32 constant.
func intrF32(v float32) mir.Operand {
	return mir.ConstFromScalar(ty.Types.F32, mir.ScalarFromUint(base.U128From64(uint64(math.Float32bits(v))), 4), base.Span{})
}

// intrCatchFns defines `fn try_fn(data: *mut u8)` calling body and
// `fn catch_fn(data: *mut u8, exc: *mut u8)` storing 7 into *data, and
// returns their fn-pointer operands for main.
func (p *intrProg) intrCatchFns(raise base.DefId) (mir.Operand, mir.Operand) {
	w := p.w
	bp := ty.NewMutPtr(ty.Types.U8)
	u32 := ty.Types.U32
	tryFn := w.fnDecl("try_fn", ty.AbiRust, ty.Types.Unit, bp)
	{
		b := w.body(ty.Types.Unit, bp)
		bb0 := b.bb()
		pd := b.tmp(ty.NewMutPtr(u32))
		b.assign(bb0, pl(pd), &mir.Cast{Kind: mir.SimpleCast(mir.CastPtrToPtr), Operand: cp(b.arg(0)), Ty: ty.NewMutPtr(u32)})
		b.assign(bb0, pl(pd, deref), use_(ci(u32, 42)))
		if raise != base.NoDef {
			bb1 := b.bb()
			b.call(bb0, w.fnOp(raise), pl(b.tmp(ty.Types.Unit)), bb1, ci(ty.Types.I64, 1))
			bb0 = bb1
		}
		b.ret(bb0)
		w.define(tryFn, b.finish(tryFn))
	}
	catchFn := w.fnDecl("catch_fn", ty.AbiRust, ty.Types.Unit, bp, bp)
	{
		b := w.body(ty.Types.Unit, bp, bp)
		bb0 := b.bb()
		pd := b.tmp(ty.NewMutPtr(u32))
		b.assign(bb0, pl(pd), &mir.Cast{Kind: mir.SimpleCast(mir.CastPtrToPtr), Operand: cp(b.arg(0)), Ty: ty.NewMutPtr(u32)})
		b.assign(bb0, pl(pd, deref), use_(ci(u32, 7)))
		b.ret(bb0)
		w.define(catchFn, b.finish(catchFn))
	}
	reify := func(d base.DefId, sig *ty.Ty) mir.Operand {
		return cp(p.assign(sig, &mir.Cast{Kind: mir.PointerCoercionCast(ty.PointerCoercion{Kind: ty.ReifyFnPointer}, mir.CoercionAsCast), Operand: w.fnOp(d), Ty: sig}))
	}
	trySig := ty.NewFnPtr(ty.NewFnSig([]*ty.Ty{bp}, ty.Types.Unit, false, ty.Unsafe, ty.AbiRust))
	catchSig := ty.NewFnPtr(ty.NewFnSig([]*ty.Ty{bp, bp}, ty.Types.Unit, false, ty.Unsafe, ty.AbiRust))
	return reify(tryFn, trySig), reify(catchFn, catchSig)
}

// TestIntrCatchUnwindAbort: under panic=abort catch_unwind just calls
// try_fn and returns false.
func TestIntrCatchUnwindAbort(t *testing.T) {
	p := intrNewProg(t)
	u32 := ty.Types.U32
	tf, cf := p.intrCatchFns(base.NoDef)
	d := p.assign(u32, use_(ci(u32, 0)))
	pd := p.ptrCast(p.addr(d), ty.NewMutPtr(ty.Types.U8))
	r := p.icall("catch_unwind", []*ty.Ty{ty.Types.U8}, ty.Types.Bool, tf, pd, cf)
	p.print("%d %u\n", p.u64(cp(r)), cp(d))
	p.expect("0 42\n", 0)
}

// intrUnwindC raises an exception through generated frames; its
// personality routine (named after rust_eh_personality with -D) handles
// the backend's LSDA format (from backend/unwind_test.go).
const intrUnwindC = `
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <unwind.h>

static const unsigned char *uleb(const unsigned char *p, uint64_t *v) {
	uint64_t r = 0; int s = 0; unsigned char c;
	do { c = *p++; r |= (uint64_t)(c & 0x7f) << s; s += 7; } while (c & 0x80);
	*v = r; return p;
}

_Unwind_Reason_Code PERSONALITY(int version, _Unwind_Action actions, uint64_t cls,
		struct _Unwind_Exception *exc, struct _Unwind_Context *ctx) {
	const unsigned char *p = _Unwind_GetLanguageSpecificData(ctx);
	if (!p) return _URC_CONTINUE_UNWIND;
	int before = 0;
	uintptr_t ip = _Unwind_GetIPInfo(ctx, &before);
	if (!before) ip--;
	uintptr_t start = _Unwind_GetRegionStart(ctx);
	uint64_t v, len;
	p++;
	if (*p++ != 0xff) p = uleb(p, &v);
	p++;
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
	abort();
}

void intr_raise(long x) {
	if (x == 0) return;
	struct _Unwind_Exception *e = calloc(1, sizeof *e);
	e->exception_class = 0x5445535400000000ULL;
	_Unwind_Reason_Code r = _Unwind_RaiseException(e);
	printf("raise failed: %d\n", r);
	exit(3);
}
`

// intrCompileC compiles C source into an object file of the test's
// temporary directory.
func intrCompileC(t *testing.T, src string, flags ...string) string {
	t.Helper()
	dir := t.TempDir()
	c := filepath.Join(dir, "x.c")
	o := filepath.Join(dir, "x.o")
	if err := os.WriteFile(c, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	args := append([]string{"-c", "-O1", "-o", o, c}, flags...)
	if out, err := exec.Command("cc", args...).CombinedOutput(); err != nil {
		t.Fatalf("cc: %v\n%s", err, out)
	}
	return o
}

// TestIntrCatchUnwind: under panic=unwind catch_unwind catches an
// exception raised by a C function below try_fn, calls catch_fn and
// returns true; without an exception it returns false.
func TestIntrCatchUnwind(t *testing.T) {
	p := intrNewProg(t)
	w := p.w
	w.tcx.Sess().Opts.Panic = session.PanicUnwind
	w.extraObjs = append(w.extraObjs, intrCompileC(t, intrUnwindC, "-DPERSONALITY="+mangle.EhPersonalitySymbol()))
	u32 := ty.Types.U32
	raise := w.foreignFn("intr_raise", false, ty.Types.Unit, ty.Types.I64)
	w.mu.Lock()
	w.sigs[raise] = ty.NewFnSig([]*ty.Ty{ty.Types.I64}, ty.Types.Unit, false, ty.Unsafe, ty.AbiCUnwind)
	w.mu.Unlock()
	tf, cf := p.intrCatchFns(raise)
	d := p.assign(u32, use_(ci(u32, 0)))
	pd := p.ptrCast(p.addr(d), ty.NewMutPtr(ty.Types.U8))
	r := p.icall("catch_unwind", []*ty.Ty{ty.Types.U8}, ty.Types.Bool, tf, pd, cf)
	p.print("%d %u\n", p.u64(cp(r)), cp(d))
	p.expect("1 7\n", 0)
}

// TestIntrPanicIntrinsics: assert_* intrinsics are no-ops for valid types
// and call panic_nounwind with rustc's message otherwise.
func TestIntrPanicIntrinsics(t *testing.T) {
	for _, c := range []struct {
		name string
		t    func(*world) *ty.Ty
		msg  string
	}{
		{"assert_zero_valid", func(*world) *ty.Ty { return ty.NewImmRef(ty.Types.U8) }, "attempted to zero-initialize type `&u8`, which is invalid"},
		{"assert_mem_uninitialized_valid", func(*world) *ty.Ty { return ty.Types.Bool }, "attempted to leave type `bool` uninitialized, which is invalid"},
		{"assert_inhabited", func(*world) *ty.Ty { return ty.Types.Never }, "attempted to instantiate uninhabited type `!`"},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := intrNewProg(t)
			w := p.w
			middle.CheckValidityRequirementQuery.ProvideFor(w.tcx, func(tcx *middle.Ctxt, k middle.ValidityRequirementKey) middle.ValidityRequirementResult {
				l, err := tcx.LayoutOf(k.Env, k.Ty)
				if err != nil {
					return middle.ValidityRequirementResult{Err: err}
				}
				ok := !l.IsUninhabited()
				if k.Kind != middle.ValidityInhabited && (k.Ty.Kind() == ty.Ref || k.Ty.Kind() == ty.Bool) {
					ok = false
				}
				return middle.ValidityRequirementResult{OK: ok}
			})
			intrPanicNounwind(w, p.printf)
			unit := ty.Types.Unit
			p.icall("assert_inhabited", []*ty.Ty{ty.Types.U32}, unit)
			p.icall("assert_zero_valid", []*ty.Ty{ty.Types.U32}, unit)
			p.icall("assert_mem_uninitialized_valid", []*ty.Ty{ty.Types.U64}, unit)
			p.print("ok\n")
			p.icall(c.name, []*ty.Ty{c.t(w)}, unit)
			p.print("not reached\n")
			p.expect("ok\npanic: "+c.msg+"\n", 3)
		})
	}
}

// intrPanicNounwind defines the panic_nounwind lang item as
// `fn(msg: &str) -> ! { printf("panic: %.*s\n", msg); exit(3) }`.
func intrPanicNounwind(w *world, printf base.DefId) {
	str := ty.NewImmRef(ty.Types.Str)
	d := w.fnDecl("intr_panic_nounwind", ty.AbiRust, ty.Types.Never, str)
	exit := w.foreignFn("exit", false, ty.Types.Never, ty.Types.I32)
	b := w.body(ty.Types.Never, str)
	bb0, bb1 := b.bb(), b.bb()
	n := b.tmp(ty.Types.Usize)
	b.assign(bb0, pl(n), &mir.UnaryOp{Op: mir.UnPtrMetadata, Operand: cp(b.arg(0))})
	n32 := b.tmp(ty.Types.I32)
	b.assign(bb0, pl(n32), &mir.Cast{Kind: mir.SimpleCast(mir.CastIntToInt), Operand: cp(n), Ty: ty.Types.I32})
	ptr := b.tmp(ty.NewImmPtr(ty.Types.U8))
	b.assign(bb0, pl(ptr), &mir.Cast{Kind: mir.SimpleCast(mir.CastPtrToPtr), Operand: cp(b.arg(0)), Ty: ty.NewImmPtr(ty.Types.U8)})
	b.call(bb0, w.fnOp(printf), pl(b.tmp(ty.Types.I32)), bb1, w.cstr("panic: %.*s\n"), cp(n32), cp(ptr))
	b.term(bb1, &mir.Call{Func: w.fnOp(exit), Args: []mir.Spanned[mir.Operand]{{Node: ci(ty.Types.I32, 3)}}, Destination: pl(b.tmp(ty.Types.Never)), Target: mir.NoBlock, Unwind: mir.UnwindActionUnreachable, CallSource: mir.CallNormal})
	w.define(d, b.finish(d))
	w.setLang(middle.LangItemPanicNounwind, d)
}

// TestIntrMisc: caller_location, black_box, select_unpredictable,
// llvm.x86.sse2.pause, and the diverging intrinsics.
func TestIntrMisc(t *testing.T) {
	p := intrNewProg(t)
	w := p.w
	u32, u64, u128 := ty.Types.U32, ty.Types.U64, ty.Types.U128
	str := ty.NewImmRef(ty.Types.Str)
	locTy := w.structTy("Location", ty.ReprOptions{}, str, u32, u32)
	w.setLang(middle.LangItemPanicLocation, locTy.AdtDef().Did)
	loc := p.icall("caller_location", nil, ty.NewImmRef(locTy))
	p.print("loc %u %u\n", cp(loc, deref, fld(1, u32)), cp(loc, deref, fld(2, u32)))
	bb := p.icall("black_box", []*ty.Ty{u64}, u64, ci(u64, 41))
	p.print("bb %llu\n", cp(bb))
	a3 := ty.NewArrayUsize(u64, 3)
	arr := p.assign(a3, &mir.Aggregate{Kind: &mir.AggregateKind{Kind: mir.AggArray, Ty: u64}, Operands: []mir.Operand{ci(u64, 1), ci(u64, 2), ci(u64, 3)}})
	arr2 := p.assign(a3, &mir.Aggregate{Kind: &mir.AggregateKind{Kind: mir.AggArray, Ty: u64}, Operands: []mir.Operand{ci(u64, 4), ci(u64, 5), ci(u64, 6)}})
	bba := p.icall("black_box", []*ty.Ty{a3}, a3, cp(arr))
	p.icall("black_box", []*ty.Ty{ty.Types.Unit}, ty.Types.Unit, mir.ZeroSizedConstant(ty.Types.Unit, base.Span{}))
	p.print("bba %llu\n", cp(bba, mir.ConstantIndexElem(2, 3, false)))
	c := p.assign(ty.Types.Bool, binop(mir.BinLt, cp(bb), ci(u64, 50)))
	s1 := p.icall("select_unpredictable", []*ty.Ty{u32}, u32, cp(c), ci(u32, 1), ci(u32, 2))
	s2 := p.icall("select_unpredictable", []*ty.Ty{u128}, u128, cp(c), cu128(u128, 5, 6), cu128(u128, 7, 8))
	s3 := p.icall("select_unpredictable", []*ty.Ty{a3}, a3, cbool(false), cp(arr), cp(arr2))
	pairTy := ty.NewTup(u64, u32)
	pv := p.assign(pairTy, &mir.Aggregate{Kind: &mir.AggregateKind{Kind: mir.AggTuple}, Operands: []mir.Operand{ci(u64, 9), ci(u32, 10)}})
	pv2 := p.assign(pairTy, &mir.Aggregate{Kind: &mir.AggregateKind{Kind: mir.AggTuple}, Operands: []mir.Operand{ci(u64, 11), ci(u32, 12)}})
	s4 := p.icall("select_unpredictable", []*ty.Ty{pairTy}, pairTy, cp(c), cp(pv), cp(pv2))
	p.print("sel %u %llu %llu %llu %u\n", cp(s1), p.u64(cp(s2)), cp(s3, mir.ConstantIndexElem(0, 3, false)), cp(s4, fld(0, u64)), cp(s4, fld(1, u32)))
	pause := w.foreignFn("llvm.x86.sse2.pause", false, ty.Types.Unit)
	p.call(w.fnOp(pause), ty.Types.Unit)
	p.print("paused\n")
	p.expect("loc 0 0\nbb 41\nbba 3\nsel 1 6 4 9 10\npaused\n", 0)
}

// TestIntrDiverging: abort_immediate traps (SIGILL), breakpoint raises
// SIGTRAP (stdout is a pipe: printf output before the signal is lost, so
// the programs print nothing).
func TestIntrDiverging(t *testing.T) {
	for _, c := range []struct {
		name string
		code int
	}{{"abort_immediate", 128 + 4}, {"breakpoint", 128 + 5}} {
		t.Run(c.name, func(t *testing.T) {
			p := intrNewProg(t)
			if c.name == "abort_immediate" {
				dest := p.b.tmp(ty.Types.Never)
				p.b.call(p.cur, p.intrinsic(c.name, ty.GenericArgs{}, ty.Types.Never), pl(dest), mir.NoBlock)
				p.cur = p.b.bb()
			} else {
				p.icall(c.name, nil, ty.Types.Unit)
			}
			p.expect("", c.code)
		})
	}
}
