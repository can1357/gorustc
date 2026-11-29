package pipeline

import (
	"bufio"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"cmd/compile/internal/rust/driver"
)

// TestMain lets the test binary stand in for gorustc: the sysroot image
// build compiles and runs its smoke test with os.Executable().
func TestMain(m *testing.M) {
	if os.Getenv("GORUSTC_TEST_AS_COMPILER") == "1" {
		Install()
		os.Exit(driver.Main(os.Args[1:]))
	}
	os.Exit(m.Run())
}

var updateImageGolden = flag.Bool("update-image-excluded", false, "rewrite testdata/image_excluded.golden")

// compileWithImage compiles src (a bin) against the sysroot image under
// cache (built on first use) with extra environment, runs it and returns
// its stdout.
func compileWithImage(t *testing.T, cache, src string, env ...string) string {
	t.Helper()
	dir := t.TempDir()
	in := filepath.Join(dir, "main.rs")
	if err := os.WriteFile(in, []byte(src), 0o666); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "main")
	c := exec.Command(exe, "--edition", "2021", in, "-o", out)
	c.Dir = dir
	c.Env = append(os.Environ(), append([]string{"GORUSTC_TEST_AS_COMPILER=1", "XDG_CACHE_HOME=" + cache,
		"GORUSTC_SYSROOT_CACHE=on", "GORUSTC_SYSROOT_STRICT=1", "GOMAXPROCS=8"}, env...)...)
	if b, err := c.CombinedOutput(); err != nil {
		t.Fatalf("compile: %v\n%s", err, b)
	}
	b, err := exec.Command(out).Output()
	if err != nil {
		t.Fatalf("run: %v\n%s", err, b)
	}
	return string(b)
}

// imageExcluded reads the exclusion list of the single image under cache.
func imageExcluded(t *testing.T, cache string) []string {
	t.Helper()
	ex, _ := filepath.Glob(filepath.Join(cache, "gorustc", "sysroot", "*", "libstd-*.excluded"))
	if len(ex) > 1 {
		t.Fatalf("several images: %v", ex)
	}
	if len(ex) == 0 {
		return nil
	}
	f, err := os.Open(ex[0])
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var lines []string
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		lines = append(lines, sc.Text())
	}
	return lines
}

// exclusionClass is the class of an exclusion line (symbol, item, stage,
// class, reason; tab-separated): unsupported, internal, uses or forced.
// The pin counts classes, not stages, so that moving an exclusion between
// stages does not trip it.
func exclusionClass(line string) string {
	f := strings.SplitN(line, "\t", 5)
	if len(f) < 5 {
		return "malformed"
	}
	return f[3]
}

// TestSysrootImage builds the real sysroot image (slow: tens of seconds),
// checks that a program built against it runs, pins its exclusion list by
// class against testdata/image_excluded.golden (so it cannot grow
// silently; -update-image-excluded rewrites it) and checks that nothing
// every program needs is excluded.
func TestSysrootImage(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the sysroot image")
	}
	cache := t.TempDir()
	const prog = "fn main() { let v: Vec<String> = (1..4).map(|i| format!(\"<{i}>\")).collect(); println!(\"{}\", v.join(\"\")); }\n"
	if got := compileWithImage(t, cache, prog); got != "<1><2><3>\n" {
		t.Fatalf("output %q", got)
	}
	lines := imageExcluded(t, cache)
	counts := map[string]int{}
	for _, l := range lines {
		counts[exclusionClass(l)]++
		item := strings.SplitN(l, "\t", 3)[1]
		for _, p := range []string{"core::fmt::", "alloc::fmt::", "alloc::vec::Vec", "alloc::string::String", "std::io::stdio::", "alloc::collections::", "std::collections::hash"} {
			if strings.HasPrefix(item, p) || strings.HasPrefix(item, "<"+p) {
				t.Errorf("an item every program may need is excluded: %s", l)
			}
		}
		if exclusionClass(l) == "internal" {
			t.Errorf("exclusion due to an internal compiler error: %s", l)
		}
	}
	var keys []string
	for k := range counts {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var got strings.Builder
	for _, k := range keys {
		fmt.Fprintf(&got, "%s %d\n", k, counts[k])
	}
	golden := filepath.Join("testdata", "image_excluded.golden")
	if *updateImageGolden {
		os.MkdirAll("testdata", 0o777)
		if err := os.WriteFile(golden, []byte(got.String()), 0o666); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatalf("%v (run with -update-image-excluded)", err)
	}
	wantCounts := map[string]int{}
	for _, l := range strings.Split(strings.TrimSuffix(string(want), "\n"), "\n") {
		var k string
		var n int
		i := strings.LastIndexByte(l, ' ')
		k = l[:i]
		fmt.Sscan(l[i+1:], &n)
		wantCounts[k] = n
	}
	for k, n := range counts {
		if n > wantCounts[k] {
			t.Errorf("image exclusions grew: %s %d > %d pinned (testdata/image_excluded.golden)", k, n, wantCounts[k])
		}
	}
}

// TestSysrootImageOnDemand forces std's string formatting out of the
// image (GORUSTC_IMAGE_EXCLUDE): a program using it still builds, the
// excluded function and its users compiled into the artifact, and prints
// the same output.
func TestSysrootImageOnDemand(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the sysroot image")
	}
	cache := t.TempDir()
	const prog = "fn main() { let s = format!(\"{}-{:?}\", 42, \"x\"); println!(\"{s} {}\", s.len()); }\n"
	if got := compileWithImage(t, cache, prog, "GORUSTC_IMAGE_EXCLUDE=format_inner"); got != "42-\"x\" 6\n" {
		t.Fatalf("output %q", got)
	}
	forced := 0
	for _, l := range imageExcluded(t, cache) {
		if strings.Contains(strings.SplitN(l, "\t", 2)[0], "format_inner") {
			forced++
		}
	}
	if forced == 0 {
		t.Errorf("format_inner was not excluded from the image")
	}
}
