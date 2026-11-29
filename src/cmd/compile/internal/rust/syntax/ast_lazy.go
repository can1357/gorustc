package syntax

import (
	"slices"

	"cmd/compile/internal/rust/base"
)

// Lazy bodies (frontend-design §2.A). A skeleton parse keeps the body of a
// fn, const or static as its unparsed token trees and a prescan of them;
// the body is parsed, expanded, resolved and lowered as a "body unit" only
// when something needs the owner. The prescan decides which bodies must
// nevertheless be processed with the skeleton (BodyEager): those that can
// affect anything outside themselves (impls, exported macros, link-level
// items, crate-wide attributes, files read, item-producing macros, nested
// modules).

// LazyBody is an unparsed body. Forcing it ((*LazyBody).Parse for fn
// bodies, ParseExpr for initializers) returns fresh nodes; the forcer
// stores them in the owner (Fn.Body, ConstItem.Body, StaticItem.Expr) and
// clears its Lazy field, so exactly one of the two is set.
type LazyBody struct {
	// Group is the `{ ... }` group of a fn body; nil for a const/static
	// initializer.
	Group *Delimited
	// Tokens are the body's token trees: the one-tree stream of Group for
	// a fn body, the trees after `=` up to the top-level `;`/`where` for
	// an initializer.
	Tokens TokenStream
	// Span covers the body tokens.
	Span base.Span
	// Prescan is the classification of the body's tokens.
	Prescan Prescan
}

// BodyClass is the prescan's verdict on a body.
type BodyClass uint8

const (
	// BodyLazy bodies have no syntactic trigger; they stay lazy unless
	// one of Prescan.Bang names an item-capable macro.
	BodyLazy BodyClass = iota
	// BodyEager bodies must be processed with the skeleton.
	BodyEager
)

// PrescanReason is a set of the §2.A channels a prescan found.
type PrescanReason uint16

const (
	// ReasonImpl: keyword `impl` (channel 1).
	ReasonImpl PrescanReason = 1 << iota
	// ReasonAttr: an attribute whose path is not in the inert allowlist
	// (channels 1, 3, 4, 7).
	ReasonAttr
	// ReasonMacroDef: `macro_rules` or `macro` (channel 2).
	ReasonMacroDef
	// ReasonExtern: keyword `extern` (channel 3).
	ReasonExtern
	// ReasonFileMacro: an invocation of global_asm!, include!,
	// include_str! or include_bytes! (channel 5).
	ReasonFileMacro
	// ReasonMod: keyword `mod` (channel 8).
	ReasonMod
	// ReasonNestedItem: something that looks like a nested item
	// (`fn name`, `struct name`, `use`, ...). Lazy-safe by §2.A soundness:
	// it is recorded for measurement and does not make the body eager.
	ReasonNestedItem
)

// eagerReasons are the reasons that make a body eager.
const eagerReasons = ReasonImpl | ReasonAttr | ReasonMacroDef | ReasonExtern | ReasonFileMacro | ReasonMod

// Prescan is the result of [ScanBody].
type Prescan struct {
	Class BodyClass
	// Bang are the distinct last path segments of the body's bang macro
	// invocations, sorted (channel 6: the body is eager if any of them is
	// an item-capable macro name of the crate).
	Bang []string
	// Includes is set if the body invokes include!, include_str! or
	// include_bytes! (the files it reads must be in dep-info).
	Includes bool
	// MetaBang is set if a metavariable is used as a macro name
	// (`$m!(..)`); only meaningful when scanning macro transcribers.
	MetaBang bool
	// Reasons are the syntactic triggers found; Class is BodyEager iff
	// Reasons contains one of the eager reasons (all but
	// ReasonNestedItem).
	Reasons PrescanReason
}

// inertAttrs are the attribute names that cannot make a body matter
// outside itself (frontend-design §2.A); `cfg_attr` is scanned through.
var inertAttrs = [...]string{
	"allow", "warn", "deny", "forbid", "expect", "inline", "cold", "track_caller", "must_use",
	"doc", "deprecated", "cfg", "cfg_attr", "rustfmt", "clippy", "coverage", "optimize",
}

// IsInertAttr reports whether name is in the inert attribute allowlist
// of the body prescan.
func IsInertAttr(name string) bool { return slices.Contains(inertAttrs[:], name) }

// ScanBody classifies a fn body group: ScanTokens of its contents.
func ScanBody(g *Delimited, inert func(string) bool) Prescan { return ScanTokens(g.Stream, inert) }

// ScanTokens classifies token trees (a body's contents, a const/static
// initializer or a macro transcriber). inert decides whether an attribute
// path's first segment is inert; nil means IsInertAttr.
func ScanTokens(ts TokenStream, inert func(string) bool) Prescan {
	if inert == nil {
		inert = IsInertAttr
	}
	s := bodyScanner{inert: inert}
	s.stream(ts)
	p := Prescan{Reasons: s.reasons, Includes: s.includes, MetaBang: s.metaBang}
	if p.Reasons&eagerReasons != 0 {
		p.Class = BodyEager
	}
	if len(s.bang) > 0 {
		slices.Sort(s.bang)
		p.Bang = slices.Compact(s.bang)
	}
	return p
}

type bodyScanner struct {
	inert    func(string) bool
	reasons  PrescanReason
	includes bool
	metaBang bool
	bang     []string
}

func (s *bodyScanner) stream(ts TokenStream) {
	trees := ts.trees
	for i := range trees {
		tt := &trees[i]
		if g := tt.Group; g != nil {
			s.stream(g.Stream)
			continue
		}
		t := tt.Token
		switch t.Kind {
		case TokPound:
			// `#[...]` or `#![...]`.
			j := i + 1
			if j < len(trees) && trees[j].Group == nil && trees[j].Token.Kind == TokBang {
				j++
			}
			if j < len(trees) && trees[j].Group != nil && trees[j].Group.Delim.Kind == DelimBracket {
				if !s.attrInert(trees[j].Group.Stream) {
					s.reasons |= ReasonAttr
				}
			}
		case TokIdent:
			if IdentKind(t.a) == IdentRaw {
				// `r#impl` is an identifier, but `r#foo!(..)` is an
				// invocation of foo.
				s.maybeBang(trees, i, t.str())
				continue
			}
			switch t.str() {
			case KwImpl:
				s.reasons |= ReasonImpl
			case KwExtern:
				s.reasons |= ReasonExtern
			case KwMod:
				s.reasons |= ReasonMod
			case KwMacro, "macro_rules":
				s.reasons |= ReasonMacroDef
			case KwUse:
				s.reasons |= ReasonNestedItem
			case KwFn, KwStruct, KwEnum, KwTrait, KwType, KwUnion, KwStatic, KwConst:
				if nestedItemStart(trees, i) {
					s.reasons |= ReasonNestedItem
				} else if t.str() == KwUnion {
					s.maybeBang(trees, i, t.str())
				}
			default:
				// `if !(x)`, `return !(x)`: keywords are not macro
				// names (raw identifiers are handled above).
				if !t.IsReservedIdent(base.Edition2015) {
					s.maybeBang(trees, i, t.str())
				}
			}
		}
	}
}

// maybeBang records `name ! (group)` as an invocation of name.
func (s *bodyScanner) maybeBang(trees []TokenTree, i int, name string) {
	if i+2 >= len(trees) || trees[i+1].Group != nil || trees[i+1].Token.Kind != TokBang || trees[i+2].Group == nil {
		return
	}
	if i > 0 && trees[i-1].Group == nil && trees[i-1].Token.Kind == TokDollar && name != KwCrate {
		// `$name!(..)`: a metavariable used as macro name (in a
		// transcriber).
		s.metaBang = true
		return
	}
	switch name {
	case "include", "include_str", "include_bytes":
		s.includes = true
		s.reasons |= ReasonFileMacro
	case "global_asm":
		s.reasons |= ReasonFileMacro
	}
	s.bang = append(s.bang, name)
}

// nestedItemStart reports whether the keyword at trees[i] starts what
// looks like an item: `fn name`, `struct name`, `static [mut] name`,
// `const name:`/`const _:`, ... (not `fn(..)` pointer types, `const { }`
// blocks, `*const T` or `static ||` closures).
func nestedItemStart(trees []TokenTree, i int) bool {
	next := func(k int) (Token, bool) {
		if i+k < len(trees) && trees[i+k].Group == nil {
			return trees[i+k].Token, true
		}
		return Token{}, false
	}
	t, ok := next(1)
	if !ok || t.Kind != TokIdent {
		return false
	}
	switch trees[i].Token.str() {
	case KwStatic:
		if t.IsKeyword(KwMut) {
			t, ok = next(2)
			return ok && t.Kind == TokIdent
		}
		return !t.IsKeyword(KwMove) && !t.IsKeyword(KwAsync)
	case KwConst:
		c, ok := next(2)
		return ok && c.Kind == TokColon
	case KwUnion:
		// `union` is contextual: `union U {` / `union U<`.
		return !t.IsReservedIdent(base.Edition2024)
	}
	return true
}

// attrInert reports whether the contents of an attribute's brackets are
// inert: an inert path (first segment) and, for cfg_attr, inert
// attributes after the predicate. Arguments of attributes are scanned as
// part of the body (they may contain macro calls).
func (s *bodyScanner) attrInert(ts TokenStream) bool {
	trees := flattenInvisible(ts)
	k := 0
	if k < len(trees) && trees[k].Group == nil && trees[k].Token.IsKeyword(KwUnsafe) {
		// `unsafe(attr)` is never inert: only unsafe attributes use it.
		return false
	}
	if k >= len(trees) || trees[k].Group != nil || trees[k].Token.Kind != TokIdent {
		return false
	}
	name := trees[k].Token.str()
	if !s.inert(name) {
		return false
	}
	if name != "cfg_attr" {
		s.stream(TokenStream{trees: trees[k+1:]})
		return true
	}
	// cfg_attr(pred, attr, attr, ...)
	if k+1 >= len(trees) || trees[k+1].Group == nil || trees[k+1].Group.Delim.Kind != DelimParen {
		return false
	}
	args := flattenInvisible(trees[k+1].Group.Stream)
	parts := splitCommas(args)
	if len(parts) == 0 {
		return false
	}
	s.stream(TokenStream{trees: parts[0]})
	for _, p := range parts[1:] {
		if len(p) == 0 {
			continue // trailing comma
		}
		if !s.attrInert(TokenStream{trees: p}) {
			return false
		}
	}
	return true
}

// flattenInvisible returns ts with the trees of invisible groups (macro
// metavariables) spliced in, at any depth of nesting at the top level.
func flattenInvisible(ts TokenStream) []TokenTree {
	has := false
	for i := range ts.trees {
		if g := ts.trees[i].Group; g != nil && g.Delim.Kind == DelimInvisible {
			has = true
			break
		}
	}
	if !has {
		return ts.trees
	}
	var out []TokenTree
	for i := range ts.trees {
		if g := ts.trees[i].Group; g != nil && g.Delim.Kind == DelimInvisible {
			out = append(out, flattenInvisible(g.Stream)...)
			continue
		}
		out = append(out, ts.trees[i])
	}
	return out
}

// splitCommas splits trees at top-level commas.
func splitCommas(trees []TokenTree) [][]TokenTree {
	var parts [][]TokenTree
	start := 0
	for i := range trees {
		if trees[i].Group == nil && trees[i].Token.Kind == TokComma {
			parts = append(parts, trees[start:i])
			start = i + 1
		}
	}
	return append(parts, trees[start:])
}
