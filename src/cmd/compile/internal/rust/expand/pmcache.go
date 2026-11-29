package expand

import (
	"crypto/sha256"
	"slices"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/builtinmac"
	"cmd/compile/internal/rust/codec"
	"cmd/compile/internal/rust/procmacro"
	"cmd/compile/internal/rust/syntax"
)

// This file identifies proc-macro invocations across compiles
// (frontend-design §2.C, C2): the invocation keys of replay logs and the
// expansion cache, the body splicer of body-insensitive attribute macros,
// and the encoding of cached outputs.
//
// Keys hash positions relative to the invocation's call site, so edits
// elsewhere in the file keep them. Hygiene contexts are hashed by the
// shape of their mark chains (expansion kinds, names, editions,
// transparencies), without positions: a proc macro observes contexts
// only through spans it emits, which a cached output reproduces by
// reference, and through position queries, which make it uncacheable.
// The output of an invocation is cached with every span
// expressed by reference to the invocation: a proc macro can only emit
// spans it was given (input token spans, the def/call/mixed site spans)
// or combinations of their positions and contexts.

// ExpansionCache stores pure proc-macro outputs across compiles. Values
// are opaque. Implementations must be safe for concurrent use.
type ExpansionCache interface {
	// Get returns the value stored under key, if any.
	Get(key [32]byte) ([]byte, bool)
	// Put stores value under key. Concurrent Puts of one key carry equal
	// values.
	Put(key [32]byte, value []byte)
}

// pmKeyVersion changes whenever the key or value encoding changes.
const pmKeyVersion = "gorustc-pm-1"

// pmInvocation is one proc-macro invocation being keyed or cached.
type pmInvocation struct {
	cx  *ExtCtxt
	pm  *ProcMacro
	req *procmacro.ExpandRequest
	// anchor is the call site; positions in its file are relative to it.
	anchor     base.Span
	anchorFile *base.SourceFile
}

func (cx *ExtCtxt) newPMInvocation(pm *ProcMacro, req *procmacro.ExpandRequest) *pmInvocation {
	call := cx.current.ID.ExpnData().CallSite
	return &pmInvocation{cx: cx, pm: pm, req: req, anchor: call, anchorFile: cx.Sess.SourceMap.File(call.Lo)}
}

// key returns the invocation key over input (the request's input, or it
// with the body masked), or false if the library cannot be fingerprinted.
//
// masked are the bodies emptied in input: positions after a masked body
// are hashed as if the body were empty, so a body edit keeps the key.
func (iv *pmInvocation) key(input syntax.TokenStream, masked []*syntax.Delimited) ([32]byte, bool) {
	fp, err := iv.pm.Lib.Fingerprint()
	if err != nil {
		return [32]byte{}, false
	}
	var w codec.Writer
	w.String(pmKeyVersion)
	w.Raw(fp[:])
	w.String(iv.pm.Name)
	w.Byte(byte(iv.pm.Kind))
	data := iv.cx.current.ID.ExpnData()
	w.Byte(byte(data.Edition))
	w.Byte(byte(iv.cx.krate.Edition))
	ch := iv.cx.ctxtKeyHash(data.CallSite.Ctxt)
	w.Raw(ch[:])
	e := &keySpanEncoder{iv: iv}
	for _, b := range masked {
		e.masked = append(e.masked, b.DSpan.Entire())
	}
	for _, sp := range [...]base.Span{iv.req.DefSite, iv.req.CallSite, iv.req.MixedSite} {
		e.pos(&w, sp)
	}
	_, listed := iv.pm.Lib.Class()
	for _, name := range listed {
		for _, kv := range iv.req.Env {
			if name == procmacro.EnvAll || kv.Name == name {
				w.String(kv.Name)
				w.String(kv.Value)
			}
		}
	}
	syntax.EncodeTokens(&w, input, e)
	syntax.EncodeTokens(&w, iv.req.Attr, e)
	return sha256.Sum256(w.Bytes()), true
}

// keySpanEncoder writes the edit-stable form of spans for keys.
type keySpanEncoder struct {
	iv *pmInvocation
	// masked are the spans of masked bodies, in source order.
	masked []base.Span
}

func (e *keySpanEncoder) EncodeSpan(w *codec.Writer, sp base.Span) {
	e.pos(w, sp)
	h := e.iv.cx.ctxtKeyHash(sp.Ctxt)
	w.Raw(h[:])
}

// ctxtKeyHash is the position-free hash of context c for invocation
// keys: H(parent's hash, transparency and expansion kind, name and
// edition of the outer mark). The root context hashes to zero.
func (cx *ExtCtxt) ctxtKeyHash(c base.SyntaxCtxt) [16]byte {
	if c == base.RootCtxt {
		return [16]byte{}
	}
	if h, ok := cx.ctxtKeys[c]; ok {
		return h
	}
	m := c.OuterMark()
	p := cx.ctxtKeyHash(c.Parent())
	d := m.Expn.ExpnData()
	var w codec.Writer
	w.Raw(p[:])
	w.Byte(byte(m.Transparency))
	w.Byte(byte(d.Kind.Tag))
	w.Byte(byte(d.Kind.Macro))
	w.Byte(byte(d.Kind.AstPass))
	w.Byte(byte(d.Kind.Desugaring))
	w.String(d.Kind.Name)
	w.Byte(byte(d.Edition))
	sum := sha256.Sum256(w.Bytes())
	var h [16]byte
	copy(h[:], sum[:])
	if cx.ctxtKeys == nil {
		cx.ctxtKeys = make(map[base.SyntaxCtxt][16]byte)
	}
	cx.ctxtKeys[c] = h
	return h
}

func (e *keySpanEncoder) EncodeSymbol(w *codec.Writer, s string) { w.String(s) }

// pos writes the position of sp: relative to the anchor in the anchor's
// file, else relative to its own file (by name).
func (e *keySpanEncoder) pos(w *codec.Writer, sp base.Span) {
	if sp.IsDummy() {
		w.Byte(0)
		return
	}
	f := e.iv.cx.Sess.SourceMap.File(sp.Lo)
	switch {
	case f != nil && f == e.iv.anchorFile:
		w.Byte(1)
		off := int64(sp.Lo) - int64(e.iv.anchor.Lo)
		for _, m := range e.masked {
			if m.Hi <= sp.Lo && m.Lo >= e.iv.anchor.Lo {
				off -= int64(m.Hi - m.Lo)
			}
		}
		w.Varint(off)
	case f != nil:
		w.Byte(2)
		w.String(f.Name)
		w.Uvarint(uint64(sp.Lo - f.Start))
	default:
		w.Byte(3)
		w.Uvarint(uint64(sp.Lo))
	}
	w.Uvarint(uint64(sp.Hi - sp.Lo))
}

// spliceKind says which body groups of an attribute macro's input can be
// spliced into a cached output.
type spliceKind uint8

const (
	spliceNone spliceKind = iota
	spliceFn              // the body of a `fn` item
	spliceImpl            // the bodies of an `impl` block's items
)

// spliceKindOf returns the splice kind of an annotated item.
func spliceKindOf(item *Annotatable) spliceKind {
	switch item.Kind {
	case builtinmac.AnnItem:
		switch item.Item.Kind.(type) {
		case *syntax.Fn:
			return spliceFn
		case *syntax.Impl:
			return spliceImpl
		}
	case builtinmac.AnnAssocItem:
		if _, ok := item.AssocItem.Kind.(*syntax.Fn); ok {
			return spliceFn
		}
	}
	return spliceNone
}

// lastBrace returns ts's last top-level tree if it is a brace group.
func lastBrace(ts syntax.TokenStream) *syntax.Delimited {
	if n := ts.Len(); n > 0 {
		if g := ts.Get(n - 1).Group; g != nil && g.Delim.Kind == syntax.DelimBrace {
			return g
		}
	}
	return nil
}

// spliceBodies returns the body groups of input that may be spliced: the
// fn body (its last top-level brace group), or the brace groups directly
// inside an impl block's body (its items' bodies).
func spliceBodies(input syntax.TokenStream, k spliceKind) []*syntax.Delimited {
	b := lastBrace(input)
	if b == nil {
		return nil
	}
	switch k {
	case spliceFn:
		return []*syntax.Delimited{b}
	case spliceImpl:
		var out []*syntax.Delimited
		for i := range b.Stream.Len() {
			if g := b.Stream.Get(i).Group; g != nil && g.Delim.Kind == syntax.DelimBrace {
				out = append(out, g)
			}
		}
		return out
	}
	return nil
}

// maskBodies returns ts with the given body groups emptied (no tokens,
// no spans): the input of a body-masked key.
func maskBodies(ts syntax.TokenStream, bodies []*syntax.Delimited) syntax.TokenStream {
	trees := ts.Trees()
	var out []syntax.TokenTree
	for i := range trees {
		tt := trees[i]
		if g := tt.Group; g != nil {
			if slices.Contains(bodies, g) {
				tt = syntax.NewDelimitedTree(syntax.DelimSpan{}, g.Spacing, g.Delim, syntax.TokenStream{})
			} else if inner := maskBodies(g.Stream, bodies); inner.Len() > 0 || g.Stream.Len() > 0 {
				tt = syntax.NewDelimitedTree(g.DSpan, g.Spacing, g.Delim, inner)
			}
		}
		out = append(out, tt)
	}
	return syntax.NewTokenStream(out)
}

// bodySplicer splices the current bodies of a body-insensitive attribute
// macro's input into a cached output (procmacro.BodySplicer).
type bodySplicer struct {
	kind spliceKind
	cur  syntax.TokenStream
}

// Check implements procmacro.BodySplicer: every spliceable body of the
// input occurs in the output as the macro passes bodies through.
func (s bodySplicer) Check(input, output syntax.TokenStream) bool {
	bs := spliceBodies(input, s.kind)
	seen := make([]bool, len(bs))
	n := 0
	for _, m := range procmacro.FindBodies(output, bs) {
		if !seen[m.Body] {
			seen[m.Body] = true
			n++
		}
	}
	return len(bs) > 0 && n == len(bs)
}

// Splice implements procmacro.BodySplicer.
func (s bodySplicer) Splice(cachedInput, cachedOutput syntax.TokenStream) (syntax.TokenStream, bool) {
	old, cur := spliceBodies(cachedInput, s.kind), spliceBodies(s.cur, s.kind)
	if len(old) != len(cur) || len(old) == 0 {
		return syntax.TokenStream{}, false
	}
	out, err := procmacro.SpliceBodies(cachedOutput, procmacro.FindBodies(cachedOutput, old), cur)
	return out, err == nil
}

// setKeys fills in the replay-log keys of req: Key, and for a
// body-insensitive attribute macro on a fn or impl item MaskedKey (all
// spliceable bodies masked) and the body splicer. The replay log stores
// a masked entry only if the splicer's Check finds every masked body in
// the live output, so the masked bodies are exactly the ones found.
func (iv *pmInvocation) setKeys(k spliceKind) {
	req := iv.req
	key, ok := iv.key(req.Input, nil)
	if !ok {
		return
	}
	req.Key = key
	if k == spliceNone || iv.pm.Kind != procmacro.MacroAttr {
		return
	}
	crate, version := iv.pm.Lib.Identity()
	if !procmacro.BodyInsensitive(crate, version, iv.pm.Name) {
		return
	}
	bodies := spliceBodies(req.Input, k)
	if len(bodies) == 0 {
		return
	}
	if mk, ok := iv.key(maskBodies(req.Input, bodies), bodies); ok {
		req.MaskedKey = mk
		req.Splice = bodySplicer{kind: k, cur: req.Input}
	}
}

// --- cached outputs ---

// Span references of a cached output.
const (
	spanInput   = 1 // exactly the span of input token k
	spanSpecial = 2 // exactly the def/call/mixed site span
	spanMixed   = 3 // position and context given separately

	posDummy   = 0
	posInput   = 1 // the position of input span k
	posSpecial = 2 // the position of special span k
	posOffset  = 3 // an offset from the anchor in the anchor's file

	ctxtRoot    = 0
	ctxtInput   = 1 // the context of input span k
	ctxtSpecial = 2 // the context of special span k
)

// inputSpans lists the spans of the request's input and attribute tokens
// in encoding order: the reference frame of a cached output.
func inputSpans(req *procmacro.ExpandRequest) []base.Span {
	c := &spanCollector{}
	var w codec.Writer
	syntax.EncodeTokens(&w, req.Input, c)
	syntax.EncodeTokens(&w, req.Attr, c)
	return c.spans
}

type spanCollector struct{ spans []base.Span }

func (c *spanCollector) EncodeSpan(w *codec.Writer, sp base.Span) { c.spans = append(c.spans, sp) }
func (c *spanCollector) EncodeSymbol(*codec.Writer, string)       {}

// refSpanEncoder encodes output spans by reference to the invocation.
type refSpanEncoder struct {
	iv      *pmInvocation
	special [3]base.Span
	exact   map[base.Span]int
	pos     map[[2]base.Pos]int
	ctxts   map[base.SyntaxCtxt]int
	// failed is set when a span cannot be expressed by reference.
	failed bool
}

func newRefSpanEncoder(iv *pmInvocation) *refSpanEncoder {
	spans := inputSpans(iv.req)
	e := &refSpanEncoder{iv: iv, special: [3]base.Span{iv.req.DefSite, iv.req.CallSite, iv.req.MixedSite},
		exact: make(map[base.Span]int, len(spans)), pos: make(map[[2]base.Pos]int, len(spans)),
		ctxts: make(map[base.SyntaxCtxt]int)}
	for i, sp := range spans {
		if _, ok := e.exact[sp]; !ok {
			e.exact[sp] = i
		}
		if _, ok := e.pos[[2]base.Pos{sp.Lo, sp.Hi}]; !ok {
			e.pos[[2]base.Pos{sp.Lo, sp.Hi}] = i
		}
		if _, ok := e.ctxts[sp.Ctxt]; !ok {
			e.ctxts[sp.Ctxt] = i
		}
	}
	return e
}

func (e *refSpanEncoder) EncodeSymbol(w *codec.Writer, s string) { w.String(s) }

func (e *refSpanEncoder) EncodeSpan(w *codec.Writer, sp base.Span) {
	if i, ok := e.exact[sp]; ok {
		w.Byte(spanInput)
		w.Int(i)
		return
	}
	for k, s := range e.special {
		if s == sp {
			w.Byte(spanSpecial)
			w.Byte(byte(k))
			return
		}
	}
	w.Byte(spanMixed)
	e.encodePos(w, sp)
	e.encodeCtxt(w, sp.Ctxt)
}

func (e *refSpanEncoder) encodePos(w *codec.Writer, sp base.Span) {
	if sp.IsDummy() {
		w.Byte(posDummy)
		return
	}
	if i, ok := e.pos[[2]base.Pos{sp.Lo, sp.Hi}]; ok {
		w.Byte(posInput)
		w.Int(i)
		return
	}
	for k, s := range e.special {
		if s.Lo == sp.Lo && s.Hi == sp.Hi {
			w.Byte(posSpecial)
			w.Byte(byte(k))
			return
		}
	}
	if f := e.iv.anchorFile; f != nil && sp.Lo >= f.Start && sp.Hi <= f.End() {
		w.Byte(posOffset)
		w.Varint(int64(sp.Lo) - int64(e.iv.anchor.Lo))
		w.Uvarint(uint64(sp.Hi - sp.Lo))
		return
	}
	e.failed = true
	w.Byte(posDummy)
}

func (e *refSpanEncoder) encodeCtxt(w *codec.Writer, c base.SyntaxCtxt) {
	if c == base.RootCtxt {
		w.Byte(ctxtRoot)
		return
	}
	if i, ok := e.ctxts[c]; ok {
		w.Byte(ctxtInput)
		w.Int(i)
		return
	}
	for k, s := range e.special {
		if s.Ctxt == c {
			w.Byte(ctxtSpecial)
			w.Byte(byte(k))
			return
		}
	}
	e.failed = true
	w.Byte(ctxtRoot)
}

// encodeOutput returns the cache value of output, or false if a span of
// it cannot be expressed by reference to the invocation.
func (iv *pmInvocation) encodeOutput(output syntax.TokenStream) ([]byte, bool) {
	e := newRefSpanEncoder(iv)
	var w codec.Writer
	syntax.EncodeTokens(&w, output, e)
	if e.failed {
		return nil, false
	}
	return w.Bytes(), true
}

// refSpanDecoder rebuilds output spans against the current invocation.
type refSpanDecoder struct {
	iv      *pmInvocation
	inputs  []base.Span
	special [3]base.Span
	attrIDs *syntax.AttrIdGenerator
}

func (d *refSpanDecoder) DecodeSymbol(r *codec.Reader) string { return r.String() }
func (d *refSpanDecoder) AttrIds() *syntax.AttrIdGenerator    { return d.attrIDs }

// input reads a reference to an input span.
func (d *refSpanDecoder) input(r *codec.Reader) base.Span {
	i := r.Int()
	if i < 0 || i >= len(d.inputs) {
		panic(&codec.Error{Off: r.Pos(), Msg: "input span reference out of range"})
	}
	return d.inputs[i]
}

// specialSpan reads a reference to a def/call/mixed site span.
func (d *refSpanDecoder) specialSpan(r *codec.Reader) base.Span {
	k := int(r.Byte())
	if k >= len(d.special) {
		panic(&codec.Error{Off: r.Pos(), Msg: "special span reference out of range"})
	}
	return d.special[k]
}

func (d *refSpanDecoder) DecodeSpan(r *codec.Reader) base.Span {
	switch r.Byte() {
	case spanInput:
		return d.input(r)
	case spanSpecial:
		return d.specialSpan(r)
	}
	var sp base.Span
	switch r.Byte() {
	case posInput:
		s := d.input(r)
		sp.Lo, sp.Hi = s.Lo, s.Hi
	case posSpecial:
		s := d.specialSpan(r)
		sp.Lo, sp.Hi = s.Lo, s.Hi
	case posOffset:
		lo := base.Pos(int64(d.iv.anchor.Lo) + r.Varint())
		sp.Lo, sp.Hi = lo, lo+base.Pos(r.Uvarint())
	}
	switch r.Byte() {
	case ctxtInput:
		sp.Ctxt = d.input(r).Ctxt
	case ctxtSpecial:
		sp.Ctxt = d.specialSpan(r).Ctxt
	}
	return sp
}

// decodeOutput rebuilds a cached output for the current invocation.
func (iv *pmInvocation) decodeOutput(value []byte) (out syntax.TokenStream, ok bool) {
	defer func() {
		if r := recover(); r != nil {
			if _, isCodec := r.(*codec.Error); !isCodec {
				panic(r)
			}
			ok = false
		}
	}()
	d := &refSpanDecoder{iv: iv, inputs: inputSpans(iv.req), attrIDs: iv.cx.Sess.AttrIds,
		special: [3]base.Span{iv.req.DefSite, iv.req.CallSite, iv.req.MixedSite}}
	r := codec.NewReader(value)
	out = syntax.DecodeTokens(r, d)
	return out, r.Done()
}
