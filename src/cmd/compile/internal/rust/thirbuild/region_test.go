package thirbuild

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/thir"
	"cmd/compile/internal/rust/ty"
)

// Temporary-lifetime cases. Each case cNN reproduces function cNN of
// testdata/drops.rs; the drop order real rustc produces for it (recorded in
// testdata/drops{2021,2024}.out, checked by TestDropOrderOracle) decides
// which scope the probed temporary (or variable) must get:
//
//	stmt      dropped at the end of the enclosing statement ("drop t" before "next")
//	remainder lifetime-extended to the end of the block ("next" before "drop t")
//	tail      edition-dependent tail expression scopes
//	cond      dropped right after an if/while condition or guard
//	rescope   edition 2024 `if let` rescoping (dropped before `else`)
//	guard     if-let guard: dropped after the arm body
type regionEnv struct {
	*fb
	dT, dG, dF, dM, dOpt, dId, dSome base.DefId
}

func (r *regionEnv) t() *hir.Expr { return r.call(r.fnPath(r.dT), nil) }

func (r *regionEnv) g(arg *hir.Expr) *hir.Expr { return r.call(r.fnPath(r.dG), nil, arg) }

func (r *regionEnv) f(arg *hir.Expr) *hir.Expr { return r.call(r.fnPath(r.dF), nil, arg) }

func (r *regionEnv) opt(arg *hir.Expr) *hir.Expr { return r.call(r.fnPath(r.dOpt), nil, arg) }

func (r *regionEnv) mark() *hir.Stmt { return r.semi(r.call(r.fnPath(r.dM), nil)) }

func (r *regionEnv) x() *hir.Pat { return r.bind("_x", hir.BindingNone, nil) }

func (r *regionEnv) some(arg *hir.Expr) *hir.Expr {
	return r.call(r.path(hir.DefRes(hir.CtorDefKind(base.CtorOfVariant, base.CtorFn), r.dSome), nil, "Some"), nil, arg)
}

func (r *regionEnv) somePat() *hir.Pat {
	res := hir.DefRes(hir.CtorDefKind(base.CtorOfVariant, base.CtorFn), r.dSome)
	seg := hir.NewPathSegment(base.Ident{Name: "Some"}, r.id(), res)
	return r.pat(&hir.PatTupleStruct{QPath: &hir.QPathResolved{Path: &hir.Path{Res: res, Segments: []*hir.PathSegment{seg}}}, Pats: []*hir.Pat{r.wild(nil)}, DotDot: hir.NoDotDot}, nil)
}

// body wraps statements and a tail into the fn body block expression.
func (r *regionEnv) body(tail *hir.Expr, stmts ...*hir.Stmt) *hir.Expr {
	return r.blockE(nil, tail, stmts...)
}

// probe is what a case checks: the temporary scope of expr, or the
// variable scope of pat; never means "extended to 'static".
type probe struct {
	expr  *hir.Expr
	pat   *hir.Pat
	want  thir.Scope
	never bool
	// in is the nested body (closure) whose tree the probe is in; the
	// fn itself if inBody is nil.
	in     base.DefId
	inBody *hir.Body
}

func nodeOf(id hir.HirId) thir.Scope { return thir.NodeScope(id.Local) }

func remainder(blk *hir.Expr, i int) thir.Scope {
	return thir.RemainderScope(blk.Kind.(*hir.ExprBlock).Block.HirId.Local, uint32(i))
}

type regionCase struct {
	name string
	// only restricts the case to one edition (0: both).
	only  base.Edition
	build func(r *regionEnv, ed base.Edition) (value *hir.Expr, p []probe)
}

// letNext builds `{ let _x = init; m("next"); }` and probes probeExpr
// against the let's remainder scope (extended) or the let statement.
func letNext(r *regionEnv, init *hir.Expr, probeExpr *hir.Expr, extended bool) (*hir.Expr, []probe) {
	let := r.let(r.x(), init)
	body := r.body(nil, let, r.mark())
	want := nodeOf(let.HirId)
	if extended {
		want = remainder(body, 0)
	}
	return body, []probe{{expr: probeExpr, want: want}}
}

var regionCases = []regionCase{
	{"c01", 0, func(r *regionEnv, _ base.Edition) (*hir.Expr, []probe) {
		tmp := r.t()
		s := r.semi(r.g(r.ref(tmp)))
		return r.body(nil, s, r.mark()), []probe{{expr: tmp, want: nodeOf(s.HirId)}}
	}},
	{"c02", 0, func(r *regionEnv, _ base.Edition) (*hir.Expr, []probe) {
		tmp := r.t()
		return letNext(r, r.g(r.ref(tmp)), tmp, false)
	}},
	{"c03", 0, func(r *regionEnv, _ base.Edition) (*hir.Expr, []probe) {
		tmp := r.t()
		return letNext(r, r.ref(tmp), tmp, true)
	}},
	{"c04", 0, func(r *regionEnv, _ base.Edition) (*hir.Expr, []probe) {
		tmp := r.t()
		return letNext(r, r.tup(nil, r.ref(tmp)), tmp, true)
	}},
	{"c05", 0, func(r *regionEnv, _ base.Edition) (*hir.Expr, []probe) {
		tmp := r.t()
		res := hir.DefRes(hir.Kind(base.DefStruct), r.dT)
		seg := hir.NewPathSegment(base.Ident{Name: "S"}, r.id(), res)
		fld := &hir.ExprField{HirId: r.id(), Ident: base.Ident{Name: "a"}, Expr: r.ref(tmp)}
		st := r.ex(&hir.ExprStruct{QPath: &hir.QPathResolved{Path: &hir.Path{Res: res, Segments: []*hir.PathSegment{seg}}}, Fields: []*hir.ExprField{fld}}, nil)
		return letNext(r, st, tmp, true)
	}},
	{"c06", 0, func(r *regionEnv, _ base.Edition) (*hir.Expr, []probe) {
		tmp := r.t()
		return letNext(r, r.arr(nil, r.ref(tmp)), tmp, true)
	}},
	{"c07", 0, func(r *regionEnv, _ base.Edition) (*hir.Expr, []probe) {
		tmp := r.t()
		return letNext(r, r.some(r.ref(tmp)), tmp, true)
	}},
	{"c08", 0, func(r *regionEnv, _ base.Edition) (*hir.Expr, []probe) {
		tmp := r.t()
		return letNext(r, r.blockE(nil, r.ref(tmp)), tmp, true)
	}},
	{"c09", 0, func(r *regionEnv, _ base.Edition) (*hir.Expr, []probe) {
		t1, t2 := r.t(), r.t()
		init := r.ifE(r.boolLit(true), r.blockE(nil, r.ref(t1)), r.blockE(nil, r.ref(t2)), nil)
		v, p := letNext(r, init, t1, true)
		return v, append(p, probe{expr: t2, want: p[0].want})
	}},
	{"c10", 0, func(r *regionEnv, _ base.Edition) (*hir.Expr, []probe) {
		tmp := r.t()
		m := r.matchE(r.lit(0, nil), nil, r.arm(r.wild(nil), nil, r.ref(tmp)))
		return letNext(r, m, tmp, true)
	}},
	{"c11", 0, func(r *regionEnv, _ base.Edition) (*hir.Expr, []probe) {
		tmp := r.t() // tw()
		return letNext(r, r.ref(r.field(tmp, "field", 0, nil)), tmp, true)
	}},
	{"c12", 0, func(r *regionEnv, _ base.Edition) (*hir.Expr, []probe) {
		tmp := r.t()
		idCall := r.call(r.fnPath(r.dId), nil, r.ref(tmp))
		v, p := letNext(r, r.ref(r.deref(idCall, nil)), tmp, false)
		// The call result itself is extended (ET chain), its argument not.
		return v, append(p, probe{expr: idCall, want: remainder(v, 0)})
	}},
	{"c13", 0, func(r *regionEnv, _ base.Edition) (*hir.Expr, []probe) {
		tmp := r.t()
		let := r.let(r.bind("_x", hir.BindingRef, nil), tmp)
		body := r.body(nil, let, r.mark())
		return body, []probe{{expr: tmp, want: remainder(body, 0)}}
	}},
	{"c14", 0, func(r *regionEnv, _ base.Edition) (*hir.Expr, []probe) {
		tupE := r.tup(nil, r.t(), r.lit(1, nil))
		pat := r.pat(&hir.PatTuple{Pats: []*hir.Pat{r.bind("_x", hir.BindingRef, nil), r.wild(nil)}, DotDot: hir.NoDotDot}, nil)
		let := r.let(pat, tupE)
		body := r.body(nil, let, r.mark())
		return body, []probe{{expr: tupE, want: remainder(body, 0)}}
	}},
	{"c15", 0, func(r *regionEnv, _ base.Edition) (*hir.Expr, []probe) {
		tmp := r.t()
		mc := r.ex(&hir.ExprMethodCall{Segment: hir.NewPathSegment(base.Ident{Name: "len"}, r.id(), hir.ErrRes), Receiver: tmp}, nil)
		return letNext(r, mc, tmp, false)
	}},
	{"c16", 0, func(r *regionEnv, ed base.Edition) (*hir.Expr, []probe) {
		tmp := r.t()
		tail := r.g(r.ref(tmp))
		body := r.body(tail, r.let(r.bind("_l", hir.BindingNone, nil), r.t()))
		// 2021: the tail's temporaries outlive the block's locals (they
		// live in the fn body's node scope); 2024: dropped before them.
		want := nodeOf(body.HirId)
		if ed >= base.Edition2024 {
			want = nodeOf(tail.HirId)
		}
		return body, []probe{{expr: tmp, want: want}}
	}},
	{"c17", 0, func(r *regionEnv, ed base.Edition) (*hir.Expr, []probe) {
		tmp := r.t()
		tail := r.g(r.ref(tmp))
		inner := r.blockE(nil, tail, r.let(r.bind("_l", hir.BindingNone, nil), r.t()))
		let := r.let(r.x(), inner)
		body := r.body(nil, let, r.mark())
		want := nodeOf(let.HirId)
		if ed >= base.Edition2024 {
			want = nodeOf(tail.HirId)
		}
		return body, []probe{{expr: tmp, want: want}}
	}},
	{"c18", 0, func(r *regionEnv, _ base.Edition) (*hir.Expr, []probe) {
		tmp := r.t()
		cond := r.f(r.ref(tmp))
		s := r.exprStmt(r.ifE(cond, r.blockE(nil, nil, r.mark()), nil, nil))
		return r.body(nil, s), []probe{{expr: tmp, want: nodeOf(cond.HirId)}}
	}},
	{"c19", 0, func(r *regionEnv, ed base.Edition) (*hir.Expr, []probe) {
		tmp := r.t()
		then := r.blockE(nil, nil, r.mark())
		ifE := r.ifE(r.letE(r.somePat(), r.opt(r.ref(tmp))), then, r.blockE(nil, nil, r.mark()), nil)
		s := r.exprStmt(ifE)
		want := nodeOf(s.HirId)
		if ed >= base.Edition2024 {
			want = thir.MakeScope(then.HirId.Local, thir.ScopeIfThenRescope)
		}
		return r.body(nil, s, r.mark()), []probe{{expr: tmp, want: want}}
	}},
	{"c20", 0, func(r *regionEnv, _ base.Edition) (*hir.Expr, []probe) {
		// while f(&t()) { .. } lowers to loop { if DropTemps(cond) {..} else { break } }.
		tmp := r.t()
		cond := r.f(r.ref(tmp))
		brk := r.ex(&hir.ExprBreak{}, nil)
		loopBlk := r.block(nil, nil)
		ifE := r.ifE(r.ex(&hir.ExprDropTemps{Expr: cond}, nil), r.blockE(nil, nil, r.mark()), r.blockE(nil, brk), nil)
		loopBlk.Expr = ifE
		loop := r.ex(&hir.ExprLoop{Body: loopBlk, Source: hir.LoopWhile}, nil)
		brk.Kind.(*hir.ExprBreak).Dest.TargetId = loop.HirId
		return r.body(nil, r.exprStmt(loop)), []probe{{expr: tmp, want: nodeOf(cond.HirId)}}
	}},
	{"c21", 0, func(r *regionEnv, _ base.Edition) (*hir.Expr, []probe) {
		tmp := r.t()
		s := r.exprStmt(r.matchE(r.g(r.ref(tmp)), nil, r.arm(r.wild(nil), nil, r.call(r.fnPath(r.dM), nil))))
		return r.body(nil, s, r.mark()), []probe{{expr: tmp, want: nodeOf(s.HirId)}}
	}},
	{"c22", 0, func(r *regionEnv, _ base.Edition) (*hir.Expr, []probe) {
		tmp := r.t()
		guard := r.f(r.ref(tmp))
		s := r.exprStmt(r.matchE(r.lit(0, nil), nil, r.arm(r.wild(nil), guard, r.call(r.fnPath(r.dM), nil)), r.arm(r.wild(nil), nil, r.blockE(nil, nil))))
		return r.body(nil, s, r.mark()), []probe{{expr: tmp, want: nodeOf(guard.HirId)}}
	}},
	{"c23", 0, func(r *regionEnv, _ base.Edition) (*hir.Expr, []probe) {
		tmp := r.t()
		a := r.arm(r.wild(nil), r.letE(r.somePat(), r.opt(r.ref(tmp))), r.call(r.fnPath(r.dM), nil))
		s := r.exprStmt(r.matchE(r.lit(0, nil), nil, a, r.arm(r.wild(nil), nil, r.blockE(nil, nil))))
		return r.body(nil, s, r.mark()), []probe{{expr: tmp, want: thir.MakeScope(a.HirId.Local, thir.ScopeMatchGuard)}}
	}},
	{"c24", 0, func(r *regionEnv, _ base.Edition) (*hir.Expr, []probe) {
		tmp := r.t()
		lhs := r.f(r.ref(tmp))
		s := r.semi(r.binary(hir.BinAnd, lhs, r.blockE(nil, r.boolLit(true), r.mark()), nil))
		return r.body(nil, s, r.mark()), []probe{{expr: tmp, want: nodeOf(lhs.HirId)}}
	}},
	{"c25", base.Edition2024, func(r *regionEnv, _ base.Edition) (*hir.Expr, []probe) {
		t1, t2 := r.t(), r.t()
		lhs := r.f(r.ref(t1))
		cond := r.binary(hir.BinAnd, lhs, r.letE(r.somePat(), r.opt(r.ref(t2))), nil)
		then := r.blockE(nil, nil, r.mark())
		s := r.exprStmt(r.ifE(cond, then, nil, nil))
		return r.body(nil, s, r.mark()), []probe{
			{expr: t1, want: nodeOf(lhs.HirId)},
			{expr: t2, want: thir.MakeScope(then.HirId.Local, thir.ScopeIfThenRescope)},
		}
	}},
	{"c26", 0, func(r *regionEnv, _ base.Edition) (*hir.Expr, []probe) {
		// let _p = pin!(t()) is let _p = { super let mut pinned = t(); Pin::new_unchecked(&mut pinned) }.
		pinned := r.bind("pinned", hir.BindingMut, nil)
		inner := r.blockE(nil, r.g(r.refMut(r.local(pinned))), r.superLet(pinned, r.t()))
		let := r.let(r.bind("_p", hir.BindingNone, nil), inner)
		body := r.body(nil, let, r.mark())
		return body, []probe{{pat: pinned, want: remainder(body, 0)}}
	}},
	{"c27", 0, func(r *regionEnv, _ base.Edition) (*hir.Expr, []probe) {
		pinned := r.bind("pinned", hir.BindingMut, nil)
		inner := r.blockE(nil, r.g(r.refMut(r.local(pinned))), r.superLet(pinned, r.t()))
		s := r.semi(r.g(r.deref(inner, nil)))
		return r.body(nil, s, r.mark()), []probe{{pat: pinned, want: nodeOf(s.HirId)}}
	}},
	{"c28", 0, func(r *regionEnv, _ base.Edition) (*hir.Expr, []probe) {
		tmp := r.t()
		return letNext(r, r.cast(r.ref(tmp), nil), tmp, true)
	}},
	{"c29", 0, func(r *regionEnv, _ base.Edition) (*hir.Expr, []probe) {
		clo := r.p.def(r.def, base.DefClosure, ty.DefPathData{Kind: ty.DPClosure})
		tmp := r.t()
		cval := r.g(r.ref(tmp))
		cbody := &hir.Body{Value: cval}
		r.bodies[cval.HirId.Local] = cbody
		cl := r.ex(&hir.Closure{DefId: clo, FnDecl: &hir.FnDecl{Splatted: -1}, Body: hir.BodyId{HirId: cval.HirId}}, nil)
		middle.LocalDefIdToHirIdQuery.ProvideFor(r.p.tcx, func(*middle.Ctxt, base.DefId) hir.HirId { return cl.HirId })
		c := r.bind("c", hir.BindingNone, nil)
		body := r.body(nil, r.let(c, cl), r.semi(r.call(r.local(c), nil)), r.mark())
		// A closure body is a root scope of its own, in a tree of its own.
		return body, []probe{{expr: tmp, want: nodeOf(cval.HirId), in: clo, inBody: cbody}}
	}},
	{"c30", 0, func(r *regionEnv, _ base.Edition) (*hir.Expr, []probe) {
		x := r.bind("x", hir.BindingMut, nil)
		tmp := r.t()
		s := r.semi(r.ex(&hir.ExprAssign{Lhs: r.local(x), Rhs: r.g(r.ref(tmp))}, nil))
		return r.body(nil, r.let(x, r.lit(0, nil)), s, r.mark()), []probe{{expr: tmp, want: nodeOf(s.HirId)}}
	}},
	{"c31", 0, func(r *regionEnv, _ base.Edition) (*hir.Expr, []probe) {
		tmp := r.t()
		els := r.block(nil, r.ex(&hir.ExprRet{}, nil))
		let := r.letElse(r.somePat(), r.opt(r.ref(tmp)), els)
		return r.body(nil, let, r.mark()), []probe{{expr: tmp, want: nodeOf(let.HirId)}}
	}},
	{"c32", 0, func(r *regionEnv, _ base.Edition) (*hir.Expr, []probe) {
		blk := r.blockE(nil, r.t())
		return letNext(r, r.ref(blk), blk, true)
	}},
	{"c33", 0, func(r *regionEnv, ed base.Edition) (*hir.Expr, []probe) {
		tmp := r.t()
		then := r.blockE(nil, nil, r.mark())
		s := r.exprStmt(r.ifE(r.letE(r.somePat(), r.opt(r.ref(tmp))), then, nil, nil))
		want := nodeOf(s.HirId)
		if ed >= base.Edition2024 {
			want = thir.MakeScope(then.HirId.Local, thir.ScopeIfThenRescope)
		}
		return r.body(nil, s, r.mark()), []probe{{expr: tmp, want: want}}
	}},
	{"c34", 0, func(r *regionEnv, _ base.Edition) (*hir.Expr, []probe) {
		tmp := r.t()
		inner := r.blockE(nil, r.ref(tmp), r.let(r.bind("_l", hir.BindingNone, nil), r.t()))
		return letNext(r, inner, tmp, true)
	}},
	{"c35", 0, func(r *regionEnv, _ base.Edition) (*hir.Expr, []probe) {
		tmp := r.t()
		lhs := r.f(r.ref(tmp))
		s := r.semi(r.binary(hir.BinOr, lhs, r.blockE(nil, r.boolLit(true), r.mark()), nil))
		return r.body(nil, s, r.mark()), []probe{{expr: tmp, want: nodeOf(lhs.HirId)}}
	}},
	{"c36", 0, func(r *regionEnv, _ base.Edition) (*hir.Expr, []probe) {
		tmp := r.t()
		brk := r.ex(&hir.ExprBreak{Value: r.g(r.ref(tmp))}, nil)
		bs := r.semi(brk)
		loop := r.ex(&hir.ExprLoop{Body: r.block(nil, nil, bs)}, nil)
		brk.Kind.(*hir.ExprBreak).Dest.TargetId = loop.HirId
		v, _ := letNext(r, loop, tmp, false)
		return v, []probe{{expr: tmp, want: nodeOf(bs.HirId)}}
	}},
}

func newRegionEnv(p *prog, name string, ed base.Edition) *regionEnv {
	r := &regionEnv{fb: p.fn(name, ed)}
	mk := func(n string) base.DefId { d, _ := p.fnDef(n, nil, ty.Types.Unit); return d }
	r.dT, r.dG, r.dF, r.dM, r.dOpt, r.dId = mk(name+"_t"), mk(name+"_g"), mk(name+"_f"), mk(name+"_m"), mk(name+"_opt"), mk(name+"_id")
	r.dSome = p.tcx.CreateDef(r.dT, ty.DefPathData{Kind: ty.DPCtor}, middle.DefData{Kind: base.DefCtor, CtorOf: base.CtorOfVariant, CtorKind: base.CtorFn})
	return r
}

func TestTemporaryScopes(t *testing.T) {
	checks := 0
	for _, ed := range []base.Edition{base.Edition2021, base.Edition2024} {
		for _, c := range regionCases {
			if c.only != 0 && c.only != ed {
				continue
			}
			p := newProg(t)
			r := newRegionEnv(p, c.name, ed)
			value, probes := c.build(r, ed)
			r.finish(nil, value, nil)
			tree := p.tcx.RegionScopeTree(r.def)
			if tree.RootBody != value.HirId {
				t.Fatalf("%s: root body %v", c.name, tree.RootBody)
			}
			for i, pr := range probes {
				checks++
				tree := tree
				if pr.inBody != nil {
					tree = new(middle.ScopeTree)
					new(scopeResolver).resolve(p.tcx, pr.in, pr.inBody, tree)
					if got, ok := tree.OptEnclScope(thir.MakeScope(pr.inBody.Value.HirId.Local, thir.ScopeCallSite)); !ok || got.LocalId == pr.inBody.Value.HirId.Local {
						t.Errorf("%s: closure call site parent %v %v", c.name, got, ok)
					}
				}
				var got thir.Scope
				ok := true
				if pr.pat != nil {
					got, ok = tree.VarScope(pr.pat.HirId.Local)
				} else {
					got, ok = tree.TemporaryScope(pr.expr.HirId.Local)
				}
				switch {
				case pr.never && ok:
					t.Errorf("%s/%v probe %d: got %v, want never dropped", c.name, ed, i, got)
				case !pr.never && (!ok || got != pr.want):
					t.Errorf("%s/%v probe %d: got %v (%v), want %v", c.name, ed, i, got, ok, pr.want)
				}
			}
		}
	}
	if checks < 60 {
		t.Errorf("only %d checks", checks)
	}
}

// TestConstBodyExtension: `const C: &D = &D("c");` extends the temporary
// to 'static (it is never dropped); `const C2: i32 = g(&t());` drops it in
// the body's destruction scope.
func TestConstBodyExtension(t *testing.T) {
	p := newProg(t)
	r := &regionEnv{fb: p.body(p.item(base.DefConst, "C"), base.Edition2024)}
	d, _ := p.fnDef("t", nil, ty.Types.Unit)
	r.dT = d
	tmp := r.t()
	r.typed(tmp.HirId, ty.Types.Unit)
	val := r.ref(tmp)
	r.finishConst(val)
	tree := p.tcx.RegionScopeTree(r.def)
	if _, ok := tree.TemporaryScope(tmp.HirId.Local); ok {
		t.Errorf("const temporary should never be dropped")
	}

	r2 := &regionEnv{fb: p.body(p.item(base.DefConst, "C2"), base.Edition2024)}
	g, _ := p.fnDef("g", nil, ty.Types.I32)
	r2.dT, r2.dG = d, g
	tmp2 := r2.t()
	val2 := r2.g(r2.ref(tmp2))
	r2.typed(val2.HirId, ty.Types.I32)
	r2.finishConst(val2)
	tree2 := p.tcx.RegionScopeTree(r2.def)
	if s, ok := tree2.TemporaryScope(tmp2.HirId.Local); !ok || s != nodeOf(val2.HirId) {
		t.Errorf("const call temporary scope %v %v", s, ok)
	}
}

// TestRegionTreeShape checks the scopes the resolver creates for a fn body
// with a parameter, a let and a tail, against rustc's structure.
func TestRegionTreeShape(t *testing.T) {
	p := newProg(t)
	r := newRegionEnv(p, "shape", base.Edition2021)
	param := r.bind("a", hir.BindingNone, nil)
	x := r.bind("x", hir.BindingNone, nil)
	let := r.let(x, r.lit(1, nil))
	tail := r.local(x)
	body := r.body(tail, let)
	r.finish([]*hir.Param{{HirId: r.id(), Pat: param}}, body, ty.NewFnSig([]*ty.Ty{ty.Types.I32}, ty.Types.Unit, false, ty.Safe, ty.AbiRust))
	tree := p.tcx.RegionScopeTree(r.def)
	blk := body.Kind.(*hir.ExprBlock).Block.HirId.Local
	bid := body.HirId.Local
	want := []struct{ child, parent thir.Scope }{
		{thir.MakeScope(bid, thir.ScopeArguments), thir.MakeScope(bid, thir.ScopeCallSite)},
		{thir.MakeScope(bid, thir.ScopeDestruction), thir.MakeScope(bid, thir.ScopeArguments)},
		{thir.NodeScope(bid), thir.MakeScope(bid, thir.ScopeDestruction)},
		{thir.NodeScope(blk), thir.NodeScope(bid)},
		{thir.RemainderScope(blk, 0), thir.NodeScope(blk)},
		{thir.MakeScope(let.HirId.Local, thir.ScopeDestruction), thir.RemainderScope(blk, 0)},
		{thir.NodeScope(tail.HirId.Local), thir.RemainderScope(blk, 0)},
	}
	for _, w := range want {
		if got, ok := tree.OptEnclScope(w.child); !ok || got != w.parent {
			t.Errorf("parent of %v = %v, want %v", w.child, got, w.parent)
		}
	}
	if s, ok := tree.VarScope(param.HirId.Local); !ok || s != thir.MakeScope(bid, thir.ScopeArguments) {
		t.Errorf("param var scope %v", s)
	}
	if s, ok := tree.VarScope(x.HirId.Local); !ok || s != thir.RemainderScope(blk, 0) {
		t.Errorf("let var scope %v", s)
	}
	// The tree is not memoized: it is freed with the THIR.
	if p.tcx.RegionScopeTree(r.def) == tree {
		t.Error("tree memoized")
	}
}

// TestDropOrderOracle recompiles testdata/drops.rs with the real toolchain
// (when available) and checks that the recorded drop orders, on which the
// expectations of TestTemporaryScopes are based, are still what rustc
// produces.
func TestDropOrderOracle(t *testing.T) {
	if testing.Short() {
		t.Skip("short")
	}
	home, _ := os.UserHomeDir()
	rustc := filepath.Join(home, ".rustup/toolchains/nightly-2026-11-08-x86_64-unknown-linux-gnu/bin/rustc")
	if _, err := os.Stat(rustc); err != nil {
		t.Skip("reference rustc not installed")
	}
	src, err := os.ReadFile("testdata/drops.rs")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for _, ed := range []string{"2021", "2024"} {
		text := string(src)
		if ed == "2021" {
			// Let chains need edition 2024.
			var keep []string
			for _, l := range strings.Split(text, "\n") {
				if !strings.HasPrefix(l, "fn c25") {
					keep = append(keep, strings.Replace(l, " c25,", "", 1))
				}
			}
			text = strings.Join(keep, "\n")
		}
		file := filepath.Join(dir, "drops"+ed+".rs")
		if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		bin := filepath.Join(dir, "drops"+ed)
		if out, err := exec.Command(rustc, "--edition", ed, "-o", bin, file).CombinedOutput(); err != nil {
			t.Fatalf("rustc --edition %s: %v\n%s", ed, err, out)
		}
		got, err := exec.Command(bin).Output()
		if err != nil {
			t.Fatal(err)
		}
		want, err := os.ReadFile("testdata/drops" + ed + ".out")
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != string(want) {
			t.Errorf("edition %s drop order changed:\n%s", ed, got)
		}
	}
}
