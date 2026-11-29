// Package syntax holds the Rust surface syntax: tokens, token trees and
// streams, the lexer, the AST, AST visitors and token printing. It is a port
// of rustc_lexer, rustc_parse::lexer, rustc_ast and the token-printing part of
// rustc_ast_pretty.
package syntax

import (
	"cmd/compile/internal/rust/base"
)

// TokenKind is the tag of a [Token]. It mirrors rustc_ast::token::TokenKind,
// including the glued multi-character punctuation that rustc's token-tree
// lexer produces.
//
// rustc's NtIdent/NtLifetime kinds (identifiers substituted for a macro
// metavariable) are [TokIdent]/[TokLifetime] tokens marked interpolated
// (see [NewNtIdentToken]). As in rustc they carry two spans: Token.Span is
// the span of the `$x` metavariable in the macro's right-hand side (what
// rustc's `token.span`/`prev_token.span` see), and the identifier keeps
// its own span, returned by [Token.Ident], [Token.Lifetime] and
// [Token.UninterpolatedSpan] (rustc's `Token::uninterpolate`).
type TokenKind uint8

const (
	TokEq             TokenKind = iota // `=`
	TokLt                              // `<`
	TokLe                              // `<=`
	TokEqEq                            // `==`
	TokNe                              // `!=`
	TokGe                              // `>=`
	TokGt                              // `>`
	TokAndAnd                          // `&&`
	TokOrOr                            // `||`
	TokBang                            // `!`
	TokTilde                           // `~`
	TokPlus                            // `+`
	TokMinus                           // `-`
	TokStar                            // `*`
	TokSlash                           // `/`
	TokPercent                         // `%`
	TokCaret                           // `^`
	TokAnd                             // `&`
	TokOr                              // `|`
	TokShl                             // `<<`
	TokShr                             // `>>`
	TokPlusEq                          // `+=`
	TokMinusEq                         // `-=`
	TokStarEq                          // `*=`
	TokSlashEq                         // `/=`
	TokPercentEq                       // `%=`
	TokCaretEq                         // `^=`
	TokAndEq                           // `&=`
	TokOrEq                            // `|=`
	TokShlEq                           // `<<=`
	TokShrEq                           // `>>=`
	TokAt                              // `@`
	TokDot                             // `.`
	TokDotDot                          // `..`
	TokDotDotDot                       // `...`
	TokDotDotEq                        // `..=`
	TokComma                           // `,`
	TokSemi                            // `;`
	TokColon                           // `:`
	TokPathSep                         // `::`
	TokRArrow                          // `->`
	TokLArrow                          // `<-`
	TokFatArrow                        // `=>`
	TokPound                           // `#`
	TokDollar                          // `$`
	TokQuestion                        // `?`
	TokSingleQuote                     // `'` (only produced by proc macros)
	TokOpenParen                       // `(`
	TokCloseParen                      // `)`
	TokOpenBrace                       // `{`
	TokCloseBrace                      // `}`
	TokOpenBracket                     // `[`
	TokCloseBracket                    // `]`
	TokOpenInvisible                   // invisible open delimiter (macro produced)
	TokCloseInvisible                  // invisible close delimiter (macro produced)
	TokLiteral                         // literal; see [Token.Lit]
	TokIdent                           // identifier or keyword; see [Token.Ident]
	TokLifetime                        // lifetime, name includes the leading `'`
	TokDocComment                      // doc comment; see [Token.DocComment]
	TokEOF                             // end of input
)

// IdentKind says how an identifier token was written.
type IdentKind uint8

const (
	IdentNormal        IdentKind = iota // `foo`
	IdentRaw                            // `r#foo`
	IdentForcedKeyword                  // `k#foo`
)

// CommentKind distinguishes line from block doc comments.
type CommentKind uint8

const (
	CommentLine  CommentKind = iota // `///`, `//!`
	CommentBlock                    // `/** */`, `/*! */`
)

// AttrStyle distinguishes outer (`#[..]`, `///`) from inner (`#![..]`, `//!`)
// attributes and doc comments.
type AttrStyle uint8

const (
	AttrOuter AttrStyle = iota
	AttrInner
)

// LitKind is the token-level kind of a literal. As in rustc, the suffix is
// not considered: `1f32` is [LitInteger]. Raw string kinds carry their `#`
// count in [Lit.N].
type LitKind uint8

const (
	LitBool       LitKind = iota // AST only, never in a lexed token
	LitByte                      // b'a'
	LitChar                      // 'a'
	LitInteger                   // 1, 1u8, 1f32
	LitFloat                     // 1., 1.0, 1e3f32
	LitStr                       // "a"
	LitStrRaw                    // r#"a"#
	LitByteStr                   // b"a"
	LitByteStrRaw                // br#"a"#
	LitCStr                      // c"a"
	LitCStrRaw                   // cr#"a"#
)

// MayHaveSuffix reports whether a literal of kind k is allowed a suffix by
// the semantic literal conversion.
func (k LitKind) MayHaveSuffix() bool { return k == LitInteger || k == LitFloat }

// Descr names the literal kind as rustc's diagnostics do.
func (k LitKind) Descr() string {
	switch k {
	case LitBool:
		return "boolean"
	case LitByte:
		return "byte"
	case LitChar:
		return "char"
	case LitInteger:
		return "integer"
	case LitFloat:
		return "float"
	case LitStr, LitStrRaw:
		return "string"
	case LitByteStr, LitByteStrRaw:
		return "byte string"
	case LitCStr, LitCStrRaw:
		return "C string"
	}
	return "literal?"
}

// Lit is a literal token: kind, the text between the quotes (or the digits)
// and an optional suffix ("" when absent).
type Lit struct {
	Kind   LitKind
	N      uint8 // number of `#` for raw strings
	Symbol string
	Suffix string
}

// IsSemanticFloat reports whether l is a float literal, including integer
// literals with a float suffix such as `1f32`.
func (l Lit) IsSemanticFloat() bool {
	switch l.Kind {
	case LitFloat:
		return true
	case LitInteger:
		return l.Suffix == "f32" || l.Suffix == "f64"
	}
	return false
}

// String renders the literal as source text.
func (l Lit) String() string { return literalToString(l) }

// LitFromToken returns the literal a token denotes, including the
// identifiers `true` and `false` as [LitBool].
func LitFromToken(t Token) (Lit, bool) {
	switch t.Kind {
	case TokIdent:
		if IdentKind(t.a) != IdentRaw && IsBoolLitName(t.str()) {
			return Lit{Kind: LitBool, Symbol: t.str()}, true
		}
	case TokLiteral:
		return t.Lit(), true
	case TokOpenInvisible:
		o := t.Origin()
		if !o.ProcMacro && (o.MetaVar.Tag == MetaVarLiteral || o.MetaVar.Tag == MetaVarExpr) {
			base.Bugf("LitFromToken on metavariable delimiter")
		}
	}
	return Lit{}, false
}

// NtPatKind says which pattern grammar a `pat` fragment uses.
type NtPatKind uint8

const (
	// NtPatWithOr matches or-patterns (`pat` in edition 2021+).
	NtPatWithOr NtPatKind = iota
	// NtPatParamInferred does not match top-level or-patterns; written as
	// `pat` in edition 2015/2018.
	NtPatParamInferred
	// NtPatParam does not match top-level or-patterns; written `pat_param`.
	NtPatParam
)

// NtExprKind says which expression grammar an `expr` fragment uses.
type NtExprKind uint8

const (
	// NtExpr uses the edition 2024 rules (`expr` in 2024+).
	NtExpr NtExprKind = iota
	// NtExpr2021Inferred uses pre-2024 rules; written `expr` before 2024.
	NtExpr2021Inferred
	// NtExpr2021 uses pre-2024 rules; written `expr_2021`.
	NtExpr2021
)

// MetaVarTag is the tag of a [MetaVarKind] / [NonterminalKind].
type MetaVarTag uint8

const (
	MetaVarItem MetaVarTag = iota
	MetaVarBlock
	MetaVarStmt
	MetaVarPat
	MetaVarExpr
	MetaVarTy
	MetaVarIdent
	MetaVarLifetime
	MetaVarLiteral
	MetaVarMeta
	MetaVarPath
	MetaVarVis
	MetaVarGuard
	MetaVarTT
)

var metaVarTagNames = [...]string{
	MetaVarItem: "item", MetaVarBlock: "block", MetaVarStmt: "stmt", MetaVarPat: "pat",
	MetaVarExpr: "expr", MetaVarTy: "ty", MetaVarIdent: "ident", MetaVarLifetime: "lifetime",
	MetaVarLiteral: "literal", MetaVarMeta: "meta", MetaVarPath: "path", MetaVarVis: "vis",
	MetaVarGuard: "guard", MetaVarTT: "tt",
}

// MetaVarKind describes the fragment a metavariable expanded from; it is
// carried by invisible delimiters around the substituted tokens
// (rustc_ast::token::MetaVarKind).
type MetaVarKind struct {
	Tag MetaVarTag
	// Pat is meaningful for MetaVarPat.
	Pat NtPatKind
	// Expr, CanBeginLiteralMaybeMinus and CanBeginStringLiteral are
	// meaningful for MetaVarExpr.
	Expr                      NtExprKind
	CanBeginLiteralMaybeMinus bool
	CanBeginStringLiteral     bool
	// IsPath is meaningful for MetaVarTy.
	IsPath bool
	// HasMetaForm is meaningful for MetaVarMeta: whether the tokens
	// reparse as a meta item.
	HasMetaForm bool
}

// String returns the fragment specifier name, as rustc's Display does.
func (m MetaVarKind) String() string {
	switch m.Tag {
	case MetaVarPat:
		if m.Pat == NtPatParam {
			return "pat_param"
		}
		return "pat"
	case MetaVarExpr:
		if m.Expr == NtExpr2021 {
			return "expr_2021"
		}
		return "expr"
	}
	return metaVarTagNames[m.Tag]
}

// InvisibleOrigin says where an invisible delimiter came from.
type InvisibleOrigin struct {
	// ProcMacro is true for `proc_macro::Delimiter::None` groups returned by
	// a proc macro; otherwise the delimiter wraps a metavariable expansion
	// described by MetaVar.
	ProcMacro bool
	MetaVar   MetaVarKind
}

// Skip reports whether the parser skips delimiters of this origin.
func (o InvisibleOrigin) Skip() bool { return o.ProcMacro }

// DelimKind is the tag of a [Delimiter].
type DelimKind uint8

const (
	DelimParen     DelimKind = iota // ( )
	DelimBrace                      // { }
	DelimBracket                    // [ ]
	DelimInvisible                  // invisible, see Delimiter.Origin
)

// Delimiter describes how a token tree group is delimited.
type Delimiter struct {
	Kind   DelimKind
	Origin InvisibleOrigin // for DelimInvisible
}

// Common delimiters.
var (
	Paren   = Delimiter{Kind: DelimParen}
	Brace   = Delimiter{Kind: DelimBrace}
	Bracket = Delimiter{Kind: DelimBracket}
)

// Skip reports whether the parser skips these delimiters (only proc-macro
// invisible groups).
func (d Delimiter) Skip() bool { return d.Kind == DelimInvisible && d.Origin.Skip() }

// EqIgnoringInvisibleOrigin compares delimiters without looking at the
// origin of invisible delimiters.
func (d Delimiter) EqIgnoringInvisibleOrigin(o Delimiter) bool { return d.Kind == o.Kind }

// OpenToken returns the opening delimiter token kind and payload.
func (d Delimiter) OpenToken(span base.Span) Token {
	switch d.Kind {
	case DelimParen:
		return Token{Kind: TokOpenParen, Span: span}
	case DelimBrace:
		return Token{Kind: TokOpenBrace, Span: span}
	case DelimBracket:
		return Token{Kind: TokOpenBracket, Span: span}
	}
	return NewInvisibleToken(true, d.Origin, span)
}

// CloseToken returns the closing delimiter token.
func (d Delimiter) CloseToken(span base.Span) Token {
	switch d.Kind {
	case DelimParen:
		return Token{Kind: TokCloseParen, Span: span}
	case DelimBrace:
		return Token{Kind: TokCloseBrace, Span: span}
	case DelimBracket:
		return Token{Kind: TokCloseBracket, Span: span}
	}
	return NewInvisibleToken(false, d.Origin, span)
}

// Token is one lexical token with its span. Payloads (identifier names,
// literal parts, doc comment text, invisible delimiter origins) are packed
// into a compact representation; use the constructors and accessors.
//
// Two tokens compare equal with == when kind, payload and span are equal
// (interpolated identifiers compare their identifier span by identity);
// use [Token.SameKind] to ignore spans.
type Token struct {
	Kind TokenKind
	// a, b, c: kind-specific payload bytes.
	//   Ident/Lifetime: a = IdentKind, b = tokInterpolated for NtIdent/
	//                   NtLifetime.
	//   Literal:        a = LitKind, b = raw `#` count, c = suffix length.
	//   DocComment:     a = CommentKind, b = AttrStyle.
	//   Open/CloseInvisible: a = 0 for proc-macro origin, 1+MetaVarTag
	//                   otherwise; b = NtPatKind/NtExprKind; c = flag bits.
	a, b, c uint8
	// sym is the identifier/lifetime name, the doc comment text, or the
	// literal symbol immediately followed by its suffix. For interpolated
	// identifiers and lifetimes it is the index of their ntEntry (name and
	// the identifier's own span).
	sym  Symbol
	Span base.Span
}

const (
	mvFlagLitMinus = 1 << iota
	mvFlagStrLit
	mvFlagIsPath
	mvFlagMetaForm
)

// NewToken returns a token of a kind without payload (punctuation, the
// four visible delimiters, EOF).
func NewToken(kind TokenKind, span base.Span) Token {
	switch kind {
	case TokLiteral, TokIdent, TokLifetime, TokDocComment, TokOpenInvisible, TokCloseInvisible:
		base.Bugf("NewToken(%d) needs a payload constructor", kind)
	}
	return Token{Kind: kind, Span: span}
}

// NewIdentToken returns an identifier token.
func NewIdentToken(name string, kind IdentKind, span base.Span) Token {
	return Token{Kind: TokIdent, a: uint8(kind), Span: span, sym: Intern(name)}
}

// NewLifetimeToken returns a lifetime token; name includes the leading `'`.
func NewLifetimeToken(name string, kind IdentKind, span base.Span) Token {
	return Token{Kind: TokLifetime, a: uint8(kind), Span: span, sym: Intern(name)}
}

// tokInterpolated in Token.b marks an identifier or lifetime token
// substituted for a `$x:ident` / `$x:lifetime` metavariable.
const tokInterpolated = 1

// NewNtIdentToken returns an identifier token substituted for an `ident`
// metavariable (rustc's NtIdent). The identifier keeps id.Span; the
// token's own span (Token.Span) starts out equal to it, and the macro
// transcriber sets it to the span of the `$x` metavariable with
// [Token.WithSpan], which leaves the identifier's span unchanged.
//
// Through [Token.Ident] and the classification helpers it behaves as a
// plain identifier with the identifier's span; raw token equality
// ([Token.SameKind]) distinguishes it, and the token printer does not
// apply its identifier spacing rules to it, as rustc's pretty-printer
// does not.
func NewNtIdentToken(id base.Ident, kind IdentKind) Token {
	return Token{Kind: TokIdent, a: uint8(kind), b: tokInterpolated, Span: id.Span, sym: Symbol(newNt(Intern(id.Name), id.Span))}
}

// NewNtLifetimeToken returns a lifetime token substituted for a
// `lifetime` metavariable (rustc's NtLifetime); see [NewNtIdentToken].
func NewNtLifetimeToken(id base.Ident, kind IdentKind) Token {
	return Token{Kind: TokLifetime, a: uint8(kind), b: tokInterpolated, Span: id.Span, sym: Symbol(newNt(Intern(id.Name), id.Span))}
}

// IsInterpolated reports whether t is an identifier or lifetime token
// substituted for a metavariable ([NewNtIdentToken]).
func (t Token) IsInterpolated() bool {
	return t.b == tokInterpolated && (t.Kind == TokIdent || t.Kind == TokLifetime)
}

// nameSym returns the symbol of a token's text (the name of an
// interpolated identifier).
func (t Token) nameSym() Symbol {
	if t.IsInterpolated() {
		return ntGet(t.sym).name
	}
	return t.sym
}

// str returns the token's text: identifier/lifetime name, literal symbol
// and suffix, or doc comment text.
func (t Token) str() string { return t.nameSym().String() }

// Sym returns the symbol of an identifier or lifetime name, a literal's
// symbol and suffix, or a doc comment's text, and 0 for other tokens.
func (t Token) Sym() Symbol {
	switch t.Kind {
	case TokIdent, TokLifetime, TokLiteral, TokDocComment:
		return t.nameSym()
	}
	return 0
}

// UninterpolatedSpan returns the identifier's own span for an interpolated
// identifier or lifetime and t.Span otherwise (rustc's
// `token.uninterpolate().span`). Edition and hygiene decisions about an
// identifier use this span.
func (t Token) UninterpolatedSpan() base.Span {
	if t.IsInterpolated() {
		return ntGet(t.sym).span
	}
	return t.Span
}

// Uninterpolate turns an interpolated identifier or lifetime into the
// plain token it stands for, with the identifier's span (rustc's
// `Token::uninterpolate`); other tokens are returned unchanged.
func (t Token) Uninterpolate() Token {
	if !t.IsInterpolated() {
		return t
	}
	e := ntGet(t.sym)
	return Token{Kind: t.Kind, a: t.a, Span: e.span, sym: e.name}
}

// NewLitToken returns a literal token. The suffix must be at most 255
// bytes long (an identifier); longer suffixes are reported as unsupported.
func NewLitToken(lit Lit, span base.Span) Token {
	if len(lit.Suffix) > 255 {
		base.Unsupportedf(span, "literal suffix longer than 255 bytes")
	}
	sym := lit.Symbol
	if lit.Suffix != "" {
		sym = lit.Symbol + lit.Suffix
	}
	return Token{Kind: TokLiteral, a: uint8(lit.Kind), b: lit.N, c: uint8(len(lit.Suffix)), Span: span, sym: Intern(sym)}
}

// newLitTokenPacked builds a literal token whose symbol and suffix are
// already contiguous in text (interned as sym).
func newLitTokenPacked(kind LitKind, n uint8, sym Symbol, suffixLen int, span base.Span) Token {
	return Token{Kind: TokLiteral, a: uint8(kind), b: n, c: uint8(suffixLen), Span: span, sym: sym}
}

// NewDocCommentToken returns a doc comment token; text excludes the
// `///`/`//!`/`/**`/`/*!` opener and the `*/` closer.
func NewDocCommentToken(kind CommentKind, style AttrStyle, text string, span base.Span) Token {
	return Token{Kind: TokDocComment, a: uint8(kind), b: uint8(style), Span: span, sym: Intern(text)}
}

// NewInvisibleToken returns an invisible open (open=true) or close
// delimiter token of the given origin.
func NewInvisibleToken(open bool, origin InvisibleOrigin, span base.Span) Token {
	t := Token{Kind: TokCloseInvisible, Span: span}
	if open {
		t.Kind = TokOpenInvisible
	}
	if origin.ProcMacro {
		return t
	}
	m := origin.MetaVar
	t.a = 1 + uint8(m.Tag)
	switch m.Tag {
	case MetaVarPat:
		t.b = uint8(m.Pat)
	case MetaVarExpr:
		t.b = uint8(m.Expr)
	}
	if m.CanBeginLiteralMaybeMinus {
		t.c |= mvFlagLitMinus
	}
	if m.CanBeginStringLiteral {
		t.c |= mvFlagStrLit
	}
	if m.IsPath {
		t.c |= mvFlagIsPath
	}
	if m.HasMetaForm {
		t.c |= mvFlagMetaForm
	}
	return t
}

// DummyToken is a placeholder token, as rustc's `Token::dummy`.
func DummyToken() Token { return Token{Kind: TokQuestion} }

// Name returns the name of an identifier or lifetime token (lifetimes
// include the leading `'`), and "" for other tokens.
func (t Token) Name() string {
	if t.Kind == TokIdent || t.Kind == TokLifetime {
		return t.str()
	}
	return ""
}

// IdentKind returns how an identifier or lifetime token was written.
func (t Token) IdentKind() IdentKind { return IdentKind(t.a) }

// Ident returns the identifier of an identifier token, with the
// identifier's own span for interpolated identifiers.
func (t Token) Ident() (base.Ident, IdentKind, bool) {
	if t.Kind != TokIdent {
		return base.Ident{}, 0, false
	}
	return base.Ident{Name: t.str(), Span: t.UninterpolatedSpan()}, IdentKind(t.a), true
}

// Lifetime returns the lifetime identifier (with its `'`) of a lifetime
// token, with the identifier's own span for interpolated lifetimes.
func (t Token) Lifetime() (base.Ident, IdentKind, bool) {
	if t.Kind != TokLifetime {
		return base.Ident{}, 0, false
	}
	return base.Ident{Name: t.str(), Span: t.UninterpolatedSpan()}, IdentKind(t.a), true
}

// Lit returns the literal of a literal token. It panics for other kinds.
func (t Token) Lit() Lit {
	if t.Kind != TokLiteral {
		base.Bugf("Token.Lit on non-literal token kind %d", t.Kind)
	}
	text := t.sym.String()
	n := len(text) - int(t.c)
	return Lit{Kind: LitKind(t.a), N: t.b, Symbol: text[:n], Suffix: text[n:]}
}

// DocComment returns the parts of a doc comment token.
func (t Token) DocComment() (CommentKind, AttrStyle, string) {
	if t.Kind != TokDocComment {
		base.Bugf("Token.DocComment on token kind %d", t.Kind)
	}
	return CommentKind(t.a), AttrStyle(t.b), t.str()
}

// Origin returns the origin of an invisible delimiter token.
func (t Token) Origin() InvisibleOrigin {
	if t.a == 0 {
		return InvisibleOrigin{ProcMacro: true}
	}
	m := MetaVarKind{Tag: MetaVarTag(t.a - 1)}
	switch m.Tag {
	case MetaVarPat:
		m.Pat = NtPatKind(t.b)
	case MetaVarExpr:
		m.Expr = NtExprKind(t.b)
	}
	m.CanBeginLiteralMaybeMinus = t.c&mvFlagLitMinus != 0
	m.CanBeginStringLiteral = t.c&mvFlagStrLit != 0
	m.IsPath = t.c&mvFlagIsPath != 0
	m.HasMetaForm = t.c&mvFlagMetaForm != 0
	return InvisibleOrigin{MetaVar: m}
}

// SameKind reports whether t and o have the same kind and payload,
// ignoring spans (rustc's `token.kind == other.kind`).
//
// Interpolated identifiers compare as rustc's `Ident` does: by name and
// the hygiene context of the identifier's span.
func (t Token) SameKind(o Token) bool {
	if t.Kind != o.Kind || t.a != o.a || t.b != o.b || t.c != o.c {
		return false
	}
	if !t.IsInterpolated() {
		return t.sym == o.sym
	}
	x, y := ntGet(t.sym), ntGet(o.sym)
	return x.name == y.name && x.span.Ctxt == y.span.Ctxt
}

// WithSpan returns t with its span replaced. For an interpolated
// identifier this is the metavariable span; the identifier's own span
// ([Token.UninterpolatedSpan]) is kept.
func (t Token) WithSpan(sp base.Span) Token { t.Span = sp; return t }

// BreakTwoTokenOp splits a glued operator into two tokens, the first of
// which has n (1 or 2) characters, as rustc's `break_two_token_op`. It
// reports false if the kind cannot be split that way.
func (k TokenKind) BreakTwoTokenOp(n int) (TokenKind, TokenKind, bool) {
	if n != 1 && n != 2 {
		base.Bugf("BreakTwoTokenOp(%d)", n)
	}
	if n == 1 {
		switch k {
		case TokLe:
			return TokLt, TokEq, true
		case TokEqEq:
			return TokEq, TokEq, true
		case TokNe:
			return TokBang, TokEq, true
		case TokGe:
			return TokGt, TokEq, true
		case TokAndAnd:
			return TokAnd, TokAnd, true
		case TokOrOr:
			return TokOr, TokOr, true
		case TokShl:
			return TokLt, TokLt, true
		case TokShr:
			return TokGt, TokGt, true
		case TokPlusEq:
			return TokPlus, TokEq, true
		case TokMinusEq:
			return TokMinus, TokEq, true
		case TokStarEq:
			return TokStar, TokEq, true
		case TokSlashEq:
			return TokSlash, TokEq, true
		case TokPercentEq:
			return TokPercent, TokEq, true
		case TokCaretEq:
			return TokCaret, TokEq, true
		case TokAndEq:
			return TokAnd, TokEq, true
		case TokOrEq:
			return TokOr, TokEq, true
		case TokShlEq:
			return TokLt, TokLe, true
		case TokShrEq:
			return TokGt, TokGe, true
		case TokDotDot:
			return TokDot, TokDot, true
		case TokDotDotDot:
			return TokDot, TokDotDot, true
		case TokPathSep:
			return TokColon, TokColon, true
		case TokRArrow:
			return TokMinus, TokGt, true
		case TokLArrow:
			return TokLt, TokMinus, true
		case TokFatArrow:
			return TokEq, TokGt, true
		}
		return 0, 0, false
	}
	switch k {
	case TokShlEq:
		return TokShl, TokEq, true
	case TokShrEq:
		return TokShr, TokEq, true
	case TokDotDotDot:
		return TokDotDot, TokDot, true
	case TokDotDotEq:
		return TokDotDot, TokEq, true
	}
	return 0, 0, false
}

// BreakTwo splits t as [TokenKind.BreakTwoTokenOp] does and assigns spans:
// the first token covers the first n bytes of t's span and the second the
// rest (both keep t's hygiene context). Tokens whose span does not cover
// at least n+1 bytes (synthesized spans) give both halves t's span.
func (t Token) BreakTwo(n int) (Token, Token, bool) {
	k1, k2, ok := t.Kind.BreakTwoTokenOp(n)
	if !ok {
		return Token{}, Token{}, false
	}
	s1, s2 := t.Span, t.Span
	if t.Span.Hi >= t.Span.Lo+base.Pos(n)+1 {
		s1.Hi = t.Span.Lo + base.Pos(n)
		s2.Lo = s1.Hi
	}
	return Token{Kind: k1, Span: s1}, Token{Kind: k2, Span: s2}, true
}

// ShouldEndConstArg reports whether the kind ends a const generic argument.
func (k TokenKind) ShouldEndConstArg() bool {
	return k == TokGt || k == TokGe || k == TokShr || k == TokShrEq
}

// IsDelim reports whether the token is an open or close delimiter.
func (t Token) IsDelim() bool {
	return t.Kind >= TokOpenParen && t.Kind <= TokCloseInvisible
}

// OpenDelim returns the delimiter opened by t.
func (t Token) OpenDelim() (Delimiter, bool) {
	switch t.Kind {
	case TokOpenParen:
		return Paren, true
	case TokOpenBrace:
		return Brace, true
	case TokOpenBracket:
		return Bracket, true
	case TokOpenInvisible:
		return Delimiter{Kind: DelimInvisible, Origin: t.Origin()}, true
	}
	return Delimiter{}, false
}

// CloseDelim returns the delimiter closed by t.
func (t Token) CloseDelim() (Delimiter, bool) {
	switch t.Kind {
	case TokCloseParen:
		return Paren, true
	case TokCloseBrace:
		return Brace, true
	case TokCloseBracket:
		return Bracket, true
	case TokCloseInvisible:
		return Delimiter{Kind: DelimInvisible, Origin: t.Origin()}, true
	}
	return Delimiter{}, false
}

// IsCloseDelimOrEOF reports whether t closes a group or ends the input.
func (t Token) IsCloseDelimOrEOF() bool {
	switch t.Kind {
	case TokCloseParen, TokCloseBrace, TokCloseBracket, TokCloseInvisible, TokEOF:
		return true
	}
	return false
}

// IsRangeSeparator reports whether t is `..`, `...` or `..=`.
func (t Token) IsRangeSeparator() bool {
	return t.Kind == TokDotDot || t.Kind == TokDotDotDot || t.Kind == TokDotDotEq
}

// IsPunct reports whether the kind is punctuation (rustc's `is_punct`).
func (k TokenKind) IsPunct() bool { return k <= TokSingleQuote }

// IsPunct reports whether t is punctuation.
func (t Token) IsPunct() bool { return t.Kind.IsPunct() }

// IsLikePlus reports whether t is `+` or `+=`.
func (t Token) IsLikePlus() bool { return t.Kind == TokPlus || t.Kind == TokPlusEq }

func (t Token) isMetaVar(tags ...MetaVarTag) bool {
	if t.Kind != TokOpenInvisible || t.a == 0 {
		return false
	}
	tag := MetaVarTag(t.a - 1)
	for _, x := range tags {
		if x == tag {
			return true
		}
	}
	return false
}

// IdentCanBeginExpr reports whether an identifier can start an expression
// (rustc's `ident_can_begin_expr`).
func IdentCanBeginExpr(name string, kind IdentKind, ed base.Edition) bool {
	if !identOfKindIsReserved(name, kind, ed) || IsPathSegmentKeyword(name) {
		return true
	}
	switch name {
	case KwAsync, KwDo, KwBox, KwBreak, KwConst, KwContinue, KwFalse, KwFor, KwGen, KwIf,
		KwLet, KwLoop, KwMatch, KwMove, KwReturn, KwTrue, KwTry, KwUnsafe, KwWhile, KwYield,
		KwSafe, KwStatic:
		return true
	}
	return false
}

func identCanBeginType(name string, kind IdentKind, ed base.Edition) bool {
	if !identOfKindIsReserved(name, kind, ed) || IsPathSegmentKeyword(name) {
		return true
	}
	switch name {
	case KwUnderscore, KwFor, KwImpl, KwFn, KwUnsafe, KwExtern, KwTypeof, KwDyn:
		return true
	}
	return false
}

// CanBeginExpr reports whether t can start an expression. ed is the
// edition of t's span.
func (t Token) CanBeginExpr(ed base.Edition) bool {
	switch t.Kind {
	case TokIdent:
		return IdentCanBeginExpr(t.str(), IdentKind(t.a), ed)
	case TokOpenParen, TokOpenBrace, TokOpenBracket, TokLiteral, TokBang, TokMinus, TokStar,
		TokOr, TokOrOr, TokAnd, TokAndAnd, TokDotDot, TokDotDotDot, TokDotDotEq, TokLt, TokShl,
		TokPathSep, TokLifetime, TokPound:
		return true
	case TokOpenInvisible:
		return t.isMetaVar(MetaVarBlock, MetaVarExpr, MetaVarLiteral, MetaVarPath)
	}
	return false
}

// CanBeginPattern reports whether t can start a pattern of the given kind.
func (t Token) CanBeginPattern(patKind NtPatKind) bool {
	switch t.Kind {
	case TokIdent, TokOpenParen, TokOpenBracket, TokAnd, TokMinus, TokAndAnd, TokLiteral,
		TokDotDot, TokDotDotDot, TokPathSep, TokLt, TokShl:
		return true
	case TokOr:
		return patKind == NtPatWithOr
	case TokOpenInvisible:
		return t.isMetaVar(MetaVarExpr, MetaVarLiteral, MetaVarMeta, MetaVarPat, MetaVarPath, MetaVarTy)
	}
	return false
}

// CanBeginType reports whether t can start a type.
func (t Token) CanBeginType(ed base.Edition) bool {
	switch t.Kind {
	case TokIdent:
		return identCanBeginType(t.str(), IdentKind(t.a), ed)
	case TokOpenParen, TokOpenBracket, TokBang, TokStar, TokAnd, TokAndAnd, TokQuestion,
		TokLifetime, TokLt, TokShl, TokPathSep:
		return true
	case TokOpenInvisible:
		return t.isMetaVar(MetaVarTy, MetaVarPath)
	}
	return false
}

// CanBeginConstArg reports whether t can start a const generic argument.
func (t Token) CanBeginConstArg() bool {
	switch t.Kind {
	case TokOpenBrace, TokLiteral, TokMinus:
		return true
	case TokIdent:
		return IdentKind(t.a) != IdentRaw && IsBoolLitName(t.str())
	case TokOpenInvisible:
		return t.isMetaVar(MetaVarExpr, MetaVarBlock, MetaVarLiteral)
	}
	return false
}

// CanBeginItem reports whether t can start an item.
func (t Token) CanBeginItem() bool {
	if t.Kind != TokIdent {
		return false
	}
	switch t.str() {
	case KwFn, KwUse, KwStruct, KwEnum, KwPub, KwTrait, KwExtern, KwImpl, KwUnsafe, KwConst,
		KwSafe, KwStatic, KwUnion, KwMacro, KwMod, KwType:
		return true
	}
	return false
}

// IsLit reports whether t is a literal token.
func (t Token) IsLit() bool { return t.Kind == TokLiteral }

// CanBeginLiteralMaybeMinus reports whether t can start
// `parse_literal_maybe_minus`.
func (t Token) CanBeginLiteralMaybeMinus() bool {
	switch t.Kind {
	case TokLiteral, TokMinus:
		return true
	case TokIdent:
		return IdentKind(t.a) != IdentRaw && IsBoolLitName(t.str())
	case TokOpenInvisible:
		if t.a == 0 {
			return false
		}
		m := t.Origin().MetaVar
		switch m.Tag {
		case MetaVarLiteral:
			return true
		case MetaVarExpr:
			return m.CanBeginLiteralMaybeMinus
		}
	}
	return false
}

// CanBeginStringLiteral reports whether t can start a string literal.
func (t Token) CanBeginStringLiteral() bool {
	switch t.Kind {
	case TokLiteral:
		return true
	case TokOpenInvisible:
		if t.a == 0 {
			return false
		}
		m := t.Origin().MetaVar
		switch m.Tag {
		case MetaVarLiteral:
			return true
		case MetaVarExpr:
			return m.CanBeginStringLiteral
		}
	}
	return false
}

// IsIdent reports whether t is an identifier.
func (t Token) IsIdent() bool { return t.Kind == TokIdent }

// IsLifetime reports whether t is a lifetime.
func (t Token) IsLifetime() bool { return t.Kind == TokLifetime }

// IsIdentNamed reports whether t is an identifier (raw or not) named name.
func (t Token) IsIdentNamed(name string) bool { return t.Kind == TokIdent && t.str() == name }

// IsMetaVarSeq returns the metavariable kind of an invisible open
// delimiter from a declarative macro expansion.
func (t Token) IsMetaVarSeq() (MetaVarKind, bool) {
	if t.Kind != TokOpenInvisible || t.a == 0 {
		return MetaVarKind{}, false
	}
	return t.Origin().MetaVar, true
}

// IsMetaVarExpr reports whether t opens a pre-parsed expression-like
// metavariable (expr, literal, path, block).
func (t Token) IsMetaVarExpr() bool {
	return t.isMetaVar(MetaVarExpr, MetaVarLiteral, MetaVarPath, MetaVarBlock)
}

// IsMetaVarBlock reports whether t opens a `$b:block` expansion.
func (t Token) IsMetaVarBlock() bool { return t.isMetaVar(MetaVarBlock) }

// IsMutability reports whether t is the keyword `mut` or `const`.
func (t Token) IsMutability() bool { return t.IsKeyword(KwMut) || t.IsKeyword(KwConst) }

// IsQPathStart reports whether t is `<` or `<<`.
func (t Token) IsQPathStart() bool { return t.Kind == TokLt || t.Kind == TokShl }

// IsPathStart reports whether t can start a path.
func (t Token) IsPathStart(ed base.Edition) bool {
	return t.Kind == TokPathSep || t.IsQPathStart() || t.isMetaVar(MetaVarPath) ||
		t.IsPathSegmentKeyword() || t.IsNonReservedIdent(ed)
}

// IsKeyword reports whether t is the non-raw identifier kw.
func (t Token) IsKeyword(kw string) bool {
	return t.Kind == TokIdent && IdentKind(t.a) != IdentRaw && t.str() == kw
}

// IsForcedKeyword reports whether t is `k#kw`.
func (t Token) IsForcedKeyword(kw string) bool {
	return t.Kind == TokIdent && IdentKind(t.a) == IdentForcedKeyword && t.str() == kw
}

// IsKeywordCase reports whether t is kw, or when insensitive is set, a
// non-raw identifier equal to kw ignoring ASCII case.
func (t Token) IsKeywordCase(kw string, insensitive bool) bool {
	if t.IsKeyword(kw) {
		return true
	}
	return insensitive && t.Kind == TokIdent && IdentKind(t.a) != IdentRaw && asciiEqualFold(t.str(), kw)
}

func asciiEqualFold(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range len(a) {
		x, y := a[i], b[i]
		if 'A' <= x && x <= 'Z' {
			x += 'a' - 'A'
		}
		if 'A' <= y && y <= 'Z' {
			y += 'a' - 'A'
		}
		if x != y {
			return false
		}
	}
	return true
}

// NonRawIdent returns t's identifier if t is a non-raw identifier.
func (t Token) NonRawIdent() (base.Ident, bool) {
	if t.Kind == TokIdent && IdentKind(t.a) != IdentRaw {
		return base.Ident{Name: t.str(), Span: t.UninterpolatedSpan()}, true
	}
	return base.Ident{}, false
}

// IsPathSegmentKeyword reports whether t is a non-raw path segment keyword
// (`super`, `self`, `Self`, `crate`, `{{root}}`, `$crate`).
func (t Token) IsPathSegmentKeyword() bool {
	return t.Kind == TokIdent && IdentKind(t.a) != IdentRaw && IsPathSegmentKeyword(t.str())
}

// IsSpecialIdent reports whether t is a non-raw special identifier.
func (t Token) IsSpecialIdent() bool {
	return t.Kind == TokIdent && IdentKind(t.a) != IdentRaw && IsSpecialName(t.str())
}

// IsUsedKeyword reports whether t is a non-raw keyword used in the language.
func (t Token) IsUsedKeyword(ed base.Edition) bool {
	return t.Kind == TokIdent && IdentKind(t.a) != IdentRaw && IsUsedKeywordName(t.str(), ed)
}

// IsUnusedKeyword reports whether t is a non-raw reserved-for-future keyword.
func (t Token) IsUnusedKeyword(ed base.Edition) bool {
	return t.Kind == TokIdent && IdentKind(t.a) != IdentRaw && IsUnusedKeywordName(t.str(), ed)
}

// IsReservedIdent reports whether t is a special identifier or keyword.
func (t Token) IsReservedIdent(ed base.Edition) bool {
	return t.Kind == TokIdent && identOfKindIsReserved(t.str(), IdentKind(t.a), ed)
}

// IsNonReservedIdent reports whether t is an identifier usable as a name.
func (t Token) IsNonReservedIdent(ed base.Edition) bool {
	return t.Kind == TokIdent && !identOfKindIsReserved(t.str(), IdentKind(t.a), ed)
}

// NonReservedIdent returns t's identifier if it is usable as a name.
func (t Token) NonReservedIdent(ed base.Edition) (base.Ident, bool) {
	if t.IsNonReservedIdent(ed) {
		return base.Ident{Name: t.str(), Span: t.UninterpolatedSpan()}, true
	}
	return base.Ident{}, false
}

// IsBoolLit reports whether t is the non-raw identifier `true` or `false`.
func (t Token) IsBoolLit() bool {
	return t.Kind == TokIdent && IdentKind(t.a) != IdentRaw && IsBoolLitName(t.str())
}

// IsNumericLit reports whether t is an integer or float literal token.
func (t Token) IsNumericLit() bool {
	return t.Kind == TokLiteral && (LitKind(t.a) == LitInteger || LitKind(t.a) == LitFloat)
}

// IsIntegerLit reports whether t is an integer literal token.
func (t Token) IsIntegerLit() bool { return t.Kind == TokLiteral && LitKind(t.a) == LitInteger }

func identOfKindIsReserved(name string, kind IdentKind, ed base.Edition) bool {
	switch kind {
	case IdentRaw:
		return false
	case IdentForcedKeyword:
		return true
	}
	return IsReservedName(name, ed)
}

// Glue joins t with the following joint token o into one token if they form
// a compound token (rustc's `Token::glue`). The result spans both tokens.
func (t Token) Glue(o Token) (Token, bool) {
	var k TokenKind
	switch t.Kind {
	case TokEq:
		switch o.Kind {
		case TokEq:
			k = TokEqEq
		case TokGt:
			k = TokFatArrow
		default:
			return Token{}, false
		}
	case TokLt:
		switch o.Kind {
		case TokEq:
			k = TokLe
		case TokLt:
			k = TokShl
		case TokLe:
			k = TokShlEq
		case TokMinus:
			k = TokLArrow
		default:
			return Token{}, false
		}
	case TokGt:
		switch o.Kind {
		case TokEq:
			k = TokGe
		case TokGt:
			k = TokShr
		case TokGe:
			k = TokShrEq
		default:
			return Token{}, false
		}
	case TokBang:
		if o.Kind != TokEq {
			return Token{}, false
		}
		k = TokNe
	case TokPlus:
		if o.Kind != TokEq {
			return Token{}, false
		}
		k = TokPlusEq
	case TokMinus:
		switch o.Kind {
		case TokEq:
			k = TokMinusEq
		case TokGt:
			k = TokRArrow
		default:
			return Token{}, false
		}
	case TokStar:
		if o.Kind != TokEq {
			return Token{}, false
		}
		k = TokStarEq
	case TokSlash:
		if o.Kind != TokEq {
			return Token{}, false
		}
		k = TokSlashEq
	case TokPercent:
		if o.Kind != TokEq {
			return Token{}, false
		}
		k = TokPercentEq
	case TokCaret:
		if o.Kind != TokEq {
			return Token{}, false
		}
		k = TokCaretEq
	case TokAnd:
		switch o.Kind {
		case TokEq:
			k = TokAndEq
		case TokAnd:
			k = TokAndAnd
		default:
			return Token{}, false
		}
	case TokOr:
		switch o.Kind {
		case TokEq:
			k = TokOrEq
		case TokOr:
			k = TokOrOr
		default:
			return Token{}, false
		}
	case TokShl:
		if o.Kind != TokEq {
			return Token{}, false
		}
		k = TokShlEq
	case TokShr:
		if o.Kind != TokEq {
			return Token{}, false
		}
		k = TokShrEq
	case TokDot:
		switch o.Kind {
		case TokDot:
			k = TokDotDot
		case TokDotDot:
			k = TokDotDotDot
		default:
			return Token{}, false
		}
	case TokDotDot:
		switch o.Kind {
		case TokDot:
			k = TokDotDotDot
		case TokEq:
			k = TokDotDotEq
		default:
			return Token{}, false
		}
	case TokColon:
		if o.Kind != TokColon {
			return Token{}, false
		}
		k = TokPathSep
	case TokSingleQuote:
		if o.Kind != TokIdent || o.IsInterpolated() {
			return Token{}, false
		}
		return Token{Kind: TokLifetime, a: o.a, Span: t.Span.To(o.Span), sym: Intern("'" + o.str())}, true
	default:
		return Token{}, false
	}
	return Token{Kind: k, Span: t.Span.To(o.Span)}, true
}

// Keywords and special identifiers (rustc_span::symbol::kw). Lifetime
// keywords include the leading `'`.
const (
	KwDollarCrate = "$crate"
	KwPathRoot    = "{{root}}"
	KwUnderscore  = "_"

	KwAs        = "as"
	KwBreak     = "break"
	KwConst     = "const"
	KwContinue  = "continue"
	KwCrate     = "crate"
	KwElse      = "else"
	KwEnum      = "enum"
	KwExtern    = "extern"
	KwFalse     = "false"
	KwFn        = "fn"
	KwFor       = "for"
	KwIf        = "if"
	KwImpl      = "impl"
	KwIn        = "in"
	KwLet       = "let"
	KwLoop      = "loop"
	KwMatch     = "match"
	KwMod       = "mod"
	KwMove      = "move"
	KwMut       = "mut"
	KwPub       = "pub"
	KwRef       = "ref"
	KwReturn    = "return"
	KwSelfLower = "self"
	KwSelfUpper = "Self"
	KwStatic    = "static"
	KwStruct    = "struct"
	KwSuper     = "super"
	KwTrait     = "trait"
	KwTrue      = "true"
	KwType      = "type"
	KwUnsafe    = "unsafe"
	KwUse       = "use"
	KwWhere     = "where"
	KwWhile     = "while"

	KwAbstract = "abstract"
	KwBecome   = "become"
	KwBox      = "box"
	KwDo       = "do"
	KwFinal    = "final"
	KwMacro    = "macro"
	KwOverride = "override"
	KwPriv     = "priv"
	KwTypeof   = "typeof"
	KwUnsized  = "unsized"
	KwVirtual  = "virtual"
	KwYield    = "yield"

	KwAsync = "async" // edition 2018+
	KwAwait = "await" // edition 2018+
	KwDyn   = "dyn"   // edition 2018+

	KwGen = "gen" // edition 2024+
	KwTry = "try" // edition 2018+

	KwStaticLifetime     = "'static"
	KwUnderscoreLifetime = "'_"

	KwAuto             = "auto"
	KwCatch            = "catch"
	KwContractEnsures  = "contract_ensures"
	KwContractRequires = "contract_requires"
	KwDefault          = "default"
	KwDeref            = "deref"
	KwFieldOf          = "field_of"
	KwMacroRules       = "macro_rules"
	KwOffsetOf         = "offset_of"
	KwPin              = "pin"
	KwRaw              = "raw"
	KwReuse            = "reuse"
	KwSafe             = "safe"
	KwTypeAscribe      = "type_ascribe"
	KwUnion            = "union"
	KwUnwrapBinder     = "unwrap_binder"
	KwWrapBinder       = "wrap_binder"
	KwYeet             = "yeet"
)

type kwClass uint8

const (
	kwNone kwClass = iota
	kwSpecial
	kwUsedAlways
	kwUnusedAlways
	kwUsed2018   // async, await, dyn
	kwUnused2018 // try
	kwUnused2024 // gen
	kwWeak
)

func keywordClass(s string) kwClass {
	if len(s) == 0 || len(s) > 17 {
		return kwNone
	}
	switch s {
	case KwDollarCrate, KwPathRoot, KwUnderscore:
		return kwSpecial
	case KwAs, KwBreak, KwConst, KwContinue, KwCrate, KwElse, KwEnum, KwExtern, KwFalse, KwFn,
		KwFor, KwIf, KwImpl, KwIn, KwLet, KwLoop, KwMatch, KwMod, KwMove, KwMut, KwPub, KwRef,
		KwReturn, KwSelfLower, KwSelfUpper, KwStatic, KwStruct, KwSuper, KwTrait, KwTrue, KwType,
		KwUnsafe, KwUse, KwWhere, KwWhile:
		return kwUsedAlways
	case KwAbstract, KwBecome, KwBox, KwDo, KwFinal, KwMacro, KwOverride, KwPriv, KwTypeof,
		KwUnsized, KwVirtual, KwYield:
		return kwUnusedAlways
	case KwAsync, KwAwait, KwDyn:
		return kwUsed2018
	case KwTry:
		return kwUnused2018
	case KwGen:
		return kwUnused2024
	case KwAuto, KwCatch, KwContractEnsures, KwContractRequires, KwDefault, KwDeref, KwFieldOf,
		KwMacroRules, KwOffsetOf, KwPin, KwRaw, KwReuse, KwSafe, KwTypeAscribe, KwUnion,
		KwUnwrapBinder, KwWrapBinder, KwYeet:
		return kwWeak
	}
	return kwNone
}

// IsSpecialName reports whether name is a special identifier (`$crate`,
// `{{root}}`, `_`).
func IsSpecialName(name string) bool { return keywordClass(name) == kwSpecial }

// IsUsedKeywordName reports whether name is a keyword used in stable Rust
// in edition ed.
func IsUsedKeywordName(name string, ed base.Edition) bool {
	switch keywordClass(name) {
	case kwUsedAlways:
		return true
	case kwUsed2018:
		return ed >= base.Edition2018
	}
	return false
}

// IsUnusedKeywordName reports whether name is a keyword reserved for future
// use in edition ed.
func IsUnusedKeywordName(name string, ed base.Edition) bool {
	switch keywordClass(name) {
	case kwUnusedAlways:
		return true
	case kwUnused2018:
		return ed >= base.Edition2018
	case kwUnused2024:
		return ed >= base.Edition2024
	}
	return false
}

// IsReservedName reports whether name is a special identifier or a keyword
// in edition ed (rustc's `Symbol::is_reserved`).
func IsReservedName(name string, ed base.Edition) bool {
	switch keywordClass(name) {
	case kwSpecial, kwUsedAlways, kwUnusedAlways:
		return true
	case kwUsed2018, kwUnused2018:
		return ed >= base.Edition2018
	case kwUnused2024:
		return ed >= base.Edition2024
	}
	return false
}

// IsWeakKeyword reports whether name is a contextual keyword.
func IsWeakKeyword(name string) bool { return keywordClass(name) == kwWeak }

// IsPathSegmentKeyword reports whether name is a keyword usable as a path
// segment.
func IsPathSegmentKeyword(name string) bool {
	switch name {
	case KwSuper, KwSelfLower, KwSelfUpper, KwCrate, KwPathRoot, KwDollarCrate:
		return true
	}
	return false
}

// IsBoolLitName reports whether name is `true` or `false`.
func IsBoolLitName(name string) bool { return name == KwTrue || name == KwFalse }

// CanBeRaw reports whether name may be written as a raw identifier.
func CanBeRaw(name string) bool {
	return name != "" && name != KwUnderscore && !IsPathSegmentKeyword(name)
}

// IsRawGuess reports whether an identifier named name, seen in an ordinary
// identifier position, must have been written raw (rustc's
// `Ident::is_raw_guess`).
func IsRawGuess(name string, ed base.Edition) bool {
	return CanBeRaw(name) && IsReservedName(name, ed)
}

// IsReservedLifetimeName reports whether a lifetime name (without the `'`)
// is reserved and therefore invalid.
func IsReservedLifetimeName(name string, ed base.Edition) bool {
	return IsReservedName(name, ed) && name != KwUnderscore && name != KwStatic
}

// NonterminalKind is a macro fragment specifier (`$x:expr`).
type NonterminalKind struct {
	Tag  MetaVarTag
	Pat  NtPatKind  // for MetaVarPat
	Expr NtExprKind // for MetaVarExpr
}

// NonterminalKindFromName parses a fragment specifier name; ed is the
// edition of the specifier's span (it decides `pat` and `expr`).
func NonterminalKindFromName(name string, ed base.Edition) (NonterminalKind, bool) {
	switch name {
	case "item":
		return NonterminalKind{Tag: MetaVarItem}, true
	case "block":
		return NonterminalKind{Tag: MetaVarBlock}, true
	case "stmt":
		return NonterminalKind{Tag: MetaVarStmt}, true
	case "pat":
		if ed >= base.Edition2021 {
			return NonterminalKind{Tag: MetaVarPat, Pat: NtPatWithOr}, true
		}
		return NonterminalKind{Tag: MetaVarPat, Pat: NtPatParamInferred}, true
	case "pat_param":
		return NonterminalKind{Tag: MetaVarPat, Pat: NtPatParam}, true
	case "expr":
		if ed >= base.Edition2024 {
			return NonterminalKind{Tag: MetaVarExpr, Expr: NtExpr}, true
		}
		return NonterminalKind{Tag: MetaVarExpr, Expr: NtExpr2021Inferred}, true
	case "expr_2021":
		return NonterminalKind{Tag: MetaVarExpr, Expr: NtExpr2021}, true
	case "ty":
		return NonterminalKind{Tag: MetaVarTy}, true
	case "ident":
		return NonterminalKind{Tag: MetaVarIdent}, true
	case "lifetime":
		return NonterminalKind{Tag: MetaVarLifetime}, true
	case "literal":
		return NonterminalKind{Tag: MetaVarLiteral}, true
	case "meta":
		return NonterminalKind{Tag: MetaVarMeta}, true
	case "path":
		return NonterminalKind{Tag: MetaVarPath}, true
	case "vis":
		return NonterminalKind{Tag: MetaVarVis}, true
	case "guard":
		return NonterminalKind{Tag: MetaVarGuard}, true
	case "tt":
		return NonterminalKind{Tag: MetaVarTT}, true
	}
	return NonterminalKind{}, false
}

// String returns the fragment specifier name.
func (n NonterminalKind) String() string {
	return MetaVarKind{Tag: n.Tag, Pat: n.Pat, Expr: n.Expr}.String()
}
