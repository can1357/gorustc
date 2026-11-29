package linker

import (
	"bytes"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"cmd/compile/internal/rust/backend"
)

// TestRealUnitsRandomEdits replays the units of a real gorustc link
// (GORUSTC_LINK_UNITS_DUMP, written by a compile with
// GORUSTC_LINK_DUMP_UNITS) through random behaviour-preserving edits
// handed over as deltas: functions and data grow (forcing moves, FDE and
// LSDA rewrites and re-application of every site that refers to them),
// unreferenced units appear and disappear. After every edit the patched
// output is verified structurally, linked from scratch for comparison, and
// both are run (with GORUSTC_LINK_UNITS_RUN as arguments) and must behave
// identically. GORUSTC_LINK_UNITS_EDITS sets the number of edits (default
// 50). Without a dump the test is skipped.
func TestRealUnitsRandomEdits(t *testing.T) {
	dump := os.Getenv("GORUSTC_LINK_UNITS_DUMP")
	if dump == "" {
		t.Skip("GORUSTC_LINK_UNITS_DUMP not set")
	}
	tmp := t.TempDir()
	dir, args, units, err := loadUnitDump(dump, tmp)
	if err != nil {
		t.Fatal(err)
	}
	edits := 50
	if n, err := strconv.Atoi(os.Getenv("GORUSTC_LINK_UNITS_EDITS")); err == nil {
		edits = n
	}
	runArgs := strings.Fields(os.Getenv("GORUSTC_LINK_UNITS_RUN"))
	withOutput := func(out string) []string {
		a := append([]string(nil), args...)
		for i := range a {
			if i > 0 && a[i-1] == "-o" {
				a[i] = out
			}
		}
		return a
	}
	incr, full := filepath.Join(tmp, "incr"), filepath.Join(tmp, "full")
	run := func(exe string) string {
		cmd := exec.Command(exe, runArgs...)
		cmd.Dir = tmp
		var out bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &out
		err := cmd.Run()
		code := 0
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			code = ee.ExitCode()
		} else if err != nil {
			t.Fatal(err)
		}
		// Test harness timings are not behaviour.
		return fmt.Sprintf("exit %d\n%s", code, finishedIn.ReplaceAllString(out.String(), "finished in X"))
	}
	byName := map[string]int{}
	for i, u := range units {
		byName[u.Name] = i
	}
	all := func() ([]*backend.Unit, error) { return units, nil }
	if res, err := Link(Config{Args: withOutput(incr), Dir: dir, Units: units, Incremental: true}); err != nil || res.Patched {
		t.Fatalf("initial link: %v (patched %v)", err, res.Patched)
	}
	r := rand.New(rand.NewPCG(1, 2))
	pick := func(ok func(u *backend.Unit) bool) int {
		for range 1000 {
			if i := r.IntN(len(units)); ok(units[i]) {
				return i
			}
		}
		return -1
	}
	var dummies []string
	hist := map[string]int{}
	var patchTime, patchCPU time.Duration
	patched := 0
	for step := range edits {
		var delta Delta
		var what string
		switch k := r.IntN(10); {
		case k < 5: // a function grows
			i := pick(func(u *backend.Unit) bool { return u.Kind == backend.UnitFunc && u.Section == "" && u.CFI != nil })
			u := *units[i]
			pad := 1 + r.IntN(96)
			u.Bytes = append(append([]byte(nil), u.Bytes...), bytes.Repeat([]byte{0xcc}, pad)...)
			u.Size = uint64(len(u.Bytes))
			units[i] = &u
			delta.Upsert = append(delta.Upsert, &u)
			what = fmt.Sprintf("grow fn %s by %d", u.Name, pad)
		case k < 8: // a datum grows
			i := pick(func(u *backend.Unit) bool {
				return u.Kind == backend.UnitData && u.Section == "" && !u.ZeroInit && len(u.Bytes) > 0
			})
			u := *units[i]
			pad := 1 + r.IntN(64)
			u.Bytes = append(append([]byte(nil), u.Bytes...), make([]byte, pad)...)
			u.Size += uint64(pad)
			units[i] = &u
			delta.Upsert = append(delta.Upsert, &u)
			what = fmt.Sprintf("grow data %s by %d", u.Name, pad)
		case k < 9 || len(dummies) == 0: // a new unit nothing refers to
			name := fmt.Sprintf("linker_test_dummy_%d", step)
			u := &backend.Unit{Name: name, Kind: backend.UnitData, Linkage: backend.Global, Visibility: backend.Hidden,
				Align: 8, Bytes: []byte(name), Size: uint64(len(name))}
			units = append(units, u)
			byName[name] = len(units) - 1
			dummies = append(dummies, name)
			delta.Upsert = append(delta.Upsert, u)
			what = "add " + name
		default: // remove one of them again
			name := dummies[len(dummies)-1]
			dummies = dummies[:len(dummies)-1]
			i := byName[name]
			units = append(units[:i], units[i+1:]...)
			delete(byName, name)
			for j := i; j < len(units); j++ {
				byName[units[j].Name] = j
			}
			delta.Remove = append(delta.Remove, name)
			what = "remove " + name
		}
		cpu0 := processCPU()
		t0 := time.Now()
		res, err := Link(Config{Args: withOutput(incr), Dir: dir, Incremental: true, Delta: &delta, AllUnits: all})
		if err != nil {
			t.Fatalf("step %d (%s): %v", step, what, err)
		}
		d := time.Since(t0)
		c := processCPU() - cpu0
		if res.Patched {
			patched++
			patchTime += d
			patchCPU += c
			if testing.Verbose() && step < 5 {
				var b strings.Builder
				for _, x := range res.Timings {
					fmt.Fprintf(&b, " %s=%v", x.Phase, x.Duration)
				}
				t.Logf("step %d %s:%s", step, what, b.String())
			}
			hist["patched"]++
			if err := verifyPatchedUnits(withOutput(incr), dir, units); err != nil {
				t.Fatalf("step %d (%s): %v", step, what, err)
			}
		} else {
			hist["full: "+res.FullReason]++
		}
		if _, err := Link(Config{Args: withOutput(full), Dir: dir, Units: units}); err != nil {
			t.Fatal(err)
		}
		if a, b := run(incr), run(full); a != b {
			al, bl := strings.Split(a, "\n"), strings.Split(b, "\n")
			i := 0
			for i < len(al) && i < len(bl) && al[i] == bl[i] {
				i++
			}
			line := func(ls []string) string {
				if i < len(ls) {
					return ls[i]
				}
				return "<end>"
			}
			t.Fatalf("step %d (%s): patched=%v: outputs differ at line %d:\npatched: %q\nfull:    %q", step, what, res.Patched, i+1, line(al), line(bl))
		}
	}
	for k, v := range hist {
		t.Logf("%3d %s", v, k)
	}
	if patched > 0 {
		t.Logf("mean patch link %v (process CPU %v) over %d patches", patchTime/time.Duration(patched), patchCPU/time.Duration(patched), patched)
	}
}

var finishedIn = regexp.MustCompile(`finished in [0-9.]+s`)

// processCPU is the user+system CPU time the process has used.
func processCPU() time.Duration {
	var ru syscall.Rusage
	syscall.Getrusage(syscall.RUSAGE_SELF, &ru)
	return time.Duration(ru.Utime.Nano() + ru.Stime.Nano())
}
