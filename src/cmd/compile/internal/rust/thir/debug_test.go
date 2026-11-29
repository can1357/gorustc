package thir

import (
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/ty"
)

// TestRustcDebug checks the rustc Debug renderings used by
// -Zunpretty=thir-tree against strings rustc prints.
func TestRustcDebug(t *testing.T) {
	def := func(d base.DefId) string { return "D" }
	i32 := ty.NewInt(ty.I32)
	tys := []struct {
		t    *ty.Ty
		want string
	}{
		{ty.NewImmRef(ty.NewArrayUsize(ty.NewParam(0, "T"), 4)), "&'{erased} [T/#0; 4_usize]"},
		{ty.NewRef(ty.NewTup(i32), ty.Mut), "&'{erased} mut (i32,)"},
		{ty.NewFnPtr(ty.NewFnSig([]*ty.Ty{ty.NewTup()}, i32, false, ty.Safe, ty.AbiRustCall)), `extern "RustCall" fn(()) -> i32`},
		{ty.NewFnPtr(ty.NewFnSig([]*ty.Ty{i32}, ty.NewTup(), true, ty.Unsafe, ty.AbiC)), `unsafe extern "C { unwind: false }" fn(i32, ...)`},
		{ty.NewImmPtr(ty.Types.Str), "*const str"},
	}
	for _, c := range tys {
		if got := TyDebug(nil, def, c.t); got != c.want {
			t.Errorf("TyDebug = %q, want %q", got, c.want)
		}
	}
	consts := []struct {
		c    *ty.Const
		want string
	}{
		{ty.NewUsizeConst(3), "3_usize"},
		{ty.NewValueConst(ty.NewInt(ty.I8), ty.LeafValTree(ty.NewScalarInt(base.U128From64(0x7f), 1))), "i8::MAX"},
		{ty.NewValueConst(ty.NewInt(ty.I32), ty.LeafValTree(ty.NewScalarInt(base.U128From64(0xfffffff6), 4))), "-10_i32"},
	}
	for _, c := range consts {
		if got := ConstDebug(nil, def, c.c); got != c.want {
			t.Errorf("ConstDebug = %q, want %q", got, c.want)
		}
	}
	if got := ValTreeDebug(nil, def, ty.LeafValTree(ty.NewScalarInt(base.U128From64(0xfffffff6), 4))); got != "Leaf(0xfffffff6)" {
		t.Errorf("ValTreeDebug = %q", got)
	}
	for _, c := range []struct{ got, want string }{
		{StrDebug("a\"'\t\u0301\u2003é"), `"a\"'\t\u{301}\u{2003}é"`},
		{CharDebug('\''), `'\''`},
		{StrDebug("x\u115f\u200b\U0001F600"), `"x\u{115f}\u{200b}😀"`},
		{CharDebug('"'), `'"'`},
	} {
		if c.got != c.want {
			t.Errorf("got %s, want %s", c.got, c.want)
		}
	}
}
