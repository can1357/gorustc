package mirxform

import (
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/session"
)

// TestTrivialConst checks rustc's trivial_const recognition: a literal,
// a const naming another trivial const, and a non-trivial body.
func TestTrivialConst(t *testing.T) {
	w := newWorld(t, session.PanicAbort)
	a := w.constItem("A", "usize")
	b := w.constItem("B", "usize")
	c := w.constItem("C", "usize")
	built := map[base.DefId]string{
		a: `const A: usize = {
    let mut _0: usize;
    bb0: {
        _0 = const 7_usize;
        return;
    }
}`,
		b: `const B: usize = {
    let mut _0: usize;
    bb0: {
        _0 = const A;
        return;
    }
}`,
		c: `const C: usize = {
    let mut _0: usize;
    let mut _1: (usize, bool);
    bb0: {
        _1 = AddWithOverflow(const 1_usize, const 2_usize);
        assert(!move (_1.1: bool), "attempt to compute ` + "`{} + {}`" + `, which would overflow", const 1_usize, const 2_usize) -> [success: bb1, unwind unreachable];
    }
    bb1: {
        _0 = move (_1.0: usize);
        return;
    }
}`,
	}
	middle.MirBuiltQuery.ProvideFor(w.tcx, func(_ *middle.Ctxt, d base.DefId) *mir.Steal[mir.Body] {
		return mir.NewSteal(w.parseMirBody(built[d]))
	})
	middle.OpaqueTypesDefinedByQuery.ProvideFor(w.tcx, func(*middle.Ctxt, base.DefId) []base.DefId { return nil })
	for _, d := range []base.DefId{a, b} {
		v, ty, ok := trivialConst(w.tcx, d)
		if !ok || ty.String() != "usize" {
			t.Fatalf("%v: not trivial", d)
		}
		if bits, ok := mir.ValConst(v, ty).TryToBits(8); !ok || bits.Lo != 7 {
			t.Errorf("%v: value %v", d, v)
		}
	}
	if _, _, ok := trivialConst(w.tcx, c); ok {
		t.Errorf("C is trivial")
	}
}
