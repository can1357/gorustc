package expand

import (
	"cmd/compile/internal/rust/builtinmac"
	"cmd/compile/internal/rust/session"
	"cmd/compile/internal/rust/syntax"
)

// This file ports the expansion part of rustc_interface's
// `configure_and_expand`.

// Result is the outcome of expanding one crate.
type Result struct {
	// Crate is the fully expanded crate with NodeIds assigned.
	Crate *syntax.Crate
	// PreConfiguredAttrs are the crate attributes after cfg-stripping, as
	// passed to ConfigureAndExpand.
	PreConfiguredAttrs []*syntax.Attribute
	Features           *Features
	RecursionLimit     int
	// NumStandardLibraryImports is the number of items the standard
	// library injection prepended (0 or 2).
	NumStandardLibraryImports int
	// DepInfo lists the files and environment variables the expansion
	// read, for the crate's dep-info file.
	DepInfo session.DepInfo
	// Crate-level flags read from the pre-configured attributes.
	NoStd, NoCore, NoMain, CompilerBuiltins, IsProcMacro bool
	// Bodies expands the crate's lazy bodies; nil if the resolver does
	// not implement [BodyResolver].
	Bodies *BodyExpander
	// PMCache counts the eager phase's expansion cache use.
	PMCache PMCacheStats
}

// CrateAttrs reads the crate-level settings expansion needs from the
// pre-configured crate attributes: enabled features and recursion limit.
func CrateAttrs(preAttrs []*syntax.Attribute) (*Features, int, error) {
	f, err := CollectFeatures(preAttrs)
	if err != nil {
		return nil, 0, err
	}
	lim, err := recursionLimitFromAttrs(preAttrs)
	return f, lim, err
}

// ConfigureAndExpand expands a parsed crate (rustc's `configure_and_expand`
// up to the proc-macro harness): it registers the builtin macros with the
// resolver, injects the standard library prelude, expands every macro,
// and builds the test harness (cfg.ShouldTest) and the proc-macro harness
// (proc-macro crates). preAttrs are the crate attributes returned by
// [PreConfigureAttrs].
func ConfigureAndExpand(cfg Config, krate *syntax.Crate, preAttrs []*syntax.Attribute) (*Result, error) {
	return configureAndExpand(cfg, krate, preAttrs, nil)
}

// configureAndExpand is ConfigureAndExpand; inspect (tests) sees the
// expansion context before expansion starts.
func configureAndExpand(cfg Config, krate *syntax.Crate, preAttrs []*syntax.Attribute, inspect func(*ExtCtxt)) (res *Result, err error) {
	defer catchAbort(&err)
	features, limit, err := CrateAttrs(preAttrs)
	if err != nil {
		return nil, err
	}
	cx := NewExtCtxt(cfg, features, limit)
	// Background module parses must not outlive the expansion.
	defer func() { cx.prefetch.wait() }()
	if inspect != nil {
		inspect(cx)
	}
	for _, name := range builtinmac.Names() {
		b, _ := builtinmac.Lookup(name)
		cfg.Resolver.RegisterBuiltinMacro(name, BuiltinExtKind(b))
	}
	cx.NumStandardLibraryImports = builtinmac.InjectStandardLibraryImports(cx, krate, preAttrs)

	e := &macroExpander{cx: cx, monotonic: true}
	krate = e.expandCrate(krate)

	checkErr(builtinmac.InjectTestHarness(cx, krate, cfg.ShouldTest, cfg.PanicUnwinds))
	isProcMacro := cfg.Crate.IsProcMacro()
	hasDecls := hasProcMacroDecls(krate)
	checkErr(builtinmac.InjectProcMacroHarness(cx, krate, isProcMacro, hasDecls, cfg.ShouldTest))

	return &Result{
		Crate:                     krate,
		PreConfiguredAttrs:        preAttrs,
		Features:                  features,
		RecursionLimit:            limit,
		NumStandardLibraryImports: cx.NumStandardLibraryImports,
		DepInfo:                   cx.DepInfo(),
		NoStd:                     syntax.ContainsAttrName(preAttrs, "no_std"),
		NoCore:                    syntax.ContainsAttrName(preAttrs, "no_core"),
		NoMain:                    syntax.ContainsAttrName(preAttrs, "no_main"),
		CompilerBuiltins:          syntax.ContainsAttrName(preAttrs, "compiler_builtins"),
		IsProcMacro:               isProcMacro,
		Bodies:                    newBodyExpander(cx),
		PMCache:                   cx.PMCache,
	}, nil
}

// hasProcMacroDecls reports whether the crate root has a
// `#[proc_macro_decls]` static (rustc's AST validation result
// `has_proc_macro_decls`).
func hasProcMacroDecls(krate *syntax.Crate) bool {
	for _, it := range krate.Items {
		if syntax.ContainsAttrName(it.Attrs, "rustc_proc_macro_decls") {
			return true
		}
	}
	return false
}
