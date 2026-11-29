package builtinmac

import (
	"path/filepath"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/syntax"
)

// This file ports test.rs: `#[test]`, `#[bench]` and `#[test_case]`.

// expandTestCase is `#[test_case]`: in test builds the item is made public,
// its name gets the def-site context, and it is marked with
// `#[rustc_test_marker = "path"]`; otherwise it is removed.
func expandTestCase(cx *ExtCtxt, attrSp base.Span, meta *syntax.MetaItem, anno Annotatable, _ bool) ([]Annotatable, error) {
	if err := checkBuiltinMacroAttribute(meta, "test_case"); err != nil {
		return nil, err
	}
	sp := cx.WithDefSiteCtxt(attrSp)
	item, isStmt := annotatedItem(&anno)
	if item == nil {
		return nil, errorf(anno.Span(), "`#[test_case]` attribute is only allowed on items")
	}
	if !cx.Host.ShouldTest() {
		return nil, nil
	}
	var id *base.Ident
	switch k := item.Kind.(type) {
	case *syntax.Fn:
		id = &k.Ident
	case *syntax.ConstItem:
		id = &k.Ident
	case *syntax.StaticItem:
		id = &k.Ident
	}
	if id != nil {
		id.Span = id.Span.WithCtxt(sp.Ctxt)
		path := itemPath(cx.Host.ModPath()[1:], *id)
		item.Vis = syntax.Visibility{Span: item.Vis.Span, Kind: syntax.VisPublic}
		item.Attrs = append(item.Attrs, cx.GeneratedAttr(attrSp, syntax.GeneratedAttr{Kind: syntax.GenRustcTestMarker, TestPath: path}))
	}
	if isStmt {
		return []Annotatable{StmtAnnotatable(cx.StmtItem(item.Span, item))}, nil
	}
	return []Annotatable{ItemAnnotatable(item)}, nil
}

// expandTest is `#[test]`.
func expandTest(cx *ExtCtxt, attrSp base.Span, meta *syntax.MetaItem, item Annotatable, _ bool) ([]Annotatable, error) {
	if err := checkBuiltinMacroAttribute(meta, "test"); err != nil {
		return nil, err
	}
	return expandTestOrBench(cx, attrSp, item, false)
}

// expandBench is `#[bench]`.
func expandBench(cx *ExtCtxt, attrSp base.Span, meta *syntax.MetaItem, item Annotatable, _ bool) ([]Annotatable, error) {
	if err := checkBuiltinMacroAttribute(meta, "bench"); err != nil {
		return nil, err
	}
	return expandTestOrBench(cx, attrSp, item, true)
}

// expandTestOrBench generates, next to the test function,
// `extern crate test;` and the `static NAME: test::TestDescAndFn` the
// harness collects; outside test builds it removes the function.
func expandTestOrBench(cx *ExtCtxt, attrSp base.Span, anno Annotatable, isBench bool) ([]Annotatable, error) {
	name := "test"
	if isBench {
		name = "bench"
	}
	item, isStmt := annotatedItem(&anno)
	if item == nil {
		return nil, errorf(attrSp, "the `%s` attribute may only be used on a free function", name)
	}
	fn, ok := item.Kind.(*syntax.Fn)
	if !ok {
		if _, mac := item.Kind.(*syntax.MacCall); mac {
			// rustc only warns here.
			return []Annotatable{anno}, nil
		}
		return nil, errorf(attrSp, "the `%s` attribute may only be used on a free function", name)
	}
	if !cx.Host.ShouldTest() {
		return nil, nil
	}
	if a := syntax.FindAttrByName(item.Attrs, "naked"); a != nil {
		return nil, errorf(attrSp, "cannot use `#[unsafe(naked)]` with testing attributes")
	}
	var err error
	if isBench {
		err = checkBenchSignature(item, fn)
	} else {
		err = checkTestSignature(item, fn)
	}
	if err != nil {
		return nil, err
	}

	sp := cx.WithDefSiteCtxt(item.Span)
	retTySp := cx.WithDefSiteCtxt(fn.Sig.Decl.Output.RetSpan())
	attrSp = cx.WithDefSiteCtxt(attrSp)
	testIdent := ident("test", attrSp)

	testPath := func(name string) syntax.Path { return cx.Path(retTySp, testIdent, ident(name, sp)) }
	shouldPanicPath := func(name string) syntax.Path {
		return cx.Path(sp, testIdent, ident("ShouldPanic", sp), ident(name, sp))
	}
	testTypePath := func(name string) syntax.Path {
		return cx.Path(sp, testIdent, ident("TestType", sp), ident(name, sp))
	}
	field := func(name string, e *syntax.Expr) *syntax.ExprField { return cx.FieldImm(sp, ident(name, sp), e) }
	coverageOff := func(e *syntax.Expr) *syntax.Expr {
		if _, ok := e.Kind.(*syntax.Closure); !ok {
			base.Bugf("coverage_off on non-closure")
		}
		e.Attrs = append(e.Attrs, cx.GeneratedAttr(sp, syntax.GeneratedAttr{Kind: syntax.GenCoverageOff}))
		return e
	}

	var testFn *syntax.Expr
	if isBench {
		benchParam := "__bench_" + fn.Ident.Name
		testFn = cx.ExprCall(sp, cx.ExprPath(testPath("StaticBenchFn")), []*syntax.Expr{
			coverageOff(cx.Closure(sp, []string{benchParam},
				cx.ExprCall(sp, cx.ExprPath(testPath("assert_test_result")), []*syntax.Expr{
					cx.ExprCall(retTySp, cx.ExprPath(cx.PathIdent(sp, fn.Ident)), []*syntax.Expr{cx.ExprName(sp, benchParam)}),
				}))),
		})
	} else {
		testFn = cx.ExprCall(sp, cx.ExprPath(testPath("StaticTestFn")), []*syntax.Expr{
			coverageOff(cx.Closure(sp, nil,
				cx.ExprCall(sp, cx.ExprPath(testPath("assert_test_result")), []*syntax.Expr{
					cx.ExprCall(retTySp, cx.ExprPath(cx.Path(sp, fn.Ident)), nil),
				}))),
		})
	}

	testPathSymbol := itemPath(cx.Host.ModPath()[1:], fn.Ident)
	srcFile, loLine, loCol, hiLine, hiCol := cx.locationInfo(fn.Ident.Span)

	var ignoreMsg *syntax.Expr
	if msg, ok := shouldIgnoreMessage(item); ok {
		ignoreMsg = cx.ExprSome(sp, cx.ExprStr(sp, msg))
	} else {
		ignoreMsg = cx.ExprNone(sp)
	}
	var shouldPanic *syntax.Expr
	switch reason, yes, hasReason := shouldPanicAttr(item); {
	case !yes:
		shouldPanic = cx.ExprPath(shouldPanicPath("No"))
	case !hasReason:
		shouldPanic = cx.ExprPath(shouldPanicPath("Yes"))
	default:
		shouldPanic = cx.ExprCall(sp, cx.ExprPath(shouldPanicPath("YesWithMessage")), []*syntax.Expr{cx.ExprStr(sp, reason)})
	}
	var testType *syntax.Expr
	switch root := cx.Host.RootPath(); {
	case filepath.Base(root) == "src":
		testType = cx.ExprPath(testTypePath("UnitTest"))
	case filepath.Base(root) == "tests":
		testType = cx.ExprPath(testTypePath("IntegrationTest"))
	default:
		testType = cx.ExprPath(testTypePath("Unknown"))
	}

	desc := cx.ExprStruct(sp, testPath("TestDesc"), []*syntax.ExprField{
		field("name", cx.ExprCall(sp, cx.ExprPath(testPath("StaticTestName")), []*syntax.Expr{cx.ExprStr(sp, testPathSymbol)})),
		field("ignore", cx.ExprBool(sp, syntax.ContainsAttrName(item.Attrs, "ignore"))),
		field("ignore_message", ignoreMsg),
		field("source_file", cx.ExprStr(sp, srcFile)),
		field("start_line", cx.ExprUsize(sp, uint64(loLine))),
		field("start_col", cx.ExprUsize(sp, uint64(loCol))),
		field("end_line", cx.ExprUsize(sp, uint64(hiLine))),
		field("end_col", cx.ExprUsize(sp, uint64(hiCol))),
		field("compile_fail", cx.ExprBool(sp, false)),
		field("no_run", cx.ExprBool(sp, false)),
		field("should_panic", shouldPanic),
		field("test_type", testType),
	})
	testConst := cx.ItemStatic(sp,
		[]*syntax.Attribute{
			cx.AttrNestedWord("cfg", "test", attrSp),
			cx.GeneratedAttr(attrSp, syntax.GeneratedAttr{Kind: syntax.GenRustcTestMarker, TestPath: testPathSymbol}),
			cx.GeneratedAttr(attrSp, syntax.GeneratedAttr{Kind: syntax.GenDocHidden}),
		},
		ident(fn.Ident.Name, sp),
		cx.TyPath(testPath("TestDescAndFn")),
		syntax.MutNot,
		cx.ExprStruct(sp, testPath("TestDescAndFn"), []*syntax.ExprField{
			field("desc", desc),
			field("testfn", testFn),
		}))
	testConst.Vis.Kind = syntax.VisPublic

	testExtern := cx.Item(sp, nil, &syntax.ItemExternCrate{Ident: testIdent})
	if isStmt {
		return []Annotatable{
			StmtAnnotatable(cx.StmtItem(sp, testExtern)),
			StmtAnnotatable(cx.StmtItem(sp, testConst)),
			StmtAnnotatable(cx.StmtItem(sp, item)),
		}, nil
	}
	return []Annotatable{ItemAnnotatable(testExtern), ItemAnnotatable(testConst), ItemAnnotatable(item)}, nil
}

// locationInfo is rustc's `get_location_info` / `span_to_location_info`:
// file display name, start line and 1-based column, end line and 1-based
// column (columns in characters).
func (cx *ExtCtxt) locationInfo(span base.Span) (string, int, int, int, int) {
	if span.IsDummy() {
		return "no-location", 0, 0, 0, 0
	}
	sm := cx.SourceMap()
	f, loLine, loCol := charPos(sm, span.Lo)
	_, hiLine, hiCol := charPos(sm, span.Hi)
	if f == nil {
		return "no-location", 0, 0, 0, 0
	}
	return cx.Host.FileDisplayName(f), loLine, loCol + 1, hiLine, hiCol + 1
}

// itemPath is rustc's `item_path`.
func itemPath(modPath []base.Ident, id base.Ident) string {
	return joinPathIdents(append(append([]base.Ident(nil), modPath...), id))
}

// shouldIgnoreMessage returns the message of `#[ignore = "msg"]`.
func shouldIgnoreMessage(it *syntax.Item) (string, bool) {
	a := syntax.FindAttrByName(it.Attrs, "ignore")
	if a == nil {
		return "", false
	}
	if _, ok := a.MetaItemList(); ok {
		return "", false
	}
	return a.ValueStr()
}

// shouldPanicAttr parses `#[should_panic]`, `#[should_panic = "r"]` and
// `#[should_panic(expected = "r")]`.
func shouldPanicAttr(it *syntax.Item) (reason string, yes, hasReason bool) {
	a := syntax.FindAttrByName(it.Attrs, "should_panic")
	if a == nil {
		return "", false, false
	}
	if s, ok := a.ValueStr(); ok {
		return s, true, true
	}
	if l, ok := a.MetaItemList(); ok && len(l) == 1 && l[0].HasName("expected") {
		if s, ok := l[0].ValueStr(); ok {
			return s, true, true
		}
	}
	return "", true, false
}

func checkTestSignature(it *syntax.Item, f *syntax.Fn) error {
	hasShouldPanic := syntax.ContainsAttrName(it.Attrs, "should_panic")
	if f.Sig.Header.Safety.Kind == syntax.SafetyUnsafe {
		return errorf(it.Span, "unsafe functions cannot be used for tests")
	}
	if m := f.Sig.Header.CoroutineMarker; m != nil {
		return errorf(it.Span, "%s functions cannot be used for tests", m.Kind.String())
	}
	hasOutput := f.Sig.Decl.Output.Ty != nil && !f.Sig.Decl.Output.Ty.IsUnit()
	if len(f.Sig.Decl.Inputs) > 0 {
		return errorf(it.Span, "functions used as tests can not have any arguments")
	}
	if hasShouldPanic && hasOutput {
		return errorf(it.Span, "functions using `#[should_panic]` must return `()`")
	}
	for _, p := range f.Generics.Params {
		if _, ok := p.Kind.(*syntax.GenericParamLifetime); !ok {
			return errorf(it.Span, "functions used as tests can not have any non-lifetime generic parameters")
		}
	}
	return nil
}

func checkBenchSignature(it *syntax.Item, f *syntax.Fn) error {
	if len(f.Sig.Decl.Inputs) != 1 {
		return errorf(it.Span, "functions used as benches must have exactly one argument of type `&mut Bencher`")
	}
	return nil
}
