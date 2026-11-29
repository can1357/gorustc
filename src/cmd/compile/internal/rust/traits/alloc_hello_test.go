package traits_test

import (
	"os"
	"path/filepath"
	"runtime"
	"runtime/pprof"
	"testing"

	"cmd/compile/internal/rust/driver"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/pipeline"
	"cmd/compile/internal/rust/resolve"
	"cmd/compile/internal/rust/traits"
)

// TestAllocProfileHello runs the analysis and mono collection of a std
// hello world with every allocation recorded (MemProfileRate = 1) and
// writes the allocation profile, the query statistics and the trait
// statistics: load-independent bytes and objects per body.
//
//	GORUSTC_TRAITS_ALLOC=/tmp/hello.mem GORUSTC_TRAITS_STATS=1 GORUSTC_QUERY_STATS=1 \
//	  go test -run TestAllocProfileHello -v cmd/compile/internal/rust/traits
//
// Attribute the profile with `go tool pprof -traces -sample_index=alloc_space`
// (or alloc_objects) on the test binary.
func TestAllocProfileHello(t *testing.T) {
	out := os.Getenv("GORUSTC_TRAITS_ALLOC")
	if out == "" {
		t.Skip("set GORUSTC_TRAITS_ALLOC=<profile> to run")
	}
	runtime.MemProfileRate = 1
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
	runtime.GC()
	f, err := os.Create(out)
	if err != nil {
		t.Fatal(err)
	}
	if err := pprof.Lookup("allocs").WriteTo(f, 0); err != nil {
		t.Fatal(err)
	}
	f.Close()
	tcx.WriteQueryStats(os.Stderr)
	if os.Getenv("GORUSTC_QUERY_STATS") != "1" {
		traits.WriteStats(tcx, os.Stderr)
	}
}
