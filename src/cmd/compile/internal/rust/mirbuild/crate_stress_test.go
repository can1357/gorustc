// The stress test links the whole pipeline; it is behind a build tag so
// that this package's unit tests do not depend on every other stage
// building.

//go:build mirbuild_stress

package mirbuild_test

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/driver"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/pipeline"
	"cmd/compile/internal/rust/resolve"
)

// TestMirBuiltCrateStress builds the MIR of every body of a sysroot crate
// through the real front end and prints a histogram of the failures. It is
// a bring-up tool, run on demand:
//
//	GORUSTC_MIRBUILD_STRESS=core go test -tags mirbuild_stress -run TestMirBuiltCrateStress -v cmd/compile/internal/rust/mirbuild
//
// GORUSTC_MIRBUILD_STRESS names the crate (core, alloc, std, ... any crate
// loaded by a std program) or `*` for every loaded crate;
// GORUSTC_MIRBUILD_STRESS_FILTER restricts the bodies to def paths
// matching a regexp; GORUSTC_MIRBUILD_STRESS_OUT writes the histogram and
// every failure to a file. With GORUSTC_MIRBUILD_STRESS_PROMOTE set, each
// body is also run through mir_promoted (MIR validation then follows
// GORUSTC_VALIDATE_MIR).
func TestMirBuiltCrateStress(t *testing.T) {
	crate := os.Getenv("GORUSTC_MIRBUILD_STRESS")
	if crate == "" {
		t.Skip("set GORUSTC_MIRBUILD_STRESS=<crate> to run")
	}
	var filter *regexp.Regexp
	if f := os.Getenv("GORUSTC_MIRBUILD_STRESS_FILTER"); f != "" {
		filter = regexp.MustCompile(f)
	}
	promote := os.Getenv("GORUSTC_MIRBUILD_STRESS_PROMOTE") != ""
	pipeline.Install()
	dir := t.TempDir()
	src := filepath.Join(dir, "stress.rs")
	var root string
	switch crate {
	case "core":
		root = "#![no_std]\n"
	case "alloc":
		root = "#![no_std]\nextern crate alloc;\n"
	}
	if err := os.WriteFile(src, []byte(root), 0o644); err != nil {
		t.Fatal(err)
	}
	args := []string{"--edition", "2024", "--crate-type", "lib", "--crate-name", "stress", "-C", "panic=abort", src}
	sess, err := driver.NewSession(args, os.Environ(), dir)
	if err != nil {
		t.Fatal(err)
	}
	tcx := middle.New(sess)
	if _, err := resolve.RunEager(tcx); err != nil {
		t.Fatal(err)
	}
	pathOf := func(tcx *middle.Ctxt, d base.DefId) string {
		return tcx.CrateName(d.Krate) + tcx.DefPath(d).StringNoCrateVerbose()
	}
	// Anonymous constants come last: their type is fed by the enclosing
	// body's type check (rustc builds them on demand), which building
	// the enclosing body runs first.
	var defs, anonConsts []base.DefId
	found := false
	for _, c := range sess.Graph.Crates {
		if crate != "*" && c.Name != crate {
			continue
		}
		if crate == "*" && !tcx.CrateLoaded(c.Num) {
			continue
		}
		found = true
		for _, d := range tcx.HirCrateItems(c.Num).BodyOwners {
			if filter == nil || filter.MatchString(pathOf(tcx, d)) {
				if tcx.DefKind(d) == base.DefAnonConst {
					anonConsts = append(anonConsts, d)
				} else {
					defs = append(defs, d)
				}
			}
		}
	}
	if !found {
		t.Fatalf("crate %s not in the session", crate)
	}

	type failure struct{ def, msg string }
	var (
		mu       sync.Mutex
		failures []failure
		next     int
		blocks   int
		wg       sync.WaitGroup
	)
	total := len(defs) + len(anonConsts)
	for phase, defs := range [][]base.DefId{defs, anonConsts} {
		_ = phase
		next = 0
		for range runtime.GOMAXPROCS(0) {
			wg.Add(1)
			go func(tcx *middle.Ctxt) {
				defer wg.Done()
				for {
					mu.Lock()
					i := next
					next++
					mu.Unlock()
					if i >= len(defs) {
						return
					}
					d := defs[i]
					func() {
						defer func() {
							if r := recover(); r != nil {
								msg := fmt.Sprint(r)
								if ice, ok := r.(*base.ICE); ok {
									msg = ice.Msg
									if ice.Unsupported {
										msg = "unsupported: " + msg
									}
								}
								mu.Lock()
								failures = append(failures, failure{pathOf(tcx, d), msg})
								mu.Unlock()
							}
						}()
						// Constructors are shims, not built from THIR.
						if tcx.DefKind(d) == base.DefCtor {
							return
						}
						n := tcx.MirBuilt(d).Borrow().BasicBlocks.Len()
						if promote {
							tcx.MirPromoted(d)
						}
						mu.Lock()
						blocks += n
						mu.Unlock()
					}()
				}
			}(tcx.Fork())
		}
		wg.Wait()
	}

	digits := regexp.MustCompile(`[0-9]+`)
	buckets := map[string][]failure{}
	for _, f := range failures {
		key := f.msg
		if i := strings.Index(key, " at "); i >= 0 {
			key = key[:i]
		}
		key = digits.ReplaceAllString(key, "N")
		if len(key) > 200 {
			key = key[:200]
		}
		buckets[key] = append(buckets[key], f)
	}
	keys := make([]string, 0, len(buckets))
	for k := range buckets {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if len(buckets[keys[i]]) != len(buckets[keys[j]]) {
			return len(buckets[keys[i]]) > len(buckets[keys[j]])
		}
		return keys[i] < keys[j]
	})
	var sb strings.Builder
	fmt.Fprintf(&sb, "%s: %d bodies (%d blocks), %d failures, %d buckets\n", crate, total, blocks, len(failures), len(keys))
	for _, k := range keys {
		fs := buckets[k]
		fmt.Fprintf(&sb, "[%d] %s\n    e.g. %s: %s\n", len(fs), k, fs[0].def, fs[0].msg)
	}
	t.Log(sb.String())
	if out := os.Getenv("GORUSTC_MIRBUILD_STRESS_OUT"); out != "" {
		var all strings.Builder
		for _, f := range failures {
			fmt.Fprintf(&all, "%s\t%s\n", f.def, f.msg)
		}
		os.WriteFile(out, []byte(sb.String()+"\n"+all.String()), 0o644)
	}
}
