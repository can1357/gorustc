package typeck

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/infer"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/traits"
	"cmd/compile/internal/rust/ty"
)

// Method probing: a port of rustc_hir_typeck/src/method/probe.rs without
// the diagnostic paths (suggestions, similar names, private-candidate and
// unsatisfied-predicate reporting, return-type probing, lints).
//
// rustc computes the autoderef steps of the receiver in the canonical
// query method_autoderef_steps: each step's type is turned into a query
// response as the step is reached, carrying the values the receiver's
// inference variables had at that point, and the probe instantiates a
// step's response (applying only those values) when it tries candidates
// on that step. Here the steps are computed in this body's inference
// context inside a snapshot that is rolled back afterwards; each step
// records the same response (see [canonicalResponse]), so later steps'
// inference (e.g. normalizing `<Foo<?T> as Deref>::Target` choosing the
// only impl and setting ?T) does not leak into earlier steps. The
// obligations of overloaded derefs are dropped as rustc's
// make_query_response_ignoring_pending_obligations drops them.

// probeMode says how a probe looks up items (rustc Mode).
type probeMode uint8

const (
	// probeModeMethodCall: `receiver.name(...)`; autoderefs the receiver,
	// matches the method's `self` type, ignores static items.
	probeModeMethodCall probeMode = iota
	// probeModePath: `Type::name` / `<T>::name`; no autoderef, matches the
	// impl's self type, includes associated consts and static fns.
	probeModePath
)

// probeScopeKind is the variant of a [probeScope].
type probeScopeKind uint8

const (
	// probeTraitsInScope: inherent candidates and the traits in scope.
	probeTraitsInScope probeScopeKind = iota
	// probeSingle: only the pre-resolved item single (delegation).
	probeSingle
)

// probeScope says which candidates a probe assembles (rustc ProbeScope;
// AllTraits is diagnostic-only and not ported).
type probeScope struct {
	kind probeScopeKind
	// single is the item of probeSingle.
	single base.DefId
	// selfTyOverride replaces the method's `self` type for probeSingle
	// (delegation of non-first arguments); nil if none.
	selfTyOverride *ty.Ty
}

// probeError is why a probe failed (rustc MethodError, reduced to what
// valid programs can observe).
type probeError uint8

const (
	probeOk probeError = iota
	probeNoMatch
	probeAmbiguity
)

func (e probeError) String() string {
	return [...]string{"ok", "no applicable item", "ambiguous items"}[e]
}

// candidateStep is one type the receiver can be autoderefed to (rustc
// CandidateStep).
type candidateStep struct {
	selfTy     canonicalResponse
	autoderefs int
	// fromUnsafeDeref: reaching selfTy dereferences a raw pointer.
	fromUnsafeDeref bool
	// unsize: the final array-to-slice step.
	unsize bool
	// reachableViaDeref: reachable by the Deref chain, not only by the
	// (longer) Receiver chain of arbitrary self types.
	reachableViaDeref bool
}

// methodAutoderefBadTy is the receiver's final autoderef type when it is
// an unresolved type variable or an error (rustc MethodAutoderefBadTy).
type methodAutoderefBadTy struct {
	reachedRawPointer bool
	ty                canonicalResponse
}

// methodAutoderefStepsResult is the result of the autoderef steps of a
// receiver (rustc MethodAutoderefStepsResult) together with the
// receiver's unresolved inference variables (rustc's
// OriginalQueryValues), which every response's vals correspond to.
type methodAutoderefStepsResult struct {
	origVars     []ty.GenericArg
	steps        []candidateStep
	badTy        *methodAutoderefBadTy
	reachedLimit bool
}

// canonicalResponse is a type computed inside the rolled-back steps
// snapshot (rustc Canonical<QueryResponse<Ty>>). value and vals (the
// values of the original variables when value was computed, index for
// index) are fully resolved as of then; the inference variables left in
// them are mere labels, possibly of variables that no longer exist, and
// are only ever replaced by fresh variables, never resolved.
type canonicalResponse struct {
	vals  []ty.GenericArg
	value *ty.Ty
}

// candidateKind is the variant of a [candidate].
type candidateKind uint8

const (
	inherentImplCandidate candidateKind = iota
	objectCandidate
	traitCandidate
	whereClauseCandidate
)

// candidate is an item that may be the one a probe resolves to (rustc
// Candidate).
type candidate struct {
	item *ty.AssocItem
	kind candidateKind
	// implDef is the impl of an inherentImplCandidate.
	implDef base.DefId
	// traitRef is the trait ref of object, trait and where-clause
	// candidates.
	traitRef ty.TraitRef
	// isAmbiguouslyImported marks trait candidates from an ambiguous glob
	// import.
	isAmbiguouslyImported bool
}

// pickKind is the variant of a [pick].
type pickKind uint8

const (
	inherentImplPick pickKind = iota
	objectPick
	traitPick
	whereClausePick
)

// autorefOrPtrKind is the variant of an [autorefOrPtrAdjustment].
type autorefOrPtrKind uint8

const (
	adjustNone autorefOrPtrKind = iota
	// adjustAutoref adds `&`/`&mut` (and maybe unsizes an array).
	adjustAutoref
	// adjustToConstPtr converts `*mut T` to `*const T`.
	adjustToConstPtr
	// adjustReborrowPin reborrows a `Pin<&mut T>`/`Pin<&T>`.
	adjustReborrowPin
)

// autorefOrPtrAdjustment is the final receiver adjustment of a pick
// (rustc Option<AutorefOrPtrAdjustment>).
type autorefOrPtrAdjustment struct {
	kind   autorefOrPtrKind
	mutbl  ty.Mutability
	unsize bool
}

// pick is the result of a successful probe (rustc Pick, without its
// diagnostic-only fields).
type pick struct {
	item *ty.AssocItem
	kind pickKind
	// isAmbiguouslyImported is set for trait picks from an ambiguous glob
	// import.
	isAmbiguouslyImported bool
	// whereClauseTraitRef is the trait ref of a whereClausePick.
	whereClauseTraitRef ty.TraitRef
	// autoderefs is the number of derefs applied to the receiver.
	autoderefs int
	adjustment autorefOrPtrAdjustment
}

// probeContext is the state of one probe (rustc ProbeContext).
type probeContext struct {
	fcx        *FnCtxt
	span       base.Span
	mode       probeMode
	methodName base.Ident
	// origVars are the receiver's variables the steps' responses refer to.
	origVars []ty.GenericArg
	steps    []candidateStep

	inherentCandidates  []candidate
	extensionCandidates []candidate
	// implDups are the impls already assembled (membership only).
	implDups map[base.DefId]struct{}

	scopeExprId    hir.HirId
	selfTyOverride *ty.Ty
}

// probeForName probes for the item itemName on selfTy (rustc
// probe_for_name with IsSuggestion(false) and no return type). Nothing it
// does to the inference context survives except, as in rustc, equating a
// diverging receiver variable with `!` and the instantiation of the final
// autoderef type that check needs.
func (fcx *FnCtxt) probeForName(mode probeMode, itemName base.Ident, selfTy *ty.Ty, scopeExprId hir.HirId, scope probeScope) (*pick, probeError) {
	span := itemName.Span
	steps := fcx.probeSteps(mode, selfTy)
	if steps.reachedLimit {
		base.Bugf("typeck: reached the recursion limit while auto-dereferencing %v at %v", fcx.resolveVarsIfPossible(selfTy), span)
	}
	if bad := steps.badTy; bad != nil {
		t := fcx.instantiateQueryResponse(span, steps.origVars, bad.ty)
		switch {
		case bad.reachedRawPointer && !fcx.featureEnabled("arbitrary_self_types_pointers") && fcx.edition < base.Edition2018:
			// rustc only lints here (TYVAR_BEHIND_RAW_POINTER).
		case fcx.isDivergingTyVar(t):
			// rustc lints METHOD_CALL_ON_DIVERGING_INFER_VAR, demands the
			// variable be `!` and probes on.
			fcx.demandEqtype(span, t, ty.Types.Never)
		default:
			base.Bugf("typeck: type annotations needed for method receiver %v at %s; pending obligations: %v", t, fcx.tcx.SpanString(span), fcx.fulfill.PendingObligations())
		}
	}
	var (
		res *pick
		err probeError
	)
	fcx.infcx.Probe(func(infer.Snapshot) {
		pcx := &probeContext{fcx: fcx, span: span, mode: mode, methodName: itemName, origVars: steps.origVars, steps: steps.steps, scopeExprId: scopeExprId}
		switch scope.kind {
		case probeTraitsInScope:
			pcx.assembleInherentCandidates()
			pcx.assembleExtensionCandidatesForTraitsInScope()
		case probeSingle:
			pcx.assembleSingle(scope.single, scope.selfTyOverride)
		}
		res, err = pcx.pick()
	})
	return res, err
}

// featureEnabled reports whether the crate of the body enables feature
// name (rustc tcx.features() of the local crate).
func (fcx *FnCtxt) featureEnabled(name string) bool {
	return fcx.tcx.FeatureEnabled(fcx.bodyDefId.Krate, name)
}

// isDivergingTyVar reports whether t is a type variable related by
// subtyping to a variable `!` was coerced into.
func (fcx *FnCtxt) isDivergingTyVar(t *ty.Ty) bool {
	t = fcx.shallowResolve(t)
	if !t.IsTyVar() {
		return false
	}
	root := fcx.infcx.SubUnificationTableRootVar(infer.TyVid(t.InferTy().Index))
	for _, v := range fcx.divergingTypeVars {
		if fcx.infcx.SubUnificationTableRootVar(v) == root {
			return true
		}
	}
	return false
}

// probeSteps returns the candidate steps of selfTy for mode: the autoderef
// steps for method calls, selfTy alone for paths. Nothing it does to the
// inference context survives.
func (fcx *FnCtxt) probeSteps(mode probeMode, selfTy *ty.Ty) methodAutoderefStepsResult {
	selfTy = fcx.resolveVarsIfPossible(selfTy)
	orig := collectInferVars(selfTy)
	if mode == probeModePath {
		return methodAutoderefStepsResult{
			origVars: orig,
			steps:    []candidateStep{{selfTy: canonicalResponse{vals: orig, value: selfTy}, reachableViaDeref: true}},
		}
	}
	return infer.ProbeValue(fcx.infcx, func(infer.Snapshot) methodAutoderefStepsResult {
		r := fcx.methodAutoderefSteps(selfTy, orig)
		r.origVars = orig
		return r
	})
}

// makeQueryResponse records t with the current values of the original
// variables orig (rustc make_query_response_ignoring_pending_obligations).
func (fcx *FnCtxt) makeQueryResponse(orig []ty.GenericArg, t *ty.Ty) canonicalResponse {
	vals := make([]ty.GenericArg, len(orig))
	for i, o := range orig {
		vals[i] = infer.ResolveVarsIfPossible(fcx.infcx, o)
	}
	return canonicalResponse{vals: vals, value: fcx.resolveVarsIfPossible(t)}
}

// instantiateQueryResponse instantiates r in the current inference
// context: its variables become fresh ones and the original variables
// are equated with their recorded values (rustc
// probe_instantiate_query_response; the obligations of the equations only
// matter to the new solver and are dropped).
func (fcx *FnCtxt) instantiateQueryResponse(span base.Span, orig []ty.GenericArg, r canonicalResponse) *ty.Ty {
	f := &labelInstantiator{infcx: fcx.infcx, span: span}
	at := fcx.at(fcx.misc(span))
	for i, o := range orig {
		v := r.vals[i].FoldWith(f)
		if _, err := at.EqArg(infer.DefineOpaqueTypes(true), o, v); err != nil {
			base.Bugf("typeck: instantiating autoderef step %v failed: %v", r.value, err)
		}
	}
	return r.value.FoldWith(f)
}

// methodAutoderefSteps computes the types the receiver selfTy can be
// autoderefed to, with the array-to-slice step at the end, following the
// Receiver chain (and recording reachability through Deref) under
// arbitrary self types (rustc method_autoderef_steps, old solver: no
// receiver is an opaque type's hidden-type variable). It runs inside a
// snapshot the caller rolls back; each step's type is recorded as a
// response relative to the receiver's original variables orig.
func (fcx *FnCtxt) methodAutoderefSteps(selfTy *ty.Ty, orig []ty.GenericArg) (r methodAutoderefStepsResult) {
	viaDeref := newAutoderef(fcx.infcx, fcx.paramEnv, fcx.bodyDefId, base.Span{}, selfTy).IncludeRawPointers()
	reachedRawPointer := false
	if fcx.featureEnabled("arbitrary_self_types") || fcx.featureEnabled("arbitrary_self_types_pointers") {
		viaReceiver := newAutoderef(fcx.infcx, fcx.paramEnv, fcx.bodyDefId, base.Span{}, selfTy).IncludeRawPointers().UseReceiverTrait()
		derefDone := false
		for {
			t, d, ok := viaReceiver.Next()
			if !ok {
				break
			}
			reachable := false
			if !derefDone {
				if _, _, ok := viaDeref.Next(); ok {
					reachable = true
				} else {
					derefDone = true
				}
			}
			r.steps = append(r.steps, candidateStep{selfTy: fcx.makeQueryResponse(orig, t), autoderefs: d, fromUnsafeDeref: reachedRawPointer, reachableViaDeref: reachable})
			if t.IsUnsafePtr() {
				reachedRawPointer = true
			}
		}
		r.reachedLimit = viaReceiver.ReachedRecursionLimit()
	} else {
		for {
			t, d, ok := viaDeref.Next()
			if !ok {
				break
			}
			r.steps = append(r.steps, candidateStep{selfTy: fcx.makeQueryResponse(orig, t), autoderefs: d, fromUnsafeDeref: reachedRawPointer, reachableViaDeref: true})
			if t.IsUnsafePtr() {
				reachedRawPointer = true
			}
		}
		r.reachedLimit = viaDeref.ReachedRecursionLimit()
	}
	final := fcx.resolveVarsIfPossible(viaDeref.FinalTy())
	switch {
	case final.IsTyVar(), final.Kind() == ty.Error:
		r.badTy = &methodAutoderefBadTy{reachedRawPointer: reachedRawPointer, ty: fcx.makeQueryResponse(orig, final)}
	case final.Kind() == ty.Array:
		autoderefs := -1
		for _, s := range r.steps {
			if s.reachableViaDeref {
				autoderefs++
			}
		}
		r.steps = append(r.steps, candidateStep{
			selfTy:            fcx.makeQueryResponse(orig, ty.NewSlice(final.Elem())),
			autoderefs:        autoderefs,
			fromUnsafeDeref:   reachedRawPointer,
			unsize:            true,
			reachableViaDeref: true,
		})
	}
	return r
}

// collectInferVars returns the distinct inference variables of the
// resolved type t in order of first occurrence (the variables rustc's
// canonicalization of the receiver abstracts).
func collectInferVars(t *ty.Ty) []ty.GenericArg {
	if !t.HasInfer() {
		return nil
	}
	c := &inferVarCollector{}
	t.FoldWith(c)
	return c.out
}

// inferVarCollector is the folder of collectInferVars; seen is only
// looked up, never iterated.
type inferVarCollector struct {
	seen   map[ty.InferTy]struct{}
	consts map[uint32]struct{}
	out    []ty.GenericArg
}

func (c *inferVarCollector) FoldTy(t *ty.Ty) *ty.Ty {
	if !t.HasInfer() {
		return t
	}
	if t.Kind() == ty.Infer {
		v := t.InferTy()
		if c.seen == nil {
			c.seen = make(map[ty.InferTy]struct{})
		}
		if _, ok := c.seen[v]; !ok {
			c.seen[v] = struct{}{}
			c.out = append(c.out, ty.TypeArg(t))
		}
		return t
	}
	return ty.SuperFoldTy(c, t)
}

func (c *inferVarCollector) FoldConst(ct *ty.Const) *ty.Const {
	if ct.Flags()&ty.HasInfer == 0 {
		return ct
	}
	if ct.Kind() == ty.ConstInfer {
		i := ct.InferConst().Index
		if c.consts == nil {
			c.consts = make(map[uint32]struct{})
		}
		if _, ok := c.consts[i]; !ok {
			c.consts[i] = struct{}{}
			c.out = append(c.out, ty.ConstArg(ct))
		}
		return ct
	}
	return ty.SuperFoldConst(c, ct)
}

// ---- candidate assembly ----

// variance is how receiver types are related: covariantly for method
// calls, invariantly for paths.
func (pcx *probeContext) variance() infer.Variance {
	if pcx.mode == probeModeMethodCall {
		return infer.Covariant
	}
	return infer.Invariant
}

// pushCandidate adds c to the inherent or extension candidates if its item
// is visible from the body; private candidates only serve diagnostics in
// rustc and are dropped.
func (pcx *probeContext) pushCandidate(c candidate, isInherent bool) {
	tcx := pcx.fcx.tcx
	container := tcx.Parent(c.item.Def)
	_, scope := pcx.fcx.adjustIdentAndGetScope(pcx.methodName, container)
	if !tcx.Visibility(c.item.Def).IsAccessibleFrom(tcx, scope) {
		return
	}
	if isInherent {
		pcx.inherentCandidates = append(pcx.inherentCandidates, c)
	} else {
		pcx.extensionCandidates = append(pcx.extensionCandidates, c)
	}
}

// assembleSingle assembles the one pre-resolved candidate of
// probeSingle (rustc ProbeScope::Single).
func (pcx *probeContext) assembleSingle(def base.DefId, selfTyOverride *ty.Ty) {
	tcx := pcx.fcx.tcx
	item := tcx.AssociatedItem(def)
	parent := tcx.Parent(def)
	traitArgs := pcx.fcx.infcx.FreshArgsForItem(tcx.DefSpan(parent), parent)
	pcx.selfTyOverride = selfTyOverride
	c := candidate{item: item}
	switch item.Container {
	case ty.ContainerTrait:
		c.kind = traitCandidate
		c.traitRef = ty.TraitRef{Def: parent, Args: traitArgs}
	case ty.ContainerInherentImpl:
		c.kind = inherentImplCandidate
		c.implDef = parent
	default:
		base.Bugf("typeck: single probe candidate %v is a trait impl item", def)
	}
	pcx.pushCandidate(c, false)
}

// assembleInherentCandidates assembles the inherent candidates of every
// step.
func (pcx *probeContext) assembleInherentCandidates() {
	for i := range pcx.steps {
		pcx.assembleProbe(pcx.steps[i].selfTy.value, pcx.steps[i].autoderefs)
	}
}

// assembleProbe assembles the inherent candidates of one step type, whose
// variables are labels (rustc assemble_probe, which also only looks at
// the raw canonical type).
func (pcx *probeContext) assembleProbe(selfTy *ty.Ty, receiverSteps int) {
	switch selfTy.Kind() {
	case ty.Dynamic:
		p, ok := selfTy.Preds().PrincipalDefId()
		if !ok {
			return
		}
		// Object candidates use the step type with its variables
		// replaced by unrelated fresh ones (rustc instantiates the
		// canonical step and drops the variable values).
		pcx.assembleInherentCandidatesFromObject(selfTy.FoldWith(&labelInstantiator{infcx: pcx.fcx.infcx, span: pcx.span}))
		pcx.assembleInherentImplCandidatesForType(p, receiverSteps)
		pcx.assembleInherentCandidatesForIncoherentTy(selfTy, receiverSteps)
	case ty.Adt:
		pcx.assembleInherentImplCandidatesForType(selfTy.AdtDef().Did, receiverSteps)
		pcx.assembleInherentCandidatesForIncoherentTy(selfTy, receiverSteps)
	case ty.Foreign:
		pcx.assembleInherentImplCandidatesForType(selfTy.DefId(), receiverSteps)
		pcx.assembleInherentCandidatesForIncoherentTy(selfTy, receiverSteps)
	case ty.Param:
		pcx.assembleInherentCandidatesFromParam(selfTy)
	case ty.Bool, ty.Char, ty.Int, ty.Uint, ty.Float, ty.Str, ty.Array, ty.Slice, ty.RawPtr, ty.Ref, ty.Never, ty.Tuple:
		pcx.assembleInherentCandidatesForIncoherentTy(selfTy, receiverSteps)
	}
}

// labelInstantiator replaces the variable labels of a
// [canonicalResponse] by fresh variables, the same label always by the
// same fresh variable (rustc instantiate_canonical). Its maps are only
// looked up, never iterated.
type labelInstantiator struct {
	infcx  *infer.InferCtxt
	span   base.Span
	tys    map[ty.InferTy]*ty.Ty
	consts map[uint32]*ty.Const
}

func (g *labelInstantiator) FoldTy(t *ty.Ty) *ty.Ty {
	if !t.HasInfer() {
		return t
	}
	if t.Kind() != ty.Infer {
		return ty.SuperFoldTy(g, t)
	}
	v := t.InferTy()
	if n, ok := g.tys[v]; ok {
		return n
	}
	var n *ty.Ty
	switch v.Kind {
	case ty.TyVar:
		n = g.infcx.NextTyVar(g.span)
	case ty.IntVar:
		n = g.infcx.NextIntVar()
	case ty.FloatVar:
		n = g.infcx.NextFloatVar(g.span)
	default:
		base.Bugf("typeck: unexpected variable %v in an autoderef step", t)
	}
	if g.tys == nil {
		g.tys = make(map[ty.InferTy]*ty.Ty)
	}
	g.tys[v] = n
	return n
}

func (g *labelInstantiator) FoldConst(c *ty.Const) *ty.Const {
	if c.Flags()&ty.HasInfer == 0 {
		return c
	}
	if c.Kind() != ty.ConstInfer {
		return ty.SuperFoldConst(g, c)
	}
	v := c.InferConst()
	if v.Kind != ty.ConstVar {
		base.Bugf("typeck: unexpected const variable %v in an autoderef step", c)
	}
	if n, ok := g.consts[v.Index]; ok {
		return n
	}
	n := g.infcx.NextConstVar(g.span)
	if g.consts == nil {
		g.consts = make(map[uint32]*ty.Const)
	}
	g.consts[v.Index] = n
	return n
}

// assembleInherentCandidatesForIncoherentTy assembles the candidates of
// the incoherent impls (`#[rustc_coherence_is_core]`-style impls of
// primitives, slices, str, dyn) for selfTy.
func (pcx *probeContext) assembleInherentCandidatesForIncoherentTy(selfTy *ty.Ty, receiverSteps int) {
	simp, ok := ty.SimplifyTypeEnv(pcx.fcx.tcx, selfTy, ty.TreatParamsInstantiateWithInfer)
	if !ok {
		base.Bugf("typeck: unexpected incoherent type %v", selfTy)
	}
	// Only the impls of crates the body's crate sees (design §5.1.2).
	for _, impl := range pcx.fcx.tcx.IncoherentImplsIn(pcx.fcx.infcx.View(), simp) {
		pcx.assembleInherentImplProbe(impl, receiverSteps)
	}
}

// assembleInherentImplCandidatesForType assembles the candidates of the
// inherent impls of the nominal type def.
func (pcx *probeContext) assembleInherentImplCandidatesForType(def base.DefId, receiverSteps int) {
	for _, impl := range pcx.fcx.tcx.InherentImpls(def) {
		pcx.assembleInherentImplProbe(impl, receiverSteps)
	}
}

// assembleInherentImplProbe assembles the matching item of impl once.
func (pcx *probeContext) assembleInherentImplProbe(impl base.DefId, receiverSteps int) {
	if pcx.implDups == nil {
		pcx.implDups = make(map[base.DefId]struct{})
	}
	if _, ok := pcx.implDups[impl]; ok {
		return
	}
	pcx.implDups[impl] = struct{}{}
	for _, item := range pcx.implOrTraitItem(impl) {
		if !pcx.hasApplicableSelf(item) {
			continue
		}
		pcx.pushCandidate(candidate{item: item, kind: inherentImplCandidate, implDef: impl}, true)
	}
}

// assembleInherentCandidatesFromObject assembles the methods of the
// principal trait of the object type selfTy and its supertraits, with
// `Self` instantiated with the object type.
func (pcx *probeContext) assembleInherentCandidatesFromObject(selfTy *ty.Ty) {
	principal, ok := selfTy.Preds().Principal()
	if !ok {
		base.Bugf("typeck: non-object %v in assemble_inherent_candidates_from_object", selfTy)
	}
	tr := principal.WithSelfTy(selfTy)
	pcx.assembleCandidatesForBounds(pcx.fcx.tcx.Supertraits(tr), func(tr ty.TraitRef, item *ty.AssocItem) {
		pcx.pushCandidate(candidate{item: item, kind: objectCandidate, traitRef: tr}, true)
	})
}

// assembleInherentCandidatesFromParam assembles the methods of the
// where clauses whose self type may be the type parameter paramTy.
func (pcx *probeContext) assembleInherentCandidatesFromParam(paramTy *ty.Ty) {
	var bounds []ty.TraitRef
	for _, c := range pcx.fcx.paramEnv.CallerBounds.Slice() {
		tp, ok := c.AsTrait()
		if !ok {
			continue
		}
		if ty.RelateRigidRigid.TypesMayUnify(paramTy, tp.SelfTy()) {
			bounds = append(bounds, tp.TraitRef)
		}
	}
	pcx.assembleCandidatesForBounds(bounds, func(tr ty.TraitRef, item *ty.AssocItem) {
		pcx.pushCandidate(candidate{item: item, kind: whereClauseCandidate, traitRef: tr}, true)
	})
}

// assembleCandidatesForBounds calls mk for the matching item of each
// bound's trait.
func (pcx *probeContext) assembleCandidatesForBounds(bounds []ty.TraitRef, mk func(ty.TraitRef, *ty.AssocItem)) {
	for _, b := range bounds {
		for _, item := range pcx.implOrTraitItem(b.Def) {
			if pcx.hasApplicableSelf(item) {
				mk(b, item)
			}
		}
	}
}

// assembleExtensionCandidatesForTraitsInScope assembles the candidates of
// the traits in scope at the probed expression.
func (pcx *probeContext) assembleExtensionCandidatesForTraitsInScope() {
	type key struct {
		def       base.DefId
		ambiguous bool
	}
	seen := make(map[key]struct{})
	for _, tc := range pcx.fcx.tcx.InScopeTraits(pcx.scopeExprId) {
		k := key{tc.DefId, tc.LintAmbiguous}
		if _, ok := seen[k]; ok {
			continue
		}
		seen[k] = struct{}{}
		pcx.assembleExtensionCandidatesForTrait(tc.DefId, tc.LintAmbiguous)
	}
}

// assembleExtensionCandidatesForTrait assembles the matching item of
// trait with fresh trait arguments.
func (pcx *probeContext) assembleExtensionCandidatesForTrait(trait base.DefId, isAmbiguouslyImported bool) {
	tcx := pcx.fcx.tcx
	traitArgs := pcx.fcx.infcx.FreshArgsForItem(pcx.span, trait)
	tr := ty.TraitRef{Def: trait, Args: traitArgs}
	if tcx.TraitIsAlias(trait) {
		// Every trait the alias names (recursively) is relevant.
		for _, btr := range expandTraitAliasRefs(tcx, tr) {
			for _, item := range pcx.implOrTraitItem(btr.Def) {
				if !pcx.hasApplicableSelf(item) {
					continue
				}
				pcx.pushCandidate(candidate{item: item, kind: traitCandidate, traitRef: btr, isAmbiguouslyImported: isAmbiguouslyImported}, false)
			}
		}
		return
	}
	if tcx.TraitIsAuto(trait) {
		return
	}
	for _, item := range pcx.implOrTraitItem(trait) {
		if !pcx.hasApplicableSelf(item) {
			continue
		}
		pcx.pushCandidate(candidate{item: item, kind: traitCandidate, traitRef: tr, isAmbiguouslyImported: isAmbiguouslyImported}, false)
	}
}

// ---- the search ----

// pickStatus is the outcome of one search stage: nothing found (go on), a
// pick, or an ambiguity error.
type pickStatus uint8

const (
	pickNone pickStatus = iota
	pickFound
	pickAmbiguous
)

// pick runs the search (rustc pick without the diagnostic fallback).
func (pcx *probeContext) pick() (*pick, probeError) {
	p, st := pcx.pickCore()
	switch st {
	case pickFound:
		return p, probeOk
	case pickAmbiguous:
		return nil, probeAmbiguity
	}
	return nil, probeNoMatch
}

// pickCore searches with stable candidates first and, if that finds
// nothing at all, again including the candidates unstable for this crate.
func (pcx *probeContext) pickCore() (*pick, pickStatus) {
	if p, st := pcx.pickAllMethod(true); st != pickNone {
		return p, st
	}
	return pcx.pickAllMethod(false)
}

// pickAllMethod tries each Deref-reachable step that is not behind a raw
// pointer: by value, then `&`, then `&mut`, then `*mut`→`*const`, then a
// pin reborrow. The arbitrary-self-types shadowing checks only produce
// errors and are not ported.
func (pcx *probeContext) pickAllMethod(dropUnstable bool) (*pick, pickStatus) {
	for i := range pcx.steps {
		step := &pcx.steps[i]
		if !step.reachableViaDeref || step.selfTy.value.HasError() || step.fromUnsafeDeref {
			continue
		}
		// The instantiation stays for the later steps, whose responses
		// extend this one's (rustc instantiates in the probe of probe_op).
		selfTy := pcx.fcx.instantiateQueryResponse(pcx.span, pcx.origVars, step.selfTy)
		if p, st := pcx.pickByValueMethod(step, selfTy, dropUnstable); st != pickNone {
			return p, st
		}
		if p, st := pcx.pickAutorefdMethod(step, selfTy, ty.Immut, dropUnstable); st != pickNone {
			return p, st
		}
		if p, st := pcx.pickAutorefdMethod(step, selfTy, ty.Mut, dropUnstable); st != pickNone {
			return p, st
		}
		if p, st := pcx.pickConstPtrMethod(step, selfTy, dropUnstable); st != pickNone {
			return p, st
		}
		if p, st := pcx.pickReborrowPinMethod(step, selfTy, dropUnstable); st != pickNone {
			return p, st
		}
	}
	return nil, pickNone
}

// pickByValueMethod looks for a method whose `self` type is the step type
// itself; a reference receiver is reborrowed (`&*`/`&mut *`).
func (pcx *probeContext) pickByValueMethod(step *candidateStep, selfTy *ty.Ty, dropUnstable bool) (*pick, pickStatus) {
	if step.unsize {
		return nil, pickNone
	}
	p, st := pcx.pickMethod(selfTy, dropUnstable)
	if st != pickFound {
		return p, st
	}
	p.autoderefs = step.autoderefs
	switch t := step.selfTy.value; t.Kind() {
	case ty.Ref:
		p.autoderefs++
		unsize := p.adjustment.kind != adjustNone && p.adjustment.unsize
		p.adjustment = autorefOrPtrAdjustment{kind: adjustAutoref, mutbl: t.Mutbl(), unsize: unsize}
	case ty.Adt:
		if pcx.fcx.featureEnabled("pin_ergonomics") && pcx.fcx.tcx.IsLangItem(t.AdtDef().Did, middle.LangItemPin) {
			if inner := t.Args().TypeAt(0); inner.Kind() == ty.Ref {
				p.adjustment = autorefOrPtrAdjustment{kind: adjustReborrowPin, mutbl: inner.Mutbl()}
			}
		}
	}
	return p, st
}

// pickAutorefdMethod looks for a method whose `self` type is `&T` or
// `&mut T` for the step type T.
func (pcx *probeContext) pickAutorefdMethod(step *candidateStep, selfTy *ty.Ty, mutbl ty.Mutability, dropUnstable bool) (*pick, pickStatus) {
	p, st := pcx.pickMethod(ty.NewRef(selfTy, mutbl), dropUnstable)
	if st != pickFound {
		return p, st
	}
	p.autoderefs = step.autoderefs
	p.adjustment = autorefOrPtrAdjustment{kind: adjustAutoref, mutbl: mutbl, unsize: step.unsize}
	return p, st
}

// pickReborrowPinMethod looks for a `Pin<&T>` method on a `Pin<&mut T>`
// step (pin_ergonomics).
func (pcx *probeContext) pickReborrowPinMethod(step *candidateStep, selfTy *ty.Ty, dropUnstable bool) (*pick, pickStatus) {
	fcx := pcx.fcx
	if !fcx.featureEnabled("pin_ergonomics") {
		return nil, pickNone
	}
	if selfTy.Kind() != ty.Adt || !fcx.tcx.IsLangItem(selfTy.AdtDef().Did, middle.LangItemPin) {
		return nil, pickNone
	}
	inner := selfTy.Args().TypeAt(0)
	if inner.Kind() != ty.Ref || inner.Mutbl() != ty.Mut {
		return nil, pickNone
	}
	p, st := pcx.pickMethod(fcx.newPinnedRef(inner.Elem(), ty.Immut, pcx.span), dropUnstable)
	if st != pickFound {
		return p, st
	}
	p.autoderefs = step.autoderefs
	p.adjustment = autorefOrPtrAdjustment{kind: adjustReborrowPin, mutbl: ty.Immut}
	return p, st
}

// newPinnedRef returns `Pin<&T>` / `Pin<&mut T>` (rustc Ty::new_pinned_ref).
func (fcx *FnCtxt) newPinnedRef(inner *ty.Ty, mutbl ty.Mutability, span base.Span) *ty.Ty {
	pin := fcx.tcx.RequireLangItem(middle.LangItemPin, span)
	return ty.NewAdt(fcx.tcx.AdtDef(pin), ty.NewArgsFromTys(ty.NewRef(inner, mutbl)))
}

// pickConstPtrMethod looks for a `*const T` method on a `*mut T` step.
func (pcx *probeContext) pickConstPtrMethod(step *candidateStep, selfTy *ty.Ty, dropUnstable bool) (*pick, pickStatus) {
	if step.unsize || selfTy.Kind() != ty.RawPtr || selfTy.Mutbl() != ty.Mut {
		return nil, pickNone
	}
	p, st := pcx.pickMethod(ty.NewImmPtr(selfTy.Elem()), dropUnstable)
	if st != pickFound {
		return p, st
	}
	p.autoderefs = step.autoderefs
	p.adjustment = autorefOrPtrAdjustment{kind: adjustToConstPtr}
	return p, st
}

// pickMethod considers the inherent candidates, then the extension
// candidates, for the receiver type selfTy.
func (pcx *probeContext) pickMethod(selfTy *ty.Ty, dropUnstable bool) (*pick, pickStatus) {
	if p, st := pcx.considerCandidates(selfTy, pcx.inherentCandidates, dropUnstable); st != pickNone {
		return p, st
	}
	return pcx.considerCandidates(selfTy, pcx.extensionCandidates, dropUnstable)
}

// considerCandidates picks among the candidates applicable to selfTy:
// several candidates of one trait collapse to a trait pick; with
// dropUnstable, candidates unstable for this crate are discarded (before
// the supertrait-shadowing collapse); more than one left is ambiguous.
func (pcx *probeContext) considerCandidates(selfTy *ty.Ty, cands []candidate, dropUnstable bool) (*pick, pickStatus) {
	var applicable []*candidate
	for i := range cands {
		if pcx.considerProbe(selfTy, &cands[i]) {
			applicable = append(applicable, &cands[i])
		}
	}
	if len(applicable) > 1 {
		if p := pcx.collapseCandidatesToTraitPick(applicable); p != nil {
			return p, pickFound
		}
	}
	if dropUnstable {
		fcx := pcx.fcx
		kept := applicable[:0]
		for _, c := range applicable {
			if !fcx.tcx.IsUnstableFor(c.item.Def, pcx.span, fcx.bodyDefId.Krate) {
				kept = append(kept, c)
			}
		}
		applicable = kept
	}
	if len(applicable) > 1 {
		if pcx.fcx.featureEnabled("supertrait_item_shadowing") {
			if p := pcx.collapseCandidatesToSubtraitPick(applicable); p != nil {
				return p, pickFound
			}
		}
		return nil, pickAmbiguous
	}
	if len(applicable) == 1 {
		return applicable[0].toUnadjustedPick(), pickFound
	}
	return nil, pickNone
}

// toUnadjustedPick turns an applicable candidate into a pick with no
// receiver adjustment yet.
func (c *candidate) toUnadjustedPick() *pick {
	p := &pick{item: c.item}
	switch c.kind {
	case inherentImplCandidate:
		p.kind = inherentImplPick
	case objectCandidate:
		p.kind = objectPick
	case traitCandidate:
		p.kind = traitPick
		p.isAmbiguouslyImported = c.isAmbiguouslyImported
	case whereClauseCandidate:
		if c.traitRef.Args.Flags()&ty.HasInfer != 0 {
			base.Bugf("typeck: where-clause candidate %v has inference variables", c.traitRef)
		}
		p.kind = whereClausePick
		p.whereClauseTraitRef = c.traitRef
	}
	return p
}

// traitContainer returns the trait of a trait item (rustc
// AssocItem::trait_container).
func traitContainer(tcx *middle.Ctxt, item *ty.AssocItem) (base.DefId, bool) {
	if item.Container != ty.ContainerTrait {
		return base.NoDef, false
	}
	return tcx.Parent(item.Def), true
}

// considerProbe reports whether candidate c applies to the receiver type
// selfTy, in a probe (rustc consider_probe; the leak check is a no-op
// without regions).
func (pcx *probeContext) considerProbe(selfTy *ty.Ty, c *candidate) bool {
	fcx := pcx.fcx
	tcx := fcx.tcx
	infcx := fcx.infcx
	env := fcx.paramEnv
	ocx := fcx.takeProbeOcx()
	defer fcx.putProbeOcx(ocx)
	return infer.ProbeValue(infcx, func(infer.Snapshot) bool {
		cause := fcx.misc(pcx.span)
		ocx.Reset()
		switch c.kind {
		case inherentImplCandidate:
			implArgs := infcx.FreshArgsForItem(pcx.span, c.implDef)
			implTy := tcx.TypeOfInstantiated(c.implDef, implArgs)
			xformSelfTy, xformRetTy := pcx.xformSelfTy(c.item, implTy, implArgs)
			xformSelfTy = traits.OcxNormalize(ocx, cause, env, xformSelfTy)
			if !pcx.relate(ocx, cause, selfTy, xformSelfTy) {
				return false
			}
			// rustc normalizes the return type of inherent candidates
			// (only), which may add obligations.
			if xformRetTy != nil {
				traits.OcxNormalize(ocx, cause, env, xformRetTy)
			}
			implDef := tcx.Parent(c.item.Def)
			for i, sp := range tcx.PredicatesOf(implDef).Instantiate(tcx, implArgs) {
				p := traits.OcxNormalize(ocx, cause, env, sp.Pred)
				code := &infer.ObligationCauseCode{Kind: infer.CauseWhereClauseInExpr, Def: implDef, Span: sp.Span, Index: i}
				ocx.RegisterObligation(infer.NewObligation(infer.NewCause(pcx.span, fcx.bodyDefId, code), env, p))
			}
		case traitCandidate:
			edition := fcx.spanEdition(pcx.methodName.Span)
			if selfTy.IsArray() && edition < base.Edition2021 && tcx.TraitDef(c.traitRef.Def).SkipArrayDuringMethodDispatch {
				return false
			}
			if selfTy.IsBox() && selfTy.BoxedTy().IsSlice() && edition < base.Edition2024 && tcx.TraitDef(c.traitRef.Def).SkipBoxedSliceDuringMethodDispatch {
				return false
			}
			tr := traits.OcxNormalize(ocx, cause, env, c.traitRef)
			xformSelfTy, _ := pcx.xformSelfTy(c.item, tr.SelfTy(), tr.Args)
			xformSelfTy = traits.OcxNormalize(ocx, cause, env, xformSelfTy)
			// Opaque types match anything their bounds allow: keep them
			// from matching the `&_` autoref candidates of `&self` trait
			// methods.
			if selfTy.Kind() == ty.Alias && selfTy.AliasKind() == ty.Opaque && infcx.CanDefineOpaqueTy(selfTy.DefId()) && !xformSelfTy.IsTyVar() {
				return false
			}
			if !pcx.relate(ocx, cause, selfTy, xformSelfTy) {
				return false
			}
			o := infer.NewObligation(cause, env, tr.ToPredicate())
			if !traits.PredicateMayHold(infcx, o) {
				return false
			}
			ocx.RegisterObligation(o)
		case objectCandidate, whereClauseCandidate:
			tr := c.traitRef
			xformSelfTy, _ := pcx.xformSelfTy(c.item, tr.SelfTy(), tr.Args)
			if c.kind == whereClauseCandidate {
				// Where-clause candidates are preferred like inherent ones,
				// so their self type must be a type parameter.
				if t := traits.OcxNormalize(ocx, cause, env, tr.SelfTy()); t.Kind() != ty.Param {
					return false
				}
			}
			xformSelfTy = traits.OcxNormalize(ocx, cause, env, xformSelfTy)
			if !pcx.relate(ocx, cause, selfTy, xformSelfTy) {
				return false
			}
		}
		return len(ocx.TryEvaluateObligations()) == 0
	})
}

// relate relates the step type with the candidate's transformed self type
// with the probe's variance, registering the resulting obligations.
func (pcx *probeContext) relate(ocx *traits.ObligationCtxt, cause infer.ObligationCause, expected, actual *ty.Ty) bool {
	fcx := pcx.fcx
	obls, err := fcx.infcx.At(cause, fcx.paramEnv).Relate(infer.DefineOpaqueTypes(true), expected, pcx.variance(), actual)
	if err != nil {
		return false
	}
	ocx.RegisterObligations(obls)
	return true
}

// collapseCandidatesToTraitPick collapses applicable candidates that are
// all items of one trait into a single trait pick, leaving the impl to be
// chosen by the pending obligation.
func (pcx *probeContext) collapseCandidatesToTraitPick(probes []*candidate) *pick {
	tcx := pcx.fcx.tcx
	container, ok := traitContainer(tcx, probes[0].item)
	if !ok {
		return nil
	}
	for _, p := range probes[1:] {
		pc, ok := traitContainer(tcx, p.item)
		if !ok || pc != container {
			return nil
		}
	}
	chosen, ambiguous := probes[0], false
	for _, p := range probes {
		if p.kind == traitCandidate && p.isAmbiguouslyImported {
			chosen, ambiguous = p, true
			break
		}
	}
	return &pick{item: chosen.item, kind: traitPick, isAmbiguouslyImported: ambiguous}
}

// collapseCandidatesToSubtraitPick picks the candidate whose trait is a
// subtrait of every other candidate's trait (supertrait_item_shadowing,
// RFC 3624).
func (pcx *probeContext) collapseCandidatesToSubtraitPick(probes []*candidate) *pick {
	tcx := pcx.fcx.tcx
	supertraitSet := func(trait base.DefId) map[base.DefId]struct{} {
		s := make(map[base.DefId]struct{})
		for _, d := range tcx.SupertraitDefIds(trait) {
			s[d] = struct{}{}
		}
		return s
	}
	child := probes[0]
	childTrait, ok := traitContainer(tcx, child.item)
	if !ok {
		return nil
	}
	supertraits := supertraitSet(childTrait)
	remaining := probes[1:]
	for len(remaining) > 0 {
		progress := false
		var next []*candidate
		for _, r := range remaining {
			rt, ok := traitContainer(tcx, r.item)
			if !ok {
				return nil
			}
			if _, ok := supertraits[rt]; ok {
				progress = true
				continue
			}
			rs := supertraitSet(rt)
			if _, ok := rs[childTrait]; ok {
				child, childTrait, supertraits = r, rt, rs
				progress = true
				continue
			}
			next = append(next, r)
		}
		if !progress {
			return nil
		}
		remaining = next
	}
	ambiguous := child.kind == traitCandidate && child.isAmbiguouslyImported
	return &pick{item: child.item, kind: traitPick, isAmbiguouslyImported: ambiguous}
}

// ---- miscellany ----

// hasApplicableSelf reports whether item is a candidate in this mode:
// methods for method calls, fns and consts for paths.
func (pcx *probeContext) hasApplicableSelf(item *ty.AssocItem) bool {
	if pcx.mode == probeModeMethodCall {
		return item.IsMethod()
	}
	return item.Kind == ty.AssocFn || item.Kind == ty.AssocConst
}

// xformSelfTy returns the type a candidate's receiver must match and, for
// fns in method-call mode, the method's return type (nil otherwise).
func (pcx *probeContext) xformSelfTy(item *ty.AssocItem, implTy *ty.Ty, args ty.GenericArgs) (*ty.Ty, *ty.Ty) {
	if item.IsFn() && pcx.mode == probeModeMethodCall {
		sig := pcx.xformMethodSig(item.Def, args)
		self := sig.Inputs()[0]
		if pcx.selfTyOverride != nil {
			self = pcx.selfTyOverride
		}
		return self, sig.Output()
	}
	return implTy, nil
}

// xformMethodSig instantiates the signature of method with the receiver
// args and fresh variables for the method's own parameters.
func (pcx *probeContext) xformMethodSig(method base.DefId, args ty.GenericArgs) *ty.FnSig {
	tcx := pcx.fcx.tcx
	g := tcx.GenericsOf(method)
	if args.Len() != g.ParentCount {
		base.Bugf("typeck: xform_method_sig of %v with %d args for %d parent params", method, args.Len(), g.ParentCount)
	}
	if !g.IsOwnEmpty() {
		args = args.ExtendTo(tcx, method, func(p *ty.GenericParamDef, _ []ty.GenericArg) ty.GenericArg {
			return pcx.fcx.infcx.VarForDef(pcx.span, p)
		})
	}
	return tcx.FnSigInstantiated(method, args)
}

// isRelevantKindForMode reports whether items of kind k are looked up in
// this mode.
func (pcx *probeContext) isRelevantKindForMode(k ty.AssocKind) bool {
	if pcx.mode == probeModeMethodCall {
		return k == ty.AssocFn
	}
	return k == ty.AssocFn || k == ty.AssocConst
}

// implOrTraitItem returns the item of impl or trait def with the probed
// name, if relevant for the mode (rustc impl_or_trait_item).
func (pcx *probeContext) implOrTraitItem(def base.DefId) []*ty.AssocItem {
	it := pcx.fcx.associatedValue(def, pcx.methodName)
	if it == nil || !pcx.isRelevantKindForMode(it.Kind) {
		return nil
	}
	return []*ty.AssocItem{it}
}

// expandTraitAliasRefs returns the trait refs a trait alias ref stands for,
// expanding nested aliases breadth-first (the trait part of rustc
// expand_trait_aliases).
func expandTraitAliasRefs(tcx *middle.Ctxt, alias ty.TraitRef) []ty.TraitRef {
	var out []ty.TraitRef
	queue := []ty.TraitRef{alias}
	for len(queue) > 0 {
		tr := queue[0]
		queue = queue[1:]
		if !tcx.TraitIsAlias(tr.Def) {
			out = append(out, tr)
			continue
		}
		for _, sp := range tcx.ExplicitSuperPredicatesOf(tr.Def) {
			if sp.Pred.Kind() == ty.PredTrait {
				queue = append(queue, ty.Instantiate(sp.Pred, tr.Args).Trait().TraitRef)
			}
		}
	}
	return out
}
