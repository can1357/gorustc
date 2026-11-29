package procmacro

import (
	"fmt"
	"math"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/syntax"
)

// flatTree is the server's flat token tree encoding
// (proc_macro_api::legacy_protocol::msg::flat::FlatTree, API version >= 5):
//
//	subtree:    5 u32 per group: open span id, close span id, delimiter kind,
//	            first and one-past-last index into token_tree. Entry 0 is
//	            the root; a child group always has a larger index than its
//	            parent.
//	literal:    4 u32 per literal: span id, text index, kind | hashes<<8,
//	            suffix text index or 0xFFFFFFFF.
//	punct:      3 u32 per punct: span id, char, spacing (1 = joint).
//	ident:      3 u32 per ident: span id, text index, is_raw.
//	token_tree: children of all groups, each `index<<2 | tag` with tag
//	            0 group, 1 literal, 2 punct, 3 ident.
//	text:       strings shared by idents and literals.
//
// A span id indexes the span data table sent alongside the trees: 5 u32
// per span (file id, ast id, range start, range end, syntax context).
type flatTree struct {
	subtree, literal, punct, ident, tokenTree []uint32
	text                                      []string
}

const noText = ^uint32(0)

// Span mapping.
//
// The server models a span as (anchor, text range, syntax context) where
// the anchor is (editioned file id, AST id) and the range is relative to the
// anchor. It never interprets the numbers: it compares anchors for equality,
// does arithmetic on ranges (join = cover for equal anchors, subspan,
// start/end), copies contexts (resolved_at), and calls back into the client
// for everything else. A compiler span is the opaque triple (Lo, Hi, Ctxt)
// in global source-map positions, carried as follows:
//
//   - file id is always 0 (edition bits 0): differing file ids would make
//     the server's cross-anchor join callback assert.
//   - ast id astFileBase+k with range [Lo, Hi): k is a request-local index
//     of the source file containing Lo (0 when no source map is given or the
//     span is dummy). Equal anchors therefore mean "same file", so the
//     server's local join (range cover) only happens within one file, and
//     joins across files reach the client, which answers None like rustc.
//   - the request's call-site span uses ast id astCallSite and range
//     [callSiteBase, callSiteBase+Hi-Lo), i.e. relative to the call site
//     plus a large bias. Subspans and start/end of the call site keep the
//     bias and map back exactly. Tokens the server lexes in
//     `TokenStream::from_str` get the call site's anchor with a range of
//     offsets into the parsed string (below the bias); rustc gives such
//     tokens the call-site span, and so do we.
//   - syntax context: Ctxt verbatim (the server reserves 0xFFFFFFFF).
//
// Spans created with Span::call_site/def_site/mixed_site come back as the
// request's spans; passed-through tokens come back with their own spans.
const (
	astCallSite  = 1
	astFileBase  = 2
	callSiteBase = 1 << 31
)

// spanCodec interns spans into one request's span data table and decodes
// server spans. It is used by one goroutine.
type spanCodec struct {
	callSite base.Span
	sources  *base.SourceMap

	table []uint32
	ids   map[spanKey]uint32

	files    []*base.SourceFile
	fileIdx  map[*base.SourceFile]uint32
	lastFile *base.SourceFile
	lastAst  uint32
}

type spanKey struct {
	sp   base.Span
	call bool
}

func newSpanCodec(callSite base.Span, sources *base.SourceMap) *spanCodec {
	c := &spanCodec{}
	c.reset(callSite, sources)
	return c
}

// reset prepares c for a new request, keeping its allocations.
func (c *spanCodec) reset(callSite base.Span, sources *base.SourceMap) {
	c.callSite, c.sources = callSite, sources
	c.table = c.table[:0]
	if c.ids == nil {
		c.ids = make(map[spanKey]uint32)
	} else {
		clear(c.ids)
	}
	c.files = c.files[:0]
	clear(c.fileIdx)
	c.lastFile, c.lastAst = nil, 0
}

// rawSpan is a span in the server's representation.
type rawSpan struct {
	fileID, astID, start, end, ctx uint32
}

// astFor returns the anchor AST id for a span starting at lo.
func (c *spanCodec) astFor(lo base.Pos) uint32 {
	if c.sources == nil || lo == 0 {
		return astFileBase
	}
	if f := c.lastFile; f != nil && lo >= f.Start && lo <= f.End() {
		return c.lastAst
	}
	f := c.sources.File(lo)
	if f == nil {
		return astFileBase
	}
	idx, ok := c.fileIdx[f]
	if !ok {
		if c.fileIdx == nil {
			c.fileIdx = make(map[*base.SourceFile]uint32)
		}
		c.files = append(c.files, f)
		idx = uint32(len(c.files))
		c.fileIdx[f] = idx
	}
	c.lastFile, c.lastAst = f, astFileBase+idx
	return c.lastAst
}

func checkSpan(sp base.Span) {
	if sp.Hi < sp.Lo {
		base.Bugf("span with Hi < Lo: %+v", sp)
	}
	if sp.Ctxt == math.MaxUint32 {
		base.Bugf("syntax context 0xFFFFFFFF cannot be sent to the proc-macro server")
	}
}

// raw returns the server representation of an ordinary span.
func (c *spanCodec) raw(sp base.Span) rawSpan {
	checkSpan(sp)
	return rawSpan{astID: c.astFor(sp.Lo), start: uint32(sp.Lo), end: uint32(sp.Hi), ctx: uint32(sp.Ctxt)}
}

func (c *spanCodec) intern(k spanKey, r rawSpan) uint32 {
	id := uint32(len(c.table) / 5)
	c.table = append(c.table, r.fileID, r.astID, r.start, r.end, r.ctx)
	c.ids[k] = id
	return id
}

// id returns the table index of an ordinary span.
func (c *spanCodec) id(sp base.Span) uint32 {
	if id, ok := c.ids[spanKey{sp, false}]; ok {
		return id
	}
	return c.intern(spanKey{sp, false}, c.raw(sp))
}

// callSiteID returns the table index of the call-site span.
func (c *spanCodec) callSiteID() uint32 {
	k := spanKey{c.callSite, true}
	if id, ok := c.ids[k]; ok {
		return id
	}
	sp := c.callSite
	checkSpan(sp)
	if uint64(sp.Hi-sp.Lo)+callSiteBase > math.MaxUint32 {
		base.Unsupportedf(sp, "call-site span longer than 2 GiB")
	}
	return c.intern(k, rawSpan{astID: astCallSite, start: callSiteBase, end: callSiteBase + uint32(sp.Hi-sp.Lo), ctx: uint32(sp.Ctxt)})
}

// decode maps a server span back to a compiler span.
func (c *spanCodec) decode(r rawSpan) (base.Span, error) {
	if r.fileID != 0 {
		return base.Span{}, fmt.Errorf("proc-macro server returned a span with unknown file id %#x", r.fileID)
	}
	if r.end < r.start {
		return base.Span{}, fmt.Errorf("proc-macro server returned an inverted span range %d..%d", r.start, r.end)
	}
	switch {
	case r.astID == astCallSite:
		cs := c.callSite
		if r.start < callSiteBase {
			// Lexed by the server's TokenStream::from_str (or a join of
			// such a span): rustc uses the call-site span.
			return cs.WithCtxt(base.SyntaxCtxt(r.ctx)), nil
		}
		lo, hi := r.start-callSiteBase, r.end-callSiteBase
		if hi > uint32(cs.Hi-cs.Lo) {
			return base.Span{}, fmt.Errorf("proc-macro server returned a call-site subspan %d..%d outside the call site", lo, hi)
		}
		return base.Span{Lo: cs.Lo + base.Pos(lo), Hi: cs.Lo + base.Pos(hi), Ctxt: base.SyntaxCtxt(r.ctx)}, nil
	case r.astID >= astFileBase:
		return base.Span{Lo: base.Pos(r.start), Hi: base.Pos(r.end), Ctxt: base.SyntaxCtxt(r.ctx)}, nil
	}
	return base.Span{}, fmt.Errorf("proc-macro server returned a span with unknown anchor %#x", r.astID)
}

// decodePos maps a position (LineColumn sub-request offset) back.
func (c *spanCodec) decodePos(astID, offset uint32) (base.Pos, error) {
	sp, err := c.decode(rawSpan{astID: astID, start: offset, end: offset})
	return sp.Lo, err
}

// isCallSiteEntry reports whether entry id of a server span table is the
// request's call-site span exactly as the client sent it.
func (c *spanCodec) isCallSiteEntry(t []uint32, id uint32) bool {
	cs, ok := c.ids[spanKey{c.callSite, true}]
	if !ok || int(5*id+5) > len(t) {
		return false
	}
	for k := range uint32(5) {
		if t[5*id+k] != c.table[5*cs+k] {
			return false
		}
	}
	return true
}

// decodeTableInto decodes a span data table returned by the server into
// dst (reused).
func (c *spanCodec) decodeTableInto(dst []base.Span, t []uint32) ([]base.Span, error) {
	if len(t)%5 != 0 {
		return nil, fmt.Errorf("proc-macro server returned a span table of length %d", len(t))
	}
	n := len(t) / 5
	if cap(dst) < n {
		dst = make([]base.Span, n)
	}
	dst = dst[:n]
	for i := range dst {
		r := rawSpan{t[5*i], t[5*i+1], t[5*i+2], t[5*i+3], t[5*i+4]}
		sp, err := c.decode(r)
		if err != nil {
			return nil, err
		}
		dst[i] = sp
	}
	return dst, nil
}

// decodeTable decodes a span data table returned by the server.
func (c *spanCodec) decodeTable(t []uint32) ([]base.Span, error) {
	return c.decodeTableInto(nil, t)
}

// flatWriter encodes token streams into a flatTree sharing the codec's
// span table. Its tables are reused from one request to the next.
type flatWriter struct {
	codec   *spanCodec
	strIdx  map[string]uint32
	ft      flatTree
	queue   []queued // queue[i] is the content of subtree i
	scratch []pmLeaf
}

// queued is the content of one group: a token stream, or the body of a doc
// comment's `#[doc = "..."]` attribute.
type queued struct {
	stream syntax.TokenStream
	doc    bool
	data   string
	span   base.Span
}

// reset prepares w for a new tree, keeping its allocations. The string
// table is per tree, as the server expects.
func (w *flatWriter) reset() {
	if w.strIdx == nil {
		w.strIdx = make(map[string]uint32)
	} else {
		clear(w.strIdx)
	}
	w.ft = flatTree{
		subtree: w.ft.subtree[:0], literal: w.ft.literal[:0], punct: w.ft.punct[:0],
		ident: w.ft.ident[:0], tokenTree: w.ft.tokenTree[:0], text: w.ft.text[:0],
	}
	w.queue = w.queue[:0]
}

// encodeStream encodes s as a flat tree whose root is an invisible group
// with the call-site span, as rust-analyzer does for macro inputs. The
// result aliases codec-independent fresh memory.
func encodeStream(codec *spanCodec, s syntax.TokenStream) (flatTree, error) {
	w := flatWriter{codec: codec}
	if err := w.encode(s); err != nil {
		return flatTree{}, err
	}
	return w.ft, nil
}

// encode fills w.ft with the flat encoding of s; w.ft is valid until the
// next encode.
func (w *flatWriter) encode(s syntax.TokenStream) error {
	w.reset()
	cs := w.codec.callSiteID()
	w.ft.subtree = append(w.ft.subtree, cs, cs, delimNone, 0, 0)
	w.queue = append(w.queue, queued{stream: s})
	for i := 0; i < len(w.queue); i++ {
		if err := w.group(i); err != nil {
			return err
		}
	}
	return nil
}

func (w *flatWriter) intern(s string) uint32 {
	if i, ok := w.strIdx[s]; ok {
		return i
	}
	i := uint32(len(w.ft.text))
	w.ft.text = append(w.ft.text, s)
	w.strIdx[s] = i
	return i
}

func (w *flatWriter) group(idx int) error {
	q := w.queue[idx]
	var leaves []pmLeaf
	if q.doc {
		// `doc = "..."`, all with the doc comment's span.
		leaves = append(w.scratch[:0],
			pmLeaf{kind: leafIdent, text: "doc", span: q.span},
			pmLeaf{kind: leafPunct, ch: '=', span: q.span},
			pmLeaf{kind: leafLiteral, litKind: flatLitStr, text: escapeDebug(q.data), span: q.span})
	} else {
		var err error
		leaves, err = appendLeaves(w.scratch[:0], q.stream)
		if err != nil {
			w.scratch = leaves
			return err
		}
	}
	w.scratch = leaves
	first := uint32(len(w.ft.tokenTree))
	w.ft.subtree[5*idx+3] = first
	w.ft.subtree[5*idx+4] = first + uint32(len(leaves))
	for i := range leaves {
		l := &leaves[i]
		var entry uint32
		switch l.kind {
		case leafGroup:
			n := uint32(len(w.queue))
			w.ft.subtree = append(w.ft.subtree, w.codec.id(l.open), w.codec.id(l.close), l.delim, 0, 0)
			w.queue = append(w.queue, queued{stream: l.stream, doc: l.doc, data: l.text, span: l.open})
			entry = n << 2
		case leafLiteral:
			n := uint32(len(w.ft.literal) / 4)
			suffix := noText
			if l.suffix != "" {
				suffix = w.intern(l.suffix)
			}
			w.ft.literal = append(w.ft.literal, w.codec.id(l.span), w.intern(l.text), l.litKind, suffix)
			entry = n<<2 | uint32(leafLiteral)
		case leafPunct:
			n := uint32(len(w.ft.punct) / 3)
			joint := uint32(0)
			if l.joint {
				joint = 1
			}
			w.ft.punct = append(w.ft.punct, w.codec.id(l.span), uint32(l.ch), joint)
			entry = n<<2 | uint32(leafPunct)
		case leafIdent:
			n := uint32(len(w.ft.ident) / 3)
			raw := uint32(0)
			if l.raw {
				raw = 1
			}
			w.ft.ident = append(w.ft.ident, w.codec.id(l.span), w.intern(l.text), raw)
			entry = n<<2 | uint32(leafIdent)
		}
		w.ft.tokenTree = append(w.ft.tokenTree, entry)
	}
	return nil
}

// decodeStream converts a flat tree returned by the server into a token
// stream, re-gluing punctuation as rustc does for proc-macro output
// (ToInternal followed by `ts_concat_trees`' gluing). All token trees and
// groups of the result are carved from two allocations.
//
// The server encodes an output consisting of exactly one group as that
// group at the root, and any other output under an invisible root with the
// call-site span. A visible root delimiter is therefore always a group; an
// invisible root is a group only if its span is not the call site
// (rootSpanIsCallSite false), e.g. a `$x:expr` group passed through. A
// `Group::new(Delimiter::None, ..)` returned alone keeps the call-site span
// and cannot be told apart from the root; its contents are returned.
func decodeStream(ft *flatTree, spans []base.Span, rootSpanIsCallSite func(id uint32) bool) (syntax.TokenStream, error) {
	var sc decodeScratch
	return sc.decodeStream(ft, spans, rootSpanIsCallSite)
}

// decodeScratch holds decodeStream's temporary tables, reused across
// calls.
type decodeScratch struct {
	streams []syntax.TokenStream
	used    []bool
}

func (sc *decodeScratch) decodeStream(ft *flatTree, spans []base.Span, rootSpanIsCallSite func(id uint32) bool) (syntax.TokenStream, error) {
	if len(ft.subtree)%5 != 0 || len(ft.literal)%4 != 0 || len(ft.punct)%3 != 0 || len(ft.ident)%3 != 0 {
		return syntax.TokenStream{}, fmt.Errorf("proc-macro server returned a malformed flat tree")
	}
	n := len(ft.subtree) / 5
	if n == 0 {
		return syntax.TokenStream{}, fmt.Errorf("proc-macro server returned a flat tree without root")
	}
	d := flatDecoder{ft: ft, spans: spans}
	// Every entry yields at most one tree, except negative number literals
	// (two); the root may become a group (one more).
	d.arena = make([]syntax.TokenTree, 0, len(ft.tokenTree)+len(ft.literal)/4+1)
	d.groups = make([]syntax.Delimited, n)
	if cap(sc.streams) < n {
		sc.streams = make([]syntax.TokenStream, n)
		sc.used = make([]bool, n)
	}
	streams, used := sc.streams[:n], sc.used[:n]
	clear(streams)
	clear(used)
	for i := n - 1; i >= 0; i-- {
		lo, hi := ft.subtree[5*i+3], ft.subtree[5*i+4]
		if lo > hi || int(hi) > len(ft.tokenTree) {
			return syntax.TokenStream{}, fmt.Errorf("proc-macro server returned a group with children %d..%d", lo, hi)
		}
		start := len(d.arena)
		for _, e := range ft.tokenTree[lo:hi] {
			idx := int(e >> 2)
			if leafKind(e&3) == leafGroup {
				if idx <= i || idx >= n || used[idx] {
					return syntax.TokenStream{}, fmt.Errorf("proc-macro server returned an invalid group reference %d in group %d", idx, i)
				}
				used[idx] = true
				tt, err := d.groupTree(idx, streams[idx])
				if err != nil {
					return syntax.TokenStream{}, err
				}
				streams[idx] = syntax.TokenStream{}
				d.arena = append(d.arena, tt)
				continue
			}
			if err := d.leaf(start, leafKind(e&3), idx); err != nil {
				return syntax.TokenStream{}, err
			}
		}
		streams[i] = syntax.NewTokenStream(d.arena[start:len(d.arena):len(d.arena)])
	}
	if ft.subtree[2] == delimNone && rootSpanIsCallSite(ft.subtree[0]) {
		return streams[0], nil
	}
	tt, err := d.groupTree(0, streams[0])
	if err != nil {
		return syntax.TokenStream{}, err
	}
	d.arena = append(d.arena, tt)
	return syntax.NewTokenStream(d.arena[len(d.arena)-1:]), nil
}

type flatDecoder struct {
	ft     *flatTree
	spans  []base.Span
	arena  []syntax.TokenTree
	groups []syntax.Delimited
}

func (d *flatDecoder) span(id uint32) (base.Span, error) {
	if int(id) >= len(d.spans) {
		return base.Span{}, fmt.Errorf("proc-macro server returned span id %d outside the span table (%d entries)", id, len(d.spans))
	}
	return d.spans[id], nil
}

func (d *flatDecoder) text(id uint32) (string, error) {
	if int(id) >= len(d.ft.text) {
		return "", fmt.Errorf("proc-macro server returned text id %d outside the text table", id)
	}
	return d.ft.text[id], nil
}

// push appends tt to the group starting at start, gluing it onto the
// previous token when that one is joint (TokenStreamBuilder.PushWithGluing).
func (d *flatDecoder) push(start int, tt syntax.TokenTree) {
	if n := len(d.arena); n > start {
		last := &d.arena[n-1]
		if last.Group == nil && last.Spacing != syntax.SpacingAlone {
			if g, ok := last.Token.Glue(tt.Token); ok {
				*last = syntax.TokenTree{Token: g, Spacing: tt.Spacing}
				return
			}
		}
	}
	d.arena = append(d.arena, tt)
}

// leaf appends the compiler tokens for one proc_macro leaf (ToInternal).
func (d *flatDecoder) leaf(start int, kind leafKind, idx int) error {
	ft := d.ft
	switch kind {
	case leafLiteral:
		if 4*idx+3 >= len(ft.literal) {
			return fmt.Errorf("proc-macro server returned literal index %d out of range", idx)
		}
		r := ft.literal[4*idx : 4*idx+4]
		sp, err := d.span(r[0])
		if err != nil {
			return err
		}
		sym, err := d.text(r[1])
		if err != nil {
			return err
		}
		suffix := ""
		if r[3] != noText {
			if suffix, err = d.text(r[3]); err != nil {
				return err
			}
		}
		lk, nh, ok := flatToLitKind(r[2])
		if !ok {
			return fmt.Errorf("proc macro produced a literal of invalid kind %d (%q)", r[2], sym)
		}
		if (lk == syntax.LitInteger || lk == syntax.LitFloat) && len(sym) > 0 && sym[0] == '-' {
			// A negative number literal becomes `-` (joint-hidden) and the
			// literal, both with the literal's span.
			d.push(start, syntax.TokenJointHidden(syntax.NewToken(syntax.TokMinus, sp)))
			sym = sym[1:]
		}
		if len(suffix) > 255 {
			return unsupportedf(sp, "literal suffix longer than 255 bytes")
		}
		d.push(start, syntax.TokenAlone(syntax.NewLitToken(syntax.Lit{Kind: lk, N: nh, Symbol: sym, Suffix: suffix}, sp)))
	case leafPunct:
		if 3*idx+2 >= len(ft.punct) {
			return fmt.Errorf("proc-macro server returned punct index %d out of range", idx)
		}
		r := ft.punct[3*idx : 3*idx+3]
		if !isPunctChar(r[1]) || r[2] > 1 {
			return fmt.Errorf("proc-macro server returned an invalid punct %d/%d", r[1], r[2])
		}
		sp, err := d.span(r[0])
		if err != nil {
			return err
		}
		spacing := syntax.SpacingAlone
		if r[2] == 1 {
			spacing = syntax.SpacingJoint
		}
		d.push(start, syntax.TokenTree{Token: syntax.NewToken(punctKinds[r[1]], sp), Spacing: spacing})
	case leafIdent:
		if 3*idx+2 >= len(ft.ident) {
			return fmt.Errorf("proc-macro server returned ident index %d out of range", idx)
		}
		r := ft.ident[3*idx : 3*idx+3]
		sp, err := d.span(r[0])
		if err != nil {
			return err
		}
		name, err := d.text(r[1])
		if err != nil {
			return err
		}
		k := syntax.IdentNormal
		if r[2] == 1 {
			k = syntax.IdentRaw
		}
		d.push(start, syntax.TokenAlone(syntax.NewIdentToken(name, k, sp)))
	}
	return nil
}

// groupTree builds the delimited tree for subtree idx (ToInternal for
// Group: delimiter spacing is always Alone, `Delimiter::None` becomes an
// invisible delimiter of proc-macro origin).
func (d *flatDecoder) groupTree(idx int, stream syntax.TokenStream) (syntax.TokenTree, error) {
	r := d.ft.subtree[5*idx : 5*idx+5]
	open, err := d.span(r[0])
	if err != nil {
		return syntax.TokenTree{}, err
	}
	close, err := d.span(r[1])
	if err != nil {
		return syntax.TokenTree{}, err
	}
	var delim syntax.Delimiter
	switch r[2] {
	case delimNone:
		delim = syntax.Delimiter{Kind: syntax.DelimInvisible, Origin: syntax.InvisibleOrigin{ProcMacro: true}}
	case delimParen:
		delim = syntax.Paren
	case delimBrace:
		delim = syntax.Brace
	case delimBracket:
		delim = syntax.Bracket
	default:
		return syntax.TokenTree{}, fmt.Errorf("proc-macro server returned delimiter kind %d", r[2])
	}
	g := &d.groups[idx]
	*g = syntax.Delimited{DSpan: syntax.DelimSpan{Open: open, Close: close}, Delim: delim, Stream: stream}
	return syntax.TokenTree{Group: g}, nil
}
