package infer

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/ty"
)

// termVid is the variable being instantiated: a type or a const variable.
type termVid struct {
	isConst bool
	idx     uint32
}

// InstantiateTyVar makes the unknown type variable target equal to, a
// subtype of or a supertype of source by instantiating it with a
// generalization of source and relating the two; it fails the occurs check
// with ErrCyclicTy (rustc instantiate_ty_var). Only relations call this;
// use [At.Eq] to set a variable.
func (infcx *InferCtxt) InstantiateTyVar(r PredicateEmittingRelation, targetIsExpected bool, target TyVid, variance Variance, source *ty.Ty) error {
	return infcx.instantiateVar(r, targetIsExpected, termVid{idx: uint32(target)}, variance, ty.TypeTerm(source))
}

func (infcx *InferCtxt) instantiateConstVar(r PredicateEmittingRelation, targetIsExpected bool, target ConstVid, source *ty.Const) error {
	return infcx.instantiateVar(r, targetIsExpected, termVid{isConst: true, idx: uint32(target)}, Invariant, ty.ConstTerm(source))
}

func (infcx *InferCtxt) instantiateVar(r PredicateEmittingRelation, targetIsExpected bool, target termVid, variance Variance, source ty.Term) error {
	gen, err := infcx.generalize(r.Span(), target, variance, source)
	if err != nil {
		return err
	}
	infcx.unionVarTerm(target, gen)

	if isInferTerm(gen) {
		// `<?0 as Trait>::Assoc == ?0`: instantiating ?0 would be cyclic, so
		// the unification is delayed until the alias can be normalized.
		var alias ty.AliasTerm
		if t := source.Ty(); t != nil && t.Kind() == ty.Alias {
			alias = t.Alias().ToTerm()
		} else if c := source.Const(); c != nil && c.Kind() == ty.ConstUnevaluated {
			u := c.Unevaluated()
			alias = ty.AliasTerm{Kind: infcx.constAliasKind(u.Def), Def: u.Def, Args: u.Args}
		} else {
			base.Bugf("infer: generalized %v to a variable, but it is not an alias", source)
		}
		switch alias.Kind {
		case ty.ProjectionTy, ty.ProjectionConst:
			r.RegisterPredicates(ty.NewProjectionPredicate(ty.ProjectionPredicate{Alias: alias, Term: gen}))
		case ty.InherentTy, ty.FreeTy, ty.OpaqueTy:
			return &TypeError{Kind: ErrCyclicTy, Expected: source.Arg()}
		default:
			return &TypeError{Kind: ErrCyclicConst, Expected: source.Arg()}
		}
		return nil
	}

	if gen.Ty() != nil {
		var err error
		if targetIsExpected {
			_, err = RelateArg(r, gen.Arg(), source.Arg())
		} else {
			_, err = RelateArg(r, source.Arg(), gen.Arg())
		}
		return err
	}
	var e error
	if targetIsExpected {
		_, e = r.RelateWithVariance(Invariant, gen.Arg(), source.Arg())
	} else {
		_, e = r.RelateWithVariance(Invariant, source.Arg(), gen.Arg())
	}
	return e
}

// constAliasKind returns the alias term kind of an unevaluated const's def.
func (infcx *InferCtxt) constAliasKind(def base.DefId) ty.AliasTermKind {
	switch infcx.tcx.DefKind(def) {
	case base.DefAssocConst:
		if p, ok := infcx.tcx.OptParent(def); ok && infcx.tcx.DefKind(p) == base.DefTrait {
			return ty.ProjectionConst
		}
		return ty.InherentConst
	case base.DefConst:
		return ty.FreeConst
	}
	return ty.AnonConst
}

func isInferTerm(t ty.Term) bool {
	if x := t.Ty(); x != nil {
		return x.Kind() == ty.Infer && x.InferTy().Kind == ty.TyVar
	}
	return t.Const().Kind() == ty.ConstInfer
}

// unionVarTerm sets the value of l to r, or unites l with r if r is a
// variable (rustc union_var_term).
func (infcx *InferCtxt) unionVarTerm(l termVid, r ty.Term) {
	if !l.isConst {
		t := r.Ty()
		if t == nil {
			base.Bugf("infer: mismatched term kinds in generalize")
		}
		if t.Kind() == ty.Infer && t.InferTy().Kind == ty.TyVar {
			infcx.EquateTyVidsRaw(TyVid(l.idx), TyVid(t.InferTy().Index))
		} else {
			infcx.instantiateTyVidRaw(TyVid(l.idx), t)
		}
		return
	}
	c := r.Const()
	if c == nil {
		base.Bugf("infer: mismatched term kinds in generalize")
	}
	if c.Kind() == ty.ConstInfer && c.InferConst().Kind == ty.ConstVar {
		infcx.consts.union(l.idx, c.InferConst().Index)
	} else {
		infcx.consts.unionValue(l.idx, constVarValue{known: c})
	}
}

// generalize returns a generalization of source for the variable target,
// failing on cycles (rustc generalize).
func (infcx *InferCtxt) generalize(span base.Span, target termVid, variance Variance, source ty.Term) (ty.Term, error) {
	if source.Flags()&needsGeneralization == 0 {
		return source, nil
	}
	root := target
	if target.isConst {
		root.idx = infcx.consts.find(target.idx)
	} else {
		root.idx = infcx.tyEq.find(target.idx)
	}
	g := infcx.genFree
	if g == nil {
		g = &generalizer{}
	} else {
		infcx.genFree = nil
	}
	cache := g.cache
	if len(cache) > maxPooledMap {
		cache = nil
	} else {
		clear(cache)
	}
	*g = generalizer{infcx: infcx, span: span, root: root, rootTerm: source, ambient: variance, cache: cache}
	res, err := RelateArg(g, source.Arg(), source.Arg())
	g.infcx, g.rootTerm = nil, ty.Term{}
	infcx.genFree = g
	return res.Term(), err
}

// needsGeneralization are the flags of types the generalizer must visit:
// inference variables and (non-rigid, i.e. all, in the old solver) aliases.
const needsGeneralization = ty.HasInfer | ty.HasAlias

type genCacheKey struct {
	t       *ty.Ty
	v       Variance
	inAlias bool
}

// generalizer replaces the type variables of a type by fresh ones where
// subtyping may occur and detects occurrences of the variable being
// instantiated (rustc Generalizer). Without regions and universes, it only
// matters for type variables in variant positions and for aliases.
type generalizer struct {
	infcx    *InferCtxt
	span     base.Span
	root     termVid
	rootTerm ty.Term
	ambient  Variance
	inAlias  bool
	cache    map[genCacheKey]*ty.Ty
}

func (g *generalizer) cyclicError() error {
	if g.rootTerm.Ty() != nil {
		return &TypeError{Kind: ErrCyclicTy, Expected: g.rootTerm.Arg()}
	}
	return &TypeError{Kind: ErrCyclicConst, Expected: g.rootTerm.Arg()}
}

// generalizeAliasTerm generalizes a potentially normalizable alias
// structurally, falling back to a fresh variable if an occurs check fails
// inside it (rustc generalize_alias_term).
func (g *generalizer) generalizeAliasTerm(a ty.GenericArg, args ty.GenericArgs, rebuild func(ty.GenericArgs) ty.GenericArg) (ty.GenericArg, error) {
	nested := g.inAlias
	g.inAlias = true
	newArgs, err := RelateArgs(g, args, args)
	g.inAlias = nested
	if err == nil {
		if newArgs == args {
			return a, nil
		}
		return rebuild(newArgs), nil
	}
	if nested {
		return ty.GenericArg{}, err
	}
	if a.Ty() != nil {
		return ty.TypeArg(g.infcx.NextTyVar(g.span)), nil
	}
	return ty.ConstArg(g.infcx.NextConstVar(g.span)), nil
}

// RelateTyArgs implements [TypeRelation].
func (g *generalizer) RelateTyArgs(aTy, _ *ty.Ty, _ base.DefId, aArgs, bArgs ty.GenericArgs) (*ty.Ty, error) {
	args, err := RelateArgs(g, aArgs, bArgs)
	if err != nil {
		return nil, err
	}
	return RebuildWithArgs(aTy, args), nil
}

// RelateWithVariance implements [TypeRelation].
func (g *generalizer) RelateWithVariance(v Variance, a, b ty.GenericArg) (ty.GenericArg, error) {
	old := g.ambient
	g.ambient = g.ambient.Xform(v)
	r, err := RelateArg(g, a, b)
	g.ambient = old
	return r, err
}

// Tys implements [TypeRelation] (rustc Generalizer::tys).
func (g *generalizer) Tys(t, _ *ty.Ty) (*ty.Ty, error) {
	if t.Flags()&needsGeneralization == 0 {
		return t, nil
	}
	key := genCacheKey{t, g.ambient, g.inAlias}
	if r, ok := g.cache[key]; ok {
		return r, nil
	}
	var res *ty.Ty
	var err error
	switch t.Kind() {
	case ty.Infer:
		iv := t.InferTy()
		switch iv.Kind {
		case ty.TyVar:
			infcx := g.infcx
			vid := infcx.tyEq.find(iv.Index)
			if !g.root.isConst && vid == g.root.idx {
				return nil, g.cyclicError()
			}
			if known := infcx.tyEq.values[vid].value.known; known != nil {
				res, err = g.Tys(known, known)
				break
			}
			if g.ambient == Invariant {
				return t, nil
			}
			origin := infcx.tyOrigins[vid]
			nv := infcx.NextTyVidWithOrigin(origin)
			infcx.SubUnifyTyVidsRaw(TyVid(vid), nv)
			res = tyVarTy(uint32(nv))
		case ty.IntVar, ty.FloatVar:
			res = t
		default:
			base.Bugf("infer: unexpected infer type %v in generalization", t)
		}
	case ty.Alias:
		var a ty.GenericArg
		al := t.Alias()
		a, err = g.generalizeAliasTerm(ty.TypeArg(t), al.Args, func(args ty.GenericArgs) ty.GenericArg {
			return ty.TypeArg(ty.NewAlias(ty.AliasTy{Kind: al.Kind, Def: al.Def, Args: args}))
		})
		res = a.Ty()
	default:
		res, err = StructurallyRelateTys(g, t, t)
	}
	if err != nil {
		return nil, err
	}
	if g.cache == nil {
		g.cache = make(map[genCacheKey]*ty.Ty)
	}
	g.cache[key] = res
	return res, nil
}

// Consts implements [TypeRelation] (rustc Generalizer::consts).
func (g *generalizer) Consts(c, _ *ty.Const) (*ty.Const, error) {
	switch c.Kind() {
	case ty.ConstInfer:
		v := c.InferConst()
		if v.Kind != ty.ConstVar {
			return StructurallyRelateConsts(g, c, c)
		}
		root := g.infcx.consts.find(v.Index)
		if g.root.isConst && root == g.root.idx {
			return nil, g.cyclicError()
		}
		if known := g.infcx.consts.values[root].value.known; known != nil {
			return g.Consts(known, known)
		}
		return c, nil
	case ty.ConstUnevaluated:
		u := c.Unevaluated()
		a, err := g.generalizeAliasTerm(ty.ConstArg(c), u.Args, func(args ty.GenericArgs) ty.GenericArg {
			return ty.ConstArg(ty.NewUnevaluatedConst(ty.UnevaluatedConst{Def: u.Def, Args: args}))
		})
		return a.Const(), err
	}
	if c.Flags()&needsGeneralization == 0 {
		return c, nil
	}
	return StructurallyRelateConsts(g, c, c)
}
