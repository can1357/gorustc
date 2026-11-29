package codec

import (
	"math"
	"testing"
)

func TestRoundTrip(t *testing.T) {
	var w Writer
	uv := []uint64{0, 1, 127, 128, 300, 1 << 32, math.MaxUint64}
	sv := []int64{0, -1, 1, -64, 64, math.MinInt64, math.MaxInt64}
	for _, x := range uv {
		w.Uvarint(x)
	}
	for _, x := range sv {
		w.Varint(x)
	}
	w.Bool(true)
	w.Bool(false)
	w.Byte(0xab)
	w.U16(0xbeef)
	w.Align(8)
	patch := w.Len()
	w.U32(0)
	w.U64(0x0102030405060708)
	w.String("héllo")
	w.String("")
	w.Blob([]byte{1, 2, 3})
	w.Raw([]byte{9, 9})
	w.PatchU32(patch, 0xdeadbeef)

	r := NewReader(w.Bytes())
	for _, x := range uv {
		if got := r.Uvarint(); got != x {
			t.Fatalf("Uvarint = %d, want %d", got, x)
		}
	}
	for _, x := range sv {
		if got := r.Varint(); got != x {
			t.Fatalf("Varint = %d, want %d", got, x)
		}
	}
	if !r.Bool() || r.Bool() || r.Byte() != 0xab || r.U16() != 0xbeef {
		t.Fatal("scalar mismatch")
	}
	r.Align(8)
	if r.Pos() != patch {
		t.Fatalf("Align: pos %d, want %d", r.Pos(), patch)
	}
	if r.U32() != 0xdeadbeef || r.U64() != 0x0102030405060708 {
		t.Fatal("fixed-width mismatch")
	}
	if s := r.StringView(); s != "héllo" {
		t.Fatalf("StringView = %q", s)
	}
	if s := r.String(); s != "" {
		t.Fatalf("String = %q", s)
	}
	if b := r.Blob(); len(b) != 3 || b[2] != 3 {
		t.Fatalf("Blob = %v", b)
	}
	if b := r.Raw(2); b[0] != 9 || !r.Done() {
		t.Fatalf("Raw = %v, done = %v", b, r.Done())
	}
}

func TestTruncatedInputPanicsWithError(t *testing.T) {
	var w Writer
	w.String("truncated")
	for _, read := range []func(r *Reader){
		func(r *Reader) { _ = r.String() },
		func(r *Reader) { r.Skip(3); _ = r.U64(); _ = r.U64() },
		func(r *Reader) { r.Seek(len(w.Bytes()) - 1); _ = r.Byte(); _ = r.Uvarint() },
	} {
		func() {
			defer func() {
				if _, ok := recover().(*Error); !ok {
					t.Fatal("no *Error panic on truncated input")
				}
			}()
			read(NewReader(w.Bytes()[:len(w.Bytes())-1]))
		}()
	}
}
