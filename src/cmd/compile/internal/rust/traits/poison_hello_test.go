package traits_test

import (
	"os"
	"path/filepath"
	"runtime/debug"
	"testing"

	"cmd/compile/internal/rust/driver"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/pipeline"
	"cmd/compile/internal/rust/resolve"
)

// TestPooledContextsHello type-checks and collects a std hello world with
// inference contexts recycled aggressively: frequent garbage collections
// (which empty sync.Pools) and, when infer's GORUSTC_INFER_POISON=1 is set
// in the environment, released contexts poisoned so that any later use of
// one (or of its fresheners) panics at the use. It catches references to
// inference contexts that outlive their Release:
//
//	GORUSTC_INFER_POISON=1 GORUSTC_TRAITS_POOL_STRESS=3 go test -run TestPooledContextsHello -v cmd/compile/internal/rust/traits
//
// GORUSTC_TRAITS_POOL_STRESS is the number of rounds.
func TestPooledContextsHello(t *testing.T) {
	rounds := 0
	if s := os.Getenv("GORUSTC_TRAITS_POOL_STRESS"); s != "" {
		for _, c := range s {
			rounds = rounds*10 + int(c-'0')
		}
	}
	if rounds == 0 {
		t.Skip("set GORUSTC_TRAITS_POOL_STRESS=<rounds> (and GORUSTC_INFER_POISON=1) to run")
	}
	defer debug.SetGCPercent(debug.SetGCPercent(5))
	pipeline.Install()
	dir := t.TempDir()
	src := filepath.Join(dir, "main.rs")
	if err := os.WriteFile(src, []byte("fn main() { println!(\"hello\"); }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for r := range rounds {
		sess, err := driver.NewSession([]string{"--edition", "2024", "--crate-type", "bin", "--crate-name", "hello", "-C", "panic=abort", src}, os.Environ(), dir)
		if err != nil {
			t.Fatal(err)
		}
		tcx := middle.New(sess)
		if _, err := resolve.RunEager(tcx); err != nil {
			t.Fatal(err)
		}
		tcx.CollectAndPartitionMonoItems()
		if n := sess.Diag.ErrorCount(); n > 0 {
			t.Fatalf("round %d: %d errors", r, n)
		}
	}
}
