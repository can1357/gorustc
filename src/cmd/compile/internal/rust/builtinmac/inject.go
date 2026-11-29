package builtinmac

import (
	"sort"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/syntax"
)

// This file ports the whole-crate injections the driver runs:
// standard_library_imports.rs, test_harness.rs and proc_macro_harness.rs.

// InjectStandardLibraryImports inserts `extern crate std;` (or `core` under
// `#![no_std]`) and `#[prelude_import] use std::prelude::rust_20xx::*;` at
// the start of the crate, unless `#![no_core]`. preConfiguredAttrs are the
// crate attributes after cfg-stripping. It returns the number of items
// inserted (rustc's `num_standard_library_imports`).
func InjectStandardLibraryImports(h Host, krate *syntax.Crate, preConfiguredAttrs []*syntax.Attribute) int {
	var name string
	switch {
	case syntax.ContainsAttrName(preConfiguredAttrs, "no_core"):
		return 0
	case syntax.ContainsAttrName(preConfiguredAttrs, "no_std"):
		name = "core"
	default:
		name = "std"
	}
	edition := h.Crate().Edition
	expn := h.ExpansionForAstPass(base.Span{}, base.AstPassStdImports, []string{"prelude_import"}, syntax.DummyNodeId)
	span := base.Span{}.WithDefSiteCtxt(expn)
	callSite := base.Span{}.WithCallSiteCtxt(expn)
	cx := NewExtCtxt(h)

	identSpan := callSite
	if edition >= base.Edition2018 {
		identSpan = span
	}
	item := cx.Item(span, nil, &syntax.ItemExternCrate{Ident: ident(name, identSpan)})

	var importPath []base.Ident
	if edition == base.Edition2015 {
		importPath = append(importPath, ident(syntax.KwPathRoot, span))
	}
	prelude := [...]string{"rust_2015", "rust_2018", "rust_2021", "rust_2024"}[edition]
	importPath = append(importPath, ident(name, span), ident("prelude", span), ident(prelude, span))
	useItem := cx.Item(span, []*syntax.Attribute{cx.AttrWord("prelude_import", span)}, &syntax.ItemUse{
		Tree: syntax.UseTree{Prefix: cx.Path(span, importPath...), Kind: syntax.UseTreeGlob, GlobSpan: span},
	})
	krate.Items = append([]*syntax.Item{item, useItem}, krate.Items...)
	return 2
}

// testCase is a test collected by the harness (rustc's Test).
type testCase struct {
	span  base.Span
	ident base.Ident
	name  string
}

// InjectTestHarness is rustc's `test_harness::inject`. When isTestCrate
// (`--test`), it removes `#[rustc_main]` from existing entry points,
// collects the tests marked by `#[test]`/`#[test_case]` and adds a
// `#[rustc_main] pub fn main()` running them; panicUnwinds selects the
// default runner (`test_main_env_args` vs `test_main_env_args_abort`).
func InjectTestHarness(h Host, krate *syntax.Crate, isTestCrate, panicUnwinds bool) error {
	reexport, hasReexport := syntax.FirstAttrValueStrByName(krate.Attrs, "reexport_test_harness_main")
	testRunner, err := getTestRunner(krate)
	if err != nil {
		return err
	}
	if !isTestCrate {
		return nil
	}
	cx := NewExtCtxt(h)
	expn := h.ExpansionForAstPass(base.Span{}, base.AstPassTestHarness,
		[]string{"test", "rustc_attrs", "coverage_attribute"}, syntax.DummyNodeId)
	defSite := base.Span{}.WithDefSiteCtxt(expn)

	cleaner := &entryPointCleaner{cx: cx, defSite: defSite}
	cleaner.VisitCrate(cleaner, krate)

	g := &testHarnessGenerator{cx: cx, defSite: defSite, panicUnwinds: panicUnwinds,
		reexportMain: reexport, hasReexportMain: hasReexport, testRunner: testRunner}
	g.VisitCrate(g, krate)
	return g.err
}

// getTestRunner returns the path of `#![test_runner(path)]`, or nil.
func getTestRunner(krate *syntax.Crate) (*syntax.Path, error) {
	a := syntax.FindAttrByName(krate.Attrs, "test_runner")
	if a == nil {
		return nil, nil
	}
	l, ok := a.MetaItemList()
	if !ok || len(l) != 1 || l[0].Item == nil || !l[0].Item.IsWord() {
		return nil, errorf(a.Span, "`test_runner` expects a single path")
	}
	p := ClonePath(&l[0].Item.Path)
	return &p, nil
}

// entryPointCleaner replaces `#[rustc_main]` on functions by
// `#[allow(dead_code)]`, so that the harness's main is the only one.
type entryPointCleaner struct {
	syntax.DefaultMutVisitor
	cx      *ExtCtxt
	depth   int
	defSite base.Span
}

func (c *entryPointCleaner) VisitItem(v syntax.MutVisitor, it *syntax.Item) {
	c.depth++
	syntax.MutWalkItem(v, it)
	c.depth--
	if _, ok := it.Kind.(*syntax.Fn); ok && syntax.ContainsAttrName(it.Attrs, "rustc_main") {
		attrs := it.Attrs[:0:0]
		for _, a := range it.Attrs {
			if !a.HasName("rustc_main") {
				attrs = append(attrs, a)
			}
		}
		allow := syntax.MkAttrNestedWord(c.cx.attrIds(), syntax.AttrOuter, "allow", "dead_code", c.defSite, c.cx.spanEdition(c.defSite))
		it.Attrs = append(attrs, allow)
	}
}

// testHarnessGenerator collects tests module by module and adds main.
type testHarnessGenerator struct {
	syntax.DefaultMutVisitor
	cx              *ExtCtxt
	defSite         base.Span
	panicUnwinds    bool
	reexportMain    string
	hasReexportMain bool
	testRunner      *syntax.Path
	tests           []testCase
	testCases       []testCase
	err             error
}

func (g *testHarnessGenerator) addTestCases(nodeID syntax.NodeId, span base.Span, prev []testCase) {
	tests := g.tests
	g.tests = prev
	if len(tests) == 0 {
		return
	}
	// An identifier that hygienically resolves the test even in another
	// module.
	expn := g.cx.Host.ExpansionForAstPass(span, base.AstPassTestHarness, nil, nodeID)
	for i := range tests {
		tests[i].ident.Span = tests[i].ident.Span.ApplyMark(expn, base.Opaque)
	}
	g.testCases = append(g.testCases, tests...)
}

func (g *testHarnessGenerator) VisitCrate(v syntax.MutVisitor, c *syntax.Crate) {
	prev := g.tests
	g.tests = nil
	syntax.MutWalkCrate(v, c)
	g.addTestCases(syntax.CrateNodeId, c.Spans.InnerSpan, prev)
	g.err = g.addMain(c)
}

func (g *testHarnessGenerator) VisitItem(v syntax.MutVisitor, it *syntax.Item) {
	if name, ok := syntax.FirstAttrValueStrByName(it.Attrs, "rustc_test_marker"); ok {
		id, _ := syntax.ItemIdent(it.Kind)
		g.tests = append(g.tests, testCase{span: it.Span, ident: id, name: name})
	}
	// Only modules are entered: tests inside functions are not collected.
	if m, ok := it.Kind.(*syntax.ItemMod); ok && m.Loaded {
		prev := g.tests
		g.tests = nil
		syntax.MutWalkItem(v, it)
		g.addTestCases(it.ID, m.Spans.InnerSpan, prev)
	}
}

// addMain appends
//
//	extern crate test;
//	#[rustc_main] #[coverage(off)] #[doc(hidden)]
//	pub fn main() -> test::ExitCode { test::test_main_env_args(&[&test1, ...]) }
func (g *testHarnessGenerator) addMain(c *syntax.Crate) error {
	cx, sp := g.cx, g.defSite
	testIdent := ident("test", sp)
	var runner syntax.Path
	if g.testRunner != nil {
		runner = *g.testRunner
	} else {
		name := "test_main_env_args_abort"
		if g.panicUnwinds {
			name = "test_main_env_args"
		}
		runner = cx.Path(sp, testIdent, ident(name, sp))
	}
	runner.Span = sp
	callTestMain := cx.StmtExpr(cx.ExprCall(sp, cx.ExprPath(runner), []*syntax.Expr{g.mkTestsSlice(sp)}))
	testExtern := cx.Item(sp, nil, &syntax.ItemExternCrate{Ident: testIdent})

	attrs := []*syntax.Attribute{
		cx.AttrWord("rustc_main", sp),
		cx.GeneratedAttr(sp, syntax.GeneratedAttr{Kind: syntax.GenCoverageOff}),
		cx.GeneratedAttr(sp, syntax.GeneratedAttr{Kind: syntax.GenDocHidden}),
	}
	var retTy *syntax.Ty
	if g.testRunner == nil {
		retTy = cx.TyPath(cx.Path(sp, testIdent, ident("ExitCode", sp)))
	} else {
		retTy = cx.TyUnit(sp)
	}
	body := cx.Block(sp, []*syntax.Stmt{callTestMain})
	sig := syntax.FnSig{Decl: cx.FnDecl(nil, syntax.FnRetTy{Ty: retTy}), Span: sp}
	mainIdent := ident("main", sp)
	if g.hasReexportMain {
		mainIdent = ident(g.reexportMain, sp.WithCtxt(base.RootCtxt))
	}
	main := &syntax.Item{
		Attrs: attrs,
		Kind:  cx.ItemFn(sig, mainIdent, syntax.Generics{}, body),
		Vis:   syntax.Visibility{Span: sp, Kind: syntax.VisPublic},
		Span:  sp,
	}
	items := []*syntax.Item{main}
	if g.testRunner == nil {
		items = []*syntax.Item{testExtern, main}
	}
	f, err := cx.Host.FullyExpandFragment(ItemsFragment(items), true)
	if err != nil {
		return err
	}
	c.Items = append(c.Items, f.Items...)
	return nil
}

// mkTestsSlice builds `&[&test1, &test2, ...]` sorted by test name (libtest
// binary-searches it).
func (g *testHarnessGenerator) mkTestsSlice(sp base.Span) *syntax.Expr {
	cx := g.cx
	tests := append([]testCase(nil), g.testCases...)
	sort.SliceStable(tests, func(i, j int) bool { return tests[i].name < tests[j].name })
	elems := make([]*syntax.Expr, len(tests))
	for i, t := range tests {
		elems[i] = cx.ExprAddrOf(t.span, cx.ExprPath(cx.Path(t.span, t.ident)))
	}
	return cx.ExprArrayRef(sp, elems)
}

// procMacroKind distinguishes the three kinds of proc macros.
type procMacroKind uint8

const (
	procMacroDerive procMacroKind = iota
	procMacroAttr
	procMacroBang
)

type procMacroDef struct {
	kind          procMacroKind
	id            syntax.NodeId
	functionIdent base.Ident
	span          base.Span
}

// collectProcMacros finds the `#[proc_macro*]` functions (rustc's
// CollectProcMacros).
type collectProcMacros struct {
	syntax.DefaultVisitor
	macros           []procMacroDef
	inRoot           bool
	isProcMacroCrate bool
	isTestCrate      bool
	err              error
}

func (c *collectProcMacros) setErr(err error) {
	if c.err == nil {
		c.err = err
	}
}

func (c *collectProcMacros) VisitItem(v syntax.Visitor, it *syntax.Item) {
	if _, ok := it.Kind.(*syntax.ItemMacroDef); ok && c.isProcMacroCrate && syntax.ContainsAttrName(it.Attrs, "macro_export") {
		c.setErr(errorf(it.Span, "cannot export macro_rules! macros from a `proc-macro` crate type currently"))
	}
	var found *syntax.Attribute
	for _, a := range it.Attrs {
		if a.IsProcMacroAttr() {
			if found != nil {
				c.setErr(errorf(a.Span, "only one proc-macro attribute is allowed on any given function"))
				return
			}
			found = a
		}
	}
	if found == nil {
		if c.isProcMacroCrate && c.inRoot && it.Vis.Kind == syntax.VisPublic {
			c.setErr(errorf(it.Span, "`proc-macro` crate types currently cannot export any items other than functions tagged with `#[proc_macro]`, `#[proc_macro_derive]`, or `#[proc_macro_attribute]`"))
		}
		prev := c.inRoot
		c.inRoot = false
		syntax.WalkItem(v, it)
		c.inRoot = prev
		return
	}
	fn, ok := it.Kind.(*syntax.Fn)
	if !ok || c.isTestCrate {
		return
	}
	attrName, _ := found.Name()
	if !c.isProcMacroCrate {
		c.setErr(errorf(found.Span, "the `#[%s]` attribute is only usable with crates of the `proc-macro` crate type", attrName))
		return
	}
	def := procMacroDef{id: it.ID, functionIdent: fn.Ident, span: it.Span}
	switch attrName {
	case "proc_macro_derive":
		def.kind = procMacroDerive
		if l, ok := found.MetaItemList(); !ok || len(l) == 0 || l[0].Item == nil {
			return // malformed: rustc's attribute parser rejects it
		}
	case "proc_macro_attribute":
		def.kind = procMacroAttr
	default:
		def.kind = procMacroBang
	}
	if c.inRoot && it.Vis.Kind == syntax.VisPublic {
		c.macros = append(c.macros, def)
	} else if !c.inRoot {
		c.setErr(errorf(it.Span, "functions tagged with `#[%s]` must currently reside in the root of the crate", attrName))
	} else {
		c.setErr(errorf(it.Span, "functions tagged with `#[%s]` must be `pub`", attrName))
	}
	prev := c.inRoot
	c.inRoot = false
	syntax.WalkItem(v, it)
	c.inRoot = prev
}

// InjectProcMacroHarness is rustc's `proc_macro_harness::inject`: in a
// proc-macro crate (not under `--test`) it appends
//
//	const _: () = {
//	    extern crate proc_macro;
//	    #[rustc_proc_macro_decls] #[used] #[allow(deprecated)]
//	    static _DECLS: &[proc_macro::bridge::client::Client] = &[...];
//	};
//
// listing every proc macro, and declares each to the driver in order.
func InjectProcMacroHarness(h Host, krate *syntax.Crate, isProcMacroCrate, hasProcMacroDecls, isTestCrate bool) error {
	collect := &collectProcMacros{inRoot: true, isProcMacroCrate: isProcMacroCrate, isTestCrate: isTestCrate}
	if hasProcMacroDecls || isProcMacroCrate {
		syntax.WalkCrate(collect, krate)
	}
	if collect.err != nil {
		return collect.err
	}
	if !isProcMacroCrate || isTestCrate {
		return nil
	}
	decls, err := mkProcMacroDecls(NewExtCtxt(h), collect.macros)
	if err != nil {
		return err
	}
	krate.Items = append(krate.Items, decls)
	return nil
}

func mkProcMacroDecls(cx *ExtCtxt, macros []procMacroDef) (*syntax.Item, error) {
	expn := cx.Host.ExpansionForAstPass(base.Span{}, base.AstPassProcMacroHarness,
		[]string{"rustc_attrs", "proc_macro_internals"}, syntax.DummyNodeId)
	span := base.Span{}.WithDefSiteCtxt(expn)
	procMacro := ident("proc_macro", span)
	krate := cx.Item(span, nil, &syntax.ItemExternCrate{Ident: procMacro})
	bridge, client, clientTy := ident("bridge", span), ident("client", span), ident("Client", span)
	expand1, expand2 := ident("expand1", span), ident("expand2", span)

	decls := make([]*syntax.Expr, len(macros))
	for i, m := range macros {
		harnessSpan := span
		mspan := m.span
		method := expand1
		if m.kind == procMacroAttr {
			method = expand2
		}
		cx.Host.DeclareProcMacro(m.id)
		path := cx.ExprPath(cx.Path(mspan.WithCtxt(harnessSpan.Ctxt), procMacro, bridge, client, clientTy, method))
		decls[i] = cx.ExprCall(harnessSpan, path, []*syntax.Expr{cx.ExprIdent(mspan, m.functionIdent)})
	}
	sliceTy := cx.TyRef(span, cx.Ty(span, &syntax.TySlice{Elem: cx.TyPath(cx.Path(span, procMacro, bridge, client, clientTy))}), nil, syntax.MutNot)
	decl := cx.ItemStatic(span, nil, ident("_DECLS", span), sliceTy, syntax.MutNot, cx.ExprArrayRef(span, decls))
	decl.Attrs = append(decl.Attrs,
		cx.AttrWord("rustc_proc_macro_decls", span),
		cx.AttrWord("used", span),
		cx.AttrNestedWord("allow", "deprecated", span))
	block := cx.Block(span, []*syntax.Stmt{cx.StmtItem(span, krate), cx.StmtItem(span, decl)})
	anon := cx.ItemConstUnderscore(span, block)
	f, err := cx.Host.FullyExpandFragment(ItemsFragment([]*syntax.Item{anon}), true)
	if err != nil {
		return nil, err
	}
	return f.Items[len(f.Items)-1], nil
}
