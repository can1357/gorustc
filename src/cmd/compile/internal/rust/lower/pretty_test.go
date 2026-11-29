package lower

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
)

// printCrate lowers c through the hir_owner query and pretty-prints it.
func (c *testCrate) printCrate(ed base.Edition) string {
	middle.HirOwnerQuery.ProvideFor(c.tcx, func(tcx *middle.Ctxt, def base.DefId) *hir.OwnerInfo {
		return LowerOwner(tcx, c, def)
	})
	return PrettyPrintCrate(c.tcx, c.krate, hir.PrettyOptions{
		SourceMap: c.sm,
		File:      c.file,
		EditionOf: func(base.Span) base.Edition { return ed },
	})
}

// TestPrettyT0Fixtures compares the printed HIR of every #![no_core]
// fixture with rustc's -Zunpretty=hir output.
func TestPrettyT0Fixtures(t *testing.T) {
	for _, f := range fixtures(t, "t0/*.expanded.rs") {
		name := strings.TrimSuffix(filepath.Base(f), ".expanded.rs")
		t.Run(name, func(t *testing.T) {
			src, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			want, err := os.ReadFile(filepath.Join("testdata", "t0", name+".hir"))
			if err != nil {
				t.Fatal(err)
			}
			c := newTestCrate(t, string(src), base.Edition2021)
			got := c.printCrate(base.Edition2021)
			if got == string(want) {
				return
			}
			if NormalizeHir(got) != NormalizeHir(string(want)) {
				t.Errorf("HIR differs from rustc (-want +got):\n%s", diffLines(string(want), got))
			}
		})
	}
}

var editionLine = regexp.MustCompile(`(?m)^// edition: *(\d+)`)

// snippetEdition reads a snippet's `// edition: N` line (default 2024).
func snippetEdition(src string) base.Edition {
	m := editionLine.FindStringSubmatch(src)
	if m == nil {
		return base.Edition2024
	}
	return map[string]base.Edition{"2015": base.Edition2015, "2018": base.Edition2018,
		"2021": base.Edition2021, "2024": base.Edition2024}[m[1]]
}

// TestPrettySnippets lowers rustc's -Zunpretty=expanded output of every
// snippet and compares its printed HIR with rustc's -Zunpretty=hir:
// byte-identical, or (for snippets with lifetimes) identical after
// normalizeHir.
func TestPrettySnippets(t *testing.T) {
	exact, normalized := 0, 0
	for _, f := range fixtures(t, "snippets/*.rs") {
		name := strings.TrimSuffix(filepath.Base(f), ".rs")
		t.Run(name, func(t *testing.T) {
			src, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			stem := strings.TrimSuffix(f, ".rs")
			exp, err1 := os.ReadFile(stem + ".expanded")
			want, err2 := os.ReadFile(stem + ".hir")
			if err1 != nil || err2 != nil || len(want) == 0 {
				t.Fatalf("missing goldens for %s (run testdata/regen.sh)", name)
			}
			ed := snippetEdition(string(src))
			// -Zunpretty=expanded adds these attributes for the injected
			// prelude import (and, in edition 2015, for the explicit
			// `extern crate std`); they are not part of the crate.
			input := strings.TrimPrefix(string(exp), "#![feature(prelude_import)]\n")
			if ed == base.Edition2015 {
				input = strings.TrimPrefix(input, "#![no_std]\n")
			}
			input = unprintExpanded(input)
			c := newTestCrate(t, input, ed)
			got := c.printCrate(ed)
			switch {
			case got == string(want):
				exact++
			case NormalizeHir(got) == NormalizeHir(string(want)):
				normalized++
				// Without lifetimes the layout must match too, unless the
				// snippet has comments or the expanded text blank lines:
				// comment positions come from the re-printed expanded
				// text, not the original source.
				hasComments := strings.Contains(string(src), "/*") ||
					strings.Contains(strings.TrimPrefix(string(src), "// edition"), "//") ||
					strings.Contains(input, "\n\n")
				if !strings.Contains(string(want), "'") && !hasComments {
					t.Errorf("layout differs from rustc without lifetimes (-want +got):\n%s", diffLines(string(want), got))
				}
			default:
				t.Errorf("HIR differs from rustc (-want +got):\n%s", diffLines(string(want), got))
			}
		})
	}
	t.Logf("snippets: %d byte-identical, %d identical after lifetime normalization", exact, normalized)
}

// diffLines is a small line diff (LCS) for test failure messages.
func diffLines(a, b string) string {
	if a == b {
		return ""
	}
	x := strings.Split(a, "\n")
	y := strings.Split(b, "\n")
	n, m := len(x), len(y)
	lcs := make([][]int32, n+1)
	for i := range lcs {
		lcs[i] = make([]int32, m+1)
	}
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if x[i] == y[j] {
				lcs[i][j] = lcs[i+1][j+1] + 1
			} else {
				lcs[i][j] = max(lcs[i+1][j], lcs[i][j+1])
			}
		}
	}
	var sb strings.Builder
	i, j := 0, 0
	for i < n || j < m {
		switch {
		case i < n && j < m && x[i] == y[j]:
			i++
			j++
		case j < m && (i == n || lcs[i][j+1] >= lcs[i+1][j]):
			sb.WriteString("+" + y[j] + "\n")
			j++
		default:
			sb.WriteString("-" + x[i] + "\n")
			i++
		}
	}
	return sb.String()
}

func TestNormalizeHir(t *testing.T) {
	for _, tt := range [][2]string{
		{"fn entries_for<'a>(x: &'a u8) -> Cow<'a, [i32]> { x }", "fn entries_for(x: &u8) -> Cow<[i32]> { x }"},
		{"type Item<'a> where Self: 'a = &'a u8;", "type Item where Self = &u8;"},
		{"fn f<T>(c: Cow<'_, [i32]>) where T: 'static + Clone { }", "fn f<T>(c: Cow<[i32]>) where T: Clone { }"},
		{"let mut c: Cow<, [i32]> = x; let d: Cow<'_,\n [i32]>;", "let mut c: Cow<[i32]> = x; let d: Cow<[i32]>;"},
		{"fn hr<F>(f: F) where F: for<'x> Fn(&'x u8) -> &'x u8 { }", "fn hr<F>(f: F) where F: Fn(&u8) -> &u8 { }"},
		{`let q = '"'; let b = '\\'; let e = '\''; let u = 'é'; let r = r#"a"b'x"#; f::<for<'a> fn(&'a str)>`,
			`let q = '"'; let b = '\\'; let e = '\''; let u = 'é'; let r = r#"a"b'x"#; f::<fn(&str)>`},
		{"impl X for Y { } 'l: loop { break 'l; } let c = 'c';", "impl X for Y { } 'l: loop { break 'l; } let c = 'c';"},
	} {
		if a, b := NormalizeHir(tt[0]), NormalizeHir(tt[1]); a != b {
			t.Errorf("NormalizeHir(%q) = %q, want %q", tt[0], a, b)
		}
	}
}
