//go:build hircodec_stress

// The stress tests link the whole front end; the build tag keeps the
// package's regular tests independent of the other stages.

package hir_test

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/driver"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/lower"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/pipeline"
	"cmd/compile/internal/rust/resolve"
	"cmd/compile/internal/rust/session"
	"cmd/compile/internal/rust/syntax"
)

// Run on demand:
//
//	go test -tags hircodec_stress -run 'TestOwnerCodecSysroot' -v cmd/compile/internal/rust/hir
//	GORUSTC_HIRCODEC_FIXTURES=$ROOT/tests/run-pass go test -tags hircodec_stress -run TestOwnerCodecFixtures -v -timeout 60m cmd/compile/internal/rust/hir
//	go test -tags hircodec_stress -run 'TestOwnerHashStability|TestOwnerHashEdits' -v cmd/compile/internal/rust/hir

var installOnce sync.Once

func newSession(t *testing.T, args []string, wd string) (*session.Session, *middle.Ctxt) {
	t.Helper()
	installOnce.Do(pipeline.Install)
	sess, err := driver.NewSession(args, os.Environ(), wd)
	if err != nil {
		t.Fatal(err)
	}
	tcx := middle.New(sess)
	if _, err := resolve.RunEager(tcx); err != nil {
		t.Fatal(err)
	}
	return sess, tcx
}

// stdSession loads a lib crate that links std (core, alloc, std, ...).
func stdSession(t *testing.T, src string) (*session.Session, *middle.Ctxt, string) {
	dir := t.TempDir()
	path := filepath.Join(dir, "lib.rs")
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	sess, tcx := newSession(t, []string{"--edition", "2024", "--crate-type", "lib", "--crate-name", "stress", "-C", "panic=abort", path}, dir)
	return sess, tcx, path
}

func crateOwners(tcx *middle.Ctxt, c base.CrateNum) []base.DefId {
	it := tcx.HirCrateItems(c)
	owners := []base.DefId{it.CrateRoot}
	owners = append(owners, it.FreeItems...)
	owners = append(owners, it.TraitItems...)
	owners = append(owners, it.ImplItems...)
	return append(owners, it.ForeignItems...)
}

func rawHooks() hir.RawCodecHooks {
	return hir.RawCodecHooks{RawSpanHooks: syntax.RawSpanHooks{Ids: &syntax.AttrIdGenerator{}}}
}

// decodedCx serves the pretty-printer from decoded owners.
type decodedCx map[base.DefId]*hir.OwnerInfo

func (c decodedCx) Item(id hir.ItemId) *hir.Item { return c[id.OwnerId].OwnerNode().(*hir.Item) }
func (c decodedCx) TraitItem(id hir.TraitItemId) *hir.TraitItem {
	return c[id.OwnerId].OwnerNode().(*hir.TraitItem)
}
func (c decodedCx) ImplItem(id hir.ImplItemId) *hir.ImplItem {
	return c[id.OwnerId].OwnerNode().(*hir.ImplItem)
}
func (c decodedCx) ForeignItem(id hir.ForeignItemId) *hir.ForeignItem {
	return c[id.OwnerId].OwnerNode().(*hir.ForeignItem)
}
func (c decodedCx) Body(id hir.BodyId) *hir.Body { return c[id.HirId.Owner].Nodes.Body(id) }
func (c decodedCx) Attrs(id hir.HirId) []*syntax.Attribute {
	return c[id.Owner].Attrs.Get(id.Local)
}

// roundtripCrate encodes and decodes every owner of crate c, checks the
// debug print and re-encoding of each owner and the `-Zunpretty=hir` text
// of the crate, and returns statistics.
func roundtripCrate(t *testing.T, sess *session.Session, tcx *middle.Ctxt, c base.CrateNum) (owners, bytes int) {
	t.Helper()
	h := rawHooks()
	defs := crateOwners(tcx, c)
	infos := make([]*hir.OwnerInfo, len(defs))
	// Lower in parallel (the expensive part), then check sequentially.
	var wg sync.WaitGroup
	next := make(chan int)
	for range runtime.GOMAXPROCS(0) {
		wg.Add(1)
		go func(tcx *middle.Ctxt) {
			defer wg.Done()
			for i := range next {
				infos[i] = tcx.HirOwnerInfo(defs[i])
			}
		}(tcx.Fork())
	}
	for i := range defs {
		next <- i
	}
	close(next)
	wg.Wait()
	dec := decodedCx{}
	fails := 0
	for i, d := range defs {
		info := infos[i]
		b := hir.EncodeOwner(info, h, hir.EncodeStore)
		bytes += len(b)
		got := hir.DecodeOwner(b, h)
		dec[d] = got
		if want, have := hir.PrintOwner(info.Nodes), hir.PrintOwner(got.Nodes); want != have {
			if fails++; fails <= 5 {
				t.Errorf("%s: printed owner differs after roundtrip:\nwant %s\nhave %s", tcx.DefPathDebugStr(d), want, have)
			}
			continue
		}
		if !reflect.DeepEqual(info.OwnerNode(), got.OwnerNode()) || !sameBodies(info.Nodes, got.Nodes) {
			if fails++; fails <= 5 {
				t.Errorf("%s: decoded tree is not deeply equal to the lowered one", tcx.DefPathDebugStr(d))
			}
			continue
		}
		if b2 := hir.EncodeOwner(got, h, hir.EncodeStore); string(b2) != string(b) {
			if fails++; fails <= 5 {
				t.Errorf("%s: re-encoding differs", tcx.DefPathDebugStr(d))
			}
		}
	}
	if fails > 0 {
		t.Fatalf("crate %d: %d of %d owners failed", c, fails, len(defs))
	}
	cr := sess.Graph.Crate(c)
	opts := hir.PrettyOptions{
		SourceMap:       sess.Sources,
		File:            sess.Sources.FileByPath(cr.RootFile),
		DollarCrateName: resolve.ForCrate(tcx, c).DollarCrateName,
		ParseAttrs:      lower.ParsedAttrs(sess.Sources),
	}
	want := lower.PrettyPrintCrate(tcx, c, opts)
	root := dec[middle.CrateRoot(c)].OwnerNode().(*hir.Crate)
	have := hir.PrettyPrintCrate(dec, root, &opts)
	if want != have {
		wl, hl := strings.Split(want, "\n"), strings.Split(have, "\n")
		for i := range min(len(wl), len(hl)) {
			if wl[i] != hl[i] {
				t.Fatalf("crate %s: -Zunpretty=hir differs at line %d:\nwant %s\nhave %s", cr.Name, i+1, wl[i], hl[i])
			}
		}
		t.Fatalf("crate %s: -Zunpretty=hir differs in length: %d vs %d lines", cr.Name, len(wl), len(hl))
	}
	return len(defs), bytes
}

func TestOwnerCodecSysroot(t *testing.T) {
	sess, tcx, _ := stdSession(t, "")
	names := os.Getenv("GORUSTC_HIRCODEC_CRATES")
	if names == "" {
		names = "core,alloc,std"
	}
	for _, name := range strings.Split(names, ",") {
		found := false
		for _, c := range sess.Graph.Crates {
			if c.Name != name && name != "*" {
				continue
			}
			found = true
			n, b := roundtripCrate(t, sess, tcx, c.Num)
			t.Logf("%s: %d owners roundtripped, %d bytes (%.0f B/owner), -Zunpretty=hir identical", c.Name, n, b, float64(b)/float64(n))
		}
		if !found {
			t.Fatalf("crate %s not in the session", name)
		}
	}
	benchCrate(t, tcx, sess, "core")
}

// benchCrate measures encode and decode of every owner of a crate,
// single-threaded, with allocation counts.
func benchCrate(t *testing.T, tcx *middle.Ctxt, sess *session.Session, name string) {
	var c base.CrateNum
	for _, cr := range sess.Graph.Crates {
		if cr.Name == name {
			c = cr.Num
		}
	}
	defs := crateOwners(tcx, c)
	infos := make([]*hir.OwnerInfo, len(defs))
	nodes := 0
	for i, d := range defs {
		infos[i] = tcx.HirOwnerInfo(d)
		nodes += infos[i].Nodes.NumNodes()
	}
	h := rawHooks()
	blobs := make([][]byte, len(defs))
	start := time.Now()
	total := 0
	for i, info := range infos {
		blobs[i] = hir.EncodeOwner(info, h, hir.EncodeStore)
		total += len(blobs[i])
	}
	encDur := time.Since(start)
	// Decode everything twice (the first pass warms the heap) and measure
	// the second pass; GC stays on, as in a compile.
	for _, b := range blobs {
		hir.DecodeOwner(b, h)
	}
	runtime.GC()
	var m0, m1 runtime.MemStats
	var ru0, ru1 syscall.Rusage
	runtime.ReadMemStats(&m0)
	syscall.Getrusage(syscall.RUSAGE_SELF, &ru0)
	start = time.Now()
	for _, b := range blobs {
		hir.DecodeOwner(b, h)
	}
	decDur := time.Since(start)
	syscall.Getrusage(syscall.RUSAGE_SELF, &ru1)
	runtime.ReadMemStats(&m1)
	cpu := time.Duration(ru1.Utime.Nano()+ru1.Stime.Nano()-ru0.Utime.Nano()-ru0.Stime.Nano()) * time.Nanosecond
	n := float64(len(defs))
	t.Logf("%s: %d owners, %d nodes (%.1f/owner), %d bytes (%.0f B/owner, %.1f B/node)", name, len(defs), nodes, float64(nodes)/n, total, float64(total)/n, float64(total)/float64(nodes))
	t.Logf("%s: encode %v (%.2f µs/owner, %.0f MB/s); decode %v wall, %v CPU incl. GC (%.2f µs/owner wall, %.2f µs/owner CPU, %.0f MB/s, %.2f allocs/owner, %.0f B allocated/owner)",
		name, encDur, float64(encDur.Microseconds())/n, float64(total)/encDur.Seconds()/1e6,
		decDur, cpu, float64(decDur.Microseconds())/n, float64(cpu.Microseconds())/n, float64(total)/decDur.Seconds()/1e6,
		float64(m1.Mallocs-m0.Mallocs)/n, float64(m1.TotalAlloc-m0.TotalAlloc)/n)
}

func TestOwnerCodecFixtures(t *testing.T) {
	dir := os.Getenv("GORUSTC_HIRCODEC_FIXTURES")
	if dir == "" {
		t.Skip("set GORUSTC_HIRCODEC_FIXTURES=<dir of .rs fixtures> to run")
	}
	files, _ := filepath.Glob(filepath.Join(dir, "*.rs"))
	sort.Strings(files)
	ok := 0
	for _, f := range files {
		edition, panicKind, flags := fixtureDirectives(t, f)
		args := append([]string{"--edition", edition, "-C", "panic=" + panicKind, "--crate-type", "bin", "--crate-name", "fixture"}, flags...)
		args = append(args, f)
		t.Run(filepath.Base(f), func(t *testing.T) {
			sess, tcx := newSession(t, args, filepath.Dir(f))
			roundtripCrate(t, sess, tcx, sess.Graph.Root)
			ok++
		})
	}
	t.Logf("%d/%d fixtures: root crate HIR roundtrips with identical -Zunpretty=hir", ok, len(files))
}

func fixtureDirectives(t *testing.T, path string) (edition, panicKind string, flags []string) {
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	edition, panicKind = "2024", "abort"
	for _, l := range strings.Split(string(b), "\n") {
		l = strings.TrimSpace(l)
		if !strings.HasPrefix(l, "//@") {
			continue
		}
		key, val, _ := strings.Cut(strings.TrimSpace(strings.TrimPrefix(l, "//@")), ":")
		val = strings.TrimSpace(val)
		switch key {
		case "edition":
			edition = val
		case "flags":
			flags = append(flags, strings.Fields(val)...)
		case "needs":
			if strings.Contains(val, "unwind") {
				panicKind = "unwind"
			}
		}
	}
	return
}

// hashEnv anchors spans at the owner containing them. The hasher calls it
// from any goroutine, so it serializes its own query context.
type hashEnv struct {
	mu     sync.Mutex
	tcx    *middle.Ctxt
	owners []anchor
}

type anchor struct {
	span base.Span
	dph  uint64
}

func (e *hashEnv) DefPathHash(d base.DefId) uint64 {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.tcx.DefPathHash(d)
}
func (e *hashEnv) SpanAnchor(p base.Pos) (uint64, base.Pos, bool) {
	best := -1
	for i, a := range e.owners {
		if a.span.Lo <= p && p < a.span.Hi && (best < 0 || a.span.Lo >= e.owners[best].span.Lo) {
			best = i
		}
	}
	if best < 0 {
		return 0, 0, false
	}
	return e.owners[best].dph, e.owners[best].span.Lo, true
}

// ownerHashes returns the full, signature and body hashes of the owners
// of crate c, by def path.
func ownerHashes(t *testing.T, sess *session.Session, tcx *middle.Ctxt, c base.CrateNum, parallel bool) map[string][3][16]byte {
	defs := crateOwners(tcx, c)
	env := &hashEnv{tcx: tcx.Fork()}
	for _, d := range defs {
		if n := tcx.HirOwnerNode(d); n != nil {
			if _, synth := n.(*hir.Synthetic); !synth {
				env.owners = append(env.owners, anchor{hir.OwnerSpan(n), tcx.DefPathHash(d)})
			}
		}
	}
	hasher := base.NewStableHasher(sess.Sources, env)
	out := make([][3][16]byte, len(defs))
	work := func(tcx *middle.Ctxt, i int) {
		info := tcx.HirOwnerInfo(defs[i])
		var r [3][16]byte
		for j, mode := range []hir.EncodeMode{hir.EncodeHash, hir.EncodeSignatureHash, hir.EncodeBodyHash} {
			h := &hir.StableHashHooks{Sources: sess.Sources, Base: hir.OwnerSpan(info.OwnerNode()),
				DefPathHash: tcx.DefPathHash, CtxtHash: hasher.CtxtStableHash}
			r[j] = hir.HashOwner(info, h, mode)
		}
		out[i] = r
	}
	if parallel {
		var wg sync.WaitGroup
		next := make(chan int)
		for range runtime.GOMAXPROCS(0) {
			wg.Add(1)
			go func(tcx *middle.Ctxt) {
				defer wg.Done()
				for i := range next {
					work(tcx, i)
				}
			}(tcx.Fork())
		}
		for i := range defs {
			next <- i
		}
		close(next)
		wg.Wait()
	} else {
		for i := range defs {
			work(tcx, i)
		}
	}
	m := map[string][3][16]byte{}
	for i, d := range defs {
		// The def-path hash keys the owner across sessions; the path
		// string is for messages (and the edit test's lookups).
		m[fmt.Sprintf("%016x %s", tcx.DefPathHash(d), tcx.DefPathDebugStr(d))] = out[i]
	}
	return m
}

// TestOwnerHashStability computes the hashes of every core owner in two
// sessions, one sequential at GOMAXPROCS=1 and one parallel.
func TestOwnerHashStability(t *testing.T) {
	crate := os.Getenv("GORUSTC_HIRCODEC_HASH_CRATE")
	if crate == "" {
		crate = "core"
	}
	run := func(procs int, parallel bool) map[string][3][16]byte {
		old := runtime.GOMAXPROCS(procs)
		defer runtime.GOMAXPROCS(old)
		sess, tcx, _ := stdSession(t, "")
		for _, c := range sess.Graph.Crates {
			if c.Name == crate {
				return ownerHashes(t, sess, tcx, c.Num, parallel)
			}
		}
		t.Fatalf("no crate %s", crate)
		return nil
	}
	a := run(1, false)
	procs := min(8, runtime.NumCPU())
	b := run(procs, true)
	if len(a) != len(b) {
		t.Fatalf("owner sets differ: %d vs %d", len(a), len(b))
	}
	diff := 0
	for k, v := range a {
		if b[k] != v {
			if diff++; diff <= 5 {
				t.Errorf("%s: hash differs between sessions", k)
			}
		}
	}
	if diff > 0 {
		t.Fatalf("%d of %d owner hashes differ between two sessions", diff, len(a))
	}
	t.Logf("%s: %d owner hashes identical across two sessions (GOMAXPROCS=1 sequential, GOMAXPROCS=%d parallel)", crate, len(a), procs)
}

const editBase = `
pub fn a(x: u32) -> u32 {
    assert!(x > 0, "x = {}", x);
    let v = [x; 3];
    v.iter().sum::<u32>() + 1
}

pub fn b() -> u32 {
    2
}

macro_rules! twice { ($e:expr) => { $e * 2 } }

pub fn c(y: u64) -> u64 { twice!(y) }
`

// TestOwnerHashEdits checks that an owner's hash ignores edits outside it
// and changes with a one-token edit inside it.
func TestOwnerHashEdits(t *testing.T) {
	hashes := func(src string) map[string][3][16]byte {
		sess, tcx, _ := stdSession(t, src)
		return ownerHashes(t, sess, tcx, sess.Graph.Root, true)
	}
	key := func(m map[string][3][16]byte, name string) [3][16]byte {
		for k, v := range m {
			if strings.HasSuffix(k, "::"+name) {
				return v
			}
		}
		t.Fatalf("no owner %s in %v", name, m)
		return [3][16]byte{}
	}
	orig := hashes(editBase)
	cases := []struct {
		name, src           string
		aSame, bSame, cSame bool
		aSigSame, aBodySame bool
	}{
		{"line inserted above", "// a comment\n\n" + editBase, true, true, true, true, true},
		{"b edited", strings.Replace(editBase, "    2\n", "    2 + 40\n", 1), true, false, true, true, true},
		{"one token in a's body", strings.Replace(editBase, "+ 1\n", "+ 2\n", 1), false, true, true, true, false},
		{"one token in a's return type", strings.Replace(editBase, "pub fn a(x: u32) -> u32", "pub fn a(x: u32) -> u64", 1), false, true, true, false, true},
	}
	for _, c := range cases {
		h := hashes(c.src)
		check := func(owner string, want bool, got, base [3][16]byte, mode int) {
			if (got[mode] == base[mode]) != want {
				t.Errorf("%s: hash %d of %s: unchanged=%v, want %v", c.name, mode, owner, got[mode] == base[mode], want)
			}
		}
		check("a", c.aSame, key(h, "a"), key(orig, "a"), 0)
		check("a", c.aSigSame, key(h, "a"), key(orig, "a"), 1)
		check("a", c.aBodySame, key(h, "a"), key(orig, "a"), 2)
		check("b", c.bSame, key(h, "b"), key(orig, "b"), 0)
		check("c", c.cSame, key(h, "c"), key(orig, "c"), 0)
	}
}

func sameBodies(a, b *hir.OwnerNodes) bool {
	ia, ib := a.BodyIds(), b.BodyIds()
	if !reflect.DeepEqual(ia, ib) {
		return false
	}
	for _, id := range ia {
		if !reflect.DeepEqual(a.Body(id), b.Body(id)) {
			return false
		}
	}
	return true
}
