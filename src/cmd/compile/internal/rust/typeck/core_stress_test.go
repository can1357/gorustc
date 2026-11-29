//go:build typeck_stress

// The stress tool links the whole pipeline; the build tag keeps the
// package's regular tests independent of every other stage.

package typeck_test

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
	"cmd/compile/internal/rust/collect"
	"cmd/compile/internal/rust/consteval"
	layoutcompute "cmd/compile/internal/rust/layout/compute"
	"cmd/compile/internal/rust/lower"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mirbuild"
	"cmd/compile/internal/rust/mirxform"
	"cmd/compile/internal/rust/resolve"
	"cmd/compile/internal/rust/session"
	"cmd/compile/internal/rust/thirbuild"
	"cmd/compile/internal/rust/traits"
	"cmd/compile/internal/rust/typeck"
	"cmd/compile/internal/rust/tyutil"

	"cmd/compile/internal/rust/driver"
)

// TestTypeckCrateStress type-checks every body of a sysroot crate through
// the real front end and prints a histogram of the failures. It is a
// bring-up tool, run on demand:
//
//	GORUSTC_TYPECK_STRESS=core go test -tags typeck_stress -run TestTypeckCrateStress -v cmd/compile/internal/rust/typeck
//
// GORUSTC_TYPECK_STRESS names the crate (core, alloc, std, hashbrown,
// libc, compiler_builtins, std_detect, proc_macro, test, ...: any crate
// loaded by a std program);
// `*` stresses every crate of the session. GORUSTC_TYPECK_STRESS_FILTER
// restricts the bodies to def paths matching a regexp.
// GORUSTC_TYPECK_STRESS_ARGS (one argument per line, or @file) and
// GORUSTC_TYPECK_STRESS_WD replace the generated root crate by a real
// rustc command line, e.g. one captured from `cargo build -v`.
// GORUSTC_TYPECK_STRESS_MANIFEST names a gorustc library manifest (an
// rlib of a cargo build through the gorustc driver) whose crate graph is
// loaded instead. GORUSTC_TYPECK_STRESS_OUT writes the histogram and every failure to a
// file.
// installTypeckStages registers the providers type checking needs (the
// front end, signatures, traits, layouts and const evaluation) — not the
// whole pipeline, so the stress and bench tests do not depend on the
// back-end packages.
var installTypeckStages = sync.OnceFunc(func() {
	collect.Provide()
	traits.Register()
	tyutil.Provide()
	layoutcompute.Register()
	thirbuild.Provide()
	mirbuild.Provide()
	mirxform.Provide()
	lower.Provide(resolve.LoweringResolver)
	typeck.Provide()
	consteval.Provide()
})

// loadStressBodies builds the session of GORUSTC_TYPECK_STRESS (see
// TestTypeckCrateStress), runs the eager phase and returns the typeck roots
// to check.
func loadStressBodies(t *testing.T) (*middle.Ctxt, []base.DefId, string) {
	crate := os.Getenv("GORUSTC_TYPECK_STRESS")
	if crate == "" {
		t.Skip("set GORUSTC_TYPECK_STRESS=<crate> to run")
	}
	var filter *regexp.Regexp
	if f := os.Getenv("GORUSTC_TYPECK_STRESS_FILTER"); f != "" {
		filter = regexp.MustCompile(f)
	}
	installTypeckStages()
	var args []string
	env := os.Environ()
	wd := os.Getenv("GORUSTC_TYPECK_STRESS_WD")
	if mf := os.Getenv("GORUSTC_TYPECK_STRESS_MANIFEST"); mf != "" {
		m, err := driver.ReadManifest(mf)
		if err != nil {
			t.Fatal(err)
		}
		args, env, wd = manifestArgs(m), m.Env, m.WorkDir
	} else if a := os.Getenv("GORUSTC_TYPECK_STRESS_ARGS"); a != "" {
		// A full rustc command line, one argument per line (or @file).
		if strings.HasPrefix(a, "@") {
			b, err := os.ReadFile(a[1:])
			if err != nil {
				t.Fatal(err)
			}
			a = string(b)
		}
		for _, l := range strings.Split(a, "\n") {
			if l = strings.TrimRight(l, "\r"); l != "" {
				args = append(args, l)
			}
		}
	} else {
		dir := t.TempDir()
		src := filepath.Join(dir, "stress.rs")
		// The root crate loads the crate under test: core and alloc
		// through a no_std crate, everything else through std (proc_macro
		// and test are not in std's graph and need an explicit extern
		// crate).
		var root string
		switch crate {
		case "core":
			root = "#![no_std]\n"
		case "alloc":
			root = "#![no_std]\nextern crate alloc;\n"
		case "proc_macro":
			root = "extern crate proc_macro;\n"
		case "test":
			root = "#![feature(test)]\nextern crate test;\n"
		}
		if err := os.WriteFile(src, []byte(root), 0o644); err != nil {
			t.Fatal(err)
		}
		args = []string{"--edition", "2024", "--crate-type", "lib", "--crate-name", "stress", "-C", "panic=abort", src}
		wd = dir
	}
	sess, err := driver.NewSession(args, env, wd)
	if err != nil {
		t.Fatal(err)
	}
	tcx := middle.New(sess)
	if _, err := resolve.RunEager(tcx); err != nil {
		t.Fatal(err)
	}
	var defs []base.DefId
	found := false
	for _, c := range sess.Graph.Crates {
		if crate != "*" && c.Name != crate {
			continue
		}
		found = true
		for _, d := range tcx.HirCrateItems(c.Num).BodyOwners {
			// Like rustc's check_crate, anonymous constants are
			// type-checked on demand only (their type is fed by the
			// enclosing body).
			if tcx.DefKind(d) != base.DefAnonConst && tcx.TypeckRoot(d) == d && (filter == nil || filter.MatchString(typeck.SafeDefPathStrForTest(tcx, d))) {
				defs = append(defs, d)
			}
		}
	}
	if !found {
		t.Fatalf("crate %s not in the session", crate)
	}

	return tcx, defs, crate
}

func TestTypeckCrateStress(t *testing.T) {
	tcx, defs, crate := loadStressBodies(t)
	type failure struct{ def, msg string }
	var (
		mu       sync.Mutex
		failures []failure
		next     int
		nodes    int
		wg       sync.WaitGroup
	)
	digits := regexp.MustCompile(`[0-9]+`)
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
								if len(ice.Stack) > 0 {
									// GORUSTC_BACKTRACE=1 records the Go stack.
									msg += "\n" + string(ice.Stack)
								}
								if ice.Unsupported {
									msg = "unsupported: " + msg
								}
							}
							mu.Lock()
							failures = append(failures, failure{typeck.SafeDefPathStrForTest(tcx, d), msg})
							mu.Unlock()
						}
					}()
					n := tcx.Typeck(d).NodeTypes().Len()
					mu.Lock()
					nodes += n
					mu.Unlock()
				}()
			}
		}(tcx.Fork())
	}
	wg.Wait()

	// Bucket by message with paths, numbers and types collapsed.
	buckets := map[string][]failure{}
	for _, f := range failures {
		key := f.msg
		if i := strings.Index(key, " (while type-checking"); i >= 0 {
			key = key[:i]
		}
		if i := strings.Index(key, " at "); i >= 0 {
			key = key[:i]
		}
		key = digits.ReplaceAllString(key, "N")
		buckets[key] = append(buckets[key], f)
	}
	keys := make([]string, 0, len(buckets))
	for k := range buckets {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return len(buckets[keys[i]]) > len(buckets[keys[j]]) })
	var sb strings.Builder
	fmt.Fprintf(&sb, "%s: %d bodies (%d typed nodes), %d failures, %d buckets\n", crate, len(defs), nodes, len(failures), len(keys))
	for _, k := range keys {
		fs := buckets[k]
		fmt.Fprintf(&sb, "[%d] %s\n    e.g. %s: %s\n", len(fs), k, fs[0].def, fs[0].msg)
	}
	t.Log(sb.String())
	if out := os.Getenv("GORUSTC_TYPECK_STRESS_OUT"); out != "" {
		var all strings.Builder
		for _, f := range failures {
			fmt.Fprintf(&all, "%s\t%s\n", f.def, f.msg)
		}
		os.WriteFile(out, []byte(sb.String()+"\n"+all.String()), 0o644)
	}
}

// manifestArgs is the rustc command line of a gorustc library manifest
// (a copy of resolve/pi_test.go's).
func manifestArgs(m *driver.Manifest) []string {
	args := []string{"--crate-type", "lib", "--crate-name", m.Name, "--edition", m.Edition.String(),
		"--target", "x86_64-unknown-linux-gnu", "-C", "opt-level=3"}
	if m.Panic == session.PanicAbort {
		args = append(args, "-C", "panic=abort")
	}
	for _, c := range m.Cfgs {
		if c.HasValue {
			args = append(args, "--cfg", c.Name+"=\""+c.Value+"\"")
		} else {
			args = append(args, "--cfg", c.Name)
		}
	}
	for _, e := range m.Externs {
		name := e.Name
		var opts []string
		if e.NoPrelude {
			opts = append(opts, "noprelude")
		}
		if e.Private {
			opts = append(opts, "priv")
		}
		if len(opts) > 0 {
			name = strings.Join(opts, ",") + ":" + name
		}
		if e.Path != "" {
			name += "=" + e.Path
		}
		args = append(args, "--extern", name)
	}
	for _, sp := range m.SearchPaths {
		args = append(args, "-L", sp.Kind.String()+"="+sp.Dir)
	}
	return append(args, m.RootFile)
}
