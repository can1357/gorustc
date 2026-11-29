package syntax

import (
	"strconv"
	"strings"
	"unicode"

	"cmd/compile/internal/rust/base"
)

// This file ports rustc_ast_pretty::pprust::state (the AST pretty-printer
// behind `-Zunpretty=normal/expanded`, `stringify!`-free uses such as the
// `assert!` message and `pprust::*_to_string`). expr.rs, item.rs and
// fixup.rs live in print_ast_expr.go and print_ast_item.go.

// EditionFunc returns the edition a span is interpreted under; the printer
// uses it to decide whether an identifier must have been written raw.
type EditionFunc = func(base.Span) base.Edition

// PrintCrateOptions configures [PrintCrate].
type PrintCrateOptions struct {
	// SourceMap resolves positions to lines (trailing comments) and, by
	// default, spans to editions.
	SourceMap *base.SourceMap
	// File is the crate root file whose comments are interleaved with the
	// output; nil prints no comments.
	File *base.SourceFile
	// Edition is the crate's edition, used for spans outside any file.
	Edition base.Edition
	// EditionOf overrides the span-to-edition mapping.
	EditionOf EditionFunc
	// DollarCrateName (optional) resolves `$crate` identifiers to the name
	// of the crate they refer to, as rustc does when printing expanded code.
	DollarCrateName func(base.Span) string
	// ForcedBody (optional) returns the expanded form of a lazy body: a
	// block for a fn body (l.Group != nil), an expression for a const or
	// static initializer. A nil result prints the lazy body's tokens.
	ForcedBody func(l *LazyBody) (*Block, *Expr)
}

// PrintCrate renders krate as rustc's `print_crate`. Attributes rustc fakes
// up for expanded crates (`#![feature(prelude_import)]`, `#![no_std]`) are
// expected to be in krate's AST.
func PrintCrate(krate *Crate, opts PrintCrateOptions) string {
	ed := opts.EditionOf
	if ed == nil {
		sm, def := opts.SourceMap, opts.Edition
		ed = func(sp base.Span) base.Edition {
			if sp.Ctxt != base.RootCtxt {
				return sp.Edition(sm)
			}
			if sm != nil {
				if f := sm.File(sp.Lo); f != nil {
					return f.Edition
				}
			}
			return def
		}
	}
	s := newState(ed)
	s.dollarCrateName = opts.DollarCrateName
	s.forcedBody = opts.ForcedBody
	if opts.File != nil {
		s.comments = NewComments(opts.SourceMap, opts.File)
	}
	s.maybePrintShebang()
	s.printInnerAttributes(krate.Attrs)
	for _, it := range krate.Items {
		s.printItem(it)
	}
	s.printRemainingComments()
	return s.p.eof()
}

type state struct {
	tokenPrinter
	forcedBody func(*LazyBody) (*Block, *Expr)
}

// forced returns the expanded body of l, if the caller supplied one.
func (s *state) forced(l *LazyBody) (*Block, *Expr) {
	if l == nil || s.forcedBody == nil {
		return nil, nil
	}
	return s.forcedBody(l)
}

func newState(ed EditionFunc) *state {
	if ed == nil {
		ed = func(base.Span) base.Edition { return base.Edition2015 }
	}
	s := &state{tokenPrinter: tokenPrinter{editionOf: ed}}
	s.p.init()
	return s
}

func toString(ed EditionFunc, f func(s *state)) string {
	s := newState(ed)
	f(s)
	return s.p.eof()
}

// The *ToString functions render one node as rustc's `pprust::*_to_string`
// (no comments). ed may be nil (all spans are then treated as edition 2015).

// ExprToString renders an expression.
func ExprToString(e *Expr, ed EditionFunc) string {
	return toString(ed, func(s *state) { s.printExpr(e, fixupContext{}) })
}

// TyToString renders a type.
func TyToString(t *Ty, ed EditionFunc) string { return toString(ed, func(s *state) { s.printType(t) }) }

// PatToString renders a pattern.
func PatToString(p *Pat, ed EditionFunc) string {
	return toString(ed, func(s *state) { s.printPat(p) })
}

// ItemToString renders an item.
func ItemToString(i *Item, ed EditionFunc) string {
	return toString(ed, func(s *state) { s.printItem(i) })
}

// AssocItemToString renders an associated item.
func AssocItemToString(i *AssocItem, ed EditionFunc) string {
	return toString(ed, func(s *state) { s.printAssocItem(i) })
}

// ForeignItemToString renders a foreign item.
func ForeignItemToString(i *ForeignItem, ed EditionFunc) string {
	return toString(ed, func(s *state) { s.printForeignItem(i) })
}

// StmtToString renders a statement.
func StmtToString(st *Stmt, ed EditionFunc) string {
	return toString(ed, func(s *state) { s.printStmt(st) })
}

// PathToString renders a path.
func PathToString(p *Path, ed EditionFunc) string {
	return toString(ed, func(s *state) { s.printPath(p, false, 0) })
}

// PathSegmentToString renders a path segment.
func PathSegmentToString(p *PathSegment, ed EditionFunc) string {
	return toString(ed, func(s *state) { s.printPathSegment(p, false) })
}

// VisToString renders a visibility ("" or e.g. "pub(crate) ").
func VisToString(v *Visibility, ed EditionFunc) string {
	return toString(ed, func(s *state) { s.printVisibility(v) })
}

// BlockToString renders a block.
func BlockToString(b *Block, ed EditionFunc) string {
	return toString(ed, func(s *state) {
		cb, ib := s.head("")
		s.printBlock(b, cb, ib)
	})
}

// AttributeToString renders an attribute.
func AttributeToString(a *Attribute, ed EditionFunc) string {
	return toString(ed, func(s *state) { s.printAttribute(a) })
}

// AttrItemToString renders the inside of an attribute.
func AttrItemToString(ai *AttrItem, ed EditionFunc) string {
	return toString(ed, func(s *state) { s.printAttrItem(ai, ai.Path.Span) })
}

// MetaItemToString renders a meta item.
func MetaItemToString(m *MetaItem, ed EditionFunc) string {
	return toString(ed, func(s *state) { s.printMetaItem(m) })
}

// MetaListItemToString renders a meta item list element.
func MetaListItemToString(m *MetaItemInner, ed EditionFunc) string {
	return toString(ed, func(s *state) { s.printMetaListItem(m) })
}

// BoundsToString renders a bound list.
func BoundsToString(b []GenericBound, ed EditionFunc) string {
	return toString(ed, func(s *state) { s.printTypeBounds(b) })
}

// WherePredicateToString renders a where predicate.
func WherePredicateToString(w *WherePredicate, ed EditionFunc) string {
	return toString(ed, func(s *state) { s.printWherePredicate(w) })
}

// WhereBoundPredicateToString renders a bound where predicate.
func WhereBoundPredicateToString(w *WhereBoundPredicate, ed EditionFunc) string {
	return toString(ed, func(s *state) { s.printWhereBoundPredicate(w) })
}

// CrateToStringForMacros renders a crate's inner attributes and items
// without comments (rustc's `crate_to_string_for_macros`).
func CrateToStringForMacros(krate *Crate, ed EditionFunc) string {
	return toString(ed, func(s *state) {
		s.printInnerAttributes(krate.Attrs)
		for _, it := range krate.Items {
			s.printItem(it)
		}
	})
}

// ---- generic helpers ----

func (s *state) strsep(sep string, spaceBefore bool, b ppBreaks, n int, op func(i int)) {
	rb := s.p.rbox(0, b)
	for i := range n {
		if i > 0 {
			if spaceBefore {
				s.p.spaceBreak()
			}
			s.p.wordSpace(sep)
		}
		op(i)
	}
	s.p.end(rb)
}

func (s *state) commasep(b ppBreaks, n int, op func(i int)) { s.strsep(",", false, b, n, op) }

func (s *state) commasepCmnt(b ppBreaks, n int, op func(i int), span func(i int) base.Span) {
	rb := s.p.rbox(0, b)
	for i := range n {
		s.maybePrintComment(span(i).Hi)
		op(i)
		if i+1 < n {
			s.p.word(",")
			s.maybePrintTrailingComment(span(i), span(i+1).Hi, true)
			s.p.spaceIfNotBOL()
		}
	}
	s.p.end(rb)
}

func (s *state) commasepExprs(b ppBreaks, es []*Expr) {
	s.commasepCmnt(b, len(es), func(i int) { s.printExpr(es[i], fixupContext{}) },
		func(i int) base.Span { return es[i].Span })
}

func (s *state) head(w string) (ppBox, ppBox) {
	cb := s.p.cbox(ppIndentUnit)
	ib := s.p.ibox(0)
	if w != "" {
		s.p.wordNbsp(w)
	}
	return cb, ib
}

func (s *state) bopen(ib ppBox) {
	s.p.word("{")
	s.p.end(ib)
}

// rustDebugEscape is Rust's `str::escape_debug`.
func rustDebugEscape(str string) string {
	var sb strings.Builder
	for i, c := range str {
		writeCharEscapeDebug(&sb, c, i == 0)
	}
	return sb.String()
}

func writeCharEscapeDebug(sb *strings.Builder, c rune, graphemeExt bool) {
	switch c {
	case 0:
		sb.WriteString(`\0`)
	case '\t':
		sb.WriteString(`\t`)
	case '\r':
		sb.WriteString(`\r`)
	case '\n':
		sb.WriteString(`\n`)
	case '\\', '"', '\'':
		sb.WriteByte('\\')
		sb.WriteRune(c)
	default:
		if (graphemeExt && unicode.Is(unicode.Mn, c)) || !(unicode.IsPrint(c) || c == ' ') {
			sb.WriteString(`\u{`)
			sb.WriteString(strconv.FormatInt(int64(c), 16))
			sb.WriteByte('}')
			return
		}
		sb.WriteRune(c)
	}
}

func (s *state) printString(str string, style StrStyle) {
	if style.Raw {
		d := strings.Repeat("#", int(style.N))
		s.p.word("r" + d + `"` + str + `"` + d)
		return
	}
	s.p.word(`"` + rustDebugEscape(str) + `"`)
}

func (s *state) printTokenLiteral(l Lit, span base.Span) {
	s.maybePrintComment(span.Lo)
	s.p.word(literalToString(l))
}

// ---- attributes ----

func (s *state) printInnerAttributes(attrs []*Attribute) bool {
	return s.printEitherAttributes(attrs, AttrInner, false, true)
}

func (s *state) printOuterAttributes(attrs []*Attribute) bool {
	return s.printEitherAttributes(attrs, AttrOuter, false, true)
}

func (s *state) printInnerAttributesNoTrailingHardbreak(attrs []*Attribute) bool {
	return s.printEitherAttributes(attrs, AttrInner, false, false)
}

func (s *state) printOuterAttributesInline(attrs []*Attribute) bool {
	return s.printEitherAttributes(attrs, AttrOuter, true, true)
}

func (s *state) printEitherAttributes(attrs []*Attribute, kind AttrStyle, inline, trailingHardbreak bool) bool {
	printed := false
	for _, a := range attrs {
		if a.Style == kind && s.printAttributeInline(a, inline) {
			if inline {
				s.p.nbsp()
			}
			printed = true
		}
	}
	if printed && trailingHardbreak && !inline {
		s.p.hardbreakIfNotBOL()
	}
	return printed
}

func (s *state) printAttribute(a *Attribute) { s.printAttributeInline(a, false) }

func (s *state) printAttributeInline(a *Attribute, inline bool) bool {
	if a.Kind == AttrSynthetic {
		return false
	}
	if !inline {
		s.p.hardbreakIfNotBOL()
	}
	s.maybePrintComment(a.Span.Lo)
	switch a.Kind {
	case AttrNormal:
		if a.Style == AttrInner {
			s.p.word("#![")
		} else {
			s.p.word("#[")
		}
		s.printAttrItem(&a.Normal.Item, a.Span)
		s.p.word("]")
	case AttrDocComment:
		s.p.word(DocCommentToString(a.DocKind, a.Style, a.Doc))
		s.p.hardbreak()
	case AttrGenerated:
		s.p.word(a.Generated.Descr())
	}
	return true
}

func (s *state) printAttrItem(item *AttrItem, span base.Span) {
	ib := s.p.ibox(0)
	if item.Unsafety.Kind == SafetyUnsafe {
		s.p.word("unsafe")
		s.p.popen()
	}
	switch item.Args.Kind {
	case AttrArgsDelimited:
		d := &item.Args.Delim
		s.printMacCommon(func() { s.printPath(&item.Path, false, 0) }, false, nil, d.Delim, nil, d.Tokens, true, span)
	case AttrArgsEmpty:
		s.printPath(&item.Path, false, 0)
	case AttrArgsEq:
		s.printPath(&item.Path, false, 0)
		s.p.spaceBreak()
		s.p.wordSpace("=")
		s.p.word(s.sub(func(t *state) { t.printExpr(item.Args.Expr, fixupContext{}) }))
	}
	if item.Unsafety.Kind == SafetyUnsafe {
		s.p.pclose()
	}
	s.p.end(ib)
}

func (s *state) printMetaListItem(item *MetaItemInner) {
	if item.Item != nil {
		s.printMetaItem(item.Item)
	} else {
		s.printMetaItemLit(item.Lit)
	}
}

func (s *state) printMetaItemLit(l *MetaItemLit) { s.printTokenLiteral(l.AsTokenLit(), l.Span) }

func (s *state) printMetaItem(item *MetaItem) {
	ib := s.p.ibox(ppIndentUnit)
	if item.Unsafety.Kind == SafetyUnsafe {
		s.p.word("unsafe")
		s.p.popen()
	}
	s.printPath(&item.Path, false, 0)
	switch item.Kind.Kind {
	case MetaNameValue:
		s.p.spaceBreak()
		s.p.wordSpace("=")
		s.printMetaItemLit(&item.Kind.Lit)
	case MetaList:
		s.p.popen()
		l := item.Kind.List
		s.commasep(ppConsistent, len(l), func(i int) { s.printMetaListItem(&l[i]) })
		s.p.pclose()
	}
	if item.Unsafety.Kind == SafetyUnsafe {
		s.p.pclose()
	}
	s.p.end(ib)
}

// ---- macros ----

func (s *state) printMac(m *MacCall) {
	s.printMacCommon(func() { s.printPath(&m.Path, false, 0) }, true, nil, m.Args.Delim, nil, m.Args.Tokens,
		true, m.Span())
}

func (s *state) printMacDef(def *MacroDef, ident base.Ident, sp base.Span, printVis func()) {
	if e := def.EiiDeclaration; e != nil {
		s.p.word("#[eii_declaration(")
		s.printPath(&e.ForeignItem, false, 0)
		if e.ImplUnsafe {
			s.p.word(",")
			s.p.spaceBreak()
			s.p.word("unsafe")
		}
		s.p.word(")]")
		s.p.hardbreak()
	}
	kw, bang := "macro_rules", true
	if !def.MacroRules {
		printVis()
		kw, bang = "macro", false
	}
	s.printMacCommon(func() { s.p.word(kw) }, bang, &ident, def.Body.Delim, nil, def.Body.Tokens, true, sp)
	if def.Body.NeedSemicolon() {
		s.p.word(";")
	}
}

// ---- paths ----

func (s *state) printPath(path *Path, colonsBeforeParams bool, depth int) {
	s.maybePrintComment(path.Span.Lo)
	segs := path.Segments[:len(path.Segments)-depth]
	for i := range segs {
		if i > 0 {
			s.p.word("::")
		}
		s.printPathSegment(&segs[i], colonsBeforeParams)
	}
}

func (s *state) printPathSegment(seg *PathSegment, colonsBeforeParams bool) {
	if seg.Ident.Name != KwPathRoot {
		s.printIdent(seg.Ident)
		if seg.Args != nil {
			s.printGenericArgs(seg.Args, colonsBeforeParams)
		}
	}
}

func (s *state) printQPath(path *Path, qself *QSelf, colonsBeforeParams bool) {
	s.p.word("<")
	s.printType(qself.Ty)
	if qself.Position > 0 {
		s.p.spaceBreak()
		s.p.wordSpace("as")
		s.printPath(path, false, len(path.Segments)-qself.Position)
	}
	s.p.word(">")
	for i := qself.Position; i < len(path.Segments); i++ {
		seg := &path.Segments[i]
		s.p.word("::")
		s.printIdent(seg.Ident)
		if seg.Args != nil {
			s.printGenericArgs(seg.Args, colonsBeforeParams)
		}
	}
}

func (s *state) printGenericArgs(args GenericArgs, colonsBeforeParams bool) {
	if colonsBeforeParams {
		s.p.word("::")
	}
	switch a := args.(type) {
	case *AngleBracketedArgs:
		s.p.word("<")
		s.commasep(ppInconsistent, len(a.Args), func(i int) {
			switch arg := a.Args[i].(type) {
			case *AssocItemConstraint:
				s.printAssocItemConstraint(arg)
			case GenericArg:
				s.printGenericArg(arg)
			}
		})
		s.p.word(">")
	case *ParenthesizedArgs:
		s.p.word("(")
		s.commasep(ppInconsistent, len(a.Inputs), func(i int) { s.printParam(a.Inputs[i], false) })
		s.p.word(")")
		s.printFnRetTy(&a.Output)
	case *ParenthesizedElidedArgs:
		s.p.word("(")
		s.p.word("..")
		s.p.word(")")
	}
}

func (s *state) printAssocItemConstraint(c *AssocItemConstraint) {
	s.printIdent(c.Ident)
	if c.GenArgs != nil {
		s.printGenericArgs(c.GenArgs, false)
	}
	s.p.spaceBreak()
	switch k := c.Kind.(type) {
	case *AssocConstraintEquality:
		s.p.wordSpace("=")
		switch t := k.Term.(type) {
		case *Ty:
			s.printType(t)
		case *AnonConst:
			s.printExprAnonConst(t, nil)
		}
	case *AssocConstraintBound:
		if len(k.Bounds) > 0 {
			s.p.wordNbsp(":")
			s.printTypeBounds(k.Bounds)
		}
	}
}

func (s *state) printGenericArg(a GenericArg) {
	switch a := a.(type) {
	case *Lifetime:
		s.printLifetime(a)
	case *Ty:
		s.printType(a)
	case *AnonConst:
		s.printExpr(a.Value, fixupContext{})
	}
}

func (s *state) printLifetime(l *Lifetime) { s.p.word(l.Ident.Name) }

func (s *state) printOptLifetime(l *Lifetime) {
	if l != nil {
		s.printLifetime(l)
		s.p.nbsp()
	}
}

// ---- types ----

func (s *state) printTyPat(pat *TyPattern) {
	switch k := pat.Kind.(type) {
	case *TyPatRange:
		if k.Start != nil {
			s.printExprAnonConst(k.Start, nil)
		}
		s.p.word("..")
		if k.End != nil {
			if k.EndKind.IsIncluded() {
				s.p.word("=")
			}
			s.printExprAnonConst(k.End, nil)
		}
	case *TyPatNotNull:
		s.p.word("!null")
	case *TyPatOr:
		for i, p := range k.Pats {
			if i > 0 {
				s.p.word(" | ")
			}
			s.printTyPat(p)
		}
	}
}

func (s *state) printView(fields []base.Ident) {
	s.p.word(".{")
	if len(fields) > 0 {
		s.p.spaceBreak()
		s.commasep(ppConsistent, len(fields), func(i int) { s.printIdent(fields[i]) })
		s.p.spaceBreak()
	}
	s.p.word("}")
}

func (s *state) printType(ty *Ty) {
	s.maybePrintComment(ty.Span.Lo)
	ib := s.p.ibox(0)
	switch k := ty.Kind.(type) {
	case *TySlice:
		s.p.word("[")
		s.printType(k.Elem)
		s.p.word("]")
	case *TyPtr:
		s.p.word("*")
		s.printMutability(k.Mut, true)
		s.printType(k.Elem)
	case *TyRef:
		s.p.word("&")
		s.printOptLifetime(k.Lifetime)
		s.printMutability(k.Mut, false)
		s.printType(k.Elem)
	case *TyPinnedRef:
		s.p.word("&")
		s.printOptLifetime(k.Lifetime)
		s.p.word("pin ")
		s.printMutability(k.Mut, true)
		s.printType(k.Elem)
	case *TyNever:
		s.p.word("!")
	case *TyTup:
		s.p.popen()
		s.commasep(ppInconsistent, len(k.Elems), func(i int) { s.printType(k.Elems[i]) })
		if len(k.Elems) == 1 {
			s.p.word(",")
		}
		s.p.pclose()
	case *TyParen:
		s.p.popen()
		s.printType(k.Ty)
		s.p.pclose()
	case *FnPtrTy:
		s.printTyFn(k.Ext, k.Safety, k.Decl, nil, k.GenericParams)
	case *UnsafeBinderTy:
		ib := s.p.ibox(ppIndentUnit)
		s.p.word("unsafe")
		s.printGenericParams(k.GenericParams)
		s.p.nbsp()
		s.printType(k.InnerTy)
		s.p.end(ib)
	case *TyPath:
		if k.QSelf == nil {
			s.printPath(&k.Path, false, 0)
		} else {
			s.printQPath(&k.Path, k.QSelf, false)
		}
	case *TyTraitObject:
		if k.Syntax == TraitObjectDyn {
			s.p.wordNbsp("dyn")
		}
		s.printTypeBounds(k.Bounds)
	case *TyImplTrait:
		s.p.wordNbsp("impl")
		s.printTypeBounds(k.Bounds)
	case *TyArray:
		s.p.word("[")
		s.printType(k.Elem)
		s.p.word("; ")
		s.printExpr(k.Len.Value, fixupContext{})
		s.p.word("]")
	case *TyInfer:
		s.p.word("_")
	case *TyImplicitSelf:
		s.p.word("Self")
	case *MacCall:
		s.printMac(k)
	case *TyCVarArgs:
		s.p.word("...")
	case *TyPat:
		s.printType(k.Ty)
		s.p.word(" is ")
		s.printTyPat(k.Pat)
	case *TyFieldOf:
		s.p.word("k#field_of")
		s.p.popen()
		ib := s.p.ibox(0)
		s.printType(k.Ty)
		s.p.word(",")
		s.p.spaceBreak()
		if k.Variant.Name != "" {
			s.printIdent(k.Variant)
			s.p.word(".")
		}
		s.printIdent(k.Field)
		s.p.end(ib)
		s.p.pclose()
	case *TyView:
		s.printType(k.Ty)
		s.printView(k.Fields)
	case *TyGcaMacro:
		s.p.wordNbsp("core::gca!")
		s.p.popen()
		s.printExpr(k.Expr, fixupContext{})
		s.p.pclose()
	default:
		base.Bugf("printType: unexpected %T", ty.Kind)
	}
	s.p.end(ib)
}

func (s *state) printFormalGenericParams(ps []*GenericParam) {
	if len(ps) > 0 {
		s.p.word("for")
		s.printGenericParams(ps)
		s.p.nbsp()
	}
}

func (s *state) printPolyTraitRef(t *PolyTraitRef) {
	if t.Parens {
		s.p.popen()
	}
	s.printFormalGenericParams(t.BoundGenericParams)
	switch t.Modifiers.Constness.Kind {
	case BoundConstAlways:
		s.p.wordSpace("const")
	case BoundConstMaybe:
		s.p.wordSpace("[const]")
	}
	if t.Modifiers.Asyncness.Async {
		s.p.wordSpace("async")
	}
	switch t.Modifiers.Polarity.Kind {
	case BoundNegative:
		s.p.word("!")
	case BoundMaybe:
		s.p.word("?")
	}
	s.printPath(&t.TraitRef.Path, false, 0)
	if t.Parens {
		s.p.pclose()
	}
}

func (s *state) printTypeBounds(bounds []GenericBound) {
	for i, b := range bounds {
		if i > 0 {
			s.p.nbsp()
			s.p.wordSpace("+")
		}
		switch b := b.(type) {
		case *PolyTraitRef:
			s.printPolyTraitRef(b)
		case *Lifetime:
			s.printLifetime(b)
		case *PreciseCapturing:
			s.p.word("use")
			s.p.word("<")
			s.commasep(ppInconsistent, len(b.Args), func(i int) {
				switch a := b.Args[i].(type) {
				case *PreciseCapturingPath:
					s.printPath(&a.Path, false, 0)
				case *Lifetime:
					s.printLifetime(a)
				}
			})
			s.p.word(">")
		}
	}
}

func (s *state) printLifetimeBounds(bounds []GenericBound) {
	for i, b := range bounds {
		if i > 0 {
			s.p.word(" + ")
		}
		l, ok := b.(*Lifetime)
		if !ok {
			base.Bugf("expected a lifetime bound, found a trait bound")
		}
		s.printLifetime(l)
	}
}

func (s *state) printGenericParams(ps []*GenericParam) {
	if len(ps) == 0 {
		return
	}
	s.p.word("<")
	s.commasep(ppInconsistent, len(ps), func(i int) {
		param := ps[i]
		s.printOuterAttributesInline(param.Attrs)
		switch k := param.Kind.(type) {
		case *GenericParamLifetime:
			s.p.word(param.Ident.Name)
			if len(param.Bounds) > 0 {
				s.p.wordNbsp(":")
				s.printLifetimeBounds(param.Bounds)
			}
		case *GenericParamType:
			s.printIdent(param.Ident)
			if len(param.Bounds) > 0 {
				s.p.wordNbsp(":")
				s.printTypeBounds(param.Bounds)
			}
			if k.Default != nil {
				s.p.spaceBreak()
				s.p.wordSpace("=")
				s.printType(k.Default)
			}
		case *GenericParamConst:
			s.p.wordSpace("const")
			s.printIdent(param.Ident)
			s.p.spaceBreak()
			s.p.wordSpace(":")
			s.printType(k.Ty)
			if len(param.Bounds) > 0 {
				s.p.wordNbsp(":")
				s.printTypeBounds(param.Bounds)
			}
			if k.Default != nil {
				s.p.spaceBreak()
				s.p.wordSpace("=")
				s.printExpr(k.Default.Value, fixupContext{})
			}
		}
	})
	s.p.word(">")
}

func (s *state) printMutability(m Mutability, printConst bool) {
	if m == MutMut {
		s.p.wordNbsp("mut")
	} else if printConst {
		s.p.wordNbsp("const")
	}
}

func (s *state) printParam(input *Param, isClosure bool) {
	ib := s.p.ibox(ppIndentUnit)
	s.printOuterAttributesInline(input.Attrs)
	if _, infer := input.Ty.Kind.(*TyInfer); infer && isClosure {
		s.printPat(input.Pat)
	} else if es, ok := input.ToSelf(); ok {
		s.printExplicitSelf(&es)
	} else {
		if _, missing := input.Pat.Kind.(*PatMissing); !missing {
			if input.HasConstKeyword {
				s.p.wordNbsp("const")
			}
			s.printPat(input.Pat)
			s.p.word(":")
			s.p.spaceBreak()
		}
		s.printType(input.Ty)
	}
	s.p.end(ib)
}

func (s *state) printExplicitSelf(es *ExplicitSelf) {
	switch es.Kind {
	case SelfValue:
		s.printMutability(es.Mut, false)
		s.p.word("self")
	case SelfRegion:
		s.p.word("&")
		s.printOptLifetime(es.Lifetime)
		s.printMutability(es.Mut, false)
		s.p.word("self")
	case SelfPinned:
		s.p.word("&")
		s.printOptLifetime(es.Lifetime)
		s.p.word("pin ")
		s.printMutability(es.Mut, true)
		s.p.word("self")
	case SelfExplicit:
		s.printMutability(es.Mut, false)
		s.p.word("self")
		s.p.wordSpace(":")
		s.printType(es.Ty)
	}
}

func (s *state) printFnRetTy(r *FnRetTy) {
	if r.Ty != nil {
		s.p.spaceIfNotBOL()
		ib := s.p.ibox(ppIndentUnit)
		s.p.wordSpace("->")
		s.printType(r.Ty)
		s.p.end(ib)
		s.maybePrintComment(r.Ty.Span.Lo)
	}
}

func (s *state) printTyFn(ext Extern, safety Safety, decl *FnDecl, name *base.Ident, gps []*GenericParam) {
	ib := s.p.ibox(ppIndentUnit)
	s.printFormalGenericParams(gps)
	s.printFn(decl, FnHeader{Safety: safety, Ext: ext}, name, &Generics{})
	s.p.end(ib)
}

func (s *state) printFnHeaderInfo(h *FnHeader) {
	s.printConstness(h.Constness)
	if h.CoroutineMarker != nil {
		s.printCoroutineMarker(h.CoroutineMarker.Kind)
	}
	s.printSafety(h.Safety)
	switch h.Ext.Kind {
	case ExternImplicit:
		s.p.wordNbsp("extern")
	case ExternExplicit:
		s.p.wordNbsp("extern")
		s.printTokenLiteral(h.Ext.Abi.AsTokenLit(), h.Ext.Abi.Span)
		s.p.nbsp()
	}
	s.p.word("fn")
}

func (s *state) printCoroutineMarker(k CoroutineKind) {
	switch k {
	case CoroutineGen:
		s.p.wordNbsp("gen")
	case CoroutineAsync:
		s.p.wordNbsp("async")
	case CoroutineAsyncGen:
		s.p.wordNbsp("async")
		s.p.wordNbsp("gen")
	}
}

func (s *state) printSafety(sf Safety) {
	switch sf.Kind {
	case SafetySafe:
		s.p.wordNbsp("safe")
	case SafetyUnsafe:
		s.p.wordNbsp("unsafe")
	}
}

func (s *state) printConstness(c Const) {
	if c.Yes {
		s.p.wordNbsp("const")
	}
}

// ---- statements and blocks ----

func (s *state) printStmt(st *Stmt) {
	s.maybePrintComment(st.Span.Lo)
	switch k := st.Kind.(type) {
	case *Local:
		s.printOuterAttributes(k.Attrs)
		s.p.spaceIfNotBOL()
		ib1 := s.p.ibox(ppIndentUnit)
		if k.Super.Ok {
			s.p.wordNbsp("super")
		}
		s.p.wordNbsp("let")
		ib2 := s.p.ibox(ppIndentUnit)
		s.printPat(k.Pat)
		if k.Ty != nil {
			s.p.wordSpace(":")
			s.printType(k.Ty)
		}
		s.p.end(ib2)
		if k.Init != nil {
			s.p.nbsp()
			s.p.wordSpace("=")
			s.printExprCondParen(k.Init, k.Else != nil && exprTrailingBrace(k.Init), fixupContext{})
			if k.Else != nil {
				cb := s.p.cbox(ppIndentUnit)
				ib := s.p.ibox(ppIndentUnit)
				s.p.word(" else ")
				s.printBlock(k.Else, cb, ib)
			}
		}
		s.p.word(";")
		s.p.end(ib1)
	case *StmtItem:
		s.printItem(k.Item)
	case *StmtExpr:
		s.p.spaceIfNotBOL()
		s.printExprOuterAttrStyle(k.Expr, false, newStmtFixup())
		if exprRequiresSemiToBeStmt(k.Expr) {
			s.p.word(";")
		}
	case *StmtSemi:
		s.p.spaceIfNotBOL()
		s.printExprOuterAttrStyle(k.Expr, false, newStmtFixup())
		s.p.word(";")
	case *StmtEmpty:
		s.p.spaceIfNotBOL()
		s.p.word(";")
	case *MacCallStmt:
		s.p.spaceIfNotBOL()
		s.printOuterAttributes(k.Attrs)
		s.printMac(k.Mac)
		if k.Style == MacStmtSemicolon {
			s.p.word(";")
		}
	}
	s.maybePrintTrailingComment(st.Span, 0, false)
}

func (s *state) printBlock(b *Block, cb, ib ppBox) { s.printBlockMaybeUnclosed(b, nil, true, cb, ib) }

func (s *state) printBlockUnclosedIndent(b *Block, ib ppBox) {
	s.printBlockMaybeUnclosed(b, nil, false, ppBox{}, ib)
}

func (s *state) printBlockWithAttrs(b *Block, attrs []*Attribute, cb, ib ppBox) {
	s.printBlockMaybeUnclosed(b, attrs, true, cb, ib)
}

func (s *state) printBlockMaybeUnclosed(b *Block, attrs []*Attribute, hasCb bool, cb, ib ppBox) {
	if b.Rules != BlockDefault {
		s.p.wordSpace("unsafe")
	}
	s.maybePrintComment(b.Span.Lo)
	s.bopen(ib)
	hasAttrs := s.printInnerAttributes(attrs)
	for i, st := range b.Stmts {
		if e, ok := st.Kind.(*StmtExpr); ok && i == len(b.Stmts)-1 {
			s.maybePrintComment(st.Span.Lo)
			s.p.spaceIfNotBOL()
			s.printExprOuterAttrStyle(e.Expr, false, newStmtFixup())
			s.maybePrintTrailingComment(e.Expr.Span, b.Span.Hi, true)
		} else {
			s.printStmt(st)
		}
	}
	noSpace := !hasAttrs && len(b.Stmts) == 0
	if hasCb {
		s.bclose(b.Span, noSpace, cb)
	} else {
		s.bcloseMaybeOpen(b.Span, noSpace)
	}
}

func (s *state) printLet(pat *Pat, e *Expr, fixup fixupContext) {
	s.p.word("let ")
	s.printPat(pat)
	s.p.spaceBreak()
	s.p.wordSpace("=")
	s.printExprCondParen(e, fixup.needsParAsLetScrutinee(e), fixupContext{})
}

// ---- inline asm ----

func isExplicitReg(op *InlineAsmOperand) bool {
	switch op.Kind {
	case AsmOperandIn, AsmOperandOut, AsmOperandInOut, AsmOperandSplitInOut:
		return !op.Reg.IsClass
	}
	return false
}

func asmTemplateString(pieces []InlineAsmTemplatePiece, remap []int) string {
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
		idx := p.OperandIdx
		if remap != nil {
			idx = remap[idx]
		}
		sb.WriteByte('{')
		sb.WriteString(strconv.Itoa(idx))
		if p.Modifier != 0 {
			sb.WriteByte(':')
			sb.WriteRune(p.Modifier)
		}
		sb.WriteByte('}')
	}
	return sb.String()
}

var asmOptionNames = [...]string{"pure", "nomem", "readonly", "preserves_flags", "noreturn", "nostack",
	"att_syntax", "raw", "may_unwind"}

func (s *state) printInlineAsm(asm *InlineAsm) {
	needsReorder := false
	seen := false
	for i := range asm.Operands {
		if isExplicitReg(&asm.Operands[i]) {
			seen = true
		} else if seen {
			needsReorder = true
			break
		}
	}
	var template string
	ops := make([]*InlineAsmOperand, 0, len(asm.Operands))
	if !needsReorder {
		template = asmTemplateString(asm.Template, nil)
		for i := range asm.Operands {
			ops = append(ops, &asm.Operands[i])
		}
	} else {
		var order []int
		for i := range asm.Operands {
			if !isExplicitReg(&asm.Operands[i]) {
				order = append(order, i)
			}
		}
		for i := range asm.Operands {
			if isExplicitReg(&asm.Operands[i]) {
				order = append(order, i)
			}
		}
		remap := make([]int, len(asm.Operands))
		for n, o := range order {
			remap[o] = n
			ops = append(ops, &asm.Operands[o])
		}
		template = asmTemplateString(asm.Template, remap)
	}
	n := 1 + len(ops) + len(asm.ClobberAbis)
	if asm.Options != 0 {
		n++
	}
	printReg := func(r InlineAsmRegOrRegClass) {
		if r.IsClass {
			s.p.word(r.Name)
		} else {
			s.printString(r.Name, StrStyle{})
		}
	}
	s.p.popen()
	s.commasep(ppConsistent, n, func(i int) {
		switch {
		case i == 0:
			s.printString(template, StrStyle{})
		case i <= len(ops):
			op := ops[i-1]
			switch op.Kind {
			case AsmOperandIn:
				s.p.word("in")
				s.p.popen()
				printReg(op.Reg)
				s.p.pclose()
				s.p.spaceBreak()
				s.printExpr(op.Expr, fixupContext{})
			case AsmOperandOut:
				if op.Late {
					s.p.word("lateout")
				} else {
					s.p.word("out")
				}
				s.p.popen()
				printReg(op.Reg)
				s.p.pclose()
				s.p.spaceBreak()
				if op.Expr != nil {
					s.printExpr(op.Expr, fixupContext{})
				} else {
					s.p.word("_")
				}
			case AsmOperandInOut, AsmOperandSplitInOut:
				if op.Late {
					s.p.word("inlateout")
				} else {
					s.p.word("inout")
				}
				s.p.popen()
				printReg(op.Reg)
				s.p.pclose()
				s.p.spaceBreak()
				s.printExpr(op.Expr, fixupContext{})
				if op.Kind == AsmOperandSplitInOut {
					s.p.spaceBreak()
					s.p.wordSpace("=>")
					if op.OutExpr != nil {
						s.printExpr(op.OutExpr, fixupContext{})
					} else {
						s.p.word("_")
					}
				}
			case AsmOperandConst:
				s.p.word("const")
				s.p.spaceBreak()
				s.printExpr(op.AnonConst.Value, fixupContext{})
			case AsmOperandSym:
				s.p.word("sym")
				s.p.spaceBreak()
				if op.Sym.QSelf != nil {
					s.printQPath(&op.Sym.Path, op.Sym.QSelf, true)
				} else {
					s.printPath(&op.Sym.Path, true, 0)
				}
			case AsmOperandLabel:
				cb, ib := s.head("label")
				s.printBlock(op.Block, cb, ib)
			}
		case i <= len(ops)+len(asm.ClobberAbis):
			s.p.word("clobber_abi")
			s.p.popen()
			s.printString(asm.ClobberAbis[i-1-len(ops)].Abi, StrStyle{})
			s.p.pclose()
		default:
			s.p.word("options")
			s.p.popen()
			var names []string
			for b, nm := range asmOptionNames {
				if asm.Options&(1<<b) != 0 {
					names = append(names, nm)
				}
			}
			s.commasep(ppInconsistent, len(names), func(i int) { s.p.word(names[i]) })
			s.p.pclose()
		}
	})
	s.p.pclose()
}

// ---- patterns ----

func (s *state) printPatParenIfOr(p *Pat) {
	_, or := p.Kind.(*PatOr)
	if or {
		s.p.popen()
	}
	s.printPat(p)
	if or {
		s.p.pclose()
	}
}

func (s *state) printPat(pat *Pat) {
	s.maybePrintComment(pat.Span.Lo)
	switch k := pat.Kind.(type) {
	case *PatMissing:
		base.Bugf("printPat: missing pattern")
	case *PatWild:
		s.p.word("_")
	case *PatNever:
		s.p.word("!")
	case *PatIdent:
		if k.Binding.Mut == MutMut {
			s.p.wordNbsp("mut")
		}
		if br := k.Binding.ByRef; br.Yes {
			s.p.wordNbsp("ref")
			if br.Pinned == Pinned {
				s.p.wordNbsp("pin")
			}
			if br.Mut == MutMut {
				s.p.wordNbsp("mut")
			} else if br.Pinned == Pinned {
				s.p.wordNbsp("const")
			}
		}
		s.printIdent(k.Ident)
		if k.Sub != nil {
			s.p.spaceBreak()
			s.p.wordSpace("@")
			s.printPatParenIfOr(k.Sub)
		}
	case *PatTupleStruct:
		if k.QSelf != nil {
			s.printQPath(&k.Path, k.QSelf, true)
		} else {
			s.printPath(&k.Path, true, 0)
		}
		s.p.popen()
		s.commasep(ppInconsistent, len(k.Pats), func(i int) { s.printPat(k.Pats[i]) })
		s.p.pclose()
	case *PatOr:
		s.strsep("|", true, ppInconsistent, len(k.Pats), func(i int) { s.printPat(k.Pats[i]) })
	case *PatPath:
		if k.QSelf == nil {
			s.printPath(&k.Path, true, 0)
		} else {
			s.printQPath(&k.Path, k.QSelf, false)
		}
	case *PatStruct:
		if k.QSelf != nil {
			s.printQPath(&k.Path, k.QSelf, true)
		} else {
			s.printPath(&k.Path, true, 0)
		}
		s.p.nbsp()
		s.p.word("{")
		empty := len(k.Fields) == 0 && !k.Rest.Rest
		if !empty {
			s.p.spaceBreak()
		}
		s.commasepCmnt(ppConsistent, len(k.Fields), func(i int) {
			f := k.Fields[i]
			cb := s.p.cbox(ppIndentUnit)
			if !f.IsShorthand {
				s.printIdent(f.Ident)
				s.p.wordNbsp(":")
			}
			s.printPat(f.Pat)
			s.p.end(cb)
		}, func(i int) base.Span { return k.Fields[i].Pat.Span })
		if k.Rest.Rest {
			if len(k.Fields) > 0 {
				s.p.wordSpace(",")
			}
			s.p.word("..")
		}
		if !empty {
			s.p.spaceBreak()
		}
		s.p.word("}")
	case *PatTuple:
		s.p.popen()
		s.commasep(ppInconsistent, len(k.Pats), func(i int) { s.printPat(k.Pats[i]) })
		if len(k.Pats) == 1 {
			s.p.word(",")
		}
		s.p.pclose()
	case *PatDeref:
		s.p.word("deref!")
		s.p.popen()
		s.printPat(k.Pat)
		s.p.pclose()
	case *PatRef:
		s.p.word("&")
		if k.Pinned == Pinned {
			s.p.word("pin ")
			if k.Mut == MutNot {
				s.p.word("const ")
			}
		}
		if k.Mut == MutMut {
			s.p.word("mut ")
		}
		if id, ok := k.Pat.Kind.(*PatIdent); ok && id.Binding == (BindingMode{Mut: MutMut}) {
			s.p.popen()
			s.printPat(k.Pat)
			s.p.pclose()
		} else {
			s.printPatParenIfOr(k.Pat)
		}
	case *PatExpr:
		s.printExpr(k.Expr, fixupContext{})
	case *PatRange:
		if k.Start != nil {
			s.printExpr(k.Start, fixupContext{})
		}
		switch k.EndKind {
		case RangeEndIncludedDotDotDot:
			s.p.word("...")
		case RangeEndIncludedDotDotEq:
			s.p.word("..=")
		default:
			s.p.word("..")
		}
		if k.End != nil {
			s.printExpr(k.End, fixupContext{})
		}
	case *PatGuard:
		s.p.popen()
		s.printPat(k.Pat)
		s.p.spaceBreak()
		s.p.wordSpace("if")
		s.printExpr(k.Guard.Cond, fixupContext{})
		s.p.pclose()
	case *PatSlice:
		s.p.word("[")
		s.commasep(ppInconsistent, len(k.Pats), func(i int) { s.printPat(k.Pats[i]) })
		s.p.word("]")
	case *PatRest:
		s.p.word("..")
	case *PatParen:
		s.p.popen()
		s.printPat(k.Pat)
		s.p.pclose()
	case *MacCall:
		s.printMac(k)
	default:
		base.Bugf("printPat: unexpected %T", pat.Kind)
	}
}

// NodePrintOptions configures the *ToStringOpts printers.
type NodePrintOptions struct {
	// EditionOf may be nil (edition 2015).
	EditionOf EditionFunc
	// DollarCrateName (optional) converts `$crate` identifiers as rustc's
	// `IdentPrinter` does.
	DollarCrateName func(base.Span) string
}

// sub renders f with a fresh state (rustc's `Self::to_string`), keeping
// the edition and `$crate` conversion of s.
func (s *state) sub(f func(t *state)) string {
	return toStringOpts(NodePrintOptions{EditionOf: s.editionOf, DollarCrateName: s.dollarCrateName}, func(t *state) {
		t.forcedBody = s.forcedBody
		f(t)
	})
}

func toStringOpts(o NodePrintOptions, f func(s *state)) string {
	s := newState(o.EditionOf)
	s.dollarCrateName = o.DollarCrateName
	f(s)
	return s.p.eof()
}

// ItemToStringOpts is [ItemToString] with options.
func ItemToStringOpts(i *Item, o NodePrintOptions) string {
	return toStringOpts(o, func(s *state) { s.printItem(i) })
}

// AssocItemToStringOpts is [AssocItemToString] with options.
func AssocItemToStringOpts(i *AssocItem, o NodePrintOptions) string {
	return toStringOpts(o, func(s *state) { s.printAssocItem(i) })
}

// ForeignItemToStringOpts is [ForeignItemToString] with options.
func ForeignItemToStringOpts(i *ForeignItem, o NodePrintOptions) string {
	return toStringOpts(o, func(s *state) { s.printForeignItem(i) })
}

// StmtToStringOpts is [StmtToString] with options.
func StmtToStringOpts(st *Stmt, o NodePrintOptions) string {
	return toStringOpts(o, func(s *state) { s.printStmt(st) })
}

// ExprToStringOpts is [ExprToString] with options.
func ExprToStringOpts(e *Expr, o NodePrintOptions) string {
	return toStringOpts(o, func(s *state) { s.printExpr(e, fixupContext{}) })
}

// CrateToStringForMacrosOpts is [CrateToStringForMacros] with options.
func CrateToStringForMacrosOpts(krate *Crate, o NodePrintOptions) string {
	return toStringOpts(o, func(s *state) {
		s.printInnerAttributes(krate.Attrs)
		for _, it := range krate.Items {
			s.printItem(it)
		}
	})
}
