package middle

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/ty"
)

// Trait-system queries (rustc_middle::traits and the trait-selection
// queries of rustc_middle/src/queries.rs). Providers are registered by
// package traits. Queries taking a ty.TypingEnv correspond to rustc's
// PseudoCanonicalInput queries: their keys must not contain inference
// variables.

// TyInput is a type with the typing env to answer a question about it in
// (rustc PseudoCanonicalInput<Ty>).
type TyInput struct {
	Env ty.TypingEnv
	Ty  *ty.Ty
}

// ArgInput is a generic argument with a typing env (rustc
// PseudoCanonicalInput<GenericArg>).
type ArgInput struct {
	Env ty.TypingEnv
	Arg ty.GenericArg
}

// TraitRefInput is a trait ref with a typing env (rustc
// PseudoCanonicalInput<TraitRef>).
type TraitRefInput struct {
	Env      ty.TypingEnv
	TraitRef ty.TraitRef
}

// PredicateInput is a predicate with a typing env (rustc's canonical
// predicate goal, without inference variables).
type PredicateInput struct {
	Env  ty.TypingEnv
	Pred *ty.Predicate
}

// NormalizeResult is the result of try_normalize_generic_arg_after_erasing_regions:
// the normalized argument, or OK=false (rustc Err(NoSolution)).
type NormalizeResult struct {
	Arg ty.GenericArg
	OK  bool
}

// ImplSourceKind is the variant of an [ImplSource].
type ImplSourceKind uint8

const (
	// ImplSourceUserDefined: a particular impl (ImplSource.Impl with
	// ImplSource.Args).
	ImplSourceUserDefined ImplSourceKind = iota
	// ImplSourceParam: a where clause of the param env.
	ImplSourceParam
	// ImplSourceBuiltin: a builtin impl (ImplSource.Builtin).
	ImplSourceBuiltin
)

// BuiltinImplSourceKind is the variant of a [BuiltinImplSource].
type BuiltinImplSourceKind uint8

const (
	// BuiltinTrivial: a builtin impl without nested requirements; preferred
	// over where clauses.
	BuiltinTrivial BuiltinImplSourceKind = iota
	// BuiltinMisc: any other builtin impl.
	BuiltinMisc
	// BuiltinObject: a trait object's impl of its (super)traits; Index is
	// the vtable base used by winnowing (rustc Object(usize)).
	BuiltinObject
	// BuiltinTraitUpcasting: `dyn A: Unsize<dyn B>` upcasting; Index is the
	// winnowing index (rustc TraitUpcasting(usize)).
	BuiltinTraitUpcasting
)

// BuiltinImplSource identifies a builtin impl (rustc BuiltinImplSource).
type BuiltinImplSource struct {
	Kind  BuiltinImplSourceKind
	Index int
}

// ImplSource is the outcome of selecting an obligation as used after type
// checking (rustc ImplSource<'tcx, ()>: nested obligations are dropped).
// Package traits has the variant with nested obligations.
type ImplSource struct {
	Kind ImplSourceKind
	// Impl and Args: the impl and its arguments (UserDefined).
	Impl base.DefId
	Args ty.GenericArgs
	// Builtin: which builtin impl (Builtin).
	Builtin BuiltinImplSource
}

// CodegenObligationError is the failure of codegen_select_candidate (rustc
// CodegenObligationError). It implements error.
type CodegenObligationError uint8

const (
	codegenOK CodegenObligationError = iota
	// CodegenAmbiguity: selection was ambiguous (overflow while
	// monomorphizing).
	CodegenAmbiguity
	// CodegenUnimplemented: the trait is not implemented (trivially false
	// global bound).
	CodegenUnimplemented
	// CodegenUnconstrainedParam: the selected impl has unconstrained
	// parameters.
	CodegenUnconstrainedParam
)

func (e CodegenObligationError) Error() string {
	switch e {
	case CodegenAmbiguity:
		return "codegen_select_candidate: ambiguity"
	case CodegenUnimplemented:
		return "codegen_select_candidate: unimplemented"
	case CodegenUnconstrainedParam:
		return "codegen_select_candidate: unconstrained parameter"
	}
	return "codegen_select_candidate: ok"
}

// CodegenSelectResult is the value of codegen_select_candidate: Source when
// Err is zero.
type CodegenSelectResult struct {
	Source *ImplSource
	Err    CodegenObligationError
}

// EvaluationResult is the result of evaluating a trait obligation (rustc
// EvaluationResult); the order matters (results are combined with max).
type EvaluationResult uint8

const (
	// EvaluatedToOk: the obligation holds.
	EvaluatedToOk EvaluationResult = iota
	// EvaluatedToOkModuloRegions: holds up to region obligations (never
	// produced without regions; kept for fidelity of the combinators).
	EvaluatedToOkModuloRegions
	// EvaluatedToOkModuloOpaqueTypes: holds, but opaque types got hidden
	// types assigned; must be rerun.
	EvaluatedToOkModuloOpaqueTypes
	// EvaluatedToAmbig: may hold for some assignment of inference
	// variables.
	EvaluatedToAmbig
	// EvaluatedToAmbigStackDependent: ambiguous because of a cycle
	// through inference variables; not cacheable.
	EvaluatedToAmbigStackDependent
	// EvaluatedToErr: does not hold.
	EvaluatedToErr
)

// MustApply reports whether the obligation is known to hold.
func (r EvaluationResult) MustApply() bool { return r == EvaluatedToOk }

// MustApplyModuloRegions reports whether the obligation is known to hold
// ignoring regions.
func (r EvaluationResult) MustApplyModuloRegions() bool { return r <= EvaluatedToOkModuloRegions }

// MayApply reports whether the obligation may hold.
func (r EvaluationResult) MayApply() bool { return r != EvaluatedToErr }

// IsStackDependent reports whether the result depends on the evaluation
// stack (not cacheable).
func (r EvaluationResult) IsStackDependent() bool { return r == EvaluatedToAmbigStackDependent }

// EvaluateObligationResult is the value of evaluate_obligation: Overflow
// is rustc's Err(OverflowError).
type EvaluateObligationResult struct {
	Result   EvaluationResult
	Overflow bool
}

var (
	// ParamEnvNormalizedForPostAnalysisQuery: the param env of an item
	// normalized in PostAnalysis mode (rustc
	// param_env_normalized_for_post_analysis).
	ParamEnvNormalizedForPostAnalysisQuery = NewQuery[base.DefId, ty.ParamEnv]("param_env_normalized_for_post_analysis")
	// TryNormalizeGenericArgAfterErasingRegionsQuery: normalizes a type
	// or const fully (rustc
	// try_normalize_generic_arg_after_erasing_regions).
	TryNormalizeGenericArgAfterErasingRegionsQuery = NewQuery[ArgInput, NormalizeResult]("try_normalize_generic_arg_after_erasing_regions")
	// CodegenSelectCandidateQuery: selects the impl source of a fully
	// monomorphic trait ref after analysis (rustc codegen_select_candidate).
	CodegenSelectCandidateQuery = NewQuery[TraitRefInput, CodegenSelectResult]("codegen_select_candidate")
	// EvaluateObligationQuery: evaluates a predicate without inference
	// variables (rustc evaluate_obligation).
	EvaluateObligationQuery = NewQuery[PredicateInput, EvaluateObligationResult]("evaluate_obligation")
	// IsCopyRawQuery: whether a type is Copy (rustc is_copy_raw).
	IsCopyRawQuery = NewQuery[TyInput, bool]("is_copy_raw")
	// IsUseClonedRawQuery: whether a type is UseCloned (rustc
	// is_use_cloned_raw).
	IsUseClonedRawQuery = NewQuery[TyInput, bool]("is_use_cloned_raw")
	// IsSizedRawQuery: whether a type is Sized (rustc is_sized_raw).
	IsSizedRawQuery = NewQuery[TyInput, bool]("is_sized_raw")
	// IsFreezeRawQuery: whether a type is Freeze (rustc is_freeze_raw).
	IsFreezeRawQuery = NewQuery[TyInput, bool]("is_freeze_raw")
	// IsUnsafeUnpinRawQuery: whether a type is UnsafeUnpin (rustc
	// is_unsafe_unpin_raw).
	IsUnsafeUnpinRawQuery = NewQuery[TyInput, bool]("is_unsafe_unpin_raw")
	// IsUnpinRawQuery: whether a type is Unpin (rustc is_unpin_raw).
	IsUnpinRawQuery = NewQuery[TyInput, bool]("is_unpin_raw")
	// IsAsyncDropRawQuery: whether a type is AsyncDrop (rustc
	// is_async_drop_raw).
	IsAsyncDropRawQuery = NewQuery[TyInput, bool]("is_async_drop_raw")
	// TraitSystemCachesQuery: the per-compilation global selection and
	// evaluation caches (rustc tcx.caches); the value's type is owned by
	// package traits.
	TraitSystemCachesQuery = NewQuery[struct{}, any]("trait_system_caches")
)

// ParamEnvNormalizedForPostAnalysis returns the param env of def normalized
// for PostAnalysis.
func (tcx *Ctxt) ParamEnvNormalizedForPostAnalysis(def base.DefId) ty.ParamEnv {
	return ParamEnvNormalizedForPostAnalysisQuery.Get(tcx, def)
}

// TypingEnvPostAnalysis returns the PostAnalysis typing env of def (rustc
// TypingEnv::post_analysis).
func (tcx *Ctxt) TypingEnvPostAnalysis(def base.DefId) ty.TypingEnv {
	return ty.TypingEnv{Mode: ty.PostAnalysis, ParamEnv: tcx.ParamEnvNormalizedForPostAnalysis(def)}
}

// TypingEnvNonBodyAnalysis returns the typing env of def for analysis
// outside bodies (rustc TypingEnv::non_body_analysis).
func (tcx *Ctxt) TypingEnvNonBodyAnalysis(def base.DefId) ty.TypingEnv {
	return ty.NonBodyAnalysisEnv(def, tcx.ParamEnv(def))
}

// TryNormalizeGenericArgAfterErasingRegions normalizes one argument.
func (tcx *Ctxt) TryNormalizeGenericArgAfterErasingRegions(env ty.TypingEnv, arg ty.GenericArg) (ty.GenericArg, bool) {
	r := TryNormalizeGenericArgAfterErasingRegionsQuery.Get(tcx, ArgInput{env, arg})
	return r.Arg, r.OK
}

// normalizeErasingFolder normalizes every type and const containing
// aliases through the query (rustc NormalizeAfterErasingRegionsFolder and
// its fallible variant).
type normalizeErasingFolder struct {
	tcx    *Ctxt
	env    ty.TypingEnv
	failed bool
	strict bool
}

func (f *normalizeErasingFolder) arg(a ty.GenericArg) ty.GenericArg {
	if f.failed || a.Flags()&ty.HasAlias == 0 {
		return a
	}
	r := TryNormalizeGenericArgAfterErasingRegionsQuery.Get(f.tcx, ArgInput{f.env, a})
	if !r.OK {
		if f.strict {
			base.Bugf("middle: failed to normalize %v in %v; use TryNormalizeErasingRegions", a, f.env)
		}
		f.failed = true
		return a
	}
	return r.Arg
}

func (f *normalizeErasingFolder) FoldTy(t *ty.Ty) *ty.Ty { return f.arg(ty.TypeArg(t)).ExpectTy() }

func (f *normalizeErasingFolder) FoldConst(c *ty.Const) *ty.Const {
	return f.arg(ty.ConstArg(c)).ExpectConst()
}

// NormalizeErasingRegionsOf fully normalizes v in env: projections, free
// and inherent aliases, opaque types (revealed in PostAnalysis) and
// unevaluated constants (rustc normalize_erasing_regions). Failure to
// normalize is an internal compiler error.
func NormalizeErasingRegionsOf[T ty.Foldable[T]](tcx *Ctxt, env ty.TypingEnv, v T) T {
	if v.Flags()&ty.HasAlias == 0 {
		return v
	}
	return v.FoldWith(&normalizeErasingFolder{tcx: tcx, env: env, strict: true})
}

// TryNormalizeErasingRegionsOf is [NormalizeErasingRegionsOf] reporting
// failure (rustc try_normalize_erasing_regions).
func TryNormalizeErasingRegionsOf[T ty.Foldable[T]](tcx *Ctxt, env ty.TypingEnv, v T) (T, bool) {
	if v.Flags()&ty.HasAlias == 0 {
		return v, true
	}
	f := &normalizeErasingFolder{tcx: tcx, env: env}
	r := v.FoldWith(f)
	if f.failed {
		return v, false
	}
	return r, true
}

// InstantiateAndNormalizeErasingRegions instantiates v with args, then
// normalizes it (rustc instantiate_and_normalize_erasing_regions).
func InstantiateAndNormalizeErasingRegions[T ty.Foldable[T]](tcx *Ctxt, args ty.GenericArgs, env ty.TypingEnv, v T) T {
	return NormalizeErasingRegionsOf(tcx, env, ty.Instantiate(v, args))
}

// TryInstantiateAndNormalizeErasingRegions is the fallible variant of
// [InstantiateAndNormalizeErasingRegions].
func TryInstantiateAndNormalizeErasingRegions[T ty.Foldable[T]](tcx *Ctxt, args ty.GenericArgs, env ty.TypingEnv, v T) (T, bool) {
	return TryNormalizeErasingRegionsOf(tcx, env, ty.Instantiate(v, args))
}

// NormalizeErasingRegions fully normalizes a type (see
// [NormalizeErasingRegionsOf]).
func (tcx *Ctxt) NormalizeErasingRegions(env ty.TypingEnv, t *ty.Ty) *ty.Ty {
	return NormalizeErasingRegionsOf(tcx, env, t)
}

// TryNormalizeErasingRegions fully normalizes a type, reporting failure.
func (tcx *Ctxt) TryNormalizeErasingRegions(env ty.TypingEnv, t *ty.Ty) (*ty.Ty, bool) {
	return TryNormalizeErasingRegionsOf(tcx, env, t)
}

// NormalizeConstErasingRegions fully normalizes a const: unevaluated
// constants are evaluated to value trees when possible.
func (tcx *Ctxt) NormalizeConstErasingRegions(env ty.TypingEnv, c *ty.Const) *ty.Const {
	return NormalizeErasingRegionsOf(tcx, env, c)
}

// CodegenSelectCandidate selects the impl source for a monomorphic trait
// ref (rustc codegen_select_candidate). The error, if any, is a
// [CodegenObligationError].
func (tcx *Ctxt) CodegenSelectCandidate(env ty.TypingEnv, tr ty.TraitRef) (*ImplSource, error) {
	r := CodegenSelectCandidateQuery.Get(tcx, TraitRefInput{env, tr})
	if r.Err != codegenOK {
		return nil, r.Err
	}
	return r.Source, nil
}

// EvaluateObligation evaluates pred, which must not contain inference
// variables (rustc evaluate_obligation). overflow reports rustc's
// OverflowError.
func (tcx *Ctxt) EvaluateObligation(env ty.TypingEnv, pred *ty.Predicate) (r EvaluationResult, overflow bool) {
	if pred.Flags()&ty.HasInfer != 0 {
		base.Bugf("middle: EvaluateObligation of %v with inference variables", pred)
	}
	v := EvaluateObligationQuery.Get(tcx, PredicateInput{env, pred})
	return v.Result, v.Overflow
}

// PredicateMustHold reports whether pred is known to hold in env (rustc
// predicate_must_hold_modulo_regions on a fresh inference context).
func (tcx *Ctxt) PredicateMustHold(env ty.TypingEnv, pred *ty.Predicate) bool {
	r, overflow := tcx.EvaluateObligation(env, pred)
	return !overflow && r.MustApplyModuloRegions()
}

// PredicateMayHold reports whether pred may hold in env (rustc
// predicate_may_hold; overflow counts as "may hold").
func (tcx *Ctxt) PredicateMayHold(env ty.TypingEnv, pred *ty.Predicate) bool {
	r, overflow := tcx.EvaluateObligation(env, pred)
	return overflow || r.MayApply()
}

// TypeImplementsTrait evaluates `args[0]: trait<args[1..]>` (rustc
// InferCtxt::type_implements_trait on a fresh inference context, for
// arguments without inference variables).
func (tcx *Ctxt) TypeImplementsTrait(env ty.TypingEnv, trait base.DefId, args ...ty.GenericArg) EvaluationResult {
	r, overflow := tcx.EvaluateObligation(env, ty.NewTraitRef(trait, args...).ToPredicate())
	if overflow {
		return EvaluatedToAmbig
	}
	return r
}

// HasTrivialSizedness reports whether t is Sized (or MetaSized) without
// trait solving (rustc Ty::has_trivial_sizedness).
func (tcx *Ctxt) HasTrivialSizedness(t *ty.Ty, kind SizedTraitKind) bool {
	switch t.Kind() {
	case ty.Uint, ty.Int, ty.Bool, ty.Float, ty.FnDef, ty.FnPtr, ty.RawPtr, ty.Char, ty.Ref,
		ty.Coroutine, ty.CoroutineWitness, ty.Array, ty.Pat, ty.Closure, ty.CoroutineClosure,
		ty.Never, ty.Error:
		return true
	case ty.Str, ty.Slice, ty.Dynamic:
		return kind == MetaSizedTrait
	case ty.Foreign:
		return false
	case ty.Tuple:
		f := t.TupleFields()
		return f.Len() == 0 || tcx.HasTrivialSizedness(f.At(f.Len()-1), kind)
	case ty.Adt:
		c := tcx.AdtSizednessConstraint(t.DefId(), kind)
		return c == nil || tcx.HasTrivialSizedness(ty.Instantiate(c, t.Args()), kind)
	case ty.Alias, ty.Param:
		return false
	case ty.Infer:
		switch t.InferTy().Kind {
		case ty.IntVar, ty.FloatVar:
			return true
		case ty.TyVar:
			return false
		}
	}
	base.Bugf("middle: HasTrivialSizedness of unexpected type %v", t)
	return false
}

// IsSized reports whether t is Sized in env (rustc Ty::is_sized).
func (tcx *Ctxt) IsSized(env ty.TypingEnv, t *ty.Ty) bool {
	return tcx.HasTrivialSizedness(t, SizedTrait) || IsSizedRawQuery.Get(tcx, TyInput{env, t})
}

// IsTriviallyPureCloneCopy reports whether t is known to be Copy without
// trait solving (rustc Ty::is_trivially_pure_clone_copy).
func IsTriviallyPureCloneCopy(t *ty.Ty) bool {
	switch t.Kind() {
	case ty.Bool, ty.Char, ty.Never, ty.Int, ty.Uint, ty.Float, ty.FnDef, ty.RawPtr:
		return true
	case ty.Str, ty.Slice, ty.Foreign, ty.Dynamic, ty.FnPtr, ty.Coroutine, ty.CoroutineWitness,
		ty.Adt, ty.Closure, ty.CoroutineClosure, ty.Alias, ty.Param, ty.Error:
		return false
	case ty.Infer:
		k := t.InferTy().Kind
		return k == ty.IntVar || k == ty.FloatVar
	case ty.Array, ty.Pat:
		return IsTriviallyPureCloneCopy(t.Elem())
	case ty.Tuple:
		f := t.TupleFields().Slice()
		if len(f) > 3 {
			return false
		}
		for _, x := range f {
			if !IsTriviallyPureCloneCopy(x) {
				return false
			}
		}
		return true
	case ty.Ref:
		return t.Mutbl() == ty.Immut
	}
	return false
}

// IsCopyModuloRegions reports whether t is Copy in env (rustc
// Ty::is_copy_modulo_regions).
func (tcx *Ctxt) IsCopyModuloRegions(env ty.TypingEnv, t *ty.Ty) bool {
	return IsTriviallyPureCloneCopy(t) || IsCopyRawQuery.Get(tcx, TyInput{env, t})
}

// IsUseClonedModuloRegions reports whether t is UseCloned in env (rustc
// Ty::is_use_cloned_modulo_regions).
func (tcx *Ctxt) IsUseClonedModuloRegions(env ty.TypingEnv, t *ty.Ty) bool {
	return IsTriviallyPureCloneCopy(t) || IsUseClonedRawQuery.Get(tcx, TyInput{env, t})
}

// isTriviallyFreezeOrUnpin is rustc's is_trivially_freeze /
// is_trivially_unpin / is_trivially_not_async_drop (the same shape).
func isTriviallyFreezeOrUnpin(t *ty.Ty) bool {
	switch t.Kind() {
	case ty.Int, ty.Uint, ty.Float, ty.Bool, ty.Char, ty.Str, ty.Never, ty.Ref, ty.RawPtr, ty.FnDef,
		ty.Error, ty.FnPtr:
		return true
	case ty.Tuple:
		for _, x := range t.TupleFields().Slice() {
			if !isTriviallyFreezeOrUnpin(x) {
				return false
			}
		}
		return true
	case ty.Pat, ty.Slice, ty.Array:
		return isTriviallyFreezeOrUnpin(t.Elem())
	}
	return false
}

// IsTriviallyFreeze reports whether t is known to be Freeze without trait
// solving (rustc Ty::is_trivially_freeze).
func IsTriviallyFreeze(t *ty.Ty) bool { return isTriviallyFreezeOrUnpin(t) }

// IsFreeze reports whether t is Freeze in env (rustc Ty::is_freeze).
func (tcx *Ctxt) IsFreeze(env ty.TypingEnv, t *ty.Ty) bool {
	return isTriviallyFreezeOrUnpin(t) || IsFreezeRawQuery.Get(tcx, TyInput{env, t})
}

// IsUnsafeUnpin reports whether t is UnsafeUnpin in env (rustc
// Ty::is_unsafe_unpin).
func (tcx *Ctxt) IsUnsafeUnpin(env ty.TypingEnv, t *ty.Ty) bool {
	return isTriviallyFreezeOrUnpin(t) || IsUnsafeUnpinRawQuery.Get(tcx, TyInput{env, t})
}

// IsUnpin reports whether t is Unpin in env (rustc Ty::is_unpin).
func (tcx *Ctxt) IsUnpin(env ty.TypingEnv, t *ty.Ty) bool {
	return isTriviallyFreezeOrUnpin(t) || IsUnpinRawQuery.Get(tcx, TyInput{env, t})
}

// IsAsyncDrop reports whether t is AsyncDrop in env (rustc
// Ty::is_async_drop).
func (tcx *Ctxt) IsAsyncDrop(env ty.TypingEnv, t *ty.Ty) bool {
	return !isTriviallyFreezeOrUnpin(t) && IsAsyncDropRawQuery.Get(tcx, TyInput{env, t})
}

// opaqueTypeExpander replaces opaque types by their hidden types,
// recursively (rustc OpaqueTypeExpander without recursion checking).
type opaqueTypeExpander struct {
	tcx   *Ctxt
	cache map[ty.AliasTy]*ty.Ty
}

func (e *opaqueTypeExpander) FoldTy(t *ty.Ty) *ty.Ty {
	if t.Kind() == ty.Alias && t.AliasKind() == ty.Opaque {
		a := t.Alias()
		a.Args = a.Args.FoldWith(e)
		if r, ok := e.cache[a]; ok {
			return r
		}
		r := e.FoldTy(ty.Instantiate(e.tcx.TypeOf(a.Def), a.Args))
		if e.cache == nil {
			e.cache = make(map[ty.AliasTy]*ty.Ty)
		}
		e.cache[a] = r
		return r
	}
	if t.HasOpaque() {
		return ty.SuperFoldTy(e, t)
	}
	return t
}

func (e *opaqueTypeExpander) FoldConst(c *ty.Const) *ty.Const {
	if c.Flags()&ty.HasTyOpaque == 0 {
		return c
	}
	return ty.SuperFoldConst(e, c)
}

// RevealOpaqueTypesInBounds replaces every opaque type in the clauses by
// its hidden type, except on the right-hand side of projection clauses
// (rustc reveal_opaque_types_in_bounds).
func (tcx *Ctxt) RevealOpaqueTypesInBounds(cs ty.Clauses) ty.Clauses {
	if cs.Flags()&ty.HasTyOpaque == 0 {
		return cs
	}
	e := &opaqueTypeExpander{tcx: tcx}
	out := make([]*ty.Predicate, cs.Len())
	for i, p := range cs.Slice() {
		if pp, ok := p.AsProjection(); ok {
			pp.Alias = pp.Alias.FoldWith(e)
			out[i] = ty.NewProjectionPredicate(pp)
			continue
		}
		out[i] = p.FoldWith(e)
	}
	return ty.NewClauses(out...)
}

// WithPostAnalysisNormalized returns env in PostAnalysis mode with the
// opaque types of its param env revealed (rustc
// TypingEnv::with_post_analysis_normalized and the param-env part of
// with_post_analysis_normalized_invalidating_rigid_aliases; aliases carry
// no rigidness here, so values need no adjustment). PostAnalysis and
// Codegen envs are returned unchanged.
func (tcx *Ctxt) WithPostAnalysisNormalized(env ty.TypingEnv) ty.TypingEnv {
	switch env.Mode.Kind {
	case ty.TypingPostAnalysis, ty.TypingCodegen:
		// Post-analysis modes see the whole program (design §5.1.2).
		return env.WithView(ty.WholeProgram)
	}
	return ty.TypingEnv{Mode: ty.PostAnalysis, ParamEnv: ty.ParamEnv{CallerBounds: tcx.RevealOpaqueTypesInBounds(env.ParamEnv.CallerBounds)}}
}

// WithCodegenNormalized is [Ctxt.WithPostAnalysisNormalized] producing the
// Codegen typing mode.
func (tcx *Ctxt) WithCodegenNormalized(env ty.TypingEnv) ty.TypingEnv {
	if env.Mode.Kind == ty.TypingCodegen {
		return env.WithView(ty.WholeProgram)
	}
	e := tcx.WithPostAnalysisNormalized(env)
	e.Mode = ty.Codegen
	return e
}
