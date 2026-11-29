package mbe

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/syntax"
)

// This file ports the parts of rustc_expand/src/mbe/macro_rules.rs that
// are not diagnostics or lints: compile_declarative_macro and the
// expand_macro / expand_macro_attr / expand_derive entry points.

// Env is the per-crate context of expansions. One Env may be used by
// concurrent expansions.
type Env struct {
	// Sess is the parse session (source map, editions).
	Sess *syntax.ParseSess
	// Crate is the crate whose code is being expanded; macros whose
	// definition lies in another crate's files count as imported.
	Crate base.CrateNum
	// MetavarSpans is the crate's metavariable span table; nil disables it
	// (every substituted `tt` keeps its own location).
	MetavarSpans *MetavarSpans
}

func (env *Env) isImported(sp base.Span) bool {
	if sp.IsDummy() || env.Sess == nil || env.Sess.SourceMap == nil {
		return false
	}
	f := env.Sess.SourceMap.File(sp.Lo)
	return f != nil && f.Krate != env.Crate
}

// spanEdition returns the edition sp is interpreted under.
func (env *Env) spanEdition(sp base.Span) base.Edition {
	if sp.Ctxt != base.RootCtxt {
		return sp.Ctxt.OuterExpnData().Edition
	}
	if !sp.IsDummy() && env.Sess.SourceMap != nil {
		if f := env.Sess.SourceMap.File(sp.Lo); f != nil {
			return f.Edition
		}
	}
	return env.Sess.DefaultEdition
}

// ruleCursor walks the token trees of a macro body as rustc's parser does
// at the rule level: proc-macro invisible groups are transparent.
type ruleCursor struct {
	stack []syntax.TreeCursor
}

func (c *ruleCursor) peek() *syntax.TokenTree {
	for {
		top := &c.stack[len(c.stack)-1]
		tt := top.Peek()
		if tt == nil {
			if len(c.stack) == 1 {
				return nil
			}
			c.stack = c.stack[:len(c.stack)-1]
			continue
		}
		if tt.Group != nil && tt.Group.Delim.Skip() {
			top.Next()
			c.stack = append(c.stack, syntax.NewTreeCursor(tt.Group.Stream))
			continue
		}
		return tt
	}
}

func (c *ruleCursor) next() *syntax.TokenTree {
	tt := c.peek()
	if tt != nil {
		c.stack[len(c.stack)-1].Next()
	}
	return tt
}

func (c *ruleCursor) eatKeyword(kw string) bool {
	if tt := c.peek(); tt != nil && tt.Group == nil && tt.Token.IsKeyword(kw) {
		c.next()
		return true
	}
	return false
}

// bindKey identifies a metavariable as rustc's MacroRulesNormalizedIdent.
type bindKey struct {
	name string
	ctxt base.SyntaxCtxt
}

func keyOf(id base.Ident) bindKey {
	return bindKey{id.Name, id.Span.Ctxt.NormalizeToMacroRules()}
}

// Compile compiles a macro definition (rustc's compile_declarative_macro
// without the definition-time lints). It reads only d: the result is the
// same whether d comes from the defining crate's AST ([DefFromAST]) or from
// its metadata. The compiled macro keeps d.
func Compile(d *Def) (*Macro, error) {
	m := &Macro{def: d}
	sep := syntax.TokSemi
	if !d.MacroRules {
		sep = syntax.TokComma
	}
	pat := quoter{pattern: true, edition: d.Edition}
	body := quoter{edition: d.Edition}
	c := ruleCursor{stack: []syntax.TreeCursor{syntax.NewTreeCursor(d.Body)}}
	endSpan := d.Span
	expectMore := func(what string) error {
		if c.peek() == nil {
			return errorf(endSpan, "macro definition ended unexpectedly: %s", what)
		}
		return nil
	}
	for c.peek() != nil {
		r := rule{kind: RuleBang}
		r.unsafeRule = c.eatKeyword(syntax.KwUnsafe)
		if r.unsafeRule {
			if err := expectMore("expected `attr`"); err != nil {
				return nil, err
			}
		}
		var argsTT *syntax.TokenTree
		switch {
		case c.eatKeyword("attr"):
			r.kind = RuleAttr
			if err := expectMore("expected macro attr args"); err != nil {
				return nil, err
			}
			argsTT = c.next()
			if g := argsTT.Group; g == nil || g.Delim.Kind != syntax.DelimParen {
				return nil, errorf(argsTT.Span(), "`attr` rule arguments must be delimited by parentheses")
			}
			if err := expectMore("expected macro attr body"); err != nil {
				return nil, err
			}
		case c.eatKeyword("derive"):
			r.kind = RuleDerive
			if err := expectMore("expected `()` after `derive`"); err != nil {
				return nil, err
			}
			a := c.next()
			if g := a.Group; g == nil || g.Delim.Kind != syntax.DelimParen || !g.Stream.IsEmpty() {
				return nil, errorf(a.Span(), "`derive` rules do not accept arguments; `derive` must be followed by `()`")
			}
			if err := expectMore("expected macro derive body"); err != nil {
				return nil, err
			}
		}
		if r.unsafeRule && r.kind != RuleAttr {
			return nil, errorf(d.Span, "`unsafe` is only supported on `attr` rules")
		}
		m.kinds |= MacroKinds(1) << r.kind
		if err := expectMore("expected macro matcher"); err != nil {
			return nil, err
		}
		lhsTT := c.next()
		if lhsTT.Group == nil {
			return nil, errorf(lhsTT.Span(), "invalid macro matcher; matchers must be contained in balanced delimiters")
		}
		lhs, err := pat.parse(lhsTT.Group.Stream)
		if err != nil {
			return nil, err
		}
		arrow := c.next()
		if arrow == nil || arrow.Group != nil || arrow.Token.Kind != syntax.TokFatArrow {
			sp := endSpan
			if arrow != nil {
				sp = arrow.Span()
			}
			return nil, errorf(sp, "expected `=>` in macro rule")
		}
		if err := expectMore("expected right-hand side of macro rule"); err != nil {
			return nil, err
		}
		rhsTT := c.next()
		if rhsTT.Group == nil {
			return nil, errorf(rhsTT.Span(), "macro rhs must be delimited")
		}
		rhs, err := body.parse(rhsTT.Group.Stream)
		if err != nil {
			return nil, err
		}
		r.lhs = computeLocs(lhs)
		r.lhsLinear = isLinear(r.lhs)
		r.lhsSpan = lhsTT.Span()
		r.nLHS = countMetavarDecls(lhs)
		r.rhs = rhs
		r.rhsDSpan = rhsTT.Group.DSpan
		r.hasCompileError = hasCompileErrorMacro(rhs)
		if argsTT != nil {
			args, err := pat.parse(argsTT.Group.Stream)
			if err != nil {
				return nil, err
			}
			r.args = computeLocs(args)
			r.argsLinear = isLinear(r.args)
			r.argsSpan = argsTT.Span()
			r.nArgs = countMetavarDecls(args)
		}
		r.resolve()
		m.rules = append(m.rules, r)
		if c.peek() == nil {
			break
		}
		if s := c.next(); s.Group != nil || s.Token.Kind != sep {
			return nil, errorf(s.Span(), "expected `%s` between macro rules", syntax.TokenKindString(syntax.NewToken(sep, base.Span{})))
		}
	}
	if len(m.rules) == 0 {
		return nil, errorf(d.Span, "macros must contain at least one rule")
	}
	m.emitted = computeEmitted(m.rules)
	for i := range m.rules {
		r := &m.rules[i]
		r.rhs = compactRuns(r.rhs)
		r.staticCounts, r.staticDs, r.static = staticCounts(r.rhs)
	}
	return m, nil
}

// DefFromAST returns the [Def] of a macro definition item of the crate
// being compiled: def is its body, name, span and attrs are the item's
// name, span and attributes, edition the crate's edition. It interprets
// `#[rustc_macro_transparency = "..."]` (default: semi-opaque for
// `macro_rules!`, opaque for `macro`) and
// `#[macro_export(local_inner_macros)]`.
func DefFromAST(def *syntax.MacroDef, name string, span base.Span, edition base.Edition, attrs []*syntax.Attribute) (*Def, error) {
	d := &Def{
		Name:         name,
		Span:         span,
		Body:         def.Body.Tokens,
		MacroRules:   def.MacroRules,
		Edition:      edition,
		Transparency: base.TransparencyFallback(def.MacroRules),
	}
	for _, a := range attrs {
		switch {
		case a.HasName("rustc_macro_transparency"):
			v, _ := a.ValueStr()
			switch v {
			case "transparent":
				d.Transparency = base.Transparent
			case "semiopaque":
				d.Transparency = base.SemiOpaque
			case "opaque":
				d.Transparency = base.Opaque
			default:
				return nil, errorf(a.Span, "unknown macro transparency: `%s`", v)
			}
		case a.HasName("macro_export"):
			list, _ := a.MetaItemList()
			for i := range list {
				if mi := list[i].Item; mi != nil && mi.HasName("local_inner_macros") {
					d.LocalInnerMacros = true
				}
			}
		}
	}
	return d, nil
}

// resolve gives every metavariable reference of the right-hand side the
// index of the binding it names, and every sequence the set of bindings
// referenced inside it. Bindings are looked up as rustc's NamedMatches
// map: by name and macro_rules-normalized context; for attr rules body
// bindings shadow argument bindings of the same name.
func (r *rule) resolve() {
	keys := make(map[bindKey]int32, r.nArgs+r.nLHS)
	r.bindNames = make([]string, r.nArgs+r.nLHS)
	add := func(locs []matcherLoc, off int32) {
		for i := range locs {
			if l := &locs[i]; l.kind == locMetaVarDecl {
				b := off + l.nextMetavar
				keys[keyOf(l.name)] = b
				r.bindNames[b] = l.name.Name
			}
		}
	}
	add(r.args, 0)
	add(r.lhs, int32(r.nArgs))
	lookup := func(id base.Ident) int32 {
		if b, ok := keys[keyOf(id)]; ok {
			return b
		}
		return -1
	}
	var walk func(tts []tokenTree, vars *[]int32)
	note := func(vars *[]int32, b int32) {
		if b < 0 || vars == nil {
			return
		}
		for _, v := range *vars {
			if v == b {
				return
			}
		}
		*vars = append(*vars, b)
	}
	walk = func(tts []tokenTree, vars *[]int32) {
		for i := range tts {
			tt := &tts[i]
			switch tt.kind {
			case ttMetaVar:
				tt.bind = lookup(tt.name)
				note(vars, tt.bind)
			case ttMetaVarExpr:
				e := tt.expr
				switch e.kind {
				case mveCount, mveIgnore:
					e.bind = lookup(e.ident)
					note(vars, e.bind)
				case mveConcatIdent, mveConcatStr:
					for j := range e.elems {
						if el := &e.elems[j]; el.kind == concatVar {
							el.bind = lookup(el.ident)
							note(vars, el.bind)
						}
					}
				}
			case ttDelimited:
				walk(tt.tts, vars)
			case ttSequence:
				walk(tt.tts, &tt.seq.vars)
				if vars != nil {
					for _, b := range tt.seq.vars {
						note(vars, b)
					}
				}
			}
		}
	}
	walk(r.rhs, nil)
}

// compactRuns replaces the maximal sequences of consecutive tokens of a
// right-hand side by runs, recursively.
func compactRuns(tts []tokenTree) []tokenTree {
	out := tts[:0:0]
	for i := 0; i < len(tts); {
		tt := &tts[i]
		switch tt.kind {
		case ttDelimited, ttSequence:
			tt.tts = compactRuns(tt.tts)
		}
		if tt.kind != ttToken {
			out = append(out, *tt)
			i++
			continue
		}
		j := i
		for j < len(tts) && tts[j].kind == ttToken {
			j++
		}
		r := &run{toks: make([]syntax.TokenTree, j-i), uniform: true, ctxt: tts[i].tok.Span.Ctxt}
		for k := i; k < j; k++ {
			t := tts[k].tok
			r.toks[k-i] = syntax.TokenAlone(t)
			if t.IsInterpolated() || t.Span.Ctxt != r.ctxt {
				r.uniform = false
			}
		}
		out = append(out, tokenTree{kind: ttRun, run: r, bind: -1})
		i = j
	}
	return out
}

// hasCompileErrorMacro reports whether a right-hand side invokes
// `compile_error!` (rustc's has_compile_error_macro).
func hasCompileErrorMacro(tts []tokenTree) bool {
	for i := range tts {
		if i+2 < len(tts) {
			a, b, c := &tts[i], &tts[i+1], &tts[i+2]
			if a.kind == ttToken && a.tok.IsIdentNamed("compile_error") &&
				b.kind == ttToken && b.tok.Kind == syntax.TokBang &&
				c.kind == ttDelimited && !c.delim.Skip() {
				return true
			}
		}
		if tts[i].kind == ttDelimited && hasCompileErrorMacro(tts[i].tts) {
			return true
		}
	}
	return false
}

// newArgParser returns the base parser over macro arguments (rustc's
// parser_from_cx: doc comments are desugared first).
func newArgParser(env *Env, ts syntax.TokenStream) *syntax.Parser {
	return syntax.NewParser(env.Sess, ts.DesugarDocComments())
}

// matchRules tries the rules of kind kind in order against the arguments
// (rustc's try_match_macro and friends). It returns the index of the
// matchRules tries the rules of kind kind in order against the arguments
// (rustc's try_match_macro and friends). It returns the index of the
// matching rule and its bindings, allocated from s.
func (m *Macro) matchRules(s *scratch, env *Env, kind RuleKind, args, body syntax.TokenStream, tr *tracker) (int, []namedMatch, error) {
	var argsParser, bodyParser *syntax.Parser
	if kind == RuleAttr {
		argsParser = newArgParser(env, args)
		bodyParser = newArgParser(env, body)
	} else {
		bodyParser = newArgParser(env, body)
	}
	tp := &s.tp
	var cow cowParser
	last := -1
	for i := range m.rules {
		if m.rules[i].kind == kind {
			last = i
		}
	}
	for i := range m.rules {
		r := &m.rules[i]
		if r.kind != kind {
			continue
		}
		// The last candidate may consume the base parsers: no later rule
		// needs them pristine.
		final := i == last
		var argsEv *matchEvent
		if kind == RuleAttr {
			cow.reset(argsParser, final)
			res := tp.match(&cow, r.args, r.argsLinear, tr)
			switch res.res {
			case parseFailure:
				continue
			case parseAmbiguity:
				return -1, nil, m.ambiguityError(tr)
			case parseError:
				return -1, nil, res.err
			}
			argsEv = res.matches
		}
		cow.reset(bodyParser, final)
		res := tp.match(&cow, r.lhs, r.lhsLinear, tr)
		switch res.res {
		case parseSuccess:
			interp := s.matches.alloc(r.nArgs + r.nLHS)
			if kind == RuleAttr {
				nameize(argsEv, interp[:r.nArgs], &s.matches)
			}
			nameize(res.matches, interp[r.nArgs:], &s.matches)
			return i, interp, nil
		case parseAmbiguity:
			return -1, nil, m.ambiguityError(tr)
		case parseError:
			return -1, nil, res.err
		}
	}
	return -1, nil, nil
}

func (m *Macro) ambiguityError(tr *tracker) error {
	e := &MatchError{Macro: m.def.Name, Ambiguous: true}
	if tr != nil {
		e.Span = tr.ambSpan
	}
	return e
}

// expand matches and transcribes. On a failure to match, matching is
// retried with failure tracking to report the best failure, as rustc does.
func (m *Macro) expand(env *Env, kind RuleKind, expn base.ExpnId, callSite base.Span, args, body syntax.TokenStream) (syntax.TokenStream, int, error) {
	s := getScratch()
	defer s.release()
	i, interp, err := m.matchRules(s, env, kind, args, body, nil)
	if err != nil {
		if me, ok := err.(*MatchError); ok && me.Span.IsDummy() {
			me.Span = callSite
		}
		return syntax.TokenStream{}, -1, err
	}
	if i < 0 {
		var tr tracker
		s.tp.reset()
		if _, _, err := m.matchRules(s, env, kind, args, body, &tr); err != nil {
			return syntax.TokenStream{}, -1, err
		}
		e := &MatchError{Macro: m.def.Name, Token: tr.tok, Span: tr.tok.Span}
		if !tr.has || tr.tok.Kind == syntax.TokEOF || e.Span.IsDummy() {
			e.Span = callSite
		}
		if !tr.has {
			e.Token = syntax.NewToken(syntax.TokEOF, callSite)
		}
		return syntax.TokenStream{}, -1, e
	}
	ts, err := transcribe(s, env, interp, &m.rules[i], m.def.Transparency, expn)
	if err != nil {
		return syntax.TokenStream{}, -1, err
	}
	return ts, i, nil
}

// Expand expands a function-like invocation `m!(args)` (rustc's
// expand_macro): the first function-like rule whose matcher accepts args
// is transcribed with the mark of expansion expn, whose data (call site,
// edition, parent) must already be registered. It returns the produced
// tokens and the index of the rule used. callSite locates errors.
func (m *Macro) Expand(env *Env, expn base.ExpnId, callSite base.Span, args syntax.TokenStream) (syntax.TokenStream, int, error) {
	return m.expand(env, RuleBang, expn, callSite, syntax.TokenStream{}, args)
}

// ExpandAttr expands an attribute invocation `#[m(args)] body` with the
// macro's `attr` rules (rustc's expand_macro_attr). unsafeAttr says the
// attribute was written `#[unsafe(m(..))]`; it must agree with whether the
// matching rule is an `unsafe attr` rule.
func (m *Macro) ExpandAttr(env *Env, expn base.ExpnId, callSite base.Span, unsafeAttr bool, args, body syntax.TokenStream) (syntax.TokenStream, int, error) {
	ts, i, err := m.expand(env, RuleAttr, expn, callSite, args, body)
	if err != nil {
		return ts, i, err
	}
	switch r := &m.rules[i]; {
	case r.unsafeRule && !unsafeAttr:
		return syntax.TokenStream{}, -1, errorf(callSite, "unsafe attribute invocation requires `unsafe`")
	case !r.unsafeRule && unsafeAttr:
		return syntax.TokenStream{}, -1, errorf(callSite, "unnecessary `unsafe` on safe attribute invocation")
	}
	return ts, i, nil
}

// ExpandDerive expands `#[derive(m)]` on the item tokens body with the
// macro's `derive()` rules (rustc's expand_derive).
func (m *Macro) ExpandDerive(env *Env, expn base.ExpnId, callSite base.Span, body syntax.TokenStream) (syntax.TokenStream, int, error) {
	return m.expand(env, RuleDerive, expn, callSite, syntax.TokenStream{}, body)
}
