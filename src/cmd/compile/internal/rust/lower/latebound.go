package lower

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/syntax"
)

// HIR erases lifetimes, but generics_of must still count an item's
// early-bound lifetime parameters. This file computes that count from the
// AST: rustc's is_late_bound_map for fns, and for impls the fresh
// parameters rustc's lowering creates for elided lifetimes in the header.

// lifetimeNames is a set of lifetime names (`'a`).
type lifetimeNames map[string]bool

// explicitLifetimeParams returns the names of g's lifetime parameters.
func explicitLifetimeParams(g *syntax.Generics) []string {
	var out []string
	for _, p := range g.Params {
		if _, ok := p.Kind.(*syntax.GenericParamLifetime); ok {
			out = append(out, p.Ident.Name)
		}
	}
	return out
}

// allLifetimes collects every lifetime it visits (rustc's AllCollector);
// with checkOpaque it also reports an `impl Trait` capturing all in-scope
// lifetimes.
type allLifetimes struct {
	syntax.DefaultVisitor
	lc             *loweringContext
	names          lifetimeNames
	checkOpaque    bool
	inTraitOrImpl  bool
	fullyCapturing bool
}

func (c *allLifetimes) VisitLifetime(_ syntax.Visitor, l *syntax.Lifetime, _ syntax.LifetimeCtxt) {
	c.names[l.Ident.Name] = true
}

func (c *allLifetimes) VisitTy(v syntax.Visitor, t *syntax.Ty) {
	if it, ok := t.Kind.(*syntax.TyImplTrait); ok && c.checkOpaque && !c.fullyCapturing {
		c.fullyCapturing = c.lc.opaqueCapturesAllLifetimes(t.Span, it, c.inTraitOrImpl)
	}
	syntax.WalkTy(v, t)
}

// opaqueCapturesAllLifetimes is rustc's opaque_captures_all_in_scope_lifetimes
// for a return-position `impl Trait`.
func (lc *loweringContext) opaqueCapturesAllLifetimes(sp base.Span, it *syntax.TyImplTrait, inTraitOrImpl bool) bool {
	for _, b := range it.Bounds {
		if _, ok := b.(*syntax.PreciseCapturing); ok {
			return false
		}
	}
	return sp.Ctxt.Edition(lc.edition) >= base.Edition2024 || inTraitOrImpl
}

// apitLifetimes collects the lifetimes in the bounds of argument-position
// `impl Trait` types: lowering turns those bounds into where predicates.
type apitLifetimes struct {
	syntax.DefaultVisitor
	names lifetimeNames
}

func (c *apitLifetimes) VisitTy(v syntax.Visitor, t *syntax.Ty) {
	if _, ok := t.Kind.(*syntax.TyImplTrait); ok {
		all := &allLifetimes{names: c.names}
		syntax.WalkTy(all, t)
		return
	}
	syntax.WalkTy(v, t)
}

// constrainedLifetimes collects the lifetimes an input type constrains
// (rustc's ConstrainedCollector): projections and type-relative paths
// constrain nothing, other paths only through their last segment's
// arguments.
type constrainedLifetimes struct {
	syntax.DefaultVisitor
	lc    *loweringContext
	names lifetimeNames
}

func (c *constrainedLifetimes) VisitLifetime(_ syntax.Visitor, l *syntax.Lifetime, _ syntax.LifetimeCtxt) {
	c.names[l.Ident.Name] = true
}

func (c *constrainedLifetimes) VisitTy(v syntax.Visitor, t *syntax.Ty) {
	switch k := t.Kind.(type) {
	case *syntax.TyPath:
		if k.QSelf != nil {
			return
		}
		if pr, ok := c.lc.getPartialRes(t.ID); ok && pr.UnresolvedSegments > 0 {
			return
		}
		if n := len(k.Path.Segments); n > 0 {
			v.VisitPathSegment(v, &k.Path.Segments[n-1])
		}
		return
	case *syntax.TyImplTrait:
		// An argument-position `impl Trait` lowers to a type parameter.
		return
	}
	syntax.WalkTy(v, t)
}

// earlyBoundFnLifetimes counts the early-bound lifetime parameters of a
// fn with generics g and signature decl (rustc's is_late_bound_map): a
// lifetime is early-bound if it appears in a bound or where clause, or if
// the inputs do not constrain it while the output mentions it (an opaque
// return type capturing every lifetime mentions them all). Async and gen
// fns return such an opaque.
func (lc *loweringContext) earlyBoundFnLifetimes(g *syntax.Generics, decl *syntax.FnDecl, marker *syntax.CoroutineMarker, inTraitOrImpl bool) int {
	params := explicitLifetimeParams(g)
	if len(params) == 0 {
		return 0
	}
	inWhere := lifetimeNames{}
	syntax.WalkGenerics(&allLifetimes{names: inWhere}, g)
	for _, p := range g.Params {
		// `'b: 'a` lowers to a region predicate mentioning `'b` too.
		if _, ok := p.Kind.(*syntax.GenericParamLifetime); ok && len(p.Bounds) != 0 {
			inWhere[p.Ident.Name] = true
		}
	}
	apit := &apitLifetimes{names: inWhere}
	constrained := &constrainedLifetimes{lc: lc, names: lifetimeNames{}}
	for _, p := range decl.Inputs {
		apit.VisitTy(apit, p.Ty)
		constrained.VisitTy(constrained, p.Ty)
	}
	out := &allLifetimes{lc: lc, names: lifetimeNames{}, checkOpaque: true, inTraitOrImpl: inTraitOrImpl}
	if decl.Output.Ty != nil {
		out.VisitTy(out, decl.Output.Ty)
	}
	if marker != nil {
		out.fullyCapturing = true
	}
	n := 0
	for _, p := range params {
		if inWhere[p] || !constrained.names[p] && (out.fullyCapturing || out.names[p]) {
			n++
		}
	}
	return n
}

// freshLifetimes counts the elided lifetimes written in an impl header
// (`&T`, `'_`), for each of which rustc's lowering adds a lifetime
// parameter to the impl. Lifetimes elided inside fn pointer types and
// `Fn(..)` sugar belong to those binders.
type freshLifetimes struct {
	syntax.DefaultVisitor
	n int
}

func (c *freshLifetimes) VisitLifetime(_ syntax.Visitor, l *syntax.Lifetime, _ syntax.LifetimeCtxt) {
	if l.Ident.Name == syntax.KwUnderscoreLifetime {
		c.n++
	}
}

func (c *freshLifetimes) VisitTy(v syntax.Visitor, t *syntax.Ty) {
	switch k := t.Kind.(type) {
	case *syntax.TyRef:
		if k.Lifetime == nil {
			c.n++
		}
	case *syntax.TyPinnedRef:
		if k.Lifetime == nil {
			c.n++
		}
	case *syntax.FnPtrTy:
		return
	}
	syntax.WalkTy(v, t)
}

func (c *freshLifetimes) VisitGenericArgs(v syntax.Visitor, a syntax.GenericArgs) {
	if _, ok := a.(*syntax.ParenthesizedArgs); ok {
		return
	}
	syntax.WalkGenericArgs(v, a)
}

// implHeaderFreshLifetimes counts the fresh lifetime parameters of impl
// header k.
func implHeaderFreshLifetimes(k *syntax.Impl) int {
	c := &freshLifetimes{}
	c.VisitTy(c, k.SelfTy)
	if k.OfTrait != nil {
		syntax.WalkPath(c, &k.OfTrait.TraitRef.Path)
	}
	return c.n
}
