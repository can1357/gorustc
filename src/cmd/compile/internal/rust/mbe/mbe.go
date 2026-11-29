// Package mbe implements declarative macros: `macro_rules!` and macros 2.0
// (`macro`). It is a port of rustc_expand::mbe: definition compilation
// (macro_rules.rs, quoted.rs, metavar_expr.rs), the NFA matcher
// (macro_parser.rs) and the transcriber (transcribe.rs). Definition-time
// lints and follow-set validation (macro_check.rs, check_matcher) are not
// ported: input programs are assumed valid.
//
// A definition is compiled once with [Compile] into an immutable [Macro];
// [Macro.Expand], [Macro.ExpandAttr] and [Macro.ExpandDerive] may then run
// concurrently from any number of goroutines. The expansion driver parses
// the returned token stream according to the invocation position.
package mbe

import (
	"fmt"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/syntax"
)

// ttKind is the tag of a [tokenTree].
type ttKind uint8

const (
	ttToken       ttKind = iota // a token (spacing is not kept)
	ttDelimited                 // a delimited group, e.g. `($e:expr)`
	ttSequence                  // a repetition `$(...) sep op`
	ttMetaVar                   // `$var` (right-hand side only)
	ttMetaVarDecl               // `$var:frag` (matchers only)
	ttMetaVarExpr               // `${expr(...)}` (right-hand side only)
	ttRun                       // consecutive tokens of a right-hand side, see [run]
)

// kleeneOp is a repetition operator.
type kleeneOp uint8

const (
	zeroOrMore kleeneOp = iota // `*`
	oneOrMore                  // `+`
	zeroOrOne                  // `?`
)

// tokenTree is rustc's mbe::TokenTree: a token tree in which repetitions,
// metavariables, metavariable declarations and metavariable expressions are
// first-class.
type tokenTree struct {
	kind ttKind
	// tok is the token of a ttToken.
	tok syntax.Token
	// span covers `$var` or `$var:frag` (ttMetaVar, ttMetaVarDecl).
	span base.Span
	// name is the metavariable name (ttMetaVar, ttMetaVarDecl).
	name base.Ident
	// ntKind is the fragment specifier of a ttMetaVarDecl.
	ntKind syntax.NonterminalKind
	// bind is, for a ttMetaVar of a right-hand side, the index of the
	// matcher binding it refers to, or -1 when the name is not bound.
	bind int32
	// dspan: delimiter spans of ttDelimited, ttSequence (the parentheses of
	// `$(...)`) and ttMetaVarExpr (the braces of `${...}`).
	dspan syntax.DelimSpan
	// spacing and delim describe a ttDelimited.
	spacing syntax.DelimSpacing
	delim   syntax.Delimiter
	// tts are the contents of a ttDelimited or ttSequence.
	tts  []tokenTree
	seq  *sequence
	expr *metaVarExpr
	run  *run
}

// run is a maximal sequence of consecutive tokens of a right-hand side,
// stored as ready output trees (Alone spacing, unmarked spans), so that
// transcription copies them and marks their contexts in bulk.
type run struct {
	toks []syntax.TokenTree
	// uniform: every token's span has context ctxt and no token is an
	// interpolated identifier, so marking is one context substitution.
	uniform bool
	ctxt    base.SyntaxCtxt
}

// sequence is the repetition part of a ttSequence (rustc's
// SequenceRepetition).
type sequence struct {
	sep    syntax.Token
	hasSep bool
	op     kleeneOp
	// numCaptures is the number of metavariable declarations inside the
	// sequence, nested sequences included (matchers only).
	numCaptures int
	// vars are the distinct bindings referenced anywhere inside the
	// sequence (right-hand sides only); the transcriber's lockstep
	// iteration check looks at exactly these.
	vars []int32
}

func (tt *tokenTree) spanOf() base.Span {
	switch tt.kind {
	case ttToken:
		return tt.tok.Span
	case ttMetaVar, ttMetaVarDecl:
		return tt.span
	}
	return tt.dspan.Entire()
}

// RuleKind says how a rule is invoked.
type RuleKind uint8

const (
	// RuleBang is a function-like rule, used by `m!(...)`.
	RuleBang RuleKind = iota
	// RuleAttr is an `attr(...)` rule, used by `#[m(...)]`.
	RuleAttr
	// RuleDerive is a `derive()` rule, used by `#[derive(m)]`.
	RuleDerive
)

// MacroKinds is the set of rule kinds a macro has (rustc's MacroKinds).
type MacroKinds uint8

const (
	KindBang   MacroKinds = 1 << iota // has function-like rules
	KindAttr                          // has `attr` rules
	KindDerive                        // has `derive` rules
)

// rule is one compiled rule (rustc's MacroRule).
type rule struct {
	kind       RuleKind
	unsafeRule bool
	// lhs is the matcher (the body matcher of an attr rule).
	lhs     []matcherLoc
	lhsSpan base.Span
	// lhsLinear and argsLinear say the matcher has no repetition, so it
	// has at most one position at any time (see [ttParser.parseLinear]).
	lhsLinear, argsLinear bool
	// args is the arguments matcher of an attr rule. Its bindings come
	// first: binding i < nArgs is args' i-th declaration, binding nArgs+j
	// is lhs' j-th declaration.
	args     []matcherLoc
	argsSpan base.Span
	nArgs    int
	nLHS     int
	// rhs is the contents of the right-hand side's delimiters.
	rhs      []tokenTree
	rhsDSpan syntax.DelimSpan
	// static is set when the right-hand side has no repetitions; the
	// output's shape is then staticCounts/staticDs (see [staticCounts]).
	static          bool
	staticCounts    []int32
	staticDs        int
	hasCompileError bool
	// bindNames are the binding names, indexed like bindings.
	bindNames []string
}

// Macro is a compiled declarative macro. It is immutable and safe for
// concurrent use.
type Macro struct {
	def     *Def
	kinds   MacroKinds
	rules   []rule
	emitted *Emitted
}

// Def is everything needed to compile a declarative macro: the data a
// crate's metadata stores for a `macro_rules!` or `macro` definition (the
// definition's tokens, edition and the effect of its attributes), plus its
// name and definition span from the def table. Compiling it reads nothing
// else; in particular no AST or resolver state of the defining crate.
type Def struct {
	// Name is the macro's name (used in error messages).
	Name string
	// Span is the span of the definition item (the def site).
	Span base.Span
	// Body holds the rules: the tokens inside the braces of
	// `macro_rules! m { ... }` or `macro m { ... }`; for `macro m(..) {..}`
	// the parser's rewrite into the single rule `(..) => {..}`.
	Body syntax.TokenStream
	// MacroRules is set for `macro_rules!` (rules separated by `;`) and
	// clear for macros 2.0 (rules separated by `,`).
	MacroRules bool
	// Edition is the edition of the crate defining the macro. It decides
	// edition-dependent fragment specifiers (`pat`, `expr`) written with
	// the root context; specifiers produced by another expansion use the
	// edition of their span's context.
	Edition base.Edition
	// Transparency is the hygiene transparency of tokens produced from the
	// macro's bodies (see [DefFromAST]).
	Transparency base.Transparency
	// LocalInnerMacros records `#[macro_export(local_inner_macros)]`.
	LocalInnerMacros bool
}

// Error is a macro definition or expansion error.
type Error struct {
	Span base.Span
	Msg  string
}

func (e *Error) Error() string { return e.Msg }

func errorf(sp base.Span, format string, args ...any) *Error {
	return &Error{Span: sp, Msg: fmt.Sprintf(format, args...)}
}

// MatchError reports that no rule of a macro matched an invocation, or
// that matching was ambiguous.
type MatchError struct {
	// Macro is the macro's name.
	Macro string
	// Token is the offending token; TokEOF for an unexpected end of the
	// invocation. It is meaningless when Ambiguous is set.
	Token syntax.Token
	// Ambiguous is set for a local ambiguity between a fragment and other
	// matcher positions.
	Ambiguous bool
	Span      base.Span
}

func (e *MatchError) Error() string {
	if e.Ambiguous {
		return fmt.Sprintf("local ambiguity when calling macro `%s`: multiple parsing options", e.Macro)
	}
	if e.Token.Kind == syntax.TokEOF {
		return fmt.Sprintf("macro `%s`: unexpected end of macro invocation", e.Macro)
	}
	return fmt.Sprintf("macro `%s`: no rules expected the token `%s`", e.Macro, syntax.TokenKindString(e.Token))
}

// Def returns the definition the macro was compiled from (what metadata
// stores for it). It must not be modified.
func (m *Macro) Def() *Def { return m.def }

// Name returns the macro's name.
func (m *Macro) Name() string { return m.def.Name }

// DefSpan returns the span of the macro definition.
func (m *Macro) DefSpan() base.Span { return m.def.Span }

// Edition returns the edition of the crate that defined the macro.
func (m *Macro) Edition() base.Edition { return m.def.Edition }

// IsMacroRules reports whether the macro is a `macro_rules!` definition
// (as opposed to a macros 2.0 `macro`).
func (m *Macro) IsMacroRules() bool { return m.def.MacroRules }

// Transparency returns the hygiene transparency applied to tokens produced
// from the macro's bodies.
func (m *Macro) Transparency() base.Transparency { return m.def.Transparency }

// LocalInnerMacros reports `#[macro_export(local_inner_macros)]`.
func (m *Macro) LocalInnerMacros() bool { return m.def.LocalInnerMacros }

// Kinds returns the kinds of rules the macro has.
func (m *Macro) Kinds() MacroKinds { return m.kinds }

// NumRules returns the number of rules.
func (m *Macro) NumRules() int { return len(m.rules) }

// RuleKind returns the kind of rule i.
func (m *Macro) RuleKind(i int) RuleKind { return m.rules[i].kind }

// RuleSpans returns the span of rule i's matcher (the body matcher for an
// attr rule) and of its right-hand side.
func (m *Macro) RuleSpans(i int) (lhs, rhs base.Span) {
	return m.rules[i].lhsSpan, m.rules[i].rhsDSpan.Entire()
}

// RuleHasCompileError reports whether rule i's right-hand side contains a
// `compile_error!` invocation (such rules are never reported unused).
func (m *Macro) RuleHasCompileError(i int) bool { return m.rules[i].hasCompileError }
