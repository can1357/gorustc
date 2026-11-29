// Package expand is the macro expansion driver: a port of rustc_expand's
// expand.rs, config.rs, module.rs, placeholders.rs, base.rs and
// proc_macro.rs, plus the sequencing of rustc_interface's
// `configure_and_expand`.
//
// For one crate it strips `#[cfg]`-disabled nodes, loads out-of-line
// modules, assigns NodeIds, collects macro invocations, asks the name
// resolver ([Resolver], implemented by package resolve) to resolve their
// paths, and expands them (declarative macros through package mbe,
// builtins through package builtinmac, procedural macros through package
// procmacro) until a fixpoint is reached and no invocation remains.
package expand

import (
	"errors"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/builtinmac"
	"cmd/compile/internal/rust/mbe"
	"cmd/compile/internal/rust/procmacro"
	"cmd/compile/internal/rust/syntax"
)

// ErrIndeterminate is rustc's `Indeterminate`: a resolution cannot be
// decided yet (an import or macro it depends on is still unresolved). The
// expander retries the invocation in a later iteration of the fixpoint
// loop, or forces resolution once nothing else makes progress.
var ErrIndeterminate = errors.New("indeterminate resolution")

// Resolver is rustc's `ResolverExpand`: the services of name resolution the
// expansion driver needs. Package resolve implements it, one value per
// crate. The expander calls it from a single goroutine.
//
// Bookkeeping methods of rustc that only serve diagnostics and lints
// (`record_macro_rule_usage`, `check_unused_macros`,
// `append_stripped_cfg_item`, `registered_lint_tools`,
// `get_proc_macro_quoted_span`) are not part of the interface.
type Resolver interface {
	// NextNodeId returns a fresh NodeId of the crate.
	NextNodeId() syntax.NodeId

	// InvocationParent returns the definition the invocation with
	// expansion id lies in (rustc's `invocation_parent`).
	InvocationParent(id base.ExpnId) base.DefId

	// ResolveDollarCrates resolves the crates `$crate` stands for in the
	// syntax contexts created so far (needed before pretty-printing a
	// fragment, which the token fallback of proc macros does).
	ResolveDollarCrates()

	// DollarCrateName returns the name a `$crate` identifier with span sp
	// prints as (rustc's `SyntaxContext::dollar_crate_name`, set by
	// ResolveDollarCrates): the name of the crate `$crate` resolves to, or
	// `crate` for the local crate (rustc: `kw::Crate` when the crate root
	// module has an empty name). It is used when the AST is pretty-printed
	// (token fallback for proc macros, `-Zunpretty=expanded`).
	DollarCrateName(sp base.Span) string

	// VisitAstFragmentWithPlaceholders integrates an expanded fragment into
	// the module graph: def collection and building the reduced graph for
	// its items, registering the placeholders (one per invocation collected
	// from it, NodeId = the invocation's placeholder id) as invocation
	// sites with expansion expn.
	VisitAstFragmentWithPlaceholders(expn base.ExpnId, frag *AstFragment)

	// RegisterBuiltinMacro registers a builtin macro expander under name;
	// a `#[rustc_builtin_macro]` definition (or `#[rustc_builtin_macro(name)]`)
	// takes its expander from this table (see [CompileDeclarativeMacro]).
	RegisterBuiltinMacro(name string, ext SyntaxExtensionKind)

	// ExpansionForAstPass creates an expansion for a compiler AST pass
	// (standard library imports, test harness, proc-macro harness) with
	// the given unstable features allowed. parentModule is the NodeId of
	// the module the generated code goes into, or syntax.DummyNodeId for
	// the crate root (rustc's `None`).
	ExpansionForAstPass(callSite base.Span, pass base.AstPass, features []string, parentModule syntax.NodeId) base.ExpnId

	// ResolveImports makes as much progress on import resolution as
	// possible.
	ResolveImports()

	// ResolveMacroInvocation resolves the macro path of invoc (bang path,
	// attribute path or derive path) and returns its extension. It also
	// sets the expansion data of invoc.ExpansionData.ID (rustc does this in
	// `resolve_macro_invocation` through `expn_data`/`set_expn_data`,
	// typically with [SyntaxExtension.ExpnData]). eagerExpansionRoot is the
	// expansion whose arguments are being eagerly expanded
	// (base.RootExpn otherwise): invocations inside eager arguments are
	// resolved in its parent scope. It returns ErrIndeterminate when the
	// path cannot be resolved yet; with force set it must return an
	// extension or another error.
	ResolveMacroInvocation(invoc *Invocation, eagerExpansionRoot base.ExpnId, force bool) (*SyntaxExtension, error)

	// HasDeriveCopy reports whether the `#[derive(...)]` with expansion
	// expn contains the builtin `Copy`.
	HasDeriveCopy(expn base.ExpnId) bool

	// HasDeriveOrd reports whether the `#[derive(...)]` with expansion
	// expn contains the builtin `Ord`.
	HasDeriveOrd(expn base.ExpnId) bool

	// ResolveDerives resolves the paths of the `#[derive(...)]` attribute
	// with expansion expn. derivePaths is called once, on the first call
	// for expn, to obtain the paths; the resolver stores the resolutions
	// (with Exts filled) for [Resolver.TakeDeriveResolutions] and records
	// whether builtin `Copy`/`Ord` are among them. It returns
	// ErrIndeterminate while a path is indeterminate and force is unset.
	ResolveDerives(expn base.ExpnId, force bool, derivePaths func() []DeriveResolution) error

	// TakeDeriveResolutions returns the resolutions stored by
	// ResolveDerives for expn and forgets them (ok false if there are
	// none).
	TakeDeriveResolutions(expn base.ExpnId) (res []DeriveResolution, ok bool)

	// CfgAccessible resolves the path of `#[cfg_accessible(path)]` invoked
	// in expansion expn; ErrIndeterminate while undecided.
	CfgAccessible(expn base.ExpnId, path *syntax.Path) (bool, error)

	// MacroAccessible reports whether path resolves to a macro from
	// expansion expn; ErrIndeterminate while undecided.
	MacroAccessible(expn base.ExpnId, path *syntax.Path) (bool, error)

	// DeclareProcMacro records the NodeId of a proc-macro function in the
	// order the proc-macro harness lists it.
	DeclareProcMacro(id syntax.NodeId)

	// RegisteredAttrTools returns the tools registered with
	// `#![register_tool]`/`#![register_attribute_tool]` (rustc's
	// `registered_attr_tools`), keyed by name.
	RegisteredAttrTools() map[string]base.Ident

	// RegisterGlobDelegation marks the invocation with expansion invocID as
	// a glob delegation (`reuse Trait::*`).
	RegisterGlobDelegation(invocID base.ExpnId)

	// GlobDelegationSuffixes returns the names a glob delegation from
	// trait traitDefID into impl implDefID expands to (rustc's
	// `glob_delegation_suffixes`); ErrIndeterminate while undecided.
	GlobDelegationSuffixes(traitDefID, implDefID base.DefId, starSpan base.Span) ([]syntax.DelegationSuffix, error)

	// InsertImplTraitName records, before expansion, the name of the
	// `impl Trait` type with NodeId id (used to name the opaque type).
	InsertImplTraitName(id syntax.NodeId, name string)

	// MarkScopeWithCompileError records that the scope around parentNode
	// contains a `compile_error!`.
	MarkScopeWithCompileError(parentNode syntax.NodeId)
}

// AstFragment is a piece of AST produced by a macro expansion (rustc's
// AstFragment); it is shared with package builtinmac.
type AstFragment = builtinmac.AstFragment

// AstFragmentKind is the position of an invocation (rustc's
// AstFragmentKind).
type AstFragmentKind = builtinmac.AstFragmentKind

// Annotatable is a node an attribute macro or derive is applied to
// (rustc's Annotatable).
type Annotatable = builtinmac.Annotatable

// MacroKinds is the set of ways a macro can be invoked (rustc's
// rustc_hir::def::MacroKinds).
type MacroKinds = mbe.MacroKinds

// The MacroKinds bits.
const (
	MacroKindsBang   = mbe.KindBang
	MacroKindsAttr   = mbe.KindAttr
	MacroKindsDerive = mbe.KindDerive
)

// MacroKindsOf returns the MacroKinds bit of a single macro kind.
func MacroKindsOf(k base.MacroKind) MacroKinds {
	switch k {
	case base.MacroAttr:
		return MacroKindsAttr
	case base.MacroDerive:
		return MacroKindsDerive
	}
	return MacroKindsBang
}

// ExtKindTag discriminates [SyntaxExtensionKind] (rustc's
// SyntaxExtensionKind variants).
type ExtKindTag uint8

const (
	// ExtMacroRules is a declarative macro (`macro_rules!` or `macro`)
	// usable as any of the kinds its rules provide; MacroRules is set.
	ExtMacroRules ExtKindTag = iota
	// ExtBang is a token-based function-like macro: a proc macro
	// (ProcMacro) or a token builtin (Builtin, BuiltinTokenBang).
	ExtBang
	// ExtAstBang is an AST-based function-like macro: a builtin bang macro
	// (Builtin, BuiltinBang).
	ExtAstBang
	// ExtAttr is a token-based attribute macro: a proc macro (ProcMacro)
	// or a token builtin (Builtin, BuiltinTokenAttr).
	ExtAttr
	// ExtAstAttr is an AST-based attribute macro: a builtin (Builtin,
	// BuiltinAttr).
	ExtAstAttr
	// ExtNonMacroAttr is an inert attribute that is kept and marked
	// expanded (`#[default]`, `#[rustfmt::skip]`, derive helpers, ...).
	ExtNonMacroAttr
	// ExtDerive is a token-based derive macro: a proc macro (ProcMacro).
	ExtDerive
	// ExtAstDerive is an AST-based derive: a builtin derive (Builtin,
	// BuiltinDerive).
	ExtAstDerive
	// ExtGlobDelegation is a glob delegation `reuse Trait::*`
	// (GlobDelegation set).
	ExtGlobDelegation
)

// ProcMacro is a procedural macro exported by a proc-macro library loaded
// in the proc-macro server.
type ProcMacro struct {
	Lib  *procmacro.Library
	Name string
	Kind procmacro.MacroKind
}

// GlobDelegation is the expander of a glob delegation (rustc's
// GlobDelegationExpanderImpl).
type GlobDelegation struct {
	TraitDefID base.DefId
	ImplDefID  base.DefId
	StarSpan   base.Span
}

// SyntaxExtensionKind is how a macro is expanded. Exactly the payload
// selected by Tag is set.
type SyntaxExtensionKind struct {
	Tag            ExtKindTag
	MacroRules     *mbe.Macro
	Builtin        *builtinmac.Builtin
	ProcMacro      *ProcMacro
	GlobDelegation *GlobDelegation
}

// BuiltinExtKind returns the extension kind rustc registers for builtin b
// (rustc_builtin_macros' `register_builtin_macros`).
func BuiltinExtKind(b *builtinmac.Builtin) SyntaxExtensionKind {
	k := SyntaxExtensionKind{Builtin: b}
	switch b.Kind {
	case builtinmac.BuiltinBang:
		k.Tag = ExtAstBang
	case builtinmac.BuiltinAttr:
		k.Tag = ExtAstAttr
	case builtinmac.BuiltinTokenAttr:
		k.Tag = ExtAttr
	case builtinmac.BuiltinDerive:
		k.Tag = ExtAstDerive
	case builtinmac.BuiltinTokenBang:
		k.Tag = ExtBang
	default:
		base.Bugf("BuiltinExtKind: builtin %q has kind %d", b.Name, b.Kind)
	}
	return k
}

// ProcMacroExtKind returns the extension kind of proc macro m.
func ProcMacroExtKind(m *ProcMacro) SyntaxExtensionKind {
	k := SyntaxExtensionKind{ProcMacro: m}
	switch m.Kind {
	case procmacro.MacroBang:
		k.Tag = ExtBang
	case procmacro.MacroAttr:
		k.Tag = ExtAttr
	default:
		k.Tag = ExtDerive
	}
	return k
}

// SyntaxExtension is a macro definition in the form ready for expansion
// (rustc's SyntaxExtension; stability, deprecation and diagnostic-only
// properties dropped).
type SyntaxExtension struct {
	Kind SyntaxExtensionKind
	// Span is the span of the macro definition (dummy for synthesized
	// extensions).
	Span base.Span
	// AllowInternalUnstable lists the unstable features treated as stable
	// inside the macro's expansions (nil when none).
	AllowInternalUnstable []string
	// HelperAttrs are the helper attributes the macro registers (derives).
	HelperAttrs []string
	// Edition is the edition of the crate defining the macro.
	Edition base.Edition
	// BuiltinName is the builtin's name for `#[rustc_builtin_macro]`
	// macros, "" otherwise.
	BuiltinName string
	// AllowInternalUnsafe suppresses `unsafe_code` for the expansion.
	AllowInternalUnsafe bool
	// LocalInnerMacros enables the `#[macro_export(local_inner_macros)]`
	// hack.
	LocalInnerMacros bool
	// CollapseDebuginfo collapses debuginfo of the expansion to its call
	// site.
	CollapseDebuginfo bool
}

// DefaultSyntaxExtension is rustc's `SyntaxExtension::default`.
func DefaultSyntaxExtension(kind SyntaxExtensionKind, edition base.Edition) *SyntaxExtension {
	return &SyntaxExtension{Kind: kind, Edition: edition}
}

// NonMacroAttr is rustc's `SyntaxExtension::non_macro_attr`.
func NonMacroAttr(edition base.Edition) *SyntaxExtension {
	return DefaultSyntaxExtension(SyntaxExtensionKind{Tag: ExtNonMacroAttr}, edition)
}

// DummyBang is rustc's `SyntaxExtension::dummy_bang`: the extension of an
// unresolved bang macro in force mode. Expanding it is a bug.
func DummyBang(edition base.Edition) *SyntaxExtension {
	return DefaultSyntaxExtension(SyntaxExtensionKind{Tag: ExtBang}, edition)
}

// DummyDerive is rustc's `SyntaxExtension::dummy_derive`: a derive that
// produces nothing.
func DummyDerive(edition base.Edition) *SyntaxExtension {
	return DefaultSyntaxExtension(SyntaxExtensionKind{Tag: ExtDerive}, edition)
}

// GlobDelegationExt is rustc's `SyntaxExtension::glob_delegation`.
func GlobDelegationExt(traitDefID, implDefID base.DefId, starSpan base.Span, edition base.Edition) *SyntaxExtension {
	return DefaultSyntaxExtension(SyntaxExtensionKind{Tag: ExtGlobDelegation,
		GlobDelegation: &GlobDelegation{TraitDefID: traitDefID, ImplDefID: implDefID, StarSpan: starSpan}}, edition)
}

// MacroKinds returns how the extension can be invoked.
func (e *SyntaxExtension) MacroKinds() MacroKinds {
	switch e.Kind.Tag {
	case ExtBang, ExtAstBang, ExtGlobDelegation:
		return MacroKindsBang
	case ExtAttr, ExtAstAttr, ExtNonMacroAttr:
		return MacroKindsAttr
	case ExtDerive, ExtAstDerive:
		return MacroKindsDerive
	}
	return e.Kind.MacroRules.Kinds()
}

// ExpnData returns the expansion data of an invocation of e (rustc's
// `SyntaxExtension::expn_data`): parent is the expansion containing the
// invocation, descr the macro path as written, kind the invocation kind,
// macroDefID the macro (base.NoDef for none) and parentModule the module
// defining it (base.NoDef for none).
func (e *SyntaxExtension) ExpnData(parent base.ExpnId, callSite base.Span, descr string, kind base.MacroKind, macroDefID, parentModule base.DefId) base.ExpnData {
	return base.ExpnData{
		Kind:             base.MacroExpnKind(kind, descr),
		Parent:           parent,
		CallSite:         callSite,
		DefSite:          e.Span,
		Edition:          e.Edition,
		MacroDefId:       macroDefID,
		ParentModule:     parentModule,
		LocalInnerMacros: e.LocalInnerMacros,
	}
}

// DeriveResolution is one path of a `#[derive(...)]` with the item it
// applies to (cfg-evaluated) and, once resolved, its extension (nil when
// the path did not resolve to a derive).
type DeriveResolution struct {
	Path    syntax.Path
	Item    Annotatable
	Exts    *SyntaxExtension
	IsConst bool
}

// DirOwnershipKind is the tag of a DirOwnership.
type DirOwnershipKind uint8

const (
	// DirOwned: the current module may load child modules from its
	// directory.
	DirOwned DirOwnershipKind = iota
	// DirUnownedViaBlock: the module is inside a block; `mod foo;` is an
	// error unless it has `#[path]`.
	DirUnownedViaBlock
)

// DirOwnership is rustc's module::DirOwnership. For DirOwned, Relative is
// the name of the non-mod.rs file the module lives in (`foo` for `foo.rs`
// declaring `mod bar;` -> `foo/bar.rs`), Name "" when absent.
type DirOwnership struct {
	Kind     DirOwnershipKind
	Relative base.Ident
}

// ModuleData describes the module an invocation lies in (rustc's
// ModuleData).
type ModuleData struct {
	// ModPath is the path of the module from the crate name.
	ModPath []base.Ident
	// FilePathStack are the files loaded by enclosing out-of-line module
	// items, outermost first, to detect circular inclusion.
	FilePathStack []string
	// DirPath is the directory child module files are searched in.
	DirPath string
}

// WithDirPath returns a copy of m with DirPath replaced.
func (m *ModuleData) WithDirPath(dir string) *ModuleData {
	return &ModuleData{ModPath: m.ModPath, FilePathStack: m.FilePathStack, DirPath: dir}
}

// ExpansionData is the context an invocation was collected in (rustc's
// ExpansionData).
type ExpansionData struct {
	// ID is the invocation's expansion (fresh, data set at resolution).
	ID base.ExpnId
	// Depth is the expansion depth, compared with the recursion limit.
	Depth  int
	Module *ModuleData
	// DirOwnership says how `mod foo;` inside the expansion finds files.
	DirOwnership DirOwnership
	// LintNodeId is a node close to the invocation.
	LintNodeId syntax.NodeId
	// IsTrailingMac is set for a macro statement in trailing expression
	// position without semicolon.
	IsTrailingMac bool
}

// InvocationKindTag discriminates [InvocationKind].
type InvocationKindTag uint8

const (
	// InvocBang is `path!(...)`: Mac, Span.
	InvocBang InvocationKindTag = iota
	// InvocAttr is an attribute macro: Attr, Pos, Item, Derives.
	InvocAttr
	// InvocDerive is one derive of a `#[derive]`: Path, IsConst, Item.
	InvocDerive
	// InvocGlobDelegation is `reuse Trait::*` in an impl: AssocItem,
	// OfTrait.
	InvocGlobDelegation
)

// InvocationKind is rustc's InvocationKind. The fields of the variant
// selected by Tag are set.
type InvocationKind struct {
	Tag InvocationKindTag
	// Bang.
	Mac  *syntax.MacCall
	Span base.Span
	// Attr. Pos is the position at which an inert attribute is re-inserted;
	// Derives are the derive paths applied to Item after the attribute,
	// for resolving derive helper attributes.
	Attr    *syntax.Attribute
	Pos     int
	Derives []syntax.Path
	// Attr and Derive.
	Item Annotatable
	// Derive.
	Path    syntax.Path
	IsConst bool
	// GlobDelegation.
	AssocItem *syntax.AssocItem
	OfTrait   bool
}

// Invocation is a macro invocation collected from the AST, waiting to be
// resolved and expanded (rustc's Invocation).
type Invocation struct {
	Kind          InvocationKind
	FragmentKind  AstFragmentKind
	ExpansionData ExpansionData
}

// Span returns the span of the invocation (rustc's `Invocation::span`).
func (i *Invocation) Span() base.Span {
	switch i.Kind.Tag {
	case InvocBang:
		return i.Kind.Span
	case InvocAttr:
		return i.Kind.Attr.Span
	case InvocDerive:
		return i.Kind.Path.Span
	}
	return i.Kind.AssocItem.Span
}

// spanPtr returns the span field Invocation.Span reads.
func (i *Invocation) spanPtr() *base.Span {
	switch i.Kind.Tag {
	case InvocBang:
		return &i.Kind.Span
	case InvocAttr:
		return &i.Kind.Attr.Span
	case InvocDerive:
		return &i.Kind.Path.Span
	}
	return &i.Kind.AssocItem.Span
}

// PlaceholderFromExpnId is the NodeId of the placeholder standing for the
// invocation with expansion id (rustc's `NodeId::placeholder_from_expn_id`):
// the same number. Placeholders are recognized by their shape (a MacCall
// kind or the IsPlaceholder flag), not by their id.
func PlaceholderFromExpnId(id base.ExpnId) syntax.NodeId { return syntax.NodeId(id) }

// PlaceholderToExpnId is the inverse of [PlaceholderFromExpnId].
func PlaceholderToExpnId(id syntax.NodeId) base.ExpnId { return base.ExpnId(id) }

// MacroKind returns the kind of macro the invocation needs.
func (i *Invocation) MacroKind() base.MacroKind {
	switch i.Kind.Tag {
	case InvocAttr:
		return base.MacroAttr
	case InvocDerive:
		return base.MacroDerive
	}
	return base.MacroBang
}
