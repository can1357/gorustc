package mbe

import (
	"sync"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/syntax"
)

// scratch is the reusable working memory of one expansion: matcher
// positions, match events, bindings and the transcriber's stacks. It is
// taken from a pool for the duration of one Expand call, so an expansion
// allocates only what it returns (its output tokens) and what the parser
// allocates for fragments.
type scratch struct {
	tp      ttParser
	matches nmArena
	tc      transcriber
	out     outBuilder
}

var scratchPool = sync.Pool{New: func() any { return new(scratch) }}

// maxPooled bounds the element count of buffers kept in the pool, so that
// one huge expansion does not pin its working memory.
const maxPooled = 1 << 14

func getScratch() *scratch { return scratchPool.Get().(*scratch) }

// release drops every reference the scratch holds into the expansion's
// inputs and outputs and returns it to the pool.
func (s *scratch) release() {
	s.tp.reset()
	s.matches.reset()
	s.tc.reset()
	s.out.reset()
	scratchPool.Put(s)
}

// nmArena hands out namedMatch slices for bindings and their depth-1
// sequences, whose sizes are known exactly when a match succeeds.
type nmArena struct {
	buf  []namedMatch
	used int
}

func (a *nmArena) alloc(n int) []namedMatch {
	if a.used+n > len(a.buf) {
		a.buf = make([]namedMatch, max(2*len(a.buf), n, 64))
		a.used = 0
	}
	s := a.buf[a.used : a.used+n : a.used+n]
	a.used += n
	return s
}

func (a *nmArena) reset() {
	if len(a.buf) > maxPooled {
		a.buf = nil
	} else {
		clear(a.buf[:a.used])
	}
	a.used = 0
}

// outBuilder assembles the output of one transcription in two passes over
// the right-hand side. The counting pass records how many trees every
// output group gets; the emitting pass then writes each tree once into one
// exactly sized array, and all group records into a second one, so a
// transcription allocates two objects however many groups it produces.
type outBuilder struct {
	counting bool
	// counts[g] is the number of children of the g'th group opened, in
	// opening order; counts[0] is the top level.
	counts []int32
	gstack []int32 // groups being counted
	nDs    int     // upper bound of group records needed
	// Emitting pass.
	trees   []syntax.TokenTree
	ds      []syntax.Delimited
	bump    int32
	nextG   int32
	nextDs  int
	writers []writer
}

type writer struct {
	region []syntax.TokenTree
	i      int
}

// beginCounting starts the counting pass.
func (b *outBuilder) beginCounting() {
	b.counting = true
	b.counts = append(b.counts[:0], 0)
	b.gstack = append(b.gstack[:0], 0)
	b.nDs = 0
}

// useCounts takes the shape of the output from a precomputed count (see
// [staticCounts]) instead of a counting pass.
func (b *outBuilder) useCounts(counts []int32, nDs int) {
	b.counts = append(b.counts[:0], counts...)
	b.nDs = nDs
}

// staticCounts computes what the counting pass records for a right-hand
// side without repetitions, where the output's shape does not depend on
// the match: every bound metavariable gives one tree (a group record is
// reserved for it), an unbound one `$` and its name, `${ignore(..)}`
// nothing and other metavariable expressions one token. ok is false when
// rhs has repetitions.
func staticCounts(rhs []tokenTree) (counts []int32, nDs int, ok bool) {
	counts = []int32{0}
	var walk func(tts []tokenTree, g int) bool
	walk = func(tts []tokenTree, g int) bool {
		for i := range tts {
			tt := &tts[i]
			switch tt.kind {
			case ttRun:
				counts[g] += int32(len(tt.run.toks))
			case ttDelimited:
				counts[g]++
				nDs++
				counts = append(counts, 0)
				if !walk(tt.tts, len(counts)-1) {
					return false
				}
			case ttMetaVar:
				if tt.bind < 0 {
					counts[g] += 2
				} else {
					counts[g]++
					nDs++
				}
			case ttMetaVarExpr:
				if tt.expr.kind != mveIgnore {
					counts[g]++
				}
			default:
				return false
			}
		}
		return true
	}
	if !walk(rhs, 0) {
		return nil, 0, false
	}
	return counts, nDs, true
}

// beginEmitting allocates the output and starts the emitting pass.
func (b *outBuilder) beginEmitting() {
	b.counting = false
	total := 0
	for _, n := range b.counts {
		total += int(n)
	}
	b.trees = nil
	if total > 0 {
		b.trees = make([]syntax.TokenTree, total)
	}
	b.ds = nil
	if b.nDs > 0 {
		b.ds = make([]syntax.Delimited, b.nDs)
	}
	b.bump = b.counts[0]
	b.nextG = 1
	b.nextDs = 0
	b.writers = append(b.writers[:0], writer{region: b.trees[:b.counts[0]]})
}

func (b *outBuilder) push(tt syntax.TokenTree) {
	if b.counting {
		b.counts[b.gstack[len(b.gstack)-1]]++
		return
	}
	w := &b.writers[len(b.writers)-1]
	w.region[w.i] = tt
	w.i++
}

// pushRun emits the tokens of a right-hand side run with their spans
// marked by tc.
func (b *outBuilder) pushRun(r *run, tc *transcriber) {
	if b.counting {
		b.counts[b.gstack[len(b.gstack)-1]] += int32(len(r.toks))
		return
	}
	w := &b.writers[len(b.writers)-1]
	dst := w.region[w.i : w.i+len(r.toks)]
	w.i += len(r.toks)
	if r.uniform {
		copy(dst, r.toks)
		c := tc.marker.mark(base.Span{Ctxt: r.ctxt}).Ctxt
		for i := range dst {
			dst[i].Token.Span.Ctxt = c
		}
		return
	}
	for i := range r.toks {
		dst[i] = syntax.TokenAlone(tc.markToken(r.toks[i].Token))
	}
}

// reserveGroup counts a tree that may be a group with an existing stream
// (pushGroup) or a plain tree (push).
func (b *outBuilder) reserveGroup() {
	b.counts[b.gstack[len(b.gstack)-1]]++
	b.nDs++
}

// pushGroup emits a group whose stream already exists (a fragment's
// tokens in invisible delimiters); counted with reserveGroup.
func (b *outBuilder) pushGroup(d syntax.Delimited) {
	if b.counting {
		b.reserveGroup()
		return
	}
	g := &b.ds[b.nextDs]
	b.nextDs++
	*g = d
	b.push(syntax.TokenTree{Group: g})
}

// openGroup starts a group whose children follow.
func (b *outBuilder) openGroup(dspan syntax.DelimSpan, spacing syntax.DelimSpacing, delim syntax.Delimiter) {
	if b.counting {
		b.counts[b.gstack[len(b.gstack)-1]]++
		b.nDs++
		b.gstack = append(b.gstack, int32(len(b.counts)))
		b.counts = append(b.counts, 0)
		return
	}
	n := b.counts[b.nextG]
	b.nextG++
	region := b.trees[b.bump : b.bump+n : b.bump+n]
	b.bump += n
	g := &b.ds[b.nextDs]
	b.nextDs++
	*g = syntax.Delimited{DSpan: dspan, Spacing: spacing, Delim: delim, Stream: syntax.NewTokenStream(region)}
	b.push(syntax.TokenTree{Group: g})
	b.writers = append(b.writers, writer{region: region})
}

// closeGroup ends the innermost open group.
func (b *outBuilder) closeGroup() {
	if b.counting {
		b.gstack = b.gstack[:len(b.gstack)-1]
		return
	}
	if w := &b.writers[len(b.writers)-1]; w.i != len(w.region) {
		base.Bugf("mbe: transcription emitted %d trees into a group counted %d", w.i, len(w.region))
	}
	b.writers = b.writers[:len(b.writers)-1]
}

// finish returns the emitted top level.
func (b *outBuilder) finish() syntax.TokenStream {
	if w := &b.writers[0]; w.i != len(w.region) {
		base.Bugf("mbe: transcription emitted %d top-level trees, counted %d", w.i, len(w.region))
	}
	if len(b.trees) == 0 {
		return syntax.TokenStream{}
	}
	return syntax.NewTokenStream(b.trees[:b.counts[0]])
}

func (b *outBuilder) reset() {
	clear(b.writers[:cap(b.writers)])
	*b = outBuilder{counts: b.counts[:0], gstack: b.gstack[:0], writers: b.writers[:0]}
}
