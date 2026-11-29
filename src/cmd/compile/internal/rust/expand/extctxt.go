package expand

import (
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/builtinmac"
	"cmd/compile/internal/rust/mbe"
	"cmd/compile/internal/rust/procmacro"
	"cmd/compile/internal/rust/session"
	"cmd/compile/internal/rust/syntax"
)

// Config describes the expansion of one crate (rustc's ExpansionConfig
// plus the parts of the Session the expander reads).
type Config struct {
	// Sess is the parse session; its SourceMap receives every file loaded
	// during expansion.
	Sess  *syntax.ParseSess
	Crate *session.Crate
	// Resolver is the crate's name resolver.
	Resolver Resolver
	// ShouldTest is rustc's `--test`: keep `#[test]` functions and build
	// the test harness.
	ShouldTest bool
	// PanicUnwinds is `-C panic=unwind` (selects the test runner).
	PanicUnwinds bool
	// ProcMacroSession, if set, runs every proc-macro expansion of the
	// crate in one dedicated server process, in expansion order, so that
	// macros keeping process-global state across invocations (napi-derive)
	// see the crate's invocations as under rustc. nil uses the shared,
	// stateless pool servers.
	ProcMacroSession *procmacro.Session
	// MetavarSpans is the crate's metavariable span table for mbe (nil
	// disables it).
	MetavarSpans *mbe.MetavarSpans
	// ExpansionCache, if set, caches the outputs of pure proc macros
	// across compiles (`-Z gorustc-pm-cache`).
	ExpansionCache ExpansionCache
	// LazyBodies (`-Z gorustc-lazy-bodies`) parses out-of-line module
	// files in skeleton mode: bodies the prescan classifies lazy stay
	// unparsed for [BodyExpander.ExpandBody]. The crate root's parse is
	// the caller's.
	LazyBodies bool
}

// ExtCtxt is the expansion context of one crate (rustc's ExtCtxt). It is
// updated as expansion proceeds and implements builtinmac.Host for the
// builtin macros it runs. It is used from one goroutine.
type ExtCtxt struct {
	Sess     *syntax.ParseSess
	krate    *session.Crate
	Resolver Resolver
	// Features are the crate's `#![feature]`s.
	Features *Features
	// RecursionLimit is `#![recursion_limit]` (default 128).
	RecursionLimit int
	shouldTest     bool
	lazyBodies     bool
	pmCache        ExpansionCache
	// ctxtKeys memoizes ctxtKeyHash.
	ctxtKeys map[base.SyntaxCtxt][16]byte
	// rootPath is the directory of the crate root file.
	rootPath string
	// NumStandardLibraryImports is the number of items the standard
	// library injection prepended to the crate.
	NumStandardLibraryImports int
	// PMCache counts the crate's expansion cache use.
	PMCache PMCacheStats

	current   ExpansionData
	forceMode bool
	// reducedLimit is rustc's reduced_recursion_limit (0: not reduced).
	reducedLimit int
	reduced      bool

	expandedInertAttrs map[syntax.AttrId]struct{}
	strip              stripUnconfigured
	mbeEnv             mbe.Env

	// allowUnstable records allow_internal_unstable of the expansions
	// created for this crate (rustc keeps it in ExpnData).
	allowUnstable map[base.ExpnId][]string

	// files are the files loaded during expansion by local name, and
	// localNames the inverse.
	files      map[string]*base.SourceFile
	localNames map[*base.SourceFile]string
	// srcFiles are the local names of files registered in the source map
	// (rustc's real source files); tracked are rustc's `file_depinfo`.
	srcFiles []string
	tracked  []string
	envDeps  map[string]session.EnvDep
	pmEnv    []procmacro.EnvVar
	// prefetch parses out-of-line module files ahead of expansion (nil
	// until the crate root is expanded).
	prefetch *modPrefetcher
	// parent is the crate's context when this one expands a body unit
	// (read only); nil for the crate's.
	parent *ExtCtxt
	pmSess *procmacro.Session
}

// NewExtCtxt returns the expansion context of a crate. features and
// recursionLimit come from the pre-configured crate attributes (see
// [CrateAttrs]).
func NewExtCtxt(cfg Config, features *Features, recursionLimit int) *ExtCtxt {
	if features == nil {
		features = &Features{enabled: map[string]base.Span{}}
	}
	cx := &ExtCtxt{
		Sess:               cfg.Sess,
		krate:              cfg.Crate,
		Resolver:           cfg.Resolver,
		Features:           features,
		RecursionLimit:     recursionLimit,
		shouldTest:         cfg.ShouldTest,
		lazyBodies:         cfg.LazyBodies,
		pmCache:            cfg.ExpansionCache,
		expandedInertAttrs: make(map[syntax.AttrId]struct{}),
		allowUnstable:      make(map[base.ExpnId][]string),
		files:              make(map[string]*base.SourceFile),
		localNames:         make(map[*base.SourceFile]string),
		envDeps:            make(map[string]session.EnvDep),
	}
	cx.pmSess = cfg.ProcMacroSession
	cx.strip = stripUnconfigured{krate: cfg.Crate, attrIDs: cfg.Sess.AttrIds, sessPars: cfg.Sess}
	cx.mbeEnv = mbe.Env{Sess: cfg.Sess, Crate: cfg.Crate.Num, MetavarSpans: cfg.MetavarSpans}
	cx.current = ExpansionData{ID: base.RootExpn, Module: &ModuleData{},
		DirOwnership: DirOwnership{Kind: DirOwned}, LintNodeId: syntax.CrateNodeId}
	return cx
}

// DepInfo returns the files and environment variables the expansion read,
// as rustc's `write_out_deps` lists them: the crate root, every source
// file the expansion registered (module files, `include!`, UTF-8
// `include_str!`/`include_bytes!` files) in load order, then the tracked
// paths (`include_str!`/`include_bytes!` targets,
// `proc_macro::tracked::path`) not already listed; environment variables
// read by `env!`, `option_env!` and `proc_macro::tracked::env_var`.
func (cx *ExtCtxt) DepInfo() session.DepInfo {
	root := cx.krate.RootFileName
	if root == "" {
		root = cx.krate.RootFile
	}
	seen := make(map[string]bool, len(cx.srcFiles)+len(cx.tracked)+1)
	files := make([]string, 0, len(cx.srcFiles)+len(cx.tracked)+1)
	for _, lists := range [][]string{{root}, cx.srcFiles, cx.tracked} {
		for _, f := range lists {
			if !seen[f] {
				seen[f] = true
				files = append(files, f)
			}
		}
	}
	env := make([]session.EnvDep, 0, len(cx.envDeps))
	for _, v := range cx.envDeps {
		env = append(env, v)
	}
	sort.Slice(env, func(i, j int) bool { return env[i].Name < env[j].Name })
	return session.DepInfo{Files: files, Env: env}
}

// trackFile records a `file_depinfo` entry (local name).
func (cx *ExtCtxt) trackFile(local string) { cx.tracked = append(cx.tracked, local) }

// editionOf is the span-to-edition mapping of the AST printer.
func (cx *ExtCtxt) editionOf(sp base.Span) base.Edition {
	if sp.Ctxt != base.RootCtxt {
		return sp.Edition(cx.Sess.SourceMap)
	}
	if f := cx.Sess.SourceMap.File(sp.Lo); f != nil {
		return f.Edition
	}
	return cx.krate.Edition
}

// expandError carries an expansion error up to the nearest entry point.
type expandError struct{ err error }

// abort stops expansion with err.
func abort(err error) { panic(expandError{err}) }

// catchAbort converts an abort into *err.
func catchAbort(err *error) {
	if r := recover(); r != nil {
		if e, ok := r.(expandError); ok {
			*err = e.err
			return
		}
		panic(r)
	}
}

// checkErr aborts on a non-nil error.
func checkErr(err error) {
	if err != nil {
		abort(err)
	}
}

// --- builtinmac.Host ---

var _ builtinmac.Host = (*ExtCtxt)(nil)

// CurrentExpansion implements builtinmac.Host.
func (cx *ExtCtxt) CurrentExpansion() base.ExpnId { return cx.current.ID }

// Crate implements builtinmac.Host.
func (cx *ExtCtxt) Crate() *session.Crate { return cx.krate }

// ParseSess implements builtinmac.Host.
func (cx *ExtCtxt) ParseSess() *syntax.ParseSess { return cx.Sess }

// ModPath implements builtinmac.Host.
func (cx *ExtCtxt) ModPath() []base.Ident { return cx.current.Module.ModPath }

// FileDisplayName implements builtinmac.Host: the name the file was
// registered under (rustc's `RealFileName::path(MACRO)`).
func (cx *ExtCtxt) FileDisplayName(f *base.SourceFile) string { return f.Name }

// RootPath implements builtinmac.Host.
func (cx *ExtCtxt) RootPath() string { return cx.rootPath }

// registerFile records a file the expansion loaded under local name local.
func (cx *ExtCtxt) registerFile(local string, f *base.SourceFile) {
	cx.files[local] = f
	cx.localNames[f] = local
	cx.srcFiles = append(cx.srcFiles, local)
}

// localName returns the local (unremapped, as-given) name of f: the
// crate root's command-line spelling, the name a module or include file
// was loaded under, or f.Path for files of other crates.
func (cx *ExtCtxt) localName(f *base.SourceFile) string {
	if n, ok := cx.localNames[f]; ok {
		return n
	}
	if cx.parent != nil {
		return cx.parent.localName(f)
	}
	if f.Path == cx.krate.RootFile && cx.krate.RootFileName != "" {
		return cx.krate.RootFileName
	}
	return f.Path
}

// ResolvePath implements builtinmac.Host (rustc's `Session::resolve_path`):
// a relative path is joined onto the directory of the local name of the
// file containing the call site.
func (cx *ExtCtxt) ResolvePath(path string, sp base.Span) (string, error) {
	if filepath.IsAbs(path) {
		return path, nil
	}
	callsite := sp.SourceCallsite()
	f := cx.Sess.SourceMap.File(callsite.Lo)
	if f == nil || strings.HasPrefix(f.Path, "<") {
		return "", errorf(sp, "cannot resolve relative path in non-file source")
	}
	return joinPath(parentPath(cx.localName(f)), path), nil
}

// LoadSourceFile implements builtinmac.Host. path is a local name as
// returned by ResolvePath.
func (cx *ExtCtxt) LoadSourceFile(path string) (*base.SourceFile, error) {
	if f, ok := cx.files[path]; ok {
		return f, nil
	}
	io := cx.ioPath(path)
	src, err := os.ReadFile(io)
	if err != nil {
		return nil, err
	}
	if !utf8.Valid(src) {
		return nil, errors.New("stream did not contain valid UTF-8")
	}
	f := cx.Sess.SourceMap.AddNamedFile(cx.displayName(path), io, src, cx.krate.Num, cx.krate.Edition)
	cx.registerFile(path, f)
	return f, nil
}

// LoadBinaryFile implements builtinmac.Host.
func (cx *ExtCtxt) LoadBinaryFile(path string) ([]byte, base.Span, error) {
	if f, ok := cx.files[path]; ok {
		cx.trackFile(path)
		return f.Src, base.Span{Lo: f.Start, Hi: f.End()}, nil
	}
	io := cx.ioPath(path)
	src, err := os.ReadFile(io)
	if err != nil {
		return nil, base.Span{}, err
	}
	cx.trackFile(path)
	if !utf8.Valid(src) {
		return src, base.Span{}, nil
	}
	f := cx.Sess.SourceMap.AddNamedFile(cx.displayName(path), io, src, cx.krate.Num, cx.krate.Edition)
	cx.registerFile(path, f)
	return src, base.Span{Lo: f.Start, Hi: f.End()}, nil
}

// RecordEnvDep implements builtinmac.Host.
func (cx *ExtCtxt) RecordEnvDep(name, value string, present bool) {
	cx.envDeps[name] = session.EnvDep{Name: name, Value: value, Set: present}
}

// SetIncludeDir implements builtinmac.Host.
func (cx *ExtCtxt) SetIncludeDir(dir string) {
	cx.current.Module = cx.current.Module.WithDirPath(dir)
	cx.current.DirOwnership = DirOwnership{Kind: DirOwned}
}

// ForceMode implements builtinmac.Host.
func (cx *ExtCtxt) ForceMode() bool { return cx.forceMode }

// MacroAccessible implements builtinmac.Host.
func (cx *ExtCtxt) MacroAccessible(path *syntax.Path) bool {
	_, err := cx.Resolver.MacroAccessible(cx.current.ID, path)
	return !errors.Is(err, ErrIndeterminate)
}

// FullyExpandFragment implements builtinmac.Host.
func (cx *ExtCtxt) FullyExpandFragment(frag AstFragment, monotonic bool) (out AstFragment, err error) {
	defer catchAbort(&err)
	e := &macroExpander{cx: cx, monotonic: monotonic}
	return e.fullyExpandFragment(frag), nil
}

// ParseAstFragment implements builtinmac.Host.
func (cx *ExtCtxt) ParseAstFragment(ts syntax.TokenStream, kind AstFragmentKind, siteSpan, armSpan base.Span) (AstFragment, error) {
	return cx.parserAnyMacroMake(ts, kind, siteSpan)
}

// FeatureEnabled implements builtinmac.Host.
func (cx *ExtCtxt) FeatureEnabled(name string) bool { return cx.Features.Enabled(name) }

// AllowInternalUnstable implements builtinmac.Host.
func (cx *ExtCtxt) AllowInternalUnstable(e base.ExpnId, feature string) bool {
	for _, f := range cx.allowUnstable[e] {
		if f == feature {
			return true
		}
	}
	return cx.parent != nil && cx.parent.AllowInternalUnstable(e, feature)
}

// AllowsUnstable reports whether code with span sp may use the unstable
// feature (rustc's `Span::allows_unstable`).
func (cx *ExtCtxt) AllowsUnstable(sp base.Span, feature string) bool {
	if sp.Ctxt == base.RootCtxt {
		return false
	}
	return cx.AllowInternalUnstable(sp.Ctxt.OuterExpn(), feature)
}

// ShouldTest implements builtinmac.Host.
func (cx *ExtCtxt) ShouldTest() bool { return cx.shouldTest }

// ResolveDerives implements builtinmac.Host.
func (cx *ExtCtxt) ResolveDerives(derivePaths func() []builtinmac.DeriveResolution) error {
	err := cx.Resolver.ResolveDerives(cx.current.ID, cx.forceMode, func() []DeriveResolution {
		in := derivePaths()
		out := make([]DeriveResolution, len(in))
		for i := range in {
			out[i] = DeriveResolution{Path: in[i].Path, Item: in[i].Item, IsConst: in[i].IsConst}
		}
		return out
	})
	if errors.Is(err, ErrIndeterminate) {
		return builtinmac.ErrRetry
	}
	return err
}

// HasDeriveCopy implements builtinmac.Host.
func (cx *ExtCtxt) HasDeriveCopy(e base.ExpnId) bool { return cx.Resolver.HasDeriveCopy(e) }

// HasDeriveOrd implements builtinmac.Host.
func (cx *ExtCtxt) HasDeriveOrd(e base.ExpnId) bool { return cx.Resolver.HasDeriveOrd(e) }

// CfgAccessible implements builtinmac.Host.
func (cx *ExtCtxt) CfgAccessible(path *syntax.Path) (bool, error) {
	ok, err := cx.Resolver.CfgAccessible(cx.current.ID, path)
	if errors.Is(err, ErrIndeterminate) {
		return false, builtinmac.ErrRetry
	}
	return ok, err
}

// CfgEval implements builtinmac.Host.
func (cx *ExtCtxt) CfgEval(a Annotatable) (out Annotatable, err error) {
	defer catchAbort(&err)
	return cx.cfgEval(a), nil
}

// ExpansionForAstPass implements builtinmac.Host.
func (cx *ExtCtxt) ExpansionForAstPass(callSite base.Span, pass base.AstPass, features []string, parentModule syntax.NodeId) base.ExpnId {
	e := cx.Resolver.ExpansionForAstPass(callSite, pass, features, parentModule)
	if len(features) > 0 {
		cx.allowUnstable[e] = features
	}
	return e
}

// DeclareProcMacro implements builtinmac.Host.
func (cx *ExtCtxt) DeclareProcMacro(id syntax.NodeId) { cx.Resolver.DeclareProcMacro(id) }

// MarkScopeWithCompileError implements builtinmac.Host.
func (cx *ExtCtxt) MarkScopeWithCompileError() {
	cx.Resolver.MarkScopeWithCompileError(cx.current.LintNodeId)
}

// recursionLimitFromAttrs is rustc's `get_recursion_limit`: the value of
// `#![recursion_limit = "N"]`, 128 by default.
func recursionLimitFromAttrs(attrs []*syntax.Attribute) (int, error) {
	for _, a := range attrs {
		if a.Kind != syntax.AttrNormal || !a.HasName("recursion_limit") {
			continue
		}
		v, ok := a.ValueStr()
		if !ok {
			return 0, errorf(a.Span, "malformed `recursion_limit` attribute input")
		}
		n, err := strconv.ParseUint(v, 10, 63)
		if err != nil {
			return 0, errorf(a.Span, "`recursion_limit` must be a non-negative integer")
		}
		return int(n), nil
	}
	return 128, nil
}
