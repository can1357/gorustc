package infer

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/ty"
)

// Variance is the variance of a position (rustc ty::Variance).
type Variance uint8

const (
	Covariant Variance = iota
	Invariant
	Contravariant
	Bivariant
)

func (v Variance) String() string {
	return [...]string{"Covariant", "Invariant", "Contravariant", "Bivariant"}[v]
}

// Xform composes v with the variance w of a nested position (rustc
// Variance::xform).
func (v Variance) Xform(w Variance) Variance {
	switch v {
	case Covariant:
		return w
	case Contravariant:
		switch w {
		case Covariant:
			return Contravariant
		case Contravariant:
			return Covariant
		}
		return w
	case Invariant:
		return Invariant
	}
	return Bivariant
}

// TypeRelation relates two values of the same shape, producing a combined
// value (rustc TypeRelation). The structural functions of this file
// ([StructurallyRelateTys], [RelateArgs], ...) call back into it for
// nested types and consts; implementations handle inference variables,
// aliases and the like and fall back to the structural functions.
type TypeRelation interface {
	// Tys relates two types (rustc tys).
	Tys(a, b *ty.Ty) (*ty.Ty, error)
	// Consts relates two consts (rustc consts).
	Consts(a, b *ty.Const) (*ty.Const, error)
	// RelateWithVariance relates a and b at a position of variance v
	// relative to the current one (rustc relate_with_variance).
	RelateWithVariance(v Variance, a, b ty.GenericArg) (ty.GenericArg, error)
	// RelateTyArgs relates the arguments of two ADT or fn-def types with
	// the same def (rustc relate_ty_args); [RebuildWithArgs] rebuilds aTy
	// from related arguments (rustc's mk closure).
	RelateTyArgs(aTy, bTy *ty.Ty, def base.DefId, aArgs, bArgs ty.GenericArgs) (*ty.Ty, error)
}

// RebuildWithArgs returns the ADT or fn-def type t with its arguments
// replaced by args (the mk callback of rustc's relate_ty_args).
func RebuildWithArgs(t *ty.Ty, args ty.GenericArgs) *ty.Ty {
	if args == t.Args() {
		return t
	}
	switch t.Kind() {
	case ty.Adt:
		return ty.NewAdt(t.AdtDef(), args)
	case ty.FnDef:
		return ty.NewFnDef(t.DefId(), args)
	}
	base.Bugf("infer: RebuildWithArgs of %v", t)
	return nil
}

// RelateArg relates two generic arguments of the same kind (rustc Relate
// for GenericArg).
func RelateArg(r TypeRelation, a, b ty.GenericArg) (ty.GenericArg, error) {
	if at := a.Ty(); at != nil {
		bt := b.Ty()
		if bt == nil {
			base.Bugf("infer: relating different kinds: %v %v", a, b)
		}
		t, err := r.Tys(at, bt)
		if err != nil {
			return ty.GenericArg{}, err
		}
		return ty.TypeArg(t), nil
	}
	bc := b.Const()
	if bc == nil {
		base.Bugf("infer: relating different kinds: %v %v", a, b)
	}
	c, err := r.Consts(a.Const(), bc)
	if err != nil {
		return ty.GenericArg{}, err
	}
	return ty.ConstArg(c), nil
}

// RelateTerm relates two terms; terms of different kinds are a mismatch
// (rustc Relate for Term).
func RelateTerm(r TypeRelation, a, b ty.Term) (ty.Term, error) {
	if (a.Ty() == nil) != (b.Ty() == nil) {
		return ty.Term{}, errKind(ErrMismatch)
	}
	g, err := RelateArg(r, a.Arg(), b.Arg())
	return g.Term(), err
}

// relateArgsWith relates two argument lists element-wise with rel,
// building a new list only if an element changed.
func relateArgsWith(a, b ty.GenericArgs, rel func(i int, x, y ty.GenericArg) (ty.GenericArg, error)) (ty.GenericArgs, error) {
	as, bs := a.Slice(), b.Slice()
	n := min(len(as), len(bs))
	var out []ty.GenericArg
	for i := range n {
		x, err := rel(i, as[i], bs[i])
		if err != nil {
			return ty.GenericArgs{}, err
		}
		if out == nil {
			if x == as[i] {
				continue
			}
			out = make([]ty.GenericArg, n)
			copy(out, as[:i])
		}
		out[i] = x
	}
	if out == nil {
		if n == len(as) {
			return a, nil
		}
		return a.Prefix(n), nil
	}
	return ty.NewArgs(out...), nil
}

// RelateArgs relates two argument lists invariantly (rustc
// relate_args_invariantly and Relate for GenericArgs).
func RelateArgs(r TypeRelation, a, b ty.GenericArgs) (ty.GenericArgs, error) {
	if a == b && a.Flags()&(ty.HasInfer|ty.HasAlias) == 0 {
		return a, nil
	}
	return relateArgsWith(a, b, func(_ int, x, y ty.GenericArg) (ty.GenericArg, error) {
		return r.RelateWithVariance(Invariant, x, y)
	})
}

// RelateArgsWithVariances relates two argument lists with per-argument
// variances (rustc relate_args_with_variances).
func RelateArgsWithVariances(r TypeRelation, variances []Variance, a, b ty.GenericArgs) (ty.GenericArgs, error) {
	return relateArgsWith(a, b, func(i int, x, y ty.GenericArg) (ty.GenericArg, error) {
		return r.RelateWithVariance(variances[i], x, y)
	})
}

// RelateFnSig relates two signatures: header fields must match, inputs are
// contravariant and the output covariant (rustc Relate for FnSig).
func RelateFnSig(r TypeRelation, a, b *ty.FnSig) (*ty.FnSig, error) {
	if a.CVariadic() != b.CVariadic() {
		return nil, errN(ErrVariadicMismatch, b2i(a.CVariadic()), b2i(b.CVariadic()))
	}
	if a.Safety() != b.Safety() {
		return nil, errN(ErrSafetyMismatch, int(a.Safety()), int(b.Safety()))
	}
	if a.Abi() != b.Abi() {
		return nil, errN(ErrAbiMismatch, int(a.Abi()), int(b.Abi()))
	}
	as, aok := a.Splatted()
	bs, bok := b.Splatted()
	if aok != bok || as != bs {
		return nil, errN(ErrSplatMismatch, splatN(as, aok), splatN(bs, bok))
	}
	ai, bi := a.InputsAndOutput().Slice(), b.InputsAndOutput().Slice()
	if len(ai) != len(bi) {
		return nil, errKind(ErrArgCount)
	}
	var out []*ty.Ty
	for i := range ai {
		var t *ty.Ty
		var err error
		if i == len(ai)-1 {
			t, err = r.Tys(ai[i], bi[i])
		} else {
			var g ty.GenericArg
			g, err = r.RelateWithVariance(Contravariant, ty.TypeArg(ai[i]), ty.TypeArg(bi[i]))
			t = g.Ty()
		}
		if err != nil {
			if te, ok := asTypeError(err); ok {
				switch te.Kind {
				case ErrSorts, ErrArgumentSorts:
					return nil, &TypeError{Kind: ErrArgumentSorts, Expected: te.Expected, Found: te.Found, Index: i}
				case ErrMutability, ErrArgumentMutability:
					return nil, &TypeError{Kind: ErrArgumentMutability, Index: i}
				}
			}
			return nil, err
		}
		if out == nil {
			if t == ai[i] {
				continue
			}
			out = make([]*ty.Ty, len(ai))
			copy(out, ai[:i])
		}
		out[i] = t
	}
	if out == nil {
		return a, nil
	}
	return a.WithIO(ty.NewTyList(out...)), nil
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

func splatN(i int, ok bool) int {
	if ok {
		return i
	}
	return -1
}

// RelateAliasTy relates two alias types of the same kind and def;
// arguments are related invariantly (rustc Relate for AliasTy, with no
// variances available).
func RelateAliasTy(r TypeRelation, a, b ty.AliasTy) (ty.AliasTy, error) {
	if a.Kind != b.Kind || a.Def != b.Def {
		return ty.AliasTy{}, &TypeError{Kind: ErrProjectionMismatched, ExpectedDef: a.Def, FoundDef: b.Def}
	}
	args, err := RelateArgs(r, a.Args, b.Args)
	if err != nil {
		return ty.AliasTy{}, err
	}
	return ty.AliasTy{Kind: a.Kind, Def: a.Def, Args: args}, nil
}

// RelateAliasTerm relates two alias terms (rustc Relate for AliasTerm).
func RelateAliasTerm(r TypeRelation, a, b ty.AliasTerm) (ty.AliasTerm, error) {
	if a.Kind != b.Kind || a.Def != b.Def {
		return ty.AliasTerm{}, &TypeError{Kind: ErrProjectionMismatched, ExpectedDef: a.Def, FoundDef: b.Def}
	}
	args, err := RelateArgs(r, a.Args, b.Args)
	if err != nil {
		return ty.AliasTerm{}, err
	}
	return ty.AliasTerm{Kind: a.Kind, Def: a.Def, Args: args}, nil
}

// RelateTraitRef relates two trait refs of the same trait (rustc Relate
// for TraitRef).
func RelateTraitRef(r TypeRelation, a, b ty.TraitRef) (ty.TraitRef, error) {
	if a.Def != b.Def {
		return ty.TraitRef{}, &TypeError{Kind: ErrTraits, ExpectedDef: a.Def, FoundDef: b.Def}
	}
	args, err := RelateArgs(r, a.Args, b.Args)
	if err != nil {
		return ty.TraitRef{}, err
	}
	return ty.TraitRef{Def: a.Def, Args: args}, nil
}

// RelateTraitPredicate relates two trait predicates (rustc Relate for
// TraitPredicate).
func RelateTraitPredicate(r TypeRelation, a, b ty.TraitPredicate) (ty.TraitPredicate, error) {
	tr, err := RelateTraitRef(r, a.TraitRef, b.TraitRef)
	if err != nil {
		return ty.TraitPredicate{}, err
	}
	if a.Polarity != b.Polarity {
		return ty.TraitPredicate{}, errN(ErrPolarityMismatch, int(a.Polarity), int(b.Polarity))
	}
	return ty.TraitPredicate{TraitRef: tr, Polarity: a.Polarity}, nil
}

// RelateExistentialTraitRef relates two existential trait refs.
func RelateExistentialTraitRef(r TypeRelation, a, b ty.ExistentialTraitRef) (ty.ExistentialTraitRef, error) {
	if a.Def != b.Def {
		return ty.ExistentialTraitRef{}, &TypeError{Kind: ErrTraits, ExpectedDef: a.Def, FoundDef: b.Def}
	}
	args, err := RelateArgs(r, a.Args, b.Args)
	if err != nil {
		return ty.ExistentialTraitRef{}, err
	}
	return ty.ExistentialTraitRef{Def: a.Def, Args: args}, nil
}

// RelateExistentialProjection relates two existential projections: term
// and arguments invariantly.
func RelateExistentialProjection(r TypeRelation, a, b ty.ExistentialProjection) (ty.ExistentialProjection, error) {
	if a.Def != b.Def {
		return ty.ExistentialProjection{}, &TypeError{Kind: ErrProjectionMismatched, ExpectedDef: a.Def, FoundDef: b.Def}
	}
	term, err := r.RelateWithVariance(Invariant, a.Term.Arg(), b.Term.Arg())
	if err != nil {
		return ty.ExistentialProjection{}, err
	}
	args, err := relateArgsWith(a.Args, b.Args, func(_ int, x, y ty.GenericArg) (ty.GenericArg, error) {
		return r.RelateWithVariance(Invariant, x, y)
	})
	if err != nil {
		return ty.ExistentialProjection{}, err
	}
	return ty.ExistentialProjection{Def: a.Def, Args: args, Term: term.Term()}, nil
}

// RelateExistentialPredicates relates the bounds of two trait objects
// pairwise (rustc Relate for the list of existential predicates). aTy and
// bTy are the object types, for the error.
func RelateExistentialPredicates(r TypeRelation, aTy, bTy *ty.Ty, a, b ty.ExistentialPredicates) (ty.ExistentialPredicates, error) {
	as, bs := a.Slice(), b.Slice()
	mismatch := func() error {
		return &TypeError{Kind: ErrExistentialMismatch, Expected: ty.TypeArg(aTy), Found: ty.TypeArg(bTy)}
	}
	if len(as) != len(bs) {
		return ty.ExistentialPredicates{}, mismatch()
	}
	var out []ty.ExistentialPredicate
	for i := range as {
		x, y := as[i], bs[i]
		if x.Kind != y.Kind {
			return ty.ExistentialPredicates{}, mismatch()
		}
		var z ty.ExistentialPredicate
		switch x.Kind {
		case ty.ExTrait:
			tr, err := RelateExistentialTraitRef(r, x.TraitRef(), y.TraitRef())
			if err != nil {
				return ty.ExistentialPredicates{}, err
			}
			z = ty.ExTraitPred(tr)
		case ty.ExProjection:
			p, err := RelateExistentialProjection(r, x.Projection(), y.Projection())
			if err != nil {
				return ty.ExistentialPredicates{}, err
			}
			z = ty.ExProjectionPred(p)
		case ty.ExAutoTrait:
			if x.Def != y.Def {
				return ty.ExistentialPredicates{}, mismatch()
			}
			z = x
		}
		if out == nil {
			if z == x {
				continue
			}
			out = make([]ty.ExistentialPredicate, len(as))
			copy(out, as[:i])
		}
		out[i] = z
	}
	if out == nil {
		return a, nil
	}
	return ty.NewExistentialPredicates(out...), nil
}

// RelatePattern relates two pattern-type patterns (rustc Relate for
// Pattern).
func RelatePattern(r TypeRelation, a, b *ty.Pattern) (*ty.Pattern, error) {
	if a.Kind() != b.Kind() {
		return nil, errKind(ErrMismatch)
	}
	switch a.Kind() {
	case ty.PatRange:
		as, ae := a.Range()
		bs, be := b.Range()
		s, err := r.Consts(as, bs)
		if err != nil {
			return nil, err
		}
		e, err := r.Consts(ae, be)
		if err != nil {
			return nil, err
		}
		if s == as && e == ae {
			return a, nil
		}
		return ty.NewRangePattern(s, e), nil
	case ty.PatOr:
		ao, bo := a.Or(), b.Or()
		if len(ao) != len(bo) {
			return nil, errKind(ErrMismatch)
		}
		out := make([]*ty.Pattern, len(ao))
		changed := false
		for i := range ao {
			p, err := RelatePattern(r, ao[i], bo[i])
			if err != nil {
				return nil, err
			}
			out[i] = p
			changed = changed || p != ao[i]
		}
		if !changed {
			return a, nil
		}
		return ty.NewOrPattern(out...), nil
	}
	return a, nil
}

// relateTys relates two types through r.Tys.
func relateWithVarianceTy(r TypeRelation, v Variance, a, b *ty.Ty) (*ty.Ty, error) {
	g, err := r.RelateWithVariance(v, ty.TypeArg(a), ty.TypeArg(b))
	return g.Ty(), err
}

// StructurallyRelateTys relates a and b structurally, calling r for nested
// types and consts. Inference variables must have been handled by the
// caller (rustc structurally_relate_tys).
func StructurallyRelateTys(r TypeRelation, a, b *ty.Ty) (*ty.Ty, error) {
	ak, bk := a.Kind(), b.Kind()
	if ak == ty.Infer || bk == ty.Infer {
		base.Bugf("infer: var types encountered in StructurallyRelateTys: %v %v", a, b)
	}
	if ak == ty.Error || bk == ty.Error {
		return ty.Types.Error, nil
	}
	switch ak {
	case ty.Never, ty.Char, ty.Bool, ty.Int, ty.Uint, ty.Float, ty.Str:
		if a == b {
			return a, nil
		}
	case ty.Param:
		if bk == ty.Param && a.ParamTy().Index == b.ParamTy().Index {
			return a, nil
		}
	case ty.Adt:
		if bk == ty.Adt && a.DefId() == b.DefId() {
			if a.Args().IsEmpty() {
				return a, nil
			}
			return r.RelateTyArgs(a, b, a.DefId(), a.Args(), b.Args())
		}
	case ty.Foreign:
		if bk == ty.Foreign && a.DefId() == b.DefId() {
			return a, nil
		}
	case ty.Dynamic:
		if bk == ty.Dynamic {
			p, err := RelateExistentialPredicates(r, a, b, a.Preds(), b.Preds())
			if err != nil {
				return nil, err
			}
			if p == a.Preds() {
				return a, nil
			}
			return ty.NewDynamic(p), nil
		}
	case ty.Coroutine, ty.CoroutineWitness, ty.Closure, ty.CoroutineClosure:
		if bk == ak && a.DefId() == b.DefId() {
			args, err := RelateArgs(r, a.Args(), b.Args())
			if err != nil {
				return nil, err
			}
			if args == a.Args() {
				return a, nil
			}
			switch ak {
			case ty.Coroutine:
				return ty.NewCoroutine(a.DefId(), args), nil
			case ty.CoroutineWitness:
				return ty.NewCoroutineWitness(a.DefId(), args), nil
			case ty.Closure:
				return ty.NewClosure(a.DefId(), args), nil
			}
			return ty.NewCoroutineClosure(a.DefId(), args), nil
		}
	case ty.RawPtr, ty.Ref:
		if bk == ak {
			if a.Mutbl() != b.Mutbl() {
				return nil, errKind(ErrMutability)
			}
			v := Covariant
			if a.Mutbl() == ty.Mut {
				v = Invariant
			}
			e, err := relateWithVarianceTy(r, v, a.Elem(), b.Elem())
			if err != nil {
				return nil, err
			}
			if e == a.Elem() {
				return a, nil
			}
			if ak == ty.RawPtr {
				return ty.NewPtr(e, a.Mutbl()), nil
			}
			return ty.NewRef(e, a.Mutbl()), nil
		}
	case ty.Array:
		if bk == ty.Array {
			t, err := r.Tys(a.Elem(), b.Elem())
			if err != nil {
				return nil, err
			}
			n, err := r.Consts(a.ArrayLen(), b.ArrayLen())
			if err != nil {
				if te, ok := asTypeError(err); ok && te.Kind == ErrConstMismatch {
					return nil, &TypeError{Kind: ErrArraySize, Expected: ty.ConstArg(a.ArrayLen()), Found: ty.ConstArg(b.ArrayLen())}
				}
				return nil, err
			}
			if t == a.Elem() && n == a.ArrayLen() {
				return a, nil
			}
			return ty.NewArray(t, n), nil
		}
	case ty.Slice:
		if bk == ty.Slice {
			t, err := r.Tys(a.Elem(), b.Elem())
			if err != nil {
				return nil, err
			}
			if t == a.Elem() {
				return a, nil
			}
			return ty.NewSlice(t), nil
		}
	case ty.Tuple:
		if bk == ty.Tuple {
			as, bs := a.TupleFields().Slice(), b.TupleFields().Slice()
			if len(as) == len(bs) {
				var out []*ty.Ty
				for i := range as {
					t, err := r.Tys(as[i], bs[i])
					if err != nil {
						return nil, err
					}
					if out == nil {
						if t == as[i] {
							continue
						}
						out = make([]*ty.Ty, len(as))
						copy(out, as[:i])
					}
					out[i] = t
				}
				if out == nil {
					return a, nil
				}
				return ty.NewTup(out...), nil
			}
			if len(as) != 0 && len(bs) != 0 {
				return nil, errN(ErrTupleSize, len(as), len(bs))
			}
		}
	case ty.FnDef:
		if bk == ty.FnDef && a.DefId() == b.DefId() {
			if a.Args().IsEmpty() {
				return a, nil
			}
			return r.RelateTyArgs(a, b, a.DefId(), a.Args(), b.Args())
		}
	case ty.FnPtr:
		if bk == ty.FnPtr {
			s, err := RelateFnSig(r, a.FnSig(), b.FnSig())
			if err != nil {
				return nil, err
			}
			if s == a.FnSig() {
				return a, nil
			}
			return ty.NewFnPtr(s), nil
		}
	case ty.Alias:
		if bk == ty.Alias {
			al, err := RelateAliasTy(r, a.Alias(), b.Alias())
			if err != nil {
				return nil, err
			}
			if al.Args == a.Args() {
				return a, nil
			}
			return ty.NewAlias(al), nil
		}
	case ty.Pat:
		if bk == ty.Pat {
			t, err := r.Tys(a.Elem(), b.Elem())
			if err != nil {
				return nil, err
			}
			p, err := RelatePattern(r, a.Pattern(), b.Pattern())
			if err != nil {
				return nil, err
			}
			if t == a.Elem() && p == a.Pattern() {
				return a, nil
			}
			return ty.NewPat(t, p), nil
		}
	}
	return nil, errSorts(a, b)
}

// StructurallyRelateConsts relates a and b structurally. Inference
// variables must have been handled by the caller (rustc
// structurally_relate_consts).
func StructurallyRelateConsts(r TypeRelation, a, b *ty.Const) (*ty.Const, error) {
	ak, bk := a.Kind(), b.Kind()
	if ak == ty.ConstInfer || bk == ty.ConstInfer {
		base.Bugf("infer: var consts encountered in StructurallyRelateConsts: %v %v", a, b)
	}
	if ak == ty.ConstError {
		return a, nil
	}
	if bk == ty.ConstError {
		return b, nil
	}
	match := false
	switch {
	case ak == ty.ConstParam && bk == ty.ConstParam:
		match = a.ParamConst().Index == b.ParamConst().Index
	case ak == ty.ConstValue && bk == ty.ConstValue:
		av, bv := a.ValTree(), b.ValTree()
		switch {
		case av.IsLeaf() && bv.IsLeaf():
			match = av.Leaf() == bv.Leaf()
		case !av.IsLeaf() && !bv.IsLeaf() && len(av.Branch()) == len(bv.Branch()):
			match = true
			ab, bb := av.Branch(), bv.Branch()
			for i := range ab {
				if _, err := r.Consts(ab[i], bb[i]); err != nil {
					match = false
					break
				}
			}
		}
	case ak == ty.ConstUnevaluated && bk == ty.ConstUnevaluated:
		au, bu := a.Unevaluated(), b.Unevaluated()
		if au.Def != bu.Def {
			return nil, errConstMismatch(a, b)
		}
		args, err := RelateArgs(r, au.Args, bu.Args)
		if err != nil {
			return nil, err
		}
		if args == au.Args {
			return a, nil
		}
		return ty.NewUnevaluatedConst(ty.UnevaluatedConst{Def: au.Def, Args: args}), nil
	}
	if match {
		return a, nil
	}
	return nil, errConstMismatch(a, b)
}
