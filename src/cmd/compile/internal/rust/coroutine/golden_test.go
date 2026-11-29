package coroutine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
)

// checkPasses parses before, applies passes in order, and compares the
// result with after (both sides printed and normalized). Both texts are
// rustc MIR dumps (or hand-written MIR in the same syntax).
func checkPasses(t *testing.T, w *world, before, after string, passes ...func(*middle.Ctxt, *mir.Body)) *mir.Body {
	t.Helper()
	b := w.parseMirBody(before)
	for _, p := range passes {
		p(w.tcx, b)
	}
	checkBody(t, w, b, after)
	return b
}

// checkBody compares b with the MIR text want.
func checkBody(t *testing.T, w *world, b *mir.Body, want string) {
	t.Helper()
	got := w.printMir(b)
	exp := w.printMir(w.parseMirBody(want))
	if got != exp {
		t.Errorf("MIR mismatch\n--- got\n%s--- want\n%s--- diff\n%s", got, exp, lineDiff(exp, got))
	}
}

// readTestdata returns the contents of testdata/name.
func readTestdata(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// lineDiff is a minimal line diff (LCS) for test failure messages.
func lineDiff(want, got string) string {
	a := strings.Split(want, "\n")
	b := strings.Split(got, "\n")
	n, m := len(a), len(b)
	lcs := make([][]int, n+1)
	for i := range lcs {
		lcs[i] = make([]int, m+1)
	}
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if a[i] == b[j] {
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
		case i < n && j < m && a[i] == b[j]:
			i++
			j++
		case j < m && (i == n || lcs[i][j+1] >= lcs[i+1][j]):
			sb.WriteString("+ " + b[j] + "\n")
			j++
		default:
			sb.WriteString("- " + a[i] + "\n")
			i++
		}
	}
	return sb.String()
}

// normalizeDump normalizes a rustc dump for comparison with printed MIR.
func normalizeDump(src string) string { return mir.NormalizeForDiff(src) }
