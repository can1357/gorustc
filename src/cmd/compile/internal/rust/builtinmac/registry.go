package builtinmac

import (
	"sync"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/syntax"
)

// BuiltinKind says how a builtin macro is invoked and what its expander
// function looks like (rustc's SyntaxExtensionKind variants used by
// builtins).
type BuiltinKind uint8

const (
	// BuiltinBang is a function-like macro taking tokens and producing AST
	// (rustc's AstBang); see [BangExpander].
	BuiltinBang BuiltinKind = iota
	// BuiltinAttr is an attribute macro on AST (rustc's AstAttr); see
	// [AttrExpander].
	BuiltinAttr
	// BuiltinTokenAttr is an attribute macro on tokens (rustc's Attr, used
	// by the contract attributes); see [TokenAttrExpander].
	BuiltinTokenAttr
	// BuiltinDerive is a derive macro (rustc's AstDerive); see
	// [AttrExpander]. Its result is appended after the annotated item.
	BuiltinDerive
	// BuiltinTokenBang is a function-like macro on tokens (rustc's Bang,
	// only `proc_macro::quote!`); see [TokenBangExpander].
	BuiltinTokenBang
)

// BangExpander expands a function-like builtin invoked at span with
// argument tokens ts (rustc's MacroExpanderFn). It returns ErrRetry when
// indeterminate.
type BangExpander func(cx *ExtCtxt, span base.Span, ts syntax.TokenStream) (MacResult, error)

// AttrExpander expands a builtin attribute macro or derive (rustc's
// MultiItemModifier). span is the attribute's (or derive path's) span,
// meta the attribute as a meta item, item the annotated node; isDeriveConst
// tells a derive whether it comes from `#[derive_const]`. Attribute macros
// return the replacement nodes; derives return the nodes to append. On
// ErrRetry the item is left unchanged and the invocation retried.
type AttrExpander func(cx *ExtCtxt, span base.Span, meta *syntax.MetaItem, item Annotatable, isDeriveConst bool) ([]Annotatable, error)

// TokenAttrExpander expands a token-based attribute macro (rustc's
// AttrProcMacro): the attribute's argument tokens and the annotated item's
// tokens in, replacement tokens out.
type TokenAttrExpander func(cx *ExtCtxt, span base.Span, annotation, annotated syntax.TokenStream) (syntax.TokenStream, error)

// TokenBangExpander expands a token-based function-like macro (rustc's
// BangProcMacro).
type TokenBangExpander func(cx *ExtCtxt, span base.Span, ts syntax.TokenStream) (syntax.TokenStream, error)

// Builtin is one builtin macro. Exactly the expander matching Kind is set.
type Builtin struct {
	Name      string
	Kind      BuiltinKind
	Bang      BangExpander
	Attr      AttrExpander
	TokenAttr TokenAttrExpander
	TokenBang TokenBangExpander
}

// MacroKind returns how the builtin is invoked.
func (b *Builtin) MacroKind() base.MacroKind {
	switch b.Kind {
	case BuiltinAttr, BuiltinTokenAttr:
		return base.MacroAttr
	case BuiltinDerive:
		return base.MacroDerive
	}
	return base.MacroBang
}

// Lookup returns the builtin registered under name, the argument of
// `#[rustc_builtin_macro(name)]` (or the macro's own name when the attribute
// has no argument), as rustc's `register_builtin_macros` registers them.
func Lookup(name string) (*Builtin, bool) {
	b, ok := registry()[name]
	return b, ok
}

// Names returns the names of all registered builtins.
func Names() []string {
	r := registry()
	out := make([]string, 0, len(r))
	for n := range r {
		out = append(out, n)
	}
	return out
}

// registryMap is built on first use (no package initialization work) and
// never modified afterwards.
var (
	registryOnce sync.Once
	registryMap  map[string]*Builtin
)

// registry returns the builtin table, building it on first use.
func registry() map[string]*Builtin {
	registryOnce.Do(func() { registryMap = buildRegistry() })
	return registryMap
}

func buildRegistry() map[string]*Builtin {
	m := make(map[string]*Builtin)
	add := func(b *Builtin) {
		if _, dup := m[b.Name]; dup {
			base.Bugf("builtin macro %q registered twice", b.Name)
		}
		m[b.Name] = b
	}
	bang := func(name string, f BangExpander) { add(&Builtin{Name: name, Kind: BuiltinBang, Bang: f}) }
	attr := func(name string, f AttrExpander) { add(&Builtin{Name: name, Kind: BuiltinAttr, Attr: f}) }

	bang("cfg", expandCfg)
	bang("cfg_select", expandCfgSelect)
	bang("column", expandColumn)
	bang("compile_error", expandCompileError)
	bang("concat", expandConcat)
	bang("concat_bytes", expandConcatBytes)
	bang("core_panic", expandPanic)
	bang("env", expandEnv)
	bang("file", expandFile)
	bang("gca", expandGca)
	bang("include", expandInclude)
	bang("include_bytes", expandIncludeBytes)
	bang("include_str", expandIncludeStr)
	bang("iter", expandIter)
	bang("line", expandLine)
	bang("log_syntax", expandLogSyntax)
	bang("module_path", expandModulePath)
	bang("option_env", expandOptionEnv)
	bang("pattern_type", expandPatternType)
	bang("std_panic", expandPanic)
	bang("stringify", expandStringify)
	bang("test_binder_constraints", expandTestBinderConstraints)
	bang("trace_macros", expandTraceMacros)
	bang("unreachable", expandUnreachable)
	bang("view_type", expandViewType)

	attr("alloc_error_handler", expandAllocErrorHandler)
	attr("autodiff_forward", expandAutodiff)
	attr("autodiff_reverse", expandAutodiff)
	attr("bench", expandBench)
	attr("cfg_accessible", expandCfgAccessible)
	attr("cfg_eval", expandCfgEval)
	attr("define_opaque", expandDefineOpaque)
	attr("derive", deriveExpander(false))
	attr("derive_const", deriveExpander(true))
	attr("eii", expandEiiAttr(false))
	attr("eii_declaration", expandEiiDeclaration)
	attr("eii_shared_macro", expandEiiSharedMacro)
	attr("global_allocator", expandGlobalAllocator)
	attr("offload_kernel", expandOffloadKernel)
	attr("rustdoc_skip_body", expandRustdocSkipBody)
	attr("test", expandTest)
	attr("test_case", expandTestCase)
	attr("unsafe_eii", expandEiiAttr(true))

	add(&Builtin{Name: "quote", Kind: BuiltinTokenBang, TokenBang: expandQuote})
	add(&Builtin{Name: "contracts_requires", Kind: BuiltinTokenAttr, TokenAttr: expandContractsRequires})
	add(&Builtin{Name: "contracts_ensures", Kind: BuiltinTokenAttr, TokenAttr: expandContractsEnsures})

	for _, b := range formatAsmBuiltins() {
		add(b)
	}
	for _, b := range derivingBuiltins() {
		add(b)
	}
	return m
}
