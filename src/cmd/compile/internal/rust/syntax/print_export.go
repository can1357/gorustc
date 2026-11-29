package syntax

import "cmd/compile/internal/rust/base"

// PPBox marks an open pretty-printer box; pass it back to [Printer.End].
type PPBox = ppBox

// Printer exposes the pretty-printing engine (rustc's pp::Printer) and the
// token/comment layer of `PrintState` so that other printers (the HIR
// printer) produce output identical to rustc's.
type Printer struct {
	s *state
}

// NewPrinter returns a printer. comments may be nil; sm is accepted for
// symmetry with rustc and is otherwise carried by comments.
func NewPrinter(ed EditionFunc, sm *base.SourceMap, comments *Comments, dollarCrateName func(base.Span) string) *Printer {
	s := newState(ed)
	s.comments = comments
	s.dollarCrateName = dollarCrateName
	return &Printer{s: s}
}

func (p *Printer) Ibox(indent int) PPBox { return p.s.p.ibox(indent) }
func (p *Printer) Cbox(indent int) PPBox { return p.s.p.cbox(indent) }
func (p *Printer) Rbox(indent int, consistent bool) PPBox {
	if consistent {
		return p.s.p.rbox(indent, ppConsistent)
	}
	return p.s.p.rbox(indent, ppInconsistent)
}
func (p *Printer) VisualAlign() PPBox                  { return p.s.p.visualAlign() }
func (p *Printer) End(b PPBox)                         { p.s.p.end(b) }
func (p *Printer) Eof() string                         { return p.s.p.eof() }
func (p *Printer) Word(w string)                       { p.s.p.word(w) }
func (p *Printer) WordSpace(w string)                  { p.s.p.wordSpace(w) }
func (p *Printer) WordNbsp(w string)                   { p.s.p.wordNbsp(w) }
func (p *Printer) Nbsp()                               { p.s.p.nbsp() }
func (p *Printer) Space()                              { p.s.p.spaceBreak() }
func (p *Printer) Zerobreak()                          { p.s.p.zerobreak() }
func (p *Printer) Hardbreak()                          { p.s.p.hardbreak() }
func (p *Printer) BreakOffset(n, off int)              { p.s.p.breakOffset(n, off) }
func (p *Printer) BreakOffsetIfNotBOL(n, off int)      { p.s.p.breakOffsetIfNotBOL(n, off) }
func (p *Printer) HardbreakIfNotBOL()                  { p.s.p.hardbreakIfNotBOL() }
func (p *Printer) SpaceIfNotBOL()                      { p.s.p.spaceIfNotBOL() }
func (p *Printer) IsBeginningOfLine() bool             { return p.s.p.isBeginningOfLine() }
func (p *Printer) Popen()                              { p.s.p.popen() }
func (p *Printer) Pclose()                             { p.s.p.pclose() }
func (p *Printer) TrailingComma()                      { p.s.p.trailingComma() }
func (p *Printer) TrailingCommaOrSpace()               { p.s.p.trailingCommaOrSpace() }
func (p *Printer) Offset(off int)                      { p.s.p.offset(off) }
func (p *Printer) MaybePrintComment(pos base.Pos) bool { return p.s.maybePrintComment(pos) }
func (p *Printer) MaybePrintTrailingComment(sp base.Span, nextPos base.Pos, hasNext bool) {
	p.s.maybePrintTrailingComment(sp, nextPos, hasNext)
}
func (p *Printer) PrintRemainingComments()                     { p.s.printRemainingComments() }
func (p *Printer) PrintIdent(id base.Ident)                    { p.s.printIdent(id) }
func (p *Printer) IdentString(id base.Ident) string            { return p.s.identString(id) }
func (p *Printer) PrintString(str string, style StrStyle)      { p.s.printString(str, style) }
func (p *Printer) PrintTokenLiteral(l Lit, sp base.Span)       { p.s.printTokenLiteral(l, sp) }
func (p *Printer) Bclose(sp base.Span, noSpace bool, cb PPBox) { p.s.bclose(sp, noSpace, cb) }
func (p *Printer) BcloseMaybeOpen(sp base.Span, noSpace bool)  { p.s.bcloseMaybeOpen(sp, noSpace) }
func (p *Printer) PrintMacCommon(header func(), hasBang bool, ident *base.Ident, delim Delimiter,
	openSpacing *Spacing, tts TokenStream, convertDollarCrate bool, sp base.Span) {
	p.s.printMacCommon(header, hasBang, ident, delim, openSpacing, tts, convertDollarCrate, sp)
}
func (p *Printer) PrintTTs(ts TokenStream) { p.s.printTTs(ts) }
func (p *Printer) PrintMacDef(def *MacroDef, ident base.Ident, sp base.Span, printVis func()) {
	p.s.printMacDef(def, ident, sp, printVis)
}
func (p *Printer) PrintPath(path *Path, colonsBeforeParams bool, depth int) {
	p.s.printPath(path, colonsBeforeParams, depth)
}
func (p *Printer) PrintAttributeInline(a *Attribute, inline bool) bool {
	return p.s.printAttributeInline(a, inline)
}

// MetaItemLitToString renders a meta item literal.
func MetaItemLitToString(l *MetaItemLit, ed EditionFunc) string {
	return toString(ed, func(s *state) { s.printMetaItemLit(l) })
}
