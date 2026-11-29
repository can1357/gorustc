package traits_test

import (
	"os"
	"path/filepath"
	"testing"

	"cmd/compile/internal/rust/driver"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/pipeline"
	"cmd/compile/internal/rust/resolve"
	"cmd/compile/internal/rust/traits"
)

// TestCacheStatsHello runs the analysis and mono collection of a std hello
// world and prints the global trait cache statistics:
//
//	GORUSTC_TRAITS_STATS=1 go test -run TestCacheStatsHello -v cmd/compile/internal/rust/traits
func TestCacheStatsHello(t *testing.T) {
	if os.Getenv("GORUSTC_TRAITS_STATS") == "" {
		t.Skip("set GORUSTC_TRAITS_STATS=1 to run")
	}
	pipeline.Install()
	dir := t.TempDir()
	src := filepath.Join(dir, "main.rs")
	if err := os.WriteFile(src, []byte("fn main() { println!(\"hello\"); }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sess, err := driver.NewSession([]string{"--edition", "2024", "--crate-type", "bin", "--crate-name", "hello", "-C", "panic=abort", src}, os.Environ(), dir)
	if err != nil {
		t.Fatal(err)
	}
	tcx := middle.New(sess)
	if _, err := resolve.RunEager(tcx); err != nil {
		t.Fatal(err)
	}
	tcx.CollectAndPartitionMonoItems()
	t.Log("\n" + traits.CacheStats(tcx))
}
