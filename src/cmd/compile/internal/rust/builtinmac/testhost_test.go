package builtinmac

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/session"
	"cmd/compile/internal/rust/syntax"
)

// testHost is a small fake expansion driver for unit and differential
// tests. It expands nested builtin bang macros (eager expansion of macro
// arguments) by calling the registry directly.
type testHost struct {
	t        testing.TB
	sess     *syntax.ParseSess
	crate    *session.Crate
	expn     base.ExpnId
	modPath  []base.Ident
	features map[string]bool
	// procMacroCrate is `--crate-type proc-macro`.
	procMacroCrate bool
	// shouldTest is the `--test` flag.
	shouldTest bool
	// deriveCopy is what HasDeriveCopy returns.
	deriveCopy bool
	// deriveOrd is what HasDeriveOrd returns.
	deriveOrd bool
	// derives records the resolutions passed to ResolveDerives.
	derives []DeriveResolution
	// declaredProcMacros records DeclareProcMacro calls.
	declaredProcMacros []syntax.NodeId
	// includeDir records SetIncludeDir.
	includeDir string
	// envDeps records the environment variables read.
	envDeps []string
	// depFiles records loaded files.
	depFiles []string
}

// newTestHost returns a host for a crate named "t" of the given edition with
// gorustc's x86_64 linux cfg set and debug_assertions.
func newTestHost(t testing.TB, ed base.Edition) *testHost {
	sm := base.NewSourceMap()
	sess := syntax.NewParseSess(sm)
	sess.DefaultEdition = ed
	cfg := session.NewCfgSet(
		session.Cfg{Name: "unix"},
		session.Cfg{Name: "debug_assertions"},
		session.Cfg{Name: "target_os", Value: "linux", HasValue: true},
		session.Cfg{Name: "target_arch", Value: "x86_64", HasValue: true},
		session.Cfg{Name: "target_pointer_width", Value: "64", HasValue: true},
		session.Cfg{Name: "panic", Value: "abort", HasValue: true},
	)
	wd, _ := os.Getwd()
	c := &session.Crate{Name: "t", Edition: ed, Cfg: cfg, Env: map[string]string{"TEST_VAR": "hello\n\"x\"", "OUT_DIR": filepath.Join(wd, "testdata")},
		WorkDir: wd, RootFile: filepath.Join(wd, "testdata", "lib.rs")}
	return &testHost{t: t, sess: sess, crate: c, modPath: []base.Ident{{Name: "t"}}, features: map[string]bool{}}
}

// addFile registers src as a file of the crate and returns it.
func (h *testHost) addFile(name, src string) *base.SourceFile {
	return h.sess.SourceMap.AddFile(name, []byte(src), 0, h.crate.Edition)
}

// lex lexes src as a fresh file.
func (h *testHost) lex(src string) syntax.TokenStream {
	f := h.addFile("<test>", src)
	ts, err := syntax.LexFile(f)
	if err != nil {
		h.t.Fatalf("lex %q: %v", src, err)
	}
	return ts
}

// enter registers a new expansion of the builtin macro name invoked as
// kind at callSite (core's macros are edition 2024) and makes it current.
func (h *testHost) enter(name string, kind base.MacroKind, callSite base.Span) base.ExpnId {
	d := base.DefaultExpnData(base.MacroExpnKind(kind, name), callSite, base.Edition2024, base.NoDef, base.NoDef)
	d.Parent = h.expn
	h.expn = base.NewExpn(d)
	return h.expn
}

func (h *testHost) cx() *ExtCtxt { return NewExtCtxt(h) }

// expandBang invokes builtin name on args (a call site spanning args) and
// returns the result as a fragment of kind k.
func (h *testHost) expandBang(name string, args syntax.TokenStream, callSite base.Span, k AstFragmentKind) (AstFragment, error) {
	b, ok := Lookup(name)
	if !ok || b.Kind != BuiltinBang {
		h.t.Fatalf("no bang builtin %q", name)
	}
	saved := h.expn
	defer func() { h.expn = saved }()
	h.enter(name, base.MacroBang, callSite)
	r, err := b.Bang(h.cx(), callSite, args)
	if err != nil {
		return AstFragment{}, err
	}
	f, ok, err := r.Make(k)
	if err != nil {
		return AstFragment{}, err
	}
	if !ok {
		return AstFragment{}, errorf(callSite, "macro expansion ignores ... (not a %s)", k.Name())
	}
	return f, nil
}

func (h *testHost) CurrentExpansion() base.ExpnId { return h.expn }
func (h *testHost) Crate() *session.Crate         { return h.crate }
func (h *testHost) ParseSess() *syntax.ParseSess  { return h.sess }
func (h *testHost) ModPath() []base.Ident         { return h.modPath }
func (h *testHost) FileDisplayName(f *base.SourceFile) string {
	if rel, err := filepath.Rel(h.crate.WorkDir, f.Path); err == nil && !strings.HasPrefix(rel, "..") {
		return rel
	}
	return f.Path
}
func (h *testHost) RootPath() string { return filepath.Dir(h.crate.RootFile) }
func (h *testHost) ResolvePath(path string, sp base.Span) (string, error) {
	if filepath.IsAbs(path) {
		return path, nil
	}
	dir := h.crate.WorkDir
	if f := h.sess.SourceMap.File(sp.SourceCallsite().Lo); f != nil && filepath.IsAbs(f.Path) {
		dir = filepath.Dir(f.Path)
	}
	return filepath.Join(dir, path), nil
}
func (h *testHost) LoadSourceFile(path string) (*base.SourceFile, error) {
	h.depFiles = append(h.depFiles, path)
	return h.sess.SourceMap.LoadFile(path, 0, h.crate.Edition)
}
func (h *testHost) LoadBinaryFile(path string) ([]byte, base.Span, error) {
	h.depFiles = append(h.depFiles, path)
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, base.Span{}, err
	}
	f := h.sess.SourceMap.AddFile(path, b, 0, h.crate.Edition)
	return b, base.Span{Lo: f.Start, Hi: f.End()}, nil
}
func (h *testHost) SetIncludeDir(dir string) { h.includeDir = dir }
func (h *testHost) RecordEnvDep(name, value string, present bool) {
	h.envDeps = append(h.envDeps, name)
}
func (h *testHost) ForceMode() bool { return false }
func (h *testHost) MacroAccessible(path *syntax.Path) bool {
	_, ok := Lookup(path.Segments[len(path.Segments)-1].Ident.Name)
	return ok
}

// FullyExpandFragment expands an expression that is itself a call of a
// builtin bang macro (all the eager expansion tests need).
func (h *testHost) FullyExpandFragment(frag AstFragment, monotonic bool) (AstFragment, error) {
	if frag.Kind != FragExpr {
		return frag, nil
	}
	for {
		m, ok := frag.Expr.Kind.(*syntax.MacCall)
		if !ok {
			return frag, nil
		}
		name := m.Path.Segments[len(m.Path.Segments)-1].Ident.Name
		f, err := h.expandBang(name, m.Args.Tokens, m.Span(), FragExpr)
		if err != nil {
			return AstFragment{}, err
		}
		frag = f
	}
}

func (h *testHost) ParseAstFragment(ts syntax.TokenStream, kind AstFragmentKind, siteSpan, armSpan base.Span) (AstFragment, error) {
	p := syntax.NewParser(h.sess, ts)
	f := AstFragment{Kind: kind}
	var err error
	switch kind {
	case FragExpr, FragOptExpr, FragMethodReceiverExpr:
		f.Expr, err = p.ParseExprToEOF()
	case FragTy:
		f.Ty, err = p.ParseTyToEOF()
	case FragPat:
		f.Pat, err = p.ParsePatToEOF()
	case FragStmts:
		f.Stmts, err = p.ParseStmtsToEOF()
	case FragItems:
		f.Items, err = p.ParseItemsToEOF()
	case FragImplItems, FragTraitImplItems:
		f.AssocItems, err = p.ParseImplItemsToEOF()
	case FragTraitItems:
		f.AssocItems, err = p.ParseTraitItemsToEOF()
	case FragForeignItems:
		f.ForeignItems, err = p.ParseForeignItemsToEOF()
	default:
		h.t.Fatalf("testHost.ParseAstFragment: kind %s", kind.Name())
	}
	return f, err
}

func (h *testHost) FeatureEnabled(name string) bool { return h.features[name] }
func (h *testHost) AllowInternalUnstable(e base.ExpnId, feature string) bool {
	return false
}
func (h *testHost) ShouldTest() bool { return h.shouldTest }
func (h *testHost) ResolveDerives(derivePaths func() []DeriveResolution) error {
	h.derives = derivePaths()
	return nil
}
func (h *testHost) HasDeriveCopy(e base.ExpnId) bool { return h.deriveCopy }
func (h *testHost) HasDeriveOrd(e base.ExpnId) bool  { return h.deriveOrd }
func (h *testHost) CfgAccessible(path *syntax.Path) (bool, error) {
	return path.Segments[len(path.Segments)-1].Ident.Name != "missing", nil
}
func (h *testHost) CfgEval(a Annotatable) (Annotatable, error) { return a, nil }
func (h *testHost) ExpansionForAstPass(callSite base.Span, pass base.AstPass, features []string, parentModule syntax.NodeId) base.ExpnId {
	d := base.DefaultExpnData(base.AstPassExpnKind(pass), callSite, h.crate.Edition, base.NoDef, base.NoDef)
	return base.NewExpn(d)
}
func (h *testHost) DeclareProcMacro(id syntax.NodeId) {
	h.declaredProcMacros = append(h.declaredProcMacros, id)
}
func (h *testHost) MarkScopeWithCompileError() {}
