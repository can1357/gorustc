package base

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"cmd/compile/internal/rust/codec"
)

func writeDef(w *codec.Writer, d DefId) { w.Uvarint(uint64(d.Krate)); w.Uvarint(uint64(d.Index)) }
func readDef(r *codec.Reader) DefId {
	return DefId{Krate: CrateNum(r.Uvarint()), Index: DefIndex(r.Uvarint())}
}

// noAnchors is a StableHashEnv with identity def-path hashes and no owners.
type noAnchors struct{}

func (noAnchors) DefPathHash(d DefId) uint64         { return uint64(d.Krate)<<32 | uint64(d.Index) }
func (noAnchors) SpanAnchor(Pos) (uint64, Pos, bool) { return 0, 0, false }
func noDeps(CrateNum) (uint32, bool)                 { return 0, false }
func noDepDecoders(uint32) *SpanDecoder              { Bugf("no deps"); return nil }
func newCrateNum() CrateNum                          { crateNumSeq++; return crateNumSeq }

var crateNumSeq CrateNum = 1000

// mapMarks maps the marks of c through the expansion map m.
func mapMarks(c SyntaxCtxt, m map[ExpnId]ExpnId) []Mark {
	marks := c.Marks()
	for i := range marks {
		if x, ok := m[marks[i].Expn]; ok {
			marks[i].Expn = x
		} else {
			marks[i].Expn = ^ExpnId(0)
		}
	}
	return marks
}

// codecFixture creates a crate's hygiene data: files on disk, nested
// macro_rules / macro / derive / desugaring expansions.
type codecFixture struct {
	sm     *SourceMap
	krate  CrateNum
	file   *SourceFile
	expns  []ExpnId
	ctxts  []SyntaxCtxt
	spans  []Span
	parent DefId
	scope  func(ExpnId) (DefId, bool)
}

func newCodecFixture(t *testing.T) *codecFixture {
	dir := t.TempDir()
	src := "fn main() {\n    m!(x);\n    let é = \"ü\"; n!();\n}\nmacro_rules! m { () => {} }\n"
	path := filepath.Join(dir, "lib.rs")
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	fx := &codecFixture{sm: NewSourceMap(), krate: newCrateNum()}
	fx.sm.AddFile(filepath.Join(dir, "other.rs"), []byte("// other\n"), fx.krate, Edition2015)
	f, err := fx.sm.LoadNamedFile("src/lib.rs", path, fx.krate, Edition2021)
	if err != nil {
		t.Fatal(err)
	}
	fx.file = f
	at := func(sub string, n int, c SyntaxCtxt) Span {
		i := strings.Index(src, sub)
		return Span{Lo: f.Start + Pos(i), Hi: f.Start + Pos(i+n), Ctxt: c}
	}
	mdef := DefId{fx.krate, 7}
	em := macroExpn(MacroBang, "m", RootExpn, at("m!(x)", 5, RootCtxt), Edition2018, mdef)
	cm := RootCtxt.ApplyMark(em, SemiOpaque)
	e2 := macroExpn(MacroBang, "m2", em, at("x", 1, cm), Edition2015, DefId{fx.krate, 8})
	c2 := cm.ApplyMark(e2, Opaque)
	ein := macroExpn(MacroBang, "inner", e2, at("n!()", 4, c2), Edition2024, DefId{fx.krate, 9})
	cin := RootCtxt.ApplyMark(ein, SemiOpaque) // re-marked on top of c2
	ed := macroExpn(MacroDerive, "Clone", RootExpn, at("fn main", 7, RootCtxt), Edition2021, NoDef)
	cd := at("main", 4, RootCtxt).WithCallSiteCtxt(ed).Ctxt
	ds := at("let", 3, cin).MarkWithReason(DesugaringForLoop, Edition2021)
	d := FreshExpn()
	data := DefaultExpnData(AstPassExpnKind(AstPassStdImports), Span{}, Edition2021, NoDef, DefId{fx.krate, 0})
	data.LocalInnerMacros = true
	data.DefSite = at("macro_rules", 11, RootCtxt)
	d.SetExpnData(data)
	cp := RootCtxt.ApplyMark(d, Opaque)
	fx.scope = func(x ExpnId) (DefId, bool) { return DefId{fx.krate, 42}, x == d || x == ed }
	fx.expns = []ExpnId{em, e2, ein, ed, ds.Ctxt.OuterExpn(), d}
	fx.ctxts = []SyntaxCtxt{cm, c2, cin, cd, ds.Ctxt, cp, cin.NormalizeToMacroRules(), cin.NormalizeToMacros20()}
	fx.spans = []Span{{}, {Ctxt: cin}, at("é", 2, cd), at("ü", 2, RootCtxt), ds, at("\n}", 2, c2)}
	return fx
}

// encode writes references to everything in fx and finishes the crate.
func (fx *codecFixture) encode(enc *SpanEncoder) (stream, hyg, src []byte) {
	var w codec.Writer
	for _, s := range fx.spans {
		enc.Span(&w, s)
	}
	for _, c := range fx.ctxts {
		enc.Ctxt(&w, c)
	}
	for _, x := range fx.expns {
		enc.Expn(&w, x)
	}
	enc.SetScopeModules(fx.scope)
	hyg, src = enc.Finish(writeDef, NewStableHasher(fx.sm, noAnchors{}))
	return slices.Clone(w.Bytes()), hyg, src
}

type decoded struct {
	spans []Span
	ctxts []SyntaxCtxt
	expns []ExpnId
}

func (fx *codecFixture) decode(dec *SpanDecoder, stream []byte) decoded {
	r := codec.NewReader(stream)
	var out decoded
	for range fx.spans {
		out.spans = append(out.spans, dec.Span(r))
	}
	for range fx.ctxts {
		out.ctxts = append(out.ctxts, dec.Ctxt(r))
	}
	for range fx.expns {
		out.expns = append(out.expns, dec.Expn(r))
	}
	return out
}

func TestHygieneRoundtrip(t *testing.T) {
	fx := newCodecFixture(t)
	enc := NewSpanEncoder(fx.sm, fx.krate, noDeps)
	if r := enc.Record(Span{}); r != (SpanRecord{}) {
		t.Errorf("Record(dummy) = %+v", r)
	}
	stream, hyg, src := fx.encode(enc)

	// Decode into a different crate number: files and expansions are
	// imported afresh (new positions, new ids), contexts re-interned.
	dec := NewSpanDecoder(newCrateNum(), fx.sm, hyg, src, readDef, noDepDecoders)
	if s := dec.FromRecord(SpanRecord{}); s != (Span{}) {
		t.Errorf("FromRecord(zero) = %v", s)
	}
	out := fx.decode(dec, stream)
	m := map[ExpnId]ExpnId{RootExpn: RootExpn}
	for i, x := range fx.expns {
		if out.expns[i] == x {
			t.Fatalf("expansion %v not re-imported", x)
		}
		m[x] = out.expns[i]
	}
	// Expansions reachable only through data (parents, call sites) map too.
	for i, c := range fx.ctxts {
		for j, mk := range c.Marks() {
			m[mk.Expn] = out.ctxts[i].Marks()[j].Expn
		}
	}
	mapCtxt := func(c SyntaxCtxt) []Mark { return mapMarks(c, m) }
	for i, c := range fx.ctxts {
		ic := out.ctxts[i]
		if !slices.Equal(mapCtxt(c), ic.Marks()) {
			t.Errorf("ctxt %v: marks %v, imported %v", c, mapCtxt(c), ic.Marks())
		}
		if !slices.Equal(mapCtxt(c.NormalizeToMacros20()), ic.NormalizeToMacros20().Marks()) ||
			!slices.Equal(mapCtxt(c.NormalizeToMacroRules()), ic.NormalizeToMacroRules().Marks()) {
			t.Errorf("ctxt %v: normalization differs after import", c)
		}
		if c.Edition(Edition2015) != ic.Edition(Edition2015) {
			t.Errorf("ctxt %v: edition %v, imported %v", c, c.Edition(Edition2015), ic.Edition(Edition2015))
		}
		for _, name := range []string{"$crate", "crate"} {
			x, ok := CrateRootMark(Ident{name, Span{Ctxt: c}})
			y, ok2 := CrateRootMark(Ident{name, Span{Ctxt: ic}})
			if ok != ok2 || m[x] != y {
				t.Errorf("ctxt %v: CrateRootMark(%s) %v %v, imported %v %v", c, name, x, ok, y, ok2)
			}
		}
	}
	for i, x := range fx.expns {
		want, wok := fx.scope(x)
		if got, ok := ExpnScopeModule(out.expns[i]); ok != wok || (ok && got != want) {
			t.Errorf("expansion %v: scope module %v %v, want %v %v", x, got, ok, want, wok)
		}
		if _, ok := ExpnScopeModule(x); ok {
			t.Errorf("native expansion %v has an imported scope module", x)
		}
		a, b := x.ExpnData(), out.expns[i].ExpnData()
		if a.Kind != b.Kind || a.Edition != b.Edition || a.MacroDefId != b.MacroDefId ||
			a.ParentModule != b.ParentModule || a.LocalInnerMacros != b.LocalInnerMacros || m[a.Parent] != b.Parent {
			t.Errorf("expansion %v: data %+v, imported %+v", x, *a, *b)
		}
		for _, p := range [][2]Span{{a.CallSite, b.CallSite}, {a.DefSite, b.DefSite}} {
			if fx.sm.Loc(p[0]) != fx.sm.Loc(p[1]) || fx.sm.Text(p[0]) != fx.sm.Text(p[1]) ||
				!slices.Equal(mapCtxt(p[0].Ctxt), p[1].Ctxt.Marks()) {
				t.Errorf("expansion %v: span %v (%s) imported as %v (%s)", x, p[0], fx.sm.Loc(p[0]), p[1], fx.sm.Loc(p[1]))
			}
		}
	}
	for i, s := range fx.spans {
		is := out.spans[i]
		if s.IsDummy() != is.IsDummy() || fx.sm.Loc(s) != fx.sm.Loc(is) || fx.sm.Text(s) != fx.sm.Text(is) ||
			s.Ctxt.Edition(0) != is.Ctxt.Edition(0) || (!s.IsDummy() && s.Edition(fx.sm) != is.Edition(fx.sm)) || !slices.Equal(mapCtxt(s.Ctxt), is.Ctxt.Marks()) {
			t.Errorf("span %v (%s %q) imported as %v (%s %q)", s, fx.sm.Loc(s), fx.sm.Text(s), is, fx.sm.Loc(is), fx.sm.Text(is))
		}
		if !s.IsDummy() {
			f, g := fx.sm.File(s.Lo), fx.sm.File(is.Lo)
			l1, c1 := f.CharLineCol(s.Lo)
			l2, c2 := g.CharLineCol(is.Lo)
			if !g.IsImported() || l1 != l2 || c1 != c2 || g.Name != f.Name {
				t.Errorf("span %v: char position %d:%d, imported %d:%d (imported file %v)", s, l1, c1, l2, c2, g.IsImported())
			}
		}
	}
	// Glob adjustment of imported contexts agrees.
	for _, c := range fx.ctxts {
		for _, g := range fx.ctxts {
			for _, x := range fx.expns {
				c1, c2 := c, out.ctxts[slices.Index(fx.ctxts, c)]
				g2 := out.ctxts[slices.Index(fx.ctxts, g)]
				s1, h1, ok1 := c1.GlobAdjust(x, Span{Ctxt: g})
				s2, h2, ok2 := c2.GlobAdjust(m[x], Span{Ctxt: g2})
				if ok1 != ok2 || h1 != h2 || m[s1] != s2 || (ok1 && !slices.Equal(mapCtxt(c1), c2.Marks())) {
					t.Errorf("GlobAdjust(%v, %v, %v) differs after import", c, x, g)
				}
			}
		}
	}

	// Decoding again (another decoder of the same crate tables) yields the
	// same session ids.
	again := fx.decode(dec, stream)
	if !slices.Equal(again.expns, out.expns) || !slices.Equal(again.ctxts, out.ctxts) || !slices.Equal(again.spans, out.spans) {
		t.Errorf("second decode differs")
	}
}

// TestEncodeTwice checks that a second encoder of the same crate makes
// the same tables, and that reversed and cross-file spans are normalized as
// rustc does.
func TestEncodeTwice(t *testing.T) {
	fx := newCodecFixture(t)
	s1, h1, src1 := fx.encode(NewSpanEncoder(fx.sm, fx.krate, noDeps))
	s2, h2, src2 := fx.encode(NewSpanEncoder(fx.sm, fx.krate, noDeps))
	if !slices.Equal(s1, s2) || !slices.Equal(h1, h2) || !slices.Equal(src1, src2) {
		t.Errorf("second encoding differs")
	}
	enc := NewSpanEncoder(fx.sm, fx.krate, noDeps)
	sp := fx.spans[2]
	rev := Span{Lo: sp.Hi, Hi: sp.Lo, Ctxt: sp.Ctxt}
	if a, b := enc.Record(rev), enc.Record(sp); a != b {
		t.Errorf("reversed span record %+v, want %+v", a, b)
	}
	other := fx.sm.files[0]
	cross := Span{Lo: other.Start + 2, Hi: fx.file.Start + 3}
	if r := enc.Record(cross); r.Lo != r.Hi || r.Lo != 2 {
		t.Errorf("cross-file span record %+v", r)
	}
}

// TestImportedFileDedup checks that importing a file that is already
// registered (same crate, path and content) reuses it, and that text of
// an imported file degrades when the file on disk changed.
func TestImportedFileDedup(t *testing.T) {
	fx := newCodecFixture(t)
	enc := NewSpanEncoder(fx.sm, fx.krate, noDeps)
	stream, hyg, src := fx.encode(enc)
	// Same crate number: the original files are reused.
	n := len(fx.sm.files)
	dec := NewSpanDecoder(fx.krate, fx.sm, hyg, src, readDef, noDepDecoders)
	out := fx.decode(dec, stream)
	if len(fx.sm.files) != n {
		t.Errorf("import of registered files added %d files", len(fx.sm.files)-n)
	}
	for i, s := range fx.spans {
		if s.Lo != out.spans[i].Lo || s.Hi != out.spans[i].Hi {
			t.Errorf("span %v decoded at %v", s, out.spans[i])
		}
	}

	f := fx.file
	imp := ImportedFile{Name: f.Name, Path: f.Path, Len: uint32(f.Len()), LineStarts: f.LineStarts(),
		MultiByteChars: f.MultiByteChars(), ContentHash: f.ContentHash(), Edition: f.Edition, Krate: newCrateNum()}
	g := fx.sm.AddImportedFile(imp)
	if g == f || !g.IsImported() || g.Src != nil || g.Len() != f.Len() {
		t.Fatalf("imported file %+v", g)
	}
	if string(g.Source()) != string(f.Src) {
		t.Errorf("imported file text not read back")
	}
	if g2 := fx.sm.AddImportedFile(imp); g2 != g {
		t.Errorf("second import not deduplicated")
	}
	for p := Pos(0); int(p) <= f.Len(); p++ {
		l1, c1 := f.CharLineCol(f.Start + p)
		l2, c2 := g.CharLineCol(g.Start + p)
		if l1 != l2 || c1 != c2 || fx.sm.Loc(Span{Lo: f.Start + p}) != fx.sm.Loc(Span{Lo: g.Start + p}) {
			t.Fatalf("offset %d: %d:%d vs imported %d:%d", p, l1, c1, l2, c2)
		}
	}
	imp.Krate, imp.ContentHash[0] = newCrateNum(), imp.ContentHash[0]^1
	h := fx.sm.AddImportedFile(imp)
	if h.Source() != nil || fx.sm.Text(Span{Lo: h.Start, Hi: h.Start + 2}) != "" {
		t.Errorf("text of a file whose hash does not match was returned")
	}
	if fx.sm.Loc(Span{Lo: h.Start + 13}) != "src/lib.rs:2:2" {
		t.Errorf("Loc of imported file = %s", fx.sm.Loc(Span{Lo: h.Start + 13}))
	}
	expectICE(t, "bad line starts", func() { fx.sm.AddImportedFile(ImportedFile{Path: "x"}) })
}

// TestCrossCrateExpnRefs encodes crate A, then crate B whose contexts
// contain A's expansions: B refers to them as (dep, local), and decoding
// B through A's decoder yields A's imported expansions.
func TestCrossCrateExpnRefs(t *testing.T) {
	a := newCodecFixture(t)
	encA := NewSpanEncoder(a.sm, a.krate, noDeps)
	streamA, hygA, srcA := a.encode(encA)

	b := newCrateNum()
	f := a.sm.AddFile("b.rs", []byte("fn b() { a::m!(); }\n"), b, Edition2018)
	eb := macroExpn(MacroBang, "a::m", RootExpn, Span{Lo: f.Start + 9, Hi: f.Start + 16}, Edition2021, DefId{a.krate, 7})
	cb := a.ctxts[2].ApplyMark(eb, SemiOpaque) // A's contexts below B's mark
	encB := NewSpanEncoder(a.sm, b, func(c CrateNum) (uint32, bool) { return 1, c == a.krate })
	var w codec.Writer
	sb := Span{Lo: f.Start + 3, Hi: f.Start + 4, Ctxt: cb}
	encB.Span(&w, sb)
	encB.Span(&w, a.spans[2]) // a span into A's file
	hygB, srcB := encB.Finish(writeDef, NewStableHasher(a.sm, noAnchors{}))
	if got := encB.expns; !slices.Equal(got, []ExpnId{eb}) {
		t.Errorf("B defines %v, want only %v", got, eb)
	}

	ka, kb := newCrateNum(), newCrateNum()
	decA := NewSpanDecoder(ka, a.sm, hygA, srcA, readDef, noDepDecoders)
	decB := NewSpanDecoder(kb, a.sm, hygB, srcB, readDef, func(k uint32) *SpanDecoder {
		if k != 1 {
			t.Fatalf("dep %d", k)
		}
		return decA
	})
	r := codec.NewReader(w.Bytes())
	ib, ia := decB.Span(r), decB.Span(r)
	outA := a.decode(decA, streamA)
	want := append(outA.ctxts[2].Marks(), Mark{Expn: ib.Ctxt.OuterExpn(), Transparency: SemiOpaque})
	if !slices.Equal(ib.Ctxt.Marks(), want) {
		t.Errorf("B's ctxt marks %v, want %v", ib.Ctxt.Marks(), want)
	}
	if ia != outA.spans[2] {
		t.Errorf("span into A's file decoded through B = %v, through A = %v", ia, outA.spans[2])
	}
	if fa := a.sm.File(ia.Lo); fa.Krate != ka {
		t.Errorf("A's file imported as crate %d, want %d", fa.Krate, ka)
	}
	if fb := a.sm.File(ib.Lo); fb.Krate != kb || a.sm.Loc(ib) != a.sm.Loc(sb) {
		t.Errorf("B's file: crate %d loc %s", fb.Krate, a.sm.Loc(ib))
	}

	// A crate C that references B's expansion before B was encoded, where
	// B's invocation evidently lies in B: a bug.
	c := newCrateNum()
	eb2 := macroExpn(MacroBang, "x", RootExpn, Span{Lo: f.Start, Hi: f.Start + 1}, Edition2021, NoDef)
	encC := NewSpanEncoder(a.sm, c, func(CrateNum) (uint32, bool) { return 1, true })
	expectICE(t, "foreign unencoded expansion", func() { encC.Expn(&w, eb2) })
	// Finished encoders cannot claim more.
	expectICE(t, "claim after Finish", func() { encB.Expn(&w, eb2) })
}

func TestHygieneDecodeConcurrent(t *testing.T) {
	fx := newCodecFixture(t)
	stream, hyg, src := fx.encode(NewSpanEncoder(fx.sm, fx.krate, noDeps))
	dec := NewSpanDecoder(newCrateNum(), fx.sm, hyg, src, readDef, noDepDecoders)
	const n = 16
	res := make([]decoded, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res[i] = fx.decode(dec, stream)
		}()
	}
	wg.Wait()
	for i := 1; i < n; i++ {
		if !slices.Equal(res[i].spans, res[0].spans) || !slices.Equal(res[i].ctxts, res[0].ctxts) || !slices.Equal(res[i].expns, res[0].expns) {
			t.Fatalf("goroutine %d decoded differently", i)
		}
	}
	allocs := testing.AllocsPerRun(100, func() { fx.decode(dec, stream) })
	if perSpan := allocs / float64(len(fx.spans)+len(fx.ctxts)+len(fx.expns)); perSpan > 1 {
		t.Errorf("decoding allocates %.1f per reference once imported", perSpan)
	}
	r := codec.NewReader(stream)
	if a := testing.AllocsPerRun(1000, func() { r.Seek(0); dec.Span(r); dec.Span(r); dec.Span(r) }); a != 0 {
		t.Errorf("Span decode allocates %.1f", a)
	}
}

// itemAnchors anchors positions at the innermost of a list of items (name
// -> [start, end) offsets in one file).
type itemAnchors struct {
	f     *SourceFile
	items map[string][2]int
}

func (itemAnchors) DefPathHash(d DefId) uint64 { return uint64(d.Index) * 0x9E3779B97F4A7C15 }
func (a itemAnchors) SpanAnchor(p Pos) (uint64, Pos, bool) {
	if p < a.f.Start || p > a.f.End() {
		return 0, 0, false
	}
	off := int(p - a.f.Start)
	best, bestLen := "", -1
	for name, r := range a.items {
		if r[0] <= off && off < r[1] && (bestLen < 0 || r[1]-r[0] < bestLen) {
			best, bestLen = name, r[1]-r[0]
		}
	}
	if bestLen < 0 {
		return 0, 0, false
	}
	h := uint64(14695981039346656037)
	for i := range len(best) {
		h = (h ^ uint64(best[i])) * 1099511628211
	}
	return h, a.f.Start + Pos(a.items[best][0]), true
}

// hashSession builds one "session": crates A and B, each with a file and
// nested expansions, created in the given order; it returns the stable
// hashes of B's contexts and expansions, plus the source offsets used.
func hashSession(t *testing.T, srcB string, aFirst bool) ([][16]byte, map[string][2]int) {
	sm := NewSourceMap()
	items := func(src string, names ...string) map[string][2]int {
		m := map[string][2]int{}
		for _, n := range names {
			i := strings.Index(src, "fn "+n)
			j := strings.Index(src[i:], "\n}\n") + i + 3
			m[n] = [2]int{i, j}
		}
		return m
	}
	srcA := "fn a() {\n    m!();\n}\n"
	var fa, fb *SourceFile
	var out [][16]byte
	var envB itemAnchors
	mkA := func() []ExpnId {
		fa = sm.AddNamedFile("a.rs", "/a.rs", []byte(srcA), 1, Edition2018)
		i := strings.Index(srcA, "m!()")
		e := macroExpn(MacroBang, "m", RootExpn, Span{Lo: fa.Start + Pos(i), Hi: fa.Start + Pos(i+4)}, Edition2018, DefId{1, 3})
		return []ExpnId{e}
	}
	mkB := func() []ExpnId {
		fb = sm.AddNamedFile("b.rs", "/b.rs", []byte(srcB), 2, Edition2021)
		envB = itemAnchors{fb, items(srcB, "unrelated", "user")}
		i := strings.Index(srcB, "m!(x)")
		call := Span{Lo: fb.Start + Pos(i), Hi: fb.Start + Pos(i+5)}
		e1 := macroExpn(MacroBang, "m", RootExpn, call, Edition2018, DefId{1, 3})
		c1 := RootCtxt.ApplyMark(e1, SemiOpaque)
		e2 := macroExpn(MacroBang, "inner", e1, Span{Lo: fb.Start + Pos(i+3), Hi: fb.Start + Pos(i+4), Ctxt: c1}, Edition2024, DefId{2, 5})
		e3 := FreshExpn()
		e3.SetExpnData(DefaultExpnData(DesugaringExpnKind(DesugaringForLoop), call.WithCtxt(c1), Edition2021, NoDef, NoDef))
		return []ExpnId{e1, e2, e3}
	}
	var eb []ExpnId
	if aFirst {
		mkA()
		eb = mkB()
	} else {
		eb = mkB()
		mkA()
	}
	_ = fa
	h := NewStableHasher(sm, envB)
	c := RootCtxt
	for i, x := range eb {
		out = append(out, h.ExpnStableHash(x))
		c = c.ApplyMark(x, Transparency(i%3))
		out = append(out, h.CtxtStableHash(c))
	}
	return out, envB.items
}

func TestStableHashes(t *testing.T) {
	srcB := "fn unrelated() {\n}\nfn user() {\n    m!(x);\n}\n"
	h1, _ := hashSession(t, srcB, true)
	h2, _ := hashSession(t, srcB, false)
	if !slices.Equal(h1, h2) {
		t.Errorf("hashes depend on expansion order:\n%x\n%x", h1, h2)
	}
	// A blank line above an unrelated item shifts every position below it.
	h3, _ := hashSession(t, "\n"+strings.Replace(srcB, "fn unrelated() {\n}\n", "fn unrelated() {\n\n}\n", 1), true)
	if !slices.Equal(h1, h3) {
		t.Errorf("hashes changed by a blank line above/in an unrelated item:\n%x\n%x", h1, h3)
	}
	// Moving the invocation inside its owner changes them.
	h4, _ := hashSession(t, strings.Replace(srcB, "    m!(x);", "     m!(x);", 1), true)
	if h4[0] == h1[0] {
		t.Errorf("expansion hash ignores the call-site position")
	}
	seen := map[[16]byte]bool{}
	for _, h := range h1 {
		if seen[h] || h == ([16]byte{}) {
			t.Errorf("hash collision or zero hash: %x", h)
		}
		seen[h] = true
	}
	// Imported expansions keep the hash stored in their metadata; contexts
	// built on them hash as in the encoding session.
	fx := newCodecFixture(t)
	enc := NewSpanEncoder(fx.sm, fx.krate, noDeps)
	stream, hyg, src := fx.encode(enc)
	hs := NewStableHasher(fx.sm, noAnchors{})
	out := fx.decode(NewSpanDecoder(newCrateNum(), fx.sm, hyg, src, readDef, noDepDecoders), stream)
	hd := NewStableHasher(fx.sm, itemAnchors{fx.file, nil})
	for i, c := range fx.ctxts {
		if hs.CtxtStableHash(c) != hd.CtxtStableHash(out.ctxts[i]) {
			t.Errorf("ctxt %v: hash changed by import", c)
		}
	}
}

// TestDisplayCol checks display columns (rustc's col_display + 1) with
// tabs, wide (CJK, emoji), combining and control characters, on a file read
// as source and on the same file imported through SOURCES without its text.
func TestDisplayCol(t *testing.T) {
	dir := t.TempDir()
	src := "fn f() {\n\tlet 中 = \"e\u0301\"; x();\n  \t🦀\x07\u200by\n}\n"
	path := filepath.Join(dir, "w.rs")
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	sm := NewSourceMap()
	krate := newCrateNum()
	f, err := sm.LoadFile(path, krate, Edition2021)
	if err != nil {
		t.Fatal(err)
	}
	enc := NewSpanEncoder(sm, krate, noDeps)
	var w codec.Writer
	enc.Span(&w, Span{Lo: f.Start, Hi: f.End()})
	hyg, srcs := enc.Finish(writeDef, NewStableHasher(sm, noAnchors{}))
	dec := NewSpanDecoder(newCrateNum(), sm, hyg, srcs, readDef, noDepDecoders)
	g := sm.File(dec.Span(codec.NewReader(w.Bytes())).Lo)
	if g == f || !g.IsImported() {
		t.Fatalf("file not imported")
	}
	want := func(p int) (int, int) {
		ls := strings.LastIndexByte(src[:p], '\n') + 1
		return strings.Count(src[:p], "\n") + 1, StrWidth([]byte(src[ls:p])) + 1
	}
	for p := range len(src) + 1 {
		if p < len(src) && !utf8RuneStart(src[p]) {
			continue
		}
		wl, wc := want(p)
		l1, c1 := f.DisplayCol(f.Start + Pos(p))
		l2, c2 := g.DisplayCol(g.Start + Pos(p))
		if l1 != wl || c1 != wc || l2 != wl || c2 != wc {
			t.Errorf("offset %d: source %d:%d, imported %d:%d, want %d:%d", p, l1, c1, l2, c2, wl, wc)
		}
	}
	for _, c := range []struct {
		sub       string
		line, col int
	}{{"x()", 2, 19}, {"y\n", 3, 10}} {
		p := strings.Index(src, c.sub)
		if l, col := g.DisplayCol(g.Start + Pos(p)); l != c.line || col != c.col {
			t.Errorf("%q: %d:%d, want %d:%d", c.sub, l, col, c.line, c.col)
		}
	}
}

func utf8RuneStart(b byte) bool { return b&0xC0 != 0x80 }

// TestSpanRemap decodes spans encoded against an old version of a file
// through a remapping to the new version's offsets and compares them with
// the same spans encoded at the new positions.
func TestSpanRemap(t *testing.T) {
	oldSrc := "fn a() {}\nfn b() { x }\nfn c() {}\n"
	newSrc := "fn a() {\n    1\n}\nfn b() { x }\n\nfn c() {}\n"
	sm := NewSourceMap()
	krate := newCrateNum()
	fo := sm.AddFile("/old.rs", []byte(oldSrc), krate, Edition2021)
	fn := sm.AddFile("/new.rs", []byte(newSrc), krate, Edition2021)
	em := macroExpn(MacroBang, "m", RootExpn, Span{Lo: fo.Start, Hi: fo.Start + 2}, Edition2021, NoDef)
	c := RootCtxt.ApplyMark(em, SemiOpaque)
	items := []string{"fn a", "fn b() { x }", "x", "fn c() {}"}
	at := func(f *SourceFile, src, sub string, ctxt SyntaxCtxt) Span {
		i := strings.Index(src, sub)
		return Span{Lo: f.Start + Pos(i), Hi: f.Start + Pos(i+len(sub)), Ctxt: ctxt}
	}
	decKrate := newCrateNum() // both states decode as the same crate
	enc := func(f *SourceFile, src string) ([]SpanRecord, *SpanDecoder) {
		e := NewSpanEncoder(sm, krate, noDeps)
		var recs []SpanRecord
		for i, sub := range items {
			ctxt := RootCtxt
			if i == 2 {
				ctxt = c
			}
			recs = append(recs, e.Record(at(f, src, sub, ctxt)))
		}
		hyg, srcs := e.Finish(writeDef, NewStableHasher(sm, noAnchors{}))
		return recs, NewSpanDecoder(decKrate, sm, hyg, srcs, readDef, noDepDecoders)
	}
	oldRecs, oldDec := enc(fo, oldSrc)
	newRecs, newDec := enc(fn, newSrc)
	// "fn a() {}\n" grew by 7 bytes before "}\n"; a blank line before fn c.
	oldDec.SetRemap(1, []RemapSeg{{0, 0}, {8, 15}, {23, 31}})
	for i := range items {
		a, b := oldDec.FromRecord(oldRecs[i]), newDec.FromRecord(newRecs[i])
		fa, fb := sm.File(a.Lo), sm.File(b.Lo)
		if a.Lo-fa.Start != b.Lo-fb.Start || a.Hi-fa.Start != b.Hi-fb.Start || !slices.Equal(a.Ctxt.Marks(), b.Ctxt.Marks()) {
			t.Errorf("%q: remapped %d..%d %v, re-encoded %d..%d %v", items[i],
				a.Lo-fa.Start, a.Hi-fa.Start, a.Ctxt.Marks(), b.Lo-fb.Start, b.Hi-fb.Start, b.Ctxt.Marks())
		}
	}
	expectICE(t, "unsorted segments", func() { oldDec.SetRemap(1, []RemapSeg{{0, 0}, {5, 5}, {5, 9}}) })
	expectICE(t, "no file", func() { oldDec.SetRemap(9, []RemapSeg{{0, 0}}) })
	if a := testing.AllocsPerRun(100, func() { newDec.FromRecord(newRecs[1]) }); a != 0 {
		t.Errorf("FromRecord without remap allocates %.1f", a)
	}
}

// TestReplaceFile supplies an edited file's row through WriteFile/ReadFile
// and ReplaceFile, with a remap for the spans: Loc and text of the remapped
// spans are those of the new file.
func TestReplaceFile(t *testing.T) {
	dir := t.TempDir()
	oldSrc := "fn a() {}\nfn b() { x }\n"
	newSrc := "fn a() {\n    1\n}\nfn b() { x }\n"
	path := filepath.Join(dir, "lib.rs")
	if err := os.WriteFile(path, []byte(newSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	krate := newCrateNum()
	old := NewSourceMap()
	fo := old.AddNamedFile("src/lib.rs", path, []byte(oldSrc), krate, Edition2021)
	enc := NewSpanEncoder(old, krate, noDeps)
	i := strings.Index(oldSrc, "x")
	rec := enc.Record(Span{Lo: fo.Start + Pos(i), Hi: fo.Start + Pos(i+1)})
	hyg, srcs := enc.Finish(writeDef, NewStableHasher(old, noAnchors{}))

	// The new version's row, as a state file would store it.
	cur := NewSourceMap()
	fn := cur.AddNamedFile("src/lib.rs", path, []byte(newSrc), krate, Edition2021)
	var row codec.Writer
	NewSpanEncoder(cur, krate, noDeps).WriteFile(&row, fn)

	sm := NewSourceMap()
	dec := NewSpanDecoder(newCrateNum(), sm, hyg, srcs, readDef, noDepDecoders)
	g := dec.ReplaceFile(rec.File, dec.ReadFile(codec.NewReader(row.Bytes())))
	dec.SetRemap(rec.File, []RemapSeg{{0, 0}, {8, 15}})
	s := dec.FromRecord(rec)
	if sm.File(s.Lo) != g || sm.Text(s) != "x" || sm.Loc(s) != "src/lib.rs:4:10" {
		t.Errorf("remapped span %v: %q at %s", s, sm.Text(s), sm.Loc(s))
	}
	expectICE(t, "replace after decode", func() { dec.ReplaceFile(rec.File, ImportedFile{Path: "y", LineStarts: []uint32{0}}) })
}
