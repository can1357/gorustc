package layout

import (
	"testing"

	"cmd/compile/internal/rust/base"
)

func u(v uint64) base.Uint128 { return base.U128From64(v) }

func TestNicheReserve(t *testing.T) {
	cases := []struct {
		prim      Primitive
		r         WrappingRange
		count     uint64
		start     base.Uint128
		wantRange WrappingRange
	}{
		// bool: Option<bool> takes 2.
		{IntPrim(I8, false), WrappingRange{u(0), u(1)}, 1, u(2), WrappingRange{u(0), u(2)}},
		// char: Option<char> takes -1 (closest to zero, like WEOF).
		{IntPrim(I32, false), WrappingRange{u(0), u(0x10FFFF)}, 1, u(0xFFFFFFFF), WrappingRange{u(0xFFFFFFFF), u(0x10FFFF)}},
		// non-null pointer: None is 0.
		{PointerPrim, WrappingRange{u(1), u(0).Sub(u(1)).Truncate(64)}, 1, u(0), WrappingRange{u(0), u(0).Sub(u(1)).Truncate(64)}},
		// u8 0..=2 needs 3 more: moves the end.
		{IntPrim(I8, false), WrappingRange{u(0), u(2)}, 3, u(3), WrappingRange{u(0), u(5)}},
	}
	for _, c := range cases {
		n := Niche{Value: c.prim, ValidRange: c.r}
		st, sc, ok := n.Reserve(u(c.count))
		if !ok || st != c.start || sc.ValidRange != c.wantRange {
			t.Errorf("reserve(%v, %d) = %v %v %v", c.r, c.count, st, sc.ValidRange, ok)
		}
	}
	full := Niche{Value: IntPrim(I8, false), ValidRange: FullRange(1)}
	if _, _, ok := full.Reserve(u(1)); ok {
		t.Error("reserve in full range")
	}
}

func TestSmallestRangeContaining(t *testing.T) {
	r, _ := SmallestRangeContaining([]base.Uint128{u(1), u(254)}, 1)
	if r != (WrappingRange{u(254), u(1)}) {
		t.Errorf("got %v", r)
	}
	r, _ = SmallestRangeContaining([]base.Uint128{u(1), u(254)}, 4)
	if r != (WrappingRange{u(1), u(254)}) {
		t.Errorf("got %v", r)
	}
}

func TestTagEncoding(t *testing.T) {
	b := ScalarLayout(InitScalar(IntPrim(I8, false), WrappingRange{u(0), u(1)}))
	// enum { A(bool), B, C, D }: niche variants 1..=3 starting at 2.
	l, err := StructOrEnum(&Repr{}, [][]*LayoutData{{b}, nil, nil, nil}, true, true,
		[]Discriminant{{0, u(0)}, {1, u(1)}, {2, u(2)}, {3, u(3)}}, true)
	if err != nil {
		t.Fatal(err)
	}
	if l.Variants.TagEncoding.Kind != TagNiche || l.Size != 1 {
		t.Fatalf("unexpected layout %s", DebugString(l))
	}
	for v := range 4 {
		tag, ok := l.TagForVariant(v, u(uint64(v)))
		if v == 0 {
			if ok {
				t.Error("untagged variant has a tag")
			}
			if l.VariantForNicheTag(u(1)) != 0 {
				t.Error("decode of valid payload")
			}
			continue
		}
		if !ok || l.VariantForNicheTag(tag) != v {
			t.Errorf("variant %d: tag %v", v, tag)
		}
	}
}
