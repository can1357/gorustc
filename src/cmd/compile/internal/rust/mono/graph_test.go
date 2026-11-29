package mono

import (
	"path/filepath"
	"slices"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/incr"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/ty"
)

// graphEnv builds one session of a small program: main calls g::<u8>
// (which calls h) and k; k's body is version v: 1 calls extern fn ext, 2
// calls m (which calls h). Reading a body records its owner-body input
// with fingerprint {version of that body}.
func graphEnv(t *testing.T, v int) (*env, base.DefId, config) {
	e, main, cfg := binEnv(t)
	e.tcx.EnableDeps()
	g, gT := e.fn(1, "g", "T")
	h, _ := e.fn(1, "h")
	k, _ := e.fn(0, "k")
	m, _ := e.fn(0, "m")
	fm := e.free(e.def(e.roots[0], ty.DPForeignMod, "", base.DefForeignMod))
	ext := e.def(fm, ty.DPValueNs, "ext", base.DefFn)
	e.typeOf[ext] = fnTy(ext)
	e.cgAttrs[ext] = &middle.CodegenFnAttrs{Flags: middle.AttrForeignItem, SymbolName: "ext"}
	e.body(h).ret()
	e.body(g, gT[0]).call(fnOp(h)).ret()
	e.body(m).call(fnOp(h)).ret()
	if v == 1 {
		e.body(k).call(fnOp(ext)).ret()
	} else {
		e.body(k).call(fnOp(m)).ret()
	}
	e.body(main).call(fnOp(g, ty.Types.U8)).call(fnOp(k)).ret()

	bodyFP := func(d base.DefId) middle.Fingerprint {
		if d == k {
			return middle.Fingerprint{uint64(v)}
		}
		return middle.Fingerprint{1}
	}
	middle.OptimizedMirQuery.ProvideFor(e.tcx, func(tcx *middle.Ctxt, d base.DefId) *mir.Body {
		tcx.RecordOwnerBody(d)
		return e.mirs[d]
	})
	fp := func(*middle.Ctxt, base.DefId) middle.Fingerprint { return middle.Fingerprint{1} }
	middle.OwnerSigFingerprintQuery.ProvideFor(e.tcx, fp)
	middle.OwnerBodyFingerprintQuery.ProvideFor(e.tcx, func(_ *middle.Ctxt, d base.DefId) middle.Fingerprint { return bodyFP(d) })
	middle.OwnerPosFingerprintQuery.ProvideFor(e.tcx, fp)
	middle.ImplSetFingerprintQuery.ProvideFor(e.tcx, func(*middle.Ctxt, middle.ImplSetKey) middle.Fingerprint { return middle.Fingerprint{1} })
	middle.CrateTableFingerprintQuery.ProvideFor(e.tcx, func(*middle.Ctxt, middle.CrateTableKey) middle.Fingerprint { return middle.Fingerprint{1} })
	provideExternFPs(e, func(d base.DefId) middle.Fingerprint { return bodyFP(d) }, middle.Fingerprint{1})
	return e, k, cfg
}

func stateSymbols(st *incr.State) []string {
	var out []string
	for id := range incr.ItemID(st.NumItems()) {
		if st.Live(id) {
			out = append(out, st.Symbol(id))
		}
	}
	slices.Sort(out)
	return out
}

func TestGraphRecollect(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.gorustc-state")
	key := incr.Key{}
	e1, _, cfg := graphEnv(t, 1)
	st, err := incr.Create(path, key)
	if err != nil {
		t.Fatal(err)
	}
	recordGraph(e1.tcx, st, collectWith(e1.tcx, cfg))
	base1 := []string{"sym:core::g::<u8>", "sym:core::h", "sym:core::lang_start::<()>", "sym:k", "sym:main"}
	if got := stateSymbols(st); !slices.Equal(got, base1) {
		t.Fatalf("state = %v", got)
	}
	if err := st.Commit(); err != nil {
		t.Fatal(err)
	}

	// Session 2: k's body changed; only k and the new m are collected.
	e2, k, cfg := graphEnv(t, 2)
	if st, err = incr.Open(path, key); err != nil {
		t.Fatal(err)
	}
	stale := st.Invalidate([]incr.DepKey{{Kind: uint32(middle.DepOwnerBody), Crate: e2.tcx.Crate(0).StableID, Key: e2.tcx.DefPathHash(k)}})
	col, err := recollect(e2.tcx, cfg, st, stale)
	if err != nil {
		t.Fatal(err)
	}
	if got := e2.itemStrings(col); !slices.Equal(got, []string{"fn k", "fn m"}) {
		t.Errorf("re-collected %v, want k and m", got)
	}
	want2 := []string{"sym:core::g::<u8>", "sym:core::h", "sym:core::lang_start::<()>", "sym:k", "sym:m", "sym:main"}
	if got := stateSymbols(st); !slices.Equal(got, want2) {
		t.Errorf("state = %v, want %v", got, want2)
	}
	if err := st.Commit(); err != nil {
		t.Fatal(err)
	}

	// Session 3: k reverts; m becomes unreferenced.
	e3, k, cfg := graphEnv(t, 1)
	if st, err = incr.Open(path, key); err != nil {
		t.Fatal(err)
	}
	stale = st.Invalidate([]incr.DepKey{{Kind: uint32(middle.DepOwnerBody), Crate: e3.tcx.Crate(0).StableID, Key: e3.tcx.DefPathHash(k)}})
	if col, err = recollect(e3.tcx, cfg, st, stale); err != nil {
		t.Fatal(err)
	}
	if got := e3.itemStrings(col); !slices.Equal(got, []string{"fn k"}) {
		t.Errorf("re-collected %v, want k", got)
	}
	var gone []string
	for _, id := range st.Unreferenced() {
		gone = append(gone, st.Symbol(id))
	}
	if !slices.Equal(gone, []string{"sym:m"}) {
		t.Errorf("unreferenced = %v", gone)
	}
	if got := stateSymbols(st); !slices.Equal(got, base1) {
		t.Errorf("state = %v", got)
	}
	st.Close()
}

// provideExternFPs installs the extern (upstream crate) fingerprint
// providers: body for owner bodies, fp for everything else.
func provideExternFPs(e *env, body func(base.DefId) middle.Fingerprint, fp middle.Fingerprint) {
	c := func(*middle.Ctxt, base.DefId) middle.Fingerprint { return fp }
	middle.OwnerSigFingerprintQuery.ProvideExternFor(e.tcx, c)
	middle.OwnerBodyFingerprintQuery.ProvideExternFor(e.tcx, func(_ *middle.Ctxt, d base.DefId) middle.Fingerprint { return body(d) })
	middle.OwnerPosFingerprintQuery.ProvideExternFor(e.tcx, c)
	middle.ImplSetFingerprintQuery.ProvideExternFor(e.tcx, func(*middle.Ctxt, middle.ImplSetKey) middle.Fingerprint { return fp })
	middle.CrateTableFingerprintQuery.ProvideExternFor(e.tcx, func(*middle.Ctxt, middle.CrateTableKey) middle.Fingerprint { return fp })
}
