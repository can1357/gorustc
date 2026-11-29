// Package builtinmac implements rustc's builtin macros: the builtin bang
// macros (`format_args!`, `asm!`, `concat!`, `include!`, ...), the builtin
// attribute macros (`#[derive]`, `#[test]`, `#[global_allocator]`, ...), the
// builtin derives, and the whole-crate injections (standard library prelude,
// test harness, proc-macro harness). It is a port of rustc_builtin_macros
// together with the AST-building helpers of rustc_expand::build and the
// parts of rustc_expand::base they rely on.
//
// The macro expansion driver (invocation collection, macro resolution, the
// fixpoint loop, cfg-stripping, placeholders) lives in package resolve. It
// looks builtins up with [Lookup], gives them an [ExtCtxt] wrapping its
// implementation of [Host], and splices the [MacResult]s and
// [Annotatable]s they return into the AST.
//
// Errors: an expander returns a non-nil error for input rustc rejects
// (`compile_error!`, `env!` of a missing variable, parse errors, ...); the
// driver reports it at its span. [ErrRetry] is not an error but rustc's
// `ExpandResult::Retry`: the invocation is indeterminate and must be retried
// in a later iteration of the fixpoint loop.
package builtinmac

import (
	"fmt"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/session"
	"cmd/compile/internal/rust/syntax"
)

// ErrRetry is returned by an expander whose expansion is indeterminate
// (rustc's ExpandResult::Retry): a macro used in its arguments, a derive
// path or a cfg_accessible path cannot be resolved yet. The driver retries
// the invocation later, or, once nothing else makes progress, in force mode
// (see [Host.ForceMode]).
var ErrRetry error = retryError{}

// retryError is the type of ErrRetry; a zero-size value, so the sentinel
// costs no allocation at package initialization.
type retryError struct{}

func (retryError) Error() string { return "builtin macro expansion is indeterminate; retry" }

// Error is an error rustc would report for invalid macro input.
type Error struct {
	Span base.Span
	Msg  string
}

func (e *Error) Error() string { return e.Msg }

// errorf returns an *Error at sp.
func errorf(sp base.Span, format string, args ...any) error {
	return &Error{Span: sp, Msg: fmt.Sprintf(format, args...)}
}

// Host is what builtin macros need from the expansion driver: the services
// of rustc's ExtCtxt and ResolverExpand that the builtins call. One Host
// value describes the expansion of one invocation (rustc's
// `current_expansion`); it need not be safe for concurrent use.
type Host interface {
	// CurrentExpansion is the expansion being produced (rustc's
	// `current_expansion.id`). Its data (call site, edition, parent) must be
	// set before a builtin runs. For whole-crate passes (prelude injection,
	// harnesses) it is base.RootExpn.
	CurrentExpansion() base.ExpnId

	// Crate is the crate being expanded: cfg set, environment (`env!`),
	// edition, work dir.
	Crate() *session.Crate

	// ParseSess is the parse session for parsing macro arguments and
	// output; its SourceMap holds every loaded file.
	ParseSess() *syntax.ParseSess

	// ModPath is the path of the module the invocation is in, starting with
	// the crate name (rustc's `current_expansion.module.mod_path`).
	ModPath() []base.Ident

	// FileDisplayName is the name rustc uses for f in `file!()`, test
	// descriptors and panic locations: the path as given to rustc (or as
	// derived from it for module files), with `--remap-path-prefix` applied
	// for the macro scope (rustc's
	// `file.name.display(RemapPathScopeComponents::MACRO)`).
	FileDisplayName(f *base.SourceFile) string

	// RootPath is the directory of the crate root file (rustc's
	// `ExtCtxt::root_path`); `#[test]` derives the test type from it.
	RootPath() string

	// ResolvePath resolves a path written in `include!`-family macros
	// invoked at sp: absolute paths are returned unchanged, relative ones
	// are joined to the directory of the file containing
	// sp.SourceCallsite() (rustc's `Session::resolve_path`).
	ResolvePath(path string, sp base.Span) (string, error)

	// LoadSourceFile loads the file at the resolved path into the source
	// map as a source file of the current crate (decoding failures are
	// errors), records it as a dependency of the crate, and returns it.
	// It backs `include!`.
	LoadSourceFile(path string) (*base.SourceFile, error)

	// LoadBinaryFile reads the file at the resolved path, records it as a
	// dependency, and returns its bytes together with the span covering
	// the whole file if it was valid UTF-8 and therefore registered in the
	// source map (rustc's `SourceMap::load_binary_file`), or a dummy span.
	// It backs `include_str!` and `include_bytes!`.
	LoadBinaryFile(path string) ([]byte, base.Span, error)

	// RecordEnvDep records that `env!`/`option_env!` read variable name of
	// the crate's environment (value and whether it was present), for the
	// dep-info rustc writes (`# env-dep:` lines cargo uses to decide
	// rebuilds).
	RecordEnvDep(name, value string, present bool)

	// SetIncludeDir makes `mod foo;` items inside the output of the current
	// `include!` invocation resolve relative to dir with owned directory
	// ownership (rustc sets current_expansion.module.dir_path and
	// dir_ownership; the driver restores them after the fragment).
	SetIncludeDir(dir string)

	// ForceMode reports whether the driver is in force mode: indeterminate
	// resolutions must now be treated as failures instead of retried.
	ForceMode() bool

	// MacroAccessible reports whether the macro path of a nested invocation
	// in the arguments of the current one resolves now (rustc's
	// `macro_accessible(..).is_ok()`); false means indeterminate.
	MacroAccessible(path *syntax.Path) bool

	// FullyExpandFragment expands every macro invocation in frag (eager
	// expansion of builtin macro arguments, and expansion of items
	// synthesized by whole-crate passes when monotonic is set, which also
	// assigns NodeIds). It returns the expanded fragment of the same kind.
	FullyExpandFragment(frag AstFragment, monotonic bool) (AstFragment, error)

	// ParseAstFragment parses ts as macro output in position kind, exactly
	// as the output of a macro_rules macro is parsed (rustc's
	// `ParserAnyMacro::make` / `parse_ast_fragment`). siteSpan is the span
	// of the invocation and armSpan the span of the tokens' origin.
	ParseAstFragment(ts syntax.TokenStream, kind AstFragmentKind, siteSpan, armSpan base.Span) (AstFragment, error)

	// FeatureEnabled reports whether the crate enables
	// `#![feature(name)]`.
	FeatureEnabled(name string) bool

	// AllowInternalUnstable reports whether the macro that produced
	// expansion e carries `#[allow_internal_unstable(feature)]` (rustc's
	// `ExpnData::allow_internal_unstable`).
	AllowInternalUnstable(e base.ExpnId, feature string) bool

	// ShouldTest reports whether the crate is compiled with `--test`
	// (rustc's `ExpansionConfig::should_test`).
	ShouldTest() bool

	// ResolveDerives resolves the paths of the `#[derive(...)]` attribute
	// being expanded (rustc's `ResolverExpand::resolve_derives`). The driver
	// calls derivePaths at most once, the first time, to obtain the
	// resolutions to record; it returns ErrRetry while a path is
	// indeterminate (outside force mode).
	ResolveDerives(derivePaths func() []DeriveResolution) error

	// HasDeriveCopy reports whether the `#[derive(...)]` attribute whose
	// expansion is e (the parent of a derive's own expansion) contains the
	// builtin `Copy` derive.
	HasDeriveCopy(e base.ExpnId) bool

	// HasDeriveOrd reports whether the `#[derive(...)]` attribute whose
	// expansion is e contains the builtin `Ord` derive.
	HasDeriveOrd(e base.ExpnId) bool

	// CfgAccessible resolves the path of `#[cfg_accessible(path)]`; it
	// returns ErrRetry while indeterminate.
	CfgAccessible(path *syntax.Path) (bool, error)

	// CfgEval fully configures a: evaluates every `#[cfg]` and `#[cfg_attr]`
	// inside it, reparsing it from tokens as rustc's `cfg_eval` does.
	CfgEval(a Annotatable) (Annotatable, error)

	// ExpansionForAstPass registers an expansion for a compiler AST pass
	// (rustc's `expansion_for_ast_pass`): pass kind, the features the
	// generated code may use unstably, and the module the generated code
	// is placed in (syntax.DummyNodeId for the crate root).
	ExpansionForAstPass(callSite base.Span, pass base.AstPass, features []string, parentModule syntax.NodeId) base.ExpnId

	// DeclareProcMacro records the NodeId of a proc-macro function in the
	// order the proc-macro harness lists it.
	DeclareProcMacro(id syntax.NodeId)

	// MarkScopeWithCompileError records that the scope of the current
	// invocation contains a `compile_error!`.
	MarkScopeWithCompileError()
}

// DeriveResolution is one path of a `#[derive(...)]` together with the item
// its derive will be applied to (already cfg-evaluated) and whether the
// derive is `derive_const` (rustc's DeriveResolution without the resolved
// extension, which the driver adds).
type DeriveResolution struct {
	Path    syntax.Path
	Item    Annotatable
	IsConst bool
}
