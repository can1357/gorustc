package mbe

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/syntax"
)

// This file ports rustc_expand/src/mbe/metavar_expr.rs.

// mveKind is the tag of a [metaVarExpr].
type mveKind uint8

const (
	mveConcatIdent mveKind = iota // ${concat(..)}
	mveConcatStr                  // ${concat_str(..)}
	mveCount                      // ${count($x[, depth])}
	mveIgnore                     // ${ignore($x)}
	mveIndex                      // ${index([depth])}
	mveLen                        // ${len([depth])}
)

// concatElemKind is the tag of a [concatElem].
type concatElemKind uint8

const (
	concatIdent   concatElemKind = iota // `foo`: the identifier itself
	concatLiteral                       // `"foo"`: the string's symbol
	concatVar                           // `$foo`: the metavariable's value
)

// concatElem is one operand of `${concat(..)}` (MetaVarExprConcatElem).
type concatElem struct {
	kind  concatElemKind
	ident base.Ident // concatIdent, concatVar
	sym   string     // concatLiteral
	bind  int32      // concatVar: resolved binding or -1
}

// metaVarExpr is a parsed metavariable expression.
type metaVarExpr struct {
	kind  mveKind
	elems []concatElem // concat
	ident base.Ident   // count, ignore
	bind  int32        // count, ignore: resolved binding or -1
	depth int          // count, index, len
}

// parseMetaVarExpr parses the contents of `${...}` (MetaVarExpr::parse).
func parseMetaVarExpr(input syntax.TokenStream, outer base.Span) (*metaVarExpr, error) {
	it := syntax.NewTreeCursor(input)
	ident, err := mveParseIdent(&it, outer)
	if err != nil {
		return nil, err
	}
	next := it.Next()
	if next == nil || next.Group == nil || next.Group.Delim.Kind != syntax.DelimParen {
		return nil, errorf(ident.Span, "expected `(` after meta-variable expression `%s`", ident.Name)
	}
	if rest := it.Peek(); rest != nil {
		return nil, errorf(rest.Span(), "unexpected trailing tokens in meta-variable expression")
	}
	args := syntax.NewTreeCursor(next.Group.Stream)
	e := &metaVarExpr{bind: -1}
	switch ident.Name {
	case "concat", "concat_str":
		e.kind = mveConcatIdent
		if ident.Name == "concat_str" {
			e.kind = mveConcatStr
		}
		e.elems, err = parseConcat(&args, outer, ident.Span)
	case "count":
		e.kind = mveCount
		if err = eatDollar(&args, ident.Span); err != nil {
			return nil, err
		}
		if e.ident, err = mveParseIdent(&args, ident.Span); err != nil {
			return nil, err
		}
		if tryEatComma(&args) {
			if args.Peek() == nil {
				return nil, errorf(ident.Span, "`count` followed by a comma must have an associated index indicating its depth")
			}
			e.depth, err = parseDepth(&args, ident.Span)
		}
	case "ignore":
		e.kind = mveIgnore
		if err = eatDollar(&args, ident.Span); err != nil {
			return nil, err
		}
		e.ident, err = mveParseIdent(&args, ident.Span)
	case "index", "len":
		e.kind = mveIndex
		if ident.Name == "len" {
			e.kind = mveLen
		}
		e.depth, err = parseDepth(&args, ident.Span)
	default:
		return nil, errorf(ident.Span, "unrecognized meta-variable expression `%s`", ident.Name)
	}
	if err != nil {
		return nil, err
	}
	if rest := args.Peek(); rest != nil {
		return nil, errorf(rest.Span(), "unexpected trailing tokens in meta-variable expression `%s`", ident.Name)
	}
	return e, nil
}

// parseConcat parses `concat($metavar, ident, "lit", ...)` operands.
func parseConcat(it *syntax.TreeCursor, outer, exprSpan base.Span) ([]concatElem, error) {
	var result []concatElem
	for {
		isVar := tryEatDollar(it)
		tok, err := mveParseToken(it, outer)
		if err != nil {
			return nil, err
		}
		var el concatElem
		switch {
		case isVar:
			id, err := mveIdentFromToken(tok)
			if err != nil {
				return nil, err
			}
			el = concatElem{kind: concatVar, ident: id, bind: -1}
		case tok.Kind == syntax.TokLiteral && tok.Lit().Kind == syntax.LitStr && tok.Lit().Suffix == "":
			el = concatElem{kind: concatLiteral, sym: tok.Lit().Symbol, bind: -1}
		default:
			id, _, ok := tok.Ident()
			if !ok {
				return nil, errorf(tok.Span, "expected identifier or string literal")
			}
			if _, err := mveIdentFromToken(tok); err != nil {
				return nil, errorf(tok.Span, "expected identifier or string literal")
			}
			el = concatElem{kind: concatIdent, ident: id, bind: -1}
		}
		result = append(result, el)
		if it.Peek() == nil {
			break
		}
		if !tryEatComma(it) {
			return nil, errorf(outer, "expected comma")
		}
	}
	if len(result) < 2 {
		return nil, errorf(exprSpan, "`concat` must have at least two elements")
	}
	return result, nil
}

// parseDepth parses the optional depth of index, len and count.
func parseDepth(it *syntax.TreeCursor, span base.Span) (int, error) {
	tt := it.Next()
	if tt == nil {
		return 0, nil
	}
	if tt.Group != nil || tt.Token.Kind != syntax.TokLiteral {
		return 0, errorf(span, "meta-variable expression depth must be a literal")
	}
	v, err := syntax.LitValueFromToken(tt.Token.Lit())
	if err != nil || v.Kind != syntax.LvInt || v.IntTy.Kind != syntax.LitIntUnsuffixed || v.Int.Hi != 0 || v.Int.Lo > 1<<62 {
		return 0, errorf(span, "only unsuffixes integer literals are supported in meta-variable expressions")
	}
	return int(v.Int.Lo), nil
}

func mveParseToken(it *syntax.TreeCursor, fallback base.Span) (syntax.Token, error) {
	tt := it.Next()
	if tt == nil {
		return syntax.Token{}, errorf(fallback, "expected identifier or string literal")
	}
	if tt.Group != nil {
		return syntax.Token{}, errorf(tt.Span(), "expected identifier or string literal")
	}
	return tt.Token, nil
}

func mveParseIdent(it *syntax.TreeCursor, fallback base.Span) (base.Ident, error) {
	tok, err := mveParseToken(it, fallback)
	if err != nil {
		return base.Ident{}, err
	}
	return mveIdentFromToken(tok)
}

func mveIdentFromToken(tok syntax.Token) (base.Ident, error) {
	id, kind, ok := tok.Ident()
	if !ok {
		return base.Ident{}, errorf(tok.Span, "expected identifier, found `%s`", syntax.TokenKindString(tok))
	}
	if err := validateIdentKind(kind, id.Span); err != nil {
		return base.Ident{}, err
	}
	return id, nil
}

func validateIdentKind(kind syntax.IdentKind, span base.Span) error {
	switch kind {
	case syntax.IdentRaw:
		return errorf(span, "`${concat(..)}` currently does not support raw identifiers")
	case syntax.IdentForcedKeyword:
		return errorf(span, "`${concat(..)}` currently does not support forced keywords")
	}
	return nil
}

func tryEatComma(it *syntax.TreeCursor) bool {
	if tt := it.Peek(); tt != nil && tt.Group == nil && tt.Token.Kind == syntax.TokComma {
		it.Next()
		return true
	}
	return false
}

func tryEatDollar(it *syntax.TreeCursor) bool {
	if tt := it.Peek(); tt != nil && tt.Group == nil && tt.Token.Kind == syntax.TokDollar {
		it.Next()
		return true
	}
	return false
}

func eatDollar(it *syntax.TreeCursor, span base.Span) error {
	if tryEatDollar(it) {
		return nil
	}
	return errorf(span, "meta-variables within meta-variable expressions must be referenced using a dollar sign")
}
