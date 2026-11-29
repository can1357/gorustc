// The codec stress test links the whole pipeline; it is behind a build tag
// so that this package's unit tests do not depend on every stage building.

//go:build mircodec_stress

package mirutil_test

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/codec"
	"cmd/compile/internal/rust/driver"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/mirutil"
	"cmd/compile/internal/rust/pipeline"
	"cmd/compile/internal/rust/resolve"
	"cmd/compile/internal/rust/ty"
)

type stressHooks struct {
	hir.RawCodecHooks
	tcx *middle.Ctxt
}

func (h stressHooks) AdtDef(d base.DefId) *ty.AdtDef { return h.tcx.AdtDef(d) }
func (h stressHooks) AllocMap() *mir.AllocMap        { return h.tcx.AllocMap() }

var (
	stressAllocRE = regexp.MustCompile(`\balloc[0-9]+\b`)
	allocNumRE    = regexp.MustCompile(`^[0-9]+|\balloc[0-9]+`)
)

// normalizeAllocs renumbers allocation ids by first appearance and sorts
// the allocation sections, which is all a roundtrip may change.
func normalizeAllocs(s string) string {
	ids := map[string]string{}
	s = stressAllocRE.ReplaceAllStringFunc(s, func(a string) string {
		if n, ok := ids[a]; ok {
			return n
		}
		n := "alloc" + strconv.Itoa(len(ids)+1)
		ids[a] = n
		return n
	})
	// Allocation sections that the body text does not mention (string
	// constants print as literals) are numbered by section order, which
	// follows the raw ids: compare the sections as a set with their ids
	// erased. Their content is checked exactly by re-encoding.
	parts := strings.Split(s, "\n\nalloc")
	for i := range parts {
		parts[i] = strings.TrimRight(parts[i], "\n")
		if i > 0 {
			parts[i] = allocNumRE.ReplaceAllString(parts[i], "allocN")
		}
	}
	sort.Strings(parts[1:])
	return strings.Join(parts, "\n\nalloc")
}

// TestBodyCodecCrateStress roundtrips the final MIR (optimized_mir,
// mir_for_ctfe and promoted_mir) of every body of a sysroot crate through
// the MIR codec and checks that each decoded body prints identically and
// re-encodes to the same bytes; it reports encoded size, decode time and
// decode allocation per body. Run on demand:
//
//	GORUSTC_MIRCODEC_STRESS=core go test -tags mircodec_stress -run TestBodyCodecCrateStress -v cmd/compile/internal/rust/mirutil
//
// GORUSTC_MIRCODEC_STRESS names the crate (core, alloc, std, ...) or a
// program (a path ending in .rs) whose own bodies are checked;
// GORUSTC_MIRCODEC_STRESS_FILTER restricts the bodies to def paths
// matching a regexp. Bodies whose MIR cannot be computed today are
// counted and skipped.
func TestBodyCodecCrateStress(t *testing.T) {
	crate := os.Getenv("GORUSTC_MIRCODEC_STRESS")
	if crate == "" {
		t.Skip("set GORUSTC_MIRCODEC_STRESS=<crate> to run")
	}
	var filter *regexp.Regexp
	if f := os.Getenv("GORUSTC_MIRCODEC_STRESS_FILTER"); f != "" {
		filter = regexp.MustCompile(f)
	}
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
	crateType, edition := "lib", "2024"
	if strings.HasSuffix(crate, ".rs") {
		// A fixture: its own bodies (the root crate), in the edition its
		// `//@ edition:` header asks for.
		src, crate, crateType = crate, "stress", "bin"
		data, err := os.ReadFile(src)
		if err != nil {
			t.Fatal(err)
		}
		if m := regexp.MustCompile(`(?m)^//@ edition: *(\S+)`).FindSubmatch(data); m != nil {
			edition = string(m[1])
		}
	} else if err := os.WriteFile(src, []byte(root), 0o644); err != nil {
		t.Fatal(err)
	}
	args := []string{"--edition", edition, "--crate-type", crateType, "--crate-name", "stress", "-C", "panic=abort", src}
	sess, err := driver.NewSession(args, os.Environ(), dir)
	if err != nil {
		t.Fatal(err)
	}
	tcx := middle.New(sess)
	if _, err := resolve.RunEager(tcx); err != nil {
		t.Fatal(err)
	}
	pathOf := func(d base.DefId) string { return tcx.CrateName(d.Krate) + tcx.DefPath(d).StringNoCrateVerbose() }
	var defs, anonConsts []base.DefId
	for _, c := range sess.Graph.Crates {
		if c.Name != crate {
			continue
		}
		for _, d := range tcx.HirCrateItems(c.Num).BodyOwners {
			if filter != nil && !filter.MatchString(pathOf(d)) {
				continue
			}
			if tcx.DefKind(d) == base.DefAnonConst {
				anonConsts = append(anonConsts, d)
			} else {
				defs = append(defs, d)
			}
		}
	}
	if len(defs)+len(anonConsts) == 0 {
		t.Fatalf("no bodies of crate %s", crate)
	}

	// Compute the final bodies in parallel.
	type named struct {
		name string
		body *mir.Body
	}
	var (
		mu     sync.Mutex
		bodies []named
		failed int
	)
	for _, list := range [][]base.DefId{defs, anonConsts} {
		var next int
		var wg sync.WaitGroup
		for range runtime.GOMAXPROCS(0) {
			wg.Add(1)
			go func(tcx *middle.Ctxt) {
				defer wg.Done()
				for {
					mu.Lock()
					i := next
					next++
					mu.Unlock()
					if i >= len(list) {
						return
					}
					d := list[i]
					var got []named
					ok := func() (ok bool) {
						defer func() {
							if r := recover(); r != nil {
								ok = false
							}
						}()
						if !tcx.IsMirAvailable(d) {
							return true
						}
						cc, isConst := tcx.HirBodyConstContext(d)
						if isConst {
							got = append(got, named{pathOf(d) + " (ctfe)", tcx.MirForCtfe(d)})
						}
						if !isConst || cc == hir.ConstContextConstFn {
							got = append(got, named{pathOf(d), tcx.OptimizedMir(d)})
						}
						if tcx.DefKind(d) != base.DefCtor {
							for j, p := range tcx.PromotedMir(d) {
								got = append(got, named{fmt.Sprintf("%s promoted[%d]", pathOf(d), j), p})
							}
						}
						return true
					}()
					mu.Lock()
					if ok {
						bodies = append(bodies, got...)
					} else {
						failed++
					}
					mu.Unlock()
				}
			}(tcx.Fork())
		}
		wg.Wait()
	}
	sort.Slice(bodies, func(i, j int) bool { return bodies[i].name < bodies[j].name })

	h := stressHooks{tcx: tcx}
	encode := func(b *mir.Body) []byte {
		var w codec.Writer
		te := ty.NewEnc(&w, h)
		mir.EncodeBody(te, b, h)
		te.Release()
		return w.Bytes()
	}
	decode := func(data []byte) (*mir.Body, error) {
		td := ty.NewDec(codec.NewReader(data), h)
		defer td.Release()
		return mir.DecodeBody(td, h)
	}

	// Roundtrip and compare.
	encoded := make([][]byte, len(bodies))
	totalBytes, mismatches := 0, 0
	for i, nb := range bodies {
		data := encode(nb.body)
		encoded[i] = data
		totalBytes += len(data)
		got, err := decode(data)
		if err != nil {
			t.Errorf("%s: decode: %v", nb.name, err)
			mismatches++
			continue
		}
		want := normalizeAllocs(mirutil.PrintBody(tcx, nb.body))
		if g := normalizeAllocs(mirutil.PrintBody(tcx, got)); g != want {
			mismatches++
			if mismatches <= 5 {
				t.Errorf("%s: prints differently after a roundtrip:\n--- got\n%s--- want\n%s", nb.name, g, want)
			}
			continue
		}
		if again := encode(got); string(again) != string(data) {
			mismatches++
			if mismatches <= 5 {
				t.Errorf("%s: re-encoding differs (%d vs %d bytes)", nb.name, len(again), len(data))
			}
		}
	}

	// Decode cost: every body once more, timed, with allocation counted.
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	start := time.Now()
	for _, data := range encoded {
		if _, err := decode(data); err != nil {
			t.Fatal(err)
		}
	}
	elapsed := time.Since(start)
	runtime.ReadMemStats(&after)
	n := len(bodies)
	t.Logf("%s: %d bodies (%d owners could not be computed), %d mismatches; %d bytes encoded (%.0f B/body); decode %.1f µs/body, %.0f B and %.1f objects allocated/body",
		crate, n, failed, mismatches, totalBytes, float64(totalBytes)/float64(n),
		float64(elapsed.Microseconds())/float64(n),
		float64(after.TotalAlloc-before.TotalAlloc)/float64(n), float64(after.Mallocs-before.Mallocs)/float64(n))
}
