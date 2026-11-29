package mbe

import (
	"strconv"
	"strings"
	"sync"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/syntax"

	"golang.org/x/text/unicode/norm"
)

// This file ports rustc_expand/src/mbe/transcribe.rs.

// MetavarSpans is rustc's MetavarSpansMap: for spans of tokens substituted
// for metavariables, the span of the `$var` they were substituted at. It
// is per crate and shared by all expansions of that crate. Besides
// diagnostics it decides one observable thing: a `tt` fragment
// transcribed outside an undelimited `$($x)*`-style sequence keeps its own
// location only the first time its span is recorded (or when the macro is
// defined in another crate); later substitutions relocate it to the
// `$var` location, keeping its hygiene context.
type MetavarSpans struct {
	mu sync.Mutex
	m  map[base.Span]base.Span
}

// NewMetavarSpans returns an empty table.
func NewMetavarSpans() *MetavarSpans { return &MetavarSpans{m: make(map[base.Span]base.Span)} }

// insert records span → varSpan and reports whether there was no
// conflicting earlier entry. A nil table records nothing and reports no
// conflict.
func (t *MetavarSpans) insert(span, varSpan base.Span) bool {
	if t == nil {
		return true
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if old, ok := t.m[span]; ok {
		return old == varSpan
	}
	t.m[span] = varSpan
	return true
}

// Get returns the `$var` span recorded for span.
func (t *MetavarSpans) Get(span base.Span) (base.Span, bool) {
	if t == nil {
		return base.Span{}, false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	s, ok := t.m[span]
	return s, ok
}

// marker applies the expansion mark to span contexts, caching the result
// for the (typically single) context of a macro body.
type marker struct {
	expn         base.ExpnId
	transparency base.Transparency
	hasCache     bool
	orig, marked base.SyntaxCtxt
	fallback     map[base.SyntaxCtxt]base.SyntaxCtxt
}

func (m *marker) mark(sp base.Span) base.Span {
	c := sp.Ctxt
	switch {
	case !m.hasCache:
		m.hasCache, m.orig = true, c
		m.marked = c.ApplyMark(m.expn, m.transparency)
		sp.Ctxt = m.marked
	case m.orig == c:
		sp.Ctxt = m.marked
	default:
		if m.fallback == nil {
			m.fallback = make(map[base.SyntaxCtxt]base.SyntaxCtxt)
		}
		mc, ok := m.fallback[c]
		if !ok {
			mc = c.ApplyMark(m.expn, m.transparency)
			m.fallback[c] = mc
		}
		sp.Ctxt = mc
	}
	return sp
}

// frame iterates over the token trees of a delimited group or sequence of
// a right-hand side.
type frame struct {
	tts   []tokenTree
	idx   int
	isSeq bool
	// Delimited frames.
	delim   syntax.Delimiter
	dspan   syntax.DelimSpan
	spacing syntax.DelimSpacing
	// Sequence frames.
	seq *sequence
}

type repeat struct{ idx, len int }

// transcriber is rustc's TranscrCtx. Its stacks are reused across
// expansions (see [scratch]).
type transcriber struct {
	env     *Env
	interp  []namedMatch
	names   []string // binding names, for messages
	marker  marker
	stack   []frame
	repeats []repeat
	out     *outBuilder
}

func (tc *transcriber) reset() {
	if cap(tc.stack) > maxPooled {
		tc.stack = nil
	}
	clear(tc.stack[:cap(tc.stack)])
	*tc = transcriber{stack: tc.stack[:0], repeats: tc.repeats[:0]}
}

// transcribe fills in rule r's right-hand side with the matches interp,
// marking tokens from the macro body with expansion expn (rustc's
// transcribe). s provides the working memory. The right-hand side is
// walked twice: first to count the output (and detect every error), then
// to emit it into exactly sized storage (see [outBuilder]).
func transcribe(s *scratch, env *Env, interp []namedMatch, r *rule, t base.Transparency, expn base.ExpnId) (syntax.TokenStream, error) {
	if len(r.rhs) == 0 {
		return syntax.TokenStream{}, nil
	}
	tc := &s.tc
	tc.env, tc.interp, tc.names, tc.out = env, interp, r.bindNames, &s.out
	tc.marker = marker{expn: expn, transparency: t}
	if r.static {
		tc.out.useCounts(r.staticCounts, r.staticDs)
	} else {
		tc.out.beginCounting()
		if err := tc.walk(r); err != nil {
			return syntax.TokenStream{}, err
		}
	}
	tc.out.beginEmitting()
	if err := tc.walk(r); err != nil {
		return syntax.TokenStream{}, err
	}
	return tc.out.finish(), nil
}

// walk transcribes r's right-hand side into tc.out in its current pass.
func (tc *transcriber) walk(r *rule) error {
	tc.stack = append(tc.stack[:0], frame{tts: r.rhs, dspan: r.rhsDSpan})
	tc.repeats = tc.repeats[:0]
	for {
		fr := &tc.stack[len(tc.stack)-1]
		if fr.idx >= len(fr.tts) {
			if fr.isSeq {
				r := &tc.repeats[len(tc.repeats)-1]
				r.idx++
				if r.idx < r.len {
					fr.idx = 0
					if fr.seq.hasSep {
						tc.out.push(syntax.TokenAlone(fr.seq.sep))
					}
					continue
				}
				tc.stack = tc.stack[:len(tc.stack)-1]
				tc.repeats = tc.repeats[:len(tc.repeats)-1]
				continue
			}
			if len(tc.stack) == 1 {
				return nil
			}
			tc.out.closeGroup()
			tc.stack = tc.stack[:len(tc.stack)-1]
			continue
		}
		tt := &fr.tts[fr.idx]
		fr.idx++
		switch tt.kind {
		case ttRun:
			tc.out.pushRun(tt.run, tc)
		case ttDelimited:
			tc.stack = append(tc.stack, frame{tts: tt.tts})
			if tc.out.counting {
				tc.out.openGroup(syntax.DelimSpan{}, syntax.DelimSpacing{}, syntax.Delimiter{})
				break
			}
			ds := syntax.DelimSpan{Open: tc.marker.mark(tt.dspan.Open), Close: tc.marker.mark(tt.dspan.Close)}
			spacing := tt.spacing
			// Force a space after `]` (rustc #114571, the hex-literal crate).
			if tt.delim.Kind == syntax.DelimBracket {
				spacing.Close = syntax.SpacingAlone
			}
			tc.out.openGroup(ds, spacing, tt.delim)
		case ttSequence:
			if err := tc.transcribeSequence(tt); err != nil {
				return err
			}
		case ttMetaVar:
			if err := tc.transcribeMetaVar(tt); err != nil {
				return err
			}
		case ttMetaVarExpr:
			if err := tc.transcribeMetaVarExpr(tt); err != nil {
				return err
			}
		default:
			base.Bugf("mbe: metavariable declaration in a right-hand side")
		}
	}
}

// mark marks a span with the expansion; the counting pass leaves spans
// alone (marking interns contexts).
func (tc *transcriber) mark(sp base.Span) base.Span {
	if tc.out.counting {
		return sp
	}
	return tc.marker.mark(sp)
}

// markToken marks a token of the macro body. An interpolated identifier
// or lifetime (from a body produced by another macro's `$x:ident`) gets
// both its token span and its identifier span marked, as rustc marks
// NtIdent/NtLifetime.
func (tc *transcriber) markToken(tok syntax.Token) syntax.Token {
	sp := tc.marker.mark(tok.Span)
	if !tok.IsInterpolated() {
		return tok.WithSpan(sp)
	}
	id := base.Ident{Name: tok.Name(), Span: tc.marker.mark(tok.UninterpolatedSpan())}
	if tok.Kind == syntax.TokLifetime {
		return syntax.NewNtLifetimeToken(id, tok.IdentKind()).WithSpan(sp)
	}
	return syntax.NewNtIdentToken(id, tok.IdentKind()).WithSpan(sp)
}

// lookupCurMatched descends into the match of binding bind along the
// current repetition indices (rustc's lookup_cur_matched).
func (tc *transcriber) lookupCurMatched(bind int32) *namedMatch {
	if bind < 0 {
		return nil
	}
	m := &tc.interp[bind]
	for _, r := range tc.repeats {
		if !m.isSeq {
			break
		}
		m = &m.seq[r.idx]
	}
	return m
}

func (tc *transcriber) transcribeSequence(tt *tokenTree) error {
	size, sizeOf := -1, int32(-1)
	for _, b := range tt.seq.vars {
		m := tc.lookupCurMatched(b)
		if m == nil || !m.isSeq {
			continue
		}
		switch {
		case size < 0:
			size, sizeOf = len(m.seq), b
		case size != len(m.seq):
			return errorf(tt.spanOf(), "meta-variable `%s` repeats %d times, but `%s` repeats %d times",
				tc.bindName(sizeOf), size, tc.bindName(b), len(m.seq))
		}
	}
	if size < 0 {
		return errorf(tt.spanOf(), "attempted to repeat an expression containing no syntax variables matched as repeating at this depth")
	}
	if size == 0 {
		if tt.seq.op == oneOrMore {
			return errorf(tt.spanOf(), "this must repeat at least once")
		}
		return nil
	}
	tc.repeats = append(tc.repeats, repeat{0, size})
	tc.stack = append(tc.stack, frame{tts: tt.tts, isSeq: true, seq: tt.seq})
	return nil
}

func (tc *transcriber) bindName(b int32) string { return tc.names[b] }

// transcribeMetaVar substitutes `$var` (rustc's transcribe_metavar).
func (tc *transcriber) transcribeMetaVar(tt *tokenTree) error {
	m := tc.lookupCurMatched(tt.bind)
	if m == nil {
		// Not a metavariable of this macro (e.g. one of a macro being
		// defined): emit `$name` with the expansion mark.
		sp := tc.mark(tt.span)
		id := tt.name
		id.Span = tc.mark(id.Span)
		tc.out.push(syntax.TokenJointHidden(syntax.NewToken(syntax.TokDollar, sp)))
		tc.out.push(syntax.TokenAlone(tc.tokenFromASTIdent(id)))
		return nil
	}
	if m.isSeq {
		return errorf(tt.span, "variable `%s` is still repeating at this depth", tt.name.Name)
	}
	tc.transcribePnr(tt.span, m.nt)
	return nil
}

// transcribePnr emits a matched fragment (rustc's transcribe_pnr).
func (tc *transcriber) transcribePnr(sp base.Span, nt *ntMatch) {
	switch nt.tag {
	case syntax.MetaVarTT:
		if tc.out.counting {
			tc.out.reserveGroup()
			return
		}
		tc.maybeUseMetavarLocation(sp, &nt.tt)
	case syntax.MetaVarIdent, syntax.MetaVarLifetime:
		// The token takes the marked metavariable span; the identifier
		// keeps its own span (rustc's NtIdent/NtLifetime).
		if tc.out.counting {
			tc.out.push(syntax.TokenTree{})
			return
		}
		sp = tc.marker.mark(sp)
		tc.env.MetavarSpans.insert(nt.tt.Token.UninterpolatedSpan(), sp)
		tc.out.push(syntax.TokenAlone(nt.tt.Token.WithSpan(sp)))
	default:
		if tc.out.counting {
			tc.out.reserveGroup()
			return
		}
		stream := nt.ext.tokens
		mk := nt.ext.mv
		// Do not nest invisible groups of the same kind.
		if stream.Len() == 1 {
			if g := stream.Get(0).Group; g != nil && g.Delim.Kind == syntax.DelimInvisible &&
				!g.Delim.Origin.ProcMacro && g.Delim.Origin.MetaVar == mk {
				stream = g.Stream
			}
		}
		sp = tc.marker.mark(sp)
		tc.env.MetavarSpans.insert(nt.ext.tokens.Span(), sp)
		tc.out.pushGroup(syntax.Delimited{
			DSpan:   syntax.DelimSpanFromSingle(sp),
			Spacing: syntax.DelimSpacing{Open: syntax.SpacingAlone, Close: syntax.SpacingAlone},
			Delim:   syntax.Delimiter{Kind: syntax.DelimInvisible, Origin: syntax.InvisibleOrigin{MetaVar: mk}},
			Stream:  stream,
		})
	}
}

// maybeUseMetavarLocation is rustc's maybe_use_metavar_location.
func (tc *transcriber) maybeUseMetavarLocation(mvSpan base.Span, orig *syntax.TokenTree) {
	top := &tc.stack[len(tc.stack)-1]
	if top.isSeq && len(top.tts) == 1 && !top.seq.hasSep && top.seq.op != zeroOrOne {
		// Undelimited sequence: no metavar spans, for performance.
		tc.out.push(*orig)
		return
	}
	mvSpan = tc.marker.mark(mvSpan)
	spans := tc.env.MetavarSpans
	if spans == nil {
		tc.out.push(*orig)
		return
	}
	var noCollision bool
	if orig.Group == nil {
		noCollision = spans.insert(orig.Token.Span, mvSpan)
	} else {
		d := orig.Group.DSpan
		noCollision = spans.insert(d.Open, mvSpan) && spans.insert(d.Close, mvSpan) && spans.insert(d.Entire(), mvSpan)
	}
	if noCollision || tc.env.isImported(mvSpan) {
		tc.out.push(*orig)
		return
	}
	if orig.Group == nil {
		sp := mvSpan.WithCtxt(orig.Token.Span.Ctxt)
		spans.insert(sp, mvSpan)
		tc.out.push(syntax.TokenTree{Token: orig.Token.WithSpan(sp), Spacing: orig.Spacing})
		return
	}
	g := orig.Group
	open := mvSpan.WithCtxt(g.DSpan.Open.Ctxt)
	cl := mvSpan.WithCtxt(g.DSpan.Close.Ctxt)
	_ = spans.insert(open, mvSpan) && spans.insert(cl, mvSpan)
	tc.out.pushGroup(syntax.Delimited{DSpan: syntax.DelimSpan{Open: open, Close: cl}, Spacing: g.Spacing, Delim: g.Delim, Stream: g.Stream})
}

// transcribeMetaVarExpr expands `${...}` (rustc's transcribe_metavar_expr).
func (tc *transcriber) transcribeMetaVarExpr(tt *tokenTree) error {
	e := tt.expr
	var tok syntax.Token
	switch e.kind {
	case mveConcatIdent, mveConcatStr:
		sym, sp, err := tc.concat(tt, e)
		if err != nil {
			return err
		}
		if e.kind == mveConcatStr {
			tok = syntax.NewLitToken(syntax.Lit{Kind: syntax.LitStr, Symbol: sym}, sp)
			break
		}
		if !syntax.IsIdent(sym) {
			return errorf(sp, "`%s` is not a valid identifier", sym)
		}
		tok = tc.tokenFromASTIdent(base.Ident{Name: sym, Span: sp})
	case mveCount:
		if e.bind < 0 {
			return errorf(e.ident.Span, "variable `%s` is not recognized in meta-variable expression", e.ident.Name)
		}
		n, err := tc.countRepetitions(e.depth, &tc.interp[e.bind], tt.dspan.Entire())
		if err != nil {
			return err
		}
		tok = tc.intLit(n, tt.dspan)
	case mveIgnore:
		if e.bind < 0 {
			return errorf(e.ident.Span, "variable `%s` is not recognized in meta-variable expression", e.ident.Name)
		}
		return nil
	case mveIndex, mveLen:
		name := "index"
		if e.kind == mveLen {
			name = "len"
		}
		if e.depth >= len(tc.repeats) {
			return outOfBounds(len(tc.repeats), tt.dspan.Entire(), name)
		}
		r := tc.repeats[len(tc.repeats)-1-e.depth]
		n := r.idx
		if e.kind == mveLen {
			n = r.len
		}
		tok = tc.intLit(n, tt.dspan)
	}
	tc.out.push(syntax.TokenAlone(tok))
	return nil
}

func (tc *transcriber) intLit(n int, dspan syntax.DelimSpan) syntax.Token {
	return syntax.NewLitToken(syntax.Lit{Kind: syntax.LitInteger, Symbol: strconv.Itoa(n)}, tc.mark(dspan.Entire()))
}

func outOfBounds(max int, span base.Span, ty string) error {
	if max == 0 {
		return errorf(span, "meta-variable expression `%s` with depth parameter must be called inside of a macro repetition", ty)
	}
	return errorf(span, "depth parameter of meta-variable expression `%s` must be less than %d", ty, max)
}

// concat is rustc's metavar_expr_concat.
func (tc *transcriber) concat(tt *tokenTree, e *metaVarExpr) (string, base.Span, error) {
	var sb strings.Builder
	for i := range e.elems {
		el := &e.elems[i]
		switch el.kind {
		case concatIdent:
			sb.WriteString(el.ident.Name)
		case concatLiteral:
			sb.WriteString(el.sym)
		case concatVar:
			m := tc.lookupCurMatched(el.bind)
			if m == nil {
				return "", base.Span{}, errorf(el.ident.Span, "variable `%s` is not recognized in meta-variable expression", el.ident.Name)
			}
			if m.isSeq {
				return "", base.Span{}, errorf(el.ident.Span, "`${concat(...)}` variable is still repeating at this depth")
			}
			s, err := extractSymbol(m.nt, el.ident.Span)
			if err != nil {
				return "", base.Span{}, err
			}
			sb.WriteString(s)
		}
	}
	return norm.NFC.String(sb.String()), tc.mark(tt.dspan.Entire()), nil
}

// extractSymbol is rustc's extract_symbol_from_pnr.
func extractSymbol(nt *ntMatch, span base.Span) (string, error) {
	switch nt.tag {
	case syntax.MetaVarIdent:
		if err := validateIdentKind(nt.tt.Token.IdentKind(), span); err != nil {
			return "", err
		}
		return nt.tt.Token.Name(), nil
	case syntax.MetaVarTT:
		if nt.tt.Group == nil {
			t := nt.tt.Token
			if t.Kind == syntax.TokIdent {
				if err := validateIdentKind(t.IdentKind(), span); err != nil {
					return "", err
				}
				return t.Name(), nil
			}
			if t.Kind == syntax.TokLiteral {
				if l := t.Lit(); l.Kind == syntax.LitStr && l.Suffix == "" {
					return l.Symbol, nil
				}
			}
		}
	case syntax.MetaVarLiteral:
		if e, ok := nt.ext.node.(*syntax.Expr); ok {
			if l, ok := e.Kind.(*syntax.ExprLit); ok {
				switch {
				case l.Lit.Kind == syntax.LitStr && l.Lit.Suffix == "":
					return l.Lit.Symbol, nil
				case l.Lit.Kind == syntax.LitInteger:
					if l.Lit.IsSemanticFloat() {
						return "", errorf(span, "floats are not supported as metavariables of `${concat(..)}`")
					}
					if l.Lit.Suffix != "" {
						return "", errorf(span, "integer metavariables of `${concat(..)}` must not be suffixed")
					}
					return l.Lit.Symbol, nil
				}
			}
		}
	}
	return "", errorf(span, "metavariables of `${concat(..)}` must be of type `ident`, `literal` or `tt`")
}

// countRepetitions is rustc's count_repetitions.
func (tc *transcriber) countRepetitions(depthUser int, matched *namedMatch, sp base.Span) (int, error) {
	var count func(depthCurr, depthMax int, m *namedMatch) int
	count = func(depthCurr, depthMax int, m *namedMatch) int {
		if !m.isSeq {
			return 1
		}
		if depthCurr == depthMax {
			return len(m.seq)
		}
		n := 0
		for i := range m.seq {
			n += count(depthCurr+1, depthMax, &m.seq[i])
		}
		return n
	}
	depth := 0
	for m := matched; m.isSeq; {
		depth++
		if len(m.seq) == 0 {
			break
		}
		m = &m.seq[0]
	}
	depthMax := 0
	if depth >= 1 && depth-1 >= len(tc.repeats) {
		depthMax = depth - 1 - len(tc.repeats)
	}
	if depthUser > depthMax {
		return 0, outOfBounds(depthMax+1, sp, "count")
	}
	for _, r := range tc.repeats {
		if matched.isSeq {
			matched = &matched.seq[r.idx]
		}
	}
	if !matched.isSeq {
		return 0, errorf(sp, "`count` can not be placed inside the innermost repetition")
	}
	return count(depthUser, depthMax, matched), nil
}

// tokenFromASTIdent is rustc's Token::from_ast_ident: the identifier is
// raw when it would otherwise be read as a keyword.
func (tc *transcriber) tokenFromASTIdent(id base.Ident) syntax.Token {
	kind := syntax.IdentNormal
	if syntax.IsRawGuess(id.Name, tc.env.spanEdition(id.Span)) {
		kind = syntax.IdentRaw
	}
	return syntax.NewIdentToken(id.Name, kind, id.Span)
}
