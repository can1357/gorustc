package resolve

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"cmd/compile/internal/rust/driver"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/session"
)

// newSession builds a whole-program session from a rustc command line run
// in dir.
func newSession(t testing.TB, dir string, args ...string) *session.Session {
	t.Helper()
	sess, err := driver.NewSession(args, os.Environ(), dir)
	if err != nil {
		t.Fatalf("NewSession %v: %v", args, err)
	}
	return sess
}

func writeFile(t testing.TB, dir, name, src string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// TestExpandFile prints the expansion of $RESOLVE_FILE (edition
// $RESOLVE_EDITION, default 2021): a debugging aid.
func TestExpandFile(t *testing.T) {
	f := os.Getenv("RESOLVE_FILE")
	if f == "" {
		t.Skip("RESOLVE_FILE not set")
	}
	ed := os.Getenv("RESOLVE_EDITION")
	if ed == "" {
		ed = "2021"
	}
	sess := newSession(t, filepath.Dir(f), "--edition="+ed, "--crate-type", "bin", f)
	out, err := UnprettyExpanded(sess)
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout.WriteString(out)
}

// TestEagerStats runs the eager phase for $RESOLVE_FILE and prints per-crate
// statistics: a measuring aid.
func TestEagerStats(t *testing.T) {
	f := os.Getenv("RESOLVE_FILE")
	if f == "" {
		t.Skip("RESOLVE_FILE not set")
	}
	sess := newSession(t, filepath.Dir(f), "--edition=2021", "--crate-type", "bin", f)
	tcx := middle.New(sess)
	t0 := time.Now()
	st, err := RunEager(tcx)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range st.Crates {
		if c.Ran {
			t.Logf("%-28s loaded=%-5v expansions=%7d defs=%7d %6dms", c.Name, c.Loaded, c.Expansions, c.Defs, c.Nanos/1e6)
		}
	}
	el := time.Since(t0)
	runtime.GC()
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	t.Logf("%d of %d crates loaded, %v, live heap after GC %d MB, total alloc %d MB", st.Loaded, len(st.Crates), el, ms.HeapAlloc>>20, ms.TotalAlloc>>20)
	runtime.KeepAlive(tcx)
}

// runPassEdition returns the `//@ edition:` of a test (2021 by default).
func runPassEdition(src []byte) string {
	for _, line := range strings.Split(string(src), "\n") {
		if v, ok := strings.CutPrefix(line, "//@ edition:"); ok {
			return strings.TrimSpace(v)
		}
	}
	return "2021"
}

// TestRunPassExpanded compares the expansion of every program in
// $RESOLVE_RUNPASS (a directory of .rs files) with the output of
// `$RESOLVE_RUSTC -Zunpretty=expanded`. Expected outputs are cached in
// $RESOLVE_CACHE when set.
func TestRunPassExpanded(t *testing.T) {
	dir := os.Getenv("RESOLVE_RUNPASS")
	rustc := os.Getenv("RESOLVE_RUSTC")
	if dir == "" || rustc == "" {
		t.Skip("RESOLVE_RUNPASS / RESOLVE_RUSTC not set")
	}
	cache := os.Getenv("RESOLVE_CACHE")
	files, _ := filepath.Glob(filepath.Join(dir, "*.rs"))
	for _, f := range files {
		f := f
		t.Run(filepath.Base(f), func(t *testing.T) {
			t.Parallel()
			src, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			ed := runPassEdition(src)
			var want []byte
			cf := filepath.Join(cache, filepath.Base(f)+".exp")
			if cache != "" {
				want, _ = os.ReadFile(cf)
			}
			if want == nil {
				cmd := exec.Command(rustc, "-Zunpretty=expanded", "--edition", ed, "--crate-type", "bin", f)
				cmd.Dir = filepath.Dir(f)
				want, err = cmd.Output()
				if err != nil && len(want) == 0 {
					t.Fatalf("rustc: %v", err)
				}
				if cache != "" {
					os.WriteFile(cf, want, 0o644)
				}
			}
			sess := newSession(t, filepath.Dir(f), "--edition="+ed, "--crate-type", "bin", f)
			got, err := UnprettyExpanded(sess)
			if err != nil {
				t.Fatalf("expand: %v", err)
			}
			if got != string(want) {
				if cache != "" {
					os.WriteFile(filepath.Join(cache, filepath.Base(f)+".got"), []byte(got), 0o644)
				}
				t.Errorf("expansion differs from rustc")
			}
		})
	}
}

// runEagerSource writes src as the root of a binary crate (crate name
// "main") in a temporary directory, builds the whole-program session
// (sysroot included) and runs the eager phase. It returns the query
// context and the root crate's resolver.
func runEagerSource(t testing.TB, src, edition string) (*middle.Ctxt, *Resolver) {
	t.Helper()
	dir := t.TempDir()
	f := writeFile(t, dir, "main.rs", src)
	sess := newSession(t, dir, "--edition="+edition, "--crate-type", "bin", f)
	tcx := middle.New(sess)
	if _, err := RunEager(tcx); err != nil {
		t.Fatalf("eager phase: %v", err)
	}
	return tcx, ForCrate(tcx, sess.Graph.Root)
}
