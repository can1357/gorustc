package syntax

import (
	"cmd/compile/internal/rust/base"
)

// This file is the parser side of lazy bodies (frontend-design §2.A, F1a):
// the skeleton parse mode, which keeps fn bodies and const/static
// initializers as unparsed token trees ([LazyBody]), and the entry points
// that parse such a body later. Skeleton parse followed by forcing every
// body yields exactly the AST [ParseFile] builds.

// ParseFileSkeleton lexes and parses a whole source file like [ParseFile],
// except that every fn body and every const/static initializer whose
// prescan class is [BodyLazy] is kept as a [LazyBody] (Fn.Lazy,
// ConstItem.Lazy, StaticItem.Lazy) instead of being parsed. [BodyEager]
// bodies (a syntactic trigger of frontend-design §2.A) are parsed on the
// spot, exactly as ParseFile parses them. Inner attributes at the start of
// a fn body (`{ #![a] ... }`) are always parsed into the item's
// attributes, as ParseFile does.
func ParseFileSkeleton(sess *ParseSess, f *base.SourceFile) (*Crate, error) {
	ts, err := LexFile(f)
	if err != nil {
		le := err.(*LexError)
		return nil, &ParseError{Span: le.Span, Msg: le.Msg}
	}
	p := NewParser(sess, ts)
	p.skeleton = true
	return p.ParseCrate()
}

// SetSkeleton switches skeleton mode on or off for the items this parser
// parses from now on, for every entry point (ParseCrate, ParseModBody,
// ParseItemsToEOF, ...): see [ParseFileSkeleton].
func (p *Parser) SetSkeleton(on bool) { p.skeleton = on }

// Parse parses a lazy fn body (b.Group) into the block [ParseFile] would
// have produced. The body's leading inner attributes, already part of the
// item's attributes, are parsed again and dropped. b is not modified.
// Parse and ParseExpr may run concurrently on different bodies with the
// same ParseSess.
func (b *LazyBody) Parse(sess *ParseSess) (blk *Block, err error) {
	if b.Group == nil {
		base.Bugf("LazyBody.Parse on an initializer")
	}
	p := NewParser(sess, b.Tokens)
	defer p.catch(&err)
	_, blk = p.parseBlockCommon(p.token.Span, BlockDefault)
	p.ensureEOF()
	return blk, nil
}

// ParseExpr parses a lazy const/static initializer into the expression
// [ParseFile] would have produced. b is not modified.
func (b *LazyBody) ParseExpr(sess *ParseSess) (e *Expr, err error) {
	if b.Group != nil {
		base.Bugf("LazyBody.ParseExpr on a fn body")
	}
	p := NewParser(sess, b.Tokens)
	defer p.catch(&err)
	e = p.parseExpr()
	p.ensureEOF()
	return e, nil
}

// skipFnBody consumes a fn body `{ ... }` in skeleton mode. It parses the
// body's leading inner attributes (returned, for the item) and keeps the
// whole group unparsed.
func (p *Parser) skipFnBody() (*LazyBody, []*Attribute) {
	tree := *p.cursor.EnclosingDelim()
	g := tree.Group
	outer := p.cursor.Depth() - 1
	p.bump() // `{`
	inner := p.parseInnerAttributes()
	// Leave every group the cursor is in down to the body's own `}`. The
	// current token may have opened a nested group.
	for p.token.Kind != TokCloseBrace || p.cursor.Depth() != outer {
		p.cursor.BumpToEnd()
		p.bump()
	}
	p.bump() // `}`
	lb := &LazyBody{
		Group:   g,
		Tokens:  NewTokenStream([]TokenTree{tree}),
		Span:    g.DSpan.Entire(),
		Prescan: ScanBody(g, nil),
	}
	return lb, inner
}

// skipInitializer consumes the initializer expression of a const or
// static in skeleton mode: the token trees up to the top-level `;` (or,
// for consts, a trailing `where`).
func (p *Parser) skipInitializer(stopAtWhere bool) *LazyBody {
	atEnd := func() bool {
		return p.token.Kind == TokSemi || p.token.IsCloseDelimOrEOF() || stopAtWhere && p.token.IsKeyword(KwWhere)
	}
	if atEnd() {
		p.fail(p.token.Span, "expected expression, found %s", p.tokenDescr())
	}
	start := p.startCollect()
	lo := p.token.Span
	for !atEnd() {
		p.parseTokenTree()
	}
	ts := p.collectFrom(start, lo)
	return &LazyBody{Tokens: ts, Span: ts.Span(), Prescan: ScanTokens(ts, nil)}
}

// ForceLazyBodies parses every lazy body of c in place (each Lazy field is
// replaced by the parsed Body/Expr and cleared), including bodies nested in
// item-level expressions. After it, c is the AST [ParseFile] would build.
func ForceLazyBodies(sess *ParseSess, c *Crate) error {
	f := &lazyForcer{sess: sess}
	f.VisitCrate(f, c)
	return f.err
}

type lazyForcer struct {
	DefaultVisitor
	sess *ParseSess
	err  error
}

func (f *lazyForcer) force(k any) {
	if f.err != nil {
		return
	}
	switch k := k.(type) {
	case *Fn:
		if k.Lazy != nil {
			k.Body, f.err = k.Lazy.Parse(f.sess)
			k.Lazy = nil
		}
	case *ConstItem:
		if k.Lazy != nil {
			k.Body, f.err = k.Lazy.ParseExpr(f.sess)
			k.Lazy = nil
		}
	case *StaticItem:
		if k.Lazy != nil {
			k.Expr, f.err = k.Lazy.ParseExpr(f.sess)
			k.Lazy = nil
		}
	}
}

func (f *lazyForcer) VisitItem(v Visitor, it *Item) {
	f.force(it.Kind)
	WalkItem(v, it)
}

func (f *lazyForcer) VisitAssocItem(v Visitor, it *AssocItem, ctxt AssocCtxt) {
	f.force(it.Kind)
	WalkAssocItem(v, it, ctxt)
}

func (f *lazyForcer) VisitForeignItem(v Visitor, it *ForeignItem) {
	f.force(it.Kind)
	WalkForeignItem(v, it)
}

// forceNow and forceNowExpr pass a body parse error on as this parser's
// failure (eager bodies of a skeleton parse).
func (p *Parser) forceNow(b *Block, err error) *Block {
	if err != nil {
		panic(parseFailure{err.(*ParseError)})
	}
	return b
}

func (p *Parser) forceNowExpr(e *Expr, err error) *Expr {
	if err != nil {
		panic(parseFailure{err.(*ParseError)})
	}
	return e
}
