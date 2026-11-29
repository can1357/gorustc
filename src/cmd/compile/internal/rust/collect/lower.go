package collect

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/ty"
)

// HIR type lowering: a port of rustc_hir_analysis/src/hir_ty_lowering
// (mod.rs, generics.rs, bounds.rs, dyn_trait.rs). Lifetimes are erased:
// lifetime arguments, `for<..>` binders and outlives bounds do not exist in
// HIR or ty, so every region-related step of rustc is gone.
//
// rustc implements the lowering routines as methods of `dyn HirTyLowerer`;
// here they are package functions taking the lowering context cx as their
// first parameter.

// HirTyLowerer is a context that can lower type-system entities from HIR to
// ty (rustc HirTyLowerer). It is implemented by [ItemCtxt] for item
// signatures and by the type checker's FnCtxt for bodies, where `_` and
// elided parts become inference variables.
type HirTyLowerer interface {
	// Tcx returns the query context of the goroutine doing the lowering.
	Tcx() *middle.Ctxt
	// ItemDefId returns the overarching item whose constituents get
	// lowered.
	ItemDefId() base.DefId
	// TyInfer returns the type to use when a type is omitted (`_`, or an
	// argument for param that was not written).
	TyInfer(param *ty.GenericParamDef, span base.Span) *ty.Ty
	// CtInfer returns the const to use when a const is omitted.
	CtInfer(param *ty.GenericParamDef, span base.Span) *ty.Const
	// RegisterTraitAscriptionBounds records the bounds of an `impl Trait`
	// in a binding position.
	RegisterTraitAscriptionBounds(bounds []ty.SpannedPredicate, id hir.HirId, span base.Span)
	// ProbeTyParamBounds returns the bounds `T: Trait` in scope for type
	// parameter param (or the trait for `Self`) whose trait may define an
	// associated item named assocName.
	ProbeTyParamBounds(span base.Span, param base.DefId, assocName string) []ty.SpannedPredicate
	// SelectInherentAssocCandidates filters inherent associated item
	// candidates applicable to selfTy.
	SelectInherentAssocCandidates(span base.Span, selfTy *ty.Ty, cands []InherentAssocCandidate) []InherentAssocCandidate
	// LowerAssocItemPath lowers a path to an associated item of the trait
	// traitRef to the item and its arguments.
	LowerAssocItemPath(span base.Span, itemDef base.DefId, seg *hir.PathSegment, traitRef ty.TraitRef) (base.DefId, ty.GenericArgs)
	// LowerFnSig lowers the inputs and output of a fn declaration.
	LowerFnSig(decl *hir.FnDecl, generics *hir.Generics, id hir.HirId, hirTy *hir.Ty) ([]*ty.Ty, *ty.Ty)
	// ProbeAdt returns the ADT of t, which may need normalization; nil if
	// t is not an ADT.
	ProbeAdt(span base.Span, t *ty.Ty) *ty.AdtDef
	// RecordTy records the lowered type of a HIR node.
	RecordTy(id hir.HirId, t *ty.Ty, span base.Span)
}

// InherentAssocCandidate is an associated item of an inherent impl found by
// name (rustc InherentAssocCandidate).
type InherentAssocCandidate struct {
	Impl      base.DefId
	AssocItem base.DefId
	Scope     base.DefId
}

// PredicateFilterKind selects which bounds a lowering collects.
type PredicateFilterKind uint8

const (
	// FilterAll: all predicates.
	FilterAll PredicateFilterKind = iota
	// FilterSelfOnly: only bounds on the self type.
	FilterSelfOnly
	// FilterSelfTraitThatDefines: only `Self: Trait` bounds whose trait
	// may define the associated item AssocName (avoids cycles when
	// resolving `T::Assoc`).
	FilterSelfTraitThatDefines
	// FilterSelfAndAssociatedTypeBounds: `Self: Trait` bounds and the
	// bounds on their associated item constraints.
	FilterSelfAndAssociatedTypeBounds
)

// PredicateFilter is rustc's PredicateFilter (the `[const]` filters do
// not exist: const traits are plain traits here).
type PredicateFilter struct {
	Kind      PredicateFilterKind
	AssocName string
}

// Common filters.
var (
	FilterAllPreds  = PredicateFilter{Kind: FilterAll}
	FilterSelfPreds = PredicateFilter{Kind: FilterSelfOnly}
)

// ImpliedBoundsKind is the variant of an [ImpliedBoundsContext].
type ImpliedBoundsKind uint8

const (
	// ImpliedTraitDef: the supertraits of trait Def.
	ImpliedTraitDef ImpliedBoundsKind = iota
	// ImpliedTyParam: the bounds of type parameter Def, whose where
	// clauses are Where.
	ImpliedTyParam
	// ImpliedAssocTypeOrImplTrait: an associated type, opaque type or
	// trait object.
	ImpliedAssocTypeOrImplTrait
)

// ImpliedBoundsContext says what implicit bounds are being added to
// (rustc ImpliedBoundsContext).
type ImpliedBoundsContext struct {
	Kind  ImpliedBoundsKind
	Def   base.DefId
	Where []*hir.WherePredicate
}

// AssocTag says which kind of associated item a path names.
type AssocTag = ty.AssocKind

// GenericPathSegment says that segment Index of a value path carries the
// generic arguments of Def (rustc GenericPathSegment).
type GenericPathSegment struct {
	Def   base.DefId
	Index int
}

// GenericArgsLowerer supplies the arguments of each level of a path to
// [LowerGenericArgs] (rustc GenericArgsLowerer).
type GenericArgsLowerer interface {
	// ArgsForDefId returns the arguments written for def's own parameters
	// (nil if none) and whether missing ones are to be inferred.
	ArgsForDefId(def base.DefId) (*hir.GenericArgs, bool)
	// ProvidedKind lowers a written argument for param.
	ProvidedKind(preceding []ty.GenericArg, param *ty.GenericParamDef, arg hir.GenericArg) ty.GenericArg
	// InferredKind produces the argument of a parameter nothing was
	// written for.
	InferredKind(preceding []ty.GenericArg, param *ty.GenericParamDef, inferArgs bool) ty.GenericArg
}

// ---- conversions ----

func lowerIntTy(t hir.IntTy) ty.IntTy {
	switch t {
	case hir.I8:
		return ty.I8
	case hir.I16:
		return ty.I16
	case hir.I32:
		return ty.I32
	case hir.I64:
		return ty.I64
	case hir.I128:
		return ty.I128
	}
	return ty.Isize
}

func lowerUintTy(t hir.UintTy) ty.UintTy { return lowerIntTy(hir.IntTy(t)).ToUnsigned() }

func lowerFloatTy(t hir.FloatTy) ty.FloatTy { return ty.FloatTy(t) }

// LowerPrimTy returns the type of a primitive type path.
func LowerPrimTy(p hir.PrimTy) *ty.Ty {
	if it, ok := p.IntTy(); ok {
		return ty.NewInt(lowerIntTy(it))
	}
	if ut, ok := p.UintTy(); ok {
		return ty.NewUint(lowerUintTy(ut))
	}
	if ft, ok := p.FloatTy(); ok {
		return ty.NewFloat(lowerFloatTy(ft))
	}
	switch p {
	case hir.PrimBool:
		return ty.Types.Bool
	case hir.PrimChar:
		return ty.Types.Char
	}
	return ty.Types.Str
}

// LowerAbi converts a HIR ABI to the ty ABI.
func LowerAbi(a hir.ExternAbi) ty.Abi {
	r, ok := ty.ParseAbi(a.String())
	if !ok {
		base.Bugf("collect: unknown ABI %s", a)
	}
	return r
}

func lowerSafety(s hir.Safety) ty.Safety {
	if s == hir.Unsafe {
		return ty.Unsafe
	}
	return ty.Safe
}

func lowerMutbl(m hir.Mutability) ty.Mutability {
	if m == hir.Mut {
		return ty.Mut
	}
	return ty.Immut
}

func lowerConstness(c hir.Constness) ty.Constness {
	if c.IsConst() {
		return ty.ConstnessConst
	}
	return ty.ConstnessNotConst
}

// ---- generic arguments of paths ----

// LowerGenericArgsOfPathSegment lowers the generic arguments written on a
// path segment naming def (rustc lower_generic_args_of_path_segment).
func LowerGenericArgsOfPathSegment(cx HirTyLowerer, span base.Span, def base.DefId, seg *hir.PathSegment) ty.GenericArgs {
	return LowerGenericArgsOfPath(cx, span, def, nil, seg, nil)
}

// pathArgsCtxt is the GenericArgsLowerer of a single path segment.
type pathArgsCtxt struct {
	cx        HirTyLowerer
	def       base.DefId
	args      *hir.GenericArgs
	span      base.Span
	inferArgs bool
}

func (c *pathArgsCtxt) ArgsForDefId(def base.DefId) (*hir.GenericArgs, bool) {
	if def == c.def {
		return c.args, c.inferArgs
	}
	return nil, false
}

func (c *pathArgsCtxt) ProvidedKind(preceding []ty.GenericArg, param *ty.GenericParamDef, arg hir.GenericArg) ty.GenericArg {
	tcx := c.cx.Tcx()
	switch a := arg.(type) {
	case *hir.Ty:
		if param.Kind == ty.TypeParamKind {
			return ty.TypeArg(LowerTy(c.cx, a))
		}
	case *hir.InferArg:
		if param.Kind == ty.TypeParamKind {
			return ty.TypeArg(LowerTy(c.cx, a.ToTy()))
		}
		return ty.ConstArg(c.cx.CtInfer(param, a.Span))
	case *hir.ConstArg:
		if param.Kind == ty.ConstParamKind {
			ct := ty.Instantiate(tcx.TypeOf(param.Def), ty.NewArgs(preceding...))
			return ty.ConstArg(LowerConstArg(c.cx, a, ct))
		}
	}
	base.Bugf("collect: mismatched path argument for parameter %s: found %T", param.Name, arg)
	return ty.GenericArg{}
}

func (c *pathArgsCtxt) InferredKind(preceding []ty.GenericArg, param *ty.GenericParamDef, inferArgs bool) ty.GenericArg {
	tcx := c.cx.Tcx()
	if param.Kind == ty.TypeParamKind {
		switch {
		case !inferArgs && param.HasDefault:
			return ty.TypeArg(ty.Instantiate(tcx.TypeOf(param.Def), ty.NewArgs(preceding...)))
		case inferArgs:
			return ty.TypeArg(c.cx.TyInfer(param, c.span))
		}
		base.Bugf("collect: missing type argument for %s at %v", param.Name, c.span)
	}
	if !inferArgs && param.HasDefault {
		return ty.ConstArg(ty.Instantiate(tcx.ConstParamDefault(param.Def), ty.NewArgs(preceding...)))
	}
	if inferArgs {
		return ty.ConstArg(c.cx.CtInfer(param, c.span))
	}
	base.Bugf("collect: missing const argument for %s at %v", param.Name, c.span)
	return ty.GenericArg{}
}

// LowerGenericArgsOfPath lowers the generic arguments of a path segment
// naming def, given the arguments of def's parents and, for traits, the
// self type (rustc lower_generic_args_of_path). Associated item constraints
// are not handled here.
func LowerGenericArgsOfPath(cx HirTyLowerer, span base.Span, def base.DefId, parentArgs []ty.GenericArg, seg *hir.PathSegment, selfTy *ty.Ty) ty.GenericArgs {
	tcx := cx.Tcx()
	g := tcx.GenericsOf(def)
	if g.HasSelf {
		if g.Parent.IsValid() {
			if len(parentArgs) == 0 {
				base.Bugf("collect: missing parent args for %s", tcx.DefPathStr(def))
			}
		} else if selfTy == nil {
			base.Bugf("collect: missing self type for %s", tcx.DefPathStr(def))
		}
	} else if selfTy != nil {
		base.Bugf("collect: self type given for %s", tcx.DefPathStr(def))
	}
	if g.IsOwnEmpty() {
		return ty.NewArgs(parentArgs...)
	}
	ctx := &pathArgsCtxt{cx: cx, def: def, args: seg.Args, span: span, inferArgs: seg.InferArgs}
	return LowerGenericArgs(cx, def, parentArgs, selfTy != nil, selfTy, ctx)
}

// LowerGenericArgs builds the arguments of def walking down its parents
// (rustc lower_generic_args): arguments already in parentArgs are reused,
// `Self` comes from selfTy, the rest from ctx.
func LowerGenericArgs(cx HirTyLowerer, def base.DefId, parentArgs []ty.GenericArg, hasSelf bool, selfTy *ty.Ty, ctx GenericArgsLowerer) ty.GenericArgs {
	tcx := cx.Tcx()
	type level struct {
		def base.DefId
		g   *ty.Generics
	}
	g := tcx.GenericsOf(def)
	stack := []level{{def, g}}
	for p := g; p.Parent.IsValid(); {
		pd := p.Parent
		p = tcx.GenericsOf(pd)
		stack = append(stack, level{pd, p})
	}
	args := make([]ty.GenericArg, 0, g.Count())
	for len(stack) > 0 {
		lv := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		params := lv.g.OwnParams
		i := 0
		for i < len(params) && int(params[i].Index) < len(parentArgs) {
			args = append(args, parentArgs[params[i].Index])
			i++
		}
		if hasSelf && i < len(params) && params[i].Index == 0 && params[i].Kind == ty.TypeParamKind {
			if len(args) != 0 {
				base.Bugf("collect: Self after arguments")
			}
			if selfTy != nil {
				args = append(args, ty.TypeArg(selfTy))
			} else {
				args = append(args, ctx.InferredKind(args, &params[i], true))
			}
			i++
		}
		written, inferArgs := ctx.ArgsForDefId(lv.def)
		var hargs []hir.GenericArg
		if written != nil {
			hargs = written.Args
		}
		j := 0
		for ; i < len(params); i++ {
			p := &params[i]
			if j < len(hargs) {
				args = append(args, ctx.ProvidedKind(args, p, hargs[j]))
				j++
				continue
			}
			args = append(args, ctx.InferredKind(args, p, inferArgs))
		}
		if j < len(hargs) {
			base.Bugf("collect: too many generic arguments for %s", tcx.DefPathStr(lv.def))
		}
	}
	return ty.NewArgs(args...)
}

// LowerGenericArgsOfAssocItem lowers the arguments of a path to an
// associated item given its parent's arguments (rustc
// lower_generic_args_of_assoc_item).
func LowerGenericArgsOfAssocItem(cx HirTyLowerer, span base.Span, itemDef base.DefId, seg *hir.PathSegment, parentArgs ty.GenericArgs) ty.GenericArgs {
	return LowerGenericArgsOfPath(cx, span, itemDef, parentArgs.Slice(), seg, nil)
}

// ---- trait refs and bounds ----

// LowerImplTraitRef lowers the trait reference of an impl header (rustc
// lower_impl_trait_ref).
func LowerImplTraitRef(cx HirTyLowerer, tr *hir.TraitRef, selfTy *ty.Ty) ty.TraitRef {
	def, ok := tr.TraitDefId()
	if !ok {
		base.Bugf("collect: unresolved trait in impl header")
	}
	return LowerMonoTraitRef(cx, tr.Path.Span, def, selfTy, tr.Path.LastSegment())
}

// LowerMonoTraitRef lowers a trait reference given its self type,
// prohibiting associated item constraints (rustc lower_mono_trait_ref).
func LowerMonoTraitRef(cx HirTyLowerer, span base.Span, trait base.DefId, selfTy *ty.Ty, seg *hir.PathSegment) ty.TraitRef {
	args := LowerGenericArgsOfPath(cx, span, trait, nil, seg, selfTy)
	return ty.TraitRef{Def: trait, Args: args}
}

// LowerPolyTraitRef lowers a trait bound for selfTy into bounds, with the
// projection predicates of its associated item constraints (rustc
// lower_poly_trait_ref). `?Trait` and `PointeeSized` bounds produce nothing.
func LowerPolyTraitRef(cx HirTyLowerer, ptr *hir.PolyTraitRef, selfTy *ty.Ty, bounds *[]ty.SpannedPredicate, filter PredicateFilter) {
	tcx := cx.Tcx()
	trait, ok := ptr.TraitRef.TraitDefId()
	if !ok {
		base.Bugf("collect: unresolved trait bound at %v", ptr.Span)
	}
	var transient bool
	switch ptr.Modifiers.Polarity {
	case hir.BoundPositive:
		transient = tcx.IsLangItem(trait, middle.LangItemPointeeSized)
	case hir.BoundMaybe:
		transient = true
	}
	out := bounds
	if transient {
		out = new([]ty.SpannedPredicate)
	}
	polarity := ty.Positive
	if ptr.Modifiers.Polarity == hir.BoundNegative {
		polarity = ty.Negative
	}
	seg := ptr.TraitRef.Path.LastSegment()
	args := LowerGenericArgsOfPath(cx, ptr.TraitRef.Path.Span, trait, nil, seg, selfTy)
	tr := ty.TraitRef{Def: trait, Args: args}
	switch filter.Kind {
	case FilterAll, FilterSelfOnly, FilterSelfTraitThatDefines, FilterSelfAndAssociatedTypeBounds:
		b := ty.SpannedPredicate{Pred: ty.NewTraitPredicate(ty.TraitPredicate{TraitRef: tr, Polarity: polarity}), Span: ptr.Span}
		if tcx.IsLangItem(trait, middle.LangItemSized) {
			*out = append(*out, ty.SpannedPredicate{})
			copy((*out)[1:], (*out)[:len(*out)-1])
			(*out)[0] = b
		} else {
			*out = append(*out, b)
		}
	}
	if polarity == ty.Negative {
		return
	}
	for _, c := range seg.GenericArgsOf().Constraints {
		lowerAssocItemConstraint(cx, ptr.TraitRef.HirRefId, tr, c, out, ptr.TraitRef.Path.Span, filter)
	}
}

// LowerBounds lowers the trait bounds of paramTy into bounds (rustc
// lower_bounds).
func LowerBounds(cx HirTyLowerer, paramTy *ty.Ty, hirBounds []*hir.PolyTraitRef, bounds *[]ty.SpannedPredicate, filter PredicateFilter) {
	tcx := cx.Tcx()
	for _, b := range hirBounds {
		if filter.Kind == FilterSelfTraitThatDefines {
			trait, ok := b.TraitRef.TraitDefId()
			if !ok || !traitMayDefineAssocItem(tcx, trait, filter.AssocName) {
				continue
			}
		}
		LowerPolyTraitRef(cx, b, paramTy, bounds, filter)
	}
}

// traitMayDefineAssocItem reports whether trait or one of its supertraits
// may define an associated item named name (rustc
// trait_may_define_assoc_item).
func traitMayDefineAssocItem(tcx *middle.Ctxt, trait base.DefId, name string) bool {
	for _, d := range tcx.SupertraitDefIds(trait) {
		if len(tcx.AssociatedItems(d).FilterByNameUnhygienic(name)) > 0 {
			return true
		}
	}
	return false
}

// lowerAssocItemConstraint lowers `Assoc = T`, `Assoc: Bound` of a trait
// ref (rustc lower_assoc_item_constraint).
func lowerAssocItemConstraint(cx HirTyLowerer, hirRefId hir.HirId, tr ty.TraitRef, c *hir.AssocItemConstraint, bounds *[]ty.SpannedPredicate, pathSpan base.Span, filter PredicateFilter) {
	tcx := cx.Tcx()
	if c.GenArgs != nil && c.GenArgs.Parenthesized == hir.ParenReturnTypeNotation {
		base.Unsupportedf(c.Span, "return type notation `%s(..)` in a bound", c.Ident.Name)
	}
	tag := ty.AssocType
	if _, isConst := c.TermConst(); isConst {
		tag = ty.AssocConst
	}
	candidate := tr
	if !probeTraitThatDefinesAssocItem(tcx, tr.Def, tag, c.Ident.Name) {
		candidate = probeSingleBoundForAssocItem(cx, tcx.Supertraits(tr), tag, c.Ident.Name, pathSpan)
	}
	item := probeAssocItem(tcx, c.Ident.Name, tag, candidate.Def)
	if item == nil {
		base.Bugf("collect: associated item %s not found", c.Ident.Name)
	}
	seg := &hir.PathSegment{Ident: c.Ident, HirId: c.HirId, Res: hir.ErrRes, Args: c.GenArgs}
	aliasArgs := LowerGenericArgsOfAssocItem(cx, pathSpan, item.Def, seg, candidate.Args)
	switch k := c.Kind.(type) {
	case *hir.ConstraintEquality:
		var term ty.Term
		var alias ty.AliasTerm
		switch t := k.Term.(type) {
		case *hir.Ty:
			term = ty.TypeTerm(LowerTy(cx, t))
			alias = ty.AliasTerm{Kind: ty.ProjectionTy, Def: item.Def, Args: aliasArgs}
		case *hir.ConstArg:
			ct := ty.Instantiate(tcx.TypeOf(item.Def), aliasArgs)
			term = ty.ConstTerm(LowerConstArg(cx, t, ct))
			alias = ty.AliasTerm{Kind: ty.ProjectionConst, Def: item.Def, Args: aliasArgs}
		}
		switch filter.Kind {
		case FilterAll, FilterSelfOnly, FilterSelfAndAssociatedTypeBounds:
			*bounds = append(*bounds, ty.SpannedPredicate{
				Pred: ty.NewProjectionPredicate(ty.ProjectionPredicate{Alias: alias, Term: term}),
				Span: c.Span,
			})
		}
	case *hir.ConstraintBound:
		switch filter.Kind {
		case FilterAll, FilterSelfAndAssociatedTypeBounds:
			LowerBounds(cx, ty.NewProjection(item.Def, aliasArgs), k.Bounds, bounds, filter)
		}
	}
}

func probeTraitThatDefinesAssocItem(tcx *middle.Ctxt, trait base.DefId, tag AssocTag, name string) bool {
	return tcx.AssociatedItems(trait).FindByNameAndKind(name, tag) != nil
}

// probeAssocItem finds the associated item named name of kind tag in scope
// (a trait or impl). Hygienic comparison of the identifier is not done
// (assoc items generated by macros 2.0 with clashing names are not
// distinguished).
func probeAssocItem(tcx *middle.Ctxt, name string, tag AssocTag, scope base.DefId) *ty.AssocItem {
	return tcx.AssociatedItems(scope).FindByNameAndKind(name, tag)
}

// probeSingleBoundForAssocItem picks the one candidate whose trait defines
// the associated item (rustc probe_single_bound_for_assoc_item), applying
// the supertrait-shadowing rule when the feature is on.
func probeSingleBoundForAssocItem(cx HirTyLowerer, candidates []ty.TraitRef, tag AssocTag, name string, span base.Span) ty.TraitRef {
	tcx := cx.Tcx()
	var matching []ty.TraitRef
	for _, c := range candidates {
		if probeTraitThatDefinesAssocItem(tcx, c.Def, tag, name) {
			matching = append(matching, c)
		}
	}
	switch len(matching) {
	case 0:
		base.Bugf("collect: associated item `%s` not found for bound at %v", name, span)
	case 1:
		return matching[0]
	}
	if tcx.FeatureEnabled(cx.ItemDefId().Krate, "supertrait_item_shadowing") {
		if t, ok := collapseCandidatesToSubtraitPick(tcx, matching); ok {
			return t
		}
	}
	base.Bugf("collect: ambiguous associated item `%s` at %v", name, span)
	return ty.TraitRef{}
}

func collapseCandidatesToSubtraitPick(tcx *middle.Ctxt, matching []ty.TraitRef) (ty.TraitRef, bool) {
	defSet := func(d base.DefId) map[base.DefId]bool {
		m := map[base.DefId]bool{}
		for _, s := range tcx.SupertraitDefIds(d) {
			m[s] = true
		}
		return m
	}
	child := matching[0]
	supers := defSet(child.Def)
	remaining := matching[1:]
	for len(remaining) > 0 {
		progress := false
		var next []ty.TraitRef
		for _, r := range remaining {
			if supers[r.Def] {
				progress = true
				continue
			}
			rs := defSet(r.Def)
			if rs[child.Def] {
				child, supers, progress = r, rs, true
				continue
			}
			next = append(next, r)
		}
		if !progress {
			return ty.TraitRef{}, false
		}
		remaining = next
	}
	return child, true
}

// probeSingleTyParamBoundForAssocItem resolves `T::Name` for a type
// parameter (or `Self` of a trait) param (rustc
// probe_single_ty_param_bound_for_assoc_item).
func probeSingleTyParamBoundForAssocItem(cx HirTyLowerer, param base.DefId, tag AssocTag, name string, span base.Span) ty.TraitRef {
	tcx := cx.Tcx()
	preds := cx.ProbeTyParamBounds(span, param, name)
	var trs []ty.TraitRef
	for _, sp := range preds {
		if t, ok := sp.Pred.AsTrait(); ok {
			trs = append(trs, t.TraitRef)
		}
	}
	return probeSingleBoundForAssocItem(cx, tcx.TransitiveBoundsThatDefineAssocItem(trs, name), tag, name, span)
}

// ---- implicit bounds ----

func collectBound(tcx *middle.Ctxt, hirBounds []*hir.PolyTraitRef, ctx ImpliedBoundsContext, target base.DefId) (positive, maybe, negative bool, span base.Span) {
	visit := func(bs []*hir.PolyTraitRef) {
		for _, p := range bs {
			r := p.TraitRef.Path.Res
			if !r.IsDef(base.DefTrait) || r.DefId != target {
				continue
			}
			switch p.Modifiers.Polarity {
			case hir.BoundMaybe:
				maybe = true
			case hir.BoundNegative:
				negative = true
			default:
				positive = true
			}
			span = p.Span
		}
	}
	visit(hirBounds)
	if ctx.Kind == ImpliedTyParam {
		for _, w := range ctx.Where {
			if w.IsParamBound(ctx.Def) {
				visit(w.Bounds)
			}
		}
	}
	return
}

func addTraitBoundFront(bounds *[]ty.SpannedPredicate, selfTy *ty.Ty, trait base.DefId, span base.Span) {
	p := ty.NewTraitRef(trait, ty.TypeArg(selfTy)).ToPredicate()
	*bounds = append(*bounds, ty.SpannedPredicate{})
	copy((*bounds)[1:], (*bounds)[:len(*bounds)-1])
	(*bounds)[0] = ty.SpannedPredicate{Pred: p, Span: span}
}

// AddImplicitBounds adds the implicit sizedness bounds of a type
// parameter, associated type, opaque type, trait or trait object (rustc
// add_implicit_bounds; experimental default bounds are not supported).
func AddImplicitBounds(cx HirTyLowerer, bounds *[]ty.SpannedPredicate, selfTy *ty.Ty, hirBounds []*hir.PolyTraitRef, ctx ImpliedBoundsContext, span base.Span, includeSized bool) {
	tcx := cx.Tcx()
	if tcx.HasAttr(middle.CrateRoot(cx.ItemDefId().Krate), "rustc_no_implicit_bounds") {
		return
	}
	if !includeSized {
		return
	}
	metaSized := tcx.RequireLangItem(middle.LangItemMetaSized, span)
	pointeeSized := tcx.RequireLangItem(middle.LangItemPointeeSized, span)
	if ctx.Kind == ImpliedTraitDef {
		if ctx.Def == pointeeSized || tcx.TraitIsAuto(ctx.Def) {
			return
		}
	}
	sized := tcx.RequireLangItem(middle.LangItemSized, span)
	sp, sm, sn, sSpan := collectBound(tcx, hirBounds, ctx, sized)
	mp, mm, mn, _ := collectBound(tcx, hirBounds, ctx, metaSized)
	pp, pm, pn, _ := collectBound(tcx, hirBounds, ctx, pointeeSized)
	metaAny := mp || mm || mn
	pointeeAny := pp || pm || pn
	switch {
	case (sm || sn) && !sp && !metaAny && !pointeeAny:
		addTraitBoundFront(bounds, selfTy, metaSized, sSpan)
	case !(sp || sm || sn) && !metaAny && !pointeeAny:
		if ctx.Kind == ImpliedTraitDef {
			addTraitBoundFront(bounds, selfTy, metaSized, span)
		} else {
			addTraitBoundFront(bounds, selfTy, sized, span)
		}
	}
}

// ---- types ----

// LowerTy lowers a HIR type (rustc lower_ty).
func LowerTy(cx HirTyLowerer, t *hir.Ty) *ty.Ty {
	tcx := cx.Tcx()
	var r *ty.Ty
	switch k := t.Kind.(type) {
	case *hir.TySlice:
		r = ty.NewSlice(LowerTy(cx, k.Elem))
	case *hir.TyPtr:
		r = ty.NewPtr(LowerTy(cx, k.Elem), lowerMutbl(k.Mutbl))
	case *hir.TyRef:
		r = ty.NewRef(LowerTy(cx, k.Elem), lowerMutbl(k.Mutbl))
	case *hir.TyNever:
		r = ty.Types.Never
	case *hir.TyTup:
		elems := make([]*ty.Ty, len(k.Elems))
		for i, e := range k.Elems {
			elems[i] = LowerTy(cx, e)
		}
		r = ty.NewTup(elems...)
	case *hir.FnPtrTy:
		r = ty.NewFnPtr(LowerFnTy(cx, t.HirId, k.Safety, k.Abi, k.Decl, nil, t))
	case *hir.UnsafeBinderTy:
		base.Unsupportedf(t.Span, "unsafe binder types")
	case *hir.TyTraitObject:
		r = LowerTraitObjectTy(cx, t.Span, t.HirId, k.Bounds, k.Syntax)
	case *hir.TyPath:
		switch q := k.QPath.(type) {
		case *hir.QPathResolved:
			if a := q.Path.LastSegment().Args; a != nil && a.Parenthesized == hir.ParenReturnTypeNotation {
				base.Unsupportedf(t.Span, "return type notation")
			}
			var selfTy *ty.Ty
			if q.QSelf != nil {
				selfTy = LowerTy(cx, q.QSelf)
			}
			r = LowerResolvedTyPath(cx, selfTy, q.Path, t.HirId, false)
		case *hir.QPathTypeRelative:
			if a := q.Segment.Args; a != nil && a.Parenthesized == hir.ParenReturnTypeNotation {
				base.Unsupportedf(t.Span, "return type notation")
			}
			selfTy := LowerTy(cx, q.QSelf)
			r, _, _ = LowerTypeRelativeTyPath(cx, selfTy, q.QSelf, q.Segment, t.HirId, t.Span, false)
		}
	case *hir.OpaqueTy:
		var inTrait base.DefId = base.NoDef
		switch k.Origin.Kind {
		case hir.OriginFnReturn, hir.OriginAsyncFn:
			if k.Origin.InTraitOrImpl == hir.RpitTrait {
				inTrait = k.Origin.Parent
			}
		}
		r = lowerOpaqueTy(cx, k.DefId, inTrait)
	case *hir.TyTraitAscription:
		self := cx.TyInfer(nil, t.Span)
		var bounds []ty.SpannedPredicate
		LowerBounds(cx, self, k.Bounds, &bounds, FilterAllPreds)
		AddImplicitBounds(cx, &bounds, self, k.Bounds, ImpliedBoundsContext{Kind: ImpliedAssocTypeOrImplTrait}, t.Span, true)
		cx.RegisterTraitAscriptionBounds(bounds, t.HirId, t.Span)
		r = self
	case *hir.TyArray:
		n := LowerConstArg(cx, k.Len, ty.Types.Usize)
		r = ty.NewArray(LowerTy(cx, k.Elem), n)
	case *hir.TyInfer:
		r = cx.TyInfer(nil, t.Span)
	case *hir.TyPattern:
		b := LowerTy(cx, k.Base)
		r = ty.NewPat(b, lowerPatTyPat(cx, b, k.Pat))
		cx.RecordTy(k.Pat.HirId, b, k.Pat.Span)
	case *hir.TyFieldOf:
		base.Unsupportedf(t.Span, "field_of! types (field projections)")
	case *hir.TyView:
		base.Unsupportedf(t.Span, "view types")
	case *hir.TyErr:
		r = ty.Types.Error
	default:
		base.Bugf("collect: unknown type kind %T", t.Kind)
	}
	_ = tcx
	cx.RecordTy(t.HirId, r, t.Span)
	return r
}

func lowerPatTyPat(cx HirTyLowerer, t *ty.Ty, p *hir.TyPat) *ty.Pattern {
	switch k := p.Kind.(type) {
	case *hir.TyPatRange:
		switch t.Kind() {
		case ty.Int, ty.Uint, ty.Char:
		default:
			base.Bugf("collect: invalid base type %v for range pattern", t)
		}
		return ty.NewRangePattern(LowerConstArg(cx, k.Start, t), LowerConstArg(cx, k.End, t))
	case *hir.TyPatNotNull:
		return ty.NotNullPattern
	case *hir.TyPatOr:
		ps := make([]*ty.Pattern, len(k.Pats))
		for i, q := range k.Pats {
			ps[i] = lowerPatTyPat(cx, t, q)
		}
		return ty.NewOrPattern(ps...)
	}
	base.Bugf("collect: malformed pattern type at %v", p.Span)
	return nil
}

// lowerOpaqueTy lowers an `impl Trait` type; inTrait is the trait method
// of an RPITIT, which lowers to a projection of the synthesized associated
// type (rustc lower_opaque_ty).
func lowerOpaqueTy(cx HirTyLowerer, def base.DefId, inTrait base.DefId) *ty.Ty {
	tcx := cx.Tcx()
	if inTrait.IsValid() {
		rpitit := rpititOfOpaque(tcx, inTrait, def)
		return ty.NewProjection(rpitit, tcx.IdentityArgs(rpitit))
	}
	return ty.NewOpaque(def, tcx.IdentityArgs(def))
}

// rpititOfOpaque returns the synthesized associated type of trait method
// fn for its `impl Trait` opaque.
func rpititOfOpaque(tcx *middle.Ctxt, fn, opaque base.DefId) base.DefId {
	trait := tcx.Parent(fn)
	for _, r := range tcx.AssociatedTypesForImplTraitsInTraitOrImpl(trait)[fn] {
		if tcx.AssociatedItem(r).RpititOpaque == opaque {
			return r
		}
	}
	base.Bugf("collect: no RPITIT associated type for %s", tcx.DefPathDebugStr(opaque))
	return base.NoDef
}

// LowerFnTy lowers a fn signature (fn pointer types, fn items) (rustc
// lower_fn_ty).
func LowerFnTy(cx HirTyLowerer, id hir.HirId, safety hir.Safety, abi hir.ExternAbi, decl *hir.FnDecl, generics *hir.Generics, hirTy *hir.Ty) *ty.FnSig {
	inputs, output := cx.LowerFnSig(decl, generics, id, hirTy)
	sig := ty.NewFnSig(inputs, output, decl.CVariadic, lowerSafety(safety), LowerAbi(abi))
	if decl.Splatted >= 0 {
		sig = sig.WithSplatted(decl.Splatted)
	}
	return sig
}

// LowerTyParam returns the type of type parameter param (rustc
// lower_ty_param).
func LowerTyParam(tcx *middle.Ctxt, param base.DefId) *ty.Ty {
	owner := tcx.HirTyParamOwner(param)
	idx, ok := tcx.GenericsOf(owner).ParamDefIdToIndex[param]
	if !ok {
		base.Bugf("collect: type parameter %s not in generics of its owner", tcx.DefPathDebugStr(param))
	}
	return ty.NewParam(idx, tcx.HirTyParamName(param))
}

// LowerConstParam returns the const of const parameter param (rustc
// lower_const_param).
func LowerConstParam(tcx *middle.Ctxt, param base.DefId) *ty.Const {
	owner := tcx.Parent(param)
	idx, ok := tcx.GenericsOf(owner).ParamDefIdToIndex[param]
	if !ok {
		base.Bugf("collect: const parameter %s not in generics of its owner", tcx.DefPathDebugStr(param))
	}
	return ty.NewParamConst(idx, tcx.ItemName(param))
}

// typeAliasIsChecked reports whether a type alias must be kept as a free
// alias: crates with `checked_type_aliases`, or aliases mentioning `impl
// Trait` (rustc type_alias_is_checked).
func typeAliasIsChecked(tcx *middle.Ctxt, def base.DefId) bool {
	if tcx.HasAttr(def, "rustc_unchecked_type_alias") {
		return false
	}
	if tcx.FeatureEnabled(def.Krate, "checked_type_aliases") {
		return true
	}
	k := tcx.HirExpectItem(def).Kind.(*hir.ItemTyAlias)
	f := &opaqueFinder{}
	f.Self = f
	f.VisitTy(k.Ty)
	return f.found
}

type opaqueFinder struct {
	hir.VisitorBase
	found bool
}

func (f *opaqueFinder) VisitTy(t *hir.Ty) {
	if f.found {
		return
	}
	if _, ok := t.Kind.(*hir.OpaqueTy); ok {
		f.found = true
		return
	}
	hir.WalkTy(f, t)
}

func lowerPathSegment(cx HirTyLowerer, span base.Span, def base.DefId, seg *hir.PathSegment) *ty.Ty {
	tcx := cx.Tcx()
	args := LowerGenericArgsOfPathSegment(cx, span, def, seg)
	if tcx.DefKind(def) == base.DefTyAlias && typeAliasIsChecked(tcx, def) {
		return ty.NewAlias(ty.AliasTy{Kind: ty.Free, Def: def, Args: args})
	}
	return ty.Instantiate(tcx.TypeOf(def), args)
}

// LowerResolvedTyPath lowers a resolved path in type position (rustc
// lower_resolved_ty_path). permitVariants makes an enum variant path lower
// to its enum type.
func LowerResolvedTyPath(cx HirTyLowerer, selfTy *ty.Ty, path *hir.Path, id hir.HirId, permitVariants bool) *ty.Ty {
	tcx := cx.Tcx()
	span := path.Span
	res := path.Res
	switch res.Kind {
	case hir.ResDef:
		switch res.Def.Tag {
		case base.DefOpaqueTy:
			args := LowerGenericArgsOfPathSegment(cx, span, res.DefId, path.LastSegment())
			return ty.NewOpaque(res.DefId, args)
		case base.DefEnum, base.DefTyAlias, base.DefStruct, base.DefUnion, base.DefForeignTy:
			return lowerPathSegment(cx, span, res.DefId, path.LastSegment())
		case base.DefVariant:
			if permitVariants {
				segs := ProbeGenericPathSegments(cx, path.Segments, nil, res.Def, res.DefId, span)
				gs := segs[len(segs)-1]
				return lowerPathSegment(cx, span, gs.Def, path.Segments[gs.Index])
			}
		case base.DefTyParam:
			return LowerTyParam(tcx, res.DefId)
		case base.DefAssocTy:
			var traitSeg *hir.PathSegment
			if n := len(path.Segments); n >= 2 {
				traitSeg = path.Segments[n-2]
			}
			def, args := lowerResolvedAssocItemPath(cx, span, selfTy, res.DefId, traitSeg, path.LastSegment())
			return ty.NewProjection(def, args)
		}
	case hir.ResSelfTyParam:
		return ty.Types.SelfParam
	case hir.ResSelfTyAlias:
		return tcx.TypeOf(res.DefId)
	case hir.ResPrimTy:
		return LowerPrimTy(res.Prim)
	case hir.ResErr:
		return ty.Types.Error
	}
	base.Bugf("collect: unexpected resolution %v in type path at %v", res, span)
	return nil
}

// lowerResolvedAssocItemPath lowers `<T as Trait>::Item` / `Trait::Item`
// to the item and its arguments (rustc lower_resolved_assoc_item_path).
func lowerResolvedAssocItemPath(cx HirTyLowerer, span base.Span, selfTy *ty.Ty, item base.DefId, traitSeg, itemSeg *hir.PathSegment) (base.DefId, ty.GenericArgs) {
	tcx := cx.Tcx()
	trait := tcx.Parent(item)
	if selfTy == nil {
		base.Bugf("collect: missing self type for associated item path %s", tcx.DefPathStr(item))
	}
	tr := LowerMonoTraitRef(cx, span, trait, selfTy, traitSeg)
	return item, LowerGenericArgsOfAssocItem(cx, span, item, itemSeg, tr.Args)
}

// ProbeGenericPathSegments says which segments of a value path carry the
// generic arguments of which definitions (rustc
// probe_generic_path_segments).
func ProbeGenericPathSegments(cx HirTyLowerer, segments []*hir.PathSegment, selfTy *ty.Ty, kind hir.DefKind, def base.DefId, span base.Span) []GenericPathSegment {
	tcx := cx.Tcx()
	last := len(segments) - 1
	switch kind.Tag {
	case base.DefCtor:
		if kind.CtorOf == base.CtorOfStruct {
			g := tcx.GenericsOf(def)
			gd := def
			if g.Parent.IsValid() {
				gd = g.Parent
			}
			return []GenericPathSegment{{gd, last}}
		}
		fallthrough
	case base.DefVariant:
		if selfTy != nil {
			adt := cx.ProbeAdt(span, selfTy)
			return []GenericPathSegment{{adt.Did, last}}
		}
		if len(segments) >= 2 && segments[last-1].Args != nil && segments[last-1].Res.IsDef(base.DefEnum) {
			d := def
			if kind.Tag == base.DefCtor {
				d = tcx.Parent(d)
			}
			return []GenericPathSegment{{tcx.Parent(d), last - 1}}
		}
		g := tcx.GenericsOf(def)
		gd := def
		if g.Parent.IsValid() {
			gd = g.Parent
		}
		return []GenericPathSegment{{gd, last}}
	case base.DefFn, base.DefConst, base.DefConstParam, base.DefStatic:
		return []GenericPathSegment{{def, last}}
	case base.DefAssocFn, base.DefAssocConst:
		var out []GenericPathSegment
		if len(segments) >= 2 {
			out = append(out, GenericPathSegment{tcx.GenericsOf(def).Parent, last - 1})
		}
		return append(out, GenericPathSegment{def, last})
	}
	base.Bugf("collect: unexpected definition kind %v in value path", kind)
	return nil
}

// ---- type-relative paths ----

// LowerTypeRelativeTyPath lowers `<Self>::Segment` in type position (rustc
// lower_type_relative_ty_path), returning the type and the kind and def of
// what the path resolved to (an associated type or, with permitVariants, an
// enum variant).
func LowerTypeRelativeTyPath(cx HirTyLowerer, selfTy *ty.Ty, hirSelfTy *hir.Ty, seg *hir.PathSegment, qpathId hir.HirId, span base.Span, permitVariants bool) (*ty.Ty, base.DefKind, base.DefId) {
	tcx := cx.Tcx()
	r := lowerTypeRelativePath(cx, selfTy, hirSelfTy, seg, qpathId, span, ty.AssocType, permitVariants)
	switch r.kind {
	case trpAssocItem:
		a := r.alias.ExpectTy()
		return a.ToTy(), tcx.DefKind(a.Def), a.Def
	case trpVariant:
		return r.adt, base.DefVariant, r.variant
	}
	base.Bugf("collect: expected type, found tuple constructor at %v", span)
	return nil, 0, base.NoDef
}

// LowerTypeRelativeConstPath lowers `<Self>::Segment` in const position
// (rustc lower_type_relative_const_path).
func LowerTypeRelativeConstPath(cx HirTyLowerer, selfTy *ty.Ty, hirSelfTy *hir.Ty, seg *hir.PathSegment, qpathId hir.HirId, span base.Span) *ty.Const {
	tcx := cx.Tcx()
	r := lowerTypeRelativePath(cx, selfTy, hirSelfTy, seg, qpathId, span, ty.AssocConst, false)
	switch r.kind {
	case trpAssocItem:
		return ty.NewUnevaluatedConst(ty.UnevaluatedConst{Def: r.alias.Def, Args: r.alias.Args})
	case trpCtor:
		d := tcx.DefData(r.ctor)
		if d.CtorKind == base.CtorFn {
			return ty.NewValueConst(ty.Instantiate(tcx.TypeOf(r.ctor), r.args), ty.ZSTValTree)
		}
		return constructConstCtorValue(tcx, r.ctor, d.CtorOf, r.args)
	}
	base.Bugf("collect: unexpected variant in type-relative const path at %v", span)
	return nil
}

type trpKind uint8

const (
	trpAssocItem trpKind = iota
	trpVariant
	trpCtor
)

type typeRelativePath struct {
	kind    trpKind
	alias   ty.AliasTerm
	adt     *ty.Ty
	variant base.DefId
	ctor    base.DefId
	args    ty.GenericArgs
}

func lowerTypeRelativePath(cx HirTyLowerer, selfTy *ty.Ty, hirSelfTy *hir.Ty, seg *hir.PathSegment, qpathId hir.HirId, span base.Span, tag AssocTag, permitVariants bool) typeRelativePath {
	if adt := cx.ProbeAdt(span, selfTy); adt != nil {
		if adt.IsEnum() {
			for i := range adt.Variants {
				v := &adt.Variants[i]
				if v.Name != seg.Ident.Name {
					continue
				}
				if tag == ty.AssocConst && v.HasCtor {
					return typeRelativePath{kind: trpCtor, ctor: v.CtorDef, args: selfTy.Args()}
				}
				if permitVariants && tag == ty.AssocType {
					return typeRelativePath{kind: trpVariant, adt: selfTy, variant: v.Def}
				}
				break
			}
		}
		if a, ok := probeInherentAssocItem(cx, seg, adt.Did, selfTy, span, tag); ok {
			return typeRelativePath{kind: trpAssocItem, alias: a}
		}
	}
	item, bound := resolveTypeRelativePath(cx, selfTy, hirSelfTy, tag, seg, span)
	item, args := cx.LowerAssocItemPath(span, item, seg, bound)
	k := ty.ProjectionTy
	if tag == ty.AssocConst {
		k = ty.ProjectionConst
	}
	return typeRelativePath{kind: trpAssocItem, alias: ty.AliasTerm{Kind: k, Def: item, Args: args}}
}

// resolveTypeRelativePath finds the associated item and the trait bound
// through which `<Self>::Segment` resolves: `Self` of a trait impl, or a
// type parameter (rustc resolve_type_relative_path).
func resolveTypeRelativePath(cx HirTyLowerer, selfTy *ty.Ty, hirSelfTy *hir.Ty, tag AssocTag, seg *hir.PathSegment, span base.Span) (base.DefId, ty.TraitRef) {
	tcx := cx.Tcx()
	res := hir.ErrRes
	if p, ok := hirSelfTy.Kind.(*hir.TyPath); ok {
		if r, ok := p.QPath.(*hir.QPathResolved); ok {
			res = r.Path.Res
		}
	}
	var bound ty.TraitRef
	switch {
	case res.Kind == hir.ResSelfTyAlias && res.IsTraitImpl:
		tr, _ := tcx.ImplTraitRef(res.DefId)
		bound = probeSingleBoundForAssocItem(cx, tcx.Supertraits(tr), tag, seg.Ident.Name, span)
	case selfTy.Kind() == ty.Param && (res.Kind == hir.ResSelfTyParam || res.IsDef(base.DefTyParam)):
		bound = probeSingleTyParamBoundForAssocItem(cx, res.DefId, tag, seg.Ident.Name, hirSelfTy.Span)
	default:
		base.Unsupportedf(span, "ambiguous associated item path `%v::%s` (rustc E0223)", selfTy, seg.Ident.Name)
	}
	item := probeAssocItem(tcx, seg.Ident.Name, tag, bound.Def)
	if item == nil {
		base.Bugf("collect: failed to find associated item %s", seg.Ident.Name)
	}
	return item.Def, bound
}

// probeInherentAssocItem resolves an inherent associated type (or const)
// of an ADT (feature inherent_associated_types) (rustc
// probe_inherent_assoc_item).
func probeInherentAssocItem(cx HirTyLowerer, seg *hir.PathSegment, adt base.DefId, selfTy *ty.Ty, span base.Span, tag AssocTag) (ty.AliasTerm, bool) {
	tcx := cx.Tcx()
	if !tcx.FeatureEnabled(cx.ItemDefId().Krate, "inherent_associated_types") {
		if tag == ty.AssocConst {
			base.Bugf("collect: inherent associated consts in the type system need inherent_associated_types")
		}
		return ty.AliasTerm{}, false
	}
	var cands []InherentAssocCandidate
	for _, impl := range tcx.InherentImpls(adt) {
		if it := probeAssocItem(tcx, seg.Ident.Name, tag, impl); it != nil {
			cands = append(cands, InherentAssocCandidate{Impl: impl, AssocItem: it.Def, Scope: tcx.ParentModuleFromDefId(impl)})
		}
	}
	if len(cands) == 0 {
		return ty.AliasTerm{}, false
	}
	app := cx.SelectInherentAssocCandidates(span, selfTy, cands)
	if len(app) != 1 {
		base.Bugf("collect: %d applicable inherent associated items `%s`", len(app), seg.Ident.Name)
	}
	c := app[0]
	parent := tcx.IdentityArgs(c.Impl)
	args := LowerGenericArgsOfAssocItem(cx, span, c.AssocItem, seg, parent)
	full := append([]ty.GenericArg{ty.TypeArg(selfTy)}, args.Slice()[parent.Len():]...)
	k := ty.InherentTy
	if tag == ty.AssocConst {
		k = ty.InherentConst
	}
	return ty.AliasTerm{Kind: k, Def: c.AssocItem, Args: ty.NewArgs(full...)}, true
}

// ---- trait objects ----

// LowerTraitObjectTy lowers `dyn A + B` (rustc lower_trait_object_ty): the
// bounds are lowered with a dummy self type, trait aliases expanded, the
// principal's associated types (including those of supertraits, in a
// stable order) must be bound unless they require `Self: Sized`.
func LowerTraitObjectTy(cx HirTyLowerer, span base.Span, id hir.HirId, hirBounds []*hir.PolyTraitRef, syntax hir.TraitObjectSyntax) *ty.Ty {
	tcx := cx.Tcx()
	dummy := ty.Types.TraitObjectDummySelf
	var written []ty.SpannedPredicate
	for _, b := range hirBounds {
		LowerPolyTraitRef(cx, b, dummy, &written, FilterSelfPreds)
	}
	traitPreds, projPreds := expandTraitAliases(tcx, written)
	metaSized := tcx.RequireLangItem(middle.LangItemMetaSized, span)
	userMeta := false
	for _, w := range written {
		if t, ok := w.Pred.AsTrait(); ok && t.Def() == metaSized {
			userMeta = true
		}
	}
	if !userMeta {
		kept := traitPreds[:0]
		for _, tp := range traitPreds {
			if tp.pred.Def() != metaSized {
				kept = append(kept, tp)
			}
		}
		traitPreds = kept
	}
	var regular, auto []expandedTrait
	for _, tp := range traitPreds {
		if tcx.TraitIsAuto(tp.pred.Def()) {
			auto = append(auto, tp)
		} else {
			regular = append(regular, tp)
		}
	}
	if len(regular)+len(auto) == 0 {
		base.Bugf("collect: trait object without traits at %v", span)
	}
	if len(regular) > 1 {
		base.Bugf("collect: trait object with several non-auto traits at %v", span)
	}
	// Projection bounds keyed by (item, trait ref).
	type projKey struct {
		item base.DefId
		tr   ty.TraitRef
	}
	projs := map[projKey]ty.ProjectionPredicate{}
	var projOrder []projKey
	for _, p := range projPreds {
		k := projKey{p.Alias.Def, p.Alias.TraitRef(tcx)}
		if _, ok := projs[k]; !ok {
			projOrder = append(projOrder, k)
		}
		projs[k] = p
	}
	var ordered []projKey
	if len(regular) == 1 {
		principal := regular[0].pred.TraitRef
		ident := ty.IdentityTraitRef(tcx, principal.Def).ToPredicate()
		for _, c := range middle.ElaborateOnlySelf(tcx, []*ty.Predicate{ident}) {
			c = ty.Instantiate(c, principal.Args)
			switch c.Kind() {
			case ty.PredTrait:
				tp := c.Trait()
				for _, it := range tcx.AssociatedItems(tp.Def()).InDefinitionOrder() {
					if it.Kind == ty.AssocType && !it.IsImplTraitInTrait() {
						ordered = append(ordered, projKey{it.Def, tp.TraitRef})
					}
				}
			case ty.PredProjection:
				pp := c.Projection()
				if referencesTy(pp.Term.Arg(), dummy) {
					continue
				}
				k := projKey{pp.Alias.Def, pp.Alias.TraitRef(tcx)}
				if _, ok := projs[k]; !ok {
					projs[k] = pp
				}
			}
		}
	}
	var eps []ty.ExistentialPredicate
	for _, k := range ordered {
		p, ok := projs[k]
		if !ok {
			if !genericsRequireSizedSelf(tcx, k.item) {
				base.Bugf("collect: trait object at %v must specify associated type %s", span, tcx.ItemName(k.item))
			}
			continue
		}
		eps = append(eps, ty.ExProjectionPred(ty.ProjectionErasingSelf(p)))
	}
	if len(regular) == 1 {
		tr := regular[0].pred.TraitRef
		args := tr.Args.Slice()[1:]
		for _, a := range args {
			if referencesTy(a, dummy) {
				base.Bugf("collect: trait object type parameter default references Self at %v", span)
			}
		}
		eps = append(eps, ty.ExTraitPred(ty.ErasingSelf(tr)))
	}
	seen := map[base.DefId]bool{}
	for _, a := range auto {
		if !seen[a.pred.Def()] {
			seen[a.pred.Def()] = true
			eps = append(eps, ty.ExAutoTraitPred(a.pred.Def()))
		}
	}
	_ = projOrder
	return ty.NewDynamic(ty.NewExistentialPredicates(eps...))
}

type expandedTrait struct {
	pred ty.TraitPredicate
	span base.Span
}

// expandTraitAliases replaces trait alias bounds by the bounds they stand
// for (rustc expand_trait_aliases).
func expandTraitAliases(tcx *middle.Ctxt, clauses []ty.SpannedPredicate) ([]expandedTrait, []ty.ProjectionPredicate) {
	var traits []expandedTrait
	var projs []ty.ProjectionPredicate
	seen := map[*ty.Predicate]bool{}
	queue := append([]ty.SpannedPredicate(nil), clauses...)
	for len(queue) > 0 {
		c := queue[0]
		queue = queue[1:]
		switch c.Pred.Kind() {
		case ty.PredTrait:
			tp := c.Pred.Trait()
			if tcx.TraitIsAlias(tp.Def()) {
				for _, sp := range tcx.ExplicitSuperPredicatesOf(tp.Def()) {
					queue = append(queue, ty.SpannedPredicate{Pred: ty.Instantiate(sp.Pred, tp.TraitRef.Args), Span: sp.Span})
				}
			} else {
				traits = append(traits, expandedTrait{tp, c.Span})
			}
		case ty.PredProjection:
			if !seen[c.Pred] {
				seen[c.Pred] = true
				projs = append(projs, c.Pred.Projection())
			}
		}
	}
	return traits, projs
}

// referencesTy reports whether t occurs in a.
func referencesTy(a ty.GenericArg, t *ty.Ty) bool {
	for x := range ty.Walk(a) {
		if x.Ty() == t {
			return true
		}
	}
	return false
}

// genericsRequireSizedSelf reports whether def's predicates (elaborated)
// require `Self: Sized` (rustc generics_require_sized_self).
func genericsRequireSizedSelf(tcx *middle.Ctxt, def base.DefId) bool {
	sized, ok := tcx.LangItem(middle.LangItemSized)
	if !ok {
		return false
	}
	var preds []*ty.Predicate
	for _, sp := range tcx.PredicatesOf(def).InstantiateIdentity(tcx) {
		preds = append(preds, sp.Pred)
	}
	for _, p := range middle.Elaborate(tcx, preds) {
		if t, ok := p.AsTrait(); ok && t.Def() == sized {
			if s := t.SelfTy(); s.Kind() == ty.Param && s.ParamTy().Index == 0 {
				return true
			}
		}
	}
	return false
}

// ---- consts ----

// LowerConstArg lowers a const argument of type t (rustc lower_const_arg).
// For an anonymous constant it records t as the anon const's type.
func LowerConstArg(cx HirTyLowerer, c *hir.ConstArg, t *ty.Ty) *ty.Const {
	tcx := cx.Tcx()
	switch k := c.Kind.(type) {
	case *hir.ConstArgAnon:
		if t.HasInfer() || t.HasParam() {
			base.Unsupportedf(c.Span, "anonymous constant with an inferred or generic type %v", t)
		}
		middle.TypeOfQuery.Feed(tcx, k.Anon.DefId, t)
		return lowerConstArgAnon(cx, k.Anon)
	case *hir.ConstArgPath:
		switch q := k.QPath.(type) {
		case *hir.QPathResolved:
			var selfTy *ty.Ty
			if q.QSelf != nil {
				selfTy = LowerTy(cx, q.QSelf)
			}
			return lowerResolvedConstPath(cx, selfTy, q.Path, c.HirId)
		case *hir.QPathTypeRelative:
			selfTy := LowerTy(cx, q.QSelf)
			return LowerTypeRelativeConstPath(cx, selfTy, q.QSelf, q.Segment, c.HirId, c.Span)
		}
	case *hir.ConstArgInfer:
		return cx.CtInfer(nil, c.Span)
	case *hir.ConstArgError:
		return ty.ErrorConst
	case *hir.ConstArgLiteral:
		v, ok := LitToConst(&k.Lit, t, k.Negated)
		if !ok {
			base.Unsupportedf(c.Span, "const argument literal %s of type %v", k.Lit.String(), t)
		}
		return v
	case *hir.ConstArgTup, *hir.ConstArgStruct, *hir.ConstArgTupleCall, *hir.ConstArgArray:
		base.Unsupportedf(c.Span, "min_generic_const_args aggregate const arguments")
	}
	base.Bugf("collect: unknown const argument kind %T", c.Kind)
	return nil
}

// LowerConstArgExpr lowers the expression of an argument-position const
// parameter (`#[rustc_legacy_const_generics]`) (rustc
// lower_const_arg_expr).
func LowerConstArgExpr(cx HirTyLowerer, e *hir.Expr, t *ty.Ty) *ty.Const {
	switch k := e.Kind.(type) {
	case *hir.ExprLit:
		if v, ok := LitToConst(&k.Lit, t, false); ok {
			return v
		}
	case *hir.ExprUnary:
		if l, ok := k.Expr.Kind.(*hir.ExprLit); ok && k.Op == hir.UnNeg {
			if v, ok := LitToConst(&l.Lit, t, true); ok {
				return v
			}
		}
	case *hir.ExprPath:
		switch q := k.QPath.(type) {
		case *hir.QPathResolved:
			var selfTy *ty.Ty
			if q.QSelf != nil {
				selfTy = LowerTy(cx, q.QSelf)
			}
			return lowerResolvedConstPath(cx, selfTy, q.Path, e.HirId)
		case *hir.QPathTypeRelative:
			return LowerTypeRelativeConstPath(cx, LowerTy(cx, q.QSelf), q.QSelf, q.Segment, e.HirId, e.Span)
		}
	}
	base.Unsupportedf(e.Span, "argument-position const generic expression")
	return nil
}

func lowerResolvedConstPath(cx HirTyLowerer, selfTy *ty.Ty, path *hir.Path, id hir.HirId) *ty.Const {
	tcx := cx.Tcx()
	span := path.Span
	res := path.Res
	if res.Kind == hir.ResDef {
		switch res.Def.Tag {
		case base.DefConstParam:
			return LowerConstParam(tcx, res.DefId)
		case base.DefConst:
			args := LowerGenericArgsOfPathSegment(cx, span, res.DefId, path.LastSegment())
			return ty.NewUnevaluatedConst(ty.UnevaluatedConst{Def: res.DefId, Args: args})
		case base.DefCtor:
			kind := res.Def
			kind.CtorKind = base.CtorConst
			segs := ProbeGenericPathSegments(cx, path.Segments, selfTy, kind, res.DefId, span)
			parent := tcx.Parent(res.DefId)
			gd := parent
			if res.Def.CtorOf == base.CtorOfVariant {
				gd = tcx.Parent(parent)
			}
			args := LowerGenericArgsOfPathSegment(cx, span, gd, path.Segments[segs[0].Index])
			if res.Def.CtorKind == base.CtorConst {
				return constructConstCtorValue(tcx, res.DefId, res.Def.CtorOf, args)
			}
			return ty.NewValueConst(ty.Instantiate(tcx.TypeOf(res.DefId), args), ty.ZSTValTree)
		case base.DefAssocConst:
			var traitSeg *hir.PathSegment
			if n := len(path.Segments); n >= 2 {
				traitSeg = path.Segments[n-2]
			}
			def, args := lowerResolvedAssocItemPath(cx, span, selfTy, res.DefId, traitSeg, path.LastSegment())
			return ty.NewUnevaluatedConst(ty.UnevaluatedConst{Def: def, Args: args})
		}
	}
	base.Bugf("collect: invalid resolution %v for const path at %v", res, span)
	return nil
}

// constructConstCtorValue builds the value of a unit struct or unit variant
// constructor (rustc construct_const_ctor_value).
func constructConstCtorValue(tcx *middle.Ctxt, ctor base.DefId, of base.CtorOf, args ty.GenericArgs) *ty.Const {
	parent := tcx.Parent(ctor)
	adtDef := parent
	if of == base.CtorOfVariant {
		adtDef = tcx.Parent(parent)
	}
	adt := tcx.AdtDef(adtDef)
	v := ty.ZSTValTree
	if adt.IsEnum() {
		idx := adt.VariantIndexWithId(parent)
		d := ty.NewValueConst(ty.Types.U32, ty.LeafValTree(ty.NewScalarInt(base.U128From64(uint64(idx)), 4)))
		v = ty.BranchValTree(d)
	}
	return ty.NewValueConst(ty.NewAdt(adt, args), v)
}

func lowerConstArgAnon(cx HirTyLowerer, anon *hir.AnonConst) *ty.Const {
	tcx := cx.Tcx()
	expr := tcx.HirBody(anon.Body).Value
	t := tcx.TypeOf(anon.DefId)
	if v, ok := tryLowerAnonConstLit(t, expr); ok {
		return v
	}
	return ty.NewUnevaluatedConst(ty.UnevaluatedConst{Def: anon.DefId, Args: tcx.IdentityArgs(anon.DefId)})
}

func tryLowerAnonConstLit(t *ty.Ty, e *hir.Expr) (*ty.Const, bool) {
	if b, ok := e.Kind.(*hir.ExprBlock); ok && len(b.Block.Stmts) == 0 && b.Block.Expr != nil {
		e = b.Block.Expr
	}
	var lit *hir.Lit
	neg := false
	switch k := e.Kind.(type) {
	case *hir.ExprLit:
		lit = &k.Lit
	case *hir.ExprUnary:
		if l, ok := k.Expr.Kind.(*hir.ExprLit); ok && k.Op == hir.UnNeg {
			lit, neg = &l.Lit, true
		}
	}
	if lit == nil || !constLitMatchesTy(lit, t, neg) {
		return nil, false
	}
	return LitToConst(lit, t, neg)
}

// constLitMatchesTy reports whether literal lit can have type t (rustc
// const_lit_matches_ty, restricted to scalar literals).
func constLitMatchesTy(lit *hir.Lit, t *ty.Ty, neg bool) bool {
	switch lit.Kind {
	case hir.LitByte:
		return t.Kind() == ty.Uint && t.UintTy() == ty.U8
	case hir.LitInt:
		switch lit.IntType.Kind {
		case hir.LitIntUnsigned:
			return !neg && t.Kind() == ty.Uint && t.UintTy() == lowerUintTy(lit.IntType.Uint)
		case hir.LitIntSigned:
			return t.Kind() == ty.Int && t.IntTy() == lowerIntTy(lit.IntType.Int)
		default:
			return (t.Kind() == ty.Uint && !neg) || t.Kind() == ty.Int
		}
	case hir.LitBool:
		return t.Kind() == ty.Bool
	case hir.LitChar:
		return t.Kind() == ty.Char
	}
	return false
}

// LitToConst converts a literal to a type-system constant (rustc
// lit_to_const) for integer, bool, char and byte literals; t is the
// expected type (it may be nil or contain inference variables when only
// suffixed literals can be converted).
func LitToConst(lit *hir.Lit, t *ty.Ty, neg bool) (*ty.Const, bool) {
	if t != nil && t.HasInfer() {
		t = nil
	}
	switch lit.Kind {
	case hir.LitByte:
		return ty.NewIntConst(ty.Types.U8, base.U128From64(uint64(lit.Byte))), true
	case hir.LitBool:
		return ty.NewBoolConst(lit.Bool), true
	case hir.LitChar:
		return ty.NewValueConst(ty.Types.Char, ty.LeafValTree(ty.ScalarIntFromChar(lit.Char))), true
	case hir.LitInt:
		n := lit.Int
		var it *ty.Ty
		switch lit.IntType.Kind {
		case hir.LitIntUnsigned:
			if neg {
				return nil, false
			}
			it = ty.NewUint(lowerUintTy(lit.IntType.Uint))
		case hir.LitIntSigned:
			it = ty.NewInt(lowerIntTy(lit.IntType.Int))
		default:
			if t == nil {
				return nil, false
			}
			switch t.Kind() {
			case ty.Uint:
				if neg {
					return nil, false
				}
				it = t
			case ty.Int:
				it = t
			default:
				return nil, false
			}
		}
		if neg {
			n = base.Uint128{}.Sub(n)
		}
		return ty.NewIntConst(it, n), true
	}
	return nil, false
}
