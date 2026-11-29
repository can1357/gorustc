// Package resolve is gorustc's name resolution: a port of rustc_resolve
// (lib.rs, build_reduced_graph.rs, def_collector.rs, imports.rs, macros.rs,
// ident.rs) plus the lang/diagnostic item collection of rustc_passes and the
// `extern crate`/extern prelude semantics of rustc_metadata's creader.
//
// # Model
//
// Every crate of the program gets its own [Resolver]. The eager phase
// (see [RunEager]) processes crates in dependency order: it parses the
// crate root, runs the macro expander with the crate's resolver (which
// implements expand.Resolver), and while fragments are integrated, the
// def collector (def_collector.go, merged with the reduced-graph builder as
// in rustc) creates every DefId of the crate and plants names into the
// module graph; the import fixpoint (imports.go) runs interleaved with
// expansion. Once a crate is done its Resolver is frozen: from then on it is
// shared read-only by dependent crates (which look up dependency modules
// and declarations directly instead of decoding metadata) and by the lazy
// stages (late resolution, lowering).
//
// A frozen dependency module is presented exactly as rustc presents an
// external module: one declaration per (name, namespace) — the best
// declaration of the module's resolution — with no glob/non-glob
// distinction, no pending imports or invocations, expansion ROOT for
// declarations, and block modules skipped when walking parents.
//
// # Concurrency
//
// A crate's Resolver is mutated only by the goroutine running that crate's
// eager phase. Lookups that later stages perform on frozen resolvers are
// read-only (the few lazily computed caches use atomics).
package resolve

import (
	"sync"
	"sync/atomic"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/expand"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/procmacro"
	"cmd/compile/internal/rust/session"
	"cmd/compile/internal/rust/syntax"
	"cmd/compile/internal/rust/ty"
)

// Determinacy says whether a failed resolution may still succeed later
// (rustc Determinacy).
type Determinacy uint8

const (
	// Determined: the answer cannot change any more.
	Determined Determinacy = iota
	// Undetermined: imports or macro invocations may still define the name.
	Undetermined
)

func determined(b bool) Determinacy {
	if b {
		return Determined
	}
	return Undetermined
}

// ModuleKind distinguishes anonymous block modules from named ones.
type ModuleKind uint8

const (
	// ModuleBlock is an anonymous module around a block containing items.
	ModuleBlock ModuleKind = iota
	// ModuleDef is a `mod`, the crate root, an enum or a trait.
	ModuleDef
)

// Module is one node of the module tree (rustc ModuleData): a `mod`, the
// crate root, an enum, a trait or a block with items.
type Module struct {
	// Parent is the lexically enclosing module (nil for crate roots and
	// the empty module).
	Parent *Module
	Kind   ModuleKind
	// DefKind, DefId and NodeId describe a ModuleDef module.
	DefKind base.DefKind
	DefId   base.DefId
	NodeId  syntax.NodeId
	// Name is the module's name; "" for blocks and crate roots.
	Name string
	// NoImplicitPrelude is set under `#[no_implicit_prelude]`.
	NoImplicitPrelude bool
	// Span is the span of the module item (block span for blocks).
	Span base.Span
	// Expansion is the expansion that produced the module.
	Expansion base.ExpnId
	// SelfDecl is the declaration of the module itself (`self`, `super`,
	// `crate` resolve to it); nil for blocks.
	SelfDecl *Decl
	// Krate is the crate the module belongs to.
	Krate base.CrateNum

	resolutions resolutionTable
	// extern loads an upstream module's children (nil for modules of
	// the crate being resolved); read resolutions through table().
	extern                  *externModuleData
	underscoreDisambiguator uint32
	// unexpandedInvocations are the invocations that may still expand into
	// items of this module.
	unexpandedInvocations map[base.ExpnId]struct{}
	// globImporters are the glob imports importing from this module.
	globImporters []*Import
	// globs are the glob imports into this module.
	globs []*Import
	// importingGlobs guards against re-entrant glob propagation.
	importingGlobs bool
	// traits caches the traits declared or imported in the module.
	traits atomic.Pointer[[]traitEntry]
	// unit is the body unit whose forcing created the module (nil for
	// modules of the crate's eager phase).
	unit *BodyUnit
}

// traitEntry is one trait found in a module (for traits_in_scope).
type traitEntry struct {
	name      string
	decl      *Decl
	module    *Module // nil for trait aliases
	ambiguous bool
}

// Res returns the resolution of a ModuleDef module.
func (m *Module) Res() (hir.Res, bool) {
	if m.Kind != ModuleDef {
		return hir.Res{}, false
	}
	return hir.DefRes(hir.Kind(m.DefKind), m.DefId), true
}

// OptDefId returns the DefId of a ModuleDef module.
func (m *Module) OptDefId() (base.DefId, bool) { return m.DefId, m.Kind == ModuleDef }

// IsNormal reports whether m is a `mod` (or crate root).
func (m *Module) IsNormal() bool { return m.Kind == ModuleDef && m.DefKind == base.DefMod }

// IsTrait reports whether m is a trait.
func (m *Module) IsTrait() bool { return m.Kind == ModuleDef && m.DefKind == base.DefTrait }

// NearestItemScope returns m, or its parent for enum and trait modules
// (which do not act as scopes).
func (m *Module) NearestItemScope() *Module {
	if m.Kind == ModuleDef && (m.DefKind == base.DefEnum || m.DefKind == base.DefTrait) {
		return m.Parent
	}
	return m
}

// NearestParentMod returns the DefId of the nearest `mod` ancestor of m
// (m itself included); the crate root for the root.
func (m *Module) NearestParentMod() base.DefId {
	for !(m.Kind == ModuleDef && m.DefKind == base.DefMod) {
		m = m.Parent
	}
	return m.DefId
}

// NearestParentModule returns the nearest `mod` ancestor of m (m itself
// included).
func (m *Module) NearestParentModule() *Module {
	for !(m.Kind == ModuleDef && m.DefKind == base.DefMod) {
		m = m.Parent
	}
	return m
}

// NearestParentModNodeId returns the NodeId of NearestParentModule.
func (m *Module) NearestParentModNodeId() syntax.NodeId { return m.NearestParentModule().NodeId }

// IsAncestorOf reports whether m is other or one of its ancestors.
func (m *Module) IsAncestorOf(other *Module) bool {
	for other != m {
		if other.Parent == nil {
			return false
		}
		other = other.Parent
	}
	return true
}

// HasUnexpandedInvocations reports whether macros may still expand into
// m.
func (m *Module) HasUnexpandedInvocations() bool { return len(m.unexpandedInvocations) != 0 }

// ForEachChild calls f for the best declaration of every name in m, in
// definition order.
func (m *Module) ForEachChild(f func(key BindingKey, origSpan base.Span, d *Decl)) {
	t := m.table()
	for i, k := range t.keys {
		nr := t.vals[i]
		if d := nr.BestDecl(); d != nil {
			f(k, nr.OrigIdentSpan, d)
		}
	}
}

// BindingKey identifies a name in a module: the identifier with its
// macros-2.0-normalized context, the namespace and, for `_` names, a
// disambiguator unique in the module (zero for lookups, which therefore
// never find `_`).
type BindingKey struct {
	Ident         base.IdentKey
	Ns            base.Namespace
	Disambiguator uint32
}

// resolutionTable is an insertion-ordered map from keys to resolutions
// (rustc FxIndexMap<BindingKey, NameResolution>).
type resolutionTable struct {
	keys  []BindingKey
	vals  []*NameResolution
	index map[BindingKey]int32
}

func (t *resolutionTable) get(k BindingKey) *NameResolution {
	if i, ok := t.index[k]; ok {
		return t.vals[i]
	}
	return nil
}

func (t *resolutionTable) getOrCreate(k BindingKey, origSpan base.Span) *NameResolution {
	if i, ok := t.index[k]; ok {
		return t.vals[i]
	}
	if t.index == nil {
		t.index = make(map[BindingKey]int32)
	}
	nr := &NameResolution{OrigIdentSpan: origSpan}
	t.index[k] = int32(len(t.keys))
	t.keys = append(t.keys, k)
	t.vals = append(t.vals, nr)
	return nr
}

// NameResolution is the state of one name in one namespace of a module
// (rustc NameResolution).
type NameResolution struct {
	// SingleImports are the single imports that may still define the name.
	SingleImports []*Import
	// NonGlobDecl is the item or single-import declaration, if known.
	NonGlobDecl *Decl
	// GlobDecl is the glob-import declaration, if known.
	GlobDecl *Decl
	// OrigIdentSpan is the unnormalized span of the first identifier
	// defining the name.
	OrigIdentSpan base.Span
}

// DeterminedDecl returns the best declaration if it cannot change any more.
func (nr *NameResolution) DeterminedDecl() *Decl {
	if nr.NonGlobDecl != nil {
		return nr.NonGlobDecl
	}
	if nr.GlobDecl != nil && len(nr.SingleImports) == 0 {
		return nr.GlobDecl
	}
	return nil
}

// BestDecl returns the non-glob declaration, else the glob one.
func (nr *NameResolution) BestDecl() *Decl {
	if nr.NonGlobDecl != nil {
		return nr.NonGlobDecl
	}
	return nr.GlobDecl
}

func (nr *NameResolution) removeSingleImport(imp *Import) {
	for i, x := range nr.SingleImports {
		if x == imp {
			nr.SingleImports = append(nr.SingleImports[:i], nr.SingleImports[i+1:]...)
			return
		}
	}
}

// DeclKind distinguishes definitions from imports.
type DeclKind uint8

const (
	// DeclDef is a definition (possibly without DefId: primitive types,
	// builtin attributes, tool modules, Res::Err).
	DeclDef DeclKind = iota
	// DeclImport links to another declaration through an import.
	DeclImport
)

// Decl is a name declaration (rustc DeclData; rustc's NameBinding).
type Decl struct {
	Kind DeclKind
	// res is the resolution of a DeclDef.
	res hir.Res
	// SourceDecl and Import are set for DeclImport.
	SourceDecl *Decl
	Import     *Import
	// Ambiguity is a second declaration of the same name from another glob
	// import (an error if the name is used); AmbiguityWarning marks
	// ambiguities rustc only warns about.
	Ambiguity        *Decl
	AmbiguityWarning bool
	// Expansion is the expansion that produced the declaration.
	Expansion base.ExpnId
	Span      base.Span
	// InitialVis is the declaration's own visibility.
	InitialVis ty.Visibility
	// AmbiguityVisMax/Min are the most/least visible declarations of an
	// ambiguous glob set when their visibility differs from InitialVis.
	AmbiguityVisMax *Decl
	AmbiguityVisMin *Decl
	// ParentModule is the module the declaration was planted in (nil for
	// prelude-like declarations).
	ParentModule *Module
}

// Res returns what the declaration resolves to.
func (d *Decl) Res() hir.Res {
	for d.Kind == DeclImport {
		d = d.SourceDecl
	}
	return d.res
}

// Vis returns the visibility (the maximum of an ambiguous glob set).
func (d *Decl) Vis() ty.Visibility {
	if d.AmbiguityVisMax != nil {
		return d.AmbiguityVisMax.Vis()
	}
	return d.InitialVis
}

// MinVis returns the minimum visibility of an ambiguous glob set.
func (d *Decl) MinVis() ty.Visibility {
	if d.AmbiguityVisMin != nil {
		return d.AmbiguityVisMin.Vis()
	}
	return d.InitialVis
}

// IsImport reports whether d is an import declaration.
func (d *Decl) IsImport() bool { return d.Kind == DeclImport }

// IsGlobImport reports whether d comes from a glob import.
func (d *Decl) IsGlobImport() bool { return d.Kind == DeclImport && d.Import.Kind == ImportGlob }

// ImportSource returns the declaration an import declaration refers to.
func (d *Decl) ImportSource() *Decl { return d.SourceDecl }

// IsAmbiguityRecursive reports whether d or a declaration it imports is
// ambiguous.
func (d *Decl) IsAmbiguityRecursive() bool {
	for {
		if d.Ambiguity != nil {
			return true
		}
		if d.Kind != DeclImport {
			return false
		}
		d = d.SourceDecl
	}
}

// DescentToAmbiguity returns the ambiguous declaration in d's import chain
// and its second declaration.
func (d *Decl) DescentToAmbiguity() (*Decl, *Decl, bool) {
	for {
		if d.Ambiguity != nil {
			return d, d.Ambiguity, true
		}
		if d.Kind != DeclImport {
			return nil, nil, false
		}
		d = d.SourceDecl
	}
}

// IsExternCrate reports whether d is an `extern crate` item or a crate
// root.
func (d *Decl) IsExternCrate() bool {
	if d.Kind == DeclImport {
		return d.Import.Kind == ImportExternCrate
	}
	return d.res.Kind == hir.ResDef && d.res.DefId.Index == 0
}

// IsPossiblyImportedVariant reports whether d resolves to a variant or
// variant constructor.
func (d *Decl) IsPossiblyImportedVariant() bool {
	r := d.Res()
	return r.IsDef(base.DefVariant) || (r.IsDef(base.DefCtor) && r.Def.CtorOf == base.CtorOfVariant)
}

// IsAssocItem reports whether d resolves to an associated item.
func (d *Decl) IsAssocItem() bool {
	r := d.Res()
	return r.Kind == hir.ResDef && r.Def.IsAssoc()
}

// MacroKinds returns the macro kinds d can be invoked as.
func (d *Decl) MacroKinds() (hir.MacroKinds, bool) { return d.Res().MacroKinds() }

// mayAppearAfter reports whether d may emerge from a macro expanded after
// an invocation with parent expansion invoc resolved to other (rustc
// may_appear_after). Expansions are those of the resolving crate.
func (r *Resolver) mayAppearAfter(d *Decl, invoc base.ExpnId, other *Decl) bool {
	self := r.declExpansion(d)
	return !(r.declExpansion(other).IsDescendantOf(self) || invoc.IsDescendantOf(self))
}

// declExpansion returns d's expansion as seen from r: declarations of
// other (frozen) crates count as produced by the root expansion, as rustc
// treats external declarations.
func (r *Resolver) declExpansion(d *Decl) base.ExpnId {
	if d.ParentModule != nil && d.ParentModule.Krate != r.Krate {
		return base.RootExpn
	}
	return d.Expansion
}

// declDetermined reports whether d may not be shadowed or replaced any
// more (rustc DeclData::determined).
func (r *Resolver) declDetermined(d *Decl) bool {
	if d.Kind == DeclImport && d.Import.Kind == ImportGlob {
		return !d.Import.ParentScope.Module.HasUnexpandedInvocations() && r.declDetermined(d.SourceDecl)
	}
	return true
}

// ImportKind is the kind of an [Import].
type ImportKind uint8

const (
	// ImportSingle is `use prefix::source as target`.
	ImportSingle ImportKind = iota
	// ImportGlob is `use prefix::*`.
	ImportGlob
	// ImportExternCrate is `extern crate source as target`.
	ImportExternCrate
	// ImportMacroUse is a name imported by `#[macro_use] extern crate`.
	ImportMacroUse
	// ImportMacroExport is the crate-root re-export of a
	// `#[macro_export] macro_rules!`.
	ImportMacroExport
)

// PendingDecl is the state of a single import in one namespace: pending
// (Ready false), or resolved to Decl (nil: nothing in this namespace).
type PendingDecl struct {
	Ready bool
	Decl  *Decl
}

// Import is one import (rustc ImportData).
type Import struct {
	Kind ImportKind
	// Source and Target are the names of a single import; Target of an
	// extern crate.
	Source, Target base.Ident
	// Decls are the per-namespace declarations of a single import.
	Decls [3]PendingDecl
	// Nested is set for single imports from a nested use tree.
	Nested bool
	// Id is the NodeId of the use tree (single, glob) or item (extern
	// crate); DefId its definition.
	Id    syntax.NodeId
	DefId base.DefId
	// MaxVis is the greatest visibility a glob import re-exported with.
	MaxVis    ty.Visibility
	HasMaxVis bool
	// ExternSource is the original crate name of `extern crate x as y`
	// ("" when not renamed; "self" for `extern crate self as y`).
	ExternSource string
	// WarnPrivate marks macro_use imports kept only for a lint.
	WarnPrivate bool
	// RootId is the NodeId of the root use item.
	RootId syntax.NodeId
	// Span is the span of this use tree, RootSpan of the root tree,
	// UseSpan of the whole item.
	Span, RootSpan, UseSpan base.Span
	ParentScope             ParentScope
	ModulePath              []Segment
	// ImportedModule is the resolution of ModulePath once known.
	ImportedModule    ModuleOrUniformRoot
	HasImportedModule bool
	Vis               ty.Visibility
}

// IsGlob reports whether imp is a glob import.
func (imp *Import) IsGlob() bool { return imp.Kind == ImportGlob }

// ModuleOrUniformRootKind is the kind of a [ModuleOrUniformRoot].
type ModuleOrUniformRootKind uint8

const (
	// MURModule is a regular module.
	MURModule ModuleOrUniformRootKind = iota
	// MURModuleAndExternPrelude is a module with fallback to the extern
	// prelude (`::a` from a 2015 macro in a 2018+ crate).
	MURModuleAndExternPrelude
	// MURExternPrelude is the extern prelude (`::a` in 2018+).
	MURExternPrelude
	// MURCurrentScope is the current scope (single-segment imports).
	MURCurrentScope
	// MUROpenModule is the base name of namespaced crates.
	MUROpenModule
)

// ModuleOrUniformRoot is where a path's next segment is looked up.
type ModuleOrUniformRoot struct {
	Kind   ModuleOrUniformRootKind
	Module *Module
	// Name is the base name for MUROpenModule.
	Name string
}

func murModule(m *Module) ModuleOrUniformRoot { return ModuleOrUniformRoot{Kind: MURModule, Module: m} }

// ParentScope is everything needed to start resolving a name at some
// location (rustc ParentScope).
type ParentScope struct {
	Module     *Module
	Expansion  base.ExpnId
	MacroRules *MacroRulesScopeRef
	// Derives are the derive paths applied to the item an attribute macro
	// is resolved for (for derive helper compatibility).
	Derives []syntax.Path
}

// MacroRulesScopeKind is the kind of a [MacroRulesScope].
type MacroRulesScopeKind uint8

const (
	// MRSEmpty is the scope at the start of a crate.
	MRSEmpty MacroRulesScopeKind = iota
	// MRSDef is introduced by a `macro_rules!` definition.
	MRSDef
	// MRSInvocation is introduced by an invocation that may expand into
	// `macro_rules!` definitions.
	MRSInvocation
)

// MacroRulesScope is a link of the textual `macro_rules!` scope chain.
type MacroRulesScope struct {
	Kind  MacroRulesScopeKind
	Def   *MacroRulesDecl
	Invoc base.ExpnId
}

// MacroRulesScopeRef is a mutable cell holding a scope: invocation scopes
// are replaced in place by the scope their expansion produced (rustc's
// path compression of MacroRulesScopeRef).
type MacroRulesScopeRef struct {
	Scope MacroRulesScope
}

// MacroRulesDecl is the declaration made by a `macro_rules!` item.
type MacroRulesDecl struct {
	Decl *Decl
	// Parent is the scope the definition was planted into.
	Parent        *MacroRulesScopeRef
	Ident         base.IdentKey
	OrigIdentSpan base.Span
}

// ScopeKind is the kind of a [Scope] visited by visitScopes.
type ScopeKind uint8

const (
	ScopeDeriveHelpers ScopeKind = iota
	ScopeDeriveHelpersCompat
	ScopeMacroRules
	ScopeModuleNonGlobs
	ScopeModuleGlobs
	ScopeMacroUsePrelude
	ScopeBuiltinAttrs
	ScopeExternPreludeItems
	ScopeExternPreludeFlags
	ScopeToolAttributePrelude
	ScopeStdLibPrelude
	ScopeBuiltinTypes
)

// Scope is one scope a name can be looked up in (rustc Scope).
type Scope struct {
	Kind ScopeKind
	// Expn is set for ScopeDeriveHelpers.
	Expn base.ExpnId
	// MacroRules is set for ScopeMacroRules.
	MacroRules *MacroRulesScopeRef
	// Module is set for the module scopes; DeriveFallback marks a module
	// reached through the proc-macro-derive resolution fallback.
	Module         *Module
	DeriveFallback bool
}

// ScopeSetKind is the kind of a [ScopeSet].
type ScopeSetKind uint8

const (
	// ScopeSetAll visits all scopes of a namespace.
	ScopeSetAll ScopeSetKind = iota
	// ScopeSetModule visits the two scopes of one module.
	ScopeSetModule
	// ScopeSetModuleAndExternPrelude visits a module, then the extern
	// prelude.
	ScopeSetModuleAndExternPrelude
	// ScopeSetExternPrelude visits the two extern prelude scopes.
	ScopeSetExternPrelude
	// ScopeSetMacro is ScopeSetAll(MacroNS) with a macro kind restriction.
	ScopeSetMacro
)

// ScopeSet selects the scopes a resolution visits (rustc ScopeSet).
type ScopeSet struct {
	Kind      ScopeSetKind
	Ns        base.Namespace
	Module    *Module
	MacroKind base.MacroKind
}

// Segment is a path segment as resolution sees it (rustc Segment).
type Segment struct {
	Ident base.Ident
	// Id is the segment's NodeId, or syntax.DummyNodeId when absent.
	Id              syntax.NodeId
	HasGenericArgs  bool
	HasLifetimeArgs bool
	ArgsSpan        base.Span
}

// SegmentFromIdent returns a segment without NodeId or arguments.
func SegmentFromIdent(id base.Ident) Segment { return Segment{Ident: id} }

// SegmentsFromPath converts an AST path.
func SegmentsFromPath(p *syntax.Path) []Segment {
	out := make([]Segment, len(p.Segments))
	for i := range p.Segments {
		out[i] = segmentFromAST(&p.Segments[i])
	}
	return out
}

func segmentFromAST(s *syntax.PathSegment) Segment {
	seg := Segment{Ident: s.Ident, Id: s.ID}
	if s.Args != nil {
		seg.HasGenericArgs = true
		seg.ArgsSpan = s.Args.ArgsSpan()
		switch a := s.Args.(type) {
		case *syntax.AngleBracketedArgs:
			for _, arg := range a.Args {
				if _, ok := arg.(*syntax.Lifetime); ok {
					seg.HasLifetimeArgs = true
					break
				}
			}
		default:
			seg.HasLifetimeArgs = true
		}
	}
	return seg
}

// PathResultKind is the kind of a [PathResult].
type PathResultKind uint8

const (
	// PathModule: the path resolved to a module (or uniform root).
	PathModule PathResultKind = iota
	// PathNonModule: the path resolved to a non-module, possibly with
	// unresolved trailing segments.
	PathNonModule
	// PathIndeterminate: imports or macros may still change the answer.
	PathIndeterminate
	// PathFailed: the path does not resolve.
	PathFailed
)

// PathResult is the result of resolving a path (rustc PathResult).
type PathResult struct {
	Kind PathResultKind
	// Module is set for PathModule.
	Module ModuleOrUniformRoot
	// Res is set for PathNonModule.
	Res hir.PartialRes
	// Failed fields: the failing segment, whether it was the last one and
	// the module it was looked up in (if any).
	Segment                base.Ident
	IsErrorFromLastSegment bool
	FailedModule           ModuleOrUniformRoot
	HasFailedModule        bool
	Msg                    string
}

// ImplTraitContext says how `impl Trait` is desugared where it appears.
type ImplTraitContext uint8

const (
	ImplTraitExistential ImplTraitContext = iota
	ImplTraitUniversal
	ImplTraitInBinding
)

// InvocationParent is the definition context of a macro invocation (rustc
// InvocationParent).
type InvocationParent struct {
	ParentDef        base.DefId
	ImplTraitContext ImplTraitContext
	InAttr           bool
	// Owner is the NodeId of the enclosing HIR owner; OwnerDef its DefId.
	Owner    syntax.NodeId
	OwnerDef base.DefId
}

// crateShared are the tables of a crate that its lazy bodies extend after
// the crate is frozen, shared by the crate's resolver and its body views
// (all safe for concurrent reads while a body is forced, see defVec).
type crateShared struct {
	hasTyConstParams    defVec[bool]
	globNames           sync.Map // string -> struct{}
	moduleMap           defVec[*Module]
	localMacroMap       defVec[*expand.SyntaxExtension]
	localMacroDefScopes defVec[*Module]
	macroRulesScopes    defVec[*MacroRulesScopeRef]
	expnThatDefined     defVec[base.ExpnId]
	visibilities        defVec[visEntry]
	macroKinds          defVec[hir.MacroKinds]
	unsafeStatics       defVec[bool]
	fieldNames          defVec[[]base.Ident]
	externCrateMap      defVec[crateEntry]
	owners              defVec[*OwnerInfo]
	syntheticMu         sync.Mutex
	lateSynthetic       map[syntheticKey]base.DefId
	late                atomic.Value
	// forceMu serializes the forcing of the crate's lazy bodies.
	forceMu sync.Mutex
	// units are the crate's lazy body units in owner order; unitOf maps a
	// unit's owner to it.
	units  []*BodyUnit
	unitOf defVec[*BodyUnit]
	// bodyAstScopes are the AST-pass expansion scopes created while
	// forcing bodies (ExpnId -> *Module), read by ExpnDefScope.
	bodyAstScopes sync.Map
	// itemCapable is the item-capable macro name set N (nil until
	// computed at the end of the eager phase).
	itemCapable map[string]bool
}

// ExternPreludeEntry is one name of the extern prelude.
type ExternPreludeEntry struct {
	// ItemDecl is the declaration from an `extern crate` item at the crate
	// root; ItemIntroduced is set when the item is not redundant with a
	// flag entry (no flag entry, or a renaming item).
	ItemDecl       *Decl
	ItemSpan       base.Span
	ItemIntroduced bool
	// FlagDecl is the declaration from `--extern` (or the implicit
	// core/std); HasFlag says whether the flag entry exists.
	HasFlag  bool
	FlagDecl *Decl
	// FlagCrate is the crate of FlagDecl, loaded when the flag entry is
	// first used (rustc maybe_process_path_extern).
	FlagCrate base.CrateNum
}

// helperAttr is a derive helper attribute in scope for an expansion.
type helperAttr struct {
	ident base.IdentKey
	span  base.Span
	decl  *Decl
}

// deriveData holds the resolutions of one `#[derive(..)]` container.
type deriveData struct {
	resolutions   []expand.DeriveResolution
	helperAttrs   []helperAttrIdx
	hasDeriveCopy bool
	hasDeriveOrd  bool
}

type helperAttrIdx struct {
	i     int
	ident base.IdentKey
	span  base.Span
}

// UseRes is the per-namespace resolution of a single `use` leaf (rustc
// import_res).
type UseRes = hir.PerNS[hir.Res]

// Resolver is the name resolver of one crate (rustc Resolver).
type Resolver struct {
	// crateShared holds the tables shared by the crate's resolver and the
	// views that force its lazy bodies (bodies.go).
	*crateShared
	// crate is the crate's resolver when r is a body view (nil for the
	// crate's resolver itself); cur the body unit the view expands.
	crate *Resolver
	cur   *BodyUnit
	// parseSess is the crate's parse session; bodies its body expander
	// (nil unless lazy bodies are on).
	parseSess *syntax.ParseSess
	bodies    *expand.BodyExpander
	// lazyBodies is set when the crate is parsed as a skeleton;
	// localMacroDefs are then its macro definitions (for N).
	lazyBodies     bool
	localMacroDefs []localMacroDef
	prog           *Program
	tcx            *middle.Ctxt
	Krate          base.CrateNum
	Crate          *session.Crate
	// AST is the crate's expanded AST (complete once the crate is frozen).
	AST *syntax.Crate

	frozen bool

	// refs are the crates this crate loaded (rustc: the crate's
	// dependencies recorded by CrateLoader), in load order; refSet
	// dedups. Written by the crate's own eager phase only.
	refs   []base.CrateNum
	refSet map[base.CrateNum]bool
	// langCands and diagCands are the `#[lang]`/`#[panic_handler]` and
	// `#[rustc_diagnostic_item]` definitions in def collection order;
	// pathHeadCrates the crates of extern prelude entries named by a path
	// head (see notePathHead). Written by the crate's eager phase only.
	langCands, diagCands []langCandidate
	langAttrs, diagAttrs []attrItem
	pathHeadCrates       []base.CrateNum
	pathHeadSeen         map[base.CrateNum]bool
	// codegenAttrItems are crate_codegen_attr_items in definition order;
	// hasTyConstParams marks (by DefIndex) the definitions declaring a
	// type or const parameter.
	codegenAttrItems []base.DefId
	// linkForeignMods are crate_link_foreign_mods.
	linkForeignMods []middle.LinkForeignMod
	// implDefs are the impls of the crate in definition order.
	implDefs []base.DefId
	// errs are the errors of the crate's eager phase, reported only if the
	// crate ends up loaded.
	errs []pendingError
	// direct marks the crates of refs loaded directly (`extern crate`
	// items, extern prelude paths) rather than injected
	// (compiler_builtins, panic runtime): rustc's ExternCrate.is_direct.
	direct map[base.CrateNum]bool
	// recordGlobs is set for the root crate, whose names used through its
	// own glob imports are collected in globNames (rustc glob_map, the
	// union of its name sets) for trimmed_def_paths.
	recordGlobs bool
	// waitNanos is the time the crate's eager phase spent blocked on
	// loading other crates.
	waitNanos int64

	// GraphRoot is the crate root module.
	GraphRoot *Module
	// emptyModule is a `#[no_implicit_prelude]` module without names used
	// as the def scope of AST passes without module.
	emptyModule *Module
	// Prelude is the module the `#[prelude_import]` glob names.
	Prelude *Module

	externPrelude      map[base.IdentKey]*ExternPreludeEntry
	externPreludeOrder []base.IdentKey

	determinedImports    []*Import
	indeterminateImports []*Import

	// BlockMap maps a Block's NodeId to its anonymous module.
	BlockMap map[syntax.NodeId]*Module
	// localModules lists every module of the crate, blocks included.
	localModules []*Module
	// moduleMap maps a DefIndex of a module-like definition to its module.

	dummyDecl               *Decl
	builtinTypeDecls        map[string]*Decl
	builtinAttrDecls        map[string]*Decl
	registeredAttrTools     map[string]base.Ident
	registeredAttrToolDecls map[base.IdentKey]*Decl
	builtinMacros           map[string]expand.SyntaxExtensionKind

	macroUsePrelude      map[string]*Decl
	macroUsePreludeOrder []string

	dummyExtBang       *expand.SyntaxExtension
	dummyExtDerive     *expand.SyntaxExtension
	nonMacroAttr       *expand.SyntaxExtension
	astTransformScopes map[base.ExpnId]*Module
	procMacroStubs     map[base.DefIndex]bool

	containersDerivingCopy map[base.ExpnId]bool
	containersDerivingOrd  map[base.ExpnId]bool
	invocationParentScopes map[base.ExpnId]ParentScope
	outputMacroRulesScopes map[base.ExpnId]*MacroRulesScopeRef
	helperAttrs            map[base.ExpnId][]helperAttr
	deriveData             map[base.ExpnId]*deriveData
	invocationParents      map[base.ExpnId]InvocationParent

	nextNodeId syntax.NodeId
	// nodeToDef maps NodeIds to DefIndexes (base.InvalidDefIndex when
	// none).
	nodeToDef []base.DefIndex

	implTraitNames map[syntax.NodeId]string
	// expnThatDefined is the expansion each definition was created in.
	// macroKinds are the macro kinds of DefMacro definitions.
	// unsafeStatics marks foreign statics that are not `safe`.
	// fieldNames are the field names of structs, unions and variants.

	// importRes maps a `use` leaf's NodeId to its per-namespace resolution.
	importRes map[syntax.NodeId]UseRes
	// globImportRes maps a glob import's NodeId to the module it imports.
	globImportRes map[syntax.NodeId]hir.Res
	// externCrateMap maps `extern crate` items to the crate they load.
	// ProcMacros are the proc-macro functions in harness order.
	ProcMacros []base.DefId

	globDelegationInvocIds    map[base.ExpnId]bool
	implUnexpandedInvocations map[base.DefIndex]map[base.ExpnId]struct{}
	implBindingKeys           map[base.DefIndex]map[BindingKey]struct{}
	pendingPatTyConsts        []pendingSyntheticConst
	syntheticConsts           map[syntheticKey]base.DefId

	// owners maps an owner DefIndex to its AST node and container.

	crateAttrs crateAttrs
	features   *middle.Features
	// expansionCount counts expanded macro invocations.
	expansionCount int
	// cycles is the active (module, key) resolution stack.
	cycles []cycleKey
	// delayedVisErrors are visibilities that could not be resolved during
	// collection.
	delayedVisErrors []delayedVis
	// placeholderFieldIndices are the field indices of unexpanded field
	// placeholders.
	placeholderFieldIndices map[base.ExpnId]int
	// rootOwner describes the crate root as a HIR owner.
	rootOwner *OwnerInfo
	// syntheticMu guards lateSynthetic, the synthetic constants created by
	// late resolution.
	// late holds the late resolution tables (*lateCrate, owned by late.go).
}

// syntheticKey keys synthetic anon consts created outside the AST walk.
type syntheticKey struct {
	kind uint8
	id   syntax.NodeId
}

type pendingSyntheticConst struct {
	key    syntheticKey
	parent base.DefId
	span   base.Span
	expn   base.ExpnId
}

// crateAttrs are the crate-level attributes resolution cares about.
type crateAttrs struct {
	noStd, noCore, noMain, noImplicitPrelude bool
	// compilerBuiltins, needsPanicRuntime and panicRuntime are the
	// crate-loading markers rustc's CrateLoader reads.
	compilerBuiltins, needsPanicRuntime, panicRuntime bool
	recursionLimit, typeLengthLimit                   int
}

// Program is the resolution state of one whole-program compilation: the
// per-crate resolvers, frozen once their crate's eager phase finished.
type Program struct {
	sess *session.Session
	tcx  *middle.Ctxt
	pool *procmacro.Pool
	// root is the crate being compiled; root_ its resolver once frozen.
	// Upstream crates are reached only through their crate stores
	// (store.go) and their headers.
	root  base.CrateNum
	root_ atomic.Pointer[Resolver]
	// headers are the crate-header facts of the crates whose eager phase
	// finished in this process (the metadata header's dependency list
	// and flags).
	headers []atomic.Pointer[crateHeader]
	// tasks are the once-tasks of the crates' eager phases (eager.go).
	tasks []crateTask
	// sem bounds the number of crate tasks running (not blocked).
	sem   chan struct{}
	wg    sync.WaitGroup
	stats *EagerStats
	// loaded is the set of loaded crates (design §5.1.1), valid once
	// loadedDone is set at the end of the eager phase.
	loaded     []bool
	loadedDone atomic.Bool
	// macros compiles the macros of upstream crates loaded from metadata.
	macros *expand.MacroCache
	// externModules are the upstream modules materialized from crate
	// stores (see externModule).
	externModules sync.Map // base.DefId -> *Module
	langItems     *middle.LangItems
	diagItems     *middle.DiagnosticItems
	itemsOnce     sync.Once
}

// resolverFor returns the frozen resolver of the root crate c.
func (p *Program) resolverFor(c base.CrateNum) *Resolver { return p.rootResolver(c) }

var programs sync.Map // *session.Session -> *Program

// ProgramOf returns the resolution state of the compilation of tcx (nil if
// RunEager has not been called).
func ProgramOf(tcx *middle.Ctxt) *Program {
	if p, ok := programs.Load(tcx.Sess()); ok {
		return p.(*Program)
	}
	return nil
}

// ForCrate returns the frozen resolver of crate c of the compilation of
// tcx: the root crate's, or an upstream crate's in-memory one (nil when it
// was loaded from metadata).
func ForCrate(tcx *middle.Ctxt, c base.CrateNum) *Resolver {
	p := ProgramOf(tcx)
	if p == nil {
		base.Bugf("resolve: no eager resolution for this compilation")
	}
	if c == p.root {
		return p.rootResolver(c)
	}
	return frozenResolver(tcx, c)
}

// crateHeader are the crate-level facts other crates' eager phases and
// session-level providers need (the metadata crate header).
type crateHeader struct {
	// refs are the crates the crate loaded, in load order; direct marks
	// the ones loaded directly (not injected).
	refs   []base.CrateNum
	direct map[base.CrateNum]bool
	// needsPanicRuntime and panicRuntime are `#![needs_panic_runtime]` and
	// `#![panic_runtime]`.
	needsPanicRuntime, panicRuntime bool
	name                            string
}

func (r *Resolver) header() *crateHeader {
	return &crateHeader{refs: r.refs, direct: r.direct, needsPanicRuntime: r.crateAttrs.needsPanicRuntime,
		panicRuntime: r.crateAttrs.panicRuntime, name: r.Crate.Name}
}
