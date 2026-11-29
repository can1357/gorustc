package mbe

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/syntax"
)

// This file ports rustc_expand/src/mbe/quoted.rs: turning the token trees
// of a matcher or right-hand side into mbe token trees.

// quoter parses one part of a rule: a matcher (pattern) or a right-hand
// side (body).
type quoter struct {
	pattern bool
	// edition is the defining crate's edition, used for fragment
	// specifiers with the root context.
	edition base.Edition
}

// parse is rustc's quoted::parse.
func (q *quoter) parse(input syntax.TokenStream) ([]tokenTree, error) {
	result := make([]tokenTree, 0, input.Len())
	it := syntax.NewTreeCursor(input)
	for {
		tree := it.Next()
		if tree == nil {
			return result, nil
		}
		tt, err := q.parseTree(tree, &it)
		if err != nil {
			return nil, err
		}
		if !q.pattern || tt.kind != ttMetaVar {
			result = append(result, tt)
			continue
		}
		startSp := tt.span
		peek := it.Peek()
		if peek == nil || peek.Group != nil || peek.Token.Kind != syntax.TokColon {
			return nil, errorf(startSp, "missing fragment specifier")
		}
		colon := it.Next()
		next := it.Next()
		if next == nil || next.Group != nil {
			return nil, errorf(colon.Token.Span, "missing fragment specifier")
		}
		frag, _, ok := next.Token.Ident()
		if !ok {
			return nil, errorf(next.Token.Span, "missing fragment specifier")
		}
		span := base.Span{Lo: startSp.Lo, Hi: next.Token.Span.Hi, Ctxt: next.Token.Span.Ctxt}
		ed := q.edition
		if span.FromExpansion() {
			ed = span.Ctxt.OuterExpnData().Edition
		}
		kind, ok := syntax.NonterminalKindFromName(frag.Name, ed)
		if !ok {
			return nil, errorf(span, "invalid fragment specifier `%s`", frag.Name)
		}
		result = append(result, tokenTree{kind: ttMetaVarDecl, span: span, name: tt.name, ntKind: kind, bind: -1})
	}
}

// parseTree is rustc's quoted::parse_tree. It may consume further trees
// from outer.
func (q *quoter) parseTree(tree *syntax.TokenTree, outer *syntax.TreeCursor) (tokenTree, error) {
	if g := tree.Group; g != nil {
		tts, err := q.parse(g.Stream)
		if err != nil {
			return tokenTree{}, err
		}
		return tokenTree{kind: ttDelimited, dspan: g.DSpan, spacing: g.Spacing, delim: g.Delim, tts: tts, bind: -1}, nil
	}
	if tree.Token.Kind != syntax.TokDollar {
		return tokenTree{kind: ttToken, tok: tree.Token, bind: -1}, nil
	}
	dollarSpan := tree.Token.Span
	iter := outer
	next := outer.Next()
	var inner syntax.TreeCursor
	if next != nil && next.Group != nil && next.Group.Delim.Skip() {
		inner = syntax.NewTreeCursor(next.Group.Stream)
		iter = &inner
		next = inner.Next()
	}
	switch {
	case next == nil:
		return tokenTree{kind: ttToken, tok: tree.Token, bind: -1}, nil

	case next.Group != nil:
		g := next.Group
		if q.pattern {
			if g.Delim.Kind != syntax.DelimParen {
				return tokenTree{}, errorf(g.DSpan.Entire(), "unexpected token: `$` followed by a non-parenthesized group in a matcher")
			}
		} else {
			switch g.Delim.Kind {
			case syntax.DelimBrace:
				expr, err := parseMetaVarExpr(g.Stream, g.DSpan.Entire())
				if err != nil {
					return tokenTree{}, err
				}
				return tokenTree{kind: ttMetaVarExpr, dspan: g.DSpan, expr: expr, bind: -1}, nil
			case syntax.DelimParen:
			default:
				return tokenTree{}, errorf(g.DSpan.Entire(), "expected `(` or `{` after `$`")
			}
		}
		tts, err := q.parse(g.Stream)
		if err != nil {
			return tokenTree{}, err
		}
		seq, err := parseSepAndKleeneOp(iter, g.DSpan.Entire())
		if err != nil {
			return tokenTree{}, err
		}
		if q.pattern {
			seq.numCaptures = countMetavarDecls(tts)
		}
		return tokenTree{kind: ttSequence, dspan: g.DSpan, tts: tts, seq: seq, bind: -1}, nil
	}

	tok := next.Token
	if id, kind, ok := tok.Ident(); ok {
		span := base.Span{Lo: dollarSpan.Lo, Hi: id.Span.Hi, Ctxt: id.Span.Ctxt}
		if id.Name == syntax.KwCrate && kind != syntax.IdentRaw {
			return tokenTree{kind: ttToken, tok: syntax.NewIdentToken(syntax.KwDollarCrate, kind, span), bind: -1}, nil
		}
		return tokenTree{kind: ttMetaVar, span: span, name: id, bind: -1}, nil
	}
	if tok.Kind == syntax.TokDollar {
		if q.pattern {
			return tokenTree{}, errorf(tok.Span, "unexpected token: `$$` in a matcher")
		}
		return tokenTree{kind: ttToken, tok: tok, bind: -1}, nil
	}
	return tokenTree{}, errorf(tok.Span, "expected identifier, found `%s`", syntax.TokenKindString(tok))
}

func kleeneOpOf(t syntax.Token) (kleeneOp, bool) {
	switch t.Kind {
	case syntax.TokStar:
		return zeroOrMore, true
	case syntax.TokPlus:
		return oneOrMore, true
	case syntax.TokQuestion:
		return zeroOrOne, true
	}
	return 0, false
}

// parseSepAndKleeneOp parses the optional separator and the repetition
// operator after `$(...)`.
func parseSepAndKleeneOp(iter *syntax.TreeCursor, span base.Span) (*sequence, error) {
	t1 := iter.Next()
	if t1 == nil || t1.Group != nil {
		if t1 != nil {
			span = t1.Span()
		}
		return nil, errorf(span, "expected one of: `*`, `+`, or `?`")
	}
	if op, ok := kleeneOpOf(t1.Token); ok {
		return &sequence{op: op}, nil
	}
	t2 := iter.Next()
	if t2 == nil || t2.Group != nil {
		if t2 != nil {
			span = t2.Span()
		} else {
			span = t1.Token.Span
		}
		return nil, errorf(span, "expected one of: `*`, `+`, or `?`")
	}
	op, ok := kleeneOpOf(t2.Token)
	if !ok {
		return nil, errorf(t2.Token.Span, "expected one of: `*`, `+`, or `?`")
	}
	if op == zeroOrOne {
		return nil, errorf(t1.Token.Span, "the `?` macro repetition operator does not take a separator")
	}
	return &sequence{sep: t1.Token, hasSep: true, op: op}, nil
}

// countMetavarDecls counts the metavariable declarations in a matcher.
func countMetavarDecls(tts []tokenTree) int {
	n := 0
	for i := range tts {
		switch tts[i].kind {
		case ttMetaVarDecl:
			n++
		case ttSequence:
			n += tts[i].seq.numCaptures
		case ttDelimited:
			n += countMetavarDecls(tts[i].tts)
		}
	}
	return n
}
