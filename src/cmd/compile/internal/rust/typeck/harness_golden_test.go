package typeck

// The golden runner over testdata/bodies.

import (
	"flag"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"cmd/compile/internal/rust/base"
)

var harnessUpdate = flag.Bool("update", false, "rewrite the golden files of testdata/bodies")

// runGoldenDir runs every dir/X.rs as a crate after testdata/prelude.rs:
// dump is called for each typeck root of the test body (in source order)
// and the concatenation, each section headed `== <name>`, is compared with
// dir/X.golden (rewritten with -update). When dir/X.hir_typed exists, the
// node types of every item are compared with real rustc's (see
// compareHirTyped).
func runGoldenDir(t *testing.T, dir string, dump func(c *testCrate, def base.DefId) string) {
	runGoldenDirExt(t, dir, ".golden", dump, true)
}

// runGoldenDirExt is runGoldenDir with a golden file extension and the
// choice of comparing node types (false compares only the expression
// shapes against the .hir_typed file).
func runGoldenDirExt(t *testing.T, dir, ext string, dump func(c *testCrate, def base.DefId) string, withTypes bool) {
	files, err := filepath.Glob(filepath.Join(dir, "*.rs"))
	if err != nil {
		t.Fatal(err)
	}
	if len(files) == 0 {
		t.Fatalf("harness: no test files in %s", dir)
	}
	for _, f := range files {
		name := strings.TrimSuffix(filepath.Base(f), ".rs")
		t.Run(name, func(t *testing.T) {
			src, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			c := newBodyCrate(t, string(src))
			got := goldenText(c, dump)
			golden := strings.TrimSuffix(f, ".rs") + ext
			if *harnessUpdate {
				if err := os.WriteFile(golden, []byte(got), 0o644); err != nil {
					t.Fatal(err)
				}
			} else if want, err := os.ReadFile(golden); err != nil {
				t.Errorf("harness: %v (run with -update to create it)", err)
			} else if string(want) != got {
				t.Errorf("%s differs:\n%s", golden, lineDiff(string(want), got))
			}
			if typed := strings.TrimSuffix(f, ".rs") + ".hir_typed"; fileExists(typed) {
				compareHirTyped(t, c, typed, withTypes)
			}
		})
	}
}

// goldenText concatenates the dumps of the test body's typeck roots.
func goldenText(c *testCrate, dump func(c *testCrate, def base.DefId) string) string {
	var sb strings.Builder
	for _, d := range c.bodyOwners() {
		if !c.inBody(d) {
			continue
		}
		sb.WriteString("== " + c.describeDef(d) + "\n")
		s := dump(c, d)
		sb.WriteString(s)
		if s != "" && !strings.HasSuffix(s, "\n") {
			sb.WriteString("\n")
		}
	}
	return sb.String()
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// lineDiff renders the first differing lines of want and got.
func lineDiff(want, got string) string {
	wl, gl := strings.Split(want, "\n"), strings.Split(got, "\n")
	for i := 0; i < len(wl) || i < len(gl); i++ {
		var w, g string
		if i < len(wl) {
			w = wl[i]
		}
		if i < len(gl) {
			g = gl[i]
		}
		if w != g {
			return "line " + strconv.Itoa(i+1) + ":\n- " + w + "\n+ " + g
		}
	}
	return "(no line difference)"
}
