package linker

import (
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestRelinkReplay is the fixture-corpus harness for incremental links:
// GORUSTC_LINKER_REPLAY="<args1> <args2> <output> <log>" names two saved
// link command lines (one argument per line, as a compile with a saving
// `-C linker` wrapper records them) of the same program before and after a
// one-function edit. It links the first incrementally into output, then
// the second, which must patch it, verifies the patched output
// structurally, and appends "patched" or the full-link reason to log.
// Without the variable the test is skipped.
func TestRelinkReplay(t *testing.T) {
	spec := strings.Fields(os.Getenv("GORUSTC_LINKER_REPLAY"))
	if len(spec) != 4 {
		t.Skip("GORUSTC_LINKER_REPLAY not set")
	}
	read := func(path string) []string {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		args := strings.Split(strings.TrimSpace(string(data)), "\n")
		for i := range args {
			if i > 0 && args[i-1] == "-o" {
				args[i] = spec[2]
			}
		}
		return args
	}
	first, second := read(spec[0]), read(spec[1])
	// GORUSTC_LINKER_REPLAY_FULL=n times n full (non-incremental) links
	// of the first command line instead.
	if n, _ := strconv.Atoi(os.Getenv("GORUSTC_LINKER_REPLAY_FULL")); n > 0 {
		var best, total time.Duration
		for i := range n {
			t0 := time.Now()
			if _, err := Link(Config{Args: first}); err != nil {
				t.Fatal(err)
			}
			d := time.Since(t0)
			total += d
			if i == 0 || d < best {
				best = d
			}
		}
		t.Logf("%d full links: mean %v, best %v", n, total/time.Duration(n), best)
		return
	}
	t0 := time.Now()
	if _, err := Link(Config{Args: first, Incremental: true}); err != nil {
		t.Fatal(err)
	}
	t1 := time.Now()
	res, err := Link(Config{Args: second, Incremental: true})
	if err != nil {
		t.Fatal(err)
	}
	t2 := time.Now()
	t.Logf("full incremental link %v, relink %v", t1.Sub(t0), t2.Sub(t1))
	// GORUSTC_LINKER_REPLAY_N=n alternates n more patches between the two
	// versions (for profiling the patch path).
	if n, _ := strconv.Atoi(os.Getenv("GORUSTC_LINKER_REPLAY_N")); n > 0 {
		var worst, total time.Duration
		for i := range n {
			args := first
			if i%2 == 1 {
				args = second
			}
			t3 := time.Now()
			r, err := Link(Config{Args: args, Incremental: true})
			if err != nil {
				t.Fatal(err)
			}
			if !r.Patched {
				t.Fatalf("not patched: %s", r.FullReason)
			}
			d := time.Since(t3)
			total += d
			worst = max(worst, d)
		}
		t.Logf("%d patches: mean %v, worst %v", n, total/time.Duration(n), worst)
		if n%2 == 1 {
			if _, err := Link(Config{Args: second, Incremental: true}); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, x := range res.Timings {
		t.Logf("  %s %v", x.Phase, x.Duration)
	}
	line := "patched"
	if !res.Patched {
		line = "full: " + res.FullReason
	} else if err := verifyPatched(second, ""); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(spec[3], os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	f.WriteString(spec[2] + ": " + line + "\n")
}
