package syntax

import (
	"strings"
	"testing"

	"cmd/compile/internal/rust/base"
)

func tid(name string) base.Ident { return base.Ident{Name: name} }

func pathExpr(name string) *Expr {
	return &Expr{Kind: &ExprPath{Path: PathFromIdent(tid(name))}}
}

func cfgNo() *Attribute {
	return &Attribute{Kind: AttrNormal, Normal: &NormalAttr{Item: AttrItem{Path: PathFromIdent(tid("cfg_no"))}}}
}

func macExpr(name string) *Expr {
	return &Expr{Kind: &MacCall{Path: PathFromIdent(tid(name)), Args: &DelimArgs{Delim: Paren}}}
}

// testCrate builds:
//
//	mod m {
//	    struct S { a: u8, #[cfg_no] b: u16 }
//	    #[cfg_no] fn gone() {}
//	    fn f(p: u8) -> u8 {
//	        let x = mac!();
//	        #[cfg_no] dropped;
//	        g(a, #[cfg_no] b, c);
//	        match x { 1 => y, #[cfg_no] _ => z }
//	    }
//	}
func testCrate() *Crate {
	u8ty := func() *Ty { return &Ty{Kind: &TyPath{Path: PathFromIdent(tid("u8"))}} }
	dropped := pathExpr("dropped")
	dropped.Attrs = []*Attribute{cfgNo()}
	b := pathExpr("b")
	b.Attrs = []*Attribute{cfgNo()}
	arm2 := &Arm{Attrs: []*Attribute{cfgNo()}, Pat: &Pat{Kind: &PatWild{}}, Body: pathExpr("z")}
	arm1 := &Arm{Pat: &Pat{Kind: &PatExpr{Expr: &Expr{Kind: &ExprLit{Lit: Lit{Kind: LitInteger, Symbol: "1"}}}}}, Body: pathExpr("y")}
	body := &Block{Stmts: []*Stmt{
		{Kind: &Local{Pat: &Pat{Kind: &PatIdent{Ident: tid("x")}}, Init: macExpr("mac")}},
		{Kind: &StmtSemi{Expr: dropped}},
		{Kind: &StmtSemi{Expr: &Expr{Kind: &ExprCall{Func: pathExpr("g"), Args: []*Expr{pathExpr("a"), b, pathExpr("c")}}}}},
		{Kind: &StmtExpr{Expr: &Expr{Kind: &ExprMatch{Scrutinee: pathExpr("x"), Arms: []*Arm{arm1, arm2}}}}},
	}}
	f := &Item{Kind: &Fn{Ident: tid("f"), Sig: FnSig{Decl: &FnDecl{
		Inputs: []*Param{{Pat: &Pat{Kind: &PatIdent{Ident: tid("p")}}, Ty: u8ty()}},
		Output: FnRetTy{Ty: u8ty()},
	}}, Body: body}}
	gone := &Item{Attrs: []*Attribute{cfgNo()}, Kind: &Fn{Ident: tid("gone"), Sig: FnSig{Decl: &FnDecl{}}, Body: &Block{}}}
	s := &Item{Kind: &ItemStruct{Ident: tid("S"), Data: VariantData{Kind: VariantStruct, Fields: []*FieldDef{
		{Ident: tid("a"), Ty: u8ty()},
		{Attrs: []*Attribute{cfgNo()}, Ident: tid("b"), Ty: u8ty()},
	}}}}
	m := &Item{Kind: &ItemMod{Ident: tid("m"), Loaded: true, Inline: true, Items: []*Item{s, gone, f}}}
	return &Crate{Items: []*Item{m}}
}

type identCollector struct {
	DefaultVisitor
	idents []string
	fns    []string
}

func (c *identCollector) VisitIdent(_ Visitor, id base.Ident) { c.idents = append(c.idents, id.Name) }

func (c *identCollector) VisitFn(v Visitor, fk FnKind, attrs []*Attribute, sp base.Span, id NodeId) {
	if fk.Kind == FnKindFn {
		c.fns = append(c.fns, fk.Fn.Ident.Name)
	}
	WalkFn(v, fk)
}

func TestVisitor(t *testing.T) {
	c := &identCollector{}
	c.VisitCrate(c, testCrate())
	got := strings.Join(c.idents, " ")
	want := "m S a u8 cfg_no b u8 cfg_no gone f u8 p u8 x mac cfg_no dropped g a cfg_no b c x y cfg_no z"
	if got != want {
		t.Errorf("idents:\n got %s\nwant %s", got, want)
	}
	if strings.Join(c.fns, ",") != "gone,f" {
		t.Errorf("fns: %v", c.fns)
	}
}

// cfgStripper removes nodes marked #[cfg_no], assigns NodeIds and expands
// `mac!()` into the literal 42.
type cfgStripper struct {
	DefaultMutVisitor
	next NodeId
}

func hasCfgNo(attrs []*Attribute) bool { return ContainsAttrName(attrs, "cfg_no") }

func (s *cfgStripper) VisitId(_ MutVisitor, id *NodeId) {
	s.next++
	*id = s.next
}

func (s *cfgStripper) FlatMapItem(v MutVisitor, it *Item, out []*Item) []*Item {
	if hasCfgNo(it.Attrs) {
		return out
	}
	return s.DefaultMutVisitor.FlatMapItem(v, it, out)
}

func (s *cfgStripper) FlatMapFieldDef(v MutVisitor, f *FieldDef, out []*FieldDef) []*FieldDef {
	if hasCfgNo(f.Attrs) {
		return out
	}
	return s.DefaultMutVisitor.FlatMapFieldDef(v, f, out)
}

func (s *cfgStripper) FlatMapArm(v MutVisitor, a *Arm, out []*Arm) []*Arm {
	if hasCfgNo(a.Attrs) {
		return out
	}
	return s.DefaultMutVisitor.FlatMapArm(v, a, out)
}

func (s *cfgStripper) FilterMapExpr(v MutVisitor, e *Expr) *Expr {
	if hasCfgNo(e.Attrs) {
		return nil
	}
	return s.DefaultMutVisitor.FilterMapExpr(v, e)
}

func (s *cfgStripper) VisitExpr(v MutVisitor, e *Expr) {
	if _, ok := e.Kind.(*MacCall); ok {
		*e = Expr{Kind: &ExprLit{Lit: Lit{Kind: LitInteger, Symbol: "42"}}, Span: e.Span}
	}
	MutWalkExpr(v, e)
}

func TestMutVisitor(t *testing.T) {
	c := testCrate()
	s := &cfgStripper{}
	s.VisitCrate(s, c)
	m := c.Items[0].Kind.(*ItemMod)
	if len(m.Items) != 2 {
		t.Fatalf("items after strip: %d", len(m.Items))
	}
	st := m.Items[0].Kind.(*ItemStruct)
	if len(st.Data.Fields) != 1 || st.Data.Fields[0].Ident.Name != "a" {
		t.Errorf("fields after strip: %d", len(st.Data.Fields))
	}
	body := m.Items[1].Kind.(*Fn).Body
	if len(body.Stmts) != 3 {
		t.Fatalf("stmts after strip: %d", len(body.Stmts))
	}
	if lit, ok := body.Stmts[0].Kind.(*Local).Init.Kind.(*ExprLit); !ok || lit.Lit.Symbol != "42" {
		t.Errorf("macro not replaced: %T", body.Stmts[0].Kind.(*Local).Init.Kind)
	}
	call := body.Stmts[1].Kind.(*StmtSemi).Expr.Kind.(*ExprCall)
	if len(call.Args) != 2 {
		t.Errorf("call args after strip: %d", len(call.Args))
	}
	mt := body.Stmts[2].Kind.(*StmtExpr).Expr.Kind.(*ExprMatch)
	if len(mt.Arms) != 1 {
		t.Errorf("arms after strip: %d", len(mt.Arms))
	}
	if c.ID == DummyNodeId || body.ID == DummyNodeId || mt.Arms[0].ID == DummyNodeId {
		t.Error("ids not assigned")
	}
	// The read-only walk sees no stripped node afterwards.
	ic := &identCollector{}
	ic.VisitCrate(ic, c)
	if strings.Contains(strings.Join(ic.idents, " "), "cfg_no") {
		t.Errorf("stripped nodes still visited: %v", ic.idents)
	}
}

// itemSplitter replaces every item by two copies, exercising the growing
// path of flat-map.
type itemSplitter struct{ DefaultMutVisitor }

func (s *itemSplitter) FlatMapItem(v MutVisitor, it *Item, out []*Item) []*Item {
	cp := *it
	return append(out, it, &cp)
}

func TestFlatMapGrow(t *testing.T) {
	c := &Crate{Items: []*Item{
		{Kind: &ItemExternCrate{Ident: tid("a")}},
		{Kind: &ItemExternCrate{Ident: tid("b")}},
		{Kind: &ItemExternCrate{Ident: tid("c")}},
	}}
	s := &itemSplitter{}
	s.VisitCrate(s, c)
	var names []string
	for _, it := range c.Items {
		names = append(names, it.Kind.(*ItemExternCrate).Ident.Name)
	}
	if strings.Join(names, "") != "aabbcc" {
		t.Errorf("flat map grow: %v", names)
	}
}

func TestTokenCursor(t *testing.T) {
	ts, err := Lex("a (b [c]) d", 1, LexOptions{Edition: base.Edition2021})
	if err != nil {
		t.Fatal(err)
	}
	c := NewTokenCursor(ts)
	var got []string
	var save *TokenCursor
	for {
		tk, _ := c.NextAndBump()
		if tk.Kind == TokEOF {
			break
		}
		got = append(got, TokenKindString(tk))
		if tk.IsIdentNamed("b") {
			save = c.Clone()
			if d, _, ok := c.ParentDelim(); !ok || d != Paren || c.Depth() != 1 {
				t.Errorf("parent delim inside parens: %v %d", d, c.Depth())
			}
			if la := c.LookAhead(1); la == nil || la.Group == nil || la.Group.Delim != Bracket {
				t.Errorf("lookahead from b")
			}
			if p := c.LookAheadPastCloseDelim(); p == nil || !p.Token.IsIdentNamed("d") {
				t.Errorf("lookahead past close")
			}
		}
	}
	if strings.Join(got, " ") != "a ( b [ c ] ) d" {
		t.Errorf("cursor tokens: %v", got)
	}
	tk, _ := save.NextAndBump()
	if tk.Kind != TokOpenBracket {
		t.Errorf("cloned cursor resumed at %s", TokenKindString(tk))
	}
	// Positions and slicing at one level.
	c2 := NewTokenCursor(ts)
	start := c2.Pos()
	c2.NextAndBump()
	c2.NextAndBump() // enters the parens
	if c2.Depth() != 1 {
		t.Fatalf("depth %d", c2.Depth())
	}
	c2.BumpToEnd()
	c2.NextAndBump() // `)`
	if sl := c2.SliceFrom(start); sl.Len() != 2 || sl.String() != "a(b [c])" {
		t.Errorf("slice: %q", sl.String())
	}
	// Node boundaries recorded from the last returned token.
	c3 := NewTokenCursor(ts)
	c3.NextAndBump() // a
	c3.NextAndBump() // (
	st := c3.LastTreeStart()
	c3.NextAndBump() // b
	inner := c3.LastTreeStart()
	c3.NextAndBump() // [
	c3.NextAndBump() // c
	c3.NextAndBump() // ]
	if got := c3.Slice(inner, c3.LastTreeEnd()).String(); got != "b [c]" {
		t.Errorf("inner slice %q", got)
	}
	c3.NextAndBump() // )
	if got := c3.Slice(st, c3.LastTreeEnd()).String(); got != "(b [c])" {
		t.Errorf("group slice %q", got)
	}
	tc := NewTreeCursor(ts)
	if tc.Next().Token.Name() != "a" || tc.Peek().Group == nil || tc.LookAhead(1).Token.Name() != "d" {
		t.Error("tree cursor")
	}
}

func TestMetaItems(t *testing.T) {
	ts, err := Lex(`a, b = "c", d(e, 1), ::x::y, true`, 1, LexOptions{Edition: base.Edition2021})
	if err != nil {
		t.Fatal(err)
	}
	items, ok := MetaItemListFromTokens(ts)
	if !ok || len(items) != 5 {
		t.Fatalf("meta list: %v %d", ok, len(items))
	}
	if !items[0].IsWord() || !items[0].HasName("a") {
		t.Error("word item")
	}
	if v, ok := items[1].ValueStr(); !ok || v != "c" {
		t.Error("name value item")
	}
	if l, ok := items[2].MetaItemList(); !ok || len(l) != 2 || l[1].Lit == nil || l[1].Lit.Kind.Int != base.U128From64(1) {
		t.Error("list item")
	}
	if p := items[3].Item.Path; !p.IsGlobal() || len(p.Segments) != 3 || p.Segments[2].Ident.Name != "y" {
		t.Error("global path item")
	}
	if b, ok := items[4].BooleanLiteral(); !ok || !b {
		t.Error("bool literal item")
	}
	bad, _ := Lex(`a b`, 1, LexOptions{Edition: base.Edition2021})
	if _, ok := MetaItemListFromTokens(bad); ok {
		t.Error("`a b` accepted as meta item list")
	}
	g := &AttrIdGenerator{}
	a := MkAttrNameValueStr(g, AttrOuter, "doc", "x \"y\"", base.Span{}, base.Edition2021)
	if v, ok := a.ValueStr(); !ok || v != `x "y"` || a.AttrTokens().String() != `#[doc = "x \"y\""]` {
		t.Errorf("MkAttrNameValueStr: %q %q", v, a.AttrTokens().String())
	}
	w := MkAttrNestedWord(g, AttrInner, "allow", "dead_code", base.Span{}, base.Edition2021)
	if l, ok := w.MetaItemList(); !ok || !l[0].HasName("dead_code") || w.AttrTokens().String() != "#![allow(dead_code)]" {
		t.Errorf("MkAttrNestedWord: %q", w.AttrTokens().String())
	}
}
