package syntax

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"

	"cmd/compile/internal/rust/base"
)

// Expected strings in testdata/print_ast_exprs.golden come from real rustc:
// each snippet E is expanded as `assert!(E)` with -Zunpretty=expanded and
// the "assertion failed: ..." message (rustc's expr_to_string) is extracted.
// Regenerate with GORUSTC_PRETTY_REGEN=1 (needs $GORUSTC_TC/bin/rustc).

const prettyTC = "/.rustup/toolchains/nightly-2026-11-08-x86_64-unknown-linux-gnu"

func rustcPath() string {
	if tc := os.Getenv("GORUSTC_TC"); tc != "" {
		return filepath.Join(tc, "bin/rustc")
	}
	home, _ := os.UserHomeDir()
	return home + prettyTC + "/bin/rustc"
}

func readLines(t *testing.T, path string) []string {
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
}

var assertMsgRe = regexp.MustCompile(`(?s)panic\("assertion failed: (.*?)"\)`)

// unescapeRustStr reverses `str::escape_debug`/escape_default output.
func unescapeRustStr(s string) string {
	var sb strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c != '\\' || i+1 == len(s) {
			sb.WriteByte(c)
			continue
		}
		i++
		switch s[i] {
		case 'n':
			sb.WriteByte('\n')
		case 't':
			sb.WriteByte('\t')
		case 'r':
			sb.WriteByte('\r')
		case '0':
			sb.WriteByte(0)
		case 'u':
			j := strings.IndexByte(s[i:], '}')
			v, _ := strconv.ParseUint(s[i+2:i+j], 16, 32)
			sb.WriteRune(rune(v))
			i += j
		case 'x':
			v, _ := strconv.ParseUint(s[i+1:i+3], 16, 8)
			sb.WriteByte(byte(v))
			i += 2
		default:
			sb.WriteByte(s[i])
		}
	}
	return sb.String()
}

const exprFeatures = "#![feature(yeet_expr, explicit_tail_calls, try_blocks, coroutines, stmt_expr_attributes, async_for_loop, closure_lifetime_binder, raw_ref_op, gen_blocks, async_closure, let_chains, never_type)]\n"

func TestRegenPrintAstExprs(t *testing.T) {
	if os.Getenv("GORUSTC_PRETTY_REGEN") == "" {
		t.Skip("set GORUSTC_PRETTY_REGEN=1 to regenerate golden files with rustc")
	}
	snippets := readLines(t, "testdata/print_ast_exprs.txt")
	out := make([]string, len(snippets))
	dir := t.TempDir()
	var wg sync.WaitGroup
	sem := make(chan struct{}, 16)
	for i, sn := range snippets {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			f := filepath.Join(dir, fmt.Sprintf("e%d.rs", i))
			os.WriteFile(f, []byte(exprFeatures+"fn f() { assert!("+sn+"); }\n"), 0o666)
			res, _ := exec.Command(rustcPath(), "-Zunpretty=expanded", "--edition", "2024", f).Output()
			m := assertMsgRe.FindSubmatch(res)
			if m == nil {
				out[i] = "!ERROR"
				return
			}
			out[i] = strconv.Quote(unescapeRustStr(string(m[1])))
		}()
	}
	wg.Wait()
	os.WriteFile("testdata/print_ast_exprs.golden", []byte(strings.Join(out, "\n")+"\n"), 0o666)
}

func parseExprForTest(t *testing.T, sm *base.SourceMap, src string) (*Expr, error) {
	f := sm.AddFile("<snippet>", []byte(src), 0, base.Edition2024)
	ts, err := LexFile(f)
	if err != nil {
		return nil, err
	}
	p := NewParser(NewParseSess(sm), ts)
	e, err := p.ParseExpr()
	if err == nil && !p.AtEOF() {
		err = fmt.Errorf("trailing tokens")
	}
	return e, err
}

func TestExprToStringRustc(t *testing.T) {
	snippets := readLines(t, "testdata/print_ast_exprs.txt")
	golden := readLines(t, "testdata/print_ast_exprs.golden")
	if len(golden) != len(snippets) {
		t.Fatalf("golden has %d lines, snippets %d", len(golden), len(snippets))
	}
	sm := base.NewSourceMap()
	ed := func(base.Span) base.Edition { return base.Edition2024 }
	n := 0
	for i, sn := range snippets {
		if golden[i] == "!ERROR" {
			continue
		}
		want, err := strconv.Unquote(golden[i])
		if err != nil {
			t.Fatalf("bad golden line %d: %v", i+1, err)
		}
		e, err := parseExprForTest(t, sm, sn)
		if err != nil {
			t.Errorf("%q: parse error: %v", sn, err)
			continue
		}
		n++
		if got := ExprToString(e, ed); got != want {
			t.Errorf("%q:\n got %q\nwant %q", sn, got, want)
		}
	}
	t.Logf("%d snippets checked", n)
}

func TestPrintAstHandBuilt(t *testing.T) {
	id := func(n string) *Expr {
		return &Expr{Kind: &ExprPath{Path: PathFromIdent(base.Ident{Name: n})}}
	}
	bin := func(op BinOpKind, l, r *Expr) *Expr {
		return &Expr{Kind: &ExprBinary{Op: BinOp{Kind: op}, Lhs: l, Rhs: r}}
	}
	cases := []struct {
		e    *Expr
		want string
	}{
		{bin(BinMul, bin(BinAdd, id("a"), id("b")), id("c")), "(a + b) * c"},
		{bin(BinAdd, id("a"), bin(BinMul, id("b"), id("c"))), "a + b * c"},
		{bin(BinSub, id("a"), bin(BinSub, id("b"), id("c"))), "a - (b - c)"},
		{&Expr{Kind: &ExprCast{Expr: id("x"), Ty: &Ty{Kind: &TyPath{Path: PathFromIdent(base.Ident{Name: "u8"})}}}}, "x as u8"},
		{bin(BinLt, &Expr{Kind: &ExprCast{Expr: id("x"), Ty: &Ty{Kind: &TyPath{Path: PathFromIdent(base.Ident{Name: "u8"})}}}}, id("y")), "(x as u8) < y"},
		{id("type"), "r#type"},
		{&Expr{Kind: &ExprUnary{Op: UnNeg, Expr: bin(BinAdd, id("a"), id("b"))}}, "-(a + b)"},
	}
	for _, c := range cases {
		if got := ExprToString(c.e, nil); got != c.want {
			t.Errorf("got %q want %q", got, c.want)
		}
	}
}

// TestPrettyDifferential compares parse + PrintCrate with
// `rustc -Zunpretty=normal` on a corpus. Enable with
// GORUSTC_PRETTY_DIFF=<list file> (one "edition path" per line); rustc
// outputs are cached under GORUSTC_PRETTY_CACHE.
func TestPrettyDifferential(t *testing.T) {
	list := os.Getenv("GORUSTC_PRETTY_DIFF")
	if list == "" {
		t.Skip("set GORUSTC_PRETTY_DIFF to a corpus list file")
	}
	cache := os.Getenv("GORUSTC_PRETTY_CACHE")
	if cache == "" {
		t.Fatal("GORUSTC_PRETTY_CACHE not set")
	}
	os.MkdirAll(cache, 0o777)
	lines := readLines(t, list)
	var mu sync.Mutex
	pass, skip := 0, 0
	var fails []string
	var wg sync.WaitGroup
	sem := make(chan struct{}, 32)
	for _, ln := range lines {
		edS, path, ok := strings.Cut(ln, " ")
		if !ok {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			res, why := diffOne(cache, edS, path)
			mu.Lock()
			defer mu.Unlock()
			switch res {
			case 0:
				pass++
			case 1:
				skip++
			default:
				fails = append(fails, path+": "+why)
			}
		}()
	}
	wg.Wait()
	for _, f := range fails {
		t.Log(f)
	}
	t.Logf("pass %d, fail %d, skipped (rustc or parse error) %d", pass, len(fails), skip)
	if len(fails) > 0 {
		t.Fail()
	}
}

var editions = map[string]base.Edition{"2015": base.Edition2015, "2018": base.Edition2018,
	"2021": base.Edition2021, "2024": base.Edition2024}

// diffOne returns 0 on match, 1 if the file is skipped, 2 on mismatch.
func diffOne(cache, edS, path string) (int, string) {
	key := strings.ReplaceAll(strings.TrimPrefix(path, "/"), "/", "%") + "." + edS
	cpath := filepath.Join(cache, key)
	want, err := os.ReadFile(cpath)
	if err != nil {
		out, err := exec.Command(rustcPath(), "-Zunpretty=normal", "--edition", edS, path).Output()
		if err != nil {
			out = []byte("!ERROR")
		}
		os.WriteFile(cpath, out, 0o666)
		want = out
	}
	if string(want) == "!ERROR" {
		return 1, ""
	}
	src, err := os.ReadFile(path)
	if err != nil {
		return 1, ""
	}
	sm := base.NewSourceMap()
	f := sm.AddFile(path, src, 0, editions[edS])
	var got string
	var perr error
	func() {
		defer func() {
			if r := recover(); r != nil {
				perr = fmt.Errorf("panic: %v", r)
			}
		}()
		krate, err := ParseFile(NewParseSess(sm), f)
		if err != nil {
			perr = err
			return
		}
		got = PrintCrate(krate, PrintCrateOptions{SourceMap: sm, File: f, Edition: editions[edS]})
		// A skeleton parse printed with forced bodies must print the same.
		sess := NewParseSess(sm)
		skel, err := ParseFileSkeleton(sess, f)
		if err != nil {
			perr = fmt.Errorf("skeleton parse: %v", err)
			return
		}
		forced := PrintCrate(skel, PrintCrateOptions{SourceMap: sm, File: f, Edition: editions[edS],
			ForcedBody: func(l *LazyBody) (*Block, *Expr) {
				if l.Group != nil {
					b, err := l.Parse(sess)
					if err != nil {
						panic(err)
					}
					return b, nil
				}
				e, err := l.ParseExpr(sess)
				if err != nil {
					panic(err)
				}
				return nil, e
			}})
		if forced != got {
			perr = fmt.Errorf("skeleton+ForcedBody print differs from eager print")
		}
	}()
	if perr != nil {
		return 2, "error: " + perr.Error()
	}
	if got == string(want) {
		return 0, ""
	}
	g, w := []byte(got), want
	i := 0
	for i < len(g) && i < len(w) && g[i] == w[i] {
		i++
	}
	line := bytes.Count(w[:i], []byte("\n")) + 1
	ctx := func(b []byte) string {
		lo := bytes.LastIndexByte(b[:i], '\n') + 1
		hi := min(len(b), i+60)
		return string(b[lo:hi])
	}
	return 2, fmt.Sprintf("line %d:\n   got: %q\n  want: %q", line, ctx(g), ctx(w))
}

func TestGatherComments(t *testing.T) {
	sm := base.NewSourceMap()
	src := "#!/bin/x\nfn f() { // trailing\n\n\n    /* a\n       b */ x\n}\n/// doc\n// iso\n"
	f := sm.AddFile("c.rs", []byte(src), 0, base.Edition2021)
	cs := GatherComments(f)
	var got []string
	for _, c := range cs {
		got = append(got, fmt.Sprintf("%d:%d:%q", c.Style, c.Pos-f.Start, c.Lines))
	}
	want := []string{`0:0:["#!/bin/x"]`, `1:18:["// trailing"]`, `3:30:[]`, `3:31:[]`,
		`2:36:["/* a" "   b */"]`, `0:65:["// iso"]`}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("got  %v\nwant %v", got, want)
	}
}

// forcingHook parses lazy bodies on demand for PrintCrateOptions.ForcedBody.
func forcingHook(t testing.TB, sess *ParseSess) func(*LazyBody) (*Block, *Expr) {
	return func(l *LazyBody) (*Block, *Expr) {
		if l.Group != nil {
			b, err := l.Parse(sess)
			if err != nil {
				t.Fatalf("forcing fn body: %v", err)
			}
			return b, nil
		}
		e, err := l.ParseExpr(sess)
		if err != nil {
			t.Fatalf("forcing initializer: %v", err)
		}
		return nil, e
	}
}

// TestPrintForcedLazyBodies checks that a skeleton parse printed with a
// ForcedBody hook is byte-identical to printing the eager parse.
func TestPrintForcedLazyBodies(t *testing.T) {
	src := `// leading comment
#![allow(unused)]

/// Doc.
pub fn long_function_name_to_force_breaking(alpha: u32, beta: u32) -> u32 {
    // inside
    let x = alpha + beta; // trailing
    match x { 0 => 1, _ => { x * 2 } }
}

const C: usize = 1 + 2 * 3;
static mut S: [u8; 4] = [0, 1, 2, 3]; // after static
impl Foo {
    fn m(&self) -> Option<u8> { Some(self.0?) }
    const K: u8 = { 7 };
}
trait T { fn d() {} fn decl(); }
extern "C" { fn ext(); }
fn short() {}
`
	sm := base.NewSourceMap()
	f := sm.AddFile("lazy.rs", []byte(src), 0, base.Edition2021)
	sess := NewParseSess(sm)
	eager, err := ParseFile(sess, f)
	if err != nil {
		t.Fatal(err)
	}
	skel, err := ParseFileSkeleton(sess, f)
	if err != nil {
		t.Fatal(err)
	}
	opts := PrintCrateOptions{SourceMap: sm, File: f, Edition: base.Edition2021}
	want := PrintCrate(eager, opts)
	opts.ForcedBody = forcingHook(t, sess)
	if got := PrintCrate(skel, opts); got != want {
		t.Errorf("forced skeleton print differs:\n got:\n%s\nwant:\n%s", got, want)
	}
}
