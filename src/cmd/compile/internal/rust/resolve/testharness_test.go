package resolve

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// TestTestHarnessExpanded compares `--test` expansions (test harness,
// cfg(test)) of testdata/testharness/*.rs with `$RESOLVE_RUSTC --test
// -Zunpretty=expanded` for editions 2018, 2021 and 2024. Both compilers
// get -C panic=abort; rustc also -Zpanic-abort-tests, which gorustc
// implies for abort test builds.
func TestTestHarnessExpanded(t *testing.T) {
	rustc := os.Getenv("RESOLVE_RUSTC")
	if rustc == "" {
		t.Skip("RESOLVE_RUSTC not set")
	}
	files, _ := filepath.Glob("testdata/testharness/*.rs")
	if len(files) == 0 {
		t.Fatal("no test files")
	}
	for _, f := range files {
		abs, err := filepath.Abs(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, ed := range []string{"2018", "2021", "2024"} {
			t.Run(filepath.Base(f)+"/"+ed, func(t *testing.T) {
				t.Parallel()
				dir := filepath.Dir(abs)
				cmd := exec.Command(rustc, "--test", "-C", "panic=abort", "-Zpanic-abort-tests", "-Zunpretty=expanded", "--edition", ed, abs)
				cmd.Dir = dir
				want, err := cmd.Output()
				if err != nil {
					t.Fatalf("rustc: %v", err)
				}
				sess := newSession(t, dir, "--test", "-C", "panic=abort", "--edition="+ed, abs)
				got, err := UnprettyExpanded(sess)
				if err != nil {
					t.Fatalf("expand: %v", err)
				}
				if got != string(want) {
					out := filepath.Join(t.TempDir(), "got.rs")
					os.WriteFile(out, []byte(got), 0o644)
					os.WriteFile(out+".exp", want, 0o644)
					t.Errorf("expansion differs from rustc: diff %s %s.exp", out, out)
				}
			})
		}
	}
}
