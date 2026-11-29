package builtinmac

import (
	"errors"
	"os"
	"regexp"
	"sort"
	"strings"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/syntax"
)

// expandExpr lexes args, invokes bang builtin name with a call site
// covering them, and prints the resulting expression.
func expandExprString(t *testing.T, h *testHost, name, args string) (string, error) {
	t.Helper()
	ts := h.lex(args)
	f, err := h.expandBang(name, ts, ts.Span(), FragExpr)
	if err != nil {
		return "", err
	}
	return syntax.ExprToString(f.Expr, nil), nil
}

// TestRegistryMatchesRustc checks that every builtin rustc registers in
// register_builtin_macros is registered with the same kind.
func TestRegistryMatchesRustc(t *testing.T) {
	src, err := os.ReadFile("../../../../../../../ref/rust/compiler/rustc_builtin_macros/src/lib.rs")
	if err != nil {
		t.Skip("rustc reference source not available")
	}
	s := string(src)
	section := func(macro string) []string {
		i := strings.Index(s, macro+"! {")
		if i < 0 {
			t.Fatalf("no %s section", macro)
		}
		end := strings.Index(s[i:], "\n    }\n")
		body := s[i : i+end]
		var names []string
		for _, m := range regexp.MustCompile(`(?m)^\s+(\w+):`).FindAllStringSubmatch(body, -1) {
			names = append(names, m[1])
		}
		return names
	}
	want := map[string]BuiltinKind{}
	for _, n := range section("register_bang") {
		want[n] = BuiltinBang
	}
	for _, n := range section("register_attr") {
		want[n] = BuiltinAttr
	}
	for _, n := range section("register_derive") {
		want[n] = BuiltinDerive
	}
	want["quote"] = BuiltinTokenBang
	want["contracts_requires"] = BuiltinTokenAttr
	want["contracts_ensures"] = BuiltinTokenAttr
	for n, k := range want {
		b, ok := Lookup(n)
		if !ok {
			if k == BuiltinDerive {
				// Derives are registered by deriving_builtins.go.
				t.Logf("derive %s not registered yet", n)
				continue
			}
			t.Errorf("builtin %s not registered", n)
			continue
		}
		if b.Kind != k {
			t.Errorf("builtin %s has kind %d, want %d", n, b.Kind, k)
		}
	}
	names := Names()
	sort.Strings(names)
	for _, n := range names {
		if _, ok := want[n]; !ok {
			t.Errorf("builtin %s is not registered by rustc", n)
		}
	}
}

func TestEditionPanic(t *testing.T) {
	for _, tc := range []struct {
		ed               base.Edition
		name, args, want string
	}{
		{base.Edition2015, "std_panic", `"x {}", 1`, `$crate::panic::panic_2015!("x {}", 1)`},
		{base.Edition2018, "core_panic", ``, `$crate::panic::panic_2015!()`},
		{base.Edition2021, "std_panic", `"x"`, `$crate::panic::panic_2021!("x")`},
		{base.Edition2024, "unreachable", `"y"`, `$crate::panic::unreachable_2021!("y")`},
		{base.Edition2015, "unreachable", ``, `$crate::panic::unreachable_2015!()`},
	} {
		h := newTestHost(t, tc.ed)
		got, err := expandExprString(t, h, tc.name, tc.args)
		if err != nil || got != tc.want {
			t.Errorf("%v %s!(%s) = %q, %v; want %q", tc.ed, tc.name, tc.args, got, err, tc.want)
		}
	}
}

func TestEnvErrors(t *testing.T) {
	h := newTestHost(t, base.Edition2021)
	if _, err := expandExprString(t, h, "env", `"NOPE_NOT_SET"`); err == nil ||
		err.Error() != "environment variable `NOPE_NOT_SET` not defined at compile time" {
		t.Errorf("env! of missing variable: %v", err)
	}
	if _, err := expandExprString(t, h, "env", `"NOPE_NOT_SET", "my message"`); err == nil || err.Error() != "my message" {
		t.Errorf("env! with message: %v", err)
	}
	if _, err := expandExprString(t, h, "env", ``); err == nil {
		t.Errorf("env!() should fail")
	}
	if _, err := expandExprString(t, h, "option_env", `"A", "B"`); err == nil {
		t.Errorf("option_env! with two args should fail")
	}
	if _, err := expandExprString(t, h, "env", `1`); err == nil || err.Error() != "expected string literal" {
		t.Errorf("env!(1): %v", err)
	}
}

func TestCompileError(t *testing.T) {
	h := newTestHost(t, base.Edition2021)
	_, err := expandExprString(t, h, "compile_error", `concat!("bad ", "thing")`)
	var e *Error
	if !errors.As(err, &e) || e.Msg != "bad thing" {
		t.Errorf("compile_error!: %v", err)
	}
}

func TestEagerRetry(t *testing.T) {
	h := newTestHost(t, base.Edition2021)
	for _, name := range []string{"concat", "env", "include_str", "compile_error"} {
		if _, err := expandExprString(t, h, name, `not_yet_resolved!("x")`); err != ErrRetry {
			t.Errorf("%s! with unresolved nested macro: %v, want ErrRetry", name, err)
		}
	}
}

func TestConcatErrors(t *testing.T) {
	h := newTestHost(t, base.Edition2021)
	for _, tc := range []struct{ name, args, want string }{
		{"concat", `"a", b"x"`, "cannot concatenate a byte string literal"},
		{"concat", `"a", c"x"`, "cannot concatenate a C string literal"},
		{"concat", `"a", x`, "expected a literal"},
		{"concat", `-"a"`, "expected a literal"},
		{"concat_bytes", `"a"`, "cannot concatenate string literals"},
		{"concat_bytes", `[256]`, "numeric literal is out of bounds"},
		{"concat_bytes", `[1u16]`, "numeric literal is not a `u8`"},
		{"concat_bytes", `[[1]]`, "cannot concatenate doubly nested array"},
		{"concat_bytes", `5`, "cannot concatenate numeric literals"},
		{"concat_bytes", `x`, "expected a byte literal"},
	} {
		_, err := expandExprString(t, h, tc.name, tc.args)
		if err == nil || err.Error() != tc.want {
			t.Errorf("%s!(%s): %v, want %q", tc.name, tc.args, err, tc.want)
		}
	}
}

func TestCfgMacro(t *testing.T) {
	h := newTestHost(t, base.Edition2021)
	for args, want := range map[string]string{
		`unix`: "true", `version("1.0")`: "true", `version("1.102")`: "true", `version("1.103")`: "false",
		`version("1.102.0-beta")`: "false", `target(os = "linux", arch = "x86_64")`: "true",
		`target(os = "linux", arch = "arm")`: "false", `not(any())`: "true", `all()`: "true",
		`feature = "x",`: "false",
	} {
		got, err := expandExprString(t, h, "cfg", args)
		if err != nil || got != want {
			t.Errorf("cfg!(%s) = %q, %v; want %s", args, got, err, want)
		}
	}
	for _, args := range []string{``, `a, b`, `"lit"`, `self`, `foo(bar)`, `not(a, b)`, `a = 1`} {
		if _, err := expandExprString(t, h, "cfg", args); err == nil {
			t.Errorf("cfg!(%s) should fail", args)
		}
	}
}

func TestInclude(t *testing.T) {
	h := newTestHost(t, base.Edition2021)
	ts := h.lex(`"testdata/misc/inc_items.txt"`)
	f, err := h.expandBang("include", ts, ts.Span(), FragItems)
	if err != nil || len(f.Items) != 2 {
		t.Fatalf("include! items: %v %v", f.Items, err)
	}
	if !strings.HasSuffix(h.includeDir, "testdata/misc") {
		t.Errorf("include dir = %q", h.includeDir)
	}
	ts = h.lex(`"testdata/misc/inc_expr.txt"`)
	f, err = h.expandBang("include", ts, ts.Span(), FragExpr)
	if err != nil || syntax.ExprToString(f.Expr, nil) != "1 + 2 * 3" {
		t.Fatalf("include! expr: %v", err)
	}
	if _, err := h.expandBang("include", ts, ts.Span(), FragPat); err == nil {
		t.Errorf("include! in pattern position should be rejected")
	}
	ts = h.lex(`"testdata/misc/data.txt"`)
	f, err = h.expandBang("include_bytes", ts, ts.Span(), FragPat)
	if err != nil {
		t.Fatalf("include_bytes! as pattern: %v", err)
	}
	if _, ok := f.Pat.Kind.(*syntax.PatExpr); !ok {
		t.Errorf("include_bytes! pattern: %T", f.Pat.Kind)
	}
	ts = h.lex(`"testdata/no/such/file"`)
	if _, err := h.expandBang("include_str", ts, ts.Span(), FragExpr); err == nil {
		t.Errorf("include_str! of missing file should fail")
	}
}

func TestLogSyntaxAndTraceMacros(t *testing.T) {
	h := newTestHost(t, base.Edition2021)
	ts := h.lex(`true`)
	f, err := h.expandBang("trace_macros", ts, ts.Span(), FragItems)
	if err != nil || len(f.Items) != 0 {
		t.Errorf("trace_macros!(true): %v %v", f, err)
	}
	ts = h.lex(`maybe`)
	if _, err := h.expandBang("trace_macros", ts, ts.Span(), FragItems); err == nil {
		t.Errorf("trace_macros!(maybe) should fail")
	}
	ts = h.lex(`a b`)
	f, err = h.expandBang("log_syntax", ts, ts.Span(), FragExpr)
	if err != nil || syntax.ExprToString(f.Expr, nil) != "()" {
		t.Errorf("log_syntax! expr: %v", err)
	}
}

func TestViewType(t *testing.T) {
	h := newTestHost(t, base.Edition2024)
	ts := h.lex(`Foo<T>.{a, b, 0,}`)
	f, err := h.expandBang("view_type", ts, ts.Span(), FragTy)
	if err != nil {
		t.Fatal(err)
	}
	v := f.Ty.Kind.(*syntax.TyView)
	if len(v.Fields) != 3 || v.Fields[2].Name != "0" {
		t.Errorf("view_type fields %v", v.Fields)
	}
}

func TestContracts(t *testing.T) {
	h := newTestHost(t, base.Edition2024)
	h.enter("contracts_requires", base.MacroAttr, base.Span{})
	cx := h.cx()
	b, _ := Lookup("contracts_requires")
	out, err := b.TokenAttr(cx, base.Span{}, h.lex(`x > 0`), h.lex(`pub fn f(x: i32) -> i32 where i32: Copy { x }`))
	if err != nil {
		t.Fatal(err)
	}
	if got, want := out.String(), "pub fn f(x: i32) -> i32 contract_requires{x > 0}where i32: Copy { x }"; got != want {
		t.Errorf("requires: %q, want %q", got, want)
	}
	b, _ = Lookup("contracts_ensures")
	out, err = b.TokenAttr(cx, base.Span{}, h.lex(`|r| *r > 0`), h.lex(`fn g() -> i32 { 1 }`))
	if err != nil {
		t.Fatal(err)
	}
	if got, want := out.String(), "fn g() -> i32 contract_ensures{|r| *r > 0}{ 1 }"; got != want {
		t.Errorf("ensures: %q, want %q", got, want)
	}
	for _, item := range []string{`struct S;`, `fn h();`, `async fn k() {}`} {
		if _, err := b.TokenAttr(cx, base.Span{}, h.lex(`true`), h.lex(item)); err == nil {
			t.Errorf("contract on %q should fail", item)
		}
	}
}

// parseItem parses one item.
func parseItem(t *testing.T, h *testHost, src string) *syntax.Item {
	t.Helper()
	it, err := syntax.NewParser(h.sess, h.lex(src)).ParseItem()
	if err != nil || it == nil {
		t.Fatalf("parse %q: %v", src, err)
	}
	return it
}

func TestDeriveAttribute(t *testing.T) {
	h := newTestHost(t, base.Edition2021)
	it := parseItem(t, h, `struct S { a: u8 }`)
	meta, err := syntax.NewParser(h.sess, h.lex(`derive(Clone, core::fmt::Debug)`)).ParseMetaItem(false)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := Lookup("derive_const")
	res, err := b.Attr(h.cx(), meta.Span, meta, ItemAnnotatable(it), false)
	if err != nil || len(res) != 1 || res[0].Item != it {
		t.Fatalf("derive result: %v %v", res, err)
	}
	if len(h.derives) != 2 || !h.derives[0].IsConst || syntax.PathToString(&h.derives[1].Path, nil) != "core::fmt::Debug" {
		t.Fatalf("resolutions %+v", h.derives)
	}
	if h.derives[0].Item.Item == it || h.derives[1].Item.Item == h.derives[0].Item.Item {
		t.Errorf("derive resolutions must hold separate copies of the item")
	}
	fn := parseItem(t, h, `fn f() {}`)
	if _, err := b.Attr(h.cx(), meta.Span, meta, ItemAnnotatable(fn), false); err == nil {
		t.Errorf("derive on fn should fail")
	}
	bad, _ := syntax.NewParser(h.sess, h.lex(`derive("Debug")`)).ParseMetaItem(false)
	if _, err := b.Attr(h.cx(), bad.Span, bad, ItemAnnotatable(it), false); err == nil {
		t.Errorf("derive of a literal should fail")
	}
}

func TestCfgAccessibleAndRustdocSkipBody(t *testing.T) {
	h := newTestHost(t, base.Edition2021)
	it := parseItem(t, h, `fn f() -> u8 { 1 }`)
	b, _ := Lookup("cfg_accessible")
	for src, keep := range map[string]bool{`cfg_accessible(a::b)`: true, `cfg_accessible(a::missing)`: false} {
		meta, _ := syntax.NewParser(h.sess, h.lex(src)).ParseMetaItem(false)
		res, err := b.Attr(h.cx(), meta.Span, meta, ItemAnnotatable(it), false)
		if err != nil || (len(res) == 1) != keep {
			t.Errorf("%s: %v %v", src, res, err)
		}
	}
	for _, src := range []string{`cfg_accessible`, `cfg_accessible()`, `cfg_accessible(a, b)`, `cfg_accessible("a")`, `cfg_accessible(a(b))`} {
		meta, _ := syntax.NewParser(h.sess, h.lex(src)).ParseMetaItem(false)
		if _, err := b.Attr(h.cx(), meta.Span, meta, ItemAnnotatable(it), false); err == nil {
			t.Errorf("%s should fail", src)
		}
	}
	meta, _ := syntax.NewParser(h.sess, h.lex(`rustdoc_skip_body`)).ParseMetaItem(false)
	b, _ = Lookup("rustdoc_skip_body")
	res, err := b.Attr(h.cx(), meta.Span, meta, ItemAnnotatable(it), false)
	if err != nil {
		t.Fatal(err)
	}
	got := syntax.ItemToString(res[0].Item, nil)
	want := "fn f() -> u8 { #[cfg(doc)] loop {} #[cfg(not(doc))] { 1 } }"
	if strings.Join(strings.Fields(got), " ") != want {
		t.Errorf("rustdoc_skip_body: %q, want %q", got, want)
	}
}

func TestConfigureAttrs(t *testing.T) {
	h := newTestHost(t, base.Edition2021)
	for src, keep := range map[string]bool{
		`#[cfg(unix)] fn a() {}`:                                   true,
		`#[cfg(windows)] fn a() {}`:                                false,
		`#[cfg_attr(unix, cfg(windows))] fn a() {}`:                false,
		`#[cfg_attr(windows, cfg(windows))] fn a() {}`:             true,
		`#[cfg_attr(unix, inline, cfg(unix))] fn a() {}`:           true,
		`#[cfg_attr(all(), cfg_attr(unix, cfg(any())))] fn a() {}`: false,
	} {
		it := parseItem(t, h, src)
		got, err := h.cx().configureAttrs(it.Attrs)
		if err != nil || got != keep {
			t.Errorf("%s: keep=%v %v, want %v", src, got, err, keep)
		}
	}
}

// TestHygieneContexts checks the syntax contexts rustc gives generated
// code: def-site (opaque) for most builtins, call-site (transparent) for
// the panic dispatch, `$crate` always def-site.
func TestHygieneContexts(t *testing.T) {
	h := newTestHost(t, base.Edition2021)
	ts := h.lex(`"SURELY_NOT_SET_VARIABLE"`)
	f, err := h.expandBang("option_env", ts, ts.Span(), FragExpr)
	if err != nil {
		t.Fatal(err)
	}
	p := f.Expr.Kind.(*syntax.ExprPath).Path
	for _, s := range p.Segments {
		if m := s.Ident.Span.Ctxt.OuterMark(); m.Transparency != base.Opaque {
			t.Errorf("option_env! segment %s: transparency %v, want Opaque", s.Ident.Name, m.Transparency)
		}
	}
	ts = h.lex(`"x"`)
	f, err = h.expandBang("std_panic", ts, ts.Span(), FragExpr)
	if err != nil {
		t.Fatal(err)
	}
	m := f.Expr.Kind.(*syntax.MacCall)
	if tr := f.Expr.Span.Ctxt.OuterMark().Transparency; tr != base.Transparent {
		t.Errorf("panic! expansion span transparency %v, want Transparent", tr)
	}
	if tr := m.Path.Segments[0].Ident.Span.Ctxt.OuterMark().Transparency; tr != base.Opaque {
		t.Errorf("panic! $crate transparency %v, want Opaque", tr)
	}
	if m.Path.Segments[0].Ident.Name != syntax.KwDollarCrate {
		t.Errorf("panic! path does not start with $crate")
	}
}

func TestCfgVersionOverride(t *testing.T) {
	h := newTestHost(t, base.Edition2021)
	h.crate.Env["RUSTC_OVERRIDE_VERSION_STRING"] = "1.50.3"
	for args, want := range map[string]string{
		`version("1.1")`: "true", `version("1.49")`: "true", `version("1.50.0")`: "true",
		`version("1.50.3")`: "true", `version("1.50.4")`: "false", `version("1.51")`: "false",
		`version("1.100")`: "false",
	} {
		got, err := expandExprString(t, h, "cfg", args)
		if err != nil || got != want {
			t.Errorf("override 1.50.3: cfg!(%s) = %q, %v; want %s", args, got, err, want)
		}
	}
	for override, want := range map[string]syntax.RustcVersion{
		"1.60.0-nightly": {Major: 1, Minor: 60}, "1.61": {Major: 1, Minor: 61}, "garbage": {Major: 1, Minor: 102},
		"2.0.1-dev": {Major: 2, Patch: 1}, "1": {Major: 1, Minor: 102}, "1.2.3.4": {Major: 1, Minor: 102},
	} {
		h.crate.Env["RUSTC_OVERRIDE_VERSION_STRING"] = override
		if got := CurrentRustcVersion(h.crate); got != want {
			t.Errorf("override %q: %v, want %v", override, got, want)
		}
	}
}

// exprMetaVarGroup wraps ts in an invisible `$e:expr` delimiter group, as
// the macro_rules transcriber emits a substituted expression fragment.
func exprMetaVarGroup(ts syntax.TokenStream) syntax.TokenStream {
	d := syntax.Delimiter{Kind: syntax.DelimInvisible,
		Origin: syntax.InvisibleOrigin{MetaVar: syntax.MetaVarKind{Tag: syntax.MetaVarExpr}}}
	return syntax.NewTokenStream([]syntax.TokenTree{syntax.NewDelimitedTree(
		syntax.DelimSpanFromSingle(ts.Span()), syntax.DelimSpacing{}, d, ts)})
}

// TestCfgExprMetavar checks that cfg predicates passed through a `$e:expr`
// macro fragment are reparsed as meta items (rustc's AllowExprMetavar::Yes),
// as in ui/macros/cfg-expr.rs.
func TestCfgExprMetavar(t *testing.T) {
	h := newTestHost(t, base.Edition2021)
	for src, want := range map[string]string{`any(true, unix)`: "true", `all(windows, unix)`: "false", `unix`: "true"} {
		args := exprMetaVarGroup(h.lex(src))
		f, err := h.expandBang("cfg", args, args.Span(), FragExpr)
		if err != nil {
			t.Errorf("cfg!($e) with $e = %s: %v", src, err)
			continue
		}
		if got := syntax.ExprToString(f.Expr, nil); got != want {
			t.Errorf("cfg!($e) with $e = %s: %s, want %s", src, got, want)
		}
		inner := exprMetaVarGroup(h.lex(src))
		attr := syntax.MkAttrFromItem(h.sess.AttrIds, syntax.AttrItem{
			Path: syntax.PathFromIdent(base.Ident{Name: "cfg"}),
			Args: syntax.AttrArgs{Kind: syntax.AttrArgsDelimited, Delim: syntax.DelimArgs{
				DSpan: syntax.DelimSpanFromSingle(inner.Span()), Delim: syntax.Paren, Tokens: inner}},
		}, syntax.TokenStream{}, syntax.AttrOuter, inner.Span())
		keep, err := h.cx().configureAttrs([]*syntax.Attribute{attr})
		if err != nil || (keep != (want == "true")) {
			t.Errorf("#[cfg($e)] with $e = %s: keep=%v %v", src, keep, err)
		}
	}
}

func TestEiiStructure(t *testing.T) {
	h := newTestHost(t, base.Edition2021)
	h.enter("eii", base.MacroAttr, base.Span{})
	apply := func(attr, item string) ([]Annotatable, error) {
		meta, err := syntax.NewParser(h.sess, h.lex(attr)).ParseMetaItem(true)
		if err != nil {
			t.Fatal(err)
		}
		name := lastSeg(&meta.Path)
		b, ok := Lookup(name)
		if !ok {
			b, _ = Lookup("eii_shared_macro")
		}
		return b.Attr(h.cx(), meta.Span, meta, ItemAnnotatable(parseItem(t, h, item)), false)
	}
	res, err := apply(`unsafe(my_eii(default))`, `fn f() {}`)
	if err != nil {
		t.Fatal(err)
	}
	impl := res[0].Item.Kind.(*syntax.Fn).EiiImpl
	if impl == nil || !impl.IsDefault || impl.ImplSafety.Kind != syntax.SafetyUnsafe || impl.KnownEiiMacroResolution != nil {
		t.Errorf("eii impl %+v", impl)
	}
	res, err = apply(`eii`, `pub fn d(x: u8) { }`)
	if err != nil || len(res) != 3 {
		t.Fatalf("eii with default: %v %v", res, err)
	}
	def := res[0].Item.Kind.(*syntax.ConstItem).Body.Kind.(*syntax.ExprBlock).Block.Stmts[0].Kind.(*syntax.StmtItem).Item
	di := def.Kind.(*syntax.Fn).EiiImpl
	if !di.IsDefault || syntax.PathToString(di.KnownEiiMacroResolution, nil) != "self::d" {
		t.Errorf("default impl %+v", di)
	}
	for _, tc := range []struct{ attr, item, want string }{
		{`eii`, `static S: u8 = 1;`, "`#[eii]` requires the name as an explicit argument when used on a static"},
		{`eii(x)`, `static mut S: u8 = 1;`, "`#[eii]` cannot be used on mutable statics"},
		{`eii(x)`, `#[eii] fn f();`, "`#[eii]` can only be specified once"},
		{`eii(a, b)`, `fn f();`, "`#[eii]` expected no arguments or a single argument"},
		{`eii`, `struct S;`, "`#[eii]` is only valid on functions and statics"},
		{`eii`, `#[inline] fn f();`, "`#[inline]` is not supported on externally implementable items"},
		{`eii_declaration(a, "safe")`, `macro m() {}`, `expected this argument to be "unsafe"`},
		{`eii_declaration(a)`, `fn f() {}`, "`#[eii_declaration(...)]` is only valid on macros"},
	} {
		if _, err := apply(tc.attr, tc.item); err == nil || err.Error() != tc.want {
			t.Errorf("#[%s] %s: %v, want %q", tc.attr, tc.item, err, tc.want)
		}
	}
}

// TestRustdocSkipBodyLazy checks that a skeleton-parsed (lazy) body is
// forced before being wrapped.
func TestRustdocSkipBodyLazy(t *testing.T) {
	h := newTestHost(t, base.Edition2021)
	it := parseItem(t, h, `fn f() -> u8 { 1 }`)
	fn := it.Kind.(*syntax.Fn)
	group := &syntax.Delimited{DSpan: syntax.DelimSpanFromSingle(fn.Body.Span), Delim: syntax.Brace,
		Stream: h.lex(`1`)}
	fn.Lazy = &syntax.LazyBody{Group: group, Tokens: syntax.NewTokenStream([]syntax.TokenTree{{Group: group}}), Span: fn.Body.Span}
	fn.Body = nil
	meta, _ := syntax.NewParser(h.sess, h.lex(`rustdoc_skip_body`)).ParseMetaItem(false)
	b, _ := Lookup("rustdoc_skip_body")
	res, err := b.Attr(h.cx(), meta.Span, meta, ItemAnnotatable(it), false)
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(strings.Fields(syntax.ItemToString(res[0].Item, nil)), " ")
	if want := "fn f() -> u8 { #[cfg(doc)] loop {} #[cfg(not(doc))] { 1 } }"; got != want {
		t.Errorf("rustdoc_skip_body on lazy body: %q, want %q", got, want)
	}
	if res[0].Item.Kind.(*syntax.Fn).Lazy != nil {
		t.Errorf("Lazy not cleared")
	}
}
