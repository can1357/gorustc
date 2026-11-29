package consteval

import (
	"bufio"
	"math/big"
	"os"
	"strings"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/ty"
)

// TestOpsThroughMIR evaluates the rustc-generated operator/cast/intrinsic
// table (testdata/numeric.txt) as `const` items built from MIR: every
// (kind, op, type) combination at least once plus a stride sample.

var tyByName = map[string]*ty.Ty{
	"bool": ty.Types.Bool, "char": ty.Types.Char,
	"i8": ty.Types.I8, "i16": ty.Types.I16, "i32": ty.Types.I32, "i64": ty.Types.I64, "i128": ty.Types.I128, "isize": ty.Types.Isize,
	"u8": ty.Types.U8, "u16": ty.Types.U16, "u32": ty.Types.U32, "u64": ty.Types.U64, "u128": ty.Types.U128, "usize": ty.Types.Usize,
	"f16": ty.Types.F16, "f32": ty.Types.F32, "f64": ty.Types.F64, "f128": ty.Types.F128,
}

var mirBinOpByName = func() map[string]mir.BinOp {
	m := map[string]mir.BinOp{}
	for op := mir.BinAdd; op <= mir.BinOffset; op++ {
		m[op.Name()] = op
	}
	return m
}()

func tblBits(t *testing.T, s string) base.Uint128 {
	switch s {
	case "true":
		return base.U128From64(1)
	case "false":
		return base.Uint128{}
	}
	b, ok := new(big.Int).SetString(s, 0)
	if !ok {
		t.Fatalf("bad value %q", s)
	}
	return base.U128FromBig(b)
}

func TestOpsThroughMIR(t *testing.T) {
	f, err := os.Open("testdata/numeric.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	e := newTestEnv(t)
	intrs := map[string]base.DefId{}
	seen := map[string]bool{}
	sc := bufio.NewScanner(f)
	n, ran := 0, 0
	stride := 23
	if testing.Short() {
		stride = 199
	}
	for sc.Scan() {
		line := sc.Text()
		if line == "" || line[0] == '#' {
			continue
		}
		w := strings.Fields(line)
		n++
		combo := w[0] + " " + w[1] + " " + w[2]
		if w[0] == "cast" {
			combo += " " + w[3]
		}
		if seen[combo] && n%stride != 0 {
			continue
		}
		seen[combo] = true
		ran++
		var resTy *ty.Ty
		var want []base.Uint128
		var d base.DefId
		switch w[0] {
		case "bin":
			op := mirBinOpByName[w[1]]
			lt, rt := tyByName[w[2]], tyByName[w[4]]
			resTy = tyByName[w[6]]
			want = []base.Uint128{tblBits(t, w[7])}
			body := e.newBodyHelper(op, lt, rt, resTy, tblBits(t, w[3]), tblBits(t, w[5]))
			if op.IsOverflowing() {
				want = append(want, tblBits(t, w[8]))
			}
			d = body
		case "un":
			op := mir.UnNot
			if w[1] == "Neg" {
				op = mir.UnNeg
			}
			typ := tyByName[w[2]]
			resTy = typ
			want = []base.Uint128{tblBits(t, w[4])}
			var b *fb
			d, b = e.newConst(typ)
			b.block(ret(), asg(pl(0), un(op, cbits(tblBits(t, w[3]), typ))))
			b.done()
		case "cast":
			st, dt := tyByName[w[1]], tyByName[w[3]]
			resTy = dt
			want = []base.Uint128{tblBits(t, w[4])}
			k := mir.CastIntToInt
			switch {
			case st.IsFloatingPoint() && dt.IsFloatingPoint():
				k = mir.CastFloatToFloat
			case st.IsFloatingPoint():
				k = mir.CastFloatToInt
			case dt.IsFloatingPoint():
				k = mir.CastIntToFloat
			}
			var b *fb
			d, b = e.newConst(dt)
			b.block(ret(), asg(pl(0), cast(k, cbits(tblBits(t, w[2]), st), dt)))
			b.done()
		case "intr":
			name := w[1]
			typ := tyByName[w[2]]
			nargs := len(w) - 5
			resTy = tyByName[w[len(w)-2]]
			want = []base.Uint128{tblBits(t, w[len(w)-1])}
			var ops []mir.Operand
			var argTys []*ty.Ty
			for i := range nargs {
				at := typ
				if i == nargs-1 && (strings.HasPrefix(name, "rotate_") || strings.HasPrefix(name, "unchecked_funnel_")) {
					at = ty.Types.U32
				}
				argTys = append(argTys, at)
				ops = append(ops, cbits(tblBits(t, w[3+i]), at))
			}
			iname := name
			if typ.IsFloatingPoint() {
				switch name {
				case "copysign", "minimum", "maximum":
					iname = name + typ.FloatTy().Name()
				case "minimum_number_nsz", "maximum_number_nsz":
					iname = name + "_" + typ.FloatTy().Name()
				}
			}
			key := iname + " " + typ.String()
			idef, ok := intrs[key]
			if !ok {
				idef = e.newIntrinsic(iname, 1, resTy, argTys...)
				intrs[key] = idef
			}
			var b *fb
			d, b = e.newConst(resTy)
			b.block(call(fnOperand(idef, ty.TypeArg(typ)), pl(0), 1, ops...))
			b.block(ret())
			b.done()
		default:
			t.Fatalf("bad line %q", line)
		}
		if len(want) == 2 {
			_, a := e.evalAlloc(d)
			lay, _ := e.tcx.LayoutOf(ty.FullyMonomorphized, ty.NewTup(resTy, ty.Types.Bool))
			o0, o1 := uint64(lay.Fields.Offset(0)), uint64(lay.Fields.Offset(1))
			got0 := leBits(a.Bytes[o0 : o0+uint64(sizeOf(resTy))])
			got1 := leBits(a.Bytes[o1 : o1+1])
			if got0 != want[0] || got1 != want[1] {
				t.Errorf("%s: got (%v, %v), want (%v, %v)", line, got0, got1, want[0], want[1])
			}
			continue
		}
		if got := intOf(t, e.eval(d)); got != want[0] {
			t.Errorf("%s: got %#x, want %#x", line, got.Big(), want[0].Big())
		}
	}
	if ran < 80 {
		t.Fatalf("only %d evaluations", ran)
	}
	t.Logf("%d of %d table cases evaluated through MIR", ran, n)
}

// newBodyHelper builds `const C: res = op(a, b)`.
func (e *testEnv) newBodyHelper(op mir.BinOp, lt, rt, res *ty.Ty, a, b base.Uint128) base.DefId {
	rty := res
	if op.IsOverflowing() {
		rty = ty.NewTup(res, ty.Types.Bool)
	}
	d, f := e.newConst(rty)
	f.block(ret(), asg(pl(0), bin(op, cbits(a, lt), cbits(b, rt))))
	f.done()
	return d
}

func leBits(b []byte) base.Uint128 {
	var v base.Uint128
	for i := len(b) - 1; i >= 0; i-- {
		v = v.Shl(8).Or(base.U128From64(uint64(b[i])))
	}
	return v
}
