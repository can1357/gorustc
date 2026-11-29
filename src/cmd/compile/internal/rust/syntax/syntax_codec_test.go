package syntax

import (
	"fmt"
	"io/fs"
	"math/rand"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/codec"
)

// treesDiff returns a description of the first difference between two
// token streams, comparing every token payload, spacing and span ("" if
// identical).
func treesDiff(a, b TokenStream) string {
	if a.Len() != b.Len() {
		return fmt.Sprintf("stream length %d != %d", a.Len(), b.Len())
	}
	for i := range a.trees {
		x, y := &a.trees[i], &b.trees[i]
		if (x.Group == nil) != (y.Group == nil) {
			return fmt.Sprintf("tree %d: group vs token", i)
		}
		if x.Group != nil {
			g, h := x.Group, y.Group
			if g.Delim != h.Delim || g.DSpan != h.DSpan || g.Spacing != h.Spacing {
				return fmt.Sprintf("tree %d: group %+v != %+v", i, *g, *h)
			}
			if d := treesDiff(g.Stream, h.Stream); d != "" {
				return fmt.Sprintf("tree %d: %s", i, d)
			}
			continue
		}
		if x.Spacing != y.Spacing {
			return fmt.Sprintf("tree %d: spacing %d != %d", i, x.Spacing, y.Spacing)
		}
		if d := tokenDiff(x.Token, y.Token); d != "" {
			return fmt.Sprintf("tree %d: %s", i, d)
		}
	}
	return ""
}

func tokenDiff(x, y Token) string {
	if x.IsInterpolated() && y.IsInterpolated() {
		if x.nameSym() != y.nameSym() || x.UninterpolatedSpan() != y.UninterpolatedSpan() {
			return fmt.Sprintf("interpolated %q %v != %q %v", x.str(), x.UninterpolatedSpan(), y.str(), y.UninterpolatedSpan())
		}
		x.sym, y.sym = 0, 0
	}
	if x != y {
		return fmt.Sprintf("token %+v != %+v", x, y)
	}
	return ""
}

func pathDiff(a, b *Path) string {
	if a.Span != b.Span || len(a.Segments) != len(b.Segments) {
		return fmt.Sprintf("path %v != %v", a, b)
	}
	for i := range a.Segments {
		if a.Segments[i].Ident != b.Segments[i].Ident {
			return fmt.Sprintf("path segment %d: %v != %v", i, a.Segments[i].Ident, b.Segments[i].Ident)
		}
	}
	return ""
}

// attrDiff compares everything the codec preserves (all but AttrId and
// NodeIds).
func attrDiff(a, b *Attribute) string {
	if a.Kind != b.Kind || a.Style != b.Style || a.Span != b.Span {
		return fmt.Sprintf("header %d/%d/%v != %d/%d/%v", a.Kind, a.Style, a.Span, b.Kind, b.Style, b.Span)
	}
	switch a.Kind {
	case AttrNormal:
		x, y := &a.Normal.Item, &b.Normal.Item
		if x.Unsafety != y.Unsafety || x.Span != y.Span || x.Args.Kind != y.Args.Kind {
			return "attr item header"
		}
		if d := pathDiff(&x.Path, &y.Path); d != "" {
			return d
		}
		switch x.Args.Kind {
		case AttrArgsDelimited:
			if x.Args.Delim.Delim != y.Args.Delim.Delim || x.Args.Delim.DSpan != y.Args.Delim.DSpan {
				return "delim args header"
			}
			if d := treesDiff(x.Args.Delim.Tokens, y.Args.Delim.Tokens); d != "" {
				return "args: " + d
			}
		case AttrArgsEq:
			if x.Args.EqSpan != y.Args.EqSpan || x.Args.Expr.Span != y.Args.Expr.Span ||
				x.Args.Expr.Kind.(*ExprLit).Lit != y.Args.Expr.Kind.(*ExprLit).Lit {
				return "eq args"
			}
		}
		if d := treesDiff(a.Normal.Tokens, b.Normal.Tokens); d != "" {
			return "tokens: " + d
		}
	case AttrDocComment:
		if a.DocKind != b.DocKind || a.Doc != b.Doc {
			return "doc comment"
		}
	case AttrSynthetic:
		if !reflect.DeepEqual(a.Synthetic, b.Synthetic) {
			return fmt.Sprintf("synthetic %+v != %+v", a.Synthetic, b.Synthetic)
		}
	case AttrGenerated:
		if a.Generated != b.Generated {
			return "generated"
		}
	}
	return ""
}

func macroDefDiff(a, b *MacroDef) string {
	if a.MacroRules != b.MacroRules || (a.EiiDeclaration == nil) != (b.EiiDeclaration == nil) {
		return "macro def header"
	}
	if e := a.EiiDeclaration; e != nil {
		if e.ImplUnsafe != b.EiiDeclaration.ImplUnsafe {
			return "eii unsafe"
		}
		if d := pathDiff(&e.ForeignItem, &b.EiiDeclaration.ForeignItem); d != "" {
			return d
		}
	}
	if a.Body.Delim != b.Body.Delim || a.Body.DSpan != b.Body.DSpan {
		return "macro body header"
	}
	return treesDiff(a.Body.Tokens, b.Body.Tokens)
}

// roundtripAttrs encodes and decodes attrs and reports differences in
// structure, printed tokens and re-parsed meta items.
func roundtripAttrs(t *testing.T, attrs []*Attribute, editionOf func(base.Span) base.Edition) int {
	t.Helper()
	var w codec.Writer
	h := RawSpanHooks{Ids: &AttrIdGenerator{}}
	EncodeAttrs(&w, attrs, h)
	r := codec.NewReader(w.Bytes())
	got := DecodeAttrs(r, h)
	if !r.Done() {
		t.Fatalf("attributes: %d trailing bytes", len(w.Bytes())-r.Pos())
	}
	if len(got) != len(attrs) {
		t.Fatalf("decoded %d attributes, want %d", len(got), len(attrs))
	}
	for i := range attrs {
		a, b := attrs[i], got[i]
		if d := attrDiff(a, b); d != "" {
			t.Errorf("attribute %d: %s", i, d)
			continue
		}
		if a.Kind == AttrSynthetic || a.Kind == AttrGenerated {
			continue // no tokens (compared structurally above)
		}
		if x, y := TTsToString(a.AttrTokens(), editionOf), TTsToString(b.AttrTokens(), editionOf); x != y {
			t.Errorf("printed attribute %q != %q", x, y)
		}
		ma, oka := a.Meta()
		mb, okb := b.Meta()
		if oka != okb || !reflect.DeepEqual(ma, mb) {
			t.Errorf("attribute %q: re-parsed meta differs", TTsToString(a.AttrTokens(), editionOf))
		}
	}
	return len(w.Bytes())
}

func roundtripMacroDef(t *testing.T, m *MacroDef, editionOf func(base.Span) base.Edition) int {
	t.Helper()
	var w codec.Writer
	h := RawSpanHooks{}
	EncodeMacroDef(&w, m, h)
	r := codec.NewReader(w.Bytes())
	got := DecodeMacroDef(r, h)
	if !r.Done() {
		t.Fatalf("macro def: trailing bytes")
	}
	if d := macroDefDiff(m, got); d != "" {
		t.Errorf("macro def %q: %s", TTsToString(m.Body.Tokens, editionOf), d)
	}
	if x, y := TTsToString(m.Body.Tokens, editionOf), TTsToString(got.Body.Tokens, editionOf); x != y {
		t.Errorf("printed macro body %q != %q", x, y)
	}
	return len(w.Bytes())
}

// syntaxCollector gathers every attribute and macro definition of a crate.
type syntaxCollector struct {
	DefaultVisitor
	attrs  []*Attribute
	macros []*MacroDef
	// nonLit counts `#[k = expr]` attributes whose value is not a literal
	// (only possible before expansion; the codec rejects them).
	nonLit int
}

func (c *syntaxCollector) VisitAttribute(v Visitor, a *Attribute) {
	if a.Kind == AttrNormal && a.Normal.Item.Args.Kind == AttrArgsEq {
		if _, ok := a.Normal.Item.Args.Expr.Kind.(*ExprLit); !ok {
			c.nonLit++
			WalkAttribute(v, a)
			return
		}
	}
	c.attrs = append(c.attrs, a)
	WalkAttribute(v, a)
}

func (c *syntaxCollector) VisitMacroDef(v Visitor, m *MacroDef) {
	c.macros = append(c.macros, m)
	DefaultVisitor{}.VisitMacroDef(v, m)
}

const codecSample = `
//! Crate docs.
#![allow(dead_code)]
#![doc = "inner \"doc\""]
/// Outer doc.
/** block doc */
#[derive(Clone, Copy)]
#[unsafe(no_mangle)]
#[cfg_attr(all(unix, not(target_os = "linux")), path = "x.rs")]
#[stable(feature = "x", since = "1.0.0")]
#[rustc_on_unimplemented(message = "a {Self}", label = "b")]
#[doc = r#"raw"#]
#[repr(C, align(8))]
#[a::b::c[x y] ]
#[k{ 1 + 2 }]
#[deprecated = 1.5e3f32]
struct S;

macro_rules! m {
    ($x:expr, $($t:tt)*) => { $x + 1; 'a: loop { break 'a } };
    () => { b"bytes"; c"c"; 'c'; 1_000u64 }
}

pub macro n($i:ident) { $i }

fn f() {
    #[inline(always)]
    fn g() {}
    macro_rules! inner { () => {} }
}
`

func parseForCodec(t *testing.T, sm *base.SourceMap, name, src string, ed base.Edition) *Crate {
	t.Helper()
	f := sm.AddFile(name, []byte(src), 0, ed)
	c, err := ParseFile(NewParseSess(sm), f)
	if err != nil {
		t.Fatalf("parse %s: %v", name, err)
	}
	return c
}

func TestCodecSample(t *testing.T) {
	sm := base.NewSourceMap()
	c := parseForCodec(t, sm, "sample.rs", codecSample, base.Edition2024)
	var col syntaxCollector
	WalkCrate(&col, c)
	if len(col.attrs) != 16 || len(col.macros) != 3 || col.nonLit != 0 {
		t.Fatalf("collected %d attributes, %d macros, %d non-literal", len(col.attrs), len(col.macros), col.nonLit)
	}
	ed := func(base.Span) base.Edition { return base.Edition2024 }
	roundtripAttrs(t, col.attrs, ed)
	for _, m := range col.macros {
		roundtripMacroDef(t, m, ed)
	}
	// Attribute arguments share the attribute's token trees after
	// decoding, as they do after parsing.
	var w codec.Writer
	h := RawSpanHooks{Ids: &AttrIdGenerator{}}
	EncodeAttrs(&w, col.attrs, h)
	got := DecodeAttrs(codec.NewReader(w.Bytes()), h)
	shared := 0
	for _, a := range got {
		if a.Kind == AttrNormal && a.Normal.Item.Args.Kind == AttrArgsDelimited {
			var p [maxArgsPath]int
			if _, ok := findArgsGroup(a.Normal.Tokens, &a.Normal.Item.Args.Delim, p[:0]); ok {
				shared++
			}
		}
	}
	if shared < 8 {
		t.Errorf("only %d decoded attributes share their argument tokens", shared)
	}
	if ids := map[AttrId]bool{}; true {
		for _, a := range got {
			if ids[a.ID] {
				t.Errorf("duplicate AttrId %d", a.ID)
			}
			ids[a.ID] = true
		}
	}
}

func TestCodecSyntheticAndGenerated(t *testing.T) {
	sp := func(lo, hi base.Pos) base.Span { return base.Span{Lo: lo, Hi: hi, Ctxt: 3} }
	ver := RustcVersion{1, 80, 0}
	entry := CfgEntry{Kind: CfgAll, Span: sp(1, 40), Items: []*CfgEntry{
		{Kind: CfgNameValue, Name: "unix", Span: sp(5, 9)},
		{Kind: CfgNameValue, Name: "target_os", Value: "linux", HasValue: true, Span: sp(10, 30)},
		{Kind: CfgNot, Span: sp(31, 39), Items: []*CfgEntry{{Kind: CfgBool, Bool: true, Span: sp(35, 39)}}},
		{Kind: CfgAny, Span: sp(31, 39)},
		{Kind: CfgVersion, Version: &ver, Span: sp(40, 41)},
		{Kind: CfgVersion, Span: sp(41, 42)},
	}}
	attrs := []*Attribute{
		{Kind: AttrSynthetic, Synthetic: &SyntheticAttr{Kind: SyntheticCfgTrace, Entry: entry}, Style: AttrOuter, Span: sp(0, 50)},
		{Kind: AttrSynthetic, Synthetic: &SyntheticAttr{Kind: SyntheticCfgAttrTrace, Entry: CfgEntry{Kind: CfgBool, Span: sp(1, 2)}}, Style: AttrInner, Span: sp(0, 3)},
	}
	for k := GenAutomaticallyDerived; k <= GenRustcTestMarker; k++ {
		g := GeneratedAttr{Kind: k}
		if k == GenRustcTestMarker {
			g.TestPath = "tests::it_works"
		}
		attrs = append(attrs, &Attribute{Kind: AttrGenerated, Generated: g, Span: sp(7, 8)})
	}
	// A cfg_attr-expanded attribute: synthesized tokens, item built from
	// them (no sharing between arguments and tokens).
	g := &AttrIdGenerator{}
	item := AttrItem{Path: PathFromIdent(base.Ident{Name: "allow", Span: sp(3, 8)}), Span: sp(3, 20),
		Args: AttrArgs{Kind: AttrArgsDelimited, Delim: DelimArgs{DSpan: DelimSpan{sp(8, 9), sp(19, 20)}, Delim: Paren,
			Tokens: TokenStreamAlone(NewIdentToken("unused", IdentNormal, sp(9, 19)))}}}
	attrs = append(attrs, MkAttrFromItem(g, item, TokenStream{}, AttrOuter, sp(0, 21)))
	attrs = append(attrs, MkDocComment(g, CommentLine, AttrInner, " doc", sp(0, 6)))
	roundtripAttrs(t, attrs, func(base.Span) base.Edition { return base.Edition2021 })
}

func TestCodecEmptyAndEii(t *testing.T) {
	var w codec.Writer
	h := RawSpanHooks{Ids: &AttrIdGenerator{}}
	EncodeAttrs(&w, nil, h)
	if got := DecodeAttrs(codec.NewReader(w.Bytes()), h); got != nil {
		t.Errorf("empty attributes decoded as %v", got)
	}
	m := &MacroDef{
		EiiDeclaration: &EiiDecl{ForeignItem: Path{Span: base.Span{Lo: 1, Hi: 9}, Segments: []PathSegment{
			{Ident: base.Ident{Name: "core", Span: base.Span{Lo: 1, Hi: 5}}}, {Ident: base.Ident{Name: "f", Span: base.Span{Lo: 7, Hi: 8}}}}},
			ImplUnsafe: true},
		Body: &DelimArgs{Delim: Paren, DSpan: DelimSpan{base.Span{Lo: 10, Hi: 11}, base.Span{Lo: 11, Hi: 12}}},
	}
	roundtripMacroDef(t, m, func(base.Span) base.Edition { return base.Edition2024 })
}

func TestCodecRejectsNonLiteralValue(t *testing.T) {
	sm := base.NewSourceMap()
	c := parseForCodec(t, sm, "x.rs", `#[doc = concat!("a", "b")] fn f() {}`, base.Edition2021)
	defer func() {
		ice, ok := recover().(*base.ICE)
		if !ok || !ice.Unsupported || !strings.Contains(ice.Msg, "not a literal") {
			t.Fatalf("recovered %v, want an Unsupported ICE", ice)
		}
	}()
	var w codec.Writer
	EncodeAttrs(&w, c.Items[0].Attrs, RawSpanHooks{})
}

func TestCodecCorruptInput(t *testing.T) {
	sm := base.NewSourceMap()
	c := parseForCodec(t, sm, "sample.rs", codecSample, base.Edition2024)
	var col syntaxCollector
	WalkCrate(&col, c)
	var w codec.Writer
	EncodeAttrs(&w, col.attrs, RawSpanHooks{})
	for _, m := range col.macros {
		EncodeMacroDef(&w, m, RawSpanHooks{})
	}
	full := append([]byte(nil), w.Bytes()...)
	decodeAll := func(b []byte) (err error) {
		defer func() {
			if x := recover(); x != nil {
				ce, ok := x.(*codec.Error)
				if !ok {
					panic(x)
				}
				err = ce
			}
		}()
		h := RawSpanHooks{Ids: &AttrIdGenerator{}}
		r := codec.NewReader(b)
		DecodeAttrs(r, h)
		for range col.macros {
			DecodeMacroDef(r, h)
		}
		return nil
	}
	if err := decodeAll(full); err != nil {
		t.Fatalf("intact input: %v", err)
	}
	// Every truncation fails with a codec error; random corruptions fail
	// with a codec error or decode something, but never crash otherwise.
	for n := 0; n < len(full); n++ {
		if decodeAll(full[:n]) == nil {
			t.Fatalf("truncation to %d bytes decoded without error", n)
		}
	}
	rng := rand.New(rand.NewSource(1))
	for range 2000 {
		b := append([]byte(nil), full...)
		for range 1 + rng.Intn(4) {
			b[rng.Intn(len(b))] = byte(rng.Intn(256))
		}
		decodeAll(b)
	}
}

// randStream builds a random token stream with every token kind, payload,
// interpolated identifiers and every kind of delimiter.
func randStream(rng *rand.Rand, depth int) TokenStream {
	sp := func() base.Span {
		lo := base.Pos(rng.Intn(1 << 20))
		return base.Span{Lo: lo, Hi: lo + base.Pos(rng.Intn(100)), Ctxt: base.SyntaxCtxt(rng.Intn(3) * rng.Intn(1000))}
	}
	names := []string{"a", "self", "Self", "_", "async", "r#type", "ünï", "crate", "$crate", "x_1"}
	n := rng.Intn(12)
	trees := make([]TokenTree, n)
	for i := range trees {
		spacing := Spacing(rng.Intn(3))
		var tok Token
		switch c := rng.Intn(10); {
		case c == 0 && depth < 4:
			var d Delimiter
			switch rng.Intn(5) {
			case 0:
				d = Paren
			case 1:
				d = Brace
			case 2:
				d = Bracket
			case 3:
				d = Delimiter{Kind: DelimInvisible, Origin: InvisibleOrigin{ProcMacro: true}}
			default:
				mv := MetaVarKind{Tag: MetaVarTag(rng.Intn(int(MetaVarTT) + 1))}
				switch mv.Tag {
				case MetaVarPat:
					mv.Pat = NtPatKind(rng.Intn(3))
				case MetaVarExpr:
					mv.Expr = NtExprKind(rng.Intn(3))
					mv.CanBeginLiteralMaybeMinus = rng.Intn(2) == 0
					mv.CanBeginStringLiteral = rng.Intn(2) == 0
				case MetaVarTy:
					mv.IsPath = rng.Intn(2) == 0
				case MetaVarMeta:
					mv.HasMetaForm = rng.Intn(2) == 0
				}
				d = Delimiter{Kind: DelimInvisible, Origin: InvisibleOrigin{MetaVar: mv}}
			}
			trees[i] = NewDelimitedTree(DelimSpan{sp(), sp()}, DelimSpacing{Spacing(rng.Intn(3)), Spacing(rng.Intn(3))}, d, randStream(rng, depth+1))
			continue
		case c == 1:
			tok = NewIdentToken(names[rng.Intn(len(names))], IdentKind(rng.Intn(2)), sp())
		case c == 2:
			tok = NewLifetimeToken("'"+names[rng.Intn(len(names))], IdentKind(rng.Intn(2)), sp())
		case c == 3:
			id := base.Ident{Name: names[rng.Intn(len(names))], Span: sp()}
			if rng.Intn(2) == 0 {
				tok = NewNtIdentToken(id, IdentKind(rng.Intn(2)))
			} else {
				id.Name = "'" + id.Name
				tok = NewNtLifetimeToken(id, IdentKind(rng.Intn(2)))
			}
			tok = tok.WithSpan(sp())
		case c == 4:
			suffixes := []string{"", "u8", "f32", "_x"}
			tok = NewLitToken(Lit{Kind: LitKind(rng.Intn(int(LitCStrRaw) + 1)), N: byte(rng.Intn(4)), Symbol: names[rng.Intn(len(names))], Suffix: suffixes[rng.Intn(len(suffixes))]}, sp())
		case c == 5:
			tok = NewDocCommentToken(CommentKind(rng.Intn(2)), AttrStyle(rng.Intn(2)), " text "+names[rng.Intn(len(names))], sp())
		case c == 6:
			tok = NewInvisibleToken(rng.Intn(2) == 0, InvisibleOrigin{ProcMacro: true}, sp())
		default:
			k := TokenKind(rng.Intn(int(TokEOF) + 1))
			switch k {
			case TokIdent, TokLifetime, TokLiteral, TokDocComment, TokOpenInvisible, TokCloseInvisible:
				k = TokEq
			}
			tok = NewToken(k, sp())
		}
		trees[i] = TokenTree{Token: tok, Spacing: spacing}
	}
	return NewTokenStream(trees)
}

func TestCodecFuzzTokenTrees(t *testing.T) {
	rng := rand.New(rand.NewSource(42))
	h := RawSpanHooks{}
	for i := range 3000 {
		ts := randStream(rng, 0)
		var w codec.Writer
		EncodeTokens(&w, ts, h)
		r := codec.NewReader(w.Bytes())
		got := DecodeTokens(r, h)
		if !r.Done() {
			t.Fatalf("case %d: trailing bytes", i)
		}
		if d := treesDiff(ts, got); d != "" {
			t.Fatalf("case %d: %s", i, d)
		}
		// Encoding the decoded stream reproduces the bytes.
		var w2 codec.Writer
		EncodeTokens(&w2, got, h)
		if string(w2.Bytes()) != string(w.Bytes()) {
			t.Fatalf("case %d: re-encoding differs", i)
		}
	}
}

// TestCodecCorpus roundtrips every attribute and macro definition of a
// set of crates (default: the sysroot's core, alloc and std) through the
// codec and reports encode/decode throughput. Opt-in:
//
//	RUST_CODEC_CORPUS=1 go test -run TestCodecCorpus -v cmd/compile/internal/rust/syntax
//
// RUST_CODEC_CORPUS may also be a ':'-separated list of directories.
func TestCodecCorpus(t *testing.T) {
	v := os.Getenv("RUST_CODEC_CORPUS")
	if v == "" {
		t.Skip("set RUST_CODEC_CORPUS=1 to roundtrip the sysroot's attributes and macros")
	}
	dirs := strings.Split(v, ":")
	if v == "1" {
		home, _ := os.UserHomeDir()
		lib := filepath.Join(home, ".rustup/toolchains/nightly-2026-11-08-x86_64-unknown-linux-gnu/lib/rustlib/src/rust/library")
		dirs = []string{lib + "/core", lib + "/alloc", lib + "/std"}
	}
	cache := &editionCache{m: map[string]base.Edition{}}
	var files []string
	for _, d := range dirs {
		filepath.WalkDir(d, func(p string, de fs.DirEntry, err error) error {
			if err == nil && !de.IsDir() && strings.HasSuffix(p, ".rs") {
				files = append(files, p)
			}
			return nil
		})
	}
	// Parse in parallel (one source map per file), then collect.
	type parsed struct {
		col syntaxCollector
		ed  base.Edition
	}
	results := make([]*parsed, len(files))
	var wg sync.WaitGroup
	sem := make(chan struct{}, runtime.GOMAXPROCS(0))
	var parseFailures int
	var mu sync.Mutex
	for i, p := range files {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer func() { <-sem; wg.Done() }()
			src, err := os.ReadFile(p)
			if err != nil {
				return
			}
			ed := cache.edition(filepath.Dir(p))
			sm := base.NewSourceMap()
			f := sm.AddFile(p, src, 0, ed)
			c, err := ParseFile(NewParseSess(sm), f)
			if err != nil {
				mu.Lock()
				parseFailures++
				mu.Unlock()
				return
			}
			res := &parsed{ed: ed}
			WalkCrate(&res.col, c)
			results[i] = res
		}()
	}
	wg.Wait()
	var attrs, macros, nonLit, encBytes int
	var allAttrs [][]*Attribute
	var allMacros []*MacroDef
	for _, res := range results {
		if res == nil {
			continue
		}
		ed := func(base.Span) base.Edition { return res.ed }
		encBytes += roundtripAttrs(t, res.col.attrs, ed)
		for _, m := range res.col.macros {
			encBytes += roundtripMacroDef(t, m, ed)
		}
		attrs += len(res.col.attrs)
		macros += len(res.col.macros)
		nonLit += res.col.nonLit
		allAttrs = append(allAttrs, res.col.attrs)
		allMacros = append(allMacros, res.col.macros...)
	}
	t.Logf("%d files (%d parse failures): %d attributes, %d macro definitions roundtripped (%d non-literal key-value attributes skipped), %d encoded bytes",
		len(files), parseFailures, attrs, macros, nonLit, encBytes)
	if parseFailures != 0 {
		t.Errorf("%d files failed to parse", parseFailures)
	}

	// Throughput: single-threaded, best of 3.
	h := RawSpanHooks{Ids: &AttrIdGenerator{}}
	var w codec.Writer
	w.Grow(encBytes)
	encode := func() {
		w.Reset()
		for _, as := range allAttrs {
			EncodeAttrs(&w, as, h)
		}
		for _, m := range allMacros {
			EncodeMacroDef(&w, m, h)
		}
	}
	decode := func() {
		r := codec.NewReader(w.Bytes())
		for range allAttrs {
			DecodeAttrs(r, h)
		}
		for range allMacros {
			DecodeMacroDef(r, h)
		}
	}
	best := func(f func()) time.Duration {
		b := time.Duration(1 << 62)
		for range 3 {
			st := time.Now()
			f()
			b = min(b, time.Since(st))
		}
		return b
	}
	te := best(encode)
	td := best(decode)
	mb := float64(w.Len()) / 1e6
	t.Logf("encode %.1f MB in %v: %.0f MB/s; decode %v: %.0f MB/s", mb, te, mb/te.Seconds(), td, mb/td.Seconds())
}

// findTokens reports the paths of non-empty Tokens fields outside
// DelimArgs (macro arguments and bodies, attribute arguments) reachable
// from v.
func findTokens(v reflect.Value, path string, seen map[uintptr]bool, out *[]string) {
	switch v.Kind() {
	case reflect.Pointer:
		if v.IsNil() || seen[v.Pointer()] {
			return
		}
		seen[v.Pointer()] = true
		findTokens(v.Elem(), path, seen, out)
	case reflect.Interface:
		if !v.IsNil() {
			findTokens(v.Elem(), path, seen, out)
		}
	case reflect.Slice, reflect.Array:
		if v.Type() == reflect.TypeOf([]TokenTree(nil)) {
			return
		}
		for i := range v.Len() {
			findTokens(v.Index(i), path, seen, out)
		}
	case reflect.Struct:
		t := v.Type()
		if t == reflect.TypeOf(TokenStream{}) || t == reflect.TypeOf(DelimArgs{}) {
			return
		}
		for i := range t.NumField() {
			f := t.Field(i)
			if f.Name == "Tokens" && f.Type == reflect.TypeOf(TokenStream{}) {
				if v.Field(i).Interface().(TokenStream).Len() != 0 {
					*out = append(*out, path+"."+t.Name())
				}
				continue
			}
			if f.IsExported() {
				findTokens(v.Field(i), path+"."+t.Name(), seen, out)
			}
		}
	}
}

func TestDropTokens(t *testing.T) {
	src := codecSample + `
#[derive(Debug)]
enum E<#[a] T> where #[b] T: Copy { #[c] A { #[d] x: T }, B }
trait Tr { #[e] fn m(#[f] self); }
extern "C" { #[g] fn ext(); }
fn h(#[i] p: u8) {
    #[j] let S { #[k] x, .. } = s;
    let _ = #[l] S { #[m] x: 1 };
    match p { #[n] _ => {} }
    #[o] f();
}
`
	sm := base.NewSourceMap()
	c := parseForCodec(t, sm, "drop.rs", src, base.Edition2024)
	var before []string
	findTokens(reflect.ValueOf(c), "", map[uintptr]bool{}, &before)
	kinds := map[string]bool{}
	for _, p := range before {
		kinds[p[strings.LastIndex(p, ".")+1:]] = true
	}
	for _, k := range []string{"Item", "AssocItem", "ForeignItem", "Variant", "FieldDef", "GenericParam", "WherePredicate", "Param", "PatField", "Stmt", "Arm", "ExprField", "Expr", "NormalAttr"} {
		if !kinds[k] {
			t.Errorf("sample has no %s with tokens", k)
		}
	}
	var col syntaxCollector
	WalkCrate(&col, c)
	DropTokens(c)
	var after []string
	findTokens(reflect.ValueOf(c), "", map[uintptr]bool{}, &after)
	if len(after) != 0 {
		t.Errorf("tokens left after DropTokens: %v", after)
	}
	// Macro bodies and attribute arguments survive, and attributes still
	// roundtrip through the codec.
	for _, m := range col.macros {
		if m.Body.Tokens.IsEmpty() {
			t.Errorf("macro body dropped")
		}
	}
	roundtripAttrs(t, col.attrs, func(base.Span) base.Edition { return base.Edition2024 })
}
