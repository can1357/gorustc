package syntax

import (
	"fmt"
	"sync"
	"testing"
	"unsafe"

	"cmd/compile/internal/rust/base"
)

func TestSymbolIntern(t *testing.T) {
	if Intern("") != 0 || Symbol(0).String() != "" {
		t.Fatalf("empty symbol")
	}
	a, b := Intern("hello_sym"), Intern("hello_"+"sym")
	if a != b || a.String() != "hello_sym" {
		t.Fatalf("Intern: %d %d %q", a, b, a.String())
	}
	// Concurrent interning from many goroutines agrees on every symbol
	// and crosses chunk boundaries.
	const workers, n = 8, 3 * symChunkLen
	res := make([][]Symbol, workers)
	var wg sync.WaitGroup
	for w := range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res[w] = make([]Symbol, n)
			for i := range n {
				res[w][i] = Intern(fmt.Sprintf("conc_%d", (i*7+w)%n))
			}
		}()
	}
	wg.Wait()
	want := map[string]Symbol{}
	for w := range workers {
		for i, s := range res[w] {
			name := fmt.Sprintf("conc_%d", (i*7+w)%n)
			if s.String() != name {
				t.Fatalf("symbol %d is %q, want %q", s, s.String(), name)
			}
			if p, ok := want[name]; ok && p != s {
				t.Fatalf("%q interned as %d and %d", name, p, s)
			}
			want[name] = s
		}
	}
}

func TestTokenSize(t *testing.T) {
	if sz := unsafe.Sizeof(Token{}); sz != 20 {
		t.Errorf("Token is %d bytes, want 20", sz)
	}
	if sz := unsafe.Sizeof(TokenTree{}); sz != 32 {
		t.Errorf("TokenTree is %d bytes, want 32", sz)
	}
}

func TestNtTable(t *testing.T) {
	id := base.Ident{Name: "x", Span: base.Span{Lo: 5, Hi: 6, Ctxt: 2}}
	tok := NewNtIdentToken(id, IdentNormal).WithSpan(base.Span{Lo: 1, Hi: 3})
	if !tok.IsInterpolated() || tok.UninterpolatedSpan() != id.Span || tok.Name() != "x" || tok.Sym() != Intern("x") {
		t.Fatalf("nt token %+v", tok)
	}
	if u := tok.Uninterpolate(); u.IsInterpolated() || u != NewIdentToken("x", IdentNormal, id.Span) {
		t.Fatalf("uninterpolated %+v", u)
	}
	// A literal with one raw `#` (b == 1) is not interpolated.
	lit := NewLitToken(Lit{Kind: LitStrRaw, N: 1, Symbol: "s"}, base.Span{})
	if lit.IsInterpolated() || lit.Lit().Symbol != "s" {
		t.Fatalf("raw literal %+v", lit)
	}
}
