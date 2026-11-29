package middle

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/ty"
)

// MIR, const-eval and symbol queries (rustc_middle/src/queries.rs, the MIR
// and const-eval sections, plus the TyCtxt helpers around them). The
// pipeline stages mir_built, mir_promoted and
// mir_drops_elaborated_and_const_checked return their bodies in a
// mir.Steal that the next stage takes over (see mir.Steal for the ordering
// contract); the final bodies (optimized_mir, mir_for_ctfe, promoted_mir,
// mir_shims) are shared and immutable. All stealing queries must be
// single-flight: a duplicate computation would steal twice. Providers are registered by mirbuild (mir_built),
// mirxform (the pass pipeline, shims, promotion, coroutine layouts),
// consteval (the eval_* queries, valtree_to_const_val, tag_for_variant)
// and mono (symbol_name, cross_crate_inlinable).

// TagForVariantKey asks for the tag value of variant Variant of enum (or
// coroutine) type Ty (rustc PseudoCanonicalInput<(Ty, VariantIdx)>).
type TagForVariantKey struct {
	Env     ty.TypingEnv
	Ty      *ty.Ty
	Variant mir.VariantIdx
}

// OptScalarInt is an optional scalar (rustc Option<ScalarInt>).
type OptScalarInt struct {
	Value ty.ScalarInt
	OK    bool
}

var (
	// MirBuiltQuery: the MIR built from THIR, phase Built (rustc
	// mir_built). Keyed by body owners: fns, closures, consts, statics,
	// anon/inline consts, ctors. Stolen by mir_promoted, after it ensured
	// the readers mir_const_qualif, coroutine_by_move_body_def_id and
	// trivial_const.
	MirBuiltQuery = NewQuery[base.DefId, *mir.Steal[mir.Body]]("mir_built")
	// BuildMirInnerQuery builds the raw MIR of a body owner from its THIR,
	// before the mir_built pass list (rustc's build_mir_inner_impl hook;
	// the point of rustc's `built.after` dump). It is NOT memoized:
	// Ctxt.BuildMirInner runs the provider on every call, so the provider
	// of mir_built and MIR dumps (which must not read the stolen mir_built)
	// each own their result. Provider: mirbuild.
	BuildMirInnerQuery = NewQuery[base.DefId, *mir.Body]("build_mir_inner")
	// MirConstQualifQuery: the promotion qualifs of a const item's value
	// (rustc mir_const_qualif).
	MirConstQualifQuery = NewQuery[base.DefId, mir.ConstQualifs]("mir_const_qualif")
	// MirPromotedQuery: the built body after promotion of constants, with
	// the promoted bodies (rustc mir_promoted). The body is stolen by
	// mir_drops_elaborated_and_const_checked and the promoteds by
	// promoted_mir; both first ensure the readers of mir_promoted:
	// mir_coroutine_witnesses, mir_inliner_callees and, once borrow
	// checking is ported, mir_borrowck of the typeck root (rustc does the
	// same, so borrowck always sees the promoted MIR).
	MirPromotedQuery = NewQuery[base.DefId, *mir.WithPromoted]("mir_promoted")
	// MirDropsElaboratedAndConstCheckedQuery: the body after drop
	// elaboration, phase RuntimeInitial (rustc
	// mir_drops_elaborated_and_const_checked). Stolen by optimized_mir
	// (which first ensures mir_for_ctfe of const fns) or, for consts and
	// statics, by mir_for_ctfe; const fns' mir_for_ctfe clones it.
	MirDropsElaboratedAndConstCheckedQuery = NewQuery[base.DefId, *mir.Steal[mir.Body]]("mir_drops_elaborated_and_const_checked")
	// TrivialConstQuery: the value of a const item whose built body is
	// trivially its value, nil if it is not trivial (rustc trivial_const).
	// It reads mir_built.
	TrivialConstQuery = NewQuery[base.DefId, *mir.TrivialConst]("trivial_const").SingleFlight()
	// MirForCtfeQuery: the body const eval interprets (rustc
	// mir_for_ctfe): consts, statics, anon/inline consts, ctors and
	// const fns.
	MirForCtfeQuery = NewQuery[base.DefId, *mir.Body]("mir_for_ctfe")
	// OptimizedMirQuery: the body code generation uses, phase
	// RuntimeOptimized (rustc optimized_mir).
	OptimizedMirQuery = NewQuery[base.DefId, *mir.Body]("optimized_mir")
	// PromotedMirQuery: the optimized promoted bodies of a body, indexed
	// by mir.Promoted (rustc promoted_mir).
	PromotedMirQuery = NewQuery[base.DefId, []*mir.Body]("promoted_mir")
	// MirShimsQuery: the body of a shim instance kind (rustc mir_shims).
	MirShimsQuery = NewQuery[ty.InstanceKind, *mir.Body]("mir_shims")
	// MirCoroutineWitnessesQuery: the layout of the locals a coroutine
	// keeps across suspension points, for auto-trait computation of
	// coroutine witnesses; nil if def is not a coroutine body (rustc
	// mir_coroutine_witnesses).
	MirCoroutineWitnessesQuery = NewQuery[base.DefId, *mir.CoroutineLayout]("mir_coroutine_witnesses")
	// IsMirAvailableQuery: whether optimized_mir can be asked for def
	// (rustc is_mir_available).
	IsMirAvailableQuery = NewQuery[base.DefId, bool]("is_mir_available")
	// IsCtfeMirAvailableQuery: whether mir_for_ctfe can be asked for def
	// (rustc is_ctfe_mir_available).
	IsCtfeMirAvailableQuery = NewQuery[base.DefId, bool]("is_ctfe_mir_available")
	// CrossCrateInlinableQuery: whether def is instantiated in every
	// codegen unit that uses it (rustc cross_crate_inlinable).
	CrossCrateInlinableQuery = NewQuery[base.DefId, bool]("cross_crate_inlinable")
	// MirInlinerCalleesQuery: the items the optimized MIR of a body
	// instance calls, as Item-kind instances carrying rustc's (DefId,
	// GenericArgs) pairs, for inliner cycle detection (rustc
	// mir_inliner_callees). Provider: mirxform.
	MirInlinerCalleesQuery = NewQuery[ty.InstanceKind, []ty.Instance]("mir_inliner_callees")
	// MirCallgraphCyclicQuery: the local functions on a call-graph cycle
	// through def, nil if there is none (rustc mir_callgraph_cyclic's
	// Option<&UnordSet<LocalDefId>>). Provider: mirxform.
	MirCallgraphCyclicQuery = NewQuery[base.DefId, *CallgraphCyclic]("mir_callgraph_cyclic")

	// EvalToAllocationRawQuery: evaluates a constant to memory (rustc
	// eval_to_allocation_raw). Do not call directly: use
	// ConstEvalGlobalId and friends.
	EvalToAllocationRawQuery = NewQuery[mir.GlobalIdInEnv, mir.EvalToAllocationResult]("eval_to_allocation_raw")
	// EvalStaticInitializerQuery: the memory of a static's initial value
	// (rustc eval_static_initializer).
	EvalStaticInitializerQuery = NewQuery[base.DefId, mir.EvalStaticInitializerResult]("eval_static_initializer")
	// EvalToConstValueRawQuery: evaluates a constant to a MIR value (rustc
	// eval_to_const_value_raw).
	EvalToConstValueRawQuery = NewQuery[mir.GlobalIdInEnv, mir.EvalToConstValueResult]("eval_to_const_value_raw")
	// EvalToValTreeQuery: evaluates a constant to a type-level value
	// (rustc eval_to_valtree).
	EvalToValTreeQuery = NewQuery[mir.GlobalIdInEnv, mir.EvalToValTreeResult]("eval_to_valtree")
	// ValTreeToConstValQuery: converts a value const (ty.ConstValue
	// kind) to a MIR value (rustc valtree_to_const_val).
	ValTreeToConstValQuery = NewQuery[*ty.Const, mir.ConstValue]("valtree_to_const_val")
	// TagForVariantQuery: the tag value stored for a variant, not OK if
	// the variant is stored without a tag (niche-encoded untagged
	// variant) (rustc tag_for_variant).
	TagForVariantQuery = NewQuery[TagForVariantKey, OptScalarInt]("tag_for_variant")

	// SymbolNameQuery: the linker symbol of an instance (rustc
	// symbol_name).
	SymbolNameQuery = NewQuery[ty.Instance, string]("symbol_name")
	// TypeIdHashQuery: the 128-bit identity of a monomorphic type behind
	// core::any::TypeId (rustc tcx.type_id_hash). Provided by mangle.
	TypeIdHashQuery = NewQuery[*ty.Ty, base.Uint128]("type_id_hash")

	// allocMapQuery holds the compilation's global allocation table.
	allocMapQuery = NewQuery[struct{}, *mir.AllocMap]("alloc_map")
)

func init() {
	allocMapQuery.Provide(func(*Ctxt, struct{}) *mir.AllocMap { return mir.NewAllocMap() })
}

// AllocMap returns the global allocation table of the compilation (rustc
// tcx.alloc_map plus reserve_and_set_*). It is safe for concurrent use.
func (tcx *Ctxt) AllocMap() *mir.AllocMap { return allocMapQuery.Get(tcx, struct{}{}) }

// GlobalAlloc returns what id refers to (rustc global_alloc).
func (tcx *Ctxt) GlobalAlloc(id mir.AllocId) mir.GlobalAlloc { return tcx.AllocMap().Get(id) }

// MirBuilt returns the built MIR of def.
func (tcx *Ctxt) MirBuilt(def base.DefId) *mir.Steal[mir.Body] { return MirBuiltQuery.Get(tcx, def) }

// BuildMirInner builds and returns the raw MIR of body owner def. Every
// call runs the provider again (see BuildMirInnerQuery).
func (tcx *Ctxt) BuildMirInner(def base.DefId) *mir.Body {
	q := BuildMirInnerQuery
	p := q.getProvider(tcx)
	if p == nil {
		base.Bugf("middle: query %s(%v) has no provider", q.info.name, def)
	}
	for i := len(tcx.stack) - 1; i >= 0; i-- {
		if f := tcx.stack[i]; f.q == &q.info && f.key == any(def) {
			base.Bugf("%s", tcx.cycleReport(i, &q.info, def))
		}
	}
	return q.compute(tcx, p, def, def)
}

// MirConstQualif returns the qualifs of const item def.
func (tcx *Ctxt) MirConstQualif(def base.DefId) mir.ConstQualifs {
	return MirConstQualifQuery.Get(tcx, def)
}

// MirPromoted returns def's body after promotion and its promoteds.
func (tcx *Ctxt) MirPromoted(def base.DefId) *mir.WithPromoted { return MirPromotedQuery.Get(tcx, def) }

// MirDropsElaboratedAndConstChecked returns def's body after drop
// elaboration.
func (tcx *Ctxt) MirDropsElaboratedAndConstChecked(def base.DefId) *mir.Steal[mir.Body] {
	return MirDropsElaboratedAndConstCheckedQuery.Get(tcx, def)
}

// TrivialConst returns the value of const item def if its body is trivial.
func (tcx *Ctxt) TrivialConst(def base.DefId) *mir.TrivialConst {
	return TrivialConstQuery.Get(tcx, def)
}

// MirForCtfe returns the body const eval interprets for def.
func (tcx *Ctxt) MirForCtfe(def base.DefId) *mir.Body { return MirForCtfeQuery.Get(tcx, def) }

// OptimizedMir returns the optimized body of def.
func (tcx *Ctxt) OptimizedMir(def base.DefId) *mir.Body { return OptimizedMirQuery.Get(tcx, def) }

// PromotedMir returns the promoted bodies of def.
func (tcx *Ctxt) PromotedMir(def base.DefId) []*mir.Body { return PromotedMirQuery.Get(tcx, def) }

// MirShims returns the body of shim kind k.
func (tcx *Ctxt) MirShims(k ty.InstanceKind) *mir.Body { return MirShimsQuery.Get(tcx, k) }

// MirCoroutineWitnesses returns the coroutine layout used for witness
// auto-trait computation, nil for non-coroutines.
func (tcx *Ctxt) MirCoroutineWitnesses(def base.DefId) *mir.CoroutineLayout {
	return MirCoroutineWitnessesQuery.Get(tcx, def)
}

// IsMirAvailable reports whether def has optimized MIR.
func (tcx *Ctxt) IsMirAvailable(def base.DefId) bool { return IsMirAvailableQuery.Get(tcx, def) }

// IsCtfeMirAvailable reports whether def has MIR for const eval.
func (tcx *Ctxt) IsCtfeMirAvailable(def base.DefId) bool {
	return IsCtfeMirAvailableQuery.Get(tcx, def)
}

// CrossCrateInlinable reports whether def is instantiated where used.
func (tcx *Ctxt) CrossCrateInlinable(def base.DefId) bool {
	return CrossCrateInlinableQuery.Get(tcx, def)
}

// CallgraphCyclic is the set of local functions in the call-graph cycles
// through a function (the value of mir_callgraph_cyclic).
type CallgraphCyclic struct {
	Defs map[base.DefId]struct{}
}

// Contains reports whether def is in the set.
func (c *CallgraphCyclic) Contains(def base.DefId) bool {
	_, ok := c.Defs[def]
	return ok
}

// MirInlinerCallees returns the items the optimized MIR of k calls.
func (tcx *Ctxt) MirInlinerCallees(k ty.InstanceKind) []ty.Instance {
	return MirInlinerCalleesQuery.Get(tcx, k)
}

// MirCallgraphCyclic returns the local functions in call-graph cycles
// through def, nil if def is on no cycle.
func (tcx *Ctxt) MirCallgraphCyclic(def base.DefId) *CallgraphCyclic {
	return MirCallgraphCyclicQuery.Get(tcx, def)
}

// SymbolName returns the linker symbol of instance i.
func (tcx *Ctxt) SymbolName(i ty.Instance) string { return SymbolNameQuery.Get(tcx, i) }

// TypeIdHash returns the TypeId hash of t.
func (tcx *Ctxt) TypeIdHash(t *ty.Ty) base.Uint128 { return TypeIdHashQuery.Get(tcx, t) }

// ValTreeToConstVal converts a value const to a MIR value.
func (tcx *Ctxt) ValTreeToConstVal(c *ty.Const) mir.ConstValue {
	return ValTreeToConstValQuery.Get(tcx, c)
}

// TagForVariant returns the tag of variant v of t, if it has one.
func (tcx *Ctxt) TagForVariant(env ty.TypingEnv, t *ty.Ty, v mir.VariantIdx) (ty.ScalarInt, bool) {
	r := TagForVariantQuery.Get(tcx, TagForVariantKey{env, t, v})
	return r.Value, r.OK
}

// EvalStaticInitializer returns the memory of static def's initial
// value.
func (tcx *Ctxt) EvalStaticInitializer(def base.DefId) (*mir.Allocation, *mir.ErrorHandled) {
	r := EvalStaticInitializerQuery.Get(tcx, def)
	return r.Alloc, r.Err
}

// InstanceMir returns the MIR of an instance kind: mir_for_ctfe for
// consts, statics and constructors, optimized_mir for other items,
// mir_shims for shims (rustc instance_mir).
func (tcx *Ctxt) InstanceMir(k ty.InstanceKind) *mir.Body {
	switch k.Tag {
	case ty.InstItem:
		switch tcx.DefKind(k.Def) {
		case base.DefConst, base.DefStatic, base.DefAssocConst, base.DefCtor, base.DefAnonConst, base.DefInlineConst:
			return tcx.MirForCtfe(k.Def)
		}
		return tcx.OptimizedMir(k.Def)
	case ty.InstIntrinsic, ty.InstLlvmIntrinsic:
		base.Bugf("middle: intrinsics have no instance MIR")
	case ty.InstVirtual:
		base.Bugf("middle: virtual dispatches have no instance MIR")
	}
	return tcx.MirShims(k)
}

// CoroutineLayout returns the layout of the coroutine def instantiated
// with args (rustc TyCtxt::coroutine_layout). The result's field types are
// in terms of def's identity args. It returns nil only when the layout is
// too generic to know (the coroutine of `async_drop_in_place::<T>` for a
// generic non-coroutine T).
func (tcx *Ctxt) CoroutineLayout(def base.DefId, args ty.GenericArgs) *mir.CoroutineLayout {
	if tcx.IsAsyncDropInPlaceCoroutine(def) {
		argTy := args.TypeAt(0)
		if argTy.IsCoroutine() {
			si := mir.OutermostSourceInfo(tcx.DefSpan(def))
			l := &mir.CoroutineLayout{StorageConflicts: mir.NewBitMatrix(0, 0)}
			for range mir.CoroutineReservedVariants {
				l.VariantFields = append(l.VariantFields, nil)
				l.VariantSourceInfo = append(l.VariantSourceInfo, si)
			}
			return l
		}
		if argTy.Flags()&ty.HasParam != 0 {
			return nil
		}
		return mustCoroutineLayout(tcx.MirShims(ty.InstanceKind{Tag: ty.InstAsyncDropGlue, Def: def, Ty: ty.NewCoroutine(def, args)}), def)
	}
	body := tcx.OptimizedMir(def)
	kindTy := args.AsCoroutine().KindTy()
	if !kindTy.IsUnit() {
		identity := tcx.TypeOf(def).Args().AsCoroutine().KindTy()
		if identity != kindTy {
			// The by-move body of a by-ref coroutine from a
			// coroutine-closure.
			body = tcx.OptimizedMir(tcx.CoroutineByMoveBodyDefId(def))
		}
	}
	return mustCoroutineLayout(body, def)
}

func mustCoroutineLayout(b *mir.Body, def base.DefId) *mir.CoroutineLayout {
	l := b.CoroutineLayoutRaw()
	if l == nil {
		base.Bugf("middle: no coroutine layout for %v", def)
	}
	return l
}

// ConstEvalPoly evaluates the non-generic constant def in its own
// post-analysis typing env (rustc const_eval_poly), e.g. an explicit enum
// discriminant.
func (tcx *Ctxt) ConstEvalPoly(def base.DefId) (mir.ConstValue, *mir.ErrorHandled) {
	cid := mir.GlobalId{Instance: ty.NewInstance(def, tcx.IdentityArgs(def))}
	return tcx.ConstEvalGlobalId(tcx.TypingEnvPostAnalysis(def), cid, base.Span{})
}

// ConstEvalPolyToAlloc evaluates def to memory (rustc
// const_eval_poly_to_alloc).
func (tcx *Ctxt) ConstEvalPolyToAlloc(def base.DefId) (mir.ConstAlloc, *mir.ErrorHandled) {
	cid := mir.GlobalId{Instance: ty.NewInstance(def, tcx.IdentityArgs(def))}
	r := EvalToAllocationRawQuery.Get(tcx, mir.GlobalIdInEnv{Env: tcx.WithPostAnalysisNormalized(tcx.TypingEnvPostAnalysis(def)), Id: cid})
	return r.Alloc, r.Err
}

// ConstEvalResolve resolves and evaluates a MIR unevaluated constant
// (rustc const_eval_resolve). It fails with TooGeneric when the instance
// cannot be resolved in env.
func (tcx *Ctxt) ConstEvalResolve(env ty.TypingEnv, ct mir.UnevaluatedConst, span base.Span) (mir.ConstValue, *mir.ErrorHandled) {
	if ct.Args.HasInfer() {
		base.Bugf("middle: ConstEvalResolve with inference variables")
	}
	inst, ok := tcx.TryResolveInstance(env, ct.Def, ct.Args)
	if !ok {
		return mir.ConstValue{}, &mir.ErrorHandled{Kind: mir.TooGeneric}
	}
	return tcx.ConstEvalGlobalId(env, mir.GlobalId{Instance: inst, Promoted: ct.Promoted}, span)
}

// ConstEvalInstance evaluates the constant instance i (rustc
// const_eval_instance).
func (tcx *Ctxt) ConstEvalInstance(env ty.TypingEnv, i ty.Instance, span base.Span) (mir.ConstValue, *mir.ErrorHandled) {
	return tcx.ConstEvalGlobalId(env, mir.GlobalId{Instance: i}, span)
}

// ConstEvalGlobalId evaluates cid to a MIR value (rustc
// const_eval_global_id).
func (tcx *Ctxt) ConstEvalGlobalId(env ty.TypingEnv, cid mir.GlobalId, span base.Span) (mir.ConstValue, *mir.ErrorHandled) {
	r := EvalToConstValueRawQuery.Get(tcx, mir.GlobalIdInEnv{Env: tcx.WithPostAnalysisNormalized(env), Id: cid})
	return r.Value, r.Err.WithSpan(span)
}

// ConstEvalGlobalIdForTypeck evaluates cid to a value tree (rustc
// const_eval_global_id_for_typeck). Success: (valtree, nil, nil). The
// value has no valtree form: (zero, offending type, nil). Failure: (zero,
// nil, err).
func (tcx *Ctxt) ConstEvalGlobalIdForTypeck(env ty.TypingEnv, cid mir.GlobalId, span base.Span) (ty.ValTree, *ty.Ty, *mir.ErrorHandled) {
	r := EvalToValTreeQuery.Get(tcx, mir.GlobalIdInEnv{Env: tcx.WithPostAnalysisNormalized(env), Id: cid})
	if r.Err != nil {
		return ty.ValTree{}, nil, r.Err.WithSpan(span)
	}
	if r.NonSupportedTy != nil {
		return ty.ValTree{}, r.NonSupportedTy, nil
	}
	return r.ValTree, nil, nil
}

// ConstEvalResolveForTypeck resolves and evaluates a type-system
// unevaluated constant to a value tree (rustc
// const_eval_resolve_for_typeck); results as for
// [Ctxt.ConstEvalGlobalIdForTypeck], with TooGeneric when the instance
// cannot be resolved in env.
func (tcx *Ctxt) ConstEvalResolveForTypeck(env ty.TypingEnv, uv ty.UnevaluatedConst, span base.Span) (ty.ValTree, *ty.Ty, *mir.ErrorHandled) {
	if uv.Args.HasInfer() {
		base.Bugf("middle: ConstEvalResolveForTypeck with inference variables")
	}
	env = tcx.WithPostAnalysisNormalized(env)
	inst, ok := tcx.TryResolveInstance(env, uv.Def, uv.Args)
	if !ok {
		return ty.ValTree{}, nil, &mir.ErrorHandled{Kind: mir.TooGeneric}
	}
	return tcx.ConstEvalGlobalIdForTypeck(env, mir.GlobalId{Instance: inst}, span)
}
