package collect

import (
	"fmt"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
)

// TestUpvarsMentioned mirrors testdata/attrs/up.rs: each closure captures
// its upvars by reference (8 bytes each), so the closure sizes rustc
// printed (up.out) give the number of upvars.
func TestUpvarsMentioned(t *testing.T) {
	p := newAttrsProg(t, attrsCrate{name: "up"})
	main := p.def(p.root(0), base.DefFn, "main", ``)
	clo := func() base.DefId { return p.def(main, base.DefClosure, "", ``) }
	outer, inner := clo(), clo()
	param, iclo := clo(), clo()
	deep, m, m2 := clo(), clo(), clo()
	shadow, noup := clo(), clo()

	b := newAttrsHB(main)
	a, bb, c := b.bind("a"), b.bind("b"), b.bind("c")
	x, l, a2 := b.bind("x"), b.bind("l"), b.bind("a")
	pin, pi, pm, pdeep, pparam, pouter, pshadow := b.bind("inner"), b.bind("i"), b.bind("m"), b.bind("deep"),
		b.bind("param"), b.bind("outer"), b.bind("shadow")
	pnone := b.bind("none")
	unit := func() *hir.Expr { return b.tup() }
	value := b.block([][2]any{
		{a, unit()}, {bb, unit()}, {c, unit()},
		// let outer = || { let inner = || a + b; inner() };
		{pouter, b.closure(outer, nil, b.block([][2]any{{pin, b.closure(inner, nil, b.tup(b.use(a), b.use(bb)))}}, unit()))},
		// let param = |x| { let i = || x + c; i() };
		{pparam, b.closure(param, []*hir.Pat{x}, b.block([][2]any{{pi, b.closure(iclo, nil, b.tup(b.use(x), b.use(c)))}}, unit()))},
		// let deep = || { let l = 5; let m = || move || a + l; m()() };
		{pdeep, b.closure(deep, nil, b.block([][2]any{{l, unit()},
			{pm, b.closure(m, nil, b.closure(m2, nil, b.tup(b.use(a), b.use(l))))}}, unit()))},
		// let shadow = || { let a = 7; a + b };
		{pshadow, b.closure(shadow, nil, b.block([][2]any{{a2, unit()}}, b.tup(b.use(a2), b.use(bb))))},
		// let none = |y| y;
		{pnone, b.closure(noup, []*hir.Pat{b.bind("y")}, unit())},
	}, unit())
	p.fnItem(main, b, hir.FnHeader{}, nil, value)

	vars := func(d base.DefId) []hir.HirId {
		m := p.tcx.UpvarsMentioned(d)
		if m == nil {
			return nil
		}
		return m.Vars
	}
	ids := func(ps ...*hir.Pat) []hir.HirId {
		var out []hir.HirId
		for _, p := range ps {
			out = append(out, p.HirId)
		}
		return out
	}
	sizes := attrsOutMap(t, "up.out")
	for _, c := range []struct {
		name string
		def  base.DefId
		want []hir.HirId
	}{
		{"outer", outer, ids(a, bb)},
		{"inner", inner, ids(a, bb)},
		{"param", param, ids(c)},
		{"i", iclo, ids(x, c)},
		{"deep", deep, ids(a)},
		{"m", m, ids(a, l)},
		{"m2", m2, ids(a, l)},
		{"shadow", shadow, ids(bb)},
		{"none", noup, nil},
	} {
		got := vars(c.def)
		if fmt.Sprint(got) != fmt.Sprint(c.want) {
			t.Errorf("%s: upvars %v, want %v", c.name, got, c.want)
		}
		if s, ok := sizes[c.name]; ok && s != fmt.Sprint(8*len(got)) {
			t.Errorf("%s: %d upvars, rustc closure size %s", c.name, len(got), s)
		}
	}
	if p.tcx.UpvarsMentioned(main) != nil {
		t.Error("upvars of a fn item")
	}
	if i, ok := p.tcx.UpvarsMentioned(outer).IndexOf(bb.HirId); !ok || i != 1 {
		t.Errorf("IndexOf(b) = %d %v", i, ok)
	}
}
