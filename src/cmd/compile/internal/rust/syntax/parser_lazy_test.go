package syntax

import (
	"bufio"
	"fmt"
	"os"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"cmd/compile/internal/rust/base"
)

// spanRecorder collects the kind and span of every expression, pattern,
// type, statement, block and item, so that two ASTs can be compared beyond
// what the printer shows.
type spanRecorder struct {
	DefaultVisitor
	out []string
}

func (r *spanRecorder) add(kind string, sp base.Span) {
	r.out = append(r.out, fmt.Sprintf("%s@%d-%d", kind, sp.Lo, sp.Hi))
}
func (r *spanRecorder) VisitExpr(v Visitor, e *Expr) {
	r.add(fmt.Sprintf("e%T#%d", e.Kind, e.Tokens.Len()), e.Span)
	WalkExpr(v, e)
}
func (r *spanRecorder) VisitPat(v Visitor, p *Pat) {
	r.add(fmt.Sprintf("p%T", p.Kind), p.Span)
	WalkPat(v, p)
}
func (r *spanRecorder) VisitTy(v Visitor, t *Ty) {
	r.add(fmt.Sprintf("t%T", t.Kind), t.Span)
	WalkTy(v, t)
}
func (r *spanRecorder) VisitStmt(v Visitor, s *Stmt) {
	r.add(fmt.Sprintf("s%T#%d", s.Kind, s.Tokens.Len()), s.Span)
	WalkStmt(v, s)
}
func (r *spanRecorder) VisitBlock(v Visitor, b *Block) { r.add("b", b.Span); WalkBlock(v, b) }
func (r *spanRecorder) VisitItem(v Visitor, it *Item) {
	r.add(fmt.Sprintf("i%T#%d/%d", it.Kind, it.Tokens.Len(), len(it.Attrs)), it.Span)
	WalkItem(v, it)
}
func (r *spanRecorder) VisitAssocItem(v Visitor, it *AssocItem, c AssocCtxt) {
	r.add(fmt.Sprintf("a%T#%d/%d", it.Kind, it.Tokens.Len(), len(it.Attrs)), it.Span)
	WalkAssocItem(v, it, c)
}

func recordSpans(c *Crate) []string {
	r := &spanRecorder{}
	r.VisitCrate(r, c)
	return r.out
}

// skeletonMismatch parses f both ways and returns "" when ParseFile and
// ParseFileSkeleton + ForceLazyBodies agree (printer output and the
// kind/span/token-count of every node), or a description of the first
// difference. lazies counts the lazy bodies of the skeleton.
func skeletonMismatch(sm *base.SourceMap, f *base.SourceFile) (msg string, lazies int) {
	sess := NewParseSess(sm)
	full, err1 := ParseFile(sess, f)
	skel, err2 := ParseFileSkeleton(sess, f)
	switch {
	case err1 != nil && err2 != nil:
		return "", 0 // both reject (rustc does too, see the corpus test)
	case err2 != nil:
		return "skeleton parse: " + err2.Error(), 0
	}
	lazies = countLazy(skel)
	if err := ForceLazyBodies(sess, skel); err != nil {
		if err1 != nil {
			return "", lazies // the error moved into a body
		}
		return "forcing: " + err.Error(), lazies
	}
	if err1 != nil {
		return "ParseFile failed but skeleton+force succeeded: " + err1.Error(), lazies
	}
	if countLazy(skel) != 0 {
		return "lazy bodies left after forcing", lazies
	}
	opts := PrintCrateOptions{SourceMap: sm, File: f, Edition: f.Edition}
	if a, b := PrintCrate(full, opts), PrintCrate(skel, opts); a != b {
		i := 0
		for i < len(a) && i < len(b) && a[i] == b[i] {
			i++
		}
		return fmt.Sprintf("printed AST differs at byte %d: full %q skeleton %q", i,
			a[i:min(len(a), i+80)], b[i:min(len(b), i+80)]), lazies
	}
	sa, sb := recordSpans(full), recordSpans(skel)
	for i := range max(len(sa), len(sb)) {
		var x, y string
		if i < len(sa) {
			x = sa[i]
		}
		if i < len(sb) {
			y = sb[i]
		}
		if x != y {
			return fmt.Sprintf("node %d differs: full %s skeleton %s", i, x, y), lazies
		}
	}
	return "", lazies
}

func countLazy(c *Crate) int {
	n := &lazyCounter{}
	n.VisitCrate(n, c)
	return n.n
}

type lazyCounter struct {
	DefaultVisitor
	n int
}

func (c *lazyCounter) count(k any) {
	switch k := k.(type) {
	case *Fn:
		if k.Lazy != nil {
			c.n++
			if k.Body != nil {
				c.n += 1 << 20 // both set: reported as a mismatch by the caller
			}
		}
	case *ConstItem:
		if k.Lazy != nil {
			c.n++
		}
	case *StaticItem:
		if k.Lazy != nil {
			c.n++
		}
	}
}
func (c *lazyCounter) VisitItem(v Visitor, it *Item) { c.count(it.Kind); WalkItem(v, it) }
func (c *lazyCounter) VisitAssocItem(v Visitor, it *AssocItem, x AssocCtxt) {
	c.count(it.Kind)
	WalkAssocItem(v, it, x)
}
func (c *lazyCounter) VisitForeignItem(v Visitor, it *ForeignItem) {
	c.count(it.Kind)
	WalkForeignItem(v, it)
}

const skeletonSample = `#![allow(unused)]
//! crate doc
/// doc
#[inline]
pub fn f<T: Copy>(x: T) -> T where T: Clone { #![allow(dead_code)] //! inner doc
    let y = x; fn nested() {} struct L; impl L {} y }
fn empty() {}
fn only_attrs() { #![allow(x)] }
fn semi();
const C: u8 = 1 + 2;
const G<T>: usize = std::mem::size_of::<T>() where T: Sized;
static S: [u8; 2] = [0; 2];
static mut M: Option<fn()> = None;
const _: () = { impl X for Y {} };
enum E { A = { fn disc() -> isize { 3 } disc() }, B }
struct A([u8; { const N: usize = 2; N }]);
trait T { const K: u8 = 0; fn d(&self) -> u8 { self.k() } fn r(&self); }
impl T for A { const K: u8 = 1; fn r(&self) { m!(); } }
extern "C" { fn ext(x: i32) -> i32; static EXT: u8; }
mod inner { pub(crate) unsafe extern "C" fn g() {} }
fn g() -> Vec<Vec<u8>> { vec![vec![]] }
fn first_group() { (1, 2); } fn first_block() { { 1 } } fn attr_then_group() { #![a] [0]; }
impl A { fn last() { (x) } }
macro_rules! m { () => { fn made() {} }; }
m!();
fn closures() { let c = || { fn inside() {} }; }
`

func TestParseSkeletonSample(t *testing.T) {
	sm := base.NewSourceMap()
	f := sm.AddFile("sample.rs", []byte(skeletonSample), 0, base.Edition2024)
	msg, lazies := skeletonMismatch(sm, f)
	if msg != "" {
		t.Fatal(msg)
	}
	// f and `_` (`impl`) and attr_then_group (`#![a]`, not inert) are parsed
	// eagerly. Lazy: empty,
	// only_attrs, C, G, S, M, disc (inside the enum
	// discriminant), N (inside the array length), T::K, T::d, A::K, A::r,
	// inner::g, g, first_group, first_block, A::last, closures.
	if lazies != 18 {
		t.Errorf("lazy bodies: %d, want 18", lazies)
	}
	skel, err := ParseFileSkeleton(NewParseSess(sm), f)
	if err != nil {
		t.Fatal(err)
	}
	fn := skel.Items[0].Kind.(*Fn)
	if fn.Body == nil || fn.Lazy != nil {
		t.Fatalf("eager f: Body %v Lazy %v", fn.Body, fn.Lazy)
	}
	// The body's inner attribute and inner doc comment are item attributes.
	if n := len(skel.Items[0].Attrs); n != 4 {
		t.Errorf("f attrs: %d, want 4", n)
	}
	oa := skel.Items[2]
	if l := oa.Kind.(*Fn).Lazy; l == nil || l.Group == nil || sm.Text(l.Span) != "{ #![allow(x)] }" || len(oa.Attrs) != 1 {
		t.Errorf("only_attrs: %+v, %d attrs", l, len(oa.Attrs))
	}
	c := skel.Items[4].Kind.(*ConstItem)
	if c.Body != nil || c.Lazy == nil || c.Lazy.Group != nil || sm.Text(c.Lazy.Span) != "1 + 2" {
		t.Errorf("C: %+v", c.Lazy)
	}
	g := skel.Items[5].Kind.(*ConstItem)
	if sm.Text(g.Lazy.Span) != "std::mem::size_of::<T>()" || !g.Generics.WhereClause.HasWhereToken {
		t.Errorf("G: %q", sm.Text(g.Lazy.Span))
	}
	if skel.Items[3].Kind.(*Fn).Lazy != nil {
		t.Errorf("fn without body got a lazy body")
	}
	if c := skel.Items[8].Kind.(*ConstItem); c.Lazy != nil || c.Body == nil {
		t.Errorf("const _ with impl not parsed eagerly")
	}
	if p := skel.Items[15].Kind.(*Fn).Lazy.Prescan; p.Class != BodyLazy || len(p.Bang) != 1 || p.Bang[0] != "vec" {
		t.Errorf("g prescan %+v", p)
	}
	// Item tokens of a skeleton item cover the unparsed body.
	if got := skel.Items[15].Tokens.String(); got != "fn g() -> Vec<Vec<u8>> { vec![vec![]] }" {
		t.Errorf("item tokens %q", got)
	}
	// Errors inside a body surface when it is forced.
	bad := sm.AddFile("bad.rs", []byte("fn f() { let = ; } const X: u8 = ;"), 0, base.Edition2024)
	if _, err := ParseFileSkeleton(NewParseSess(sm), bad); err == nil || !strings.Contains(err.Error(), "expected expression") {
		t.Errorf("empty initializer: %v", err)
	}
	bad = sm.AddFile("bad2.rs", []byte("fn f() { let = ; }"), 0, base.Edition2024)
	skel, err = ParseFileSkeleton(NewParseSess(sm), bad)
	if err != nil {
		t.Fatal(err)
	}
	if err := ForceLazyBodies(NewParseSess(sm), skel); err == nil {
		t.Errorf("bad body forced without error")
	}
}

// TestParseSkeletonCorpus checks ParseFile ≡ ParseFileSkeleton +
// ForceLazyBodies (printed AST and every node's kind, span and token
// count) on a list of files, one "edition path" per line:
//
//	RUST_SKELETON_LIST=list.txt go test -run TestParseSkeletonCorpus -v cmd/compile/internal/rust/syntax
func TestParseSkeletonCorpus(t *testing.T) {
	list := os.Getenv("RUST_SKELETON_LIST")
	if list == "" {
		t.Skip("set RUST_SKELETON_LIST to an `edition path` list")
	}
	fh, err := os.Open(list)
	if err != nil {
		t.Fatal(err)
	}
	defer fh.Close()
	type job struct {
		path string
		ed   base.Edition
	}
	var jobs []job
	sc := bufio.NewScanner(fh)
	for sc.Scan() {
		e, p, ok := strings.Cut(sc.Text(), " ")
		if !ok {
			continue
		}
		ed, _ := base.ParseEdition(e)
		jobs = append(jobs, job{p, ed})
	}
	var (
		mu                    sync.Mutex
		fails                 []string
		files, lazies, nbytes int
		wg                    sync.WaitGroup
	)
	ch := make(chan job)
	for range runtime.GOMAXPROCS(0) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range ch {
				src, err := os.ReadFile(j.path)
				if err != nil {
					continue
				}
				sm := base.NewSourceMap()
				f := sm.AddFile(j.path, src, 0, j.ed)
				msg, n := func() (msg string, n int) {
					defer func() {
						if r := recover(); r != nil {
							msg = fmt.Sprintf("panic: %v", r)
						}
					}()
					return skeletonMismatch(sm, f)
				}()
				mu.Lock()
				files++
				lazies += n
				nbytes += len(src)
				if msg != "" {
					fails = append(fails, j.path+": "+msg)
				}
				mu.Unlock()
			}
		}()
	}
	for _, j := range jobs {
		ch <- j
	}
	close(ch)
	wg.Wait()
	for i, f := range fails {
		if i == 30 {
			t.Errorf("... %d more", len(fails)-30)
			break
		}
		t.Error(f)
	}
	t.Logf("%d files (%.1f MB), %d lazy bodies, %d mismatches", files, float64(nbytes)/1e6, lazies, len(fails))
}

// TestParseSkeletonThroughput compares ParseFileSkeleton with ParseFile on
// the files of RUST_SKELETON_BENCH (an `edition path` list, or a directory
// of .rs files parsed as edition 2024), single thread: tokens per second,
// bytes and objects allocated per 1000 tokens (lexing excluded).
func TestParseSkeletonThroughput(t *testing.T) {
	arg := os.Getenv("RUST_SKELETON_BENCH")
	if arg == "" {
		t.Skip("set RUST_SKELETON_BENCH to a list file or directory")
	}
	sm := base.NewSourceMap()
	var streams []TokenStream
	tokens := 0
	add := func(path string, ed base.Edition) {
		src, err := os.ReadFile(path)
		if err != nil {
			return
		}
		f := sm.AddFile(path, src, 0, ed)
		ts, err := LexFile(f)
		if err != nil {
			return
		}
		if _, err := NewParser(NewParseSess(sm), ts).ParseCrate(); err != nil {
			return
		}
		streams = append(streams, ts)
		tokens += countTreeTokens(ts)
	}
	if st, err := os.Stat(arg); err == nil && st.IsDir() {
		walkRs(arg, func(p string) { add(p, base.Edition2024) })
	} else {
		b, _ := os.ReadFile(arg)
		for _, l := range strings.Split(string(b), "\n") {
			if e, p, ok := strings.Cut(l, " "); ok {
				ed, _ := base.ParseEdition(e)
				add(p, ed)
			}
		}
	}
	sess := NewParseSess(sm)
	run := func(skel bool) (time.Duration, uint64, uint64) {
		best := time.Duration(1 << 62)
		var bytes, objs uint64
		for range 3 {
			runtime.GC()
			var m0, m1 runtime.MemStats
			runtime.ReadMemStats(&m0)
			t0 := time.Now()
			for _, ts := range streams {
				p := NewParser(sess, ts)
				p.skeleton = skel
				p.ParseCrate()
			}
			d := time.Since(t0)
			runtime.ReadMemStats(&m1)
			best = min(best, d)
			bytes, objs = m1.TotalAlloc-m0.TotalAlloc, m1.Mallocs-m0.Mallocs
		}
		return best, bytes, objs
	}
	k := float64(tokens) / 1000
	for _, skel := range []bool{false, true} {
		d, b, o := run(skel)
		name := "full    "
		if skel {
			name = "skeleton"
		}
		t.Logf("%s: %d files, %d tokens: %.1f Mtokens/s, %.0f B and %.1f objects per 1000 tokens",
			name, len(streams), tokens, float64(tokens)/d.Seconds()/1e6, float64(b)/k, float64(o)/k)
	}
}

func countTreeTokens(ts TokenStream) int {
	n := 0
	for i := range ts.Len() {
		tt := ts.Get(i)
		if tt.Group != nil {
			n += 2 + countTreeTokens(tt.Group.Stream)
		} else {
			n++
		}
	}
	return n
}

func walkRs(dir string, f func(string)) {
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		p := dir + "/" + e.Name()
		switch {
		case e.IsDir():
			walkRs(p, f)
		case strings.HasSuffix(p, ".rs"):
			f(p)
		}
	}
}
