package mbe

import (
	"math"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/syntax"
)

// This file ports rustc_expand/src/mbe/macro_parser.rs: the NFA-based
// matcher, which calls out to the Rust parser for fragments.
//
// The one representational change is how a matcher position records its
// matches. rustc keeps an `Rc<Vec<NamedMatch>>` per position and clones it
// on write when shared. Here a position holds a persistent singly linked
// list of match events (sharing is free and nothing is ever copied), and
// the NamedMatch trees are built once, for the successful position only,
// by replaying its events in order (see [nameize]). Replaying performs
// exactly rustc's push_match operations, so the trees are identical.

// locKind is the tag of a [matcherLoc].
type locKind uint8

const (
	locToken locKind = iota
	locSequence
	locSeqKleeneOpNoSep
	locSeqSep
	locSeqKleeneOpAfterSep
	locMetaVarDecl
	locEOF
)

// matcherLoc is rustc's MatcherLoc: a flat, non-recursive unit of a
// matcher. The end pieces of each sequence (separator, Kleene op) and the
// end of the matcher are explicit.
type matcherLoc struct {
	kind locKind
	op   kleeneOp
	// tok is the token of locToken and the separator of locSeqSep.
	tok syntax.Token
	// locSequence: numDecls, idxFirstAfter, nextMetavar, seqDepth.
	// locSeqKleeneOpNoSep, locSeqKleeneOpAfterSep: idxFirst.
	// locMetaVarDecl: nextMetavar, seqDepth.
	numDecls      int32
	idxFirstAfter int32
	nextMetavar   int32
	seqDepth      int32
	idxFirst      int32
	// locMetaVarDecl.
	span   base.Span
	name   base.Ident
	ntKind syntax.NonterminalKind
}

// computeLocs flattens a matcher (rustc's compute_locs).
func computeLocs(matcher []tokenTree) []matcherLoc {
	var locs []matcherLoc
	nextMetavar := int32(0)
	var inner func(tts []tokenTree, seqDepth int32)
	inner = func(tts []tokenTree, seqDepth int32) {
		for i := range tts {
			tt := &tts[i]
			switch tt.kind {
			case ttToken:
				// Doc comments are ignored in matchers (rustc #95267).
				if tt.tok.Kind != syntax.TokDocComment {
					locs = append(locs, matcherLoc{kind: locToken, tok: tt.tok})
				}
			case ttDelimited:
				locs = append(locs, matcherLoc{kind: locToken, tok: tt.delim.OpenToken(tt.dspan.Open)})
				inner(tt.tts, seqDepth)
				locs = append(locs, matcherLoc{kind: locToken, tok: tt.delim.CloseToken(tt.dspan.Close)})
			case ttSequence:
				idxSeq := len(locs)
				locs = append(locs, matcherLoc{})
				nextMetavarOrig := nextMetavar
				idxFirst := int32(len(locs))
				inner(tt.tts, seqDepth+1)
				if tt.seq.hasSep {
					locs = append(locs, matcherLoc{kind: locSeqSep, tok: tt.seq.sep})
					locs = append(locs, matcherLoc{kind: locSeqKleeneOpAfterSep, idxFirst: idxFirst})
				} else {
					locs = append(locs, matcherLoc{kind: locSeqKleeneOpNoSep, op: tt.seq.op, idxFirst: idxFirst})
				}
				locs[idxSeq] = matcherLoc{
					kind:          locSequence,
					op:            tt.seq.op,
					numDecls:      int32(tt.seq.numCaptures),
					idxFirstAfter: int32(len(locs)),
					nextMetavar:   nextMetavarOrig,
					seqDepth:      seqDepth,
				}
			case ttMetaVarDecl:
				locs = append(locs, matcherLoc{
					kind:        locMetaVarDecl,
					span:        tt.span,
					name:        tt.name,
					ntKind:      tt.ntKind,
					nextMetavar: nextMetavar,
					seqDepth:    seqDepth,
				})
				nextMetavar++
			default:
				base.Bugf("mbe: metavariable or metavariable expression in a matcher")
			}
		}
	}
	inner(matcher, 0)
	return append(locs, matcherLoc{kind: locEOF})
}

// matchEvent is one push_match operation recorded on a matcher position.
type matchEvent struct {
	prev *matchEvent
	// seqStart installs an empty sequence for metavariables idx..idx+n-1
	// at depth; otherwise nt is pushed for metavariable idx at depth.
	seqStart bool
	idx, n   int32
	depth    int32
	nt       ntMatch
}

// ntMatch is a matched fragment, reduced to what transcription needs.
type ntMatch struct {
	tag syntax.MetaVarTag
	// tt is the matched tree of a `tt` fragment, and the interpolated
	// token of an `ident` or `lifetime` fragment.
	tt syntax.TokenTree
	// ext holds the other fragments.
	ext ntExt
}

// ntExt is a matched fragment other than tt, ident and lifetime: its
// tokens, the kind of the invisible group they are emitted in, and the
// parsed node (`${concat}` reads literals from it).
type ntExt struct {
	tokens syntax.TokenStream
	mv     syntax.MetaVarKind
	node   any
}

func newNtMatch(r *syntax.NtResult) ntMatch {
	m := ntMatch{tag: r.Kind.Tag}
	switch r.Kind.Tag {
	case syntax.MetaVarTT:
		m.tt = r.TT
	case syntax.MetaVarIdent:
		m.tt = syntax.TokenAlone(syntax.NewNtIdentToken(r.Ident, r.IdentKind))
	case syntax.MetaVarLifetime:
		m.tt = syntax.TokenAlone(syntax.NewNtLifetimeToken(r.Ident, r.IdentKind))
	default:
		m.ext = ntExt{tokens: r.Tokens, mv: r.MetaVar, node: r.Node}
	}
	return m
}

// matcherPos is a dot in the matcher plus the matches made so far.
type matcherPos struct {
	idx     int32
	matches *matchEvent
}

// namedMatch is rustc's NamedMatch: either a sequence of matches (one per
// repetition) or a single fragment.
type namedMatch struct {
	isSeq bool
	seq   []namedMatch
	nt    *ntMatch
}

// parseResult is the outcome of matching one matcher.
type parseResult uint8

const (
	parseSuccess parseResult = iota
	parseFailure
	parseAmbiguity
	parseError
)

type ttResult struct {
	res     parseResult
	matches *matchEvent
	err     error
}

// cowParser is the parser over the macro arguments, cloned from a pristine
// base parser on the first mutation (rustc's `Cow<Parser>`), so failing
// rules that never consume input cost no copy.
type cowParser struct {
	base  *syntax.Parser
	p     *syntax.Parser
	owned bool
	// pos approximates the parser's position in the token stream, for
	// choosing the best failure to report.
	pos int
}

// reset starts a matcher over base. With consume set, base itself is
// advanced (no later matcher needs it).
func (c *cowParser) reset(base *syntax.Parser, consume bool) {
	*c = cowParser{base: base, p: base, owned: consume}
}

func (c *cowParser) mut() *syntax.Parser {
	if !c.owned {
		c.p = c.base.Clone()
		c.owned = true
	}
	return c.p
}

// tracker records the failure reported for a non-matching invocation
// (rustc's CollectTrackerAndEmitter, reduced to the best failure).
type tracker struct {
	has       bool
	tok       syntax.Token
	pos       int
	ambiguity bool
	ambSpan   base.Span
}

func (t *tracker) failure(p *cowParser) {
	if t == nil {
		return
	}
	pos := p.pos
	tok := p.p.Token()
	if tok.Kind == syntax.TokEOF {
		pos = math.MaxInt
	}
	if !t.has || pos > t.pos {
		t.has, t.tok, t.pos = true, tok, pos
	}
}

func (t *tracker) setAmbiguity(p *cowParser) {
	if t != nil {
		t.ambiguity = true
		t.ambSpan = p.p.Token().Span
	}
}

// ttParser holds the reusable matcher position vectors (rustc's TtParser)
// and the match events of one expansion.
type ttParser struct {
	cur, next      []matcherPos
	foundAmbiguity bool
	// chunks hold the match events; chunk ci is being filled up to
	// used. Chunks are kept across expansions (see [scratch]).
	chunks [][]matchEvent
	ci     int
	used   int
}

const eventChunk = 64

// newEvent allocates a match event. Events are numerous and small and all
// die with the expansion, so they are carved from reused chunks.
func (tp *ttParser) newEvent() *matchEvent {
	if tp.ci == len(tp.chunks) {
		tp.chunks = append(tp.chunks, make([]matchEvent, eventChunk))
	}
	e := &tp.chunks[tp.ci][tp.used]
	if tp.used++; tp.used == eventChunk {
		tp.ci, tp.used = tp.ci+1, 0
	}
	return e
}

func (tp *ttParser) reset() {
	for i := 0; i < tp.ci; i++ {
		clear(tp.chunks[i])
	}
	if tp.ci < len(tp.chunks) {
		clear(tp.chunks[tp.ci][:tp.used])
	}
	if len(tp.chunks) > maxPooled/eventChunk {
		tp.chunks = nil
	}
	tp.ci, tp.used = 0, 0
	clear(tp.cur[:cap(tp.cur)])
	clear(tp.next[:cap(tp.next)])
	tp.cur, tp.next = tp.cur[:0], tp.next[:0]
	tp.foundAmbiguity = false
}

// tokenNameEq compares tokens ignoring hygiene; invisible delimiters never
// compare equal (rustc's token_name_eq).
func tokenNameEq(t1, t2 syntax.Token) bool {
	if t1.Kind == syntax.TokIdent && t2.Kind == syntax.TokIdent ||
		t1.Kind == syntax.TokLifetime && t2.Kind == syntax.TokLifetime {
		return t1.Name() == t2.Name() && t1.IdentKind() == t2.IdentKind()
	}
	switch {
	case t1.Kind == syntax.TokOpenInvisible || t1.Kind == syntax.TokCloseInvisible,
		t2.Kind == syntax.TokOpenInvisible || t2.Kind == syntax.TokCloseInvisible:
		return false
	}
	return t1.SameKind(t2)
}

// isLinear reports whether a matcher has no repetition.
func isLinear(matcher []matcherLoc) bool {
	for i := range matcher {
		if matcher[i].kind == locSequence {
			return false
		}
	}
	return true
}

// match matches the parser's tokens against matcher.
func (tp *ttParser) match(p *cowParser, matcher []matcherLoc, linear bool, tr *tracker) ttResult {
	if linear {
		return tp.parseLinear(p, matcher, tr)
	}
	return tp.parseTT(p, matcher, tr)
}

// parseLinear is parseTT for a matcher without repetitions. Such a matcher
// has exactly one position at every step (no sequence locations exist to
// fork it), so the NFA reduces to a walk over the locations: the same
// tokens are compared, fragments parsed and failures reported at the same
// token, and ambiguity cannot arise.
func (tp *ttParser) parseLinear(p *cowParser, matcher []matcherLoc, tr *tracker) ttResult {
	var ev *matchEvent
	for i := range matcher {
		loc := &matcher[i]
		tok := p.p.Token()
		switch loc.kind {
		case locToken:
			if !tokenNameEq(loc.tok, tok) {
				tr.failure(p)
				return ttResult{res: parseFailure}
			}
			p.mut().Bump()
			p.pos++
		case locMetaVarDecl:
			if !p.p.NonterminalMayBe(loc.ntKind) {
				tr.failure(p)
				return ttResult{res: parseFailure}
			}
			nt, err := p.mut().ParseNonterminal(loc.ntKind)
			if err != nil {
				return ttResult{res: parseError, err: err}
			}
			p.pos++
			e := tp.newEvent()
			*e = matchEvent{prev: ev, idx: loc.nextMetavar, nt: newNtMatch(&nt)}
			ev = e
		case locEOF:
			if tok.Kind != syntax.TokEOF {
				tr.failure(p)
				return ttResult{res: parseFailure}
			}
			return ttResult{res: parseSuccess, matches: ev}
		default:
			base.Bugf("mbe: repetition in a linear matcher")
		}
	}
	base.Bugf("mbe: matcher without end")
	return ttResult{}
}

// parseTT matches the parser's tokens against matcher (rustc's parse_tt).
func (tp *ttParser) parseTT(p *cowParser, matcher []matcherLoc, tr *tracker) ttResult {
	tp.cur = append(tp.cur[:0], matcherPos{})
	for {
		tp.next = tp.next[:0]
		for len(tp.cur) > 0 {
			mp := tp.cur[len(tp.cur)-1]
			tp.cur = tp.cur[:len(tp.cur)-1]
			if r, done := tp.matchOne(p, matcher, mp, tr, false); done {
				return r
			}
		}
		if len(tp.next) == 0 {
			tr.failure(p)
			return ttResult{res: parseFailure}
		}
		tp.cur = append(tp.cur, tp.next...)
		p.mut().Bump()
		p.pos++
	}
}

// matchOne advances a single matcher position (rustc's match_one). When a
// fragment is about to be parsed and checking is false, the remaining
// positions are drained to detect ambiguity first.
func (tp *ttParser) matchOne(p *cowParser, matcher []matcherLoc, mp matcherPos, tr *tracker, checking bool) (ttResult, bool) {
	loc := &matcher[mp.idx]
	tok := p.p.Token()
	switch loc.kind {
	case locToken:
		if tokenNameEq(loc.tok, tok) {
			mp.idx++
			tp.next = append(tp.next, mp)
		}
	case locSequence:
		if loc.numDecls > 0 {
			e := tp.newEvent()
			*e = matchEvent{prev: mp.matches, seqStart: true, idx: loc.nextMetavar, n: loc.numDecls, depth: loc.seqDepth}
			mp.matches = e
		}
		if loc.op != oneOrMore {
			tp.cur = append(tp.cur, matcherPos{idx: loc.idxFirstAfter, matches: mp.matches})
		}
		mp.idx++
		tp.cur = append(tp.cur, mp)
	case locSeqKleeneOpNoSep:
		tp.cur = append(tp.cur, matcherPos{idx: mp.idx + 1, matches: mp.matches})
		if loc.op != zeroOrOne {
			mp.idx = loc.idxFirst
			tp.cur = append(tp.cur, mp)
		}
	case locSeqSep:
		tp.cur = append(tp.cur, matcherPos{idx: mp.idx + 2, matches: mp.matches})
		if tokenNameEq(tok, loc.tok) {
			mp.idx++
			tp.next = append(tp.next, mp)
		}
	case locSeqKleeneOpAfterSep:
		mp.idx = loc.idxFirst
		tp.cur = append(tp.cur, mp)
	case locMetaVarDecl:
		if !p.p.NonterminalMayBe(loc.ntKind) {
			return ttResult{}, false
		}
		if r, stop, done := tp.checkForAmbiguity(p, matcher, tr, checking); stop {
			return r, done
		}
		nt, err := p.mut().ParseNonterminal(loc.ntKind)
		if err != nil {
			return ttResult{res: parseError, err: err}, true
		}
		p.pos++
		e := tp.newEvent()
		*e = matchEvent{prev: mp.matches, idx: loc.nextMetavar, depth: loc.seqDepth, nt: newNtMatch(&nt)}
		mp.matches = e
		mp.idx++
		tp.cur = append(tp.cur, mp)
	case locEOF:
		if tok.Kind != syntax.TokEOF {
			return ttResult{}, false
		}
		if r, stop, done := tp.checkForAmbiguity(p, matcher, tr, checking); stop {
			return r, done
		}
		return ttResult{res: parseSuccess, matches: mp.matches}, true
	}
	return ttResult{}, false
}

// checkForAmbiguity is rustc's check_for_ambiguity. stop says the caller
// must return (r, done) immediately.
func (tp *ttParser) checkForAmbiguity(p *cowParser, matcher []matcherLoc, tr *tracker, checking bool) (r ttResult, stop, done bool) {
	if checking {
		tp.foundAmbiguity = true
		return ttResult{}, true, false
	}
	for len(tp.cur) > 0 {
		mp := tp.cur[len(tp.cur)-1]
		tp.cur = tp.cur[:len(tp.cur)-1]
		if _, d := tp.matchOne(p, matcher, mp, tr, true); d {
			base.Bugf("mbe: result while checking for ambiguity")
		}
	}
	found := tp.foundAmbiguity
	tp.foundAmbiguity = false
	if found || len(tp.next) > 0 {
		tr.setAmbiguity(p)
		return ttResult{res: parseAmbiguity}, true, true
	}
	return ttResult{}, false, false
}

// nameize builds the NamedMatch trees of a successful position into out,
// whose length is the matcher's number of metavariable declarations
// (rustc's nameize, keyed by declaration index instead of by name).
func nameize(ev *matchEvent, out []namedMatch, arena *nmArena) {
	var buf [32]*matchEvent
	evs := buf[:0]
	for e := ev; e != nil; e = e.prev {
		evs = append(evs, e)
	}
	// A metavariable's depth-1 sequence is created once; size it exactly
	// from the number of pushes it will receive.
	var cbuf [16]int32
	counts := cbuf[:0]
	if len(out) <= len(cbuf) {
		counts = cbuf[:len(out)]
	} else {
		counts = make([]int32, len(out))
	}
	for _, e := range evs {
		if e.depth == 1 {
			if e.seqStart {
				for j := e.idx; j < e.idx+e.n; j++ {
					counts[j]++
				}
			} else {
				counts[e.idx]++
			}
		}
	}
	for i := len(evs) - 1; i >= 0; i-- {
		e := evs[i]
		if e.seqStart {
			for j := e.idx; j < e.idx+e.n; j++ {
				pushMatch(out, counts, arena, j, e.depth, namedMatch{isSeq: true})
			}
		} else {
			pushMatch(out, counts, arena, e.idx, e.depth, namedMatch{nt: &e.nt})
		}
	}
}

func pushMatch(out []namedMatch, counts []int32, arena *nmArena, idx, depth int32, m namedMatch) {
	if depth == 0 {
		out[idx] = m
		return
	}
	cur := &out[idx]
	if depth == 1 && cur.seq == nil {
		cur.seq = arena.alloc(int(counts[idx]))[:0]
	}
	for d := int32(1); d < depth; d++ {
		cur = &cur.seq[len(cur.seq)-1]
	}
	cur.seq = append(cur.seq, m)
}
