package resolve

import (
	"os"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/driver"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/session"
)

// manifestArgs rebuilds a rustc command line for a library crate from the
// gorustc manifest written when cargo compiled it.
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

// TestPiEager runs the eager phase for a crate graph: $RESOLVE_MANIFEST
// names a gorustc library manifest (the root is that library), or
// $RESOLVE_ARGS holds a complete rustc command line (one argument per line)
// run in $RESOLVE_WD with the environment of $RESOLVE_ENV (KEY=VALUE per
// line). It reports time, memory and the slowest crates.
func TestPiEager(t *testing.T) {
	var args, env []string
	wd := os.Getenv("RESOLVE_WD")
	switch {
	case os.Getenv("RESOLVE_MANIFEST") != "":
		m, err := driver.ReadManifest(os.Getenv("RESOLVE_MANIFEST"))
		if err != nil {
			t.Fatal(err)
		}
		args, env, wd = manifestArgs(m), m.Env, m.WorkDir
	case os.Getenv("RESOLVE_ARGS") != "":
		data, err := os.ReadFile(os.Getenv("RESOLVE_ARGS"))
		if err != nil {
			t.Fatal(err)
		}
		args = strings.Split(strings.TrimRight(string(data), "\n"), "\n")
		if e := os.Getenv("RESOLVE_ENV"); e != "" {
			data, err := os.ReadFile(e)
			if err != nil {
				t.Fatal(err)
			}
			env = strings.Split(strings.TrimRight(string(data), "\n"), "\n")
		} else {
			env = os.Environ()
		}
	default:
		t.Skip("RESOLVE_MANIFEST / RESOLVE_ARGS not set")
	}
	sess, err := driver.NewSession(args, env, wd)
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	t.Logf("%d crates", len(sess.Graph.Crates))
	tcx := middle.New(sess)
	t0 := time.Now()
	st, err := RunEager(tcx)
	el := time.Since(t0)
	runtime.GC()
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	t.Logf("live heap after GC %d MB, total alloc %d MB", ms.HeapAlloc>>20, ms.TotalAlloc>>20)
	runtime.KeepAlive(tcx)
	if st != nil {
		cs := append([]CrateStats(nil), st.Crates...)
		sort.Slice(cs, func(i, j int) bool { return cs[i].Nanos > cs[j].Nanos })
		exp, defs := 0, 0
		for _, c := range st.Crates {
			exp += c.Expansions
			defs += c.Defs
		}
		for i := 0; i < len(cs) && i < 15; i++ {
			t.Logf("slow: %-28s %6dms expansions=%7d defs=%7d", cs[i].Name, cs[i].Nanos/1e6, cs[i].Expansions, cs[i].Defs)
		}
		ran := 0
		for _, c := range st.Crates {
			if c.Ran {
				ran++
			}
		}
		t.Logf("total: %v wall, %d expansions, %d defs, heap sys %d MB; %d crates loaded, %d expanded", el, exp, defs, ms.HeapSys>>20, st.Loaded, ran)
	}
	if err != nil {
		// Locate raw positions mentioned in internal errors.
		for _, f := range strings.FieldsFunc(err.Error(), func(r rune) bool { return r < '0' || r > '9' }) {
			if len(f) >= 6 {
				var p uint64
				for _, c := range f {
					p = p*10 + uint64(c-'0')
				}
				t.Logf("pos %s: %s", f, sess.Sources.Loc(base.Span{Lo: base.Pos(p), Hi: base.Pos(p)}))
			}
		}
		t.Fatalf("eager phase: %v", err)
	}
}
