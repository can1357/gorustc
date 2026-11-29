package syntax

import "cmd/compile/internal/rust/base"

// Slab allocation of AST nodes (frontend-design §2.D, D3). Every Parser
// owns a parseArena: the nodes it builds most often are carved out of
// chunks allocated per parse unit (a file, a body, a macro expansion), which
// turns most per-node heap allocations into a slice index. A node keeps its
// whole chunk alive; the AST of a parse unit lives and dies together, so
// that costs little. An arena belongs to one Parser and one goroutine;
// Clone gives the copy a fresh arena.

// slab hands out elements of chunks of T. Chunk sizes start small (a
// forced body is often a few dozen nodes) and double up to slabMaxChunk.
type slab[T any] struct {
	free  []T
	chunk int
}

const (
	slabMinChunk = 8
	slabMaxChunk = 64
)

func (s *slab[T]) grow(atLeast int) {
	s.chunk = min(max(2*s.chunk, slabMinChunk), slabMaxChunk)
	s.free = make([]T, max(s.chunk, atLeast))
}

// new returns a pointer to a zero T.
func (s *slab[T]) new() *T {
	if len(s.free) == 0 {
		s.grow(1)
	}
	x := &s.free[0]
	s.free = s.free[1:]
	return x
}

// copyOf returns a copy of src in slab memory with len == cap, so that an
// append by a later owner reallocates instead of overwriting a neighbour;
// nil for an empty src.
func (s *slab[T]) copyOf(src []T) []T {
	n := len(src)
	switch {
	case n == 0:
		return nil
	case n > slabMaxChunk/4:
		return append([]T(nil), src...)
	case len(s.free) < n:
		s.grow(n)
	}
	dst := s.free[:n:n]
	s.free = s.free[n:]
	copy(dst, src)
	return dst
}

// parseArena is the per-parser node allocator.
type parseArena struct {
	exprs   slab[Expr]
	tys     slab[Ty]
	pats    slab[Pat]
	stmts   slab[Stmt]
	blocks  slab[Block]
	attrs   slab[Attribute]
	normals slab[NormalAttr]

	exprPaths slab[ExprPath]
	tyPaths   slab[TyPath]
	patIdents slab[PatIdent]
	lits      slab[ExprLit]
	calls     slab[ExprCall]

	segs     slab[PathSegment]
	exprPtrs slab[*Expr]
	attrPtrs slab[*Attribute]

	// Scratch stacks for slices under construction. A nested parse pushes
	// above its caller's entries and truncates back to where it started.
	segScratch  []PathSegment
	exprScratch []*Expr
	attrScratch []*Attribute
}

func (p *Parser) arena() *parseArena {
	if p.ar == nil {
		p.ar = &parseArena{}
	}
	return p.ar
}

func (p *Parser) mkExprPath(q *QSelf, path Path) *ExprPath {
	k := p.arena().exprPaths.new()
	k.QSelf, k.Path = q, path
	return k
}

func (p *Parser) mkTyPath(q *QSelf, path Path) *TyPath {
	k := p.arena().tyPaths.new()
	k.QSelf, k.Path = q, path
	return k
}

func (p *Parser) mkPatIdent(bm BindingMode, ident base.Ident, sub *Pat) *PatIdent {
	k := p.arena().patIdents.new()
	k.Binding, k.Ident, k.Sub = bm, ident, sub
	return k
}

func (p *Parser) mkExprLit(l Lit) *ExprLit {
	k := p.arena().lits.new()
	k.Lit = l
	return k
}

func (p *Parser) mkExprCall(f *Expr, args []*Expr) *ExprCall {
	k := p.arena().calls.new()
	k.Func, k.Args = f, args
	return k
}

// mkDocComment is [MkDocComment] in arena memory.
func (p *Parser) mkDocComment(kind CommentKind, style AttrStyle, data string, span base.Span) *Attribute {
	a := p.arena().attrs.new()
	*a = Attribute{Kind: AttrDocComment, DocKind: kind, Doc: data, ID: p.sess.AttrIds.MkAttrId(), Style: style, Span: span}
	return a
}

// mkAttrFromItem is [MkAttrFromItem] in arena memory.
func (p *Parser) mkAttrFromItem(item AttrItem, tokens TokenStream, style AttrStyle, span base.Span) *Attribute {
	ar := p.arena()
	n := ar.normals.new()
	*n = NormalAttr{Item: item, Tokens: tokens}
	a := ar.attrs.new()
	*a = Attribute{Kind: AttrNormal, Normal: n, ID: p.sess.AttrIds.MkAttrId(), Style: style, Span: span}
	return a
}
