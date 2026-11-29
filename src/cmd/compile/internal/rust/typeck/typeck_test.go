package typeck

import (
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"cmd/compile/internal/rust/base"
)

// TestTypeckBodies type-checks every testdata/bodies/X.rs file, compares the
// DumpResults dump of each typeck root with X.golden (regenerate with
// -update) and every expression's type with real rustc's X.hir_typed.
// Line numbers in the goldens (node positions and closure spans) are
// relative to the body file, so prelude edits do not change them.
func TestTypeckBodies(t *testing.T) {
	preludeLines := strings.Count(harnessPrelude(t), "\n")
	// Node positions (`@L:C`) and closure spans in types
	// (`{closure@t.rs:L:C: L:C}`).
	lineRe := regexp.MustCompile(`@(\d+):|t\.rs:(\d+):(\d+): (\d+):`)
	rebase := func(s string) string {
		n, _ := strconv.Atoi(s)
		return strconv.Itoa(n - preludeLines)
	}
	runGoldenDir(t, filepath.Join("testdata", "bodies"), func(c *testCrate, def base.DefId) string {
		return lineRe.ReplaceAllStringFunc(DumpResults(c.tcx, def), func(m string) string {
			g := lineRe.FindStringSubmatch(m)
			if g[1] != "" {
				return "@" + rebase(g[1]) + ":"
			}
			return "t.rs:" + rebase(g[2]) + ":" + g[3] + ": " + rebase(g[4]) + ":"
		})
	})
}
