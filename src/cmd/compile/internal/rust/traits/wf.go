package traits

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/infer"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/ty"
)

// Port of rustc_trait_selection/src/traits/wf.rs: the obligations that
// make a type or const well-formed. Outlives requirements (references,
// trait-object lifetime bounds) do not exist without regions.

// wfObligations returns the obligations for term to be well-formed (rustc
// wf::obligations), normalized; false if term is an unresolved inference
// variable (the obligation is stalled on it).
func wfObligations(infcx *infer.InferCtxt, env ty.ParamEnv, cause ObligationCause, depth int, term ty.Term) (PredicateObligations, bool) {
	if c := term.Const(); c != nil {
		if c.Kind() == ty.ConstInfer {
			r := infcx.ShallowResolveConst(c)
			if r == c {
				return nil, false
			}
			term = ty.ConstTerm(r)
		}
	} else if t := term.Ty(); t.IsTyVar() {
		r := infcx.ShallowResolve(t)
		if r == t {
			return nil, false
		}
		term = ty.TypeTerm(r)
	}
	w := &wfPredicates{infcx: infcx, tcx: infcx.Tcx(), env: env, cause: cause, depth: depth, visited: map[*ty.Ty]bool{}}
	w.addWfPredsForTerm(term)
	return w.normalize(), true
}

// isTriviallyWf is rustc Ty::is_trivially_wf: types that are well-formed
// without proving anything.
func isTriviallyWf(tcx *middle.Ctxt, t *ty.Ty) bool {
	switch t.Kind() {
	case ty.Bool, ty.Char, ty.Int, ty.Uint, ty.Float, ty.Str, ty.Never, ty.Param:
		return true
	case ty.Slice:
		return isTriviallyWf(tcx, t.Elem()) && tcx.HasTrivialSizedness(t.Elem(), middle.SizedTrait)
	case ty.RawPtr:
		return isTriviallyWf(tcx, t.Elem())
	case ty.FnPtr:
		for _, x := range t.FnSig().InputsAndOutput().Slice() {
			if !isTriviallyWf(tcx, x) {
				return false
			}
		}
		return true
	case ty.Ref:
		return t.Elem().Flags()&ty.HasFreeLocalNames == 0 && isTriviallyWf(tcx, t.Elem())
	case ty.Infer:
		return !t.IsTyVar()
	}
	return false
}

type wfPredicates struct {
	infcx   *infer.InferCtxt
	tcx     *middle.Ctxt
	env     ty.ParamEnv
	cause   ObligationCause
	depth   int
	out     PredicateObligations
	visited map[*ty.Ty]bool
}

func (w *wfPredicates) push(p *ty.Predicate) {
	w.out = append(w.out, infer.ObligationWithDepth(w.cause, w.depth, w.env, p))
}

// normalize normalizes the collected predicates (rustc
// WfPredicates::normalize).
func (w *wfPredicates) normalize() PredicateObligations {
	out := make(PredicateObligations, 0, len(w.out))
	var s *SelectionContext
	for _, o := range w.out {
		if needsNormalization(w.infcx, o.Predicate.Flags()) {
			if s == nil {
				s = NewSelectionContext(w.infcx)
			}
			o.Predicate = normalizeWithDepthTo(s, w.env, w.cause, w.depth, o.Predicate, &out)
		}
		out = append(out, o)
	}
	return out
}

func (w *wfPredicates) addWfPredsForTerm(t ty.Term) {
	if c := t.Const(); c != nil {
		w.VisitConst(c)
		return
	}
	w.VisitTy(t.Ty())
}

func (w *wfPredicates) requireSized(t *ty.Ty) {
	w.push(ty.NewTraitRef(w.tcx.RequireLangItem(middle.LangItemSized, w.cause.Span), ty.TypeArg(t)).ToPredicate())
}

// nominalObligations pushes the predicates of def (with its parents')
// instantiated with args (rustc nominal_obligations).
func (w *wfPredicates) nominalObligations(def base.DefId, args ty.GenericArgs) {
	if w.tcx.IsLangItem(def, middle.LangItemSized) {
		return
	}
	for _, sp := range w.tcx.PredicatesOf(def).Instantiate(w.tcx, args) {
		w.push(sp.Pred)
	}
}

func (w *wfPredicates) addWfPredsForPatTy(base *ty.Ty, p *ty.Pattern) {
	switch p.Kind() {
	case ty.PatRange:
		start, end := p.Range()
		w.push(ty.NewConstArgHasType(start, base))
		w.push(ty.NewConstArgHasType(end, base))
	case ty.PatOr:
		for _, q := range p.Or() {
			w.addWfPredsForPatTy(base, q)
		}
	}
}

// VisitTy is rustc WfPredicates::visit_ty.
func (w *wfPredicates) VisitTy(t *ty.Ty) bool {
	if w.visited[t] {
		return false
	}
	w.visited[t] = true
	tcx := w.tcx
	switch t.Kind() {
	case ty.Slice:
		w.requireSized(t.Elem())
	case ty.Array:
		w.requireSized(t.Elem())
		w.push(ty.NewConstArgHasType(t.ArrayLen(), ty.Types.Usize))
	case ty.Pat:
		w.requireSized(t.Elem())
		w.addWfPredsForPatTy(t.Elem(), t.Pattern())
	case ty.Tuple:
		f := t.TupleFields().Slice()
		for i := 0; i+1 < len(f); i++ {
			w.requireSized(f[i])
		}
	case ty.Alias:
		switch t.AliasKind() {
		case ty.Inherent:
			w.addWfPredsForInherentProjection(t)
			return false
		default:
			w.nominalObligations(t.DefId(), t.Args())
		}
	case ty.Adt:
		w.nominalObligations(t.DefId(), t.Args())
	case ty.FnDef:
		w.VisitTy(tcx.FnSigInstantiated(t.DefId(), t.Args()).Output())
		w.nominalObligations(t.DefId(), t.Args())
	case ty.Coroutine:
		w.nominalObligations(t.DefId(), t.Args())
	case ty.Closure:
		w.nominalObligations(t.DefId(), t.Args())
		return w.VisitTy(t.ClosureArgs().TupledUpvarsTy())
	case ty.CoroutineClosure:
		w.nominalObligations(t.DefId(), t.Args())
		return w.VisitTy(t.CoroutineClosureArgs().TupledUpvarsTy())
	case ty.Dynamic:
		data := t.Preds()
		if p, ok := data.Principal(); ok {
			w.push(ty.NewDynCompatible(p.Def))
			// Of the principal's where clauses only `ConstArgHasType` for
			// const parameters is checked here (rustc keeps the rest to
			// the trait's own well-formedness).
			for _, sp := range tcx.PredicatesOf(p.Def).Instantiate(tcx, p.WithSelfTy(t).Args) {
				if sp.Pred.Kind() == ty.PredConstArgHasType {
					if ct, _ := sp.Pred.ConstArgHasType(); ct.Kind() == ty.ConstParam {
						w.push(sp.Pred)
					}
				}
			}
		}
		for _, pb := range data.ProjectionBounds() {
			if ct := pb.Term.Const(); ct != nil {
				pp := pb.WithSelfTy(t)
				w.push(ty.NewConstArgHasType(ct, ty.Instantiate(tcx.TypeOf(pb.Def), pp.Alias.Args)))
			}
		}
	case ty.Infer:
		if t.IsTyVar() {
			w.push(ty.NewWellFormed(ty.TypeTerm(t)))
		}
	}
	return ty.SuperVisitTy(w, t)
}

// addWfPredsForInherentProjection is rustc
// add_wf_preds_for_inherent_projection.
func (w *wfPredicates) addWfPredsForInherentProjection(t *ty.Ty) {
	alias := t.Alias()
	args := computeInherentAssocTermArgs(NewSelectionContext(w.infcx), w.env, alias.ToTerm(), w.cause, w.depth, &w.out)
	w.nominalObligations(alias.Def, args)
	t.Args().VisitWith(w)
}

// VisitConst is rustc WfPredicates::visit_const.
func (w *wfPredicates) VisitConst(c *ty.Const) bool {
	switch c.Kind() {
	case ty.ConstUnevaluated:
		uv := c.Unevaluated()
		switch w.tcx.DefKind(uv.Def) {
		case base.DefAnonConst, base.DefInlineConst:
			w.push(ty.NewConstEvaluatable(c))
		}
		w.nominalObligations(uv.Def, uv.Args)
	case ty.ConstInfer:
		w.push(ty.NewWellFormed(ty.ConstTerm(c)))
	}
	return ty.SuperVisitConst(w, c)
}
