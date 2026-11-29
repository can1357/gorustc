package expand

import (
	"fmt"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/builtinmac"
	"cmd/compile/internal/rust/mbe"
	"cmd/compile/internal/rust/session"
	"cmd/compile/internal/rust/syntax"
)

// This file expands lazy function bodies (frontend-design §2.A, F1b).
// The crate's eager phase leaves bodies the prescan classified lazy
// unparsed; when a query needs such a body, the resolver parses it and
// expands it here as a *body unit*: one fixpoint over the body's
// invocations, against the parent scope its owner had at the end of the
// eager phase, through a per-unit resolver view. Body units share only
// read-only crate state, so they can be expanded in parallel (F5).

// MacroRulesScope is the resolver's textual macro_rules scope at a
// position (resolve's *MacroRulesScopeRef); expand only carries it.
type MacroRulesScope interface{ MacroRulesScopeMarker() }

// ParentScopeData is the expansion context of a lazy body's owner, as the
// resolver recorded it at the end of the eager phase.
type ParentScopeData struct {
	// Module is the module containing the owner. Only ModPath matters
	// (`module_path!`): `mod x;` and `include!` make a body eager.
	Module ModuleData
	// DirOwnership is the owner's.
	DirOwnership DirOwnership
	// Expansion is the expansion that produced the owner (RootExpn for
	// items written in source).
	Expansion base.ExpnId
	// LintNodeId is the owner's node.
	LintNodeId syntax.NodeId
	// MacroRules is the textual macro_rules scope at the owner.
	MacroRules MacroRulesScope
}

// BodyResolver is implemented by a Resolver that can expand body units.
type BodyResolver interface {
	// EnterBody returns the resolver of one body unit of owner: NodeIds
	// from the unit's id space, definitions and invocation parents
	// rooted at ps. The first VisitAstFragmentWithPlaceholders call on it
	// (expansion ps.Expansion, an expression fragment holding the body
	// block) is the body root. Views of different units share no mutable
	// state.
	EnterBody(owner base.DefId, ps ParentScopeData) Resolver
}

// BodyExpansionError reports that a lazily expanded body had an effect
// outside itself (an impl, an item-level attribute, a module, an
// exported macro, a file or environment read): the prescan should have
// classified it eager. It is a compiler bug, not a user error.
type BodyExpansionError struct {
	Owner base.DefId
	Span  base.Span
	// What describes the effect.
	What string
}

func (e *BodyExpansionError) Error() string {
	return fmt.Sprintf("lazy body of %v: %s (prescan missed an eager channel)", e.Owner, e.What)
}

// BodyExpanderState is the crate-level expansion state body units read;
// it is all F2 needs to persist to expand bodies without an eager phase.
type BodyExpanderState struct {
	Features       *Features
	RecursionLimit int
	// RootPath is the directory of the crate root (local name).
	RootPath string
	// AllowInternalUnstable lists allow_internal_unstable of the
	// expansions created by the eager phase.
	AllowInternalUnstable map[base.ExpnId][]string
}

// BodyExpander expands the lazy bodies of one crate. Its methods may be
// called from several goroutines.
type BodyExpander struct {
	resolver BodyResolver
	// crate is the crate's expansion context at the end of the eager
	// phase; it is only read.
	crate *ExtCtxt
}

// newBodyExpander returns the body expander of the crate expanded by cx,
// nil if the resolver cannot expand body units.
func newBodyExpander(cx *ExtCtxt) *BodyExpander {
	br, ok := cx.Resolver.(BodyResolver)
	if !ok {
		return nil
	}
	return &BodyExpander{resolver: br, crate: cx}
}

// State returns the crate-level state the expander reads.
func (bx *BodyExpander) State() BodyExpanderState {
	cx := bx.crate
	return BodyExpanderState{Features: cx.Features, RecursionLimit: cx.RecursionLimit,
		RootPath: cx.rootPath, AllowInternalUnstable: cx.allowUnstable}
}

// ExpandBody expands every macro invocation in the freshly parsed body b
// of owner and assigns its NodeIds, through the resolver's unit view for
// (owner, ps).
//
// A lazy body (eager false) must have no effect outside itself: ExpandBody
// returns *BodyExpansionError if its expansion produced one. Lazy calls
// may run in parallel.
//
// An eager body (eager true: eager only through an item-capable macro
// name, forced at the end of the skeleton phase) may have such effects;
// the files and environment variables it read and the
// allow_internal_unstable of its expansions join the crate's, so eager
// calls must not run concurrently with any other ExpandBody call.
func (bx *BodyExpander) ExpandBody(owner base.DefId, ps ParentScopeData, b *syntax.Block, eager bool) (*syntax.Block, error) {
	wrap := &syntax.Expr{Kind: &syntax.ExprBlock{Block: b}, Span: b.Span}
	e, err := bx.ExpandBodyExpr(owner, ps, wrap, eager)
	if err != nil {
		return nil, err
	}
	eb, ok := e.Kind.(*syntax.ExprBlock)
	if !ok {
		base.Bugf("body block of %v expanded to %T", owner, e.Kind)
	}
	return eb.Block, nil
}

// ExpandBodyExpr is [BodyExpander.ExpandBody] for a const/static
// initializer ((*syntax.LazyBody).ParseExpr); the expression itself takes
// the unit's first NodeId.
func (bx *BodyExpander) ExpandBodyExpr(owner base.DefId, ps ParentScopeData, x *syntax.Expr, eager bool) (out *syntax.Expr, err error) {
	defer catchAbort(&err)
	cx := bx.unitCtxt(bx.resolver.EnterBody(owner, ps), ps)
	e := &macroExpander{cx: cx, monotonic: true}
	f := e.fullyExpandFragment(AstFragment{Kind: builtinmac.FragExpr, Expr: x})
	out = f.Expr
	if eager {
		bx.crate.absorb(cx)
		return out, nil
	}
	v := &bodyEffectVisitor{}
	v.VisitExpr(v, out)
	if berr := checkBodyEffects(cx, owner, out.Span, v); berr != nil {
		return nil, berr
	}
	return out, nil
}

// DepInfo is the crate's dep-info including what eager bodies read (see
// [ExtCtxt.DepInfo]).
func (bx *BodyExpander) DepInfo() session.DepInfo { return bx.crate.DepInfo() }

// absorb adds what the body unit context u read and recorded to the
// crate's context cx.
func (cx *ExtCtxt) absorb(u *ExtCtxt) {
	for _, local := range u.srcFiles {
		if _, ok := cx.files[local]; !ok {
			cx.registerFile(local, u.files[local])
		}
	}
	cx.tracked = append(cx.tracked, u.tracked...)
	for k, v := range u.envDeps {
		cx.envDeps[k] = v
	}
	for k, v := range u.allowUnstable {
		cx.allowUnstable[k] = v
	}
}

// unitCtxt returns a fresh expansion context for one body unit: crate
// state is shared read-only, everything expansion writes is the unit's.
func (bx *BodyExpander) unitCtxt(r Resolver, ps ParentScopeData) *ExtCtxt {
	parent := bx.crate
	cx := NewExtCtxt(Config{Sess: parent.Sess, Crate: parent.krate, Resolver: r, ShouldTest: parent.shouldTest,
		ProcMacroSession: parent.pmSess, MetavarSpans: parent.mbeEnv.MetavarSpans,
		ExpansionCache: parent.pmCache, LazyBodies: parent.lazyBodies}, parent.Features, parent.RecursionLimit)
	cx.parent = parent
	cx.rootPath = parent.rootPath
	cx.NumStandardLibraryImports = parent.NumStandardLibraryImports
	cx.pmEnv = parent.pmEnv
	mod := ps.Module
	cx.current = ExpansionData{ID: ps.Expansion, Depth: expnDepth(ps.Expansion), Module: &mod,
		DirOwnership: ps.DirOwnership, LintNodeId: ps.LintNodeId}
	return cx
}

// expnDepth is the expansion depth of invocations collected in e's
// output minus one: the length of e's parent chain.
func expnDepth(e base.ExpnId) int {
	d := 0
	for !e.IsRoot() {
		d++
		e = e.ExpnData().Parent
	}
	return d
}

// checkBodyEffects is the dynamic check that the expanded body of owner
// has no effect outside itself; v has visited the expanded body.
func checkBodyEffects(cx *ExtCtxt, owner base.DefId, sp base.Span, v *bodyEffectVisitor) *BodyExpansionError {
	if len(cx.srcFiles) > 0 || len(cx.tracked) > 0 {
		return &BodyExpansionError{Owner: owner, Span: sp, What: "read a file"}
	}
	if len(cx.envDeps) > 0 {
		return &BodyExpansionError{Owner: owner, Span: sp, What: "read an environment variable"}
	}
	if v.what != "" {
		return &BodyExpansionError{Owner: owner, Span: v.span, What: v.what}
	}
	return nil
}

// bodyEffectVisitor finds the first item or attribute of a body that the
// prescan keeps eager (frontend-design §2.A channels 1-5, 8).
type bodyEffectVisitor struct {
	syntax.DefaultVisitor
	what string
	span base.Span
}

func (v *bodyEffectVisitor) found(what string, sp base.Span) {
	if v.what == "" {
		v.what, v.span = what, sp
	}
}

func (v *bodyEffectVisitor) VisitItem(vv syntax.Visitor, it *syntax.Item) {
	switch it.Kind.(type) {
	case *syntax.Impl:
		v.found("produced an impl", it.Span)
	case *syntax.ItemMod:
		v.found("produced a module", it.Span)
	case *syntax.ItemExternCrate:
		v.found("produced an extern crate", it.Span)
	case *syntax.ForeignMod:
		v.found("produced an extern block", it.Span)
	case *syntax.InlineAsm:
		v.found("produced global_asm", it.Span)
	}
	if v.what == "" {
		syntax.WalkItem(vv, it)
	}
}

func (v *bodyEffectVisitor) VisitAttribute(vv syntax.Visitor, a *syntax.Attribute) {
	if a.Kind != syntax.AttrNormal {
		return
	}
	if path := a.AttrPath(); len(path) > 0 && !syntax.IsInertAttr(path[0]) {
		v.found("has attribute #["+path[0]+"]", a.Span)
	}
}

// ItemCapable reports whether the macro m can give a body invoking it an
// effect outside the body (frontend-design §2.A channel 6): its rules,
// scanned like a body, would make a body eager, invoke a macro through a
// metavariable, or invoke a macro whose name is item-capable (n, the
// crate's set N, or a builtin). The whole rule text is scanned, matchers
// included, which can only over-approximate.
func ItemCapable(m *mbe.Macro, n func(name string) bool) bool {
	return ItemCapableTokens(m.Def().Body, n)
}

// ItemCapableTokens is [ItemCapable] for the rule tokens of a macro
// definition (mbe.Def.Body, middle.MacroDefData.Body).
func ItemCapableTokens(body syntax.TokenStream, n func(name string) bool) bool {
	p := syntax.ScanTokens(body, nil)
	if p.Class == syntax.BodyEager || p.MetaBang {
		return true
	}
	for _, b := range p.Bang {
		if IsItemCapableBuiltin(b) || n(b) {
			return true
		}
	}
	return false
}

// IsItemCapableBuiltin reports whether the builtin macro name can give a
// body an effect outside itself: produce items (`include!`, `global_asm!`)
// or read files or the environment (dep-info). Attribute-like builtins
// (derive, test, global_allocator, ...) are attributes, which the prescan
// treats as eager anyway; they are included for callers that check names
// regardless of position.
func IsItemCapableBuiltin(name string) bool {
	switch name {
	case "include", "include_str", "include_bytes", "global_asm", "env", "option_env",
		"alloc_error_handler", "autodiff_forward", "autodiff_reverse", "bench", "cfg_accessible", "cfg_eval",
		"define_opaque", "derive", "derive_const", "eii", "eii_declaration", "eii_shared_macro",
		"global_allocator", "offload_kernel", "rustdoc_skip_body", "test", "test_case", "unsafe_eii":
		return true
	}
	return false
}
