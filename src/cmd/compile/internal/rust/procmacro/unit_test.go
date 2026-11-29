package procmacro

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/syntax"
)

func TestCOBS(t *testing.T) {
	// Known vectors: the ApiVersionCheck request and the server's answer
	// as observed on the wire.
	var e pcEncoder
	pcVersionCheck(&e)
	if got := cobsEncode(nil, e.buf); !bytes.Equal(got, []byte{1, 2, 2, 0}) {
		t.Fatalf("ApiVersionCheck frame = % x", got)
	}
	body, err := cobsDecode([]byte{4, 1, 1, 6, 0})
	if err != nil || !bytes.Equal(body, []byte{1, 1, 6}) {
		t.Fatalf("decode = % x, %v", body, err)
	}
	var m pcMessage
	d := pcDecoder{buf: body}
	if !m.decode(&d) || m.kind != bmResponse || m.resp.kind != respAPIVersionCheck || m.resp.num != 6 {
		t.Fatalf("decoded %+v", m)
	}
	rng := rand.New(rand.NewPCG(1, 2))
	for _, n := range []int{0, 1, 253, 254, 255, 256, 508, 509, 1000} {
		for _, zeroRate := range []int{0, 2, 50} {
			src := make([]byte, n)
			for i := range src {
				if zeroRate > 0 && rng.IntN(zeroRate) == 0 {
					continue
				}
				src[i] = byte(1 + rng.IntN(255))
			}
			frame := cobsEncode(nil, src)
			if bytes.IndexByte(frame[:len(frame)-1], 0) >= 0 || frame[len(frame)-1] != 0 {
				t.Fatalf("n=%d: zero inside frame", n)
			}
			got, err := cobsDecode(frame)
			if err != nil || !bytes.Equal(got, src) {
				t.Fatalf("n=%d zr=%d: round trip mismatch (%v)", n, zeroRate, err)
			}
		}
	}
}

func TestPostcardVarint(t *testing.T) {
	var e pcEncoder
	vals := []uint64{0, 1, 127, 128, 300, 1<<32 - 1}
	for _, v := range vals {
		e.varint(v)
	}
	d := pcDecoder{buf: e.buf}
	for _, v := range vals {
		if got := d.varint(); got != v {
			t.Fatalf("varint %d -> %d", v, got)
		}
	}
	if !bytes.Equal(e.buf[:4], []byte{0, 1, 0x7f, 0x80}) {
		t.Fatalf("encoding % x", e.buf[:4])
	}
}

func TestEscapeDebug(t *testing.T) {
	for in, want := range map[string]string{
		" plain doc":        " plain doc",
		` it's "q" \ x`:     ` it\'s \"q\" \\ x`,
		"a\tb\nc\r\x00\x1b": `a\tb\nc\r\0\u{1b}`,
		"é ü 日本":            "é ü 日本",
		"e\u0301 \u200b":    `e\u{301} \u{200b}`,
		"\u00a0":            `\u{a0}`,
	} {
		if got := escapeDebug(in); got != want {
			t.Errorf("escapeDebug(%q) = %q, want %q", in, got, want)
		}
	}
}

// richSource covers every token shape the conversion handles.
const richSource = `/// Outer "doc" it's
//! inner doc
/** block doc */
#[attr(x)]
pub struct S<'a, 'r#b, T: Trait<'a> + ?Sized, const N: usize> where T: Copy {
    a: &'a T, b: [u8; N], r#type: (), c: $crate::x::Y,
}
fn f() -> i32 {
    let x = a >>= b; y <<= 2; z ..= w; a .. b; a ... b; p::q; x -> y; x => y; a <- b;
    a == b && c != d || e <= f >= g; !x; ~y; a += 1; a -= 1; a *= 2; a /= 2; a %= 2; a ^= 1;
    a &= 1; a |= 1; a << b >> c; x @ y; #[x] $y ? z; & && | ||;
    1 1u8 1_000i64 0xffu32 1.5 2.5f32 1e3 1e3f64 'c' 'c'suf b'x' "s" "s"suf r"raw" r#"r"aw"#
    b"bytes" br"raw bytes" br##"r"#b"## c"cstr" cr"raw c" cr#"x"# -1 -2.5;
    ({[]}) (a, b) [1, 2] {x}
}
`

// expectedRoundTrip computes, independently of the conversion code, the
// stream rustc produces when a proc macro returns its input unchanged:
// punct spacing Joint stays, everything else becomes Alone; delimiters get
// Alone spacing; invisible metavariable groups collapse and become
// proc-macro groups; doc comments become `#[doc = "..."]`.
func expectedRoundTrip(s syntax.TokenStream) syntax.TokenStream {
	var out []syntax.TokenTree
	for _, tt := range s.Trees() {
		if g := tt.Group; g != nil {
			d, st := g.Delim, g.Stream
			for d.Kind == syntax.DelimInvisible && !d.Origin.ProcMacro && st.Len() == 1 {
				in := st.Get(0).Group
				if in == nil || in.Delim.Kind != syntax.DelimInvisible || in.Delim.Origin.ProcMacro {
					break
				}
				d, st = in.Delim, in.Stream
			}
			if d.Kind == syntax.DelimInvisible {
				d.Origin = syntax.InvisibleOrigin{ProcMacro: true}
			}
			out = append(out, syntax.NewDelimitedTree(g.DSpan, syntax.DelimSpacing{}, d, expectedRoundTrip(st)))
			continue
		}
		tok := tt.Token
		if tok.Kind == syntax.TokDocComment {
			_, style, data := tok.DocComment()
			sp := tok.Span
			out = append(out, syntax.TokenAlone(syntax.NewToken(syntax.TokPound, sp)))
			if style == syntax.AttrInner {
				out = append(out, syntax.TokenAlone(syntax.NewToken(syntax.TokBang, sp)))
			}
			out = append(out, syntax.NewDelimitedTree(syntax.DelimSpanFromSingle(sp), syntax.DelimSpacing{}, syntax.Bracket,
				syntax.NewTokenStream([]syntax.TokenTree{
					syntax.TokenAlone(syntax.NewIdentToken("doc", syntax.IdentNormal, sp)),
					syntax.TokenAlone(syntax.NewToken(syntax.TokEq, sp)),
					syntax.TokenAlone(syntax.NewLitToken(syntax.Lit{Kind: syntax.LitStr, Symbol: escapeDebug(data)}, sp)),
				})))
			continue
		}
		sp := syntax.SpacingAlone
		if tok.IsPunct() && tt.Spacing == syntax.SpacingJoint {
			sp = syntax.SpacingJoint
		}
		out = append(out, syntax.TokenTree{Token: tok, Spacing: sp})
	}
	return syntax.NewTokenStream(out)
}

// diffStreams reports the first difference (kinds, payloads, spans,
// spacing, delimiters) between two streams.
func diffStreams(path string, got, want syntax.TokenStream) string {
	g, w := got.Trees(), want.Trees()
	for i := 0; i < len(g) && i < len(w); i++ {
		p := fmt.Sprintf("%s[%d]", path, i)
		a, b := &g[i], &w[i]
		if (a.Group == nil) != (b.Group == nil) {
			return fmt.Sprintf("%s: got %s, want %s", p, treeDesc(a), treeDesc(b))
		}
		if a.Group == nil {
			if a.Token != b.Token || a.Spacing != b.Spacing {
				return fmt.Sprintf("%s: got %s, want %s", p, treeDesc(a), treeDesc(b))
			}
			continue
		}
		if a.Group.Delim != b.Group.Delim || a.Group.DSpan != b.Group.DSpan || a.Group.Spacing != b.Group.Spacing {
			return fmt.Sprintf("%s: got group %+v %+v %+v, want %+v %+v %+v", p,
				a.Group.Delim, a.Group.DSpan, a.Group.Spacing, b.Group.Delim, b.Group.DSpan, b.Group.Spacing)
		}
		if d := diffStreams(p, a.Group.Stream, b.Group.Stream); d != "" {
			return d
		}
	}
	if len(g) != len(w) {
		return fmt.Sprintf("%s: got %d trees, want %d", path, len(g), len(w))
	}
	return ""
}

func treeDesc(tt *syntax.TokenTree) string {
	if tt.Group != nil {
		return "group " + syntax.TTToString(*tt, func(base.Span) base.Edition { return base.Edition2021 })
	}
	return fmt.Sprintf("%q kind=%d span=%+v spacing=%d", syntax.TokenKindString(tt.Token), tt.Token.Kind, tt.Token.Span, tt.Spacing)
}

func newTestFile(t testing.TB, sm *base.SourceMap, name, src string) (*base.SourceFile, syntax.TokenStream) {
	t.Helper()
	f := sm.AddFile(name, []byte(src), 0, base.Edition2021)
	return f, testLex(f)
}

// TestFlatRoundTrip encodes a stream, feeds the flat tree straight back
// through the decoder (what an identity macro does on the server side) and
// checks the result against rustc's model.
func TestFlatRoundTrip(t *testing.T) {
	sm := base.NewSourceMap()
	sm.AddFile("/pad.rs", []byte("padding"), 0, base.Edition2021)
	_, in := newTestFile(t, sm, "/src/lib.rs", richSource)
	// Add a nested metavariable group and a hygiene context.
	mv := syntax.Delimiter{Kind: syntax.DelimInvisible, Origin: syntax.InvisibleOrigin{MetaVar: syntax.MetaVarKind{Tag: syntax.MetaVarExpr}}}
	inner := syntax.NewDelimitedTree(syntax.DelimSpan{}, syntax.DelimSpacing{}, mv,
		syntax.TokenStreamAlone(syntax.NewIdentToken("mv", syntax.IdentNormal, base.Span{Lo: 3, Hi: 5, Ctxt: 7})))
	outer := syntax.NewDelimitedTree(syntax.DelimSpan{}, syntax.DelimSpacing{}, mv, syntax.NewTokenStream([]syntax.TokenTree{inner}))
	in = syntax.Concat(in, syntax.NewTokenStream([]syntax.TokenTree{outer}))

	cs := base.Span{Lo: 2, Hi: 6, Ctxt: 3}
	codec := newSpanCodec(cs, sm)
	codec.callSiteID()
	ft, err := encodeStream(codec, in)
	if err != nil {
		t.Fatal(err)
	}
	spans, err := codec.decodeTable(codec.table)
	if err != nil {
		t.Fatal(err)
	}
	got, err := decodeStream(&ft, spans, func(id uint32) bool { return codec.isCallSiteEntry(codec.table, id) })
	if err != nil {
		t.Fatal(err)
	}
	if d := diffStreams("", got, expectedRoundTrip(in)); d != "" {
		t.Fatal(d)
	}
	// lib.rs plus pad.rs, which holds the synthetic metavariable span.
	if len(codec.files) != 2 {
		t.Errorf("file table %d entries, want 2", len(codec.files))
	}
}

func TestSpanMapping(t *testing.T) {
	cs := base.Span{Lo: 100, Hi: 120, Ctxt: 9}
	c := newSpanCodec(cs, nil)
	id := c.callSiteID()
	r := rawSpan{c.table[5*id], c.table[5*id+1], c.table[5*id+2], c.table[5*id+3], c.table[5*id+4]}
	if r.astID != astCallSite || r.start != callSiteBase || r.end != callSiteBase+20 {
		t.Fatalf("call site raw %+v", r)
	}
	check := func(r rawSpan, want base.Span) {
		t.Helper()
		got, err := c.decode(r)
		if err != nil || got != want {
			t.Errorf("decode(%+v) = %+v, %v; want %+v", r, got, err, want)
		}
	}
	check(r, cs)
	// subspan(2..5) and end() of the call site.
	check(rawSpan{astID: astCallSite, start: callSiteBase + 2, end: callSiteBase + 5, ctx: 9}, base.Span{Lo: 102, Hi: 105, Ctxt: 9})
	check(rawSpan{astID: astCallSite, start: callSiteBase + 20, end: callSiteBase + 20, ctx: 9}, base.Span{Lo: 120, Hi: 120, Ctxt: 9})
	// A token lexed by TokenStream::from_str gets the call site.
	check(rawSpan{astID: astCallSite, start: 4, end: 7, ctx: 9}, cs)
	// resolved_at: call-site position, other context.
	check(rawSpan{astID: astCallSite, start: callSiteBase, end: callSiteBase + 20, ctx: 4}, cs.WithCtxt(4))
	// Ordinary spans are global positions.
	sp := base.Span{Lo: 5000, Hi: 5004, Ctxt: 77}
	check(c.raw(sp), sp)
	if _, err := c.decode(rawSpan{fileID: 1, astID: astFileBase}); err == nil {
		t.Error("foreign file id accepted")
	}
	if _, err := c.decode(rawSpan{astID: 0}); err == nil {
		t.Error("fixup anchor accepted")
	}
}

func TestStrayOutputRecovery(t *testing.T) {
	var e pcEncoder
	e.varint(bmResponse)
	e.varint(respAPIVersionCheck)
	e.varint(6)
	frame := cobsEncode([]byte("debug print from a macro\nmore"), e.buf)
	var stray strings.Builder
	s := &server{stray: &stray, stderr: &tailWriter{}}
	m, err := s.decodeFrame(frame)
	if err != nil || m.kind != bmResponse || m.resp.num != 6 {
		t.Fatalf("decodeFrame = %+v, %v", m, err)
	}
	if stray.String() != "debug print from a macro\nmore" {
		t.Fatalf("stray = %q", stray.String())
	}
}
