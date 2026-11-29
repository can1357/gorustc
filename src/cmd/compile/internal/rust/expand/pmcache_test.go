package expand

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/codec"
	"cmd/compile/internal/rust/procmacro"
	"cmd/compile/internal/rust/session"
	"cmd/compile/internal/rust/syntax"
)

// memCache is an in-memory ExpansionCache.
type memCache struct {
	mu sync.Mutex
	m  map[[32]byte][]byte
}

func (c *memCache) Get(k [32]byte) ([]byte, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	v, ok := c.m[k]
	return v, ok
}

func (c *memCache) Put(k [32]byte, v []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.m[k] = v
}

// pureProcMacros loads a private copy of the test proc-macro library
// identified as a pure crate (the shared copy's class must stay
// uncached for the session-state tests).
func pureProcMacros(t *testing.T) *procmacro.Library {
	t.Helper()
	path, _ := testProcMacros(t)
	dst := filepath.Join(t.TempDir(), "libpmpure.so")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, b, 0o755); err != nil {
		t.Fatal(err)
	}
	lib, err := pmPool.Load(dst)
	if err != nil {
		t.Fatal(err)
	}
	lib.SetIdentity("serde_derive", "1.0.219")
	if c, _ := lib.Class(); c != procmacro.PurityPure {
		t.Fatalf("class %v", c)
	}
	return lib
}

// TestPMCache expands crates using pure proc macros twice with one cache:
// the second expansion is served from the cache and prints identically,
// also after the invocations moved in the file.
func TestPMCache(t *testing.T) {
	lib := pureProcMacros(t)
	src := pmPrelude + "#[derive(ShowInput)]\nstruct S { #[helper] a: u8 }\n" +
		"#[record(R1)]\nfn f() -> u8 { 1 + 2 }\n" +
		"make!(fn made() -> u8 { 7 });\n" +
		"#[respan_attr]\nstruct Q {\n    a: u8,\n}\n"
	cache := &memCache{m: map[[32]byte][]byte{}}
	run := func(src string, cache ExpansionCache) (string, PMCacheStats) {
		dir := t.TempDir()
		writeTree(t, dir, map[string]string{"lib.rs": src})
		root := filepath.Join(dir, "lib.rs")
		var sm *base.SourceMap
		res, sm, _, err := expandFile(t, testCrate{root: root, edition: base.Edition2021, setup: registerProcMacros(lib),
			configure: func(c *Config) {
				c.ExpansionCache = cache
			}})
		if err != nil {
			t.Fatal(err)
		}
		return strings.ReplaceAll(printExpanded(res, sm, root), dir, "@DIR@"), res.PMCache
	}
	cold, st := run(src, cache)
	if st.Hits != 0 || st.Misses < 4 || st.Unreferenced != 0 {
		t.Fatalf("cold stats %+v", st)
	}
	stored := len(cache.m)
	if stored != st.Misses-st.Uncacheable || stored == 0 {
		t.Fatalf("%d outputs stored, stats %+v", stored, st)
	}
	warm, st := run(src, cache)
	if st.Hits != stored || st.Unreferenced != 0 {
		t.Errorf("warm stats %+v, want %d hits", st, stored)
	}
	if warm != cold {
		t.Errorf("warm expansion differs: %s", diffLines(cold, warm))
	}
	// The invocations moved: still served from the cache, with the same
	// result as an uncached expansion.
	moved := strings.Replace(src, "#[derive", "fn pad() {}\n\n\n#[derive", 1)
	want, _ := run(moved, nil)
	got, st := run(moved, cache)
	if st.Hits != stored {
		t.Errorf("moved stats %+v, want %d hits", st, stored)
	}
	if got != want {
		t.Errorf("moved expansion differs: %s", diffLines(want, got))
	}
	// A changed input misses.
	changed := strings.Replace(src, "R1", "R9", 1)
	_, st = run(changed, cache)
	if st.Hits != stored-1 || st.Misses != 1 {
		t.Errorf("changed stats %+v", st)
	}
}

// TestPMCacheSpans checks the encoding of outputs by reference: decoding
// against the same invocation gives back the exact spans, and a span not
// derived from the invocation makes the output uncacheable.
func TestPMCacheSpans(t *testing.T) {
	sm := base.NewSourceMap()
	sess := syntax.NewParseSess(sm)
	f := sm.AddNamedFile("lib.rs", "lib.rs", []byte("fn a(x: u8) { x }\nstruct Other;\n"), 0, base.Edition2021)
	ts, err := syntax.LexFile(f)
	if err != nil {
		t.Fatal(err)
	}
	all := ts.Trees()
	input := syntax.NewTokenStream(all[:4])
	other := syntax.NewTokenStream(all[4:])
	cx := &ExtCtxt{Sess: sess}
	call := base.Span{Lo: f.Start, Hi: f.Start + 2}
	iv := &pmInvocation{cx: cx, anchor: call, anchorFile: f,
		req: &procmacro.ExpandRequest{Input: input, CallSite: call, DefSite: base.Span{}, MixedSite: call}}
	v, ok := iv.encodeOutput(input)
	if !ok {
		t.Fatal("input not expressible")
	}
	out, ok := iv.decodeOutput(v)
	if !ok {
		t.Fatal("decode failed")
	}
	if got, want := spansOf(out), spansOf(input); strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("spans %v, want %v", got, want)
	}
	// Tokens of the anchor's file outside the input are offsets.
	if _, ok := iv.encodeOutput(other); !ok {
		t.Errorf("same-file tokens should be expressible as offsets")
	}
	g := sm.AddNamedFile("other.rs", "other.rs", []byte("struct Elsewhere;"), 0, base.Edition2021)
	ots, _ := syntax.LexFile(g)
	if _, ok := iv.encodeOutput(ots); ok {
		t.Errorf("tokens of another file must not be cacheable")
	}
}

func spansOf(ts syntax.TokenStream) []string {
	var out []string
	c := &spanCollector{}
	syntax.EncodeTokens(new(codec.Writer), ts, c)
	for _, sp := range c.spans {
		out = append(out, fmt.Sprint(sp))
	}
	return out
}

// TestBodySplicer checks Check and Splice on a pass-through output.
func TestBodySplicer(t *testing.T) {
	sm := base.NewSourceMap()
	lex := func(name, src string) syntax.TokenStream {
		f := sm.AddNamedFile(name, name, []byte(src), 0, base.Edition2021)
		ts, err := syntax.LexFile(f)
		if err != nil {
			t.Fatal(err)
		}
		return ts
	}
	wrap := func(rt syntax.TokenStream) syntax.TokenStream {
		w := lex("w.rs", "mod m {}")
		g := w.Get(2).Group
		return syntax.NewTokenStream([]syntax.TokenTree{*w.Get(0), *w.Get(1),
			syntax.NewDelimitedTree(g.DSpan, g.Spacing, g.Delim, rt)})
	}
	for _, c := range []struct {
		kind           spliceKind
		old, cur, want string
		notWant        string
	}{
		{spliceFn, "fn f() { 1 }", "fn f() { 2 + 3 }", "2 + 3", "{ 1 }"},
		{spliceImpl, "impl S { fn a() { 1 } fn b() { 2 } }", "impl S { fn a() { 10 } fn b() { 20 + 1 } }", "20 + 1", "{ 2 }"},
	} {
		in1, in2 := lex("a.rs", c.old), lex("b.rs", c.cur)
		rt, err := procmacro.RoundTrip(in1)
		if err != nil {
			t.Fatal(err)
		}
		out1 := wrap(rt)
		if !(bodySplicer{kind: c.kind}).Check(in1, out1) {
			t.Fatalf("%s: Check failed on a pass-through output", c.old)
		}
		spliced, ok := bodySplicer{kind: c.kind, cur: in2}.Splice(in1, out1)
		if !ok {
			t.Fatalf("%s: Splice failed", c.old)
		}
		if s := spliced.String(); !strings.Contains(s, c.want) || strings.Contains(s, c.notWant) {
			t.Errorf("spliced %s", s)
		}
		if (bodySplicer{kind: c.kind}).Check(in1, lex("d.rs", c.old)) {
			t.Errorf("%s: Check passed on tokens with other spans", c.old)
		}
	}
}

// TestMaskedKey checks that the body-masked key ignores body edits,
// including position shifts after an impl method body, and that the full
// key does not.
func TestMaskedKey(t *testing.T) {
	path, _ := testProcMacros(t)
	lib, err := pmPool.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	sm := base.NewSourceMap()
	sess := syntax.NewParseSess(sm)
	keys := func(name, src string, k spliceKind) (full, masked [32]byte) {
		f := sm.AddNamedFile(name, name, []byte(src), 0, base.Edition2021)
		ts, err := syntax.LexFile(f)
		if err != nil {
			t.Fatal(err)
		}
		cx := &ExtCtxt{Sess: sess, krate: &session.Crate{Edition: base.Edition2021}}
		call := base.Span{Lo: f.Start, Hi: f.Start}
		iv := &pmInvocation{cx: cx, pm: &ProcMacro{Lib: lib, Name: "record", Kind: procmacro.MacroAttr},
			anchor: call, anchorFile: f, req: &procmacro.ExpandRequest{Input: ts}}
		full, _ = iv.key(ts, nil)
		bodies := spliceBodies(ts, k)
		masked, _ = iv.key(maskBodies(ts, bodies), bodies)
		return full, masked
	}
	f1, m1 := keys("a.rs", "impl S { fn a() { 1 } fn b(x: u8) { 2 } }", spliceImpl)
	f2, m2 := keys("b.rs", "impl S { fn a() { 1 + 100 } fn b(x: u8) { 2 } }", spliceImpl)
	f3, m3 := keys("c.rs", "impl S { fn a() { 1 } fn b(x: u16) { 2 } }", spliceImpl)
	if f1 == f2 {
		t.Errorf("full key ignores a body edit")
	}
	if m1 != m2 {
		t.Errorf("masked key changed by a body edit")
	}
	if m1 == m3 || f1 == f3 {
		t.Errorf("keys ignore a signature edit")
	}
}
