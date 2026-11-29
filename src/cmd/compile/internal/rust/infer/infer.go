package infer

import (
	"sync"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/ty"
)

// TyVid is the index of a general type variable (rustc TyVid).
type TyVid uint32

// IntVid is the index of an integer-literal variable (rustc IntVid).
type IntVid uint32

// FloatVid is the index of a float-literal variable (rustc FloatVid).
type FloatVid uint32

// ConstVid is the index of a const variable (rustc ConstVid).
type ConstVid uint32

// TypeVariableOrigin says where a type variable was created and, if it
// stands for a generic parameter, which one (rustc TypeVariableOrigin).
type TypeVariableOrigin struct {
	Span base.Span
	// ParamDefId is the parameter the variable was created for, or
	// base.NoDef.
	ParamDefId base.DefId
}

// ConstVariableOrigin is the origin of a const variable (rustc
// ConstVariableOrigin).
type ConstVariableOrigin struct {
	Span       base.Span
	ParamDefId base.DefId
}

// tyVarValue is the value of a type variable's root: its type once known.
type tyVarValue struct{ known *ty.Ty }

func (a tyVarValue) merge(b tyVarValue) tyVarValue {
	switch {
	case a.known != nil && b.known != nil:
		base.Bugf("infer: equating two type variables, both of which have known types")
	case a.known != nil:
		return a
	}
	return b
}

// IntVarValue is the value of an integer variable (rustc IntVarValue).
type IntVarValue struct {
	// Kind is IntUnknown, IntSigned or IntUnsigned.
	Kind IntVarKind
	Int  ty.IntTy
	Uint ty.UintTy
}

// IntVarKind distinguishes the states of an integer variable.
type IntVarKind uint8

const (
	IntUnknown IntVarKind = iota
	IntSigned
	IntUnsigned
)

func (a IntVarValue) merge(b IntVarValue) IntVarValue {
	switch {
	case a.Kind == IntUnknown:
		return b
	case b.Kind == IntUnknown:
		return a
	}
	if a != b {
		base.Bugf("infer: differing ints should have been resolved earlier")
	}
	return a
}

// FloatVarValue is the value of a float variable (rustc FloatVarValue).
type FloatVarValue struct {
	Known bool
	Float ty.FloatTy
}

func (a FloatVarValue) merge(b FloatVarValue) FloatVarValue {
	switch {
	case !a.Known:
		return b
	case !b.Known:
		return a
	}
	if a != b {
		base.Bugf("infer: differing floats should have been resolved earlier")
	}
	return a
}

// constVarValue is the value of a const variable's root.
type constVarValue struct {
	known  *ty.Const
	origin ConstVariableOrigin
}

func (a constVarValue) merge(b constVarValue) constVarValue {
	switch {
	case a.known != nil && b.known != nil:
		base.Bugf("infer: equating two const variables, both of which have known values")
	case a.known != nil:
		return a
	case b.known != nil:
		return b
	}
	return a
}

// Builder configures an inference context before creation (rustc
// InferCtxtBuilder). It is a small value; the usual chain
// NewBuilder(tcx).WithDefiningOpaqueTypes(defs).Build(mode) does not
// allocate it.
type Builder struct {
	tcx             *middle.Ctxt
	definingOpaques []base.DefId
	definingSet     bool
}

// NewBuilder returns a builder for inference contexts of tcx (rustc
// tcx.infer_ctxt()).
func NewBuilder(tcx *middle.Ctxt) *Builder { return &Builder{tcx: tcx} }

// WithDefiningOpaqueTypes sets the opaque types the body being checked may
// define (the defining_opaque_types_and_generators list of rustc's
// TypingMode::Typeck). Required for the Typeck typing mode of a body (an
// anchor); the non-body analysis mode (Typeck without anchor) defines
// nothing. The slice is retained and must not be modified (query results
// such as tcx.OpaqueTypesDefinedBy are immutable).
func (b *Builder) WithDefiningOpaqueTypes(defs []base.DefId) *Builder {
	b.definingOpaques = defs
	b.definingSet = true
	return b
}

// infcxPool recycles released inference contexts together with the
// capacity of their tables, logs and caches (design perf §4 R4): building a
// context costs a pool get and a field reset, and the tables of a context
// built per body, per probe or per evaluation reuse the memory of earlier
// ones on the same P.
var infcxPool = sync.Pool{New: func() any { return new(InferCtxt) }}

// Build creates an inference context for the typing mode. The mode carries
// the crate view (design §5.1.2) the context analyses in; see
// [InferCtxt.View]. Building allocates nothing when a released context is
// available; tables are filled on first use. Call [InferCtxt.Release] when
// the context and everything borrowed from it are no longer used.
func (b *Builder) Build(mode ty.TypingMode) *InferCtxt {
	if mode.Kind == ty.TypingTypeck && mode.Anchor.IsValid() && !b.definingSet {
		base.Bugf("infer: Typeck typing mode for %v without its defining opaque types", mode.Anchor)
	}
	infcx := infcxPool.Get().(*InferCtxt)
	infcx.released = false
	infcx.tcx = b.tcx
	infcx.typingMode = mode
	if mode.Kind == ty.TypingTypeck {
		infcx.definingOpaques = b.definingOpaques
	}
	infcx.tyEq.minRoot = true
	infcx.consts.minRoot = true
	return infcx
}

// BuildWithTypingEnv creates an inference context for env's typing mode
// and crate view and returns env's param env (rustc
// build_with_typing_env).
func (b *Builder) BuildWithTypingEnv(env ty.TypingEnv) (*InferCtxt, ty.ParamEnv) {
	return b.Build(env.Mode), env.ParamEnv
}

// InferCtxt is an inference context (rustc InferCtxt). It is used by one
// goroutine at a time.
type InferCtxt struct {
	tcx             *middle.Ctxt
	typingMode      ty.TypingMode
	definingOpaques []base.DefId

	openSnapshots int
	// dead is set when the context was released in poison mode.
	dead *poisonInfo
	// released is set between Release and the next Build, to catch double
	// releases (which would hand one context to two owners).
	released bool

	tyEq      unifyTable[tyVarValue]
	tySub     unifyTable[unitValue]
	tyOrigins []TypeVariableOrigin
	ints      unifyTable[IntVarValue]
	floats    unifyTable[FloatVarValue]
	floatSpan []base.Span
	consts    unifyTable[constVarValue]

	projCache projectionCacheStorage
	opaques   opaqueTypeStorage

	// relFree and genFree are reusable relation and generalizer objects,
	// so that relating does not allocate them per call; freshener and
	// resolver are the scratch folders of [FreshenNew],
	// [ResolveVarsIfPossible] and [FullyResolve].
	relFree   []*TypeRelating
	genFree   *generalizer
	freshener TypeFreshener
	freshBusy bool
	resolver  OpportunisticVarResolver
	resBusy   bool
	full      fullResolver
	freshSlab freshenerSlab
	fudgeVars snapshotVarData
	fudger    inferenceFudger
	fudgeBusy bool

	// SelectionCache caches trait selection results that depend on this
	// context's variables, keyed by freshened predicates (rustc
	// InferCtxt::selection_cache). The value type is owned by package
	// traits. It is not rolled back by snapshots.
	SelectionCache Cache[SelectionCacheKey, any]
	// EvaluationCache caches trait evaluation results that depend on this
	// context's variables (rustc InferCtxt::evaluation_cache).
	EvaluationCache Cache[SelectionCacheKey, middle.EvaluationResult]
}

// maxPooledVars bounds the table capacity a released context keeps, so a
// rare huge body does not pin its memory in the pool. maxPooledMap bounds
// the entries of a map that is kept (cleared) rather than dropped: clearing
// costs time proportional to the map's capacity, which stays small that way.
const (
	maxPooledVars            = 1 << 14
	maxPooledMap             = 256
	maxPooledFreshenerChunks = 8
)

// Release returns the context to the pool of [Builder.Build]. The context,
// its snapshots, [At] values, relations, fresheners and caches obtained from
// it must not be used afterwards; types, consts and obligations it produced
// stay valid. Releasing is optional (an unreleased context is garbage
// collected) but makes later builds allocation-free. Open snapshots (left
// by a panic unwinding through a probe, for instance in a deferred
// Release) are discarded with everything else.
func (infcx *InferCtxt) Release() {
	if infcx.dead != nil {
		infcx.dead.check()
	}
	if infcx.released {
		base.Bugf("infer: inference context released twice")
	}
	if poisonMode {
		infcx.released = true
		infcx.poison()
		return
	}
	infcx.released = true
	infcx.openSnapshots = 0
	infcx.setLogging(false)
	keep := func(n int) bool { return n <= maxPooledVars }
	resetTable(&infcx.tyEq, keep)
	resetTable(&infcx.tySub, keep)
	resetTable(&infcx.ints, keep)
	resetTable(&infcx.floats, keep)
	resetTable(&infcx.consts, keep)
	infcx.tyOrigins = resetSlice(infcx.tyOrigins, keep)
	infcx.floatSpan = resetSlice(infcx.floatSpan, keep)
	keepMap := func(n int) bool { return n <= maxPooledMap }
	infcx.projCache.reset(keepMap)
	infcx.opaques.reset(keepMap)
	infcx.SelectionCache.reset(keepMap)
	infcx.EvaluationCache.reset(keepMap)
	for _, r := range infcx.relFree {
		r.infcx = nil
	}
	if infcx.genFree != nil {
		infcx.genFree.infcx = nil
	}
	infcx.freshener.infcx = nil
	infcx.freshener.Reset()
	infcx.freshSlab.reset(maxPooledFreshenerChunks)
	infcx.resolver.infcx = nil
	infcx.resolver.cache = nil
	infcx.resolver.cacheCount = 0
	infcx.full = fullResolver{}
	infcx.fudger = inferenceFudger{}
	infcx.fudgeBusy = false
	infcx.tcx = nil
	infcx.typingMode = ty.TypingMode{}
	infcx.definingOpaques = nil
	infcx.freshBusy, infcx.resBusy = false, false
	infcxPool.Put(infcx)
}

// resetTable empties t, keeping its storage unless it is shared with a fork
// or too large.
func resetTable[V unifyValue[V]](t *unifyTable[V], keep func(int) bool) {
	if t.shared || !keep(cap(t.values)) {
		t.values = nil
	} else {
		clear(t.values)
		t.values = t.values[:0]
	}
	if !keep(cap(t.log)) {
		t.log = nil
	} else {
		t.log = t.log[:0]
	}
	t.shared = false
}

func resetSlice[T any](s []T, keep func(int) bool) []T {
	if !keep(cap(s)) {
		return nil
	}
	clear(s)
	return s[:0]
}

// Epoch returns a counter that increases whenever the value of an
// inference variable may have changed: two variables of any kind were
// unified, a variable was instantiated, or the opaque type storage changed.
// Creating variables, path compression, sub-unification (subtyping between
// unresolved type variables, which no resolution observes) and projection
// cache updates do not count. Rollbacks never decrease it, so an unchanged
// epoch means the inference state is the same as when it was read; a
// changed epoch may be spurious. Fulfillment uses it to skip selecting
// obligations again when nothing could have changed.
func (infcx *InferCtxt) Epoch() uint64 {
	return infcx.tyEq.changes + infcx.ints.changes + infcx.floats.changes + infcx.consts.changes + infcx.opaques.changes
}

// setLogging switches undo logging of every unification table on or off
// (on while a snapshot is open).
func (infcx *InferCtxt) setLogging(on bool) {
	infcx.tyEq.logging = on
	infcx.tySub.logging = on
	infcx.ints.logging = on
	infcx.floats.logging = on
	infcx.consts.logging = on
}

// Tcx returns the query context the inference context was built for.
func (infcx *InferCtxt) Tcx() *middle.Ctxt {
	if infcx.dead != nil {
		infcx.dead.check()
	}
	return infcx.tcx
}

// TypingMode returns the typing mode (rustc typing_mode_raw).
func (infcx *InferCtxt) TypingMode() ty.TypingMode {
	if infcx.dead != nil {
		infcx.dead.check()
	}
	return infcx.typingMode
}

// DefiningOpaqueTypes returns the opaque types this context may define in
// the Typeck typing mode.
func (infcx *InferCtxt) DefiningOpaqueTypes() []base.DefId { return infcx.definingOpaques }

// Intercrate reports whether the context checks impl overlap (rustc's
// TypingMode::Coherence, formerly the intercrate flag).
func (infcx *InferCtxt) Intercrate() bool { return infcx.typingMode.Kind == ty.TypingCoherence }

// View returns the crate view the context analyses in (design §5.1.2): the
// view of its typing mode. Trait selection, projection and method probing
// done through this context see only the impls of crates in the view.
func (infcx *InferCtxt) View() ty.CrateView { return infcx.typingMode.View }

// TypingEnv returns a typing env usable outside this context for env
// (rustc InferCtxt::typing_env): body analysis modes (Typeck and
// PostTypeck) are replaced by the non-body analysis mode, since defining
// opaque types cannot be described without the context. The crate view is
// kept, so global caches keyed by the result stay per view.
func (infcx *InferCtxt) TypingEnv(env ty.ParamEnv) ty.TypingEnv {
	m := infcx.typingMode
	switch m.Kind {
	case ty.TypingTypeck, ty.TypingPostTypeck:
		m = ty.TypingMode{Kind: ty.TypingTypeck, Anchor: base.NoDef, View: m.View}
	}
	return ty.TypingEnv{Mode: m, ParamEnv: env}
}

// Fork returns an independent copy of the context with the same variables
// in the same state (rustc InferCtxt::fork). It must not be called inside a
// snapshot.
func (infcx *InferCtxt) Fork() *InferCtxt { return infcx.ForkWithTypingMode(infcx.typingMode) }

// ForkWithTypingMode is [InferCtxt.Fork] with a different typing mode;
// caches are cleared because they depend on the mode unless the mode is
// unchanged (rustc fork_with_typing_mode). An analysis mode (Typeck,
// PostTypeck) given without a crate view inherits the receiver's view;
// Coherence, PostAnalysis and Codegen modes keep the view they are given
// (normally the whole program, design §5.1.2).
//
// Forking is O(1): both contexts share their tables, opaque storage and
// caches copy-on-write; whichever side writes a shared structure first
// copies it.
func (infcx *InferCtxt) ForkWithTypingMode(mode ty.TypingMode) *InferCtxt {
	if infcx.dead != nil {
		infcx.dead.check()
	}
	if infcx.openSnapshots > 0 {
		base.Bugf("infer: fork inside a snapshot")
	}
	switch mode.Kind {
	case ty.TypingTypeck, ty.TypingPostTypeck:
		if mode.View.IsWholeProgram() {
			mode.View = infcx.typingMode.View
		}
	}
	n := NewBuilder(infcx.tcx).WithDefiningOpaqueTypes(infcx.definingOpaques).Build(mode)
	n.definingOpaques = infcx.definingOpaques
	shareTable(&n.tyEq, &infcx.tyEq)
	shareTable(&n.tySub, &infcx.tySub)
	shareTable(&n.ints, &infcx.ints)
	shareTable(&n.floats, &infcx.floats)
	shareTable(&n.consts, &infcx.consts)
	// Append-only slices: the clipped capacity makes the fork's first
	// append copy, and the receiver's appends land beyond the fork's length.
	n.tyOrigins = infcx.tyOrigins[:len(infcx.tyOrigins):len(infcx.tyOrigins)]
	n.floatSpan = infcx.floatSpan[:len(infcx.floatSpan):len(infcx.floatSpan)]
	n.opaques.shareFrom(&infcx.opaques)
	if mode == infcx.typingMode {
		n.projCache.shareFrom(&infcx.projCache)
		n.SelectionCache.shareFrom(&infcx.SelectionCache)
		n.EvaluationCache.shareFrom(&infcx.EvaluationCache)
	}
	return n
}

// shareTable makes dst a copy-on-write view of src's values.
func shareTable[V unifyValue[V]](dst, src *unifyTable[V]) {
	dst.values = src.values[:len(src.values):len(src.values)]
	dst.log = nil
	dst.shared, src.shared = true, true
}

// NextTyVid creates a type variable and returns its index.
func (infcx *InferCtxt) NextTyVid(span base.Span) TyVid {
	return infcx.NextTyVidWithOrigin(TypeVariableOrigin{Span: span, ParamDefId: base.NoDef})
}

// NextTyVidWithOrigin creates a type variable with origin.
func (infcx *InferCtxt) NextTyVidWithOrigin(origin TypeVariableOrigin) TyVid {
	v := infcx.tyEq.newKey(tyVarValue{})
	if s := infcx.tySub.newKey(unitValue{}); s != v {
		base.Bugf("infer: type variable tables out of sync")
	}
	infcx.tyOrigins = append(infcx.tyOrigins, origin)
	return TyVid(v)
}

// NextTyVar creates a type variable and returns it as a type.
func (infcx *InferCtxt) NextTyVar(span base.Span) *ty.Ty {
	return tyVarTy(uint32(infcx.NextTyVid(span)))
}

// NextTyVarWithOrigin creates a type variable with origin.
func (infcx *InferCtxt) NextTyVarWithOrigin(origin TypeVariableOrigin) *ty.Ty {
	return tyVarTy(uint32(infcx.NextTyVidWithOrigin(origin)))
}

// NextIntVar creates an integer variable `{integer}`.
func (infcx *InferCtxt) NextIntVar() *ty.Ty {
	return intVarTy(infcx.ints.newKey(IntVarValue{}))
}

// NextFloatVar creates a float variable `{float}`.
func (infcx *InferCtxt) NextFloatVar(span base.Span) *ty.Ty {
	v := infcx.floats.newKey(FloatVarValue{})
	infcx.floatSpan = append(infcx.floatSpan, span)
	return floatVarTy(v)
}

// NextConstVar creates a const variable.
func (infcx *InferCtxt) NextConstVar(span base.Span) *ty.Const {
	return infcx.NextConstVarWithOrigin(ConstVariableOrigin{Span: span, ParamDefId: base.NoDef})
}

// NextConstVarWithOrigin creates a const variable with origin.
func (infcx *InferCtxt) NextConstVarWithOrigin(origin ConstVariableOrigin) *ty.Const {
	v := infcx.consts.newKey(constVarValue{origin: origin})
	return constVarConst(v)
}

// NextTermVarOfAliasKind creates a type or const variable matching the
// kind of alias (rustc next_term_var_of_alias_kind).
func (infcx *InferCtxt) NextTermVarOfAliasKind(alias ty.AliasTerm, span base.Span) ty.Term {
	if alias.Kind.IsType() {
		return ty.TypeTerm(infcx.NextTyVar(span))
	}
	return ty.ConstTerm(infcx.NextConstVar(span))
}

// VarForDef creates a variable for the generic parameter param (rustc
// var_for_def).
func (infcx *InferCtxt) VarForDef(span base.Span, param *ty.GenericParamDef) ty.GenericArg {
	if param.Kind == ty.ConstParamKind {
		return ty.ConstArg(infcx.NextConstVarWithOrigin(ConstVariableOrigin{Span: span, ParamDefId: param.Def}))
	}
	return ty.TypeArg(infcx.NextTyVarWithOrigin(TypeVariableOrigin{Span: span, ParamDefId: param.Def}))
}

// FreshArgsForItem returns arguments for def (and its parents) mapping
// every parameter to a fresh variable (rustc fresh_args_for_item).
func (infcx *InferCtxt) FreshArgsForItem(span base.Span, def base.DefId) ty.GenericArgs {
	return ty.ArgsForItem(infcx.tcx, def, func(p *ty.GenericParamDef, _ []ty.GenericArg) ty.GenericArg {
		return infcx.VarForDef(span, p)
	})
}

// NumTyVars returns the number of type variables created so far.
func (infcx *InferCtxt) NumTyVars() int { return infcx.tyEq.len() }

// NumIntVars returns the number of integer variables created so far.
func (infcx *InferCtxt) NumIntVars() int { return infcx.ints.len() }

// NumFloatVars returns the number of float variables created so far.
func (infcx *InferCtxt) NumFloatVars() int { return infcx.floats.len() }

// NumConstVars returns the number of const variables created so far.
func (infcx *InferCtxt) NumConstVars() int { return infcx.consts.len() }

// TypeVarOrigin returns the origin of v (not of its root).
func (infcx *InferCtxt) TypeVarOrigin(v TyVid) TypeVariableOrigin { return infcx.tyOrigins[v] }

// FloatVarSpan returns the span a float variable was created at.
func (infcx *InferCtxt) FloatVarSpan(v FloatVid) base.Span { return infcx.floatSpan[v] }

// ConstVarOrigin returns the origin of an unresolved const variable; false
// if it is known (rustc const_var_origin).
func (infcx *InferCtxt) ConstVarOrigin(v ConstVid) (ConstVariableOrigin, bool) {
	_, val := infcx.consts.probe(uint32(v))
	if val.known != nil {
		return ConstVariableOrigin{}, false
	}
	return val.origin, true
}

// UnresolvedRootVariables returns the root variables of each kind that are
// not instantiated (rustc unresolved_root_variables).
func (infcx *InferCtxt) UnresolvedRootVariables() ([]TyVid, []IntVid, []FloatVid) {
	var tys []TyVid
	for i := range infcx.tyEq.len() {
		r, v := infcx.tyEq.probe(uint32(i))
		if r == uint32(i) && v.known == nil {
			tys = append(tys, TyVid(i))
		}
	}
	var ints []IntVid
	for i := range infcx.ints.len() {
		r, v := infcx.ints.probe(uint32(i))
		if r == uint32(i) && v.Kind == IntUnknown {
			ints = append(ints, IntVid(i))
		}
	}
	var floats []FloatVid
	for i := range infcx.floats.len() {
		r, v := infcx.floats.probe(uint32(i))
		if r == uint32(i) && !v.Known {
			floats = append(floats, FloatVid(i))
		}
	}
	return tys, ints, floats
}

// UnresolvedVariables returns every type, integer and float variable whose
// value is still unknown, as types (each class represented by its root,
// rustc's unresolved_variables helper used by fallback).
func (infcx *InferCtxt) UnresolvedVariables() []*ty.Ty {
	tys, ints, floats := infcx.UnresolvedRootVariables()
	out := make([]*ty.Ty, 0, len(tys)+len(ints)+len(floats))
	for _, v := range tys {
		out = append(out, tyVarTy(uint32(v)))
	}
	for _, v := range ints {
		out = append(out, intVarTy(uint32(v)))
	}
	for _, v := range floats {
		out = append(out, floatVarTy(uint32(v)))
	}
	return out
}

// intValueTy converts a known integer variable value to its type.
func intValueTy(v IntVarValue) *ty.Ty {
	if v.Kind == IntSigned {
		return ty.NewInt(v.Int)
	}
	return ty.NewUint(v.Uint)
}

// ShallowResolve resolves t if it is an inference variable: a known
// variable becomes its value (resolved again), an unknown one becomes the
// root of its class; anything else is returned unchanged (rustc
// shallow_resolve). It does not allocate for non-variables.
func (infcx *InferCtxt) ShallowResolve(t *ty.Ty) *ty.Ty {
	if t.Kind() != ty.Infer {
		return t
	}
	v := t.InferTy()
	switch v.Kind {
	case ty.TyVar:
		root, val := infcx.tyEq.probe(v.Index)
		if val.known != nil {
			return infcx.ShallowResolve(val.known)
		}
		if root == v.Index {
			return t
		}
		return tyVarTy(uint32(root))
	case ty.IntVar:
		root, val := infcx.ints.probe(v.Index)
		if val.Kind != IntUnknown {
			return intValueTy(val)
		}
		if root == v.Index {
			return t
		}
		return intVarTy(root)
	case ty.FloatVar:
		root, val := infcx.floats.probe(v.Index)
		if val.Known {
			return ty.NewFloat(val.Float)
		}
		if root == v.Index {
			return t
		}
		return floatVarTy(root)
	}
	return t
}

// ShallowResolveConst is [InferCtxt.ShallowResolve] for consts.
func (infcx *InferCtxt) ShallowResolveConst(c *ty.Const) *ty.Const {
	if c.Kind() != ty.ConstInfer {
		return c
	}
	v := c.InferConst()
	if v.Kind != ty.ConstVar {
		return c
	}
	root, val := infcx.consts.probe(v.Index)
	if val.known != nil {
		return val.known
	}
	if root == v.Index {
		return c
	}
	return constVarConst(root)
}

// ShallowResolveTerm is [InferCtxt.ShallowResolve] for terms.
func (infcx *InferCtxt) ShallowResolveTerm(t ty.Term) ty.Term {
	if c := t.Const(); c != nil {
		return ty.ConstTerm(infcx.ShallowResolveConst(c))
	}
	return ty.TypeTerm(infcx.ShallowResolve(t.Ty()))
}

// ShallowResolveArg is [InferCtxt.ShallowResolve] for generic arguments.
func (infcx *InferCtxt) ShallowResolveArg(a ty.GenericArg) ty.GenericArg {
	if c := a.Const(); c != nil {
		return ty.ConstArg(infcx.ShallowResolveConst(c))
	}
	return ty.TypeArg(infcx.ShallowResolve(a.Ty()))
}

// TryResolveTyVar returns the value of v if it is known (rustc
// try_resolve_ty_var).
func (infcx *InferCtxt) TryResolveTyVar(v TyVid) (*ty.Ty, bool) {
	_, val := infcx.tyEq.probe(uint32(v))
	return val.known, val.known != nil
}

// ProbeTyVar is [InferCtxt.TryResolveTyVar] (rustc probe_ty_var).
func (infcx *InferCtxt) ProbeTyVar(v TyVid) (*ty.Ty, bool) { return infcx.TryResolveTyVar(v) }

// ShallowResolveTyVarOrGetRoot returns the value of v, or its root if it is
// unknown (rustc shallow_resolve_ty_var_or_get_root).
func (infcx *InferCtxt) ShallowResolveTyVarOrGetRoot(v TyVid) (*ty.Ty, TyVid, bool) {
	root, val := infcx.tyEq.probe(uint32(v))
	return val.known, TyVid(root), val.known != nil
}

// ShallowResolveTyVar returns the value of v or its root variable as a
// type (rustc shallow_resolve_ty_var).
func (infcx *InferCtxt) ShallowResolveTyVar(v TyVid) *ty.Ty {
	root, val := infcx.tyEq.probe(uint32(v))
	if val.known != nil {
		return val.known
	}
	return tyVarTy(uint32(root))
}

// ShallowResolveIntVar returns the type of v or its root variable (rustc
// shallow_resolve_int_var).
func (infcx *InferCtxt) ShallowResolveIntVar(v IntVid) *ty.Ty {
	root, val := infcx.ints.probe(uint32(v))
	if val.Kind != IntUnknown {
		return intValueTy(val)
	}
	return intVarTy(root)
}

// ShallowResolveFloatVar returns the type of v or its root variable (rustc
// shallow_resolve_float_var).
func (infcx *InferCtxt) ShallowResolveFloatVar(v FloatVid) *ty.Ty {
	root, val := infcx.floats.probe(uint32(v))
	if val.Known {
		return ty.NewFloat(val.Float)
	}
	return floatVarTy(root)
}

// TryResolveConstVar returns the value of v if it is known.
func (infcx *InferCtxt) TryResolveConstVar(v ConstVid) (*ty.Const, bool) {
	_, val := infcx.consts.probe(uint32(v))
	return val.known, val.known != nil
}

// ShallowResolveConstVar returns the value of v or its root variable.
func (infcx *InferCtxt) ShallowResolveConstVar(v ConstVid) *ty.Const {
	root, val := infcx.consts.probe(uint32(v))
	if val.known != nil {
		return val.known
	}
	return constVarConst(root)
}

// RootVar returns the root of v's equality class (rustc root_var).
func (infcx *InferCtxt) RootVar(v TyVid) TyVid { return TyVid(infcx.tyEq.find(uint32(v))) }

// RootVid returns the root of t if t is an unresolved type variable (rustc
// root_vid).
func (infcx *InferCtxt) RootVid(t *ty.Ty) (TyVid, bool) {
	if t.Kind() != ty.Infer || t.InferTy().Kind != ty.TyVar {
		return 0, false
	}
	root, val := infcx.tyEq.probe(t.InferTy().Index)
	return TyVid(root), val.known == nil
}

// RootIntVar returns the root of v.
func (infcx *InferCtxt) RootIntVar(v IntVid) IntVid { return IntVid(infcx.ints.find(uint32(v))) }

// RootFloatVar returns the root of v (rustc root_float_var).
func (infcx *InferCtxt) RootFloatVar(v FloatVid) FloatVid {
	return FloatVid(infcx.floats.find(uint32(v)))
}

// RootConstVar returns the root of v (rustc root_const_var).
func (infcx *InferCtxt) RootConstVar(v ConstVid) ConstVid {
	return ConstVid(infcx.consts.find(uint32(v)))
}

// SubUnifyTyVidsRaw records that a and b are related by subtyping; neither
// may be known (rustc sub_unify_ty_vids_raw).
func (infcx *InferCtxt) SubUnifyTyVidsRaw(a, b TyVid) { infcx.tySub.union(uint32(a), uint32(b)) }

// SubUnificationTableRootVar returns the root of v in the table of
// variables related by subtyping or equality (rustc
// sub_unification_table_root_var).
func (infcx *InferCtxt) SubUnificationTableRootVar(v TyVid) TyVid {
	return TyVid(infcx.tySub.find(uint32(v)))
}

// EquateTyVidsRaw unifies two unknown type variables (rustc
// type_variables().equate).
func (infcx *InferCtxt) EquateTyVidsRaw(a, b TyVid) {
	infcx.tyEq.union(uint32(a), uint32(b))
	infcx.tySub.union(uint32(a), uint32(b))
}

// instantiateTyVidRaw sets the value of the unknown variable v to the
// non-variable type t (rustc type_variables().instantiate).
func (infcx *InferCtxt) instantiateTyVidRaw(v TyVid, t *ty.Ty) {
	if t.Kind() == ty.Infer && t.InferTy().Kind == ty.TyVar {
		base.Bugf("infer: instantiating type variable ?%d with variable %v", v, t)
	}
	infcx.tyEq.unionValue(uint32(v), tyVarValue{known: t})
}

// EquateIntVidsRaw unifies two integer variables (rustc
// equate_int_vids_raw).
func (infcx *InferCtxt) EquateIntVidsRaw(a, b IntVid) { infcx.ints.union(uint32(a), uint32(b)) }

// InstantiateIntVarRaw sets the value of an integer variable (rustc
// instantiate_int_var_raw).
func (infcx *InferCtxt) InstantiateIntVarRaw(v IntVid, val IntVarValue) {
	infcx.ints.unionValue(uint32(v), val)
}

// EquateFloatVidsRaw unifies two float variables.
func (infcx *InferCtxt) EquateFloatVidsRaw(a, b FloatVid) {
	infcx.floats.union(uint32(a), uint32(b))
}

// InstantiateFloatVarRaw sets the value of a float variable.
func (infcx *InferCtxt) InstantiateFloatVarRaw(v FloatVid, f ty.FloatTy) {
	infcx.floats.unionValue(uint32(v), FloatVarValue{Known: true, Float: f})
}

// EquateConstVidsRaw unifies two const variables.
func (infcx *InferCtxt) EquateConstVidsRaw(a, b ConstVid) {
	infcx.consts.union(uint32(a), uint32(b))
}

// ProbeIntVar returns the value of v's root.
func (infcx *InferCtxt) ProbeIntVar(v IntVid) IntVarValue {
	_, val := infcx.ints.probe(uint32(v))
	return val
}

// ProbeFloatVar returns the value of v's root.
func (infcx *InferCtxt) ProbeFloatVar(v FloatVid) FloatVarValue {
	_, val := infcx.floats.probe(uint32(v))
	return val
}

// TyOrConstInferVarKind distinguishes the variables of
// [TyOrConstInferVar].
type TyOrConstInferVarKind uint8

const (
	InferVarTy TyOrConstInferVarKind = iota
	InferVarInt
	InferVarFloat
	InferVarConst
)

// TyOrConstInferVar names an inference variable of any kind (rustc
// TyOrConstInferVar), as recorded by fulfillment's stalled_on lists.
type TyOrConstInferVar struct {
	Kind  TyOrConstInferVarKind
	Index uint32
}

// TyOrConstInferVarFromTy returns the variable t is, if any (rustc
// TyOrConstInferVar::maybe_from_ty).
func TyOrConstInferVarFromTy(t *ty.Ty) (TyOrConstInferVar, bool) {
	if t.Kind() != ty.Infer {
		return TyOrConstInferVar{}, false
	}
	v := t.InferTy()
	switch v.Kind {
	case ty.TyVar:
		return TyOrConstInferVar{InferVarTy, v.Index}, true
	case ty.IntVar:
		return TyOrConstInferVar{InferVarInt, v.Index}, true
	case ty.FloatVar:
		return TyOrConstInferVar{InferVarFloat, v.Index}, true
	}
	return TyOrConstInferVar{}, false
}

// TyOrConstInferVarFromConst returns the variable c is, if any.
func TyOrConstInferVarFromConst(c *ty.Const) (TyOrConstInferVar, bool) {
	if c.Kind() == ty.ConstInfer && c.InferConst().Kind == ty.ConstVar {
		return TyOrConstInferVar{InferVarConst, c.InferConst().Index}, true
	}
	return TyOrConstInferVar{}, false
}

// TyOrConstInferVarFromArg returns the variable a is, if any (rustc
// TyOrConstInferVar::maybe_from_generic_arg).
func TyOrConstInferVarFromArg(a ty.GenericArg) (TyOrConstInferVar, bool) {
	if c := a.Const(); c != nil {
		return TyOrConstInferVarFromConst(c)
	}
	return TyOrConstInferVarFromTy(a.Ty())
}

// TyOrConstInferVarChanged reports whether v has been instantiated (rustc
// ty_or_const_infer_var_changed): equivalent to shallow resolution of the
// variable producing a non-variable, but cheaper and without modifying the
// tables.
func (infcx *InferCtxt) TyOrConstInferVarChanged(v TyOrConstInferVar) bool {
	switch v.Kind {
	case InferVarTy:
		t := &infcx.tyEq
		if int(v.Index) >= t.len() {
			return true
		}
		return t.values[t.findNoCompress(v.Index)].value.known != nil
	case InferVarInt:
		t := &infcx.ints
		if int(v.Index) >= t.len() {
			return true
		}
		return t.values[t.findNoCompress(v.Index)].value.Kind != IntUnknown
	case InferVarFloat:
		t := &infcx.floats
		if int(v.Index) >= t.len() {
			return true
		}
		return t.values[t.findNoCompress(v.Index)].value.Known
	}
	t := &infcx.consts
	if int(v.Index) >= t.len() {
		return true
	}
	return t.values[t.findNoCompress(v.Index)].value.known != nil
}

// IsTyInferVarDefinitelyUnchanged reports whether the type variable v is
// known to be still unresolved (rustc is_ty_infer_var_definitely_unchanged:
// true only for type variables that are unknown; false means "don't know").
func (infcx *InferCtxt) IsTyInferVarDefinitelyUnchanged(v TyOrConstInferVar) bool {
	if v.Kind != InferVarTy {
		return false
	}
	t := &infcx.tyEq
	if int(v.Index) >= t.len() {
		return false
	}
	return t.values[t.findNoCompress(v.Index)].value.known == nil
}

// ClosureKind returns the closure kind of a closure or coroutine-closure
// type if it is known yet (rustc closure_kind).
func (infcx *InferCtxt) ClosureKind(closureTy *ty.Ty) (ty.ClosureKind, bool) {
	var kt *ty.Ty
	switch closureTy.Kind() {
	case ty.Closure:
		kt = closureTy.ClosureArgs().KindTy()
	case ty.CoroutineClosure:
		kt = closureTy.CoroutineClosureArgs().KindTy()
	default:
		base.Bugf("infer: ClosureKind of %v", closureTy)
	}
	return infcx.ShallowResolve(kt).ToOptClosureKind()
}

// SubtypePredicate processes a [ty.PredSubtype] predicate (rustc
// subtype_predicate). If both sides are unresolved type variables it
// sub-unifies them and returns stalled=true without relating (the caller
// keeps the obligation pending on those variables).
func (infcx *InferCtxt) SubtypePredicate(cause ObligationCause, env ty.ParamEnv, p *ty.Predicate) (obligations PredicateObligations, err error, stalled bool) {
	a, b, aIsExpected := p.Subtype()
	return infcx.subtypePredicate(cause, env, a, b, aIsExpected)
}

// CoercePredicate processes a [ty.PredCoerce] predicate as subtyping with
// `b` expected (rustc coerce_predicate).
func (infcx *InferCtxt) CoercePredicate(cause ObligationCause, env ty.ParamEnv, p *ty.Predicate) (obligations PredicateObligations, err error, stalled bool) {
	a, b := p.Coerce()
	return infcx.subtypePredicate(cause, env, a, b, false)
}

func (infcx *InferCtxt) subtypePredicate(cause ObligationCause, env ty.ParamEnv, a, b *ty.Ty, aIsExpected bool) (PredicateObligations, error, bool) {
	ra, rb := infcx.ShallowResolve(a), infcx.ShallowResolve(b)
	if ra.Kind() == ty.Infer && rb.Kind() == ty.Infer && ra.InferTy().Kind == ty.TyVar && rb.InferTy().Kind == ty.TyVar {
		infcx.SubUnifyTyVidsRaw(TyVid(ra.InferTy().Index), TyVid(rb.InferTy().Index))
		return nil, nil, true
	}
	if aIsExpected {
		obls, err := infcx.SubRaw(cause, env, DefineOpaqueTypesYes, a, b)
		return obls, err, false
	}
	obls, err := infcx.SupRaw(cause, env, DefineOpaqueTypesYes, b, a)
	return obls, err, false
}

// IsSubUnificationTableRootVar reports whether v is the root of its class
// in the sub-unification table.
func (infcx *InferCtxt) IsSubUnificationTableRootVar(v TyVid) bool {
	return infcx.SubUnificationTableRootVar(v) == v
}

// InstantiateTyVarRaw sets the value of the unknown type variable v to the
// non-variable type t without generalization or occurs check (rustc
// instantiate_ty_var_raw).
func (infcx *InferCtxt) InstantiateTyVarRaw(v TyVid, t *ty.Ty) { infcx.instantiateTyVidRaw(v, t) }

// InstantiateConstVarRaw sets the value of the unknown const variable v
// (rustc instantiate_const_var_raw).
func (infcx *InferCtxt) InstantiateConstVarRaw(v ConstVid, c *ty.Const) {
	infcx.consts.unionValue(uint32(v), constVarValue{known: c})
}

// ProjectionTermToInfer returns a fresh variable standing for the alias
// and records the projection obligation constraining it (rustc
// projection_term_to_infer).
func (infcx *InferCtxt) ProjectionTermToInfer(env ty.ParamEnv, alias ty.AliasTerm, cause ObligationCause, depth int, obligations *PredicateObligations) ty.Term {
	span := infcx.tcx.DefSpan(alias.Def)
	var v ty.Term
	if alias.Kind.IsType() {
		v = ty.TypeTerm(infcx.NextTyVar(span))
	} else {
		v = ty.ConstTerm(infcx.NextConstVar(span))
	}
	p := ty.NewProjectionPredicate(ty.ProjectionPredicate{Alias: alias, Term: v})
	*obligations = append(*obligations, ObligationWithDepth(cause, depth, env, p))
	return v
}
