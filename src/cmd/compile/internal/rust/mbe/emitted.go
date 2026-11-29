package mbe

import (
	"slices"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/syntax"
)

// Emitted summarizes what a macro's right-hand sides can emit by
// themselves, as opposed to tokens substituted from the invocation's
// arguments (which the caller can scan where the invocation is written).
// It feeds the item-capability rule of lazy body expansion: a macro whose
// output may create items visible outside a function body.
type Emitted struct {
	// Keywords are the distinct keywords (strict, reserved and weak, in
	// edition 2024, e.g. `impl`, `macro_rules`, `macro`, `extern`, `mod`)
	// among the right-hand sides' own identifier tokens, sorted.
	Keywords []string
	// AttrNames are the distinct heads (first path segment) of the
	// attributes (`#[...]`, `#![...]`) written in the right-hand sides,
	// with `cfg_attr` looked through: its own name and the heads of the
	// attributes after its predicate (the rule of syntax.ScanTokens),
	// sorted. `unsafe(..)` attributes give `unsafe`.
	AttrNames []string
	// Invokes are the distinct names (last path segment) of the
	// function-like macros the right-hand sides invoke (`name!`), sorted.
	Invokes []string
	// DynamicInvoke: an invocation whose name comes from a metavariable or
	// a metavariable expression (`$m!(..)`, `${concat(..)}!(..)`).
	DynamicInvoke bool
	// DynamicAttr: an attribute that itself, or whose head, comes from a
	// metavariable, a repetition or a metavariable expression (`#[$m]`,
	// `#$a`, `$(#[$a])*`, `#[cfg_attr(p, $a)]`), or whose head is not a
	// written identifier. Arguments of attributes (`#[doc = $d]`) do not
	// count: they come from the invocation.
	DynamicAttr bool
	// DynamicIdent: `${concat(..)}` with a metavariable operand, which can
	// produce any identifier, keywords included.
	DynamicIdent bool
}

// Emitted returns the summary of the macro's right-hand sides over all its
// rules. It is computed once, at compile time.
func (m *Macro) Emitted() *Emitted { return m.emitted }

// computeEmitted scans the right-hand sides of rules.
func computeEmitted(rules []rule) *Emitted {
	e := &Emitted{}
	for i := range rules {
		e.scan(rules[i].rhs)
	}
	for _, s := range []*[]string{&e.Keywords, &e.AttrNames, &e.Invokes} {
		slices.Sort(*s)
		*s = slices.Compact(*s)
	}
	return e
}

func isKeyword(name string) bool {
	return syntax.IsReservedName(name, base.Edition2024) || syntax.IsWeakKeyword(name)
}

// scan records the facts of tts.
func (e *Emitted) scan(tts []tokenTree) {
	for i := range tts {
		tt := &tts[i]
		switch tt.kind {
		case ttToken:
			if tt.tok.Kind != syntax.TokIdent {
				break
			}
			name := tt.tok.Name()
			if isKeyword(name) {
				e.Keywords = append(e.Keywords, name)
			}
			if i+1 < len(tts) && isBangToken(&tts[i+1]) {
				e.Invokes = append(e.Invokes, name)
			}
		case ttMetaVar:
			if i+1 < len(tts) && isBangToken(&tts[i+1]) {
				e.DynamicInvoke = true
			}
		case ttMetaVarExpr:
			if i+1 < len(tts) && isBangToken(&tts[i+1]) {
				e.DynamicInvoke = true
			}
			if tt.expr.kind == mveConcatIdent {
				e.scanConcat(tt.expr)
			}
		case ttSequence:
			e.scan(tt.tts)
		case ttDelimited:
			if isAttrStart(tts, i) {
				e.scanAttr(tt.tts)
			} else {
				e.scan(tt.tts)
			}
		}
		if isAttrPound(tts, i) {
			// `#` (or `#!`) followed by something substituted, e.g.
			// `#$attr` with `$attr:tt`.
			if j := attrBodyIndex(tts, i); j < len(tts) {
				switch tts[j].kind {
				case ttMetaVar, ttSequence, ttMetaVarExpr:
					e.DynamicAttr = true
				}
			}
		}
	}
}

// scanAttr records the head of the attribute whose bracket contents are
// tts, looking through `cfg_attr`; the rest is scanned as ordinary tokens.
func (e *Emitted) scanAttr(tts []tokenTree) {
	if len(tts) == 0 || tts[0].kind != ttToken || tts[0].tok.Kind != syntax.TokIdent {
		e.DynamicAttr = true
		e.scan(tts)
		return
	}
	name := tts[0].tok.Name()
	e.AttrNames = append(e.AttrNames, name)
	if name != "cfg_attr" {
		e.scan(tts[1:])
		return
	}
	if len(tts) < 2 || tts[1].kind != ttDelimited || tts[1].delim.Kind != syntax.DelimParen {
		e.DynamicAttr = true
		e.scan(tts[1:])
		return
	}
	// cfg_attr(pred, attr, attr, ...). A repetition or expression at the
	// top level can produce any number of attributes.
	args := tts[1].tts
	start, part := 0, 0
	for k := 0; k <= len(args); k++ {
		if k < len(args) {
			switch args[k].kind {
			case ttSequence, ttMetaVarExpr:
				e.DynamicAttr = true
			}
			if args[k].kind != ttToken || args[k].tok.Kind != syntax.TokComma {
				continue
			}
		}
		p := args[start:k]
		switch {
		case part == 0:
			e.scan(p)
		case len(p) > 0:
			e.scanAttr(p)
		}
		start, part = k+1, part+1
	}
	e.scan(tts[2:])
}

// scanConcat records the identifier `${concat(..)}` produces when all its
// operands are written out, and DynamicIdent otherwise.
func (e *Emitted) scanConcat(x *metaVarExpr) {
	var name []byte
	for _, el := range x.elems {
		switch el.kind {
		case concatIdent:
			name = append(name, el.ident.Name...)
		case concatLiteral:
			name = append(name, el.sym...)
		default:
			e.DynamicIdent = true
			return
		}
	}
	if s := string(name); isKeyword(s) {
		e.Keywords = append(e.Keywords, s)
	}
}

func isBangToken(tt *tokenTree) bool { return tt.kind == ttToken && tt.tok.Kind == syntax.TokBang }

// isAttrPound reports whether tts[i] is a `#` token.
func isAttrPound(tts []tokenTree, i int) bool {
	return tts[i].kind == ttToken && tts[i].tok.Kind == syntax.TokPound
}

// attrBodyIndex returns the index of what follows `#` or `#!` at i.
func attrBodyIndex(tts []tokenTree, i int) int {
	j := i + 1
	if j < len(tts) && isBangToken(&tts[j]) {
		j++
	}
	return j
}

// isAttrStart reports whether tts[i] is a `[...]` group preceded by `#` or
// `#!`.
func isAttrStart(tts []tokenTree, i int) bool {
	if i <= 0 || i >= len(tts) || tts[i].kind != ttDelimited || tts[i].delim.Kind != syntax.DelimBracket {
		return false
	}
	if isAttrPound(tts, i-1) {
		return true
	}
	return i >= 2 && isBangToken(&tts[i-1]) && isAttrPound(tts, i-2)
}
