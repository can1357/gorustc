//go:build ty_core

// Stress tests of the ty codec over real sessions: core's signature-level
// query results (sizes in both sharing modes, timings, byte identity
// across sessions) and every value interned by a std hello-world session
// up to mono collection (identity roundtrip; instances decoded in a fresh
// session print the same). They run the front end of the sysroot, so
// they need -tags ty_core:
//
//	go test -tags ty_core -run CodecCore -v cmd/compile/internal/rust/ty

package ty_test

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"sync"
	"testing"
	"time"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/codec"
	"cmd/compile/internal/rust/driver"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/pipeline"
	"cmd/compile/internal/rust/resolve"
	"cmd/compile/internal/rust/ty"
)

var installOnce sync.Once

func newSession(t testing.TB, src string, args ...string) *middle.Ctxt {
	t.Helper()
	installOnce.Do(pipeline.Install)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "main.rs"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	sess, err := driver.NewSession(append(append([]string{"--edition=2021"}, args...), "main.rs"), os.Environ(), dir)
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	tcx := middle.New(sess)
	if _, err := resolve.RunEager(tcx); err != nil {
		t.Fatalf("eager phase: %v", err)
	}
	return tcx
}

func crateNamed(t testing.TB, tcx *middle.Ctxt, name string) base.CrateNum {
	for _, c := range tcx.Sess().Graph.Crates {
		if c.Name == name {
			return c.Num
		}
	}
	t.Fatalf("no crate %s", name)
	return 0
}

// stableHooks write DefIds as (StableCrateId, def-path hash), the form the
// caches use, so encodings are session-independent.
type stableHooks struct {
	tcx *middle.Ctxt
	// spanText writes spans as (file name, offset, length), comparable
	// across sessions; such spans cannot be decoded.
	spanText bool
	once     sync.Once
	byHash   map[[2]uint64]base.DefId
}

func (h *stableHooks) EncodeDefId(w *codec.Writer, d base.DefId) {
	w.U64(h.tcx.Crate(d.Krate).StableID)
	w.U64(h.tcx.DefPathHash(d))
}
func (h *stableHooks) EncodeSymbol(w *codec.Writer, s string) { w.String(s) }
func (h *stableHooks) EncodeSpan(w *codec.Writer, sp base.Span) {
	if h.spanText {
		if f := h.tcx.Sess().Sources.File(sp.Lo); f != nil && !sp.IsDummy() {
			w.String(f.Name)
			w.Uvarint(uint64(sp.Lo - f.Start))
			w.Uvarint(uint64(sp.Hi - sp.Lo))
		} else {
			w.String("")
		}
		return
	}
	w.Uvarint(uint64(sp.Lo))
	w.Uvarint(uint64(sp.Hi))
	w.Uvarint(uint64(sp.Ctxt))
}
func (h *stableHooks) build() {
	h.once.Do(func() {
		h.byHash = map[[2]uint64]base.DefId{}
		for _, c := range h.tcx.Sess().Graph.Crates {
			for i := range h.tcx.NumDefs(c.Num) {
				d := base.DefId{Krate: c.Num, Index: base.DefIndex(i)}
				h.byHash[[2]uint64{c.StableID, h.tcx.DefPathHash(d)}] = d
			}
		}
	})
}

func (h *stableHooks) DecodeDefId(r *codec.Reader) base.DefId {
	h.build()
	k := [2]uint64{r.U64(), r.U64()}
	d, ok := h.byHash[k]
	if !ok {
		panic(&codec.Error{Off: r.Pos(), Msg: fmt.Sprintf("unknown definition %x", k)})
	}
	return d
}
func (h *stableHooks) DecodeSymbol(r *codec.Reader) string { return r.String() }
func (h *stableHooks) DecodeSpan(r *codec.Reader) base.Span {
	lo := base.Pos(r.Uvarint())
	hi := base.Pos(r.Uvarint())
	return base.Span{Lo: lo, Hi: hi, Ctxt: base.SyntaxCtxt(r.Uvarint())}
}
func (h *stableHooks) AdtDef(d base.DefId) *ty.AdtDef {
	if k := h.tcx.DefKind(d); k != base.DefStruct && k != base.DefEnum && k != base.DefUnion {
		return nil
	}
	return h.tcx.AdtDef(d)
}
func (h *stableHooks) DefPathHash(d base.DefId) uint64 { return h.tcx.DefPathHash(d) }

// sigVal is one signature-level query result of one definition.
type sigVal struct {
	def base.DefId
	q   string
	v   any
}

// signatures computes the signature-level query results metadata stores
// (perf-design §3.3) for every definition of crate c, using collect's
// per-kind selection; it returns them in definition order and the number
// of query calls that failed.
func signatures(tcx *middle.Ctxt, c base.CrateNum) (out []sigVal, failed map[string]int) {
	failed = map[string]int{}
	try := func(d base.DefId, q string, f func() any) {
		defer func() {
			if x := recover(); x != nil {
				failed[q]++
			}
		}()
		if v := f(); v != nil {
			out = append(out, sigVal{d, q, v})
		}
	}
	for i := range tcx.NumDefs(c) {
		d := base.DefId{Krate: c, Index: base.DefIndex(i)}
		k := tcx.DefKind(d)
		inTrait := false
		if k == base.DefAssocTy || k == base.DefAssocFn || k == base.DefAssocConst {
			inTrait = tcx.DefKind(tcx.Parent(d)) == base.DefTrait
		}
		switch k {
		case base.DefStruct, base.DefEnum, base.DefUnion, base.DefTrait, base.DefTraitAlias, base.DefImpl,
			base.DefFn, base.DefAssocFn, base.DefAssocTy, base.DefAssocConst, base.DefTyAlias, base.DefConst, base.DefOpaqueTy:
			try(d, "generics_of", func() any { return tcx.GenericsOf(d) })
			try(d, "predicates_of", func() any { return tcx.PredicatesOf(d) })
		}
		switch k {
		case base.DefStruct, base.DefEnum, base.DefUnion, base.DefFn, base.DefConst, base.DefStatic, base.DefTyAlias,
			base.DefField, base.DefCtor, base.DefImpl, base.DefForeignTy, base.DefAssocFn, base.DefAssocConst:
			try(d, "type_of", func() any { return tcx.TypeOf(d) })
		case base.DefAssocTy:
			if !inTrait {
				try(d, "type_of", func() any { return tcx.TypeOf(d) })
			}
		}
		switch k {
		case base.DefFn, base.DefAssocFn:
			try(d, "fn_sig", func() any { return tcx.FnSig(d) })
		case base.DefStruct, base.DefEnum, base.DefUnion:
			try(d, "adt_def", func() any { return tcx.AdtDef(d) })
		case base.DefImpl:
			try(d, "impl_trait_header", func() any {
				if h := tcx.ImplTraitHeader(d); h != nil {
					return h
				}
				return nil
			})
			try(d, "associated_items", func() any { return tcx.AssociatedItems(d) })
		case base.DefTrait:
			try(d, "trait_def", func() any { return tcx.TraitDef(d) })
			try(d, "associated_items", func() any { return tcx.AssociatedItems(d) })
			try(d, "explicit_super_predicates_of", func() any { return spanned(tcx.ExplicitSuperPredicatesOf(d)) })
		}
		if k == base.DefAssocTy && inTrait {
			try(d, "item_bounds", func() any { return tcx.ItemBounds(d) })
		}
	}
	return out, failed
}

// spanned wraps a predicate list so a nil slice is still a value.
type spanned []ty.SpannedPredicate

func encodeVal(e *ty.Enc, v any) {
	switch x := v.(type) {
	case *ty.Generics:
		e.Generics(x)
	case *ty.GenericPredicates:
		e.GenericPredicates(x)
	case *ty.Ty:
		e.Ty(x)
	case *ty.FnSig:
		e.FnSig(x)
	case *ty.AdtDef:
		e.AdtDef(x)
	case *ty.TraitDef:
		e.TraitDef(x)
	case *ty.ImplTraitHeader:
		e.ImplTraitHeader(x)
	case *ty.AssocItems:
		e.AssocItems(x)
	case spanned:
		e.SpannedPredicates(x)
	case ty.Clauses:
		e.Clauses(x)
	default:
		panic(fmt.Sprintf("encodeVal: %T", v))
	}
}

func decodeVal(d *ty.Dec, like any) (any, error) {
	switch like.(type) {
	case *ty.Generics:
		return d.Generics()
	case *ty.GenericPredicates:
		return d.GenericPredicates()
	case *ty.Ty:
		return d.Ty()
	case *ty.FnSig:
		return d.FnSig()
	case *ty.AdtDef:
		return d.AdtDef()
	case *ty.TraitDef:
		return d.TraitDef()
	case *ty.ImplTraitHeader:
		return d.ImplTraitHeader()
	case *ty.AssocItems:
		return d.AssocItems()
	case spanned:
		v, err := d.SpannedPredicates()
		return spanned(v), err
	case ty.Clauses:
		return d.Clauses()
	}
	panic(fmt.Sprintf("decodeVal: %T", like))
}

// sameVal reports whether got is the original: pointer identity for
// interned values, equal re-encoding for item-level structs.
func sameVal(h ty.Encoder, got, want any) bool {
	switch w := want.(type) {
	case *ty.Ty:
		return got == any(w)
	case *ty.FnSig:
		return got == any(w)
	case ty.Clauses:
		return got.(ty.Clauses) == w
	}
	var a, b codec.Writer
	e := ty.NewEnc(&a, h)
	encodeVal(e, got)
	e.Release()
	e = ty.NewEnc(&b, h)
	encodeVal(e, want)
	e.Release()
	return bytes.Equal(a.Bytes(), b.Bytes())
}

type coreEncoding struct {
	local    [][]byte // one self-contained record per value
	table    []byte
	tableRec [][]byte
	encLocal time.Duration
	encTable time.Duration
}

func encodeCore(vals []sigVal, h ty.Encoder) *coreEncoding {
	ce := &coreEncoding{}
	t0 := time.Now()
	for _, v := range vals {
		var w codec.Writer
		e := ty.NewEnc(&w, h)
		encodeVal(e, v.v)
		e.Release()
		ce.local = append(ce.local, w.Bytes())
	}
	ce.encLocal = time.Since(t0)
	t0 = time.Now()
	b := ty.NewTableBuilder(h)
	for _, v := range vals {
		var w codec.Writer
		encodeVal(b.Enc(&w), v.v)
		ce.tableRec = append(ce.tableRec, w.Bytes())
	}
	ce.table = b.Bytes()
	ce.encTable = time.Since(t0)
	return ce
}

func TestCodecCoreSignatures(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the front end of core twice")
	}
	tcx := newSession(t, "#![no_std]\npub fn f() {}\n", "--crate-type", "lib", "-C", "panic=abort")
	core := crateNamed(t, tcx, "core")
	t0 := time.Now()
	vals, failed := signatures(tcx, core)
	t.Logf("core: %d defs, %d signature values computed in %v; failed query calls: %v", tcx.NumDefs(core), len(vals), time.Since(t0), failed)
	h := &stableHooks{tcx: tcx}
	ce := encodeCore(vals, h)
	ceText := encodeCore(vals, &stableHooks{tcx: tcx, spanText: true})

	// Sizes per query, both ways.
	type size struct{ n, local, table int }
	sizes := map[string]*size{}
	totLocal, totRec := 0, 0
	for i, v := range vals {
		s := sizes[v.q]
		if s == nil {
			s = &size{}
			sizes[v.q] = s
		}
		s.n++
		s.local += len(ce.local[i])
		s.table += len(ce.tableRec[i])
		totLocal += len(ce.local[i])
		totRec += len(ce.tableRec[i])
	}
	qs := make([]string, 0, len(sizes))
	for q := range sizes {
		qs = append(qs, q)
	}
	sort.Strings(qs)
	for _, q := range qs {
		s := sizes[q]
		t.Logf("  %-30s %6d values  local %8d B (%5.1f B/value)  table records %8d B (%5.1f B/value)",
			q, s.n, s.local, float64(s.local)/float64(s.n), s.table, float64(s.table)/float64(s.n))
	}
	t.Logf("  total: local %d B; table %d B + records %d B = %d B (%.0f%% of local)",
		totLocal, len(ce.table), totRec, len(ce.table)+totRec, 100*float64(len(ce.table)+totRec)/float64(totLocal))
	t.Logf("  encode: local %v (%.2f µs/value), table %v (%.2f µs/value)", ce.encLocal,
		float64(ce.encLocal.Microseconds())/float64(len(vals)), ce.encTable, float64(ce.encTable.Microseconds())/float64(len(vals)))

	// Decode: local records (all types interned already), a cold table
	// (every entry decoded once) and the warm table.
	var ms0, ms1 runtime.MemStats
	runtime.ReadMemStats(&ms0)
	t0 = time.Now()
	for i, v := range vals {
		d := ty.NewDec(codec.NewReader(ce.local[i]), h)
		got, err := decodeVal(d, v.v)
		d.Release()
		if err != nil || !sameVal(h, got, v.v) {
			t.Fatalf("local roundtrip of %s(%s): %v", v.q, tcx.DefPathDebugStr(v.def), err)
		}
	}
	tLocal := time.Since(t0)
	runtime.ReadMemStats(&ms1)
	t.Logf("  decode+check local: %v (%.2f µs/value, %.1f allocs/value incl. checks)", tLocal,
		float64(tLocal.Microseconds())/float64(len(vals)), float64(ms1.Mallocs-ms0.Mallocs)/float64(len(vals)))
	tab, err := ty.OpenTable(ce.table, h)
	if err != nil {
		t.Fatal(err)
	}
	decTable := func() time.Duration {
		t0 := time.Now()
		for i, v := range vals {
			d := tab.Dec(codec.NewReader(ce.tableRec[i]))
			got, err := decodeVal(d, v.v)
			d.Release()
			if err != nil {
				t.Fatalf("table roundtrip of %s(%s): %v", v.q, tcx.DefPathDebugStr(v.def), err)
			}
			if _, ok := v.v.(*ty.FnSig); ok && got != v.v {
				t.Fatalf("table roundtrip of fn_sig(%s): not identical", tcx.DefPathDebugStr(v.def))
			}
		}
		return time.Since(t0)
	}
	cold, warm := decTable(), decTable()
	t.Logf("  decode table: cold %v (%.2f µs/value), warm %v (%.2f µs/value)", cold,
		float64(cold.Microseconds())/float64(len(vals)), warm, float64(warm.Microseconds())/float64(len(vals)))
	// Pure fn_sig decode from the warm table.
	var sigs []int
	for i, v := range vals {
		if v.q == "fn_sig" {
			sigs = append(sigs, i)
		}
	}
	runtime.ReadMemStats(&ms0)
	t0 = time.Now()
	for _, i := range sigs {
		d := tab.Dec(codec.NewReader(ce.tableRec[i]))
		d.FnSig()
		d.Release()
	}
	tSig := time.Since(t0)
	runtime.ReadMemStats(&ms1)
	t.Logf("  fn_sig from warm table: %.0f ns/sig, %.2f allocs/sig", float64(tSig.Nanoseconds())/float64(len(sigs)),
		float64(ms1.Mallocs-ms0.Mallocs)/float64(len(sigs)))

	// A second session at another GOMAXPROCS encodes the same bytes.
	procs := runtime.GOMAXPROCS(2)
	defer runtime.GOMAXPROCS(procs)
	tcxB := newSession(t, "#![no_std]\npub fn f() {}\n", "--crate-type", "lib", "-C", "panic=abort")
	valsB, _ := signatures(tcxB, crateNamed(t, tcxB, "core"))
	if len(valsB) != len(vals) {
		t.Fatalf("session B computed %d values, A %d", len(valsB), len(vals))
	}
	ceB := encodeCore(valsB, &stableHooks{tcx: tcxB, spanText: true})
	for i := range vals {
		if !bytes.Equal(ceText.local[i], ceB.local[i]) {
			t.Fatalf("local encoding of %s(%s) differs between sessions (GOMAXPROCS %d vs 2)", vals[i].q, tcx.DefPathDebugStr(vals[i].def), procs)
		}
	}
	if !bytes.Equal(ceText.table, ceB.table) {
		t.Errorf("type table differs between sessions")
	}
}

// rawHooks are in-process identity hooks for values of any session.
type rawHooks struct{}

func (rawHooks) EncodeDefId(w *codec.Writer, d base.DefId) {
	w.Uvarint(uint64(d.Krate))
	w.Uvarint(uint64(d.Index))
}
func (rawHooks) EncodeSymbol(w *codec.Writer, s string)   { w.String(s) }
func (rawHooks) EncodeSpan(w *codec.Writer, sp base.Span) {}
func (rawHooks) DecodeDefId(r *codec.Reader) base.DefId {
	k := base.CrateNum(r.Uvarint())
	return base.DefId{Krate: k, Index: base.DefIndex(r.Uvarint())}
}
func (rawHooks) DecodeSymbol(r *codec.Reader) string  { return r.StringView() }
func (rawHooks) DecodeSpan(r *codec.Reader) base.Span { return base.Span{} }
func (rawHooks) AdtDef(d base.DefId) *ty.AdtDef       { return nil }

func TestCodecCoreHello(t *testing.T) {
	if testing.Short() {
		t.Skip("compiles hello world through mono collection")
	}
	src := "fn main() { println!(\"hello {}\", 1 + 2); }\n"
	tcx := newSession(t, src, "-C", "panic=abort")
	t0 := time.Now()
	parts := tcx.CollectAndPartitionMonoItems()
	t.Logf("hello: %d mono items in %v", len(parts.AllMonoItems), time.Since(t0))

	// Every interned value of the process roundtrips to itself.
	var tys []*ty.Ty
	var cts []*ty.Const
	var args []ty.GenericArgs
	var preds []*ty.Predicate
	var sigs []*ty.FnSig
	ty.ForEachInternedForTest(func(x *ty.Ty) { tys = append(tys, x) }, func(x *ty.Const) { cts = append(cts, x) },
		func(x ty.GenericArgs) { args = append(args, x) }, func(x *ty.Predicate) { preds = append(preds, x) },
		func(x *ty.FnSig) { sigs = append(sigs, x) })
	var h rawHooks
	bytesTy := 0
	var w codec.Writer
	tEnc, tDec := time.Duration(0), time.Duration(0)
	for _, x := range tys {
		w.Reset()
		t0 := time.Now()
		ty.EncodeTy(&w, h, x)
		t1 := time.Now()
		got, err := ty.DecodeTy(codec.NewReader(w.Bytes()), h)
		tDec += time.Since(t1)
		tEnc += t1.Sub(t0)
		bytesTy += w.Len()
		if err != nil || got != x {
			t.Fatalf("type %v: got %v, %v", x, got, err)
		}
	}
	t.Logf("  %d interned types: %.1f B/type self-contained, encode %.0f ns/type, decode (interned) %.0f ns/type",
		len(tys), float64(bytesTy)/float64(len(tys)), float64(tEnc.Nanoseconds())/float64(len(tys)), float64(tDec.Nanoseconds())/float64(len(tys)))
	for _, x := range cts {
		w.Reset()
		ty.EncodeConst(&w, h, x)
		if got, err := ty.DecodeConst(codec.NewReader(w.Bytes()), h); err != nil || got != x {
			t.Fatalf("const %v: got %v, %v", x, got, err)
		}
	}
	for _, x := range args {
		w.Reset()
		ty.EncodeArgs(&w, h, x)
		if got, err := ty.DecodeArgs(codec.NewReader(w.Bytes()), h); err != nil || got != x {
			t.Fatalf("args %v: got %v, %v", x, got, err)
		}
	}
	for _, x := range preds {
		w.Reset()
		e := ty.NewEnc(&w, h)
		e.Predicate(x)
		e.Release()
		d := ty.NewDec(codec.NewReader(w.Bytes()), h)
		got, err := d.Predicate()
		d.Release()
		if err != nil || got != x {
			t.Fatalf("predicate %v: got %v, %v", x, got, err)
		}
	}
	for _, x := range sigs {
		w.Reset()
		e := ty.NewEnc(&w, h)
		e.FnSig(x)
		e.Release()
		d := ty.NewDec(codec.NewReader(w.Bytes()), h)
		got, err := d.FnSig()
		d.Release()
		if err != nil || got != x {
			t.Fatalf("fn sig %v: got %v, %v", x, got, err)
		}
	}
	t.Logf("  roundtripped %d types, %d consts, %d arg lists, %d predicates, %d fn sigs", len(tys), len(cts), len(args), len(preds), len(sigs))

	// Mono item instances: session-independent encodings and hashes.
	hA := &stableHooks{tcx: tcx}
	var insts []ty.Instance
	for _, it := range parts.AllMonoItems {
		if it.Kind == mir.MonoFn {
			insts = append(insts, it.Instance)
		}
	}
	encs := make([][]byte, len(insts))
	hashes := make([][16]byte, len(insts))
	nb := 0
	t0 = time.Now()
	for i, in := range insts {
		var w codec.Writer
		ty.EncodeInstance(&w, hA, in)
		encs[i] = w.Bytes()
		nb += w.Len()
	}
	tEncI := time.Since(t0)
	t0 = time.Now()
	for i, in := range insts {
		hashes[i] = ty.StableHashInstance(hA, in)
	}
	tHash := time.Since(t0)
	hA.build() // the resolver's map, outside the timing
	t0 = time.Now()
	for i, in := range insts {
		got, err := ty.DecodeInstance(codec.NewReader(encs[i]), hA)
		if err != nil || got != in {
			t.Fatalf("instance %s: got %v, %v", ty.PrintInstance(tcx, in), got, err)
		}
	}
	tDecI := time.Since(t0)
	n := float64(len(insts))
	t.Logf("  %d fn instances: %.1f B/instance (stable DefIds: 16 B each), encode %.0f ns, decode %.0f ns, stable hash %.0f ns per instance",
		len(insts), float64(nb)/n, float64(tEncI.Nanoseconds())/n, float64(tDecI.Nanoseconds())/n, float64(tHash.Nanoseconds())/n)

	// The codec alone, with in-process DefIds.
	var raw [][]byte
	t0 = time.Now()
	for _, in := range insts {
		var w codec.Writer
		ty.EncodeInstance(&w, h, in)
		raw = append(raw, w.Bytes())
	}
	tEncR := time.Since(t0)
	nr := 0
	t0 = time.Now()
	for i := range insts {
		ty.DecodeInstance(codec.NewReader(raw[i]), h)
		nr += len(raw[i])
	}
	tDecR := time.Since(t0)
	t.Logf("  same with in-process DefIds: %.1f B/instance, encode %.0f ns, decode %.0f ns per instance",
		float64(nr)/n, float64(tEncR.Nanoseconds())/n, float64(tDecR.Nanoseconds())/n)

	// A fresh session (another GOMAXPROCS) decodes them to instances that
	// print the same, hash the same and re-encode to the same bytes.
	procs := runtime.GOMAXPROCS(3)
	defer runtime.GOMAXPROCS(procs)
	tcxB := newSession(t, src, "-C", "panic=abort")
	hB := &stableHooks{tcx: tcxB}
	for i, in := range insts {
		got, err := ty.DecodeInstance(codec.NewReader(encs[i]), hB)
		if err != nil {
			t.Fatalf("instance %s in session B: %v", ty.PrintInstance(tcx, in), err)
		}
		if a, b := ty.PrintInstance(tcx, in), ty.PrintInstance(tcxB, got); a != b {
			t.Errorf("instance prints %q in session A, %q in session B", a, b)
		}
		if ty.StableHashInstance(hB, got) != hashes[i] {
			t.Errorf("instance %s: stable hash differs between sessions", ty.PrintInstance(tcx, in))
		}
		var w codec.Writer
		ty.EncodeInstance(&w, hB, got)
		if !bytes.Equal(w.Bytes(), encs[i]) {
			t.Errorf("instance %s: encoding differs between sessions", ty.PrintInstance(tcx, in))
		}
	}
}
