package typeck

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/ty"
)

// Region classes: rustc skips the reborrow `&*x` when coercing a shared
// reference x to the reference type it already has, but it compares the
// types including regions (coerce_to_ref: `coerced_a == a`, where
// coerced_a carries the target's region), so the reborrow is only skipped
// when the target's region is the very region of x. Types are
// region-erased here; the identity of the outermost region of a
// reference is tracked instead as a class derived from the lifetimes
// written in HIR (hir.TyRef.Lifetime):
//
//   - static: `'static` (string literals, constants and statics, and
//     `&'static` written in signatures, fields and let annotations);
//   - named `'a`: a lifetime parameter of the enclosing fn item's
//     signature (or its impl);
//   - anonymous #i: the i-th elided/`'_` reference lifetime of the
//     enclosing fn item's inputs (an elided output lifetime resolves to
//     the `&self` lifetime or the single input lifetime, rustc's elision
//     rules);
//   - variable #n: the region (variable) of an expected type that is
//     also the coercion target (let annotations, arguments, fields, tuple
//     elements): a block/if/match/loop checked against it has that region,
//     so coercing it to the target is no reborrow, while its branches
//     (literals, other references) still reborrow;
//   - fresh: anything else — a region variable in rustc (borrows, call
//     results, instantiated signatures and fields, closures), never equal
//     to another region.
//
// Classes flow from by-value reference parameters and literals (sources)
// and from the return type, let annotations, `'static` parameters of
// callees and `'static` fields (targets). They propagate through hard
// expectations, as rustc reuses the expected type, regions included, as
// the coercion target of blocks, ifs, matches, loops, arrays and tuple
// fields; a block/if/match/loop checked with a classed expectation has
// that class itself. Lifetimes hidden in paths (`Foo<'_>`) are not seen,
// which only matters for elision in signatures that use them.
type regionClass struct {
	kind regionClassKind
	// name is the lifetime of a named class.
	name string
	// idx is the input position of an anonymous class.
	idx int32
}

type regionClassKind uint8

const (
	rcFresh regionClassKind = iota
	rcStatic
	rcNamed
	rcAnon
	// rcVar is one region variable of rustc: the region of an expected
	// type that is also the coercion target, shared by the compound
	// expressions checked against it.
	rcVar
)

var (
	regionFresh  = regionClass{}
	regionStatic = regionClass{kind: rcStatic}
)

// isFresh reports a class that is equal to no other.
func (rc regionClass) isFresh() bool { return rc.kind == rcFresh }

// sameRegion reports whether a borrow with class target of a reference
// with class src has the same region, making the reborrow a no-op.
func sameRegion(src, target regionClass) bool { return !src.isFresh() && src == target }

// refLifetimeClass is the class of a reference lifetime written in a fn
// signature; anonIdx numbers elided and `'_` lifetimes.
func refLifetimeClass(lt hir.RefLifetime, anonIdx int32) regionClass {
	switch lt.Kind {
	case hir.RefLtStatic:
		return regionStatic
	case hir.RefLtNamed:
		return regionClass{kind: rcNamed, name: lt.Name.Name}
	}
	return regionClass{kind: rcAnon, idx: anonIdx}
}

// annotationRegionClass is the class of the outermost reference of a type
// written outside a signature (let annotations, fields, callee
// parameters seen from a call): only `'static` and, within the fn, its
// named lifetimes keep their identity; elided ones are fresh.
func annotationRegionClass(t *hir.Ty, namedOK bool) regionClass {
	if t == nil {
		return regionFresh
	}
	r, ok := t.Kind.(*hir.TyRef)
	if !ok {
		return regionFresh
	}
	switch r.Lifetime.Kind {
	case hir.RefLtStatic:
		return regionStatic
	case hir.RefLtNamed:
		if namedOK {
			return regionClass{kind: rcNamed, name: r.Lifetime.Name.Name}
		}
	}
	return regionFresh
}

// refCollector lists the reference types of a HIR type in pre-order.
type refCollector struct {
	hir.VisitorBase
	refs []*hir.TyRef
}

func (c *refCollector) VisitTy(t *hir.Ty) {
	if r, ok := t.Kind.(*hir.TyRef); ok {
		c.refs = append(c.refs, r)
	}
	hir.WalkTy(c, t)
}

func collectRefs(t *hir.Ty) []*hir.TyRef {
	c := &refCollector{}
	c.Self = c
	c.VisitTy(t)
	return c.refs
}

// sigRegionClasses returns the class of the outermost reference of each
// input of a fn item's declaration (fresh for non-references) and the
// class of its output's references.
func sigRegionClasses(decl *hir.FnDecl) (params []regionClass, out regionClass) {
	params = make([]regionClass, len(decl.Inputs))
	var all []regionClass
	var anon int32
	for i, in := range decl.Inputs {
		for j, r := range collectRefs(in) {
			rc := refLifetimeClass(r.Lifetime, anon)
			if r.Lifetime.Kind == hir.RefLtElided || r.Lifetime.Kind == hir.RefLtUnderscore {
				anon++
			}
			all = append(all, rc)
			if outer, ok := in.Kind.(*hir.TyRef); ok && j == 0 && outer == r {
				params[i] = rc
			}
		}
	}
	if decl.Output.Ty == nil {
		return params, regionFresh
	}
	outRefs := collectRefs(decl.Output.Ty)
	if len(outRefs) == 0 {
		return params, regionFresh
	}
	switch lt := outRefs[0].Lifetime; lt.Kind {
	case hir.RefLtStatic:
		return params, regionStatic
	case hir.RefLtNamed:
		return params, regionClass{kind: rcNamed, name: lt.Name.Name}
	}
	// Elision: the `&self` lifetime, else the only input lifetime.
	switch {
	case (decl.ImplicitSelf == hir.ImplicitSelfRefImm || decl.ImplicitSelf == hir.ImplicitSelfRefMut) && len(params) > 0:
		return params, params[0]
	case len(all) == 1:
		return params, all[0]
	}
	return params, regionFresh
}

// asyncFnReturnRegionClass is the class of the return type of the
// coroutine of an `async fn` (or gen fn): the fn's declared output, whose
// `'static` and named lifetimes keep their identity (its parameters are
// locals of the coroutine, so elided output lifetimes do not).
func asyncFnReturnRegionClass(tcx *middle.Ctxt, coroutine base.DefId) regionClass {
	decl := hir.NodeFnDecl(tcx.HirNode(tcx.LocalDefIdToHirId(tcx.Parent(coroutine))))
	if decl == nil {
		return regionFresh
	}
	_, out := sigRegionClasses(decl)
	if out.kind == rcAnon {
		return regionFresh
	}
	return out
}

// exprRegionClass returns the region class of the outermost reference of
// expr's type.
func (fcx *FnCtxt) exprRegionClass(expr *hir.Expr) regionClass {
	if expr == nil {
		return regionFresh
	}
	switch k := expr.Kind.(type) {
	case *hir.ExprLit:
		switch k.Lit.Kind {
		case hir.LitStr, hir.LitByteStr, hir.LitCStr:
			return regionStatic
		}
	case *hir.ExprPath:
		r := fcx.results.QPathRes(k.QPath, expr.HirId)
		switch {
		case r.Kind == hir.ResLocal:
			for _, p := range fcx.sigParams {
				if p.id == r.LocalHirId() {
					return p.rc
				}
			}
		case r.IsDef(base.DefConst), r.IsDef(base.DefAssocConst), r.IsDef(base.DefStatic):
			return regionStatic
		}
	case *hir.ExprBlock, *hir.ExprIf, *hir.ExprMatch, *hir.ExprLoop:
		if i := int(expr.HirId.Local); i < len(fcx.exprRegionClassIdx) {
			if j := fcx.exprRegionClassIdx[i]; j != 0 {
				return fcx.exprRegionClasses[j-1]
			}
		}
	case *hir.ExprCall:
		// A callee returning `&'static T` keeps `'static` (it is not
		// instantiated).
		if p, ok := k.Fn.Kind.(*hir.ExprPath); ok {
			if r := fcx.results.QPathRes(p.QPath, k.Fn.HirId); r.Kind == hir.ResDef {
				return fcx.calleeReturnRegionClass(r.DefId)
			}
		}
	case *hir.ExprMethodCall:
		if d, ok := fcx.results.TypeDependentDefId(expr.HirId); ok {
			return fcx.calleeReturnRegionClass(d)
		}
	}
	return regionFresh
}

// calleeReturnRegionClass is static if fn def's declared return type is a
// `&'static` reference, fresh otherwise.
func (fcx *FnCtxt) calleeReturnRegionClass(def base.DefId) regionClass {
	tcx := fcx.tcx
	switch tcx.DefKind(def) {
	case base.DefFn, base.DefAssocFn:
	default:
		return regionFresh
	}
	if decl := hir.NodeFnDecl(tcx.HirNode(tcx.LocalDefIdToHirId(def))); decl != nil && decl.Output.Ty != nil {
		if rc := annotationRegionClass(decl.Output.Ty, false); rc == regionStatic {
			return rc
		}
	}
	return regionFresh
}

// recordExprRegionClass records the class of a block/if/match/loop: the
// merged class of the CoerceMany its value came from (completed last).
func (fcx *FnCtxt) recordExprRegionClass(expr *hir.Expr, _ Expectation) {
	rc, ok := fcx.completedRC, fcx.hasCompletedRC
	fcx.hasCompletedRC = false
	if !ok || rc.isFresh() {
		return
	}
	switch expr.Kind.(type) {
	case *hir.ExprBlock, *hir.ExprIf, *hir.ExprMatch, *hir.ExprLoop:
		i := int(expr.HirId.Local)
		if i >= len(fcx.exprRegionClassIdx) {
			fcx.exprRegionClassIdx = append(fcx.exprRegionClassIdx, make([]int32, max(i+1, len(fcx.locals))-len(fcx.exprRegionClassIdx))...)
		}
		fcx.exprRegionClasses = append(fcx.exprRegionClasses, rc)
		fcx.exprRegionClassIdx[i] = int32(len(fcx.exprRegionClasses))
	}
}

// sigParam is a by-value binding of a fn item parameter whose type is a
// reference, with the class of that reference.
type sigParam struct {
	id hir.HirId
	rc regionClass
}

// initSigRegionClasses records the parameter classes of a fn item body
// and returns the class of its return type.
func (fcx *FnCtxt) initSigRegionClasses(decl *hir.FnDecl, body *hir.Body) regionClass {
	params, out := sigRegionClasses(decl)
	for i, p := range body.Params {
		if i >= len(params) || params[i].isFresh() {
			continue
		}
		if b, ok := p.Pat.Kind.(*hir.PatBinding); ok && b.Sub == nil && b.Mode.ByRef == hir.ByRefNo {
			fcx.sigParams = append(fcx.sigParams, sigParam{p.Pat.HirId, params[i]})
		}
	}
	return out
}

// calleeParamRegionClasses returns the classes of the parameters of the
// callee def (a fn or a constructor) as seen from a call: `'static` references keep their class,
// everything else is instantiated with fresh regions. nil if the callee
// has no HIR declaration.
func (fcx *FnCtxt) calleeParamRegionClasses(def base.DefId) []regionClass {
	tcx := fcx.tcx
	switch tcx.DefKind(def) {
	case base.DefFn, base.DefAssocFn:
	case base.DefCtor:
		// A constructor's parameters are the fields.
		parent := tcx.Parent(def)
		var v *ty.VariantDef
		if tcx.DefKind(parent) == base.DefVariant {
			v = tcx.AdtDef(tcx.Parent(parent)).VariantWithId(parent)
		} else {
			v = tcx.AdtDef(parent).NonEnumVariant()
		}
		var out []regionClass // allocated at the first non-fresh class
		for i := range v.Fields {
			if rc := fcx.fieldRegionClass(v.Fields[i].Did, false); !rc.isFresh() {
				if out == nil {
					out = make([]regionClass, len(v.Fields))
				}
				out[i] = rc
			}
		}
		return out
	default:
		return nil
	}
	decl := hir.NodeFnDecl(tcx.HirNode(tcx.LocalDefIdToHirId(def)))
	if decl == nil {
		return nil
	}
	var out []regionClass // allocated at the first non-fresh class
	for i, in := range decl.Inputs {
		if rc := annotationRegionClass(in, false); !rc.isFresh() {
			if out == nil {
				out = make([]regionClass, len(decl.Inputs))
			}
			out[i] = rc
		}
	}
	return out
}

// fieldRegionClass is the class of a field's declared reference type as
// seen from a struct expression. Through a `Self` path the struct's
// lifetime arguments are the impl's own lifetimes, which keep their
// identity; HIR does not keep generic lifetime parameters, so the impl is
// assumed to name them like the struct (`impl<'a> S<'a>`). Other paths
// instantiate them with region variables.
func (fcx *FnCtxt) fieldRegionClass(field base.DefId, selfPath bool) regionClass {
	tcx := fcx.tcx
	if f, ok := tcx.HirNode(tcx.LocalDefIdToHirId(field)).(*hir.FieldDef); ok {
		return annotationRegionClass(f.Ty, selfPath)
	}
	return regionFresh
}

// structPathIsSelf reports whether a struct expression's path is `Self`
// (or `Self::Variant`) of an impl.
func (fcx *FnCtxt) structPathIsSelf(expr *hir.Expr) bool {
	s, ok := expr.Kind.(*hir.ExprStruct)
	if !ok {
		return false
	}
	q, ok := s.QPath.(*hir.QPathResolved)
	if !ok || q.QSelf != nil || len(q.Path.Segments) == 0 {
		return false
	}
	return q.Path.Segments[0].Ident.Name == "Self"
}

// glbRegionClass is the class of the greatest lower bound of two regions:
// either one if they are the same or the other is `'static`, a new region
// variable otherwise.
func (fcx *FnCtxt) glbRegionClass(a, b regionClass) regionClass {
	switch {
	case sameRegion(a, b), b == regionStatic:
		return a
	case a == regionStatic:
		return b
	}
	return fcx.regionVarClass(regionFresh)
}

// regionVarClass returns rc, or a new region variable class if rc is
// fresh.
func (fcx *FnCtxt) regionVarClass(rc regionClass) regionClass {
	if !rc.isFresh() {
		return rc
	}
	fcx.regionVars++
	return regionClass{kind: rcVar, idx: fcx.regionVars}
}

// checkExprCoercibleToTypeRC is checkExprCoercibleToType for a target of
// region class rc (a fresh class becomes a region variable shared by the
// expectation and the coercion target).
func (fcx *FnCtxt) checkExprCoercibleToTypeRC(expr *hir.Expr, expected *ty.Ty, rc regionClass) *ty.Ty {
	rc = fcx.regionVarClass(rc)
	t := fcx.checkExprWithExpectation(expr, expectHasTypeRC(expected, rc))
	prev := fcx.coerceTargetRC
	fcx.coerceTargetRC = rc
	t = fcx.demandCoerce(expr, t, expected, nil, false)
	fcx.coerceTargetRC = prev
	return t
}
