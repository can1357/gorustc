package expand

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"cmd/compile/internal/rust/base"
)

// largeSource generates a crate of about 10*n lines mixing plain code,
// cfg-stripped items, macro_rules invocations in several positions and
// builtin derives.
func largeSource(n int) string {
	var sb strings.Builder
	sb.WriteString("macro_rules! add { ($a:expr, $b:expr) => { $a + $b } }\n")
	sb.WriteString("macro_rules! gen { ($n:ident) => { fn $n(x: u32) -> u32 { add!(x, 1) } } }\n")
	for i := range n {
		fmt.Fprintf(&sb, "#[derive(Clone, PartialEq)]\nstruct S%d { a: u32, #[cfg(windows)] w: u8, b: [u8; 4] }\n", i)
		fmt.Fprintf(&sb, "#[cfg(windows)] fn win%d() {}\n", i)
		fmt.Fprintf(&sb, "gen!(g%d);\n", i)
		fmt.Fprintf(&sb, "fn f%d(s: &S%d) -> u32 {\n    let x = add!(s.a, %d);\n    if x > 3 { return add!(x, x); }\n    match x { 0 => 1, _ => x * 2 }\n}\n", i, i, i)
	}
	return sb.String()
}

func TestExpandScaling(t *testing.T) {
	if testing.Short() {
		t.Skip("short")
	}
	var prev time.Duration
	for _, n := range []int{1000, 4000} {
		src := largeSource(n)
		dir := t.TempDir()
		writeTree(t, dir, map[string]string{"lib.rs": src})
		start := time.Now()
		res, _, _, err := expandFile(t, testCrate{root: filepath.Join(dir, "lib.rs"), edition: base.Edition2021})
		d := time.Since(start)
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Count(src, "\n")
		t.Logf("n=%d: %d lines (%d items) parsed+expanded in %v (%.0f lines/s)", n, lines, len(res.Crate.Items), d, float64(lines)/d.Seconds())
		if prev != 0 && d > 10*prev {
			t.Errorf("expansion time grew %v -> %v for 4x input", prev, d)
		}
		prev = d
	}
}

func BenchmarkExpand(b *testing.B) {
	src := largeSource(2000)
	dir := b.TempDir()
	writeTree(b, dir, map[string]string{"lib.rs": src})
	root := filepath.Join(dir, "lib.rs")
	b.ResetTimer()
	for range b.N {
		if _, _, _, err := expandFile(b, testCrate{root: root, edition: base.Edition2021}); err != nil {
			b.Fatal(err)
		}
	}
}
