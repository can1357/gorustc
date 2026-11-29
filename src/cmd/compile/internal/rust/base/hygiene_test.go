package base

import (
	"slices"
	"sync"
	"testing"
)

func span(lo, hi Pos, c SyntaxCtxt) Span { return Span{Lo: lo, Hi: hi, Ctxt: c} }

// macroExpn registers the expansion of macro name, invoked at callSite from
// inside expansion parent.
func macroExpn(kind MacroKind, name string, parent ExpnId, callSite Span, ed Edition, def DefId) ExpnId {
	d := DefaultExpnData(MacroExpnKind(kind, name), callSite, ed, def, NoDef)
	d.Parent = parent
	return NewExpn(d)
}

func expectICE(t *testing.T, what string, f func()) {
	t.Helper()
	defer func() {
		t.Helper()
		if _, ok := recover().(*ICE); !ok {
			t.Errorf("%s: did not panic with *ICE", what)
		}
	}()
	f()
}

func expectMarks(t *testing.T, what string, c SyntaxCtxt, want ...Mark) {
	t.Helper()
	if got := c.Marks(); !slices.Equal(got, want) {
		t.Errorf("%s: marks = %v, want %v", what, got, want)
	}
}

func eq[T comparable](t *testing.T, what string, got, want T) {
	t.Helper()
	if got != want {
		t.Errorf("%s = %v, want %v", what, got, want)
	}
}

func TestRootContext(t *testing.T) {
	eq(t, "root macros20", RootCtxt.NormalizeToMacros20(), RootCtxt)
	eq(t, "root macro_rules", RootCtxt.NormalizeToMacroRules(), RootCtxt)
	eq(t, "root outer expn", RootCtxt.OuterExpn(), RootExpn)
	eq(t, "root outer mark", RootCtxt.OuterMark(), Mark{RootExpn, Opaque})
	eq(t, "root parent", RootCtxt.Parent(), RootCtxt)
	expectMarks(t, "root", RootCtxt)
	d := RootExpn.ExpnData()
	if !d.IsRoot() || d.MacroDefId.IsValid() || d.ParentModule.IsValid() || d.Kind.Descr() != "{{root}}" {
		t.Errorf("root expansion data = %+v", d)
	}
	c := RootCtxt
	eq(t, "root RemoveMark", c.RemoveMark(), RootExpn)
	eq(t, "root after RemoveMark", c, RootCtxt)
	eq(t, "root descendant of root", RootExpn.IsDescendantOf(RootExpn), true)
	if _, ok := RootExpn.ExpansionCause(); ok {
		t.Errorf("root expansion has a cause")
	}
	expectICE(t, "apply root mark", func() { RootCtxt.ApplyMark(RootExpn, Opaque) })
}

func TestExpnCreation(t *testing.T) {
	e := FreshExpn()
	expectICE(t, "data before set", func() { e.ExpnData() })
	data := DefaultExpnData(MacroExpnKind(MacroBang, "m"), span(10, 15, RootCtxt), Edition2021, DefId{1, 3}, DefId{1, 0})
	data.DefSite = span(1, 4, RootCtxt)
	data.LocalInnerMacros = true
	e.SetExpnData(data)
	if got := e.ExpnData(); *got != data {
		t.Errorf("ExpnData = %+v, want %+v", *got, data)
	}
	eq(t, "CallSite", e.CallSite(), span(10, 15, RootCtxt))
	eq(t, "DefSite", e.DefSite(), span(1, 4, RootCtxt))
	expectICE(t, "reset data", func() { e.SetExpnData(data) })
	expectICE(t, "root kind", func() { NewExpn(ExpnData{}) })
	expectICE(t, "set root data", func() { RootExpn.SetExpnData(data) })
	expectICE(t, "invalid expn", func() { ExpnId(1 << 31).ExpnData() })
	expectICE(t, "invalid ctxt", func() { SyntaxCtxt(1 << 29).NormalizeToMacros20() })

	e2 := NewExpn(data)
	if e2 == e || e2.ExpnData() == e.ExpnData() {
		t.Errorf("NewExpn reused id or data: %v %v", e, e2)
	}
}

// TestNormalization checks the normalizations of marks of each
// transparency: macro_rules (semi-opaque) marks vanish under macros 2.0
// normalization only, `macro` (opaque) marks survive both, transparent marks
// survive neither.
func TestNormalization(t *testing.T) {
	call := span(1, 5, RootCtxt)
	def := DefId{0, 1}
	eRules := macroExpn(MacroBang, "rules", RootExpn, call, Edition2021, def)
	eMacro := macroExpn(MacroBang, "decl", RootExpn, call, Edition2021, def)
	eTrans := macroExpn(MacroAttr, "pm", RootExpn, call, Edition2021, def)

	cr := RootCtxt.ApplyMark(eRules, SemiOpaque)
	cm := RootCtxt.ApplyMark(eMacro, Opaque)
	ct := RootCtxt.ApplyMark(eTrans, Transparent)
	eq(t, "interned", RootCtxt.ApplyMark(eRules, SemiOpaque), cr)
	if cr == cm || cr == ct || cm == ct || cr == RootCtxt {
		t.Fatalf("contexts not distinct: %v %v %v", cr, cm, ct)
	}
	eq(t, "rules macros20", cr.NormalizeToMacros20(), RootCtxt)
	eq(t, "rules macro_rules", cr.NormalizeToMacroRules(), cr)
	eq(t, "macro macros20", cm.NormalizeToMacros20(), cm)
	eq(t, "macro macro_rules", cm.NormalizeToMacroRules(), cm)
	eq(t, "transparent macros20", ct.NormalizeToMacros20(), RootCtxt)
	eq(t, "transparent macro_rules", ct.NormalizeToMacroRules(), RootCtxt)

	// [macro, rules, transparent]
	x := cm.ApplyMark(eRules, SemiOpaque)
	y := x.ApplyMark(eTrans, Transparent)
	expectMarks(t, "y", y, Mark{eMacro, Opaque}, Mark{eRules, SemiOpaque}, Mark{eTrans, Transparent})
	eq(t, "y macro_rules", y.NormalizeToMacroRules(), x)
	eq(t, "y macros20", y.NormalizeToMacros20(), cm)
	eq(t, "x macros20", x.NormalizeToMacros20(), cm)
	// [rules, macro]: the opaque mark is re-based on the normalized parent.
	z := cr.ApplyMark(eMacro, Opaque)
	expectMarks(t, "z", z, Mark{eRules, SemiOpaque}, Mark{eMacro, Opaque})
	eq(t, "z macros20", z.NormalizeToMacros20(), cm)
	eq(t, "z macro_rules", z.NormalizeToMacroRules(), z)
	// [transparent, rules, macro]
	w := ct.ApplyMark(eRules, SemiOpaque).ApplyMark(eMacro, Opaque)
	eq(t, "w macro_rules", w.NormalizeToMacroRules(), z)
	eq(t, "w macros20", w.NormalizeToMacros20(), cm)
	for _, c := range []SyntaxCtxt{cr, cm, ct, x, y, z, w} {
		n2, nr := c.NormalizeToMacros20(), c.NormalizeToMacroRules()
		if n2.NormalizeToMacros20() != n2 || nr.NormalizeToMacroRules() != nr || nr.NormalizeToMacros20() != n2 {
			t.Errorf("normalization of %v not idempotent", c)
		}
	}

	at := func(c SyntaxCtxt) Ident { return Ident{"x", span(50, 51, c)} }
	plain := at(RootCtxt)
	// macro_rules: items unhygienic, locals hygienic.
	eq(t, "rules item key", at(cr).Macros20Key(), plain.Macros20Key())
	if at(cr).MacroRulesKey() == plain.MacroRulesKey() {
		t.Errorf("macro_rules local key equals plain key")
	}
	// macro: both hygienic.
	if at(cm).Macros20Key() == plain.Macros20Key() || at(cm).MacroRulesKey() == plain.MacroRulesKey() {
		t.Errorf("macro 2.0 keys equal plain keys")
	}
	// transparent: neither.
	eq(t, "transparent item key", at(ct).Macros20Key(), plain.Macros20Key())
	eq(t, "transparent local key", at(ct).MacroRulesKey(), plain.MacroRulesKey())
	if at(ct).Key() == plain.Key() || at(ct).Eq(plain) || !at(ct).Eq(at(ct)) {
		t.Errorf("exact key/Eq ignores the context")
	}
	eq(t, "Ident.NormalizeToMacroRules", at(y).NormalizeToMacroRules().Span.Ctxt, x)
	eq(t, "Ident.NormalizeToMacros20", at(y).NormalizeToMacros20().Span.Ctxt, cm)
	eq(t, "Span.NormalizeToMacros20", span(3, 4, y).NormalizeToMacros20(), span(3, 4, cm))
	eq(t, "Span.NormalizeToMacroRules", span(3, 4, y).NormalizeToMacroRules(), span(3, 4, x))
}

// TestSiteContexts checks def-site, call-site and mixed-site contexts of a
// macro (proc or built-in) invoked from plain code, from a macro 2.0
// expansion and from a macro_rules expansion.
func TestSiteContexts(t *testing.T) {
	def := DefId{2, 1}
	s := span(200, 205, RootCtxt)

	ep := macroExpn(MacroAttr, "pm", RootExpn, span(100, 110, RootCtxt), Edition2018, def)
	d, c, m := s.WithDefSiteCtxt(ep), s.WithCallSiteCtxt(ep), s.WithMixedSiteCtxt(ep)
	for _, x := range []Span{d, c, m} {
		if x.Lo != s.Lo || x.Hi != s.Hi || !x.FromExpansion() {
			t.Errorf("site span %v lost its location", x)
		}
	}
	expectMarks(t, "def site", d.Ctxt, Mark{ep, Opaque})
	expectMarks(t, "call site", c.Ctxt, Mark{ep, Transparent})
	expectMarks(t, "mixed site", m.Ctxt, Mark{ep, SemiOpaque})
	eq(t, "def site macros20", d.Ctxt.NormalizeToMacros20(), d.Ctxt)
	eq(t, "call site macro_rules", c.Ctxt.NormalizeToMacroRules(), RootCtxt)
	eq(t, "mixed site macros20", m.Ctxt.NormalizeToMacros20(), RootCtxt)
	eq(t, "mixed site macro_rules", m.Ctxt.NormalizeToMacroRules(), m.Ctxt)

	// Invoked inside the expansion of `macro m2`: non-opaque site contexts
	// are re-based on the call site's context.
	e2 := macroExpn(MacroBang, "m2", RootExpn, span(100, 110, RootCtxt), Edition2021, DefId{0, 2})
	c2 := RootCtxt.ApplyMark(e2, Opaque)
	eIn := macroExpn(MacroAttr, "pm", e2, span(300, 310, c2), Edition2018, def)
	expectMarks(t, "def site in m2", s.WithDefSiteCtxt(eIn).Ctxt, Mark{eIn, Opaque})
	expectMarks(t, "call site in m2", s.WithCallSiteCtxt(eIn).Ctxt, Mark{e2, Opaque}, Mark{eIn, Transparent})
	expectMarks(t, "mixed site in m2", s.WithMixedSiteCtxt(eIn).Ctxt, Mark{e2, Opaque}, Mark{eIn, SemiOpaque})
	if got := s.WithCallSiteCtxt(eIn).Ctxt.NormalizeToMacros20(); got != c2 {
		t.Errorf("call-site tokens in m2 normalize to %v, want m2's context %v", got, c2)
	}

	// Invoked inside a macro_rules expansion: mixed site normalizes the call
	// site to macros 2.0 (root here), call site to macro_rules.
	er := macroExpn(MacroBang, "rules", RootExpn, span(100, 110, RootCtxt), Edition2021, DefId{0, 3})
	cr := RootCtxt.ApplyMark(er, SemiOpaque)
	ex := macroExpn(MacroBang, "builtin", er, span(400, 410, cr), Edition2021, def)
	expectMarks(t, "mixed site in rules", s.WithMixedSiteCtxt(ex).Ctxt, Mark{ex, SemiOpaque})
	cs := s.WithCallSiteCtxt(ex).Ctxt
	expectMarks(t, "call site in rules", cs, Mark{er, SemiOpaque}, Mark{ex, Transparent})
	eq(t, "call site in rules macro_rules", cs.NormalizeToMacroRules(), cr)
}

// TestApplyMarkLegacyInteraction models tests/ui/hygiene/legacy_interaction.rs:
//
//	// crate legacy_interaction
//	macro_rules! m { () => { fn f() {} /* (1) */ g() /* (2) */ } }
//
//	mod def_site {
//	    pub macro m2() {
//	        ::legacy_interaction::m!();
//	        f();       // resolves to (1)
//	        fn g() {}  // (2) resolves to this, not to (4)
//	    }
//	}
//	mod use_site {
//	    fn test() {
//	        fn f() -> bool { true } // (3)
//	        fn g() -> bool { true } // (4)
//	        ::def_site::m2!();
//	        let _: bool = f(); // (3)
//	        let _: bool = g(); // (4)
//	    }
//	}
func TestApplyMarkLegacyInteraction(t *testing.T) {
	mDef := DefId{7, 1}
	e2 := macroExpn(MacroBang, "def_site::m2", RootExpn, span(1000, 1010, RootCtxt), Edition2015, DefId{0, 5})
	c2 := RootCtxt.ApplyMark(e2, Opaque) // tokens of m2's body
	e1 := macroExpn(MacroBang, "::legacy_interaction::m", e2, span(1020, 1040, c2), Edition2015, mDef)
	c21 := RootCtxt.ApplyMark(e1, SemiOpaque) // tokens of m's body
	expectMarks(t, "m's tokens", c21, Mark{e2, Opaque}, Mark{e1, SemiOpaque})
	eq(t, "m's tokens parent", c21.Parent(), c2)
	eq(t, "m's tokens macros20", c21.NormalizeToMacros20(), c2)

	id := func(name string, c SyntaxCtxt) Ident { return Ident{name, span(1, 2, c)} }
	f1, fUse, f3 := id("f", c21), id("f", c2), id("f", RootCtxt)
	eq(t, "f() in m2 -> (1)", fUse.Macros20Key(), f1.Macros20Key())
	if f3.Macros20Key() == f1.Macros20Key() {
		t.Errorf("(1) and (3) collide")
	}
	g2, gDef, g4 := id("g", c21), id("g", c2), id("g", RootCtxt)
	eq(t, "g() in m -> m2's g", g2.Macros20Key(), gDef.Macros20Key())
	if g2.Macros20Key() == g4.Macros20Key() {
		t.Errorf("(2) resolves to (4)")
	}

	// `$crate` in m's body still refers to m's crate: the prepended opaque
	// mark of m2 is ignored.
	mark, ok := CrateRootMark(id("$crate", c21))
	if !ok || mark != e1 {
		t.Errorf("CrateRootMark($crate in m) = %v %v, want %v", mark, ok, e1)
	}

	// The same macro invoked from plain code gets just its own mark.
	e1b := macroExpn(MacroBang, "m", RootExpn, span(1100, 1105, RootCtxt), Edition2015, mDef)
	expectMarks(t, "m from plain code", RootCtxt.ApplyMark(e1b, SemiOpaque), Mark{e1b, SemiOpaque})
}

// TestApplyMarkNestedMacroRules covers macro_rules definitions produced by
// macros: their bodies carry the defining expansion's marks, which ApplyMark
// re-applies on top of a macro 2.0 call site.
func TestApplyMarkNestedMacroRules(t *testing.T) {
	// macro m2() { macro_rules! inner { () => { fn x() {} } } inner!(); }
	e2 := macroExpn(MacroBang, "m2", RootExpn, span(10, 15, RootCtxt), Edition2021, DefId{0, 1})
	c2 := RootCtxt.ApplyMark(e2, Opaque)
	ei := macroExpn(MacroBang, "inner", e2, span(40, 48, c2), Edition2021, DefId{0, 2})
	ci := c2.ApplyMark(ei, SemiOpaque)
	expectMarks(t, "inner's tokens", ci, Mark{e2, Opaque}, Mark{e2, Opaque}, Mark{ei, SemiOpaque})
	c22 := c2.ApplyMark(e2, Opaque)
	eq(t, "inner's tokens parent", ci.Parent(), c22)
	eq(t, "inner's tokens macros20", ci.NormalizeToMacros20(), c22)
	if m, ok := CrateRootMark(Ident{"$crate", span(1, 2, ci)}); !ok || m != ei {
		t.Errorf("CrateRootMark($crate in inner) = %v %v, want %v", m, ok, ei)
	}

	// macro_rules! a { () => { macro_rules! b { () => { $crate::y!() } } b!(); } }
	// invoked from plain code: the call site of b normalizes to the root
	// under macros 2.0, so b's mark is applied directly.
	ea := macroExpn(MacroBang, "a", RootExpn, span(60, 65, RootCtxt), Edition2015, DefId{3, 1})
	ca := RootCtxt.ApplyMark(ea, SemiOpaque)
	eb := macroExpn(MacroBang, "b", ea, span(70, 75, ca), Edition2015, DefId{0, 9})
	cb := ca.ApplyMark(eb, SemiOpaque)
	expectMarks(t, "b's tokens", cb, Mark{ea, SemiOpaque}, Mark{eb, SemiOpaque})
	eq(t, "b's tokens parent", cb.Parent(), ca)
	// `$crate` was written in a's definition: it names a's crate.
	if m, ok := CrateRootMark(Ident{"$crate", span(1, 2, cb)}); !ok || m != ea {
		t.Errorf("CrateRootMark($crate in b) = %v %v, want %v", m, ok, ea)
	}
	if _, ok := CrateRootMark(Ident{"$crate", span(1, 2, RootCtxt)}); ok {
		t.Errorf("CrateRootMark($crate at root) found a mark")
	}
	// A transparent mark on top is stripped first.
	et := macroExpn(MacroAttr, "pm", RootExpn, span(80, 85, RootCtxt), Edition2021, DefId{4, 1})
	if m, ok := CrateRootMark(Ident{"$crate", span(1, 2, cb.ApplyMark(et, Transparent))}); !ok || m != ea {
		t.Errorf("CrateRootMark($crate under transparent) = %v %v, want %v", m, ok, ea)
	}
	// Only opaque marks: the innermost of the trailing opaque run.
	if m, ok := CrateRootMark(Ident{"$crate", span(1, 2, c22)}); !ok || m != e2 {
		t.Errorf("CrateRootMark($crate in [m2, m2]) = %v %v, want %v", m, ok, e2)
	}
}

func TestCrateRootMarkPathRoot(t *testing.T) {
	ea := macroExpn(MacroBang, "a", RootExpn, span(10, 11, RootCtxt), Edition2021, DefId{1, 1})
	eb := macroExpn(MacroBang, "b", ea, span(20, 21, RootCtxt.ApplyMark(ea, Opaque)), Edition2021, DefId{2, 1})
	er := macroExpn(MacroBang, "r", RootExpn, span(30, 31, RootCtxt), Edition2021, DefId{3, 1})
	ab := RootCtxt.ApplyMark(ea, Opaque).ApplyMark(eb, Opaque)
	// `crate::x` in macro 2.0 output: every mark is removed, the last one
	// removed (innermost) decides.
	if m, ok := CrateRootMark(Ident{"crate", span(1, 2, ab)}); !ok || m != ea {
		t.Errorf("CrateRootMark(crate in [a, b]) = %v %v, want %v", m, ok, ea)
	}
	// In macro_rules output `crate` is unhygienic.
	if _, ok := CrateRootMark(Ident{"crate", span(1, 2, RootCtxt.ApplyMark(er, SemiOpaque))}); ok {
		t.Errorf("CrateRootMark(crate in macro_rules) found a mark")
	}
}

// TestAdjust reproduces the example in the doc comment of rustc's
// SyntaxContext::adjust:
//
//	mod foo { pub fn f() {} }  // `f`'s context is empty
//	m!(f);
//	macro m($f:ident) {
//	    mod bar {
//	        pub fn f() {}      // `f`'s context has a single mark from `m`
//	        pub fn $f() {}     // `$f`'s context is empty
//	    }
//	    foo::f();  // the mark is removed: resolves to `::foo::f`
//	    bar::f();  // unchanged: resolves to `::bar::f`
//	    bar::$f(); // unchanged: resolves to `::bar::$f`
//	}
func TestAdjust(t *testing.T) {
	em := macroExpn(MacroBang, "m", RootExpn, span(10, 15, RootCtxt), Edition2021, DefId{0, 1})
	cm := RootCtxt.ApplyMark(em, Opaque)
	fooExpn, barExpn := RootExpn, em // expansions that defined the modules

	c := cm
	scope, ok := c.Adjust(fooExpn)
	if c != RootCtxt || !ok || scope != em {
		t.Errorf("foo::f: ctxt %v scope %v %v, want root, %v", c, scope, ok, em)
	}
	c = cm
	if _, ok := c.Adjust(barExpn); ok || c != cm {
		t.Errorf("bar::f: adjusted to %v", c)
	}
	c = RootCtxt
	if _, ok := c.Adjust(barExpn); ok || c != RootCtxt {
		t.Errorf("bar::$f: adjusted to %v", c)
	}

	// Span and Ident forms; NormalizeToMacros20AndAdjust strips a
	// macro_rules mark first.
	s := span(5, 6, cm)
	if scope, ok := s.Adjust(fooExpn); !ok || scope != em || s.Ctxt != RootCtxt {
		t.Errorf("Span.Adjust = %v %v %v", s, scope, ok)
	}
	er := macroExpn(MacroBang, "r", em, span(20, 25, cm), Edition2021, DefId{0, 2})
	s = span(5, 6, cm.ApplyMark(er, SemiOpaque))
	if scope, ok := s.NormalizeToMacros20AndAdjust(fooExpn); !ok || scope != em || s.Ctxt != RootCtxt {
		t.Errorf("Span.NormalizeToMacros20AndAdjust = %v %v %v", s, scope, ok)
	}
	if !em.IsDescendantOf(RootExpn) || !er.IsDescendantOf(em) || em.IsDescendantOf(er) || !er.IsDescendantOf(er) {
		t.Errorf("IsDescendantOf wrong")
	}
	if !er.OuterExpnIsDescendantOf(cm) || em.OuterExpnIsDescendantOf(RootCtxt.ApplyMark(er, Opaque)) || !em.OuterExpnIsDescendantOf(RootCtxt) {
		t.Errorf("OuterExpnIsDescendantOf wrong")
	}
	s = span(5, 6, cm)
	eq(t, "Span.RemoveMark", s.RemoveMark(), em)
	eq(t, "Span after RemoveMark", s.Ctxt, RootCtxt)
}

// globExample builds the expansions of the example in the doc comment of
// rustc's SyntaxContext::glob_adjust:
//
//	m!(f);
//	macro m($i:ident) {
//	    mod foo {
//	        pub fn f() {}  // `f`'s context has a single mark from `m`
//	        pub fn $i() {} // `$i`'s context is empty
//	    }
//	    n!(f);
//	    macro n($j:ident) {
//	        use foo::*;
//	        f();  // marks from `m` and `n`; glob_adjust removes `n`'s: `foo::f`
//	        $i(); // mark from `n`, which glob_adjust removes: `foo::$i`
//	        $j(); // mark from `m`: cannot be glob-adjusted, resolution error
//	    }
//	}
func globExample() (em, en ExpnId, cm, cn, cmn SyntaxCtxt) {
	em = macroExpn(MacroBang, "m", RootExpn, span(10, 15, RootCtxt), Edition2021, DefId{0, 1})
	cm = RootCtxt.ApplyMark(em, Opaque)
	en = macroExpn(MacroBang, "n", em, span(30, 35, cm), Edition2021, DefId{0, 2})
	cn = RootCtxt.ApplyMark(en, Opaque)
	cmn = cm.ApplyMark(en, Opaque)
	return
}

func TestGlobAdjust(t *testing.T) {
	em, en, cm, cn, cmn := globExample()
	fooExpn := em
	glob := span(40, 48, cmn) // `use foo::*;` from n's body

	c := cmn // f
	scope, hasScope, ok := c.GlobAdjust(fooExpn, glob)
	if !ok || !hasScope || scope != en || c != cm {
		t.Errorf("f: ctxt %v scope %v %v %v, want %v, scope %v", c, scope, hasScope, ok, cm, en)
	}
	c = cn // $i
	scope, hasScope, ok = c.GlobAdjust(fooExpn, glob)
	if !ok || !hasScope || scope != en || c != RootCtxt {
		t.Errorf("$i: ctxt %v scope %v %v %v, want root, scope %v", c, scope, hasScope, ok, en)
	}
	c = cm // $j
	if _, _, ok := c.GlobAdjust(fooExpn, glob); ok {
		t.Errorf("$j was glob-adjusted")
	}
	// A glob written outside any macro: nothing to remove, no scope.
	c = RootCtxt
	if _, hasScope, ok := c.GlobAdjust(RootExpn, span(1, 2, RootCtxt)); !ok || hasScope || c != RootCtxt {
		t.Errorf("plain glob: %v %v %v", c, hasScope, ok)
	}
	// A context that Adjust would change cannot be glob-adjusted.
	c = cm
	if _, _, ok := c.GlobAdjust(RootExpn, span(1, 2, RootCtxt)); ok {
		t.Errorf("hygienic name glob-adjusted into a plain module")
	}
	s := span(1, 2, cmn)
	if scope, _, ok := s.GlobAdjust(fooExpn, glob); !ok || scope != en || s.Ctxt != cm {
		t.Errorf("Span.GlobAdjust = %v %v %v", s, scope, ok)
	}
}

// TestReverseGlobAdjust checks rustc's documented property: when
// reverse_glob_adjust succeeds with scope s, glob_adjust of the result
// succeeds with s and gives back the original context.
func TestReverseGlobAdjust(t *testing.T) {
	em, en, cm, _, cmn := globExample()
	fooExpn := em
	glob := span(40, 48, cmn)
	for _, orig := range []SyntaxCtxt{cm, RootCtxt} { // foo's `f` and `$i`
		c := orig
		scope, hasScope, ok := c.ReverseGlobAdjust(fooExpn, glob)
		if !ok || !hasScope || scope != en {
			t.Errorf("reverse of %v: scope %v %v %v", orig, scope, hasScope, ok)
			continue
		}
		back := c
		s2, h2, ok2 := back.GlobAdjust(fooExpn, glob)
		if !ok2 || h2 != hasScope || s2 != scope || back != orig {
			t.Errorf("glob_adjust(reverse(%v)) = %v %v %v %v", orig, back, s2, h2, ok2)
		}
	}
	eq(t, "reverse of foo's f", func() SyntaxCtxt { c := cm; c.ReverseGlobAdjust(fooExpn, glob); return c }(), cmn)
	// A context that Adjust would change has no reverse.
	c := cm
	if _, _, ok := c.ReverseGlobAdjust(RootExpn, glob); ok {
		t.Errorf("reverse of an adjustable context succeeded")
	}
	s := span(1, 2, cm)
	if scope, _, ok := s.ReverseGlobAdjust(fooExpn, glob); !ok || scope != en || s.Ctxt != cmn {
		t.Errorf("Span.ReverseGlobAdjust = %v %v %v", s, scope, ok)
	}
}

// TestHygienicEq compares field names as rustc's TyCtxt::hygienic_eq does.
func TestHygienicEq(t *testing.T) {
	em := macroExpn(MacroBang, "m", RootExpn, span(10, 15, RootCtxt), Edition2021, DefId{0, 1})
	cm := RootCtxt.ApplyMark(em, Opaque)
	er := macroExpn(MacroBang, "r", RootExpn, span(20, 25, RootCtxt), Edition2021, DefId{0, 2})
	cr := RootCtxt.ApplyMark(er, SemiOpaque)
	id := func(c SyntaxCtxt) Ident { return Ident{"x", span(1, 2, c)} }

	// struct S { x } defined inside m: x is hygienic.
	if !id(cm).HygienicEq(id(cm), em) {
		t.Errorf("use of m's field inside m fails")
	}
	if id(RootCtxt).HygienicEq(id(cm), em) {
		t.Errorf("use of m's field from outside succeeds")
	}
	// struct S { x } defined outside, used inside m: the mark is adjusted
	// away.
	if !id(cm).HygienicEq(id(RootCtxt), RootExpn) {
		t.Errorf("use of an outside field inside m fails")
	}
	// macro_rules marks are irrelevant for fields.
	if !id(cr).HygienicEq(id(RootCtxt), RootExpn) || !id(RootCtxt).HygienicEq(id(cr), er) {
		t.Errorf("macro_rules mark affects field hygiene")
	}
	if (Ident{"y", span(1, 2, cm)}).HygienicEq(id(cm), em) {
		t.Errorf("different names compare equal")
	}
}

// TestEditionNested checks span editions through nested expansions of
// macros from crates of different editions.
func TestEditionNested(t *testing.T) {
	sm := NewSourceMap()
	src := make([]byte, 100)
	fa := sm.AddFile("a.rs", src, 1, Edition2015) // macro_rules! a
	fb := sm.AddFile("b.rs", src, 2, Edition2018) // macro_rules! b { () => { a!(..) } }
	fc := sm.AddFile("c.rs", src, 3, Edition2021) // b!()
	fd := sm.AddFile("d.rs", src, 4, Edition2024) // macro d

	callB := Span{Lo: fc.Start + 10, Hi: fc.Start + 15}
	eq(t, "plain code in c", callB.Edition(sm), Edition2021)
	eq(t, "plain code in a", Span{Lo: fa.Start, Hi: fa.Start + 1}.Edition(sm), Edition2015)

	eb := macroExpn(MacroBang, "b", RootExpn, callB, Edition2018, DefId{2, 1})
	tokB := Span{Lo: fb.Start + 3, Hi: fb.Start + 4}.ApplyMark(eb, SemiOpaque)
	eq(t, "b's tokens", tokB.Edition(sm), Edition2018)

	callA := Span{Lo: fb.Start + 20, Hi: fb.Start + 25, Ctxt: tokB.Ctxt}
	ea := macroExpn(MacroBang, "a", eb, callA, Edition2015, DefId{1, 1})
	tokA := Span{Lo: fa.Start + 5, Hi: fa.Start + 6}.ApplyMark(ea, SemiOpaque)
	eq(t, "a's tokens", tokA.Edition(sm), Edition2015)
	eq(t, "b's tokens passed to a", tokB.Edition(sm), Edition2018)

	callD := Span{Lo: fa.Start + 30, Hi: fa.Start + 35, Ctxt: tokA.Ctxt}
	ed := macroExpn(MacroBang, "d", ea, callD, Edition2024, DefId{4, 1})
	tokD := Span{Lo: fd.Start + 1, Hi: fd.Start + 2}.ApplyMark(ed, Opaque)
	eq(t, "d's tokens", tokD.Edition(sm), Edition2024)
	// Even a transparent (call-site) mark reports the macro's edition.
	eq(t, "call-site span of d", callD.WithCallSiteCtxt(ed).Edition(sm), Edition2024)
	// A desugaring takes the edition it is given.
	eq(t, "desugaring", callB.MarkWithReason(DesugaringForLoop, callB.Edition(sm)).Edition(sm), Edition2021)

	eq(t, "root ctxt edition", RootCtxt.Edition(Edition2018), Edition2018)
	eq(t, "a's ctxt edition", tokA.Ctxt.Edition(Edition2024), Edition2015)
	expectICE(t, "dummy root span", func() { Span{}.Edition(sm) })
}

// TestMacroBacktrace checks the call-site walks behind file!/line!/column!
// and diagnostics: food!() expands to fruit!(), which expands to grape.
func TestMacroBacktrace(t *testing.T) {
	callFood := span(10, 17, RootCtxt)
	eFood := macroExpn(MacroBang, "food", RootExpn, callFood, Edition2021, DefId{0, 1})
	cFood := RootCtxt.ApplyMark(eFood, SemiOpaque)
	callFruit := span(500, 508, cFood)
	eFruit := macroExpn(MacroBang, "fruit", eFood, callFruit, Edition2021, DefId{0, 2})
	cFruit := RootCtxt.ApplyMark(eFruit, SemiOpaque)
	grape := span(600, 605, cFruit)

	eq(t, "SourceCallsite", grape.SourceCallsite(), callFood)
	eq(t, "SourceCallsite of plain code", callFood.SourceCallsite(), callFood)
	if p, ok := grape.ParentCallsite(); !ok || p != callFruit {
		t.Errorf("ParentCallsite = %v %v", p, ok)
	}
	if _, ok := callFood.ParentCallsite(); ok {
		t.Errorf("plain code has a parent call site")
	}
	if d, ok := grape.SourceCallee(); !ok || d != eFood.ExpnData() {
		t.Errorf("SourceCallee = %+v %v", d, ok)
	}
	if _, ok := callFood.SourceCallee(); ok {
		t.Errorf("plain code has a source callee")
	}
	if bt := grape.MacroBacktrace(); !slices.Equal(bt, []*ExpnData{eFruit.ExpnData(), eFood.ExpnData()}) {
		t.Errorf("MacroBacktrace = %v", bt)
	}
	eq(t, "WalkChain to food", grape.WalkChain(cFood), callFruit)
	eq(t, "WalkChain to root", grape.WalkChain(RootCtxt), callFood)
	if c, ok := eFruit.ExpansionCause(); !ok || c != callFood {
		t.Errorf("ExpansionCause(fruit) = %v %v", c, ok)
	}
	if !grape.FromExpansion() || callFood.FromExpansion() {
		t.Errorf("FromExpansion wrong")
	}

	// Recursive invocations (call site at the previous span's location)
	// are left out.
	e1 := macroExpn(MacroBang, "rec", RootExpn, span(40, 44, RootCtxt), Edition2021, DefId{0, 3})
	e2 := macroExpn(MacroBang, "rec", e1, span(50, 54, RootCtxt.ApplyMark(e1, Opaque)), Edition2021, DefId{0, 3})
	tok := span(40, 44, RootCtxt.ApplyMark(e2, Opaque))
	if bt := tok.MacroBacktrace(); !slices.Equal(bt, []*ExpnData{e2.ExpnData()}) {
		t.Errorf("recursive MacroBacktrace = %v", bt)
	}

	// line!() in a file pulled in by include!() reports its own location.
	eInc := macroExpn(MacroBang, "include", RootExpn, span(60, 80, RootCtxt), Edition2021, DefId{0, 4})
	cInc := RootCtxt.ApplyMark(eInc, Opaque)
	lineCall := span(900, 907, cInc)
	eLine := macroExpn(MacroBang, "line", eInc, lineCall, Edition2021, DefId{0, 5})
	if c, ok := eLine.ExpansionCause(); !ok || c != lineCall {
		t.Errorf("ExpansionCause(line in include) = %v %v, want %v", c, ok, lineCall)
	}
	// line!() inside food's expansion reports food's invocation.
	eLine2 := macroExpn(MacroBang, "line", eFood, span(510, 517, cFood), Edition2021, DefId{0, 5})
	if c, ok := eLine2.ExpansionCause(); !ok || c != callFood {
		t.Errorf("ExpansionCause(line in food) = %v %v, want %v", c, ok, callFood)
	}
}

func TestDesugaringAndKinds(t *testing.T) {
	s := span(10, 20, RootCtxt)
	d := s.MarkWithReason(DesugaringQuestionMark, Edition2021)
	if d.Lo != s.Lo || d.Hi != s.Hi || !d.FromExpansion() {
		t.Errorf("MarkWithReason span = %v", d)
	}
	if k, ok := d.DesugaringKind(); !ok || k != DesugaringQuestionMark {
		t.Errorf("DesugaringKind = %v %v", k, ok)
	}
	if !d.IsDesugaring(DesugaringQuestionMark) || d.IsDesugaring(DesugaringForLoop) || s.IsDesugaring(DesugaringQuestionMark) {
		t.Errorf("IsDesugaring wrong")
	}
	eq(t, "desugaring transparency", d.Ctxt.OuterMark().Transparency, Transparent)
	eq(t, "desugaring macro_rules", d.NormalizeToMacroRules(), s)
	data := d.Ctxt.OuterExpnData()
	if data.CallSite != s || data.MacroDefId.IsValid() || data.Kind.Descr() != "desugaring of QuestionMark" {
		t.Errorf("desugaring data = %+v", data)
	}
	if !s.MarkWithReason(DesugaringAwait, Edition2021).IsFromAsyncAwait() || d.IsFromAsyncAwait() {
		t.Errorf("IsFromAsyncAwait wrong")
	}
	ed := macroExpn(MacroDerive, "Clone", RootExpn, s, Edition2021, DefId{0, 1})
	if !s.WithCallSiteCtxt(ed).InDeriveExpansion() || d.InDeriveExpansion() || s.InDeriveExpansion() {
		t.Errorf("InDeriveExpansion wrong")
	}
	for k, want := range map[ExpnKind]string{
		MacroExpnKind(MacroBang, "m"):         "m!",
		MacroExpnKind(MacroAttr, "a"):         "#[a]",
		MacroExpnKind(MacroDerive, "Clone"):   "#[derive(Clone)]",
		AstPassExpnKind(AstPassStdImports):    "standard library imports",
		DesugaringExpnKind(DesugaringForLoop): "desugaring of ForLoop",
	} {
		eq(t, "Descr", k.Descr(), want)
	}
	eq(t, "expanded format literal", DesugaringFormatLiteralExpanded.String(), "FormatLiteral")
	if !DesugaringFormatLiteralExpanded.IsFormatLiteral() || DesugaringRangeExpr.IsFormatLiteral() {
		t.Errorf("IsFormatLiteral wrong")
	}
	eq(t, "fallback rules", TransparencyFallback(true), SemiOpaque)
	eq(t, "fallback macro", TransparencyFallback(false), Opaque)
}

func ctxtCountForTest() uint32 {
	hyg.ctxtMu.Lock()
	defer hyg.ctxtMu.Unlock()
	return hyg.nctxt
}

// TestConcurrentInterning creates expansions and applies marks from many
// goroutines and checks that every goroutine sees the same contexts and
// that no (parent, expn, transparency) key was interned twice.
func TestConcurrentInterning(t *testing.T) {
	const goroutines = 16
	const rounds = 300
	before := ctxtCountForTest()

	e0 := macroExpn(MacroBang, "m2", RootExpn, span(1, 2, RootCtxt), Edition2021, DefId{0, 1})
	c0 := RootCtxt.ApplyMark(e0, Opaque)
	var shared []ExpnId
	for i := range 24 {
		call := span(10, 11, RootCtxt)
		if i%3 == 0 {
			call.Ctxt = c0 // invoked inside a macro 2.0: re-marking
		}
		shared = append(shared, macroExpn(MacroBang, "s", e0, call, Edition2021, DefId{0, DefIndex(i)}))
	}
	transparency := func(i int) Transparency { return Transparency(i % 3) }
	chain := func(i int) []SyntaxCtxt {
		var out []SyntaxCtxt
		c := RootCtxt
		for j := range 4 {
			k := (i*7 + j*5) % len(shared)
			c = c.ApplyMark(shared[k], transparency(i+j))
			out = append(out, c, c.NormalizeToMacros20(), c.NormalizeToMacroRules())
		}
		return out
	}

	results := make([][][]SyntaxCtxt, goroutines)
	own := make([][]ExpnId, goroutines)
	var wg sync.WaitGroup
	for g := range goroutines {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res := make([][]SyntaxCtxt, rounds)
			for r := range rounds {
				i := (r + g*rounds/goroutines) % rounds // different start per goroutine
				res[i] = chain(i)
				e := macroExpn(MacroBang, "own", e0, span(5, 6, res[i][0]), Edition2021, DefId{1, DefIndex(r)})
				own[g] = append(own[g], e)
				c := res[i][len(res[i])-3].ApplyMark(e, transparency(r))
				if c.OuterExpn() != e || c.OuterExpnData() != e.ExpnData() {
					t.Errorf("goroutine %d: outer expansion of fresh mark wrong", g)
				}
			}
			results[g] = res
		}()
	}
	wg.Wait()

	for g := 1; g < goroutines; g++ {
		for i := range rounds {
			if !slices.Equal(results[g][i], results[0][i]) {
				t.Fatalf("goroutine %d round %d: %v, goroutine 0: %v", g, i, results[g][i], results[0][i])
			}
		}
	}
	seenExpn := map[ExpnId]bool{}
	for _, es := range own {
		for _, e := range es {
			if seenExpn[e] {
				t.Fatalf("expansion %v handed out twice", e)
			}
			seenExpn[e] = true
		}
	}
	after := ctxtCountForTest()
	keys := map[uint64]SyntaxCtxt{}
	tab := hyg.table.Load()
	for id := before; id < after; id++ {
		c := SyntaxCtxt(id)
		d := c.data()
		key := ctxtKey(d.parent, d.outerExpn, d.outerTransparency)
		if prev, dup := keys[key]; dup {
			t.Fatalf("key of %v interned twice (also %v)", c, prev)
		}
		keys[key] = c
		if got, ok := tab.lookup(key); !ok || got != c {
			t.Fatalf("table maps key of %v to %v %v", c, got, ok)
		}
		if d.outerTransparency == Opaque {
			if got := d.parent.ApplyMark(d.outerExpn, Opaque); got != c {
				t.Fatalf("re-applying the opaque mark of %v gives %v", c, got)
			}
		}
	}
	if after-before < uint32(goroutines*rounds) {
		t.Fatalf("only %d contexts created", after-before)
	}
}

var (
	sinkCtxt SyntaxCtxt
	sinkData *ExpnData
)

func BenchmarkApplyMarkHit(b *testing.B) {
	e := macroExpn(MacroBang, "m", RootExpn, span(1, 2, RootCtxt), Edition2021, DefId{0, 1})
	base := RootCtxt.ApplyMark(e, Opaque)
	// er is invoked from plain code, erIn2 from inside a macro 2.0
	// expansion, where ApplyMark re-applies the marks of the context.
	er := macroExpn(MacroBang, "r", RootExpn, span(3, 4, RootCtxt), Edition2021, DefId{0, 2})
	erIn2 := macroExpn(MacroBang, "r", e, span(3, 4, base), Edition2021, DefId{0, 2})
	for _, bc := range []struct {
		name string
		e    ExpnId
		t    Transparency
	}{{"Opaque", er, Opaque}, {"SemiOpaque", er, SemiOpaque}, {"Transparent", er, Transparent}, {"SemiOpaqueRemark", erIn2, SemiOpaque}} {
		parent := base
		parent.ApplyMark(bc.e, bc.t)
		b.Run(bc.name, func(b *testing.B) {
			for b.Loop() {
				sinkCtxt = parent.ApplyMark(bc.e, bc.t)
			}
		})
		b.Run(bc.name+"Parallel", func(b *testing.B) {
			b.RunParallel(func(pb *testing.PB) {
				for pb.Next() {
					if parent.ApplyMark(bc.e, bc.t) == selfCtxt {
						b.Error("bad context")
					}
				}
			})
		})
	}
}

func BenchmarkOuterExpnData(b *testing.B) {
	e := macroExpn(MacroBang, "m", RootExpn, span(1, 2, RootCtxt), Edition2021, DefId{0, 1})
	c := RootCtxt.ApplyMark(e, SemiOpaque)
	b.Run("Serial", func(b *testing.B) {
		for b.Loop() {
			sinkData = c.OuterExpnData()
		}
	})
	b.Run("Parallel", func(b *testing.B) {
		b.RunParallel(func(pb *testing.PB) {
			for pb.Next() {
				if c.OuterExpnData() == nil {
					b.Error("nil data")
				}
			}
		})
	})
}
