package expand

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"cmd/compile/internal/rust/base"
)

// t0Dir holds the graded `#![no_core]` programs.
const t0Dir = "../../../../../../../tests/run-pass"

// TestT0Differential expands every t0 program with the fake resolver and
// compares the pretty-printed result with `rustc -Zunpretty=expanded`
// (goldens in testdata/t0, regenerated with -update).
func TestT0Differential(t *testing.T) {
	files, _ := filepath.Glob(filepath.Join(t0Dir, "t0-*.rs"))
	if len(files) == 0 {
		t.Skip("no t0 fixtures")
	}
	for _, f := range files {
		name := strings.TrimSuffix(filepath.Base(f), ".rs")
		t.Run(name, func(t *testing.T) {
			abs, _ := filepath.Abs(f)
			golden := filepath.Join("testdata/t0", name+".expanded")
			if *update {
				os.MkdirAll("testdata/t0", 0o755)
				os.WriteFile(golden, []byte(rustcExpanded(t, abs, "2021")), 0o644)
			}
			want, err := os.ReadFile(golden)
			if err != nil {
				t.Skip("no golden (run with -update)")
			}
			res, sm, _, err := expandFile(t, testCrate{root: abs, edition: base.Edition2021})
			if err != nil {
				t.Fatalf("expand: %v", err)
			}
			got := printExpanded(res, sm, abs)
			if got != string(want) {
				t.Errorf("mismatch with rustc: %s", diffLines(string(want), got))
			}
		})
	}
}
