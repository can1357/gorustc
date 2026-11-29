package middle

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/ty"
)

// Elaboration of predicates through supertraits (rustc_type_ir::elaborate
// and rustc_infer::traits::util). It needs only item queries, so it lives
// here where every stage can use it.

// Elaborator iterates over a set of obligations and everything they imply
// through supertrait bounds, without duplicates (rustc Elaborator). O is
// the obligation type: a bare predicate or an obligation with a cause.
type Elaborator[O any] struct {
	tcx      *Ctxt
	stack    []O
	visited  map[*ty.Predicate]struct{}
	onlySelf bool
	sized    bool
	pred     func(O) *ty.Predicate
	child    func(parent O, clause *ty.Predicate, span base.Span, parentTraitPred ty.TraitPredicate, index int) O
}

// NewElaborator starts elaborating obligations (rustc elaborate). pred
// extracts an obligation's predicate; child builds the obligation for a
// supertrait clause implied by parent (rustc
// Elaboratable::child_with_derived_cause; index is the clause's position
// in the trait's implied predicates).
func NewElaborator[O any](tcx *Ctxt, obligations []O, pred func(O) *ty.Predicate,
	child func(parent O, clause *ty.Predicate, span base.Span, parentTraitPred ty.TraitPredicate, index int) O) *Elaborator[O] {
	e := &Elaborator[O]{tcx: tcx, visited: make(map[*ty.Predicate]struct{}), pred: pred, child: child}
	for _, o := range obligations {
		e.push(o)
	}
	return e
}

func (e *Elaborator[O]) push(o O) {
	p := e.pred(o)
	if _, ok := e.visited[p]; ok {
		return
	}
	e.visited[p] = struct{}{}
	e.stack = append(e.stack, o)
}

// FilterOnlySelf restricts elaboration to `Self: Bound` supertraits
// (rustc filter_only_self). It must be called before iteration.
func (e *Elaborator[O]) FilterOnlySelf() *Elaborator[O] { e.onlySelf = true; return e }

// ElaborateSized makes `Sized` bounds elaborate too (rustc
// elaborate_sized).
func (e *Elaborator[O]) ElaborateSized() *Elaborator[O] { e.sized = true; return e }

// Next returns the next obligation, or false when done.
func (e *Elaborator[O]) Next() (O, bool) {
	n := len(e.stack)
	if n == 0 {
		var zero O
		return zero, false
	}
	o := e.stack[n-1]
	e.stack = e.stack[:n-1]
	e.elaborate(o)
	return o, true
}

// Collect drains the elaborator.
func (e *Elaborator[O]) Collect() []O {
	var out []O
	for {
		o, ok := e.Next()
		if !ok {
			return out
		}
		out = append(out, o)
	}
}

func (e *Elaborator[O]) elaborate(o O) {
	p := e.pred(o)
	if p.Kind() != ty.PredTrait {
		// Projection, ConstEvaluatable, ConstArgHasType, WellFormed and
		// non-clauses do not elaborate (outlives clauses do not exist).
		return
	}
	data := p.Trait()
	if !e.sized && e.tcx.IsLangItem(data.Def(), LangItemSized) {
		return
	}
	if data.Polarity != ty.Positive {
		return
	}
	var supers []ty.SpannedPredicate
	if e.onlySelf {
		supers = e.tcx.ExplicitSuperPredicatesOf(data.Def())
	} else {
		supers = e.tcx.ExplicitImpliedPredicatesOf(data.Def())
	}
	for i, sp := range supers {
		c := ty.Instantiate(sp.Pred, data.TraitRef.Args)
		e.push(e.child(o, c, sp.Span, data, i))
	}
}

func predIdentity(p *ty.Predicate) *ty.Predicate { return p }

func predChild(_ *ty.Predicate, c *ty.Predicate, _ base.Span, _ ty.TraitPredicate, _ int) *ty.Predicate {
	return c
}

// ElaboratePredicates returns an elaborator over bare predicates.
func ElaboratePredicates(tcx *Ctxt, preds []*ty.Predicate) *Elaborator[*ty.Predicate] {
	return NewElaborator(tcx, preds, predIdentity, predChild)
}

// Elaborate returns preds and everything they imply through supertraits,
// in rustc's elaboration order.
func Elaborate(tcx *Ctxt, preds []*ty.Predicate) []*ty.Predicate {
	return ElaboratePredicates(tcx, preds).Collect()
}

// ElaborateOnlySelf is [Elaborate] restricted to `Self: Bound`
// supertraits.
func ElaborateOnlySelf(tcx *Ctxt, preds []*ty.Predicate) []*ty.Predicate {
	return ElaboratePredicates(tcx, preds).FilterOnlySelf().Collect()
}

// Supertraits returns tr and all its transitive `Self: Trait` supertrait
// refs, in rustc's order (rustc supertraits).
func (tcx *Ctxt) Supertraits(tr ty.TraitRef) []ty.TraitRef {
	e := ElaboratePredicates(tcx, []*ty.Predicate{tr.ToPredicate()}).FilterOnlySelf()
	return FilterToTraits(e.Collect())
}

// FilterToTraits returns the trait refs of the trait predicates in preds
// (rustc filter_to_traits).
func FilterToTraits(preds []*ty.Predicate) []ty.TraitRef {
	var out []ty.TraitRef
	for _, p := range preds {
		if t, ok := p.AsTrait(); ok {
			out = append(out, t.TraitRef)
		}
	}
	return out
}

// SupertraitDefIds returns trait and the defs of all its transitive
// supertraits (rustc supertrait_def_ids).
func (tcx *Ctxt) SupertraitDefIds(trait base.DefId) []base.DefId {
	set := map[base.DefId]struct{}{trait: {}}
	stack := []base.DefId{trait}
	var out []base.DefId
	for len(stack) > 0 {
		d := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		for _, sp := range tcx.ExplicitSuperPredicatesOf(d) {
			if t, ok := sp.Pred.AsTrait(); ok {
				if _, seen := set[t.Def()]; !seen {
					set[t.Def()] = struct{}{}
					stack = append(stack, t.Def())
				}
			}
		}
		out = append(out, d)
	}
	return out
}

// TransitiveBoundsThatDefineAssocItem returns the trait refs reachable
// from traitRefs through supertraits that lead to an associated item named
// assocName (rustc transitive_bounds_that_define_assoc_item).
func (tcx *Ctxt) TransitiveBoundsThatDefineAssocItem(traitRefs []ty.TraitRef, assocName string) []ty.TraitRef {
	seen := map[ty.TraitRef]struct{}{}
	stack := append([]ty.TraitRef(nil), traitRefs...)
	var out []ty.TraitRef
	for len(stack) > 0 {
		tr := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if _, ok := seen[tr]; ok {
			continue
		}
		seen[tr] = struct{}{}
		for _, sp := range tcx.ExplicitSupertraitsContainingAssocItem(tr.Def, assocName) {
			c := ty.Instantiate(sp.Pred, tr.Args)
			if t, ok := c.AsTrait(); ok && t.Polarity == ty.Positive {
				stack = append(stack, t.TraitRef)
			}
		}
		out = append(out, tr)
	}
	return out
}
