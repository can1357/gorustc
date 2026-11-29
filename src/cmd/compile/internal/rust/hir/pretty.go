package hir

import (
	"fmt"
	"strings"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/syntax"
)

// This file and pretty_expr.go port rustc_hir_pretty: the HIR
// pretty-printer behind `-Zunpretty=hir`, layered on the pp engine of
// package syntax. Lifetimes are erased in this HIR, so they never print.

// PrettyContext gives the printer access to nested item-likes, bodies and
// attributes (rustc's PpAnn for a HirTyCtxt).
type PrettyContext interface {
	ItemMap
	BodyMap
	// Attrs returns the attributes of a node.
	Attrs(id HirId) []*syntax.Attribute
}

// PrettyOptions configure the HIR pretty-printer.
type PrettyOptions struct {
	// SourceMap and File provide the source comments interleaved with the
	// output (File may be nil: no comments).
	SourceMap *base.SourceMap
	File      *base.SourceFile
	// EditionOf decides whether identifiers print raw (`r#try`); nil uses
	// the edition of the span's expansion or file (base.Span.Edition).
	EditionOf syntax.EditionFunc
	// DollarCrateName names the crate a `$crate` path segment with the
	// given span refers to (`::core`, or `crate` for the local crate), as
	// rustc prints it; nil prints `$crate`.
	DollarCrateName func(base.Span) string
	// ParseAttrs maps the attributes of a node to the attribute lines
	// rustc prints for them: builtin attributes become parsed attributes
	// (several source attributes may merge into one, some disappear);
	// nil prints every attribute as written.
	ParseAttrs func(attrs []*syntax.Attribute) []PrettyAttr
	// ExprAnn, when set, is called around every expression where rustc's
	// printer calls ann.pre/ann.post(AnnNode::Expr) (post false, then
	// true); body is the innermost body being printed (the zero BodyId
	// outside nested bodies). It backs `-Zunpretty=hir,typed`.
	ExprAnn func(p *syntax.Printer, body BodyId, e *Expr, post bool)
}

// PrettyAttr is one printed attribute: a source attribute as written
// (Raw), or a parsed attribute whose Parsed func prints the text after
// `#[attr = `.
type PrettyAttr struct {
	Raw    *syntax.Attribute
	Parsed func(p *syntax.Printer)
}

const prettyIndentUnit = 4

type prettyState struct {
	p    *syntax.Printer
	cx   PrettyContext
	opts *PrettyOptions
	ed   syntax.EditionFunc
	body BodyId // innermost body being printed, for ExprAnn
}

func newPrettyState(cx PrettyContext, opts *PrettyOptions, withComments bool) *prettyState {
	if opts == nil {
		opts = &PrettyOptions{}
	}
	var comments *syntax.Comments
	if withComments && opts.File != nil {
		comments = syntax.NewComments(opts.SourceMap, opts.File)
	}
	ed := opts.EditionOf
	if ed == nil {
		sm := opts.SourceMap
		ed = func(sp base.Span) base.Edition {
			if sp.Ctxt == base.RootCtxt && (sm == nil || sm.File(sp.Lo) == nil) {
				return base.Edition2015
			}
			return sp.Edition(sm)
		}
	}
	return &prettyState{p: syntax.NewPrinter(ed, opts.SourceMap, comments, opts.DollarCrateName), cx: cx, opts: opts, ed: ed}
}

// PrettyPrintCrate renders a crate as `rustc -Zunpretty=hir` does
// (rustc_hir_pretty::print_crate): the crate attributes as inner
// attributes, then every item through the nested-item map, with the source
// comments.
func PrettyPrintCrate(cx PrettyContext, krate *Crate, opts *PrettyOptions) string {
	s := newPrettyState(cx, opts, true)
	for _, a := range s.parseAttrs(cx.Attrs(MakeOwnerHirId(krate.OwnerId))) {
		s.printAttributeAsStyle(a, syntax.AttrInner)
	}
	s.printMod(krate.Mod)
	s.p.PrintRemainingComments()
	return s.p.Eof()
}

func prettyToString(cx PrettyContext, opts *PrettyOptions, f func(s *prettyState)) string {
	s := newPrettyState(cx, opts, false)
	f(s)
	return s.p.Eof()
}

// PrettyTy renders a type (rustc_hir_pretty::ty_to_string).
func PrettyTy(t *Ty) string { return prettyToString(nil, nil, func(s *prettyState) { s.printType(t) }) }

// PrettyPat renders a pattern.
func PrettyPat(p *Pat) string {
	return prettyToString(nil, nil, func(s *prettyState) { s.printPat(p) })
}

// PrettyQPath renders a qualified path.
func PrettyQPath(q QPath) string {
	return prettyToString(nil, nil, func(s *prettyState) { s.printQPath(q, false) })
}

// PrettyExpr renders an expression; cx (optional) resolves nested bodies.
func PrettyExpr(cx PrettyContext, e *Expr) string {
	return prettyToString(cx, nil, func(s *prettyState) { s.printExpr(e) })
}

// PrettyItem renders an item; cx resolves nested items and bodies.
func PrettyItem(cx PrettyContext, it *Item, opts *PrettyOptions) string {
	return prettyToString(cx, opts, func(s *prettyState) { s.printItem(it) })
}

// ---- nested ----

func (s *prettyState) attrs(id HirId) []*syntax.Attribute {
	if s.cx == nil {
		return nil
	}
	return s.cx.Attrs(id)
}

func (s *prettyState) nestedItem(id ItemId) {
	if s.cx != nil {
		s.printItem(s.cx.Item(id))
	}
}

func (s *prettyState) nestedBody(id BodyId) {
	if s.cx != nil {
		outer := s.body
		s.body = id
		s.printExpr(s.cx.Body(id).Value)
		s.body = outer
	}
}

func (s *prettyState) nestedBodyParamPat(id BodyId, i int) {
	if s.cx != nil {
		outer := s.body
		s.body = id
		s.printPat(s.cx.Body(id).Params[i].Pat)
		s.body = outer
	}
}

// ---- generic helpers ----

func (s *prettyState) head(w string) (syntax.PPBox, syntax.PPBox) {
	cb := s.p.Cbox(prettyIndentUnit)
	ib := s.p.Ibox(0)
	if w != "" {
		s.p.WordNbsp(w)
	}
	return cb, ib
}

func (s *prettyState) bopen(ib syntax.PPBox) {
	s.p.Word("{")
	s.p.End(ib)
}

func (s *prettyState) bcloseMaybeOpen(sp base.Span, cb *syntax.PPBox) {
	s.p.MaybePrintComment(sp.Hi)
	s.p.BreakOffsetIfNotBOL(1, -prettyIndentUnit)
	s.p.Word("}")
	if cb != nil {
		s.p.End(*cb)
	}
}

func (s *prettyState) bclose(sp base.Span, cb syntax.PPBox) { s.bcloseMaybeOpen(sp, &cb) }

func (s *prettyState) strsep(sep string, spaceBefore, consistent bool, n int, op func(i int)) {
	rb := s.p.Rbox(0, consistent)
	for i := range n {
		if i > 0 {
			if spaceBefore {
				s.p.Space()
			}
			s.p.WordSpace(sep)
		}
		op(i)
	}
	s.p.End(rb)
}

func (s *prettyState) commasep(consistent bool, n int, op func(i int)) {
	s.strsep(",", false, consistent, n, op)
}

func (s *prettyState) commasepCmnt(consistent bool, n int, op func(i int), span func(i int) base.Span) {
	rb := s.p.Rbox(0, consistent)
	for i := range n {
		s.p.MaybePrintComment(span(i).Hi)
		op(i)
		if i+1 < n {
			s.p.Word(",")
			s.p.MaybePrintTrailingComment(span(i), span(i+1).Hi, true)
			s.p.SpaceIfNotBOL()
		}
	}
	s.p.End(rb)
}

func (s *prettyState) commasepExprs(consistent bool, es []*Expr) {
	s.commasepCmnt(consistent, len(es), func(i int) { s.printExpr(es[i]) }, func(i int) base.Span { return es[i].Span })
}

func (s *prettyState) printIdent(id base.Ident) { s.p.PrintIdent(id) }
func (s *prettyState) printName(name string)    { s.p.PrintIdent(base.Ident{Name: name}) }

// ---- attributes ----

func (s *prettyState) parseAttrs(attrs []*syntax.Attribute) []PrettyAttr {
	if s.opts.ParseAttrs != nil {
		return s.opts.ParseAttrs(attrs)
	}
	out := make([]PrettyAttr, 0, len(attrs))
	for _, a := range attrs {
		if a.Kind != syntax.AttrSynthetic {
			out = append(out, PrettyAttr{Raw: a})
		}
	}
	return out
}

func (s *prettyState) printAttrs(attrs []*syntax.Attribute) {
	if len(attrs) == 0 {
		return
	}
	pas := s.parseAttrs(attrs)
	if len(pas) == 0 {
		return
	}
	for _, a := range pas {
		s.printAttributeAsStyle(a, syntax.AttrOuter)
	}
	s.p.HardbreakIfNotBOL()
}

// printAttributeAsStyle prints pa with the given style.
func (s *prettyState) printAttributeAsStyle(pa PrettyAttr, style syntax.AttrStyle) {
	if pa.Parsed != nil {
		if style == syntax.AttrInner {
			s.p.Word("#![attr = ")
		} else {
			s.p.Word("#[attr = ")
		}
		pa.Parsed(s.p)
		s.p.Word("]")
		s.p.Hardbreak()
		return
	}
	a := pa.Raw
	if a.Kind == syntax.AttrDocComment {
		s.p.Word(syntax.DocCommentToString(a.DocKind, style, a.Doc))
		s.p.Hardbreak()
		return
	}
	if a.Kind == syntax.AttrGenerated {
		d := a.Generated.Descr()
		if style == syntax.AttrInner {
			d = "#!" + d[1:]
		}
		s.p.Word(d)
		s.p.Hardbreak()
		return
	}
	if a.Kind != syntax.AttrNormal {
		return
	}
	item := &a.Normal.Item
	s.p.MaybePrintComment(item.Span.Lo)
	if style == syntax.AttrInner {
		s.p.Word("#![")
	} else {
		s.p.Word("#[")
	}
	ib := s.p.Ibox(0)
	path := syntax.Path{Span: item.Span}
	for _, seg := range item.Path.Segments {
		path.Segments = append(path.Segments, syntax.PathSegment{Ident: base.Ident{Name: seg.Ident.Name}})
	}
	switch item.Args.Kind {
	case syntax.AttrArgsDelimited:
		d := item.Args.Delim
		s.p.PrintMacCommon(func() { s.p.PrintPath(&path, false, 0) }, false, nil, d.Delim, nil, d.Tokens, true, item.Span)
	case syntax.AttrArgsEmpty:
		s.p.PrintPath(&path, false, 0)
	case syntax.AttrArgsEq:
		s.p.PrintPath(&path, false, 0)
		s.p.Space()
		s.p.WordSpace("=")
		s.p.Word(syntax.ExprToString(item.Args.Expr, s.ed))
	}
	s.p.End(ib)
	s.p.Word("]")
	s.p.Hardbreak()
}

// ---- items ----

func (s *prettyState) printMod(m *Mod) {
	for _, id := range m.ItemIds {
		s.nestedItem(id)
	}
}

func (s *prettyState) printForeignItem(item *ForeignItem) {
	s.p.HardbreakIfNotBOL()
	s.p.MaybePrintComment(item.Span.Lo)
	s.printAttrs(s.attrs(item.HirId()))
	switch k := item.Kind.(type) {
	case *ForeignItemFn:
		cb, ib := s.head("")
		name := item.Ident.Name
		s.printFn(k.Sig.Header, &name, k.Generics, k.Sig.Decl, k.ParamIdents, nil)
		s.p.End(ib)
		s.p.Word(";")
		s.p.End(cb)
	case *ForeignItemStatic:
		s.printSafety(k.Safety)
		cb, ib := s.head("static")
		if k.Mutbl == Mut {
			s.p.WordSpace("mut")
		}
		s.printIdent(item.Ident)
		s.p.WordSpace(":")
		s.printType(k.Ty)
		s.p.Word(";")
		s.p.End(ib)
		s.p.End(cb)
	case *ForeignItemType:
		cb, ib := s.head("type")
		s.printIdent(item.Ident)
		s.p.Word(";")
		s.p.End(ib)
		s.p.End(cb)
	}
}

func (s *prettyState) printAssociatedConst(ident base.Ident, g *Generics, ty *Ty, rhs *ConstItemRhs) {
	s.p.WordSpace("const")
	s.printIdent(ident)
	s.printGenericParams(g.Params)
	s.p.WordSpace(":")
	s.printType(ty)
	if rhs != nil {
		s.p.Space()
		s.p.WordSpace("=")
		s.printConstItemRhs(rhs)
	}
	s.printWhereClause(g)
	s.p.Word(";")
}

func (s *prettyState) printAssociatedType(ident base.Ident, g *Generics, bounds []*PolyTraitRef, hasBounds bool, ty *Ty) {
	s.p.WordSpace("type")
	s.printIdent(ident)
	s.printGenericParams(g.Params)
	if hasBounds {
		s.printBounds(":", bounds)
	}
	s.printWhereClause(g)
	if ty != nil {
		s.p.Space()
		s.p.WordSpace("=")
		s.printType(ty)
	}
	s.p.Word(";")
}

func (s *prettyState) printItem(item *Item) {
	s.p.HardbreakIfNotBOL()
	s.p.MaybePrintComment(item.Span.Lo)
	s.printAttrs(s.attrs(item.HirId()))
	switch k := item.Kind.(type) {
	case *ItemExternCrate:
		cb, ib := s.head("extern crate")
		if k.OrigName != "" {
			s.printName(k.OrigName)
			s.p.Space()
			s.p.Word("as")
			s.p.Space()
		}
		s.printIdent(k.Ident)
		s.p.Word(";")
		s.p.End(ib)
		s.p.End(cb)
	case *UseTree:
		cb, ib := s.head("use")
		s.printUseTree(k)
		s.p.Word(";")
		s.p.End(ib)
		s.p.End(cb)
	case *ItemStatic:
		cb, ib := s.head("static")
		if k.Mutbl == Mut {
			s.p.WordSpace("mut")
		}
		s.printIdent(k.Ident)
		s.p.WordSpace(":")
		s.printType(k.Ty)
		s.p.Space()
		s.p.End(ib)
		s.p.WordSpace("=")
		s.nestedBody(k.Body)
		s.p.Word(";")
		s.p.End(cb)
	case *ItemConst:
		cb, ib := s.head("const")
		s.printIdent(k.Ident)
		s.printGenericParams(k.Generics.Params)
		s.p.WordSpace(":")
		s.printType(k.Ty)
		s.p.Space()
		s.p.End(ib)
		s.p.WordSpace("=")
		s.printConstItemRhs(k.Rhs)
		s.printWhereClause(k.Generics)
		s.p.Word(";")
		s.p.End(cb)
	case *ItemFn:
		cb, ib := s.head("")
		name := k.Ident.Name
		body := k.Body
		s.printFn(k.Sig.Header, &name, k.Generics, k.Sig.Decl, nil, &body)
		s.p.Word(" ")
		s.p.End(ib)
		s.p.End(cb)
		s.nestedBody(k.Body)
	case *ItemMacro:
		s.p.PrintMacDef(k.Def, k.Ident, item.Span, func() {})
	case *ItemMod:
		cb, ib := s.head("mod")
		s.printIdent(k.Ident)
		s.p.Nbsp()
		s.bopen(ib)
		s.printMod(k.Mod)
		s.bclose(item.Span, cb)
	case *ItemForeignMod:
		cb, ib := s.head("extern")
		s.p.WordNbsp(fmt.Sprintf("%q", k.Abi.String()))
		s.bopen(ib)
		for _, id := range k.Items {
			if s.cx != nil {
				s.printForeignItem(s.cx.ForeignItem(id))
			}
		}
		s.bclose(item.Span, cb)
	case *ItemGlobalAsm:
		cb, ib := s.head("global_asm!")
		s.printInlineAsm(k.Asm)
		s.p.Word(";")
		s.p.End(cb)
		s.p.End(ib)
	case *ItemTyAlias:
		cb, ib := s.head("type")
		s.printIdent(k.Ident)
		s.printGenericParams(k.Generics.Params)
		s.p.End(ib)
		s.printWhereClause(k.Generics)
		s.p.Space()
		s.p.WordSpace("=")
		s.printType(k.Ty)
		s.p.Word(";")
		s.p.End(cb)
	case *ItemEnum:
		s.printEnumDef(k.Ident.Name, k.Generics, &k.Def, item.Span)
	case *ItemStruct:
		cb, ib := s.head("struct")
		s.printStruct(k.Ident.Name, k.Generics, k.Data, item.Span, true, cb, ib)
	case *ItemUnion:
		cb, ib := s.head("union")
		s.printStruct(k.Ident.Name, k.Generics, k.Data, item.Span, true, cb, ib)
	case *Impl:
		cb, ib := s.head("")
		implGenerics := func() {
			s.p.WordNbsp("impl")
			if len(k.Generics.Params) != 0 {
				s.printGenericParams(k.Generics.Params)
				s.p.Space()
			}
		}
		if k.OfTrait == nil {
			if k.Constness == ConstnessConst {
				s.p.WordNbsp("const")
			}
			implGenerics()
		} else {
			s.printDefaultness(k.OfTrait.Defaultness)
			s.printSafety(k.OfTrait.Safety)
			implGenerics()
			if k.Constness == ConstnessConst {
				s.p.WordNbsp("const")
			}
			if k.OfTrait.Polarity == ImplNegative {
				s.p.Word("!")
			}
			s.printTraitRef(k.OfTrait.TraitRef)
			s.p.Space()
			s.p.WordSpace("for")
		}
		s.printType(k.SelfTy)
		s.printWhereClause(k.Generics)
		s.p.Space()
		s.bopen(ib)
		for _, id := range k.Items {
			if s.cx != nil {
				s.printImplItem(s.cx.ImplItem(id))
			}
		}
		s.bclose(item.Span, cb)
	case *ItemTrait:
		cb, ib := s.head("")
		s.printRestriction(k.ImplRestriction, "impl")
		s.printConstness(k.Constness)
		if k.IsAuto == IsAutoYes {
			s.p.WordNbsp("auto")
		}
		s.printSafety(k.Safety)
		s.p.WordNbsp("trait")
		s.printIdent(k.Ident)
		s.printGenericParams(k.Generics.Params)
		s.printBounds(":", k.Bounds)
		s.printWhereClause(k.Generics)
		s.p.Word(" ")
		s.bopen(ib)
		for _, id := range k.Items {
			if s.cx != nil {
				s.printTraitItem(s.cx.TraitItem(id))
			}
		}
		s.bclose(item.Span, cb)
	case *ItemTraitAlias:
		cb, ib := s.head("")
		s.printConstness(k.Constness)
		s.p.WordNbsp("trait")
		s.printIdent(k.Ident)
		s.printGenericParams(k.Generics.Params)
		s.p.Nbsp()
		s.printBounds("=", k.Bounds)
		s.printWhereClause(k.Generics)
		s.p.Word(";")
		s.p.End(ib)
		s.p.End(cb)
	}
}

func (s *prettyState) printUseTree(t *UseTree) {
	s.printPathSegments(t.Prefix.Span, t.Prefix.Segments, false)
	switch t.Kind {
	case UseSingle:
		segs := t.Prefix.Segments
		if len(segs) == 0 || !segs[len(segs)-1].Ident.Eq(t.Ident) {
			s.p.Space()
			s.p.WordSpace("as")
			s.printIdent(t.Ident)
		}
	case UseGlob:
		s.p.Word("::*")
	case UseNested:
		s.p.Word("::{")
		for _, n := range t.Nested {
			s.printUseTree(n.Tree)
			s.p.Word(",")
		}
		s.p.Word("}")
	}
}

func (s *prettyState) printTraitRef(t *TraitRef) { s.printPath(t.Path, false) }

func (s *prettyState) printPolyTraitRef(t *PolyTraitRef) {
	switch t.Modifiers.Constness {
	case BoundConstAlways:
		s.p.Word("const")
	case BoundConstMaybe:
		s.p.Word("[const]")
	}
	switch t.Modifiers.Polarity {
	case BoundNegative:
		s.p.Word("!")
	case BoundMaybe:
		s.p.Word("?")
	}
	s.printTraitRef(t.TraitRef)
}

func (s *prettyState) printEnumDef(name string, g *Generics, def *EnumDef, sp base.Span) {
	cb, ib := s.head("enum")
	s.printName(name)
	s.printGenericParams(g.Params)
	s.printWhereClause(g)
	s.p.Space()
	s.bopen(ib)
	for _, v := range def.Variants {
		s.p.SpaceIfNotBOL()
		s.p.MaybePrintComment(v.Span.Lo)
		s.printAttrs(s.attrs(v.HirId))
		vib := s.p.Ibox(prettyIndentUnit)
		s.printVariant(v)
		s.p.Word(",")
		s.p.End(vib)
		s.p.MaybePrintTrailingComment(v.Span, 0, false)
	}
	s.bclose(sp, cb)
}

func (s *prettyState) printDefaultness(d Defaultness) {
	if d.IsDefault() {
		s.p.WordNbsp("default")
	}
}

func (s *prettyState) printStruct(name string, g *Generics, data *VariantData, sp base.Span, finalizer bool, cb, ib syntax.PPBox) {
	s.printName(name)
	s.printGenericParams(g.Params)
	if data.Kind != VariantStruct {
		if data.Kind == VariantTuple {
			s.p.Popen()
			s.commasep(false, len(data.Fields), func(i int) {
				f := data.Fields[i]
				s.p.MaybePrintComment(f.Span.Lo)
				s.printAttrs(s.attrs(f.HirId))
				s.printRestriction(f.MutRestriction, "mut")
				s.printType(f.Ty)
			})
			s.p.Pclose()
		}
		s.printWhereClause(g)
		if finalizer {
			s.p.Word(";")
		}
		s.p.End(ib)
		s.p.End(cb)
		return
	}
	s.printWhereClause(g)
	s.p.Nbsp()
	s.bopen(ib)
	s.p.HardbreakIfNotBOL()
	for _, f := range data.Fields {
		s.p.HardbreakIfNotBOL()
		s.p.MaybePrintComment(f.Span.Lo)
		s.printAttrs(s.attrs(f.HirId))
		s.printRestriction(f.MutRestriction, "mut")
		s.printIdent(f.Ident)
		s.p.WordNbsp(":")
		s.printType(f.Ty)
		s.p.Word(",")
	}
	s.bclose(sp, cb)
}

func (s *prettyState) printVariant(v *Variant) {
	cb, ib := s.head("")
	s.printStruct(v.Ident.Name, EmptyGenerics, v.Data, v.Span, false, cb, ib)
	if v.DisrExpr != nil {
		s.p.Space()
		s.p.WordSpace("=")
		s.nestedBody(v.DisrExpr.Body)
	}
}

func (s *prettyState) printTraitItem(ti *TraitItem) {
	s.p.HardbreakIfNotBOL()
	s.p.MaybePrintComment(ti.Span.Lo)
	s.printAttrs(s.attrs(ti.HirId()))
	switch k := ti.Kind.(type) {
	case *TraitItemConst:
		s.printAssociatedConst(ti.Ident, ti.Generics, k.Ty, k.Rhs)
	case *TraitItemFn:
		name := ti.Ident.Name
		if !k.Trait.Provided {
			s.printFn(k.Sig.Header, &name, ti.Generics, k.Sig.Decl, k.Trait.ParamIdents, nil)
			s.p.Word(";")
		} else {
			cb, ib := s.head("")
			body := k.Trait.Body
			s.printFn(k.Sig.Header, &name, ti.Generics, k.Sig.Decl, nil, &body)
			s.p.Nbsp()
			s.p.End(ib)
			s.p.End(cb)
			s.nestedBody(body)
		}
	case *TraitItemType:
		s.printAssociatedType(ti.Ident, ti.Generics, k.Bounds, true, k.Default)
	}
}

func (s *prettyState) printImplItem(ii *ImplItem) {
	s.p.HardbreakIfNotBOL()
	s.p.MaybePrintComment(ii.Span.Lo)
	s.printAttrs(s.attrs(ii.HirId()))
	switch k := ii.Kind.(type) {
	case *ImplItemConst:
		s.printAssociatedConst(ii.Ident, ii.Generics, k.Ty, k.Rhs)
	case *ImplItemFn:
		cb, ib := s.head("")
		name := ii.Ident.Name
		body := k.Body
		s.printFn(k.Sig.Header, &name, ii.Generics, k.Sig.Decl, nil, &body)
		s.p.Nbsp()
		s.p.End(ib)
		s.p.End(cb)
		s.nestedBody(body)
	case *ImplItemType:
		s.printAssociatedType(ii.Ident, ii.Generics, nil, false, k.Ty)
	}
}

func (s *prettyState) printConstItemRhs(r *ConstItemRhs) {
	if r.Direct != nil {
		s.printConstArg(r.Direct)
		return
	}
	s.nestedBody(r.Body)
}

func (s *prettyState) printRestriction(r *Restriction, prefix string) {
	if r == nil {
		return
	}
	s.p.Word(prefix)
	s.p.WordNbsp("(in")
	s.printPathSegments(r.Span, r.Segments, false)
	s.p.WordNbsp(")")
}

func (s *prettyState) printConstness(c Constness) {
	if c == ConstnessConst {
		s.p.WordNbsp("const")
	}
}

func (s *prettyState) printSafety(sf Safety) {
	if sf == Unsafe {
		s.p.WordNbsp("unsafe")
	}
}

func (s *prettyState) printMutability(m Mutability, printConst bool) {
	if m == Mut {
		s.p.WordNbsp("mut")
	} else if printConst {
		s.p.WordNbsp("const")
	}
}

// ---- generics ----

func (s *prettyState) printGenericParams(ps []*GenericParam) {
	if len(ps) == 0 {
		return
	}
	s.p.Word("<")
	s.commasep(false, len(ps), func(i int) { s.printGenericParam(ps[i]) })
	s.p.Word(">")
}

func (s *prettyState) printGenericParam(p *GenericParam) {
	if _, ok := p.Kind.(*GenericParamConst); ok {
		s.p.WordSpace("const")
	}
	s.printIdent(p.Name)
	switch k := p.Kind.(type) {
	case *GenericParamType:
		if k.Default != nil {
			s.p.Space()
			s.p.WordSpace("=")
			s.printType(k.Default)
		}
	case *GenericParamConst:
		s.p.WordSpace(":")
		s.printType(k.Ty)
		if k.Default != nil {
			s.p.Space()
			s.p.WordSpace("=")
			s.printConstArg(k.Default)
		}
	}
}

func (s *prettyState) printWhereClause(g *Generics) {
	if len(g.Predicates) == 0 {
		return
	}
	s.p.Space()
	s.p.WordSpace("where")
	for i, pr := range g.Predicates {
		if i != 0 {
			s.p.WordSpace(",")
		}
		s.printWherePredicate(pr)
	}
}

func (s *prettyState) printWherePredicate(p *WherePredicate) {
	s.printAttrs(s.attrs(p.HirId))
	s.printType(p.BoundedTy)
	s.printBounds(":", p.Bounds)
}

func (s *prettyState) printBounds(prefix string, bounds []*PolyTraitRef) {
	for i, b := range bounds {
		if i == 0 {
			s.p.Word(prefix)
		}
		if !(i == 0 && prefix == "") {
			s.p.Nbsp()
		}
		if i != 0 {
			s.p.WordSpace("+")
		}
		s.printPolyTraitRef(b)
	}
}

// ---- functions ----

func (s *prettyState) printFn(h FnHeader, name *string, g *Generics, decl *FnDecl, argIdents []*base.Ident, body *BodyId) {
	s.printFnHeaderInfo(h)
	if name != nil {
		s.p.Nbsp()
		s.printName(*name)
	}
	s.printGenericParams(g.Params)
	s.p.Popen()
	i := 0
	printArg := func(ty *Ty) {
		if decl.Splatted >= 0 && i == decl.Splatted {
			s.p.Word("#[rustc_splat]")
		}
		if i == 0 && decl.ImplicitSelf.HasImplicitSelf() {
			s.printImplicitSelf(decl.ImplicitSelf)
		} else {
			if i < len(argIdents) {
				if id := argIdents[i]; id != nil {
					s.p.Word(id.Name)
					s.p.Word(":")
					s.p.Space()
				}
			} else if body != nil {
				s.nestedBodyParamPat(*body, i)
				s.p.Word(":")
				s.p.Space()
			}
			if ty != nil {
				s.printType(ty)
			}
		}
		i++
	}
	s.commasep(false, len(decl.Inputs), func(j int) {
		ib := s.p.Ibox(prettyIndentUnit)
		printArg(decl.Inputs[j])
		s.p.End(ib)
	})
	if decl.CVariadic {
		if len(decl.Inputs) != 0 {
			s.p.Word(", ")
		}
		printArg(nil)
		s.p.Word("...")
	}
	s.p.Pclose()
	s.printFnOutput(decl)
	s.printWhereClause(g)
}

func (s *prettyState) printImplicitSelf(k ImplicitSelfKind) {
	switch k {
	case ImplicitSelfImm:
		s.p.Word("self")
	case ImplicitSelfMut:
		s.printMutability(Mut, false)
		s.p.Word("self")
	case ImplicitSelfRefImm:
		s.p.Word("&")
		s.p.Word("self")
	case ImplicitSelfRefMut:
		s.p.Word("&")
		s.printMutability(Mut, false)
		s.p.Word("self")
	}
}

func (s *prettyState) printFnOutput(decl *FnDecl) {
	if decl.Output.Ty == nil {
		return
	}
	s.p.SpaceIfNotBOL()
	ib := s.p.Ibox(prettyIndentUnit)
	s.p.WordSpace("->")
	s.printType(decl.Output.Ty)
	s.p.End(ib)
	s.p.MaybePrintComment(decl.Output.Ty.Span.Lo)
}

func (s *prettyState) printFnHeaderInfo(h FnHeader) {
	s.printConstness(h.Constness)
	safety := h.Safety.Safety
	if h.Safety.SafeTargetFeatures {
		s.p.WordNbsp("#[target_feature]")
		safety = Safe
	}
	if h.Asyncness.Async {
		s.p.WordNbsp("async")
	}
	s.printSafety(safety)
	if h.Abi != AbiRust {
		s.p.WordNbsp("extern")
		s.p.WordNbsp(fmt.Sprintf("%q", h.Abi.String()))
	}
	s.p.Word("fn")
}

func (s *prettyState) printTyFn(abi ExternAbi, safety Safety, decl *FnDecl, argIdents []*base.Ident) {
	ib := s.p.Ibox(prettyIndentUnit)
	h := FnHeader{Safety: HeaderSafety{Safety: safety}, Abi: abi}
	s.printFn(h, nil, EmptyGenerics, decl, argIdents, nil)
	s.p.End(ib)
}

// ---- types ----

func (s *prettyState) printType(t *Ty) {
	s.p.MaybePrintComment(t.Span.Lo)
	ib := s.p.Ibox(0)
	switch k := t.Kind.(type) {
	case *TySlice:
		s.p.Word("[")
		s.printType(k.Elem)
		s.p.Word("]")
	case *TyPtr:
		s.p.Word("*")
		s.printMutability(k.Mutbl, true)
		s.printType(k.Elem)
	case *TyRef:
		s.p.Word("&")
		s.printMutability(k.Mutbl, false)
		s.printType(k.Elem)
	case *TyNever:
		s.p.Word("!")
	case *TyTup:
		s.p.Popen()
		s.commasep(false, len(k.Elems), func(i int) { s.printType(k.Elems[i]) })
		if len(k.Elems) == 1 {
			s.p.Word(",")
		}
		s.p.Pclose()
	case *FnPtrTy:
		s.printTyFn(k.Abi, k.Safety, k.Decl, k.ParamIdents)
	case *UnsafeBinderTy:
		uib := s.p.Ibox(prettyIndentUnit)
		s.p.Word("unsafe")
		s.p.Nbsp()
		s.printType(k.Inner)
		s.p.End(uib)
	case *OpaqueTy:
		s.p.Word("/*impl Trait*/")
	case *TyTraitAscription:
		s.printBounds("impl", k.Bounds)
	case *TyPath:
		s.printQPath(k.QPath, false)
	case *TyTraitObject:
		if k.Syntax == TraitObjectDyn {
			s.p.WordNbsp("dyn")
		}
		for i, b := range k.Bounds {
			if i > 0 {
				s.p.Nbsp()
				s.p.WordSpace("+")
			}
			s.printPolyTraitRef(b)
		}
	case *TyArray:
		s.p.Word("[")
		s.printType(k.Elem)
		s.p.Word("; ")
		s.printConstArg(k.Len)
		s.p.Word("]")
	case *TyErr:
		s.p.Popen()
		s.p.Word("/*ERROR*/")
		s.p.Pclose()
	case *TyInfer:
		s.p.Word("_")
	case *TyPattern:
		s.printType(k.Base)
		s.p.Word(" is ")
		s.printTyPat(k.Pat)
	case *TyFieldOf:
		s.p.Word("field_of!(")
		s.printType(k.Base)
		s.p.Word(", ")
		if k.Variant != nil {
			s.printIdent(*k.Variant)
			s.p.Word(".")
		}
		s.printIdent(k.Field)
		s.p.Word(")")
	case *TyView:
		s.p.Word("view_type!(")
		s.printType(k.Base)
		s.p.Word(".{")
		if len(k.Fields) != 0 {
			s.p.Space()
			s.commasep(false, len(k.Fields), func(i int) { s.printIdent(k.Fields[i]) })
			s.p.Space()
		}
		s.p.Word("})")
	}
	s.p.End(ib)
}

func (s *prettyState) printTyPat(p *TyPat) {
	s.p.MaybePrintComment(p.Span.Lo)
	switch k := p.Kind.(type) {
	case *TyPatRange:
		s.printConstArg(k.Start)
		s.p.Word("..=")
		s.printConstArg(k.End)
	case *TyPatNotNull:
		s.p.WordSpace("not")
		s.p.Word("null")
	case *TyPatOr:
		s.p.Popen()
		for i, q := range k.Pats {
			if i > 0 {
				s.p.Word(" | ")
			}
			s.printTyPat(q)
		}
		s.p.Pclose()
	case *TyPatErr:
		s.p.Popen()
		s.p.Word("/*ERROR*/")
		s.p.Pclose()
	}
}

func (s *prettyState) printConstArg(c *ConstArg) {
	switch k := c.Kind.(type) {
	case *ConstArgTup:
		s.p.Popen()
		s.commasepCmnt(false, len(k.Elems), func(i int) { s.printConstArg(k.Elems[i]) },
			func(i int) base.Span { return k.Elems[i].Span })
		s.p.Pclose()
	case *ConstArgStruct:
		s.printQPath(k.QPath, true)
		s.p.Word(" ")
		s.p.Word("{")
		if len(k.Fields) != 0 {
			s.p.Nbsp()
		}
		s.commasep(false, len(k.Fields), func(i int) {
			f := k.Fields[i]
			s.p.Word(f.Field.Name)
			s.p.Word(":")
			s.p.Nbsp()
			s.printConstArg(f.Expr)
		})
		s.p.Word("}")
	case *ConstArgTupleCall:
		s.printQPath(k.QPath, true)
		s.p.Word("(")
		s.commasep(false, len(k.Args), func(i int) { s.printConstArg(k.Args[i]) })
		s.p.Word(")")
	case *ConstArgArray:
		s.p.Word("/* ARRAY EXPR */")
	case *ConstArgPath:
		s.printQPath(k.QPath, true)
	case *ConstArgAnon:
		s.nestedBody(k.Anon.Body)
	case *ConstArgError:
		s.p.Word("/*ERROR*/")
	case *ConstArgInfer:
		s.p.Word("_")
	case *ConstArgLiteral:
		if k.Negated {
			s.p.Word("-")
		}
		l := k.Lit
		l.Span = c.Span
		s.printLiteral(&l)
	}
}

// ---- paths ----

func (s *prettyState) printPath(p *Path, colonsBeforeParams bool) {
	s.printPathSegments(p.Span, p.Segments, colonsBeforeParams)
}

func (s *prettyState) printPathSegments(sp base.Span, segs []*PathSegment, colons bool) {
	s.p.MaybePrintComment(sp.Lo)
	for i, seg := range segs {
		if i > 0 {
			s.p.Word("::")
		}
		if seg.Ident.Name != PathRootName {
			s.printIdent(seg.Ident)
			s.printGenericArgs(seg.GenericArgsOf(), colons)
		}
	}
}

func (s *prettyState) printPathSegment(seg *PathSegment) {
	if seg.Ident.Name != PathRootName {
		s.printIdent(seg.Ident)
		s.printGenericArgs(seg.GenericArgsOf(), false)
	}
}

func (s *prettyState) printQPath(q QPath, colons bool) {
	switch q := q.(type) {
	case *QPathResolved:
		if q.QSelf == nil {
			s.printPath(q.Path, colons)
			return
		}
		s.p.Word("<")
		s.printType(q.QSelf)
		s.p.Space()
		s.p.WordSpace("as")
		segs := q.Path.Segments
		for i, seg := range segs[:len(segs)-1] {
			if i > 0 {
				s.p.Word("::")
			}
			if seg.Ident.Name != PathRootName {
				s.printIdent(seg.Ident)
				s.printGenericArgs(seg.GenericArgsOf(), colons)
			}
		}
		s.p.Word(">")
		s.p.Word("::")
		last := segs[len(segs)-1]
		s.printIdent(last.Ident)
		s.printGenericArgs(last.GenericArgsOf(), colons)
	case *QPathTypeRelative:
		if tp, ok := q.QSelf.Kind.(*TyPath); ok {
			if r, ok := tp.QPath.(*QPathResolved); ok && r.QSelf == nil {
				s.printType(q.QSelf)
				goto seg
			}
		}
		s.p.Word("<")
		s.printType(q.QSelf)
		s.p.Word(">")
	seg:
		s.p.Word("::")
		s.printIdent(q.Segment.Ident)
		s.printGenericArgs(q.Segment.GenericArgsOf(), colons)
	}
}

func (s *prettyState) printGenericArgs(ga *GenericArgs, colons bool) {
	switch ga.Parenthesized {
	case ParenNo:
		start := "<"
		if colons {
			start = "::<"
		}
		empty := true
		startOrComma := func() {
			if empty {
				empty = false
				s.p.Word(start)
			} else {
				s.p.WordSpace(",")
			}
		}
		if len(ga.Args) != 0 {
			startOrComma()
			s.commasep(false, len(ga.Args), func(i int) { s.printGenericArg(ga.Args[i]) })
		}
		for _, c := range ga.Constraints {
			startOrComma()
			s.printAssocItemConstraint(c)
		}
		if !empty {
			s.p.Word(">")
		}
	case ParenSugar:
		inputs, output, _ := ga.ParenSugarInputsOutput()
		s.p.Word("(")
		s.commasep(false, len(inputs), func(i int) { s.printType(inputs[i]) })
		s.p.Word(")")
		s.p.SpaceIfNotBOL()
		s.p.WordSpace("->")
		s.printType(output)
	case ParenReturnTypeNotation:
		s.p.Word("(..)")
	}
}

func (s *prettyState) printGenericArg(a GenericArg) {
	switch a := a.(type) {
	case *Ty:
		s.printType(a)
	case *ConstArg:
		s.printConstArg(a)
	case *InferArg:
		s.p.Word("_")
	}
}

func (s *prettyState) printAssocItemConstraint(c *AssocItemConstraint) {
	s.printIdent(c.Ident)
	if c.GenArgs != nil {
		s.printGenericArgs(c.GenArgs, false)
	}
	s.p.Space()
	switch k := c.Kind.(type) {
	case *ConstraintEquality:
		s.p.WordSpace("=")
		switch t := k.Term.(type) {
		case *Ty:
			s.printType(t)
		case *ConstArg:
			s.printConstArg(t)
		}
	case *ConstraintBound:
		s.printBounds(":", k.Bounds)
	}
}

// ---- literals ----

func (s *prettyState) printLiteral(l *Lit) {
	s.p.MaybePrintComment(l.Span.Lo)
	s.p.Word(LitDisplay(l))
}

// LitDisplay renders a literal as rustc's `Display for LitKind` (with
// suffix and the escapes of the pretty-printer).
func LitDisplay(l *Lit) string {
	v := syntax.LitValue{Style: syntax.StrStyle{Raw: l.Style.Raw, N: l.Style.Hashes}}
	switch l.Kind {
	case LitStr:
		v.Kind, v.Str = syntax.LvStr, l.Str
	case LitByteStr:
		v.Kind, v.Bytes = syntax.LvByteStr, []byte(l.Str)
	case LitCStr:
		// rustc prints the trailing NUL (syntax's LitValue.String drops it).
		if l.Style.Raw {
			d := strings.Repeat("#", int(l.Style.Hashes))
			return "cr" + d + `"` + l.Str + `"` + d
		}
		return `c"` + syntax.EscapeByteStrSymbol([]byte(l.Str)) + `"`
	case LitByte:
		v.Kind, v.Byte = syntax.LvByte, l.Byte
	case LitChar:
		v.Kind, v.Char = syntax.LvChar, l.Char
	case LitInt:
		v.Kind, v.Int = syntax.LvInt, l.Int
		v.IntTy = syntax.LitIntType{Kind: syntax.LitIntKind(l.IntType.Kind), Int: syntax.IntTy(l.IntType.Int), Uint: syntax.UintTy(l.IntType.Uint)}
	case LitFloat:
		v.Kind, v.Str = syntax.LvFloat, l.Str
		v.FloatTy = syntax.LitFloatType{Suffixed: l.FloatType.Suffixed, Ty: syntax.FloatTy(l.FloatType.Ty)}
	case LitBool:
		v.Kind, v.Bool = syntax.LvBool, l.Bool
	default:
		return "<err>"
	}
	return v.String()
}

// asmTemplateString is rustc's InlineAsmTemplatePiece::to_string.
func asmTemplateString(pieces []InlineAsmTemplatePiece) string {
	var sb strings.Builder
	for _, p := range pieces {
		if !p.IsPlaceholder {
			for _, c := range p.String {
				switch c {
				case '{':
					sb.WriteString("{{")
				case '}':
					sb.WriteString("}}")
				default:
					sb.WriteRune(c)
				}
			}
			continue
		}
		if p.Modifier != 0 {
			fmt.Fprintf(&sb, "{%d:%c}", p.OperandIdx, p.Modifier)
		} else {
			fmt.Fprintf(&sb, "{%d}", p.OperandIdx)
		}
	}
	return sb.String()
}
