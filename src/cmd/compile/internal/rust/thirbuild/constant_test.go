package thirbuild

import (
	"math"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/thir"
	"cmd/compile/internal/rust/ty"
)

func TestParseFloatIntoScalar(t *testing.T) {
	u := func(lo uint64) base.Uint128 { return base.U128From64(lo) }
	cases := []struct {
		text string
		fty  ty.FloatTy
		neg  bool
		want base.Uint128
	}{
		{"1.5", ty.F64, false, u(math.Float64bits(1.5))},
		{"1_000.25", ty.F64, true, u(math.Float64bits(-1000.25))},
		{"0.1", ty.F32, false, u(uint64(math.Float32bits(0.1)))},
		{"1e40", ty.F32, false, u(uint64(math.Float32bits(float32(math.Inf(1)))))},
		{"1.0", ty.F16, false, u(0x3c00)},
		{"65504", ty.F16, false, u(0x7bff)},
		{"65520", ty.F16, false, u(0x7c00)}, // rounds to infinity
		{"0.1", ty.F16, false, u(0x2e66)},
		{"5.96e-8", ty.F16, false, u(0x0001)}, // smallest subnormal
		{"2.5", ty.F16, true, u(0xc100)},
		{"1.0", ty.F128, false, base.Uint128{Hi: 0x3fff000000000000}},
		{"0.1", ty.F128, false, base.Uint128{Hi: 0x3ffb999999999999, Lo: 0x999999999999999a}},
		{"0", ty.F128, true, base.Uint128{Hi: 0x8000000000000000}},
	}
	for _, c := range cases {
		got, ok := ParseFloatIntoScalar(c.text, c.fty, c.neg)
		if !ok || got.Data() != c.want {
			t.Errorf("ParseFloatIntoScalar(%q, %v, %v) = %v, want %v", c.text, c.fty, c.neg, got.Data(), c.want)
		}
	}
	if _, ok := ParseFloatIntoScalar("1.0.0", ty.F64, false); ok {
		t.Error("malformed float accepted")
	}
}

func TestLitToConst(t *testing.T) {
	p := newProg(t)
	intLit := func(v uint64, k hir.LitIntKind, it hir.IntTy, ut hir.UintTy) *hir.Lit {
		return &hir.Lit{Kind: hir.LitInt, Int: base.U128From64(v), IntType: hir.LitIntType{Kind: k, Int: it, Uint: ut}}
	}
	cases := []struct {
		name     string
		lit      *hir.Lit
		expected *ty.Ty
		neg      bool
		wantTy   *ty.Ty
		wantLeaf base.Uint128
		ok       bool
	}{
		{"neg i8 suffix", intLit(128, hir.LitIntSigned, hir.I8, 0), nil, true, ty.Types.I8, base.U128From64(0x80), true},
		{"unsuffixed u16 truncates", intLit(0x1_0001, hir.LitIntUnsuffixed, 0, 0), ty.Types.U16, false, ty.Types.U16, base.U128From64(1), true},
		{"unsuffixed neg i32", intLit(1, hir.LitIntUnsuffixed, 0, 0), ty.Types.I32, true, ty.Types.I32, base.U128From64(0xffffffff), true},
		{"neg unsigned rejected", intLit(1, hir.LitIntUnsigned, 0, hir.U8), nil, true, nil, base.Uint128{}, false},
		{"isize width", intLit(1, hir.LitIntSigned, hir.Isize, 0), nil, true, ty.Types.Isize, base.U128From64(math.MaxUint64), true},
		{"bool", &hir.Lit{Kind: hir.LitBool, Bool: true}, nil, false, ty.Types.Bool, base.U128From64(1), true},
		{"char", &hir.Lit{Kind: hir.LitChar, Char: 'é'}, nil, false, ty.Types.Char, base.U128From64(0xe9), true},
		{"byte", &hir.Lit{Kind: hir.LitByte, Byte: 'a'}, nil, false, ty.Types.U8, base.U128From64('a'), true},
		{"unsuffixed float", &hir.Lit{Kind: hir.LitFloat, Str: "2.0"}, ty.Types.F32, true, ty.Types.F32, base.U128From64(uint64(math.Float32bits(-2))), true},
	}
	for _, c := range cases {
		vt, got, ok := LitToConst(p.tcx, c.lit, c.expected, c.neg, false)
		if ok != c.ok {
			t.Errorf("%s: ok = %v", c.name, ok)
			continue
		}
		if !ok {
			continue
		}
		if got != c.wantTy || vt.Leaf().Data() != c.wantLeaf {
			t.Errorf("%s: got %v %v, want %v %v", c.name, got, vt.Leaf().Data(), c.wantTy, c.wantLeaf)
		}
	}
	// Strings and byte strings are branches of u8 leaves.
	vt, got, _ := LitToConst(p.tcx, &hir.Lit{Kind: hir.LitStr, Str: "hé"}, nil, false, false)
	if got != ty.Types.StaticStr || len(vt.Branch()) != 3 {
		t.Errorf("str literal: %v %d", got, len(vt.Branch()))
	}
	slice := ty.NewImmRef(ty.Types.U8Slice)
	if _, got, _ := LitToConst(p.tcx, &hir.Lit{Kind: hir.LitByteStr, Str: "ab"}, slice, false, false); got != slice {
		t.Errorf("byte string against &[u8]: %v", got)
	}
	if _, got, _ := LitToConst(p.tcx, &hir.Lit{Kind: hir.LitByteStr, Str: "ab"}, nil, false, false); got != ty.NewArrayUsize(ty.Types.U8, 2) {
		t.Errorf("byte string: %v", got)
	}
	if _, _, ok := LitToConst(p.tcx, &hir.Lit{Kind: hir.LitCStr, Str: "a\x00"}, nil, false, false); ok {
		t.Error("C string without the CStr lang item")
	}
}

// TestValtreeToPat expands constants of aggregate types as const_to_pat
// does.
func TestValtreeToPat(t *testing.T) {
	w := newWorld(t)
	c := &cx{tcx: w.p.tcx}
	leaf := func(v uint64, size uint8, t *ty.Ty) *ty.Const {
		return ty.NewValueConst(t, ty.LeafValTree(ty.NewScalarInt(base.U128From64(v), size)))
	}
	// E::A(3)
	enumVt := ty.BranchValTree(leaf(0, 4, ty.Types.U32), leaf(3, 4, w.i32))
	p := c.valtreeToPat(hir.InvalidHirId, base.Span{}, w.eTy, enumVt)
	v, ok := p.Kind.(*thir.PatVariant)
	if !ok || v.VariantIndex != 0 || len(v.Subpatterns) != 1 {
		t.Fatalf("enum constant: %#v", p.Kind)
	}
	if k, ok := v.Subpatterns[0].Pattern.Kind.(*thir.PatConstant); !ok || k.Value != leaf(3, 4, w.i32) {
		t.Errorf("enum field: %#v", v.Subpatterns[0].Pattern.Kind)
	}
	// &[1u8, 2u8] as a reference to an array.
	arr := ty.NewArrayUsize(w.u8, 2)
	p = c.valtreeToPat(hir.InvalidHirId, base.Span{}, ty.NewImmRef(arr), ty.BranchValTree(leaf(1, 1, w.u8), leaf(2, 1, w.u8)))
	d, ok := p.Kind.(*thir.PatDeref)
	if !ok {
		t.Fatalf("reference constant: %#v", p.Kind)
	}
	if a, ok := d.Subpattern.Kind.(*thir.PatArray); !ok || len(a.Prefix) != 2 {
		t.Errorf("array constant: %#v", d.Subpattern.Kind)
	}
	// (true, 'x') as a tuple leaf.
	tup := ty.NewTup(ty.Types.Bool, ty.Types.Char)
	p = c.valtreeToPat(hir.InvalidHirId, base.Span{}, tup, ty.BranchValTree(leaf(1, 1, ty.Types.Bool), leaf('x', 4, ty.Types.Char)))
	if l, ok := p.Kind.(*thir.PatLeaf); !ok || len(l.Subpatterns) != 2 || l.Subpatterns[1].Field != 1 {
		t.Errorf("tuple constant: %#v", p.Kind)
	}
	if !isNaN(ty.NewScalarInt(base.U128From64(0x7fc00000), 4), ty.F32) || isNaN(ty.NewScalarInt(base.U128From64(0x7f800000), 4), ty.F32) {
		t.Error("isNaN")
	}
}
