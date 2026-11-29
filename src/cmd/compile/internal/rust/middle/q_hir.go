package middle

import (
	"slices"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/syntax"
	"cmd/compile/internal/rust/ty"
)

// HIR access queries (rustc_middle::hir and the hir-related queries of
// rustc_middle::query). The helper methods built on them are in hirmap.go.
//
// Every DefId is local in this whole-program compiler: there is no
// extern-crate metadata path, so rustc's `as_local()` checks vanish.

// ModuleItems lists the item-likes of a crate (hir_crate_items) or of one
// module (hir_module_items, not recursing into nested modules), in visitor
// order, including items nested in bodies (rustc ModuleItems). It is
// produced by name resolution from the definition table, without lowering.
type ModuleItems struct {
	// CrateRoot is set for hir_crate_items: the crate root is an owner too
	// (see Owners).
	CrateRoot base.DefId
	// Submodules lists the modules (for a crate: the root first).
	Submodules []base.DefId
	// FreeItems lists the items (not trait/impl/foreign items), impls and
	// modules included.
	FreeItems    []base.DefId
	TraitItems   []base.DefId
	ImplItems    []base.DefId
	ForeignItems []base.DefId
	// Opaques lists the `impl Trait` opaque types.
	Opaques []base.DefId
	// BodyOwners lists every definition with a body: fns and methods with
	// bodies, consts and statics, anon consts, inline consts, closures.
	BodyOwners []base.DefId
	// NestedBodies lists closures and inline consts.
	NestedBodies []base.DefId
	// Eiis lists statics and fns with an externally-implementable-item
	// attribute.
	Eiis []base.DefId
}

// Owners returns every HIR owner of the list: the crate root (for
// hir_crate_items), free items, trait items, impl items and foreign items.
func (m *ModuleItems) Owners() []base.DefId {
	n := len(m.FreeItems) + len(m.TraitItems) + len(m.ImplItems) + len(m.ForeignItems)
	out := make([]base.DefId, 0, n+1)
	if m.CrateRoot.IsValid() {
		out = append(out, m.CrateRoot)
	}
	out = append(out, m.FreeItems...)
	out = append(out, m.TraitItems...)
	out = append(out, m.ImplItems...)
	return append(out, m.ForeignItems...)
}

// Features is the set of `#![feature(..)]` names enabled in a crate (rustc
// Features, language and library features alike). Immutable.
type Features struct {
	names map[string]struct{}
	order []string
}

// NewFeatures builds a feature set from names in source order.
func NewFeatures(names []string) *Features {
	f := &Features{names: make(map[string]struct{}, len(names))}
	for _, n := range names {
		if _, dup := f.names[n]; !dup {
			f.names[n] = struct{}{}
			f.order = append(f.order, n)
		}
	}
	return f
}

// Enabled reports whether feature name is enabled.
func (f *Features) Enabled(name string) bool {
	if f == nil {
		return false
	}
	_, ok := f.names[name]
	return ok
}

// Names returns the enabled features in source order. The slice is shared
// and must not be modified.
func (f *Features) Names() []string {
	if f == nil {
		return nil
	}
	return f.order
}

// StabilityLevel is stable or unstable.
type StabilityLevel uint8

const (
	Unstable StabilityLevel = iota
	Stable
)

// Stability is the parsed `#[stable]`/`#[unstable]` (or for const
// stability `#[rustc_const_stable]`/`#[rustc_const_unstable]`) attribute
// that applies to a definition (rustc Stability). Issue numbers, reasons and
// versions are dropped; they only feed diagnostics.
type Stability struct {
	Level StabilityLevel
	// Feature is the feature gate name.
	Feature string
	// ImpliedBy is the `implied_by = ".."` feature of an unstable item, ""
	// if absent.
	ImpliedBy string
	// IsSoft is `soft` on an unstable item.
	IsSoft bool
	// ForceUnstable marks the implicit `rustc_private` instability of
	// unmarked items of crates built with -Zforce-unstable-if-unmarked
	// (rustc FORCE_UNSTABLE, issue 27812).
	ForceUnstable bool
}

// IsUnstable reports whether the level is unstable.
func (s *Stability) IsUnstable() bool { return s != nil && s.Level == Unstable }

// UpvarMap is the ordered set of variables a closure mentions from enclosing
// bodies, keyed by the variable's binding HirId (rustc FxIndexMap<HirId,
// Upvar>). Immutable.
type UpvarMap struct {
	Vars   []hir.HirId
	Upvars []hir.Upvar
	index  map[hir.HirId]int
}

// NewUpvarMap builds the map; vars and upvars are parallel slices in first
// mention order.
func NewUpvarMap(vars []hir.HirId, upvars []hir.Upvar) *UpvarMap {
	m := &UpvarMap{Vars: vars, Upvars: upvars, index: make(map[hir.HirId]int, len(vars))}
	for i, v := range vars {
		m.index[v] = i
	}
	return m
}

// Len returns the number of upvars.
func (m *UpvarMap) Len() int {
	if m == nil {
		return 0
	}
	return len(m.Vars)
}

// Get returns the upvar of variable v.
func (m *UpvarMap) Get(v hir.HirId) (hir.Upvar, bool) {
	if m == nil {
		return hir.Upvar{}, false
	}
	i, ok := m.index[v]
	if !ok {
		return hir.Upvar{}, false
	}
	return m.Upvars[i], true
}

// IndexOf returns the position of variable v (rustc get_index_of).
func (m *UpvarMap) IndexOf(v hir.HirId) (int, bool) {
	if m == nil {
		return 0, false
	}
	i, ok := m.index[v]
	return i, ok
}

// CrateInherentImpls is the inherent-impl index of one crate (rustc
// CrateInherentImpls). Immutable.
type CrateInherentImpls struct {
	// InherentImpls maps a self-type definition of this crate (ADT, foreign
	// type, trait object principal) to its impls in definition order.
	InherentImpls map[base.DefId][]base.DefId
	// IncoherentImpls maps simplified self types to this crate's
	// incoherent inherent impls in definition order.
	IncoherentImpls map[ty.SimplifiedType][]base.DefId
}

var (
	// TraitImplsByTraitInCrateQuery: the trait impls of a crate grouped by
	// trait, each list in definition order. Provided by resolve from the
	// impl headers' trait paths (input of impl_headers; not part of the
	// impl table).
	TraitImplsByTraitInCrateQuery = NewQuery[base.CrateNum, map[base.DefId][]base.DefId]("trait_impls_by_trait_in_crate")
	// CrateInherentImplsQuery: the inherent impls of a crate bucketed by
	// self type (rustc crate_inherent_impls); part of the crate's impl
	// table with crate_trait_impls. Provided by collect, served by the
	// metadata decoder for upstream crates.
	CrateInherentImplsQuery = NewQuery[base.CrateNum, *CrateInherentImpls]("crate_inherent_impls")
	// CrateMayHaveIncoherentImplsQuery: whether a crate may contain
	// incoherent inherent impls: `#![rustc_coherence_is_core]` or an impl
	// item with `#[rustc_allow_incoherent_impl]` (attributes only).
	// Provided by collect.
	CrateMayHaveIncoherentImplsQuery = NewQuery[base.CrateNum, bool]("crate_may_have_incoherent_impls")
	// AttrsQuery: the attributes of a definition as written in the expanded
	// AST, cfg-stripped, valid for every DefId without lowering (rustc
	// attrs_for_def). Provided by resolve.
	AttrsQuery = NewQuery[base.DefId, []*syntax.Attribute]("attrs")
	// HirOwnerQuery: the lowered HIR of an owner (items, trait/impl/foreign
	// items, crate roots); called only for owners (see [Ctxt.IsHirOwner]). Provided by lower; synthesized definitions
	// (RPITIT associated types) are fed by their creator with a
	// [hir.NewSyntheticOwner] (rustc hir_owner / opt_hir_owner_nodes).
	HirOwnerQuery = NewQuery[base.DefId, *hir.OwnerInfo]("hir_owner")
	// LocalDefIdToHirIdQuery: the HIR node of a definition (rustc
	// local_def_id_to_hir_id). Provided by middle from the def table and
	// the owners' LocalDefs.
	LocalDefIdToHirIdQuery = NewQuery[base.DefId, hir.HirId]("local_def_id_to_hir_id")
	// HirCrateItemsQuery: the item-likes of a whole crate (rustc
	// hir_crate_items). Provided by resolve.
	HirCrateItemsQuery = NewQuery[base.CrateNum, *ModuleItems]("hir_crate_items")
	// HirModuleItemsQuery: the item-likes of one module (rustc
	// hir_module_items). Provided by resolve.
	HirModuleItemsQuery = NewQuery[base.DefId, *ModuleItems]("hir_module_items")
	// CrateFeaturesQuery: the enabled `#![feature]`s of a crate (rustc
	// features()). Provided by resolve.
	CrateFeaturesQuery = NewQuery[base.CrateNum, *Features]("crate_features")
	// UpvarsMentionedQuery: the variables of enclosing bodies a closure
	// mentions; nil if none or def is not closure-like (rustc
	// upvars_mentioned). Provided by collect.
	UpvarsMentionedQuery = NewQuery[base.DefId, *UpvarMap]("upvars_mentioned")
	// LookupStabilityQuery: the stability of a definition, nil if none
	// (rustc lookup_stability, with the annotator's inheritance rules).
	// Provided by collect.
	LookupStabilityQuery = NewQuery[base.DefId, *Stability]("lookup_stability")
	// LookupConstStabilityQuery: the const stability of a definition, nil
	// if none (rustc lookup_const_stability). Provided by collect.
	LookupConstStabilityQuery = NewQuery[base.DefId, *Stability]("lookup_const_stability")
	// NestedBodiesWithinQuery: the closures and inline consts nested in the
	// body of a typeck root, in visitor order (rustc nested_bodies_within).
	// Provided by collect.
	NestedBodiesWithinQuery = NewQuery[base.DefId, []base.DefId]("nested_bodies_within")
	// OpaqueTypesDefinedByQuery: the opaque types a body may define (rustc
	// opaque_types_defined_by). Provided by collect.
	OpaqueTypesDefinedByQuery = NewQuery[base.DefId, []base.DefId]("opaque_types_defined_by")
)

func init() {
	LocalDefIdToHirIdQuery.Provide(localDefIdToHirId)
}

// Attrs returns the attributes of def (rustc get_all_attrs / attrs_for_def).
func (tcx *Ctxt) Attrs(def base.DefId) []*syntax.Attribute {
	if tcx.recording() {
		// Attributes are part of the signature of the enclosing owner.
		owner := def
		for !tcx.IsHirOwner(owner) {
			owner = tcx.Parent(owner)
		}
		tcx.RecordOwnerSig(owner)
	}
	return AttrsQuery.Get(tcx, def)
}

// TraitImplsByTraitInCrate returns the trait impls of crate c by trait.
func (tcx *Ctxt) TraitImplsByTraitInCrate(c base.CrateNum) map[base.DefId][]base.DefId {
	return TraitImplsByTraitInCrateQuery.Get(tcx, c)
}

// CrateInherentImpls returns the inherent impl index of crate c.
func (tcx *Ctxt) CrateInherentImpls(c base.CrateNum) *CrateInherentImpls {
	return CrateInherentImplsQuery.Get(tcx, c)
}

// CrateMayHaveIncoherentImpls reports whether crate c may contain
// incoherent inherent impls.
func (tcx *Ctxt) CrateMayHaveIncoherentImpls(c base.CrateNum) bool {
	return CrateMayHaveIncoherentImplsQuery.Get(tcx, c)
}

// HirCrateItems returns the item-likes of crate c.
func (tcx *Ctxt) HirCrateItems(c base.CrateNum) *ModuleItems { return HirCrateItemsQuery.Get(tcx, c) }

// HirModuleItems returns the item-likes of module mod (not recursing into
// nested modules).
func (tcx *Ctxt) HirModuleItems(mod base.DefId) *ModuleItems {
	return HirModuleItemsQuery.Get(tcx, mod)
}

// CrateFeatures returns the enabled features of crate c.
func (tcx *Ctxt) CrateFeatures(c base.CrateNum) *Features {
	tcx.RecordCrateTable(c, CrateTableFeatures)
	return CrateFeaturesQuery.Get(tcx, c)
}

// FeatureEnabled reports whether crate c enables feature name.
func (tcx *Ctxt) FeatureEnabled(c base.CrateNum, name string) bool {
	return tcx.CrateFeatures(c).Enabled(name)
}

// UpvarsMentioned returns the upvars of closure-like def, nil if none.
func (tcx *Ctxt) UpvarsMentioned(def base.DefId) *UpvarMap {
	if !tcx.IsClosureLike(def) {
		return nil
	}
	return UpvarsMentionedQuery.Get(tcx, def)
}

// LookupStability returns the stability of def, nil if unmarked.
func (tcx *Ctxt) LookupStability(def base.DefId) *Stability {
	return LookupStabilityQuery.Get(tcx, def)
}

// LookupConstStability returns the const stability of def, nil if none.
func (tcx *Ctxt) LookupConstStability(def base.DefId) *Stability {
	return LookupConstStabilityQuery.Get(tcx, def)
}

// NestedBodiesWithin returns the closures and inline consts nested in the
// body of typeck root def.
func (tcx *Ctxt) NestedBodiesWithin(def base.DefId) []base.DefId {
	return NestedBodiesWithinQuery.Get(tcx, def)
}

// OpaqueTypesDefinedBy returns the opaque types body def may define.
func (tcx *Ctxt) OpaqueTypesDefinedBy(def base.DefId) []base.DefId {
	return OpaqueTypesDefinedByQuery.Get(tcx, def)
}

// IsUnstableFor reports whether using def at useSpan from crate using must
// be treated as unstable (rustc eval_stability reduced to Deny vs. the
// rest): def's crate has `#![feature(staged_api)]`, def is in another crate,
// def is `#[unstable(feature = f)]` (directly or inherited) and neither f
// nor its implied_by feature is enabled in using, useSpan does not allow f
// (rustc Span::allows_unstable), and the rustc_private escape of
// -Zforce-unstable-if-unmarked (sysroot using crates) does not apply.
func (tcx *Ctxt) IsUnstableFor(def base.DefId, useSpan base.Span, using base.CrateNum) bool {
	if def.Krate == using || !tcx.FeatureEnabled(def.Krate, "staged_api") {
		return false
	}
	st := tcx.LookupStability(def)
	if !st.IsUnstable() {
		return false
	}
	if tcx.SpanAllowsUnstable(useSpan, st.Feature) {
		return false
	}
	f := tcx.CrateFeatures(using)
	if f.Enabled(st.Feature) || (st.ImpliedBy != "" && f.Enabled(st.ImpliedBy)) {
		return false
	}
	if st.ForceUnstable && tcx.Crate(using).IsSysroot {
		return false
	}
	return true
}

// SpanAllowsUnstable reports whether sp may use unstable feature (rustc
// Span::allows_unstable): only the outermost mark of sp's context counts,
// and its expansion allows the features of the invoked macro's
// `#[allow_internal_unstable(..)]` attributes, or the fixed lists rustc's
// AST passes and desugarings carry.
func (tcx *Ctxt) SpanAllowsUnstable(sp base.Span, feature string) bool {
	if sp.Ctxt.IsRoot() {
		return false
	}
	d := sp.Ctxt.OuterExpnData()
	switch d.Kind.Tag {
	case base.ExpnMacro:
		if !d.MacroDefId.IsValid() {
			return false
		}
		for _, a := range tcx.Attrs(d.MacroDefId) {
			if !a.HasName("allow_internal_unstable") {
				continue
			}
			l, _ := a.MetaItemList()
			for i := range l {
				if n, ok := l[i].Name(); ok && n == feature {
					return true
				}
			}
		}
		return false
	case base.ExpnAstPass:
		return slices.Contains(astPassAllowUnstable[d.Kind.AstPass], feature)
	case base.ExpnDesugaring:
		return slices.Contains(desugaringAllowUnstable[d.Kind.Desugaring], feature)
	}
	return false
}

// astPassAllowUnstable are the allow_internal_unstable lists of rustc's AST
// passes (std_inject, test harness, proc-macro harness).
var astPassAllowUnstable = map[base.AstPass][]string{
	base.AstPassStdImports:       {"prelude_import"},
	base.AstPassTestHarness:      {"test", "rustc_attrs", "coverage_attribute"},
	base.AstPassProcMacroHarness: {"rustc_attrs", "proc_macro_internals"},
}

// desugaringAllowUnstable are the allow_internal_unstable lists rustc's AST
// lowering attaches to its desugarings (ALLOW_* in rustc_ast_lowering; the
// for loop list is the one of `for await`).
var desugaringAllowUnstable = map[base.DesugaringKind][]string{
	base.DesugaringQuestionMark:  {"try_trait_v2", "try_trait_v2_residual", "yeet_desugar_details"},
	base.DesugaringTryBlock:      {"try_trait_v2", "try_trait_v2_residual", "yeet_desugar_details"},
	base.DesugaringYeetExpr:      {"try_trait_v2", "try_trait_v2_residual", "yeet_desugar_details"},
	base.DesugaringAsync:         {"gen_future", "closure_track_caller", "async_iterator", "async_gen_internals"},
	base.DesugaringAwait:         {"gen_future", "closure_track_caller", "async_iterator", "async_gen_internals"},
	base.DesugaringForLoop:       {"async_gen_internals", "async_iterator"},
	base.DesugaringBoundModifier: {"async_fn_traits"},
	base.DesugaringContract:      {"contracts_internals"},
	base.DesugaringPatTyRange:    {"pattern_types", "pattern_type_range_trait"},
}

// IsOwnerKind reports whether definitions of kind k are HIR owners (have
// their own hir.OwnerNodes) rather than nodes inside an owner.
func IsOwnerKind(k base.DefKind) bool {
	switch k {
	case base.DefVariant, base.DefTyParam, base.DefConstParam, base.DefLifetimeParam,
		base.DefCtor, base.DefAnonConst, base.DefInlineConst, base.DefOpaqueTy,
		base.DefField, base.DefClosure, base.DefSyntheticCoroutineBody:
		return false
	}
	return true
}

// IsHirOwner reports whether def is a HIR owner: its kind is an owner kind
// and it is not a nested use tree (`b` in `use a::{b, c}`, a DefUse whose
// parent is a DefUse, which lives inside the enclosing `use` item's owner).
func (tcx *Ctxt) IsHirOwner(def base.DefId) bool {
	k := tcx.DefKind(def)
	if !IsOwnerKind(k) {
		return false
	}
	if k == base.DefUse {
		if p, ok := tcx.OptParent(def); ok && tcx.DefKind(p) == base.DefUse {
			return false
		}
	}
	return true
}

// localDefIdToHirId finds the HirId of def: an owner's own node, or the
// node recorded in the LocalDefs of the nearest enclosing owner.
func localDefIdToHirId(tcx *Ctxt, def base.DefId) hir.HirId {
	if tcx.IsHirOwner(def) {
		return hir.MakeOwnerHirId(def)
	}
	owner := tcx.Parent(def)
	for !tcx.IsHirOwner(owner) {
		owner = tcx.Parent(owner)
	}
	nodes := tcx.HirOwnerNodes(owner)
	id, ok := nodes.LocalDefHirId(def)
	if !ok {
		base.Bugf("middle: %s has no HIR node in owner %s", tcx.DefPathDebugStr(def), tcx.DefPathDebugStr(owner))
	}
	return id
}

// CoerceUnsizedInfoQuery: for a struct `CoerceUnsized` impl, the index of
// the one field being unsized (rustc coerce_unsized_info). Bugf for the
// reference/pointer impls (custom kind None). Provided by collect.
var CoerceUnsizedInfoQuery = NewQuery[base.DefId, ty.CustomCoerceUnsized]("coerce_unsized_info")

// CoerceUnsizedInfo returns the coerced field of the struct
// `CoerceUnsized` impl impl.
func (tcx *Ctxt) CoerceUnsizedInfo(impl base.DefId) ty.CustomCoerceUnsized {
	return CoerceUnsizedInfoQuery.Get(tcx, impl)
}

// ---- Header-level item facts (no lowering of whole owners) ----
//
// The queries below carry what the impl indexes and associated-item tables
// need from the syntax of item headers and the resolution of their paths
// alone, so that computing them never lowers whole HIR owners (bodies) or
// impls that do not matter. resolve provides them from the AST (header
// paths resolved in isolation); collect registers fallback providers
// deriving them from HIR for worlds without a resolver (unit tests). The
// per-crate tables built from them (CrateTraitImpls, CrateInherentImpls)
// are what crate metadata will store (design §8.1 "impl tables").

// ImplSelfTyKind says how much of an impl's self type the header tells.
type ImplSelfTyKind uint8

const (
	// ImplSelfTyUnknown: only type_of(impl) can tell (type aliases,
	// `Self`-relative or qualified paths, macros in type position, ...).
	ImplSelfTyUnknown ImplSelfTyKind = iota
	// ImplSelfTySimplified: ImplHeader.SelfTy is the simplified self type,
	// exactly ty.SimplifyType(type_of(impl), TreatParamsInstantiateWithInfer).
	ImplSelfTySimplified
	// ImplSelfTyBlanket: the self type does not simplify (a type parameter
	// of the impl), the impl is a blanket impl.
	ImplSelfTyBlanket
)

// ImplHeader is the header-level description of one impl.
type ImplHeader struct {
	Impl base.DefId
	// Trait is the implemented trait, base.NoDef for an inherent impl.
	Trait      base.DefId
	SelfTyKind ImplSelfTyKind
	// SelfTy is meaningful for ImplSelfTySimplified.
	SelfTy ty.SimplifiedType
}

// AssocItemHeader is the header-level description of one trait or impl
// item (everything associated_item needs).
type AssocItemHeader struct {
	Kind ty.AssocKind
	Name string
	// HasSelf: an associated fn whose first parameter is `self` (rustc
	// fn_has_self_parameter).
	HasSelf bool
	// Defaultness as lowered: trait items Default (WithValue when they
	// have a body/default), impl items Final unless `default`.
	Defaultness hir.Defaultness
	// RpitOpaques are the opaque types of a fn's return type (return
	// position `impl Trait`, and the opaque of an `async fn`), in HIR
	// visitor order (outer before the ones nested in its bounds). Empty
	// for non-fns.
	RpitOpaques []base.DefId
	// TraitItem is, for an item of a trait impl, the trait item it
	// implements as matched by late resolution (hygienic: a macros-2.0
	// impl may define two items named `m` implementing different trait
	// items); base.NoDef otherwise. Providers that cannot tell leave it
	// NoDef for impl items too, and associated_item then matches by name.
	TraitItem base.DefId
}

var (
	// ImplHeadersQuery: every impl of crate c (trait and inherent), in
	// definition order.
	ImplHeadersQuery = NewQuery[base.CrateNum, []ImplHeader]("impl_headers")
	// AssocItemHeaderQuery: the header facts of a (source) trait or impl
	// item.
	AssocItemHeaderQuery = NewQuery[base.DefId, AssocItemHeader]("assoc_item_header")
	// CrateTraitImplsQuery: the trait impls of crate c grouped by trait,
	// each list in definition order, every header resolved (SelfTyKind is
	// Simplified or Blanket, never Unknown). Together with
	// crate_inherent_impls this is crate c's impl table (design §8.1):
	// trait_impls_of, inherent_impls and incoherent_impls read only these
	// two. Provided by collect from impl_headers (type_of for Unknown self
	// types); the metadata decoder serves it for upstream crates.
	CrateTraitImplsQuery = NewQuery[base.CrateNum, map[base.DefId][]ImplHeader]("crate_trait_impls")
)

// ImplHeaders returns the impls of crate c.
func (tcx *Ctxt) ImplHeaders(c base.CrateNum) []ImplHeader { return ImplHeadersQuery.Get(tcx, c) }

// AssocItemHeader returns the header facts of trait or impl item def.
func (tcx *Ctxt) AssocItemHeader(def base.DefId) AssocItemHeader {
	return AssocItemHeaderQuery.Get(tcx, def)
}

// CrateTraitImpls returns the trait impls of crate c grouped by trait.
func (tcx *Ctxt) CrateTraitImpls(c base.CrateNum) map[base.DefId][]ImplHeader {
	return CrateTraitImplsQuery.Get(tcx, c)
}

// The per-crate impl tables are expensive and wanted by many goroutines at
// once early in analysis: compute each crate's once.
func init() {
	// hir_crate_items walks a whole crate; many goroutines ask for it at
	// once (codegen_fn_attrs' EII check, incoherent impls, ...).
	HirCrateItemsQuery.SingleFlight()
	HirModuleItemsQuery.SingleFlight()
	ImplHeadersQuery.SingleFlight()
	CrateTraitImplsQuery.SingleFlight()
	CrateInherentImplsQuery.SingleFlight()
	TraitImplsByTraitInCrateQuery.SingleFlight()
}
