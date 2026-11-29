package lower

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
)

func fixtures(t *testing.T, pattern string) []string {
	files, err := filepath.Glob(filepath.Join("testdata", pattern))
	if err != nil || len(files) == 0 {
		t.Skipf("no fixtures %s", pattern)
	}
	return files
}

// benchSource is a synthetic crate of n functions with loops, matches,
// closures, `?` and formatting.
func benchSource(n int) string {
	var sb strings.Builder
	sb.WriteString("struct P { x: i32, y: i32 }\nenum E { A(i32), B { v: i32 }, C }\n")
	for i := range n {
		fmt.Fprintf(&sb, `fn f%d(p: &P, e: E, v: &[i32]) -> Option<i32> {
    let mut acc = p.x * %d + p.y;
    for (i, x) in v.iter().enumerate() {
        if *x > acc { acc += x * i as i32; } else if let Some(y) = v.get(i + 1) { acc -= y; }
    }
    let k = match e { E::A(n) if n > 0 => n, E::B { v } => v, _ => 0 };
    let c = |z: i32| z + k;
    while acc > 1000 { acc /= 2; }
    let w = v.first()?;
    Some(c(acc) + w)
}
`, i, i)
	}
	return sb.String()
}

// BenchmarkLower measures lowering every owner of a synthetic crate
// (parsing and the test resolver excluded).
func BenchmarkLower(b *testing.B) {
	src := benchSource(benchN)
	c := newTestCrate(b, src, base.Edition2024)
	lines := strings.Count(src, "\n")
	b.ResetTimer()
	for range b.N {
		c.lowerAll()
	}
	b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N)/float64(lines), "ns/line")
}

// BenchmarkPrettyPrint measures printing the lowered synthetic crate.
func BenchmarkPrettyPrint(b *testing.B) {
	src := benchSource(benchN)
	c := newTestCrate(b, src, base.Edition2024)
	infos := c.lowerAll()
	middle.HirOwnerQuery.ProvideFor(c.tcx, func(_ *middle.Ctxt, def base.DefId) *hir.OwnerInfo { return infos[def] })
	lines := strings.Count(src, "\n")
	b.ResetTimer()
	for range b.N {
		PrettyPrintCrate(c.tcx, c.krate, hir.PrettyOptions{SourceMap: c.sm, File: c.file})
	}
	b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N)/float64(lines), "ns/line")
}

var benchN = 2000
