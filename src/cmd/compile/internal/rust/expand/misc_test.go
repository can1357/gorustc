package expand

import (
	"strings"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/session"
	"testing"

	"cmd/compile/internal/rust/builtinmac"
	"cmd/compile/internal/rust/syntax"
)

func TestRecursionLimit(t *testing.T) {
	cases := []struct {
		src, err string
	}{
		{"macro_rules! r { () => { r!() } }\nfn f() { r!() }\n", "recursion limit reached while expanding `r!`"},
		{"#![recursion_limit = \"4\"]\nmacro_rules! d { () => {0}; (x $($r:tt)*) => { d!($($r)*) } }\nfn f() -> u8 { d!(x x x x) }\n",
			"recursion limit reached while expanding `d!`"},
		{"#![recursion_limit = \"4\"]\nmacro_rules! d { () => {0}; (x $($r:tt)*) => { d!($($r)*) } }\nfn f() -> u8 { d!(x x x) }\n", ""},
		{"#![cfg_attr(unix, recursion_limit = \"3\")]\nmacro_rules! d { () => {0}; (x $($r:tt)*) => { d!($($r)*) } }\nfn f() -> u8 { d!(x x x) }\n",
			"recursion limit reached"},
	}
	for i, c := range cases {
		_, res, _, err := expandSource(t, c.src, nil)
		switch {
		case c.err == "" && err != nil:
			t.Errorf("case %d: unexpected error %v", i, err)
		case c.err != "" && (err == nil || !strings.Contains(err.Error(), c.err)):
			t.Errorf("case %d: got %v, want %q", i, err, c.err)
		}
		if err == nil && res.RecursionLimit != 4 && strings.Contains(c.src, "\"4\"") {
			t.Errorf("case %d: recursion limit %d", i, res.RecursionLimit)
		}
	}
}

// TestCfgPredicates checks predicate parsing and evaluation, including the
// malformed forms rustc rejects.
func TestCfgPredicates(t *testing.T) {
	cases := []struct {
		pred string
		want bool
		err  bool
	}{
		{"unix", true, false},
		{"windows", false, false},
		{`target_os = "linux"`, true, false},
		{`target_os = "macos"`, false, false},
		{"all()", true, false},
		{"any()", false, false},
		{"not(windows)", true, false},
		{`all(unix, not(windows), any(foo, bar))`, true, false},
		{"true", true, false},
		{"false", false, false},
		{`target(os = "linux", pointer_width = "64")`, true, false},
		{`target(os = "linux", pointer_width = "32")`, false, false},
		{`version("1.80")`, true, false},
		{`version("1.80.1")`, true, false},
		{`version("3.0")`, false, false},
		{`version("1.80-beta")`, false, false},
		{`feature = "a"`, true, false},
		{`feature = "z"`, false, false},
		{"not(unix, windows)", false, true},
		{`"lit"`, false, true},
		{"foo(bar)", false, true},
		{`unix = 1`, false, true},
		{`self`, false, true},
	}
	cx := NewExtCtxt(Config{Sess: syntax.NewParseSess(base.NewSourceMap()), Crate: testSessCrate()}, nil, 128)
	for _, c := range cases {
		src := "#[cfg(" + c.pred + ")] fn f() {}"
		ts, err := syntax.Lex(src, 1, syntax.LexOptions{})
		if err != nil {
			t.Fatal(err)
		}
		p := syntax.NewParser(cx.Sess, ts)
		attrs, err := p.ParseOuterAttributes()
		if err != nil {
			t.Fatal(err)
		}
		ok, _, err := cx.strip.cfgTrue(attrs[0])
		if (err != nil) != c.err {
			t.Errorf("cfg(%s): error %v, want error %v", c.pred, err, c.err)
			continue
		}
		if err == nil && ok != c.want {
			t.Errorf("cfg(%s) = %v, want %v", c.pred, ok, c.want)
		}
	}
}

// TestFragmentKinds checks placeholders and annotatable conversion for
// every fragment kind.
func TestFragmentKinds(t *testing.T) {
	for k := builtinmac.FragOptExpr; k <= builtinmac.FragCrate; k++ {
		f := placeholder(k, 42, nil)
		if f.Kind != k {
			t.Errorf("placeholder kind %v", k)
		}
		inner := placeholder(k, 43, nil)
		pe := &placeholderExpander{expanded: map[syntax.NodeId]*AstFragment{42: &inner}}
		mutVisitFragment(&f, pe)
		if len(pe.expanded) != 0 {
			t.Errorf("fragment kind %s: placeholder not replaced", k.Name())
		}
	}
}

// TestNodeIdsUnique checks NodeId assignment through nested expansions.
func TestNodeIdsUnique(t *testing.T) {
	src := "macro_rules! m { ($($i:ident),*) => { $(fn $i() { let _x = [1, 2]; n!(); })* } }\nmacro_rules! n { () => { let _y = (3, [4]); } }\nm!(a, b, c);\nfn g() { m!(d); }\n"
	_, res, _, err := expandSource(t, src, nil)
	if err != nil {
		t.Fatal(err)
	}
	checkNodeIds(t, res.Crate)
}

func testSessCrate() *session.Crate {
	return &session.Crate{Name: "t", Cfg: testCfg(), Edition: base.Edition2021}
}
