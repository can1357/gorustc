package consteval

import (
	"bufio"
	"math/big"
	"os"
	"strconv"
	"strings"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/ty"
)

// numType describes a scalar type name of numeric.txt.
type numType struct {
	size   uint8
	signed bool
	float  bool
	fty    ty.FloatTy
}

func parseNumType(t *testing.T, s string) numType {
	switch s {
	case "i8", "u8":
		return numType{size: 1, signed: s[0] == 'i'}
	case "i16", "u16":
		return numType{size: 2, signed: s[0] == 'i'}
	case "i32", "u32":
		return numType{size: 4, signed: s[0] == 'i'}
	case "i64", "u64", "isize", "usize":
		return numType{size: 8, signed: s[0] == 'i'}
	case "i128", "u128":
		return numType{size: 16, signed: s[0] == 'i'}
	case "f16":
		return numType{size: 2, float: true, fty: ty.F16}
	case "f128":
		return numType{size: 16, float: true, fty: ty.F128}
	case "f32":
		return numType{size: 4, float: true, fty: ty.F32}
	case "f64":
		return numType{size: 8, float: true, fty: ty.F64}
	case "bool", "char":
		return numType{size: map[string]uint8{"bool": 1, "char": 4}[s]}
	}
	t.Fatalf("unknown type %q", s)
	return numType{}
}

func parseBits(t *testing.T, s string, size uint8) ty.ScalarInt {
	switch s {
	case "true":
		return ty.ScalarIntFromBool(true)
	case "false":
		return ty.ScalarIntFromBool(false)
	}
	b, ok := new(big.Int).SetString(strings.TrimPrefix(s, "0x"), 16)
	if !ok || !strings.HasPrefix(s, "0x") {
		t.Fatalf("bad bits %q", s)
	}
	return ty.NewScalarInt(base.U128FromBig(b), size)
}

func binOpByName(t *testing.T, name string) mir.BinOp {
	for op := mir.BinAdd; op <= mir.BinOffset; op++ {
		if op.Name() == name {
			return op
		}
	}
	t.Fatalf("unknown BinOp %q", name)
	return 0
}

// TestNumericTable checks every line of the rustc-generated oracle table.
func TestNumericTable(t *testing.T) {
	f, err := os.Open("testdata/numeric.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	lineNo, cases, fails := 0, 0, 0
	for sc.Scan() {
		lineNo++
		line := sc.Text()
		if i := strings.IndexByte(line, '#'); i >= 0 {
			line = line[:i]
		}
		fl := strings.Fields(line)
		if len(fl) == 0 {
			continue
		}
		cases++
		got, want := numericCase(t, fl)
		if got != want {
			fails++
			if fails <= 30 {
				t.Errorf("line %d: %s: got %s, want %s", lineNo, sc.Text(), got, want)
			}
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	if cases < 100 {
		t.Fatalf("only %d cases", cases)
	}
	if fails > 0 {
		t.Errorf("%d of %d cases failed", fails, cases)
	}
}

// numericCase evaluates one table line and returns the got/want renderings.
func numericCase(t *testing.T, fl []string) (got, want string) {
	hex := func(s ty.ScalarInt) string { return "0x" + s.Data().Big().Text(16) }
	norm := func(s string) string {
		if s == "true" || s == "false" {
			return s
		}
		b, _ := new(big.Int).SetString(strings.TrimPrefix(s, "0x"), 16)
		return "0x" + b.Text(16)
	}
	boolStr := func(s ty.ScalarInt) string { return strconv.FormatBool(!s.Data().IsZero()) }
	switch fl[0] {
	case "bin":
		op := binOpByName(t, fl[1])
		lt, rt, rest := parseNumType(t, fl[2]), parseNumType(t, fl[4]), parseNumType(t, fl[6])
		l, r := parseBits(t, fl[3], lt.size), parseBits(t, fl[5], rt.size)
		var res ty.ScalarInt
		var ovf bool
		if lt.float {
			res = binaryFloatOp(op, lt.fty, l, r)
		} else {
			var ub string
			res, ovf, ub = binaryIntOp(op, l, lt.signed, r, rt.signed)
			if ub != "" {
				return "ub " + ub, fl[7]
			}
		}
		if fl[6] == "bool" {
			got = boolStr(res)
		} else {
			got = hex(res)
			if res.Size() != rest.size {
				got += " size " + strconv.Itoa(int(res.Size()))
			}
		}
		want = norm(fl[7])
		if len(fl) > 8 {
			got += " " + strconv.FormatBool(ovf)
			want += " " + fl[8]
		}
		return got, want
	case "un":
		nt := parseNumType(t, fl[2])
		v := parseBits(t, fl[3], nt.size)
		var res ty.ScalarInt
		if nt.float {
			res = negFloat(nt.fty, v)
		} else {
			op := mir.UnNot
			if fl[1] == "Neg" {
				op = mir.UnNeg
			}
			res = unaryIntOp(op, v, nt.signed)
		}
		return hex(res), norm(fl[4])
	case "cast":
		st, dt := parseNumType(t, fl[1]), parseNumType(t, fl[3])
		v := parseBits(t, fl[2], st.size)
		var res ty.ScalarInt
		switch {
		case st.float && dt.float:
			res = castFloatToFloat(v, st.fty, dt.fty)
		case st.float:
			res = castFloatToInt(v, st.fty, dt.size, dt.signed)
		case dt.float:
			res = castIntToFloat(v, st.signed, dt.fty)
		default:
			res = castIntToInt(v, st.signed, dt.size)
		}
		if res.Size() != dt.size {
			return "size " + strconv.Itoa(int(res.Size())), "size " + strconv.Itoa(int(dt.size))
		}
		return hex(res), norm(fl[4])
	case "intr":
		name := fl[1]
		nt := parseNumType(t, fl[2])
		args := fl[3 : len(fl)-2]
		rt := parseNumType(t, fl[len(fl)-2])
		want = norm(fl[len(fl)-1])
		arg := func(i int) ty.ScalarInt { return parseBits(t, args[i], nt.size) }
		u32 := func(i int) uint32 { return uint32(parseBits(t, args[i], 4).Data().Lo) }
		var res ty.ScalarInt
		var ub string
		switch name {
		case "ctpop", "ctlz", "cttz", "ctlz_nonzero", "cttz_nonzero", "bswap", "bitreverse":
			res = numericIntrinsic(name, arg(0), nt.signed)
		case "saturating_add":
			res = saturatingArith(mir.BinAdd, arg(0), arg(1), nt.signed)
		case "saturating_sub":
			res = saturatingArith(mir.BinSub, arg(0), arg(1), nt.signed)
		case "rotate_left", "rotate_right":
			res = rotateIntrinsic(name == "rotate_left", arg(0), u32(1))
		case "unchecked_funnel_shl", "unchecked_funnel_shr":
			res, ub = funnelShift(name == "unchecked_funnel_shl", arg(0), arg(1), u32(2))
		case "exact_div":
			res, ub = exactDiv(arg(0), arg(1), nt.signed)
		default:
			fargs := make([]ty.ScalarInt, len(args))
			for i := range args {
				fargs[i] = arg(i)
			}
			var ok bool
			res, ok = floatIntrinsic(name, nt.fty, fargs...)
			if !ok {
				t.Fatalf("unknown intrinsic %q", name)
			}
		}
		if ub != "" {
			return "ub " + ub, want
		}
		got = hex(res)
		if res.Size() != rt.size {
			got += " size " + strconv.Itoa(int(res.Size()))
		}
		return got, want
	}
	t.Fatalf("unknown table line kind %q", fl[0])
	return "", ""
}

func si(v int64, size uint8) ty.ScalarInt { return ty.NewScalarInt(base.U128FromI64(v), size) }

// TestNumericUB checks the UB results of integer arithmetic.
func TestNumericUB(t *testing.T) {
	cases := []struct {
		op     mir.BinOp
		l      ty.ScalarInt
		lSign  bool
		r      ty.ScalarInt
		rSign  bool
		wantUB string
	}{
		{mir.BinDiv, si(5, 4), true, si(0, 4), true, "dividing by zero"},
		{mir.BinRem, si(5, 1), false, si(0, 1), false, "calculating the remainder with a divisor of zero"},
		{mir.BinDiv, si(-128, 1), true, si(-1, 1), true, "overflow in signed division (dividing MIN by -1)"},
		{mir.BinRem, si(-1<<63, 8), true, si(-1, 8), true, "overflow in signed remainder (dividing MIN by -1)"},
		{mir.BinRem, ty.NewScalarInt(base.Uint128{Hi: 1 << 63}, 16), true, si(-1, 16), true, "overflow in signed remainder (dividing MIN by -1)"},
		{mir.BinAddUnchecked, si(127, 1), true, si(1, 1), true, "arithmetic overflow in `unchecked_add`"},
		{mir.BinSubUnchecked, si(0, 4), false, si(1, 4), false, "arithmetic overflow in `unchecked_sub`"},
		{mir.BinMulUnchecked, si(1<<62, 8), true, si(2, 8), true, "arithmetic overflow in `unchecked_mul`"},
		{mir.BinMulUnchecked, ty.NewScalarInt(base.Uint128{Hi: 1}, 16), false, ty.NewScalarInt(base.Uint128{Hi: 1}, 16), false, "arithmetic overflow in `unchecked_mul`"},
		{mir.BinShlUnchecked, si(1, 4), false, si(40, 4), false, "overflowing shift by 40 in `unchecked_shl`"},
		{mir.BinShrUnchecked, si(1, 2), true, si(-1, 4), true, "overflowing shift by -1 in `unchecked_shr`"},
		{mir.BinShlUnchecked, si(1, 1), true, si(7, 16), false, ""},
		{mir.BinAddUnchecked, si(126, 1), true, si(1, 1), true, ""},
		{mir.BinMulUnchecked, si(-1<<62, 8), true, si(2, 8), true, ""},
	}
	for _, c := range cases {
		_, _, ub := binaryIntOp(c.op, c.l, c.lSign, c.r, c.rSign)
		if ub != c.wantUB {
			t.Errorf("%s %v %v: ub %q, want %q", c.op.Name(), c.l.Data(), c.r.Data(), ub, c.wantUB)
		}
	}

	if _, ub := exactDiv(si(7, 4), si(2, 4), true); ub != "exact_div: 7 cannot be divided by 2 without remainder" {
		t.Errorf("exact_div remainder: %q", ub)
	}
	if _, ub := exactDiv(si(-128, 1), si(-1, 1), true); ub != "overflow in signed remainder (dividing MIN by -1)" {
		t.Errorf("exact_div MIN/-1: %q", ub)
	}
	if _, ub := exactDiv(si(4, 2), si(0, 2), false); ub != "calculating the remainder with a divisor of zero" {
		t.Errorf("exact_div by zero: %q", ub)
	}
	if _, ub := funnelShift(true, si(1, 4), si(2, 4), 32); ub != "overflowing shift by 32 in left funnel shift" {
		t.Errorf("funnel shl: %q", ub)
	}
	if _, ub := funnelShift(false, si(1, 16), si(2, 16), 128); ub != "overflowing shift by 128 in right funnel shift" {
		t.Errorf("funnel shr: %q", ub)
	}
}

// TestNumericBitOpsAllWidths checks the sign-bit float operations on f16 and f128.
func TestNumericBitOpsAllWidths(t *testing.T) {
	one16 := ty.NewScalarInt(base.U128From64(0x3c00), 2)
	if got := negFloat(ty.F16, one16).Data().Lo; got != 0xbc00 {
		t.Errorf("neg f16: %#x", got)
	}
	one128 := ty.NewScalarInt(base.Uint128{Hi: 0x3fff << 48}, 16)
	neg := negFloat(ty.F128, one128)
	if neg.Data() != (base.Uint128{Hi: 0xbfff << 48}) {
		t.Errorf("neg f128: %v", neg.Data())
	}
	if r, _ := floatIntrinsic("fabs", ty.F128, neg); r != one128 {
		t.Errorf("fabs f128: %v", r.Data())
	}
	if r, _ := floatIntrinsic("copysign", ty.F16, one16, ty.NewScalarInt(base.U128From64(0x8000), 2)); r.Data().Lo != 0xbc00 {
		t.Errorf("copysign f16: %v", r.Data())
	}
	if _, ok := floatIntrinsic("sqrt", ty.F32, one16); ok {
		t.Errorf("unknown float intrinsic accepted")
	}
}

// TestNumericBoolChar checks bool and char operators.
func TestNumericBoolChar(t *testing.T) {
	if !binaryBoolOp(mir.BinLt, false, true) || binaryBoolOp(mir.BinGt, false, true) || !binaryBoolOp(mir.BinBitXor, true, false) {
		t.Errorf("bool ops")
	}
	if binaryCharOp(mir.BinCmp, 'a', 'b').Data().Lo != 0xff || binaryCharOp(mir.BinGe, 'b', 'b').Data().Lo != 1 {
		t.Errorf("char ops")
	}
}
