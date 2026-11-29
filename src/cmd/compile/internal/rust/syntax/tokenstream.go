package syntax

import (
	"strings"

	"cmd/compile/internal/rust/base"
)

// Spacing says whether a token can join with the following token
// (rustc_ast::tokenstream::Spacing). Token streams lexed from source use
// Alone before whitespace, comments and EOF, Joint before punctuation, and
// JointHidden before anything else.
type Spacing uint8

const (
	SpacingAlone Spacing = iota
	SpacingJoint
	SpacingJointHidden
)

// DelimSpan holds the spans of the opening and closing delimiter of a group.
type DelimSpan struct {
	Open, Close base.Span
}

// DelimSpanFromSingle uses sp for both delimiters.
func DelimSpanFromSingle(sp base.Span) DelimSpan { return DelimSpan{sp, sp} }

// Entire returns the span from the opening to the closing delimiter.
func (d DelimSpan) Entire() base.Span {
	s := d.Open
	s.Hi = d.Close.Hi
	return s
}

// DelimSpacing holds the spacing of the opening and closing delimiter.
type DelimSpacing struct {
	Open, Close Spacing
}

// Delimited is the payload of a delimited [TokenTree].
type Delimited struct {
	DSpan   DelimSpan
	Spacing DelimSpacing
	Delim   Delimiter
	Stream  TokenStream
}

// TokenTree is a single token or a delimited group of token trees. A token
// tree never holds a delimiter token: delimiters are implied by Group.
type TokenTree struct {
	// Token and Spacing describe a token tree when Group is nil.
	Token   Token
	Spacing Spacing
	// Group is non-nil for a delimited group.
	Group *Delimited
}

// TokenAlone returns a token tree with Alone spacing.
func TokenAlone(t Token) TokenTree { return TokenTree{Token: t, Spacing: SpacingAlone} }

// TokenJoint returns a token tree with Joint spacing.
func TokenJoint(t Token) TokenTree { return TokenTree{Token: t, Spacing: SpacingJoint} }

// TokenJointHidden returns a token tree with JointHidden spacing.
func TokenJointHidden(t Token) TokenTree { return TokenTree{Token: t, Spacing: SpacingJointHidden} }

// NewDelimitedTree returns a delimited token tree.
func NewDelimitedTree(dspan DelimSpan, spacing DelimSpacing, delim Delimiter, stream TokenStream) TokenTree {
	return TokenTree{Group: &Delimited{DSpan: dspan, Spacing: spacing, Delim: delim, Stream: stream}}
}

// IsToken reports whether tt is a single token.
func (tt *TokenTree) IsToken() bool { return tt.Group == nil }

// Span returns the token's span or the whole group's span.
func (tt *TokenTree) Span() base.Span {
	if tt.Group != nil {
		return tt.Group.DSpan.Entire()
	}
	return tt.Token.Span
}

// EqUnspanned compares token trees ignoring spans and spacing.
func (tt *TokenTree) EqUnspanned(o *TokenTree) bool {
	if (tt.Group == nil) != (o.Group == nil) {
		return false
	}
	if tt.Group == nil {
		return tt.Token.SameKind(o.Token)
	}
	return tt.Group.Delim == o.Group.Delim && tt.Group.Stream.EqUnspanned(o.Group.Stream)
}

// TokenStream is an immutable sequence of token trees. Sub-slicing is
// O(1) and shares storage; streams are built with [TokenStreamBuilder] or
// [NewTokenStream]. The zero value is the empty stream.
type TokenStream struct {
	trees []TokenTree
}

// NewTokenStream returns a stream over trees. The caller must not modify
// trees afterwards.
func NewTokenStream(trees []TokenTree) TokenStream {
	return TokenStream{trees: trees[:len(trees):len(trees)]}
}

// TokenStreamAlone returns a stream holding one token with Alone spacing.
func TokenStreamAlone(t Token) TokenStream {
	return TokenStream{trees: []TokenTree{TokenAlone(t)}}
}

// Len returns the number of token trees.
func (s TokenStream) Len() int { return len(s.trees) }

// IsEmpty reports whether s has no token trees.
func (s TokenStream) IsEmpty() bool { return len(s.trees) == 0 }

// Get returns the i'th token tree. The result must not be modified.
func (s TokenStream) Get(i int) *TokenTree { return &s.trees[i] }

// Trees returns the token trees. The result must not be modified.
func (s TokenStream) Trees() []TokenTree { return s.trees }

// Slice returns the token trees [i, j) in O(1).
func (s TokenStream) Slice(i, j int) TokenStream { return TokenStream{trees: s.trees[i:j:j]} }

// Span returns the span from the first to the last token tree, or the
// dummy span for an empty stream.
func (s TokenStream) Span() base.Span {
	if len(s.trees) == 0 {
		return base.Span{}
	}
	return s.trees[0].Span().To(s.trees[len(s.trees)-1].Span())
}

// EqUnspanned compares streams ignoring spans and spacing.
func (s TokenStream) EqUnspanned(o TokenStream) bool {
	if len(s.trees) != len(o.trees) {
		return false
	}
	for i := range s.trees {
		if !s.trees[i].EqUnspanned(&o.trees[i]) {
			return false
		}
	}
	return true
}

// String renders the stream as rustc's `tts_to_string`, treating every
// identifier as being in edition 2024. It is meant for debugging; use
// [TTsToString] with the real editions for observable output.
func (s TokenStream) String() string {
	return TTsToString(s, func(base.Span) base.Edition { return base.Edition2024 })
}

// Concat returns the concatenation of streams without gluing.
func Concat(streams ...TokenStream) TokenStream {
	n := 0
	var only TokenStream
	nonEmpty := 0
	for _, s := range streams {
		if len(s.trees) > 0 {
			nonEmpty++
			only = s
		}
		n += len(s.trees)
	}
	if nonEmpty <= 1 {
		return only
	}
	trees := make([]TokenTree, 0, n)
	for _, s := range streams {
		trees = append(trees, s.trees...)
	}
	return TokenStream{trees: trees}
}

// TokenStreamBuilder accumulates token trees into a [TokenStream].
type TokenStreamBuilder struct {
	trees []TokenTree
}

// Push appends a token tree.
func (b *TokenStreamBuilder) Push(tt TokenTree) { b.trees = append(b.trees, tt) }

// PushToken appends a token with the given spacing.
func (b *TokenStreamBuilder) PushToken(t Token, sp Spacing) {
	b.trees = append(b.trees, TokenTree{Token: t, Spacing: sp})
}

// PushStream appends all token trees of s.
func (b *TokenStreamBuilder) PushStream(s TokenStream) { b.trees = append(b.trees, s.trees...) }

// tryGlueToLast glues tt onto the last token if that token is joint and
// the two form a compound token.
func (b *TokenStreamBuilder) tryGlueToLast(tt *TokenTree) bool {
	n := len(b.trees)
	if n == 0 || tt.Group != nil {
		return false
	}
	last := &b.trees[n-1]
	if last.Group != nil || last.Spacing == SpacingAlone {
		return false
	}
	g, ok := last.Token.Glue(tt.Token)
	if !ok {
		return false
	}
	*last = TokenTree{Token: g, Spacing: tt.Spacing}
	return true
}

// PushWithGluing appends tt, gluing it onto the previous token when
// possible (rustc's `push_tree_with_gluing`, used for proc macro output).
func (b *TokenStreamBuilder) PushWithGluing(tt TokenTree) {
	if !b.tryGlueToLast(&tt) {
		b.trees = append(b.trees, tt)
	}
}

// PushStreamWithGluing appends s, gluing only its first token tree onto the
// previous token when possible.
func (b *TokenStreamBuilder) PushStreamWithGluing(s TokenStream) {
	if len(s.trees) > 0 && b.tryGlueToLast(&s.trees[0]) {
		b.trees = append(b.trees, s.trees[1:]...)
		return
	}
	b.trees = append(b.trees, s.trees...)
}

// Len returns the number of token trees pushed so far.
func (b *TokenStreamBuilder) Len() int { return len(b.trees) }

// Build returns the accumulated stream. The builder is reset.
func (b *TokenStreamBuilder) Build() TokenStream {
	s := NewTokenStream(b.trees)
	b.trees = nil
	return s
}

// DesugarDocComments replaces doc comment tokens (recursively) by the
// equivalent `#[doc = r"..."]` attribute tokens, as rustc does before
// handing token streams to declarative macros' matchers and proc macros.
// It returns s itself when nothing changes.
func (s TokenStream) DesugarDocComments() TokenStream {
	out, changed := desugarInner(s)
	if !changed {
		return s
	}
	return out
}

func desugarInner(s TokenStream) (TokenStream, bool) {
	var b []TokenTree
	for i := range s.trees {
		tt := &s.trees[i]
		switch {
		case tt.Group == nil && tt.Token.Kind == TokDocComment:
			if b == nil {
				b = append(make([]TokenTree, 0, len(s.trees)+4), s.trees[:i]...)
			}
			_, style, data := tt.Token.DocComment()
			b = append(b, desugaredDocTTs(style, data, tt.Token.Span)...)
		case tt.Group != nil:
			inner, changed := desugarInner(tt.Group.Stream)
			if changed {
				if b == nil {
					b = append(make([]TokenTree, 0, len(s.trees)), s.trees[:i]...)
				}
				g := *tt.Group
				g.Stream = inner
				b = append(b, TokenTree{Group: &g})
			} else if b != nil {
				b = append(b, *tt)
			}
		default:
			if b != nil {
				b = append(b, *tt)
			}
		}
	}
	if b == nil {
		return s, false
	}
	return TokenStream{trees: b}, true
}

func desugaredDocTTs(style AttrStyle, data string, span base.Span) []TokenTree {
	// Minimum number of `#` needed to wrap data in a raw string.
	numHashes, count := 0, 0
	for _, ch := range data {
		switch {
		case ch == '"':
			count = 1
		case ch == '#' && count > 0:
			count++
		default:
			count = 0
		}
		numHashes = max(numHashes, count)
	}
	body := NewDelimitedTree(DelimSpanFromSingle(span),
		DelimSpacing{SpacingJointHidden, SpacingAlone}, Bracket,
		NewTokenStream([]TokenTree{
			TokenAlone(NewIdentToken("doc", IdentNormal, span)),
			TokenAlone(NewToken(TokEq, span)),
			TokenAlone(NewLitToken(Lit{Kind: LitStrRaw, N: uint8(numHashes), Symbol: data}, span)),
		}))
	if numHashes > 255 {
		base.Unsupportedf(span, "doc comment needs more than 255 `#` to be desugared")
	}
	if style == AttrInner {
		return []TokenTree{
			TokenJoint(NewToken(TokPound, span)),
			TokenJointHidden(NewToken(TokBang, span)),
			body,
		}
	}
	return []TokenTree{TokenJointHidden(NewToken(TokPound, span)), body}
}

// TreeCursor iterates over the token trees of one stream without
// descending into groups. It is a value type: copying it saves the
// position. This is the iterator macro matchers and attribute parsing use.
type TreeCursor struct {
	stream TokenStream
	next   int
}

// NewTreeCursor returns a cursor at the start of s.
func NewTreeCursor(s TokenStream) TreeCursor { return TreeCursor{stream: s} }

// Peek returns the next token tree without advancing, or nil at the end.
func (c *TreeCursor) Peek() *TokenTree {
	if c.next < len(c.stream.trees) {
		return &c.stream.trees[c.next]
	}
	return nil
}

// LookAhead returns the token tree n positions ahead (LookAhead(0) ==
// Peek()), or nil past the end.
func (c *TreeCursor) LookAhead(n int) *TokenTree {
	if i := c.next + n; i < len(c.stream.trees) {
		return &c.stream.trees[i]
	}
	return nil
}

// Next returns the next token tree and advances, or nil at the end.
func (c *TreeCursor) Next() *TokenTree {
	if c.next < len(c.stream.trees) {
		c.next++
		return &c.stream.trees[c.next-1]
	}
	return nil
}

// Index returns the index of the next token tree.
func (c *TreeCursor) Index() int { return c.next }

// Rest returns the not yet consumed token trees.
func (c *TreeCursor) Rest() TokenStream { return c.stream.Slice(c.next, len(c.stream.trees)) }

// AtEnd reports whether all token trees were consumed.
func (c *TreeCursor) AtEnd() bool { return c.next >= len(c.stream.trees) }

type cursorFrame struct {
	stream TokenStream
	next   int // index of the next token tree in stream
}

// TokenCursor produces the tokens of a token stream as a flat sequence,
// descending into groups and emitting their delimiters (except skipped
// proc-macro invisible delimiters), as the parser consumes them
// (rustc_ast::tokenstream::TokenCursor).
//
// Use [TokenCursor.Clone] to save a position; plain copies share the
// frame stack.
type TokenCursor struct {
	curr  cursorFrame
	stack []cursorFrame // enclosing frames; next points one past the group
	last  lastTokKind   // what NextAndBump returned last
}

type lastTokKind uint8

const (
	lastNone lastTokKind = iota
	lastPlain
	lastOpen
	lastClose
	lastEOF
)

// NewTokenCursor returns a cursor at the start of s.
func NewTokenCursor(s TokenStream) *TokenCursor { return &TokenCursor{curr: cursorFrame{stream: s}} }

// Clone returns an independent copy of the cursor.
func (c *TokenCursor) Clone() *TokenCursor {
	d := &TokenCursor{curr: c.curr, last: c.last}
	if len(c.stack) > 0 {
		d.stack = append([]cursorFrame(nil), c.stack...)
	}
	return d
}

// NextAndBump returns the next token with its spacing and advances. At the
// end of the outermost stream it returns EOF (with a dummy span).
func (c *TokenCursor) NextAndBump() (Token, Spacing) {
	for {
		if c.curr.next < len(c.curr.stream.trees) {
			tt := &c.curr.stream.trees[c.curr.next]
			c.curr.next++
			if tt.Group == nil {
				c.last = lastPlain
				return tt.Token, tt.Spacing
			}
			g := tt.Group
			c.stack = append(c.stack, c.curr)
			c.curr = cursorFrame{stream: g.Stream}
			if !g.Delim.Skip() {
				c.last = lastOpen
				return g.Delim.OpenToken(g.DSpan.Open), g.Spacing.Open
			}
			continue
		}
		if n := len(c.stack); n > 0 {
			parent := c.stack[n-1]
			c.stack = c.stack[:n-1]
			g := parent.stream.trees[parent.next-1].Group
			c.curr = parent
			if !g.Delim.Skip() {
				c.last = lastClose
				return g.Delim.CloseToken(g.DSpan.Close), g.Spacing.Close
			}
			continue
		}
		c.last = lastEOF
		return Token{Kind: TokEOF}, SpacingAlone
	}
}

// LookAhead returns the token tree n (>= 1) positions ahead in the current
// stream (LookAhead(1) is the next one), never looking outside it. It
// returns nil past the end.
func (c *TokenCursor) LookAhead(n int) *TokenTree {
	if n < 1 {
		base.Bugf("TokenCursor.LookAhead(%d)", n)
	}
	if i := c.curr.next + n - 1; i < len(c.curr.stream.trees) {
		return &c.curr.stream.trees[i]
	}
	return nil
}

// LookAheadPastCloseDelim returns the token tree after the close delimiter
// of the enclosing group, or nil. It panics outside a group.
func (c *TokenCursor) LookAheadPastCloseDelim() *TokenTree {
	p := &c.stack[len(c.stack)-1]
	if p.next < len(p.stream.trees) {
		return &p.stream.trees[p.next]
	}
	return nil
}

// EnclosingDelim returns the group the cursor is currently inside. It
// panics outside a group.
func (c *TokenCursor) EnclosingDelim() *TokenTree {
	p := &c.stack[len(c.stack)-1]
	return &p.stream.trees[p.next-1]
}

// ParentDelim returns the delimiter and spans of the enclosing group.
func (c *TokenCursor) ParentDelim() (Delimiter, DelimSpan, bool) {
	if len(c.stack) == 0 {
		return Delimiter{}, DelimSpan{}, false
	}
	g := c.EnclosingDelim().Group
	return g.Delim, g.DSpan, true
}

// BumpToEnd skips to the end of the current stream.
func (c *TokenCursor) BumpToEnd() { c.curr.next = len(c.curr.stream.trees) }

// Depth returns the group nesting depth; the outermost stream is 0.
func (c *TokenCursor) Depth() int { return len(c.stack) }

// CursorPos identifies a position between token trees of one stream level:
// Index is the index of the next token tree at that level.
type CursorPos struct {
	Depth int
	Index int
}

// Pos returns the position of the next token tree in the current stream.
func (c *TokenCursor) Pos() CursorPos { return CursorPos{Depth: len(c.stack), Index: c.curr.next} }

// CurrentStream returns the stream the cursor is currently iterating.
func (c *TokenCursor) CurrentStream() TokenStream { return c.curr.stream }

// LastTreeStart returns the position of the token tree that produced the
// token most recently returned by NextAndBump (for an opening delimiter,
// its whole group; for EOF, the end of the outermost stream). Slicing from
// it includes that tree. The parser uses it to record where a node starts.
func (c *TokenCursor) LastTreeStart() CursorPos {
	switch c.last {
	case lastPlain:
		return CursorPos{Depth: len(c.stack), Index: c.curr.next - 1}
	case lastOpen:
		n := len(c.stack) - 1
		return CursorPos{Depth: n, Index: c.stack[n].next - 1}
	case lastClose, lastEOF:
		return CursorPos{Depth: len(c.stack), Index: c.curr.next}
	}
	return CursorPos{}
}

// LastTreeEnd returns the position just after the token tree that produced
// the token most recently returned by NextAndBump, which must be a plain
// token or a closing delimiter (then the position after its group).
func (c *TokenCursor) LastTreeEnd() CursorPos {
	switch c.last {
	case lastPlain, lastClose, lastEOF:
		return CursorPos{Depth: len(c.stack), Index: c.curr.next}
	}
	base.Bugf("TokenCursor.LastTreeEnd after an opening delimiter")
	return CursorPos{}
}

// TokenStart returns the position just before the token most recently
// returned by NextAndBump, at the level of the stream that token
// terminates or belongs to: like LastTreeStart, except that for a closing
// delimiter it is the end of the group's inner stream (one level deeper
// than the cursor now is). The parser uses it to record where a node ends.
func (c *TokenCursor) TokenStart() CursorPos {
	if c.last == lastClose {
		g := c.curr.stream.trees[c.curr.next-1].Group
		return CursorPos{Depth: len(c.stack) + 1, Index: g.Stream.Len()}
	}
	return c.LastTreeStart()
}

// HoistStart moves a position that is at the very start of skipped
// (proc-macro invisible) groups up to the start of the outermost such
// group, so that a node starting there and ending after the group is one
// slice of the enclosing stream. The groups must still be open.
func (c *TokenCursor) HoistStart(pos CursorPos) CursorPos {
	for pos.Depth > 0 && pos.Index == 0 && pos.Depth <= len(c.stack) {
		parent := c.stack[pos.Depth-1]
		if !parent.stream.trees[parent.next-1].Group.Delim.Skip() {
			break
		}
		pos = CursorPos{Depth: pos.Depth - 1, Index: parent.next - 1}
	}
	return pos
}

// Slice returns the token trees between two positions of the same stream;
// the stream must be the current one, one enclosing it, or (right after a
// closing delimiter) the group just closed.
func (c *TokenCursor) Slice(start, end CursorPos) TokenStream {
	if start.Depth != end.Depth || start.Depth > len(c.stack)+1 || start.Index > end.Index {
		base.Bugf("TokenCursor.Slice(%+v, %+v) at depth %d", start, end, len(c.stack))
	}
	s := c.curr.stream
	switch {
	case start.Depth == len(c.stack)+1:
		if c.last != lastClose {
			base.Bugf("TokenCursor.Slice(%+v, %+v) below the current depth", start, end)
		}
		s = c.curr.stream.trees[c.curr.next-1].Group.Stream
	case start.Depth < len(c.stack):
		s = c.stack[start.Depth].stream
	}
	return s.Slice(start.Index, end.Index)
}

// SliceFrom returns the token trees of the current stream from start to the
// cursor's current position. start must have been taken at the current
// depth inside the same group.
func (c *TokenCursor) SliceFrom(start CursorPos) TokenStream {
	if start.Depth != len(c.stack) || start.Index > c.curr.next {
		base.Bugf("TokenCursor.SliceFrom: position %+v not in current stream (depth %d, index %d)",
			start, len(c.stack), c.curr.next)
	}
	return c.curr.stream.Slice(start.Index, c.curr.next)
}

// debugString renders token trees with their structure, for test failure
// messages.
func (s TokenStream) debugString() string {
	var sb strings.Builder
	for i := range s.trees {
		if i > 0 {
			sb.WriteByte(' ')
		}
		tt := &s.trees[i]
		if tt.Group != nil {
			sb.WriteString(TokenKindString(tt.Group.Delim.OpenToken(base.Span{})))
			sb.WriteString(tt.Group.Stream.debugString())
			sb.WriteString(TokenKindString(tt.Group.Delim.CloseToken(base.Span{})))
			continue
		}
		sb.WriteString(TokenKindString(tt.Token))
	}
	return sb.String()
}
