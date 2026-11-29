package syntax

import (
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"sync"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/codec"
)

func lexBody(t *testing.T, src string) *Delimited {
	t.Helper()
	ts, err := Lex("{"+src+"}", 1, LexOptions{Edition: base.Edition2024})
	if err != nil {
		t.Fatalf("lex %q: %v", src, err)
	}
	if ts.Len() != 1 || ts.trees[0].Group == nil {
		t.Fatalf("lex %q: not one group", src)
	}
	return ts.trees[0].Group
}

func TestScanBody(t *testing.T) {
	cases := []struct {
		src      string
		reasons  PrescanReason
		bang     []string
		includes bool
		metaBang bool
	}{
		{src: `let x = 1; x + 2`},
		{src: `let v = vec![1, 2]; println!("{}", format!("{v:?}")); assert_eq!(a, b);`, bang: []string{"assert_eq", "format", "println", "vec"}},
		{src: `std::println!("x"); $crate::m!()`, bang: []string{"m", "println"}},
		{src: `r#try!(x)`, bang: []string{"try"}},
		{src: `a != b; !c; x ! y; if !(a) {} while !(b) {} return !(c)`},
		{src: `try!(x); union!(y)`, bang: []string{"try", "union"}},
		// channel 1: impls and non-inert attributes
		{src: `struct S; impl Trait for S {}`, reasons: ReasonImpl | ReasonNestedItem},
		{src: `fn f() -> impl Sized {}`, reasons: ReasonImpl | ReasonNestedItem},
		{src: `#[derive(Clone)] struct S;`, reasons: ReasonAttr | ReasonNestedItem},
		{src: `#[test] fn t() {}`, reasons: ReasonAttr | ReasonNestedItem},
		// inert attributes, also through cfg_attr and tools
		{src: `#[allow(unused)] let x = 1; #[cfg(unix)] f(); #[inline] fn g() {}`, reasons: ReasonNestedItem},
		{src: `#![allow(dead_code)] #[rustfmt::skip] #[clippy::x] #[doc = "d"] x`},
		{src: `#[cfg_attr(unix, allow(x), inline)] fn g() {}`, reasons: ReasonNestedItem},
		{src: `#[cfg_attr(unix, no_mangle)] fn g() {}`, reasons: ReasonAttr | ReasonNestedItem},
		{src: `#[cfg_attr(all(unix, not(x)), cfg_attr(y, export_name = "n"))] fn g() {}`, reasons: ReasonAttr | ReasonNestedItem},
		{src: `#[unsafe(no_mangle)] fn g() {}`, reasons: ReasonAttr | ReasonNestedItem},
		{src: `#[doc = include_str!("f")] x`, reasons: ReasonFileMacro, bang: []string{"include_str"}, includes: true},
		// channel 2
		{src: `macro_rules! m { () => {} }`, reasons: ReasonMacroDef},
		{src: `macro m() {}`, reasons: ReasonMacroDef},
		{src: `let r#macro_rules = 1; let r#impl = 2; let r#mod = 3;`},
		// channel 3
		{src: `extern crate alloc;`, reasons: ReasonExtern},
		{src: `unsafe extern "C" { fn f(); }`, reasons: ReasonExtern | ReasonNestedItem},
		{src: `let f: extern "C" fn() = g;`, reasons: ReasonExtern},
		// channel 4: crate-wide attributes
		{src: `#[panic_handler] fn p(_: &PanicInfo) -> ! { loop {} }`, reasons: ReasonAttr | ReasonNestedItem},
		{src: `#[global_allocator] static A: X = X;`, reasons: ReasonAttr | ReasonNestedItem},
		// channel 5
		{src: `global_asm!("nop")`, reasons: ReasonFileMacro, bang: []string{"global_asm"}},
		{src: `include!("gen.rs")`, reasons: ReasonFileMacro, bang: []string{"include"}, includes: true},
		{src: `let b = include_bytes!("x");`, reasons: ReasonFileMacro, bang: []string{"include_bytes"}, includes: true},
		// channel 8
		{src: `mod m {}`, reasons: ReasonMod},
		// nested items (lazy-safe, measured only)
		{src: `use std::mem; const N: usize = 1; const _: () = (); static mut S: u8 = 0; type T = u8; enum E {} trait Tr {} union U { a: u8 }`, reasons: ReasonNestedItem},
		{src: `let p: *const u8 = q; let f: fn(u8) = g; const { 1 }; let c = static || 1; let u = union;`},
		// macro transcribers
		{src: `$m!(x); $crate::n!()`, metaBang: true, bang: []string{"n"}},
		// attributes inside metavariable groups and macro arguments
		{src: `m!(#[derive(Debug)] struct S;)`, reasons: ReasonAttr | ReasonNestedItem, bang: []string{"m"}},
	}
	for _, c := range cases {
		p := ScanBody(lexBody(t, c.src), nil)
		want := Prescan{Reasons: c.reasons, Bang: c.bang, Includes: c.includes, MetaBang: c.metaBang}
		if c.reasons&eagerReasons != 0 {
			want.Class = BodyEager
		}
		if !reflect.DeepEqual(p, want) {
			t.Errorf("ScanBody(%q) = %+v, want %+v", c.src, p, want)
		}
	}
	// An attribute whose path comes through a `$m:meta` invisible group.
	g := lexBody(t, `# [ x ] fn f() {}`)
	attr := g.Stream.trees[1].Group
	for _, name := range []string{"inline", "no_mangle"} {
		inner := NewTokenStream([]TokenTree{TokenAlone(NewIdentToken(name, IdentNormal, base.Span{}))})
		mv := Delimiter{Kind: DelimInvisible, Origin: InvisibleOrigin{MetaVar: MetaVarKind{Tag: MetaVarMeta}}}
		attr.Stream = NewTokenStream([]TokenTree{NewDelimitedTree(DelimSpan{}, DelimSpacing{}, mv, inner)})
		p := ScanBody(g, nil)
		if eager := p.Class == BodyEager; eager != (name == "no_mangle") {
			t.Errorf("attribute %s through a meta metavariable: %+v", name, p)
		}
	}
	// A custom allowlist.
	if p := ScanBody(lexBody(t, `#[my_attr] x`), func(n string) bool { return n == "my_attr" }); p.Class != BodyLazy {
		t.Errorf("custom inert: %+v", p)
	}
}

func TestLazyBodyPrintAndCodec(t *testing.T) {
	sm := base.NewSourceMap()
	src := "fn f(x: u8) -> u8 { let y = x + 1; m!(y) }\nconst C: u8 = 1 + 2;\nstatic S: [u8; 2] = [1, 2];\n"
	c := parseForCodec(t, sm, "lazy.rs", src, base.Edition2024)
	opts := PrintCrateOptions{SourceMap: sm, Edition: base.Edition2024}
	eager := PrintCrate(c, opts)
	// Replace each body by its lazy form, as a skeleton parse would.
	for _, it := range c.Items {
		switch k := it.Kind.(type) {
		case *Fn:
			body := it.Tokens.trees[len(it.Tokens.trees)-1]
			if body.Group == nil || body.Group.Delim.Kind != DelimBrace {
				t.Fatalf("fn tokens do not end in its body")
			}
			k.Lazy = &LazyBody{Group: body.Group, Tokens: NewTokenStream([]TokenTree{body}), Span: body.Group.DSpan.Entire()}
			k.Lazy.Prescan = ScanBody(body.Group, nil)
			k.Body = nil
		case *ConstItem:
			trees := it.Tokens.trees
			k.Lazy = &LazyBody{Tokens: NewTokenStream(trees[len(trees)-4 : len(trees)-1])}
			k.Body = nil
		case *StaticItem:
			trees := it.Tokens.trees
			k.Lazy = &LazyBody{Tokens: NewTokenStream(trees[len(trees)-2 : len(trees)-1])}
			k.Expr = nil
		}
	}
	lazy := PrintCrate(c, opts)
	for _, want := range []string{"fn f(x: u8) -> u8 { let y = x + 1; m!(y) }", "const C: u8 = 1 + 2;", "static S: [u8; 2] = [1, 2];"} {
		if !strings.Contains(lazy, want) {
			t.Errorf("lazy print lacks %q:\n%s", want, lazy)
		}
	}
	if !strings.Contains(eager, "const C: u8 = 1 + 2;") {
		t.Errorf("eager print:\n%s", eager)
	}
	if fn := c.Items[0].Kind.(*Fn); !reflect.DeepEqual(fn.Lazy.Prescan.Bang, []string{"m"}) {
		t.Errorf("prescan %+v", fn.Lazy.Prescan)
	}
	// Visitors do not enter lazy bodies.
	var col syntaxCollector
	WalkCrate(&col, c)
	// Codec roundtrip of every lazy body.
	for _, it := range c.Items {
		var lb *LazyBody
		switch k := it.Kind.(type) {
		case *Fn:
			lb = k.Lazy
		case *ConstItem:
			lb = k.Lazy
		case *StaticItem:
			lb = k.Lazy
		}
		var w codec.Writer
		EncodeLazyBody(&w, lb, RawSpanHooks{})
		r := codec.NewReader(w.Bytes())
		got := DecodeLazyBody(r, RawSpanHooks{})
		if !r.Done() || (got.Group == nil) != (lb.Group == nil) || got.Span != lb.Span || !reflect.DeepEqual(got.Prescan, lb.Prescan) {
			t.Errorf("lazy body roundtrip: %+v != %+v", got, lb)
		}
		if d := treesDiff(lb.Tokens, got.Tokens); d != "" {
			t.Errorf("lazy body tokens: %s", d)
		}
		if got.Group != nil && got.Group != got.Tokens.trees[0].Group {
			t.Errorf("decoded fn body group is not its token tree")
		}
	}
}

// prescanCounter scans every item-level fn body of a crate (bodies of
// module items and of impl/trait items; nested fns are part of their
// enclosing body).
type prescanCounter struct {
	DefaultVisitor
	bodies, eager, tokens, eagerTokens int
	byReason                           map[PrescanReason]int
	bang                               map[string]int
}

func (c *prescanCounter) body(fn *Fn, tokens TokenStream) {
	if fn.Body == nil || tokens.Len() == 0 {
		return
	}
	last := tokens.trees[len(tokens.trees)-1].Group
	if last == nil || last.Delim.Kind != DelimBrace {
		return
	}
	p := ScanBody(last, nil)
	n := countTokens(last.Stream)
	c.bodies++
	c.tokens += n
	if p.Class == BodyEager {
		c.eager++
		c.eagerTokens += n
	}
	for r := ReasonImpl; r <= ReasonNestedItem; r <<= 1 {
		if p.Reasons&r != 0 {
			c.byReason[r]++
		}
	}
	for _, b := range p.Bang {
		c.bang[b]++
	}
}

func countTokens(ts TokenStream) int {
	n := 0
	for i := range ts.trees {
		n++
		if g := ts.trees[i].Group; g != nil {
			n += countTokens(g.Stream) + 1
		}
	}
	return n
}

func (c *prescanCounter) VisitItem(v Visitor, it *Item) {
	if fn, ok := it.Kind.(*Fn); ok {
		c.body(fn, it.Tokens)
		return
	}
	WalkItem(v, it)
}

func (c *prescanCounter) VisitAssocItem(v Visitor, it *AssocItem, ctxt AssocCtxt) {
	if fn, ok := it.Kind.(*Fn); ok {
		c.body(fn, it.Tokens)
		return
	}
	WalkAssocItem(v, it, ctxt)
}

// TestPrescanCorpus reports the share of eager fn bodies and the
// per-channel counts over a corpus (default: the RUST_LEX_CORPUS set).
// Opt-in:
//
//	RUST_PRESCAN_CORPUS=dir1:dir2 go test -run TestPrescanCorpus -v cmd/compile/internal/rust/syntax
func TestPrescanCorpus(t *testing.T) {
	v := os.Getenv("RUST_PRESCAN_CORPUS")
	if v == "" {
		t.Skip("set RUST_PRESCAN_CORPUS=1 or a ':'-separated directory list")
	}
	t.Setenv("RUST_LEX_CORPUS", v)
	cache := &editionCache{m: map[string]base.Edition{}}
	var files []string
	for _, d := range corpusDirs() {
		filepath.WalkDir(d, func(p string, de fs.DirEntry, err error) error {
			if err == nil && de.Type()&fs.ModeSymlink == 0 && !de.IsDir() && strings.HasSuffix(p, ".rs") {
				files = append(files, p)
			}
			return nil
		})
	}
	var mu sync.Mutex
	total := prescanCounter{byReason: map[PrescanReason]int{}, bang: map[string]int{}}
	failures := 0
	var wg sync.WaitGroup
	ch := make(chan string)
	for range runtime.GOMAXPROCS(0) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for p := range ch {
				src, err := os.ReadFile(p)
				if err != nil {
					continue
				}
				sm := base.NewSourceMap()
				f := sm.AddFile(p, src, 0, cache.edition(filepath.Dir(p)))
				c := prescanCounter{byReason: map[PrescanReason]int{}, bang: map[string]int{}}
				ok := func() (ok bool) {
					defer func() {
						if recover() != nil {
							ok = false
						}
					}()
					krate, err := ParseFile(NewParseSess(sm), f)
					if err != nil {
						return false
					}
					WalkCrate(&c, krate)
					return true
				}()
				mu.Lock()
				if !ok {
					failures++
				} else {
					total.bodies += c.bodies
					total.eager += c.eager
					total.tokens += c.tokens
					total.eagerTokens += c.eagerTokens
					for r, n := range c.byReason {
						total.byReason[r] += n
					}
					for b, n := range c.bang {
						total.bang[b] += n
					}
				}
				mu.Unlock()
			}
		}()
	}
	for _, p := range files {
		ch <- p
	}
	close(ch)
	wg.Wait()
	pct := func(a, b int) float64 { return 100 * float64(a) / float64(max(b, 1)) }
	t.Logf("%d files (%d unparsed): %d fn bodies, %d eager (%.2f%%); body tokens %d, in eager bodies %.2f%%",
		len(files), failures, total.bodies, total.eager, pct(total.eager, total.bodies), total.tokens, pct(total.eagerTokens, total.tokens))
	names := map[PrescanReason]string{ReasonImpl: "impl", ReasonAttr: "attr", ReasonMacroDef: "macro def", ReasonExtern: "extern",
		ReasonFileMacro: "file macro", ReasonMod: "mod", ReasonNestedItem: "nested item (lazy-safe)"}
	for r := ReasonImpl; r <= ReasonNestedItem; r <<= 1 {
		t.Logf("  %-24s %8d bodies (%.2f%%)", names[r], total.byReason[r], pct(total.byReason[r], total.bodies))
	}
	type kv struct {
		k string
		n int
	}
	var top []kv
	for k, n := range total.bang {
		top = append(top, kv{k, n})
	}
	sort.Slice(top, func(i, j int) bool { return top[i].n > top[j].n || top[i].n == top[j].n && top[i].k < top[j].k })
	for i := 0; i < len(top) && i < 25; i++ {
		t.Logf("  bang %-20s in %8d bodies (%.2f%%)", top[i].k, top[i].n, pct(top[i].n, total.bodies))
	}
}
