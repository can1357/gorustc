package syntax

import (
	"fmt"

	"cmd/compile/internal/rust/base"
)

// This file is the public face of the parser (a port of rustc_parse::parser):
// the parse session, errors, cursor inspection for macro code that parses
// custom syntax, fragment entry points, macro-output entry points and the
// nonterminal interface used by the macro_rules matcher.
//
// All entry points return the first syntax error as a *ParseError; the
// parser performs no recovery. After an error the parser's position is
// unspecified.

// ParseSess holds what the parser needs that is not crate specific.
type ParseSess struct {
	// SourceMap decides the edition of tokens with the root hygiene
	// context (their file's edition).
	SourceMap *base.SourceMap
	// AttrIds numbers parsed attributes. NewParseSess allocates one; it may
	// be shared between sessions.
	AttrIds *AttrIdGenerator
	// DefaultEdition is the edition of root-context tokens with a dummy
	// span (synthesized tokens), which lie in no source file.
	DefaultEdition base.Edition
}

// NewParseSess returns a session over sm with a fresh attribute id
// generator and edition 2015 for dummy-span tokens.
func NewParseSess(sm *base.SourceMap) *ParseSess {
	return &ParseSess{SourceMap: sm, AttrIds: &AttrIdGenerator{}}
}

// ParseError is a syntax error: a message and the span it applies to.
type ParseError struct {
	Span base.Span
	Msg  string
}

func (e *ParseError) Error() string { return e.Msg }

// NtResult is the result of [Parser.ParseNonterminal] (rustc's
// ParseNtResult plus what the transcriber derives from it).
type NtResult struct {
	Kind NonterminalKind
	// TT is the token tree matched by `tt`.
	TT TokenTree
	// Ident and IdentKind are set for `ident` and `lifetime` (lifetime
	// names include the `'`).
	Ident     base.Ident
	IdentKind IdentKind
	// Tokens are the token trees the fragment was parsed from (outer
	// attributes included), for every kind except tt, ident and lifetime.
	Tokens TokenStream
	// MetaVar is the kind the transcriber tags the invisible delimiters
	// around Tokens with (rustc's transcribe_pnr).
	MetaVar MetaVarKind
	// Node is the parsed AST: *Item, *Block, *Stmt, *Pat, *Expr (expr and
	// literal), *Ty, *AttrItem (meta), *Path, *Visibility or *Guard; nil
	// for tt, ident and lifetime.
	Node any
}

// PathStyle selects how generic arguments are written in a path.
type PathStyle uint8

const (
	// PathStyleExpr requires turbofish `::<` for generic args (expressions).
	PathStyleExpr PathStyle = iota
	// PathStylePat is like PathStyleExpr in patterns.
	PathStylePat
	// PathStyleType allows `<` directly (types, trait refs).
	PathStyleType
	// PathStyleMod allows no generic args (use, visibility, attributes).
	PathStyleMod
)

// NewParser returns a parser positioned at the first token of ts.
func NewParser(sess *ParseSess, ts TokenStream) *Parser {
	p := &Parser{sess: sess, cursor: NewTokenCursor(ts), token: DummyToken(), prevToken: DummyToken()}
	p.Bump()
	return p
}

// Clone returns an independent copy of the parser at the same position.
func (p *Parser) Clone() *Parser {
	q := *p
	q.cursor = p.cursor.Clone()
	q.ar = nil
	return &q
}

// Sess returns the parser's session.
func (p *Parser) Sess() *ParseSess { return p.sess }

// Token returns the current token. Invisible delimiters of metavariable
// expansions are visible as TokOpenInvisible/TokCloseInvisible.
func (p *Parser) Token() Token { return p.token }

// TokenSpacing returns the spacing of the current token.
func (p *Parser) TokenSpacing() Spacing { return p.spacing }

// PrevToken returns the previously consumed token.
func (p *Parser) PrevToken() Token { return p.prevToken }

// PrevSpan returns the span of the previously consumed token.
func (p *Parser) PrevSpan() base.Span { return p.prevToken.Span }

// LookAhead returns the token n positions ahead (0 is the current token);
// past the end it returns EOF.
func (p *Parser) LookAhead(n int) Token { return p.lookAhead(n) }

// TreeLookAhead returns the token tree n (>= 1) trees ahead in the current
// stream, or nil.
func (p *Parser) TreeLookAhead(n int) *TokenTree { return p.cursor.LookAhead(n) }

// Edition returns the edition t is interpreted under.
func (p *Parser) Edition(t Token) base.Edition { return p.edition(t.UninterpolatedSpan()) }

// SpanEdition returns the edition of a span.
func (p *Parser) SpanEdition(sp base.Span) base.Edition { return p.edition(sp) }

// Bump consumes the current token.
func (p *Parser) Bump() { p.bump() }

// AtEOF reports whether all input was consumed.
func (p *Parser) AtEOF() bool { return p.token.Kind == TokEOF }

// Check reports whether the current token has kind k.
func (p *Parser) Check(k TokenKind) bool { return p.token.Kind == k }

// Eat consumes the current token if it has kind k.
func (p *Parser) Eat(k TokenKind) bool { return p.eat(k) }

// CheckKeyword reports whether the current token is the keyword kw.
func (p *Parser) CheckKeyword(kw string) bool { return p.token.IsKeyword(kw) }

// EatKeyword consumes the current token if it is the keyword kw.
func (p *Parser) EatKeyword(kw string) bool { return p.eatKeyword(kw) }

// Expect consumes a token of kind k or fails.
func (p *Parser) Expect(k TokenKind) (err error) {
	defer p.catch(&err)
	p.expect(k)
	return nil
}

// ExpectKeyword consumes the keyword kw or fails.
func (p *Parser) ExpectKeyword(kw string) (err error) {
	defer p.catch(&err)
	p.expectKeyword(kw)
	return nil
}

// Errorf returns a ParseError at sp.
func (p *Parser) Errorf(sp base.Span, format string, args ...any) error {
	return &ParseError{Span: sp, Msg: fmt.Sprintf(format, args...)}
}

// Unexpected returns the error for an unexpected current token.
func (p *Parser) Unexpected() error { return p.unexpectedErr() }

// ParseTokenTree consumes one token tree (a token or a delimited group).
func (p *Parser) ParseTokenTree() TokenTree { return p.parseTokenTree() }

// ParseTokens consumes token trees up to the end of the current group or
// input.
func (p *Parser) ParseTokens() TokenStream { return p.parseTokens() }

// ParseIdent parses a non-reserved identifier.
func (p *Parser) ParseIdent() (id base.Ident, err error) {
	defer p.catch(&err)
	return p.parseIdent(), nil
}

// ParseExpr parses an expression (rustc's parse_expr).
func (p *Parser) ParseExpr() (e *Expr, err error) {
	defer p.catch(&err)
	return p.parseExpr(), nil
}

// ParseExprNoStruct parses an expression in which struct literals are not
// allowed (as in `if` conditions).
func (p *Parser) ParseExprNoStruct() (e *Expr, err error) {
	defer p.catch(&err)
	return p.parseExprRes(resNoStructLiteral), nil
}

// ParseAnonConstExpr parses an expression wrapped as an anonymous constant.
func (p *Parser) ParseAnonConstExpr() (c *AnonConst, err error) {
	defer p.catch(&err)
	return &AnonConst{Value: p.parseExpr()}, nil
}

// ParseTy parses a type (rustc's parse_ty).
func (p *Parser) ParseTy() (t *Ty, err error) {
	defer p.catch(&err)
	return p.parseTy(), nil
}

// ParsePatNoTopAlt parses a pattern without top-level or-patterns
// (`pat_param`, closure parameters).
func (p *Parser) ParsePatNoTopAlt() (pat *Pat, err error) {
	defer p.catch(&err)
	return p.parsePatNoTopAlt(), nil
}

// ParsePatAllowTopAlt parses a pattern allowing top-level or-patterns and
// a leading `|` (rustc's parse_pat_no_top_guard).
func (p *Parser) ParsePatAllowTopAlt() (pat *Pat, err error) {
	defer p.catch(&err)
	return p.parsePatNoTopGuard(), nil
}

// ParsePatAllowTopGuard parses a pattern allowing top-level or-patterns
// and a top-level guard pattern (rustc's parse_pat_allow_top_guard).
func (p *Parser) ParsePatAllowTopGuard() (pat *Pat, err error) {
	defer p.catch(&err)
	return p.parsePatAllowTopGuard(), nil
}

// ParseStmt parses one statement without its trailing semicolon handling
// (rustc's parse_stmt_without_recovery); nil when no statement starts here.
func (p *Parser) ParseStmt() (s *Stmt, err error) {
	defer p.catch(&err)
	return p.parseStmtWithoutRecovery(false, false), nil
}

// ParseFullStmt parses one statement including its trailing semicolon, as
// in a block (rustc's parse_full_stmt); nil at a closing delimiter or EOF.
func (p *Parser) ParseFullStmt() (s *Stmt, err error) {
	defer p.catch(&err)
	return p.parseFullStmt(), nil
}

// ParseBlock parses `{ ... }` (inner attributes are not allowed).
func (p *Parser) ParseBlock() (b *Block, err error) {
	defer p.catch(&err)
	return p.parseBlock(), nil
}

// ParseItem parses one item with its outer attributes; it returns nil
// without consuming anything when no item starts here.
func (p *Parser) ParseItem() (it *Item, err error) {
	defer p.catch(&err)
	return p.parseItem(), nil
}

// ParsePath parses a path in the given style.
func (p *Parser) ParsePath(style PathStyle) (path Path, err error) {
	defer p.catch(&err)
	return p.parsePath(style), nil
}

// ParseQPath parses a path that may be qualified (`<T as Tr>::x`).
func (p *Parser) ParseQPath(style PathStyle) (q *QSelf, path Path, err error) {
	defer p.catch(&err)
	if p.token.IsQPathStart() {
		q, path = p.parseQPath(style)
		return q, path, nil
	}
	return nil, p.parsePath(style), nil
}

// ParseLiteralMaybeMinus parses a literal, optionally negated, as an
// expression (rustc's parse_literal_maybe_minus).
func (p *Parser) ParseLiteralMaybeMinus() (e *Expr, err error) {
	defer p.catch(&err)
	return p.parseLiteralMaybeMinus(), nil
}

// ParseStrLit parses a string literal; ok is false (nothing consumed) when
// the current token is not one.
func (p *Parser) ParseStrLit() (s StrLit, ok bool) { return p.parseStrLit() }

// ParseVisibility parses an optional visibility.
func (p *Parser) ParseVisibility() (v Visibility, err error) {
	defer p.catch(&err)
	return p.parseVisibility(), nil
}

// ParseOuterAttributes parses outer attributes and doc comments.
func (p *Parser) ParseOuterAttributes() (attrs []*Attribute, err error) {
	defer p.catch(&err)
	return p.parseOuterAttributes(), nil
}

// ParseInnerAttributes parses inner attributes and doc comments.
func (p *Parser) ParseInnerAttributes() (attrs []*Attribute, err error) {
	defer p.catch(&err)
	return p.parseInnerAttributes(), nil
}

// ParseAttrItem parses the inside of `#[...]`: `unsafe(path args)` or
// `path args`.
func (p *Parser) ParseAttrItem() (ai AttrItem, err error) {
	defer p.catch(&err)
	return p.parseAttrItem(), nil
}

// ParseMetaItem parses a meta item `path`, `path(list)` or `path = lit`;
// unsafe(...) is accepted when allowUnsafe is set.
func (p *Parser) ParseMetaItem(allowUnsafe bool) (m *MetaItem, err error) {
	defer p.catch(&err)
	return p.parseMetaItem(allowUnsafe), nil
}

// ParseMetaItemInner parses a meta item or a literal.
func (p *Parser) ParseMetaItemInner() (m MetaItemInner, err error) {
	defer p.catch(&err)
	return p.parseMetaItemInner(), nil
}

// ParseCfgMetaItemInner parses a cfg predicate: a meta item or literal
// that, unlike [Parser.ParseMetaItemInner], may also be (or contain) the
// expansion of a `$e:expr` metavariable whose tokens form a meta item, as
// rustc accepts in `cfg`, `cfg_attr`, `cfg!` and `cfg_select!`
// (AllowExprMetavar::Yes).
func (p *Parser) ParseCfgMetaItemInner() (m MetaItemInner, err error) {
	defer p.catch(&err)
	old := p.metaExprMV
	p.metaExprMV = true
	defer func() { p.metaExprMV = old }()
	return p.parseMetaItemInner(), nil
}

// ParseGenericArgs parses angle-bracketed generic arguments `<...>`.
func (p *Parser) ParseGenericArgs() (a *AngleBracketedArgs, err error) {
	defer p.catch(&err)
	lo := p.token.Span
	p.expectLt()
	args := p.parseAngleArgs()
	p.expectGt()
	return &AngleBracketedArgs{Span: lo.To(p.prevToken.Span), Args: args}, nil
}

// ParseFile lexes and parses a whole source file as a crate root or module
// body (inner attributes, then items).
func ParseFile(sess *ParseSess, f *base.SourceFile) (*Crate, error) {
	ts, err := LexFile(f)
	if err != nil {
		le := err.(*LexError)
		return nil, &ParseError{Span: le.Span, Msg: le.Msg}
	}
	return NewParser(sess, ts).ParseCrate()
}

// ParseCrate parses inner attributes and items until EOF.
func (p *Parser) ParseCrate() (c *Crate, err error) {
	defer p.catch(&err)
	return p.parseCrateMod(), nil
}

// ParseModBody parses inner attributes and items until EOF, as the
// content of an out-of-line module file.
func (p *Parser) ParseModBody() (attrs []*Attribute, items []*Item, spans ModSpans, err error) {
	defer p.catch(&err)
	attrs, items, spans = p.parseModBody(TokEOF)
	return
}

// ParseItemsToEOF parses macro output in item position.
func (p *Parser) ParseItemsToEOF() (items []*Item, err error) {
	defer p.catch(&err)
	for {
		it := p.parseItem()
		if it == nil {
			break
		}
		items = append(items, it)
	}
	p.ensureEOF()
	return items, nil
}

// ParseImplItemsToEOF parses macro output in impl item position.
func (p *Parser) ParseImplItemsToEOF() (items []*AssocItem, err error) {
	defer p.catch(&err)
	for !p.AtEOF() {
		if it := p.parseImplItem(); it != nil {
			items = append(items, it)
		}
	}
	return items, nil
}

// ParseTraitItemsToEOF parses macro output in trait item position.
func (p *Parser) ParseTraitItemsToEOF() (items []*AssocItem, err error) {
	defer p.catch(&err)
	for !p.AtEOF() {
		if it := p.parseTraitItem(); it != nil {
			items = append(items, it)
		}
	}
	return items, nil
}

// ParseForeignItemsToEOF parses macro output in foreign item position.
func (p *Parser) ParseForeignItemsToEOF() (items []*ForeignItem, err error) {
	defer p.catch(&err)
	for !p.AtEOF() {
		if it := p.parseForeignItem(); it != nil {
			items = append(items, it)
		}
	}
	return items, nil
}

// ParseStmtsToEOF parses macro output in statement position: full
// statements until EOF; a trailing expression without semicolon stays a
// StmtExpr (rustc's parse_ast_fragment for AstFragmentKind::Stmts).
func (p *Parser) ParseStmtsToEOF() (stmts []*Stmt, err error) {
	defer p.catch(&err)
	for !p.AtEOF() {
		s := p.parseFullStmt()
		if s == nil {
			p.fail(p.token.Span, "expected statement, found %s", p.tokenDescr())
		}
		stmts = append(stmts, s)
	}
	return stmts, nil
}

// ParseExprToEOF parses macro output in expression position.
func (p *Parser) ParseExprToEOF() (e *Expr, err error) {
	defer p.catch(&err)
	e = p.parseExpr()
	p.eat(TokSemi)
	p.ensureEOF()
	return e, nil
}

// ParsePatToEOF parses macro output in pattern position.
func (p *Parser) ParsePatToEOF() (pat *Pat, err error) {
	defer p.catch(&err)
	pat = p.parsePatAllowTopGuard()
	p.ensureEOF()
	return pat, nil
}

// ParseTyToEOF parses macro output in type position.
func (p *Parser) ParseTyToEOF() (t *Ty, err error) {
	defer p.catch(&err)
	t = p.parseTy()
	p.ensureEOF()
	return t, nil
}

// NonterminalMayBe reports whether a fragment of kind may begin with the
// current token (rustc's nonterminal_may_begin_with). false is a
// guarantee; true is conservative.
func (p *Parser) NonterminalMayBe(kind NonterminalKind) bool {
	return p.nonterminalMayBeginWith(kind)
}

// ParseNonterminal parses one macro fragment (rustc's parse_nonterminal).
func (p *Parser) ParseNonterminal(kind NonterminalKind) (r NtResult, err error) {
	defer p.catch(&err)
	return p.parseNonterminal(kind), nil
}
