package syntax

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/codec"
)

// This file is the byte codec of the syntax data that survives into crate
// metadata: token streams (macro bodies, attribute arguments), attributes
// (of every form) and macro definitions. It is written on top of package
// codec; the leaves that depend on where the bytes live (spans, strings)
// go through hooks supplied by the caller, so the same codec serves
// same-process tests (RawSpanHooks) and metadata files (file-relative
// spans, imported hygiene, string tables).
//
// The encoding is exact: decoding reproduces every token (including
// interpolated identifiers with both spans and invisible delimiters with
// their metavariable origin), every spacing and every span. What is not
// encoded: NodeIds (decoded as DummyNodeId; they are per-crate) and
// AttrIds (re-issued from the decoding session's generator).

// SpanEncoder writes the context-dependent leaves of syntax data.
type SpanEncoder interface {
	// EncodeSpan writes a span (positions and hygiene context).
	EncodeSpan(w *codec.Writer, sp base.Span)
	// EncodeSymbol writes a string: identifier names, literal text, doc
	// comment text, attribute path segments.
	EncodeSymbol(w *codec.Writer, s string)
}

// SpanDecoder reads what a SpanEncoder wrote.
type SpanDecoder interface {
	DecodeSpan(r *codec.Reader) base.Span
	DecodeSymbol(r *codec.Reader) string
	// AttrIds is the decoding session's attribute id generator; decoded
	// attributes get fresh ids from it.
	AttrIds() *AttrIdGenerator
}

// SpanHooks is a span/symbol codec usable in both directions.
type SpanHooks interface {
	SpanEncoder
	SpanDecoder
}

// RawSpanHooks are identity hooks: spans are written as their global
// positions and context, strings inline. They are only meaningful within
// one process (tests, in-memory roundtrips).
type RawSpanHooks struct {
	// Ids issues the AttrIds of decoded attributes.
	Ids *AttrIdGenerator
}

func (RawSpanHooks) EncodeSpan(w *codec.Writer, sp base.Span) {
	w.Uvarint(uint64(sp.Lo))
	w.Uvarint(uint64(sp.Hi) - uint64(sp.Lo))
	w.Uvarint(uint64(sp.Ctxt))
}

func (RawSpanHooks) DecodeSpan(r *codec.Reader) base.Span {
	lo := r.Uvarint()
	hi := lo + r.Uvarint()
	return base.Span{Lo: base.Pos(lo), Hi: base.Pos(hi), Ctxt: base.SyntaxCtxt(r.Uvarint())}
}

func (RawSpanHooks) EncodeSymbol(w *codec.Writer, s string) { w.String(s) }
func (RawSpanHooks) DecodeSymbol(r *codec.Reader) string    { return r.String() }

func (h RawSpanHooks) AttrIds() *AttrIdGenerator {
	if h.Ids == nil {
		base.Bugf("RawSpanHooks: decoding attributes needs an AttrIdGenerator")
	}
	return h.Ids
}

// Tree tags: the low 6 bits are the token kind, or tagGroup for a
// delimited group; the high 2 bits are the spacing.
const (
	tagGroup    = 63
	tagKindMask = 63
)

// The token kinds must fit the tag.
var _ = [tagGroup - TokEOF - 1]struct{}{}

// Bits of the token flags byte (payload kinds only).
const (
	tokFlagNt = 1 << iota // interpolated identifier: a second span follows
)

// EncodeTokens writes a token stream. The encoding starts with the total
// number of trees and groups at all depths, so that decoding allocates
// once.
func EncodeTokens(w *codec.Writer, ts TokenStream, h SpanEncoder) {
	trees, groups := countTrees(ts)
	w.Uvarint(uint64(trees))
	w.Uvarint(uint64(groups))
	encodeStream(w, ts, h)
}

func countTrees(ts TokenStream) (trees, groups int) {
	trees = len(ts.trees)
	for i := range ts.trees {
		if g := ts.trees[i].Group; g != nil {
			t, n := countTrees(g.Stream)
			trees += t
			groups += n + 1
		}
	}
	return trees, groups
}

func encodeStream(w *codec.Writer, ts TokenStream, h SpanEncoder) {
	w.Uvarint(uint64(len(ts.trees)))
	for i := range ts.trees {
		encodeTree(w, &ts.trees[i], h)
	}
}

func encodeTree(w *codec.Writer, tt *TokenTree, h SpanEncoder) {
	if g := tt.Group; g != nil {
		w.Byte(tagGroup)
		encodeDelimiter(w, g.Delim)
		w.Byte(byte(g.Spacing.Open) | byte(g.Spacing.Close)<<2)
		h.EncodeSpan(w, g.DSpan.Open)
		h.EncodeSpan(w, g.DSpan.Close)
		encodeStream(w, g.Stream, h)
		return
	}
	encodeToken(w, tt.Token, tt.Spacing, h)
}

func encodeToken(w *codec.Writer, t Token, sp Spacing, h SpanEncoder) {
	w.Byte(byte(t.Kind) | byte(sp)<<6)
	h.EncodeSpan(w, t.Span)
	switch t.Kind {
	case TokIdent, TokLifetime, TokLiteral, TokDocComment, TokOpenInvisible, TokCloseInvisible:
		var flags byte
		nt := t.IsInterpolated()
		if nt {
			flags |= tokFlagNt
		}
		w.Byte(flags)
		w.Byte(t.a)
		w.Byte(t.b)
		w.Byte(t.c)
		if t.Kind != TokOpenInvisible && t.Kind != TokCloseInvisible {
			h.EncodeSymbol(w, t.str())
		}
		if nt {
			h.EncodeSpan(w, t.UninterpolatedSpan())
		}
	default:
		if t.a != 0 || t.b != 0 || t.c != 0 || t.sym != 0 {
			base.Bugf("EncodeTokens: payload on token kind %d", t.Kind)
		}
	}
}

// encodeDelimiter writes a delimiter with its invisible origin, using the
// payload packing of invisible delimiter tokens.
func encodeDelimiter(w *codec.Writer, d Delimiter) {
	w.Byte(byte(d.Kind))
	if d.Kind == DelimInvisible {
		t := NewInvisibleToken(true, d.Origin, base.Span{})
		w.Byte(t.a)
		w.Byte(t.b)
		w.Byte(t.c)
	}
}

func decodeDelimiter(r *codec.Reader) Delimiter {
	k := DelimKind(r.Byte())
	switch k {
	case DelimParen, DelimBrace, DelimBracket:
		return Delimiter{Kind: k}
	case DelimInvisible:
		t := Token{Kind: TokOpenInvisible, a: r.Byte(), b: r.Byte(), c: r.Byte()}
		return Delimiter{Kind: DelimInvisible, Origin: t.Origin()}
	}
	corrupt(r, "delimiter kind")
	return Delimiter{}
}

// maxPrealloc bounds the lengths read from the input that are allocated
// up front, so corrupt input cannot request huge allocations. Larger token
// arenas are allocated in chunks; longer lists of other kinds are rejected
// as corrupt.
const maxPrealloc = 1 << 16

// corrupt reports malformed (but in-bounds) input the way codec.Reader
// reports truncated input.
func corrupt(r *codec.Reader, what string) {
	panic(&codec.Error{Off: r.Pos(), Msg: "invalid " + what})
}

// DecodeTokens reads a token stream written by EncodeTokens. All trees
// and groups of the stream share two allocations.
func DecodeTokens(r *codec.Reader, h SpanDecoder) TokenStream {
	nt, ng := r.Int(), r.Int()
	d := tokenDecoder{r: r, h: h}
	// Corrupt counts must fail on truncated input, not on a huge
	// allocation: beyond maxPrealloc the arenas are allocated in chunks.
	d.arena = make([]TokenTree, 0, min(nt, maxPrealloc))
	d.grps = make([]Delimited, 0, min(ng, maxPrealloc))
	d.trees, d.groups = nt, ng
	ts := d.stream()
	if d.trees != 0 || d.groups != 0 {
		corrupt(r, "token stream size")
	}
	return ts
}

type tokenDecoder struct {
	r     *codec.Reader
	h     SpanDecoder
	arena []TokenTree
	grps  []Delimited
	// trees and groups count down the declared totals.
	trees, groups int
}

func (d *tokenDecoder) stream() TokenStream {
	n := d.r.Int()
	if n > d.trees {
		corrupt(d.r, "token stream length")
	}
	d.trees -= n
	if n == 0 {
		return TokenStream{}
	}
	if n > maxPrealloc {
		// Possibly corrupt: grow as the trees are read.
		var trees []TokenTree
		for range n {
			trees = append(trees, TokenTree{})
			d.tree(&trees[len(trees)-1])
		}
		return TokenStream{trees: trees}
	}
	if cap(d.arena)-len(d.arena) < n {
		d.arena = make([]TokenTree, 0, max(n, min(d.trees+n, maxPrealloc)))
	}
	k := len(d.arena)
	d.arena = d.arena[:k+n]
	trees := d.arena[k : k+n : k+n]
	for i := range trees {
		d.tree(&trees[i])
	}
	return TokenStream{trees: trees}
}

func (d *tokenDecoder) tree(tt *TokenTree) {
	r := d.r
	tag := r.Byte()
	if tag == tagGroup {
		if d.groups == 0 {
			corrupt(r, "token group count")
		}
		d.groups--
		if len(d.grps) == cap(d.grps) {
			d.grps = make([]Delimited, 0, min(d.groups+1, maxPrealloc))
		}
		d.grps = d.grps[:len(d.grps)+1]
		g := &d.grps[len(d.grps)-1]
		g.Delim = decodeDelimiter(r)
		sp := r.Byte()
		g.Spacing = DelimSpacing{Open: Spacing(sp & 3), Close: Spacing(sp >> 2 & 3)}
		if g.Spacing.Open > SpacingJointHidden || g.Spacing.Close > SpacingJointHidden {
			corrupt(r, "group spacing")
		}
		g.DSpan.Open = d.h.DecodeSpan(r)
		g.DSpan.Close = d.h.DecodeSpan(r)
		g.Stream = d.stream()
		tt.Group = g
		return
	}
	kind := TokenKind(tag & tagKindMask)
	spacing := Spacing(tag >> 6)
	if kind > TokEOF || spacing > SpacingJointHidden {
		corrupt(r, "token tag")
	}
	tt.Spacing = spacing
	tt.Token = decodeToken(r, kind, d.h)
}

func decodeToken(r *codec.Reader, kind TokenKind, h SpanDecoder) Token {
	t := Token{Kind: kind, Span: h.DecodeSpan(r)}
	switch kind {
	case TokIdent, TokLifetime, TokLiteral, TokDocComment, TokOpenInvisible, TokCloseInvisible:
		flags := r.Byte()
		t.a, t.b, t.c = r.Byte(), r.Byte(), r.Byte()
		var text string
		if kind != TokOpenInvisible && kind != TokCloseInvisible {
			text = h.DecodeSymbol(r)
		}
		if kind == TokLiteral && int(t.c) > len(text) {
			corrupt(r, "literal suffix length")
		}
		t.sym = Intern(text)
		// The flag and the payload's interpolation mark must agree.
		if flags&^tokFlagNt != 0 || (flags&tokFlagNt != 0) != t.IsInterpolated() {
			corrupt(r, "interpolated token")
		}
		if flags&tokFlagNt != 0 {
			t.sym = Symbol(newNt(t.sym, h.DecodeSpan(r)))
		}
	}
	return t
}

// EncodeAttrs writes a list of attributes.
func EncodeAttrs(w *codec.Writer, attrs []*Attribute, h SpanEncoder) {
	w.Uvarint(uint64(len(attrs)))
	for _, a := range attrs {
		encodeAttr(w, a, h)
	}
}

// DecodeAttrs reads a list written by EncodeAttrs; an empty list decodes
// as nil. Attributes get fresh AttrIds from h.AttrIds().
func DecodeAttrs(r *codec.Reader, h SpanDecoder) []*Attribute {
	n := r.Int()
	if n == 0 {
		return nil
	}
	if n > maxPrealloc {
		corrupt(r, "attribute count")
	}
	out := make([]*Attribute, n)
	as := make([]Attribute, n)
	for i := range out {
		decodeAttr(r, &as[i], h)
		out[i] = &as[i]
	}
	return out
}

func encodeAttr(w *codec.Writer, a *Attribute, h SpanEncoder) {
	w.Byte(byte(a.Kind) | byte(a.Style)<<4)
	h.EncodeSpan(w, a.Span)
	switch a.Kind {
	case AttrNormal:
		encodeAttrItem(w, &a.Normal.Item, h)
		encodeAttrTokens(w, a.Normal, h)
	case AttrDocComment:
		w.Byte(byte(a.DocKind))
		h.EncodeSymbol(w, a.Doc)
	case AttrSynthetic:
		w.Byte(byte(a.Synthetic.Kind))
		encodeCfgEntry(w, &a.Synthetic.Entry, h)
	case AttrGenerated:
		w.Byte(byte(a.Generated.Kind))
		if a.Generated.Kind == GenRustcTestMarker {
			h.EncodeSymbol(w, a.Generated.TestPath)
		}
	default:
		base.Bugf("EncodeAttrs: attribute kind %d", a.Kind)
	}
}

func decodeAttr(r *codec.Reader, a *Attribute, h SpanDecoder) {
	tag := r.Byte()
	a.Kind, a.Style = AttrKind(tag&15), AttrStyle(tag>>4)
	if a.Style > AttrInner {
		corrupt(r, "attribute style")
	}
	a.Span = h.DecodeSpan(r)
	a.ID = h.AttrIds().MkAttrId()
	switch a.Kind {
	case AttrNormal:
		a.Normal = &NormalAttr{}
		decodeAttrItem(r, &a.Normal.Item, h)
		decodeAttrTokens(r, a.Normal, h)
	case AttrDocComment:
		a.DocKind = CommentKind(r.Byte())
		if a.DocKind > CommentBlock {
			corrupt(r, "doc comment kind")
		}
		a.Doc = h.DecodeSymbol(r)
	case AttrSynthetic:
		a.Synthetic = &SyntheticAttr{Kind: SyntheticAttrKind(r.Byte())}
		if a.Synthetic.Kind > SyntheticCfgAttrTrace {
			corrupt(r, "synthetic attribute kind")
		}
		decodeCfgEntry(r, &a.Synthetic.Entry, h)
	case AttrGenerated:
		a.Generated.Kind = GeneratedAttrKind(r.Byte())
		if a.Generated.Kind > GenRustcTestMarker {
			corrupt(r, "generated attribute kind")
		}
		if a.Generated.Kind == GenRustcTestMarker {
			a.Generated.TestPath = h.DecodeSymbol(r)
		}
	default:
		corrupt(r, "attribute kind")
	}
}

func encodeSafety(w *codec.Writer, s Safety, h SpanEncoder) {
	w.Byte(byte(s.Kind))
	if s.Kind != SafetyDefault {
		h.EncodeSpan(w, s.Span)
	}
}

func decodeSafety(r *codec.Reader, h SpanDecoder) Safety {
	s := Safety{Kind: SafetyKind(r.Byte())}
	if s.Kind > SafetySafe {
		corrupt(r, "safety")
	}
	if s.Kind != SafetyDefault {
		s.Span = h.DecodeSpan(r)
	}
	return s
}

func encodeAttrItem(w *codec.Writer, ai *AttrItem, h SpanEncoder) {
	encodeSafety(w, ai.Unsafety, h)
	encodePath(w, &ai.Path, h)
	h.EncodeSpan(w, ai.Span)
	w.Byte(byte(ai.Args.Kind))
	switch ai.Args.Kind {
	case AttrArgsEmpty:
	case AttrArgsDelimited:
		// The argument tokens are encoded with the attribute's tokens
		// (encodeAttrTokens), which usually contain them.
		h.EncodeSpan(w, ai.Args.Delim.DSpan.Open)
		h.EncodeSpan(w, ai.Args.Delim.DSpan.Close)
		encodeDelimiter(w, ai.Args.Delim.Delim)
	case AttrArgsEq:
		h.EncodeSpan(w, ai.Args.EqSpan)
		e := ai.Args.Expr
		lit, ok := e.Kind.(*ExprLit)
		if !ok || len(e.Attrs) != 0 {
			// After expansion the value of a key-value attribute is a
			// literal in valid code (rustc lowers anything else to an
			// error literal).
			base.Unsupportedf(e.Span, "encoding a key-value attribute whose value is not a literal (%T)", e.Kind)
		}
		h.EncodeSpan(w, e.Span)
		encodeLit(w, lit.Lit, h)
	default:
		base.Bugf("EncodeAttrs: attribute args kind %d", ai.Args.Kind)
	}
}

func decodeAttrItem(r *codec.Reader, ai *AttrItem, h SpanDecoder) {
	ai.Unsafety = decodeSafety(r, h)
	decodePath(r, &ai.Path, h)
	ai.Span = h.DecodeSpan(r)
	ai.Args.Kind = AttrArgsKind(r.Byte())
	switch ai.Args.Kind {
	case AttrArgsEmpty:
	case AttrArgsDelimited:
		ai.Args.Delim.DSpan.Open = h.DecodeSpan(r)
		ai.Args.Delim.DSpan.Close = h.DecodeSpan(r)
		ai.Args.Delim.Delim = decodeDelimiter(r)
	case AttrArgsEq:
		ai.Args.EqSpan = h.DecodeSpan(r)
		sp := h.DecodeSpan(r)
		ai.Args.Expr = &Expr{Kind: &ExprLit{Lit: decodeLit(r, h)}, Span: sp}
	default:
		corrupt(r, "attribute args kind")
	}
}

func encodeLit(w *codec.Writer, l Lit, h SpanEncoder) {
	w.Byte(byte(l.Kind))
	w.Byte(l.N)
	h.EncodeSymbol(w, l.Symbol)
	h.EncodeSymbol(w, l.Suffix)
}

func decodeLit(r *codec.Reader, h SpanDecoder) Lit {
	l := Lit{Kind: LitKind(r.Byte()), N: r.Byte()}
	if l.Kind > LitCStrRaw {
		corrupt(r, "literal kind")
	}
	l.Symbol = h.DecodeSymbol(r)
	l.Suffix = h.DecodeSymbol(r)
	return l
}

// Attribute tokens: the argument tokens of a delimited attribute are
// normally the stream of a group inside the attribute's own tokens (the
// parser slices both from the same trees). The encoding stores the
// attribute's tokens once and, for the arguments, the path of group
// indices that leads to them (argsInTokens); otherwise both are stored.
const maxArgsPath = 4

func encodeAttrTokens(w *codec.Writer, n *NormalAttr, h SpanEncoder) {
	EncodeTokens(w, n.Tokens, h)
	if n.Item.Args.Kind != AttrArgsDelimited {
		return
	}
	var path [maxArgsPath]int
	if depth, ok := findArgsGroup(n.Tokens, &n.Item.Args.Delim, path[:0]); ok {
		w.Uvarint(uint64(len(depth)))
		for _, i := range depth {
			w.Uvarint(uint64(i))
		}
		return
	}
	w.Uvarint(0)
	EncodeTokens(w, n.Item.Args.Delim.Tokens, h)
}

func decodeAttrTokens(r *codec.Reader, n *NormalAttr, h SpanDecoder) {
	n.Tokens = DecodeTokens(r, h)
	if n.Item.Args.Kind != AttrArgsDelimited {
		return
	}
	depth := r.Int()
	if depth == 0 {
		n.Item.Args.Delim.Tokens = DecodeTokens(r, h)
		return
	}
	if depth > maxArgsPath {
		corrupt(r, "attribute argument path")
	}
	s := n.Tokens
	var g *Delimited
	for range depth {
		i := r.Int()
		if i >= s.Len() || s.trees[i].Group == nil {
			corrupt(r, "attribute argument path")
		}
		g = s.trees[i].Group
		s = g.Stream
	}
	n.Item.Args.Delim.Tokens = g.Stream
}

// findArgsGroup returns the group index path in ts to a group whose
// stream is exactly args' tokens (same trees) with the same delimiter and
// spans.
func findArgsGroup(ts TokenStream, args *DelimArgs, path []int) ([]int, bool) {
	if len(path) == maxArgsPath {
		return nil, false
	}
	for i := range ts.trees {
		g := ts.trees[i].Group
		if g == nil {
			continue
		}
		p := append(path, i)
		if g.Delim == args.Delim && g.DSpan == args.DSpan && sameTrees(g.Stream, args.Tokens) {
			return p, true
		}
		if found, ok := findArgsGroup(g.Stream, args, p); ok {
			return found, true
		}
	}
	return nil, false
}

// sameTrees reports whether two streams are the same slice of trees.
func sameTrees(a, b TokenStream) bool {
	if len(a.trees) != len(b.trees) {
		return false
	}
	return len(a.trees) == 0 || &a.trees[0] == &b.trees[0]
}

func encodePath(w *codec.Writer, p *Path, h SpanEncoder) {
	h.EncodeSpan(w, p.Span)
	w.Uvarint(uint64(len(p.Segments)))
	for i := range p.Segments {
		s := &p.Segments[i]
		if s.Args != nil {
			base.Unsupportedf(s.Span(), "encoding a path with generic arguments in an attribute or macro definition")
		}
		h.EncodeSymbol(w, s.Ident.Name)
		h.EncodeSpan(w, s.Ident.Span)
	}
}

func decodePath(r *codec.Reader, p *Path, h SpanDecoder) {
	p.Span = h.DecodeSpan(r)
	n := r.Int()
	if n > maxPrealloc {
		corrupt(r, "path length")
	}
	p.Segments = make([]PathSegment, n)
	for i := range p.Segments {
		p.Segments[i].Ident.Name = h.DecodeSymbol(r)
		p.Segments[i].Ident.Span = h.DecodeSpan(r)
	}
}

func encodeCfgEntry(w *codec.Writer, c *CfgEntry, h SpanEncoder) {
	w.Byte(byte(c.Kind))
	h.EncodeSpan(w, c.Span)
	switch c.Kind {
	case CfgAll, CfgAny, CfgNot:
		w.Uvarint(uint64(len(c.Items)))
		for _, it := range c.Items {
			encodeCfgEntry(w, it, h)
		}
	case CfgBool:
		w.Bool(c.Bool)
	case CfgNameValue:
		h.EncodeSymbol(w, c.Name)
		w.Bool(c.HasValue)
		if c.HasValue {
			h.EncodeSymbol(w, c.Value)
		}
	case CfgVersion:
		w.Bool(c.Version != nil)
		if c.Version != nil {
			w.Uvarint(uint64(c.Version.Major))
			w.Uvarint(uint64(c.Version.Minor))
			w.Uvarint(uint64(c.Version.Patch))
		}
	default:
		base.Bugf("EncodeAttrs: cfg entry kind %d", c.Kind)
	}
}

func decodeCfgEntry(r *codec.Reader, c *CfgEntry, h SpanDecoder) {
	c.Kind = CfgEntryKind(r.Byte())
	c.Span = h.DecodeSpan(r)
	switch c.Kind {
	case CfgAll, CfgAny, CfgNot:
		n := r.Int()
		if n > maxPrealloc {
			corrupt(r, "cfg list length")
		}
		if n > 0 {
			c.Items = make([]*CfgEntry, n)
			for i := range c.Items {
				c.Items[i] = &CfgEntry{}
				decodeCfgEntry(r, c.Items[i], h)
			}
		}
	case CfgBool:
		c.Bool = r.Bool()
	case CfgNameValue:
		c.Name = h.DecodeSymbol(r)
		c.HasValue = r.Bool()
		if c.HasValue {
			c.Value = h.DecodeSymbol(r)
		}
	case CfgVersion:
		if r.Bool() {
			c.Version = &RustcVersion{Major: uint16(r.Uvarint()), Minor: uint16(r.Uvarint()), Patch: uint16(r.Uvarint())}
		}
	default:
		corrupt(r, "cfg entry kind")
	}
}

// EncodeMacroDef writes a `macro_rules!` or `macro` definition.
func EncodeMacroDef(w *codec.Writer, m *MacroDef, h SpanEncoder) {
	var flags byte
	if m.MacroRules {
		flags |= 1
	}
	if m.EiiDeclaration != nil {
		flags |= 2
		if m.EiiDeclaration.ImplUnsafe {
			flags |= 4
		}
	}
	w.Byte(flags)
	if m.EiiDeclaration != nil {
		encodePath(w, &m.EiiDeclaration.ForeignItem, h)
	}
	encodeDelimArgs(w, m.Body, h)
}

// DecodeMacroDef reads a definition written by EncodeMacroDef.
func DecodeMacroDef(r *codec.Reader, h SpanDecoder) *MacroDef {
	flags := r.Byte()
	if flags > 7 {
		corrupt(r, "macro definition flags")
	}
	m := &MacroDef{MacroRules: flags&1 != 0}
	if flags&2 != 0 {
		m.EiiDeclaration = &EiiDecl{ImplUnsafe: flags&4 != 0}
		decodePath(r, &m.EiiDeclaration.ForeignItem, h)
	}
	m.Body = decodeDelimArgs(r, h)
	return m
}

func encodeDelimArgs(w *codec.Writer, d *DelimArgs, h SpanEncoder) {
	encodeDelimiter(w, d.Delim)
	h.EncodeSpan(w, d.DSpan.Open)
	h.EncodeSpan(w, d.DSpan.Close)
	EncodeTokens(w, d.Tokens, h)
}

func decodeDelimArgs(r *codec.Reader, h SpanDecoder) *DelimArgs {
	d := &DelimArgs{Delim: decodeDelimiter(r)}
	d.DSpan.Open = h.DecodeSpan(r)
	d.DSpan.Close = h.DecodeSpan(r)
	d.Tokens = DecodeTokens(r, h)
	return d
}

// EncodeLazyBody writes an unparsed body: its token trees (the group of a
// fn body) and its prescan.
func EncodeLazyBody(w *codec.Writer, b *LazyBody, h SpanEncoder) {
	w.Bool(b.Group != nil)
	if b.Group != nil && (b.Tokens.Len() != 1 || b.Tokens.trees[0].Group != b.Group) {
		base.Bugf("EncodeLazyBody: fn body tokens are not its group")
	}
	EncodeTokens(w, b.Tokens, h)
	h.EncodeSpan(w, b.Span)
	p := &b.Prescan
	w.Byte(byte(p.Class))
	w.Uvarint(uint64(p.Reasons))
	w.Bool(p.Includes)
	w.Bool(p.MetaBang)
	w.Uvarint(uint64(len(p.Bang)))
	for _, n := range p.Bang {
		h.EncodeSymbol(w, n)
	}
}

// DecodeLazyBody reads a body written by EncodeLazyBody.
func DecodeLazyBody(r *codec.Reader, h SpanDecoder) *LazyBody {
	b := &LazyBody{}
	isFn := r.Bool()
	b.Tokens = DecodeTokens(r, h)
	if isFn {
		if b.Tokens.Len() != 1 || b.Tokens.trees[0].Group == nil {
			corrupt(r, "fn body group")
		}
		b.Group = b.Tokens.trees[0].Group
	}
	b.Span = h.DecodeSpan(r)
	p := &b.Prescan
	p.Class = BodyClass(r.Byte())
	if p.Class > BodyEager {
		corrupt(r, "body class")
	}
	p.Reasons = PrescanReason(r.Uvarint())
	p.Includes = r.Bool()
	p.MetaBang = r.Bool()
	n := r.Int()
	if n > maxPrealloc {
		corrupt(r, "macro name count")
	}
	if n > 0 {
		p.Bang = make([]string, n)
		for i := range p.Bang {
			p.Bang[i] = h.DecodeSymbol(r)
		}
	}
	return b
}
