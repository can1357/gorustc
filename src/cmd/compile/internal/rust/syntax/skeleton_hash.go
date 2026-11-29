package syntax

import (
	"crypto/sha256"
	"encoding/binary"
	"hash"
	"slices"

	"cmd/compile/internal/rust/base"
)

// Skeleton and body hashes of a skeleton-parsed file (frontend-design
// §2.C, F2d). An edit confined to lazy bodies leaves the skeleton hash
// unchanged and changes exactly the edited bodies' hashes.
//
// Positions are hashed relative to anchors, so that a body edit that
// changes the body's length moves no other hashed position. The anchors of
// a file are the start offset of every item (at any nesting: module
// members, assoc items, foreign items, items in eager bodies) and the end
// offset of every lazy body; offsets are relative to the file start.
// A skeleton token is hashed with its offset from the most recent anchor;
// a body token with its offset from the body start. Hygiene contexts are
// never hashed (a skeleton parse sees only source tokens).

// BodyOwner is the item owning a lazy body; exactly one field is set.
type BodyOwner struct {
	Item    *Item
	Assoc   *AssocItem
	Foreign *ForeignItem
}

// BodyHash identifies one lazy body of a file.
type BodyHash struct {
	// Ordinal is the body's index among the file's lazy bodies in source
	// order.
	Ordinal int
	// Owner is the item whose fn body or initializer this is.
	Owner BodyOwner
	Lazy  *LazyBody
	// Anchor is the index (in the file's anchor list) of the anchor the
	// body follows.
	Anchor int
	// Lo and Hi are the body's byte range relative to the file start.
	Lo, Hi uint32
	// Hash covers the body's tokens with their offsets from the body
	// start.
	Hash [16]byte
}

// skeleton is the anchor and lazy-body analysis of one file.
type skeleton struct {
	f       *base.SourceFile
	anchors []uint32 // sorted, distinct
	bodies  []BodyHash
}

func (s *skeleton) off(p base.Pos) uint32 {
	if p < s.f.Start || p > s.f.Start+base.Pos(len(s.f.Src)) {
		base.Bugf("skeleton hash: position %d outside file %s", p, s.f.Path)
	}
	return uint32(p - s.f.Start)
}

type skeletonCollector struct {
	DefaultVisitor
	s *skeleton
}

func (c *skeletonCollector) owner(o BodyOwner, sp base.Span, kind any) {
	c.s.anchors = append(c.s.anchors, c.s.off(sp.Lo))
	var lb *LazyBody
	switch k := kind.(type) {
	case *Fn:
		lb = k.Lazy
	case *ConstItem:
		lb = k.Lazy
	case *StaticItem:
		lb = k.Lazy
	}
	if lb != nil {
		hi := c.s.off(lb.Span.Hi)
		c.s.anchors = append(c.s.anchors, hi)
		c.s.bodies = append(c.s.bodies, BodyHash{Owner: o, Lazy: lb, Lo: c.s.off(lb.Span.Lo), Hi: hi})
	}
}

func (c *skeletonCollector) VisitItem(v Visitor, it *Item) {
	c.owner(BodyOwner{Item: it}, it.Span, it.Kind)
	WalkItem(v, it)
}

func (c *skeletonCollector) VisitAssocItem(v Visitor, it *AssocItem, ctxt AssocCtxt) {
	c.owner(BodyOwner{Assoc: it}, it.Span, it.Kind)
	WalkAssocItem(v, it, ctxt)
}

func (c *skeletonCollector) VisitForeignItem(v Visitor, it *ForeignItem) {
	c.owner(BodyOwner{Foreign: it}, it.Span, it.Kind)
	WalkForeignItem(v, it)
}

func analyzeSkeleton(c *Crate, f *base.SourceFile) *skeleton {
	s := &skeleton{f: f}
	WalkCrate(&skeletonCollector{s: s}, c)
	slices.Sort(s.anchors)
	s.anchors = slices.Compact(s.anchors)
	slices.SortFunc(s.bodies, func(a, b BodyHash) int { return int(a.Lo) - int(b.Lo) })
	for i := range s.bodies {
		b := &s.bodies[i]
		if i > 0 && b.Lo < s.bodies[i-1].Hi {
			base.Bugf("skeleton hash: overlapping lazy bodies in %s", f.Path)
		}
		b.Ordinal = i
		b.Anchor = s.anchorIndex(b.Lo)
	}
	return s
}

// anchorIndex returns the index of the last anchor at or before off, or
// -1 (the file start) if there is none.
func (s *skeleton) anchorIndex(off uint32) int {
	i, found := slices.BinarySearch(s.anchors, off)
	if found {
		return i
	}
	return i - 1
}

// tokenHasher feeds token trees to a hash.
type tokenHasher struct {
	h   hash.Hash
	buf []byte
	// rel maps a position to the hashed offset.
	rel func(base.Pos) uint32
	// skip, if set, reports a lazy body starting at a position: the hasher
	// then writes a marker and skips the trees up to the body's end.
	skip func(base.Pos) *LazyBody
}

func (t *tokenHasher) flush() {
	if len(t.buf) >= 4096 {
		t.h.Write(t.buf)
		t.buf = t.buf[:0]
	}
}

func (t *tokenHasher) span(sp base.Span) {
	t.buf = binary.AppendUvarint(t.buf, uint64(t.rel(sp.Lo)))
	t.buf = binary.AppendUvarint(t.buf, uint64(sp.Hi-sp.Lo))
}

func (t *tokenHasher) str(s string) {
	t.buf = binary.AppendUvarint(t.buf, uint64(len(s)))
	t.buf = append(t.buf, s...)
}

const (
	hashTagToken = iota + 1
	hashTagGroup
	hashTagGroupEnd
	hashTagLazy
	hashTagAttrs
	hashTagItem
)

func (t *tokenHasher) stream(ts TokenStream) {
	trees := ts.trees
	for i := 0; i < len(trees); i++ {
		tt := &trees[i]
		if t.skip != nil {
			if lb := t.skip(tt.Span().Lo); lb != nil {
				t.buf = append(t.buf, hashTagLazy)
				if lb.Group != nil {
					t.buf = append(t.buf, 1)
				} else {
					t.buf = append(t.buf, 0)
				}
				t.buf = append(t.buf, byte(lb.Prescan.Class))
				t.buf = binary.AppendUvarint(t.buf, uint64(lb.Prescan.Reasons))
				for i+1 < len(trees) && trees[i+1].Span().Lo < lb.Span.Hi {
					i++
				}
				continue
			}
		}
		if g := tt.Group; g != nil {
			t.buf = append(t.buf, hashTagGroup)
			var w [3]byte
			d := NewInvisibleToken(true, g.Delim.Origin, base.Span{})
			w[0], w[1], w[2] = d.a, d.b, d.c
			t.buf = append(t.buf, byte(g.Delim.Kind), w[0], w[1], w[2], byte(g.Spacing.Open), byte(g.Spacing.Close))
			t.span(g.DSpan.Open)
			t.stream(g.Stream)
			t.buf = append(t.buf, hashTagGroupEnd)
			t.span(g.DSpan.Close)
			t.flush()
			continue
		}
		tok := tt.Token
		t.buf = append(t.buf, hashTagToken, byte(tok.Kind), byte(tt.Spacing), tok.a, tok.b, tok.c)
		t.span(tok.Span)
		switch tok.Kind {
		case TokIdent, TokLifetime, TokLiteral, TokDocComment:
			t.str(tok.str())
		}
		if tok.IsInterpolated() {
			t.span(tok.UninterpolatedSpan())
		}
		t.flush()
	}
}

func (t *tokenHasher) sum() [16]byte {
	t.h.Write(t.buf)
	var out [16]byte
	copy(out[:], t.h.Sum(nil))
	return out
}

// SkeletonHash returns the skeleton hash of a file parsed with
// [ParseFileSkeleton] and the file's anchors (offsets from the file
// start, increasing). It covers every token of the file outside lazy
// bodies (the crate's inner attributes and its items) with its offset from
// the most recent anchor; each lazy body contributes its kind and prescan
// class and reasons, not its tokens or length.
func SkeletonHash(c *Crate, f *base.SourceFile) ([16]byte, []uint32) {
	s := analyzeSkeleton(c, f)
	return s.hash(c), s.anchors
}

func (s *skeleton) hash(c *Crate) [16]byte {
	next, matched := 0, 0
	t := tokenHasher{h: sha256.New(), buf: make([]byte, 0, 4096)}
	t.rel = func(p base.Pos) uint32 {
		off := s.off(p)
		if i := s.anchorIndex(off); i >= 0 {
			return off - s.anchors[i]
		}
		return off
	}
	t.skip = func(p base.Pos) *LazyBody {
		off := s.off(p)
		for next < len(s.bodies) && s.bodies[next].Lo < off {
			next++
		}
		if next < len(s.bodies) && s.bodies[next].Lo == off {
			next++
			matched++
			return s.bodies[next-1].Lazy
		}
		return nil
	}
	t.buf = append(t.buf, hashTagAttrs)
	t.buf = binary.AppendUvarint(t.buf, uint64(len(c.Attrs)))
	for _, a := range c.Attrs {
		t.stream(a.AttrTokens())
	}
	for _, it := range c.Items {
		if it.Tokens.IsEmpty() {
			base.Bugf("skeleton hash: item without tokens at %s", s.f.Path)
		}
		t.buf = append(t.buf, hashTagItem)
		t.stream(it.Tokens)
	}
	if matched != len(s.bodies) {
		base.Bugf("skeleton hash: %d of %d lazy bodies not found in the item tokens of %s", len(s.bodies)-matched, len(s.bodies), s.f.Path)
	}
	return t.sum()
}

// BodyHashes returns the lazy bodies of a file parsed with
// [ParseFileSkeleton] in source order, each with its token hash (tokens
// with their offsets from the body start).
func BodyHashes(c *Crate, f *base.SourceFile) []BodyHash {
	s := analyzeSkeleton(c, f)
	for i := range s.bodies {
		b := &s.bodies[i]
		t := tokenHasher{h: sha256.New(), buf: make([]byte, 0, 1024)}
		lo := b.Lazy.Span.Lo
		t.rel = func(p base.Pos) uint32 {
			if p < lo {
				base.Bugf("body hash: token before the body start in %s", f.Path)
			}
			return uint32(p - lo)
		}
		if b.Lazy.Group == nil {
			t.buf = append(t.buf, 0)
		} else {
			t.buf = append(t.buf, 1)
		}
		t.stream(b.Lazy.Tokens)
		b.Hash = t.sum()
	}
	return s.bodies
}
