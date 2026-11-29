package metadata

import (
	"bytes"
	"fmt"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/codec"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/syntax"
	"cmd/compile/internal/rust/ty"
)

// hygieneEq compares spans, contexts and expansions of two sessions (or of
// one session before and after an import) structurally: imported
// expansions get new ids.
type hygieneEq struct {
	expns map[[2]base.ExpnId]bool
}

func (h *hygieneEq) span(a, b base.Span) bool {
	return a.Lo == b.Lo && a.Hi == b.Hi && h.ctxt(a.Ctxt, b.Ctxt)
}

func (h *hygieneEq) ctxt(a, b base.SyntaxCtxt) bool {
	if a == b {
		return true
	}
	ma, mb := a.Marks(), b.Marks()
	if len(ma) != len(mb) {
		return false
	}
	for i := range ma {
		if ma[i].Transparency != mb[i].Transparency || !h.expn(ma[i].Expn, mb[i].Expn) {
			return false
		}
	}
	return true
}

func (h *hygieneEq) expn(a, b base.ExpnId) bool {
	if a == b {
		return true
	}
	if a == base.RootExpn || b == base.RootExpn {
		return false
	}
	k := [2]base.ExpnId{a, b}
	if v, ok := h.expns[k]; ok {
		return v
	}
	h.expns[k] = true // assume equal while comparing (cycles through spans)
	da, db := a.ExpnData(), b.ExpnData()
	eq := da.Kind == db.Kind && da.Edition == db.Edition && da.MacroDefId == db.MacroDefId &&
		da.ParentModule == db.ParentModule && da.LocalInnerMacros == db.LocalInnerMacros &&
		h.expn(da.Parent, db.Parent) && h.span(da.CallSite, db.CallSite) && h.span(da.DefSite, db.DefSite)
	h.expns[k] = eq
	return eq
}

// CheckLoaded compares every stage-1 table of cr (crate c loaded from
// metadata into another context) with the in-memory state of c in tcx.
func CheckLoaded(t testing.TB, tcx *middle.Ctxt, c base.CrateNum, cr *Crate) {
	t.Helper()
	if err := cr.Verify(); err != nil {
		t.Fatalf("Verify: %v", err)
	}
	h := &hygieneEq{expns: map[[2]base.ExpnId]bool{}}
	errs := 0
	fail := func(format string, args ...any) {
		t.Helper()
		if errs++; errs <= 20 {
			t.Errorf(format, args...)
		}
	}
	n := tcx.NumDefs(c)
	if cr.NumDefs() != n {
		t.Fatalf("NumDefs = %d, want %d", cr.NumDefs(), n)
	}
	var mods []base.DefId
	for i := range n {
		def := base.DefId{Krate: c, Index: base.DefIndex(i)}
		want, got := *tcx.DefData(def), cr.Def(def.Index)
		want.Node = nil
		if !h.span(got.Span, want.Span) {
			fail("%v: span %v, want %v", def, got.Span, want.Span)
		}
		got.Span = want.Span
		if got != want {
			fail("%v: def %+v, want %+v", def, got, want)
		}
		if g, w := cr.DefPathHash(def.Index), tcx.DefPathHash(def); g != w {
			fail("%v: def path hash %x, want %x", def, g, w)
		}
		var parentDPH uint64
		if got.Parent != base.InvalidDefIndex {
			parentDPH = cr.DefPathHash(got.Parent)
		}
		if g, w := cr.DefPathHash(def.Index), middle.DefPathHashOf(tcx.Crate(c).StableID, parentDPH, got.Path); g != w {
			fail("%v: stored def path hash %x, recomputed %x", def, g, w)
		}
		if g, w := cr.Visibility(def), tcx.Visibility(def); g != w {
			fail("%v: visibility %v, want %v", def, g, w)
		}
		if got.Kind == base.DefMod {
			mods = append(mods, def)
		}
		if g, w := cr.HasTypeOrConstParams(def), tcx.DefHasTypeOrConstParams(def); g != w {
			fail("%v: generic %v, want %v", def, g, w)
		}
		if g, w := attrText(cr.Attrs(def)), attrText(tcx.Attrs(def)); !bytes.Equal(g, w) {
			fail("%v: attributes differ", def)
		}
		if g, w := cr.ExpnThatDefined(def), tcx.SourceStore(c).ExpnThatDefined(def); !h.expn(g, w) {
			fail("%v: expn_that_defined %v, want %v", def, g, w)
		}
		if w := tcx.SourceStore(c).Macro(def); w != nil {
			g := cr.Macro(def)
			if g == nil || g.Name != w.Name || g.Kind != w.Kind || g.MacroKinds != w.MacroKinds || g.Edition != w.Edition ||
				g.Transparency != w.Transparency || g.BuiltinName != w.BuiltinName || !slices.Equal(g.HelperAttrs, w.HelperAttrs) ||
				!bytes.Equal(tokenText(g.Body), tokenText(w.Body)) || !h.span(g.Span, w.Span) {
				fail("%v: macro %+v, want %+v", def, g, w)
			}
		}
		switch got.Kind {
		case base.DefAssocFn, base.DefAssocConst, base.DefAssocTy:
			if got.Path.Data.Kind != ty.DPAnonAssocTy {
				if g, w := cr.AssocItemHeader(def), tcx.AssocItemHeader(def); !reflect.DeepEqual(g, w) {
					fail("%v: assoc header %+v, want %+v", def, g, w)
				}
			}
		}
		if isModuleLike(got.Kind) {
			if err := checkChildren(h, cr, tcx.SourceStore(c).ModuleChildren(def), cr.ModuleChildren(def), def); err != nil {
				fail("%v", err)
			}
		}
	}
	if g, w := cr.LangItems(), tcx.CrateLangItemDefs(c); !slices.Equal(g, w) {
		fail("lang items %v, want %v", g, w)
	}
	if g, w := cr.DiagnosticItems(), tcx.CrateDiagnosticItemDefs(c); !slices.Equal(g, w) {
		fail("diagnostic items %v, want %v", g, w)
	}
	if err := sameItems(cr.CrateItems(), tcx.HirCrateItems(c)); err != nil {
		fail("crate items: %v", err)
	}
	for _, m := range mods {
		if err := sameItems(cr.ModuleItems(m), tcx.HirModuleItems(m)); err != nil {
			fail("module items of %v: %v", m, err)
		}
	}
	if g, w := cr.DirectDeps(), tcx.SourceStore(c).DirectDeps(); !sameSet(g, w) {
		fail("direct deps %v, want %v", g, w)
	}
	if g, w := cr.Loads(), tcx.SourceStore(c).Loads(); !slices.Equal(g, w) {
		fail("loads %v, want %v", g, w)
	}
	if g, w := cr.Features().Names(), tcx.CrateFeatures(c).Names(); !slices.Equal(g, w) {
		fail("features %v, want %v", g, w)
	}
	tables := []struct {
		name      string
		got, want any
	}{
		{"impl_headers", cr.ImplHeaders(), tcx.ImplHeaders(c)},
		{"trait_impls_by_trait", cr.TraitImplsByTrait(), tcx.TraitImplsByTraitInCrate(c)},
		{"crate_trait_impls", cr.CrateTraitImpls(), tcx.CrateTraitImpls(c)},
		{"crate_inherent_impls", cr.InherentImpls(), tcx.CrateInherentImpls(c)},
		{"may_have_incoherent", cr.MayHaveIncoherentImpls(), tcx.CrateMayHaveIncoherentImpls(c)},
		{"codegen_roots", cr.CodegenRoots(), tcx.CrateCodegenRoots(c)},
		{"native_libs", cr.NativeLibs(), tcx.CrateNativeLibs(c)},
		{"codegen_attr_items", cr.CodegenAttrItems(), tcx.CrateCodegenAttrItems(c)},
		{"link_foreign_mods", cr.LinkForeignMods(), tcx.CrateLinkForeignMods(c)},
	}
	for _, tb := range tables {
		if !deepEqualNil(tb.got, tb.want) {
			fail("%s: %+v, want %+v", tb.name, tb.got, tb.want)
		}
	}
	if errs > 20 {
		t.Errorf("... %d more errors", errs-20)
	}
}

func checkChildren(h *hygieneEq, cr *Crate, want, got []middle.ModChild, mod base.DefId) error {
	if len(got) != len(want) {
		return fmt.Errorf("%v: %d children, want %d", mod, len(got), len(want))
	}
	for i := range want {
		g, w := got[i], want[i]
		if g.Ident.Name != w.Ident.Name || !h.span(g.Ident.Span, w.Ident.Span) || g.Res != w.Res || g.Vis != w.Vis ||
			!slices.Equal(g.Reexport, w.Reexport) {
			return fmt.Errorf("%v: child %d = %+v, want %+v", mod, i, g, w)
		}
		ns, _ := resNamespace(w.Res)
		key := g.Ident.Macros20Key()
		if c, ok := cr.ModuleChild(mod, ns, key); !ok || c.Ident.Macros20Key() != key {
			return fmt.Errorf("%v: ModuleChild(%v, %s) not found", mod, ns, g.Ident.Name)
		}
	}
	return nil
}

func sameItems(got, want *middle.ModuleItems) error {
	if got.CrateRoot != want.CrateRoot {
		return fmt.Errorf("crate root %v, want %v", got.CrateRoot, want.CrateRoot)
	}
	gl, wl := moduleItemLists(got), moduleItemLists(want)
	for i := range gl {
		if !slices.Equal(*gl[i], *wl[i]) {
			return fmt.Errorf("list %d: %v, want %v", i, *gl[i], *wl[i])
		}
	}
	return nil
}

func sameSet(a, b []base.CrateNum) bool {
	a, b = slices.Clone(a), slices.Clone(b)
	slices.Sort(a)
	slices.Sort(b)
	return slices.Equal(a, b)
}

// SectionSize is the size of one section of a metadata file.
type SectionSize struct {
	Name string
	Size int
}

// SectionSizes lists the sections of metadata file b.
func SectionSizes(b []byte) []SectionSize {
	ct, err := parseContainer(b)
	if err != nil {
		panic(err)
	}
	var out []SectionSize
	for id, s := range ct.secs {
		out = append(out, SectionSize{sectionID(id).String(), len(s)})
	}
	return out
}

// DiffSections names the parts of two metadata files that differ.
func DiffSections(a, b []byte) []string {
	ca, err := parseContainer(a)
	if err != nil {
		panic(err)
	}
	cb, err := parseContainer(b)
	if err != nil {
		panic(err)
	}
	var out []string
	if !bytes.Equal(a[:prefixSize], b[:prefixSize]) {
		out = append(out, "prefix")
	}
	for id := range ca.secs {
		if !bytes.Equal(ca.secs[id], cb.secs[id]) {
			out = append(out, sectionID(id).String())
		}
	}
	return out
}

// FirstDefDiff returns the first DefIndex whose DEFS record differs
// between two encodings, the byte offset of the difference inside the
// record, and false if the tables are equal.
func FirstDefDiff(a, b []byte) (base.DefIndex, int, bool) {
	ca, _ := parseContainer(a)
	cb, _ := parseContainer(b)
	da, db := ca.secs[secDefs], cb.secs[secDefs]
	for i := 0; i < len(da) && i < len(db); i++ {
		if da[i] != db[i] {
			return base.DefIndex(i / defRecSize), i % defRecSize, true
		}
	}
	return 0, 0, len(da) != len(db)
}

// ModChildStats counts the modules and entries of a MODCHILD section.
func ModChildStats(b []byte) (mods, entries int) {
	ct, _ := parseContainer(b)
	s := ct.secs[secModChild]
	mods = int(le.Uint32(s))
	for i := range mods {
		entries += int(le.Uint32(s[4+i*modChildDirRec+4:]))
	}
	return mods, entries
}

// CheckOwners compares every decoded owner of cr with the in-memory owner
// through their content hashes (edit-stable: spans relative to the owner,
// contexts and DefIds by stable hash).
func CheckOwners(t testing.TB, tcx *middle.Ctxt, c base.CrateNum, cr *Crate) {
	t.Helper()
	hasher := base.NewStableHasher(tcx.Sess().Sources, stableHashEnv{tcx})
	hash := func(info *hir.OwnerInfo) [16]byte {
		return hir.HashOwner(info, &hir.StableHashHooks{Sources: tcx.Sess().Sources, Base: hir.OwnerSpan(info.OwnerNode()),
			DefPathHash: tcx.DefPathHash, CtxtHash: hasher.CtxtStableHash}, hir.EncodeHash)
	}
	bad := 0
	for _, o := range cr.OwnerDefs() {
		got, want := cr.Owner(o), tcx.HirOwnerInfo(o)
		if hash(got) != hash(want) {
			if bad++; bad <= 10 {
				t.Errorf("owner %s differs after decoding%s %s", tcx.DefPathDebugStr(o), ownerDiff(got, want), SpanDiff(got, want))
			}
		}
		if stored, _, _ := cr.OwnerHash(o); stored != hash(want) {
			t.Errorf("owner %s: stored hash differs", tcx.DefPathDebugStr(o))
		}
	}
}

func attrText(attrs []*syntax.Attribute) []byte {
	var w codec.Writer
	syntax.EncodeAttrs(&w, attrs, ifaceHooks{})
	return w.Bytes()
}

func tokenText(ts syntax.TokenStream) []byte {
	var w codec.Writer
	syntax.EncodeTokens(&w, ts, ifaceHooks{})
	return w.Bytes()
}

// deepEqualNil is reflect.DeepEqual treating nil and empty slices and maps
// alike.
func deepEqualNil(a, b any) bool {
	va, vb := reflect.ValueOf(a), reflect.ValueOf(b)
	if (va.Kind() == reflect.Slice || va.Kind() == reflect.Map) && va.Len() == 0 && vb.Len() == 0 {
		return true
	}
	if va.Kind() == reflect.Pointer && !va.IsNil() && !vb.IsNil() {
		ea, eb := va.Elem(), vb.Elem()
		if ea.Kind() == reflect.Struct {
			for i := range ea.NumField() {
				if !deepEqualNil(ea.Field(i).Interface(), eb.Field(i).Interface()) {
					return false
				}
			}
			return true
		}
	}
	return reflect.DeepEqual(a, b)
}

// CheckProviders compares the per-crate queries of crate c answered
// through the extern providers of tcx2 (where c is loaded from metadata
// and [Register] ran) with tcx (in-memory state), in parallel per
// definition.
func CheckProviders(t testing.TB, tcx, tcx2 *middle.Ctxt, c base.CrateNum) {
	t.Helper()
	var mu sync.Mutex
	errs := 0
	fail := func(format string, args ...any) {
		mu.Lock()
		defer mu.Unlock()
		if errs++; errs <= 20 {
			t.Errorf(format, args...)
		}
	}
	n := tcx.NumDefs(c)
	if tcx2.NumDefs(c) != n {
		t.Fatalf("NumDefs through middle: %d, want %d", tcx2.NumDefs(c), n)
	}
	var wg sync.WaitGroup
	workers := runtime.GOMAXPROCS(0)
	for w := range workers {
		wg.Add(1)
		a, b := tcx.Fork(), tcx2.Fork()
		go func() {
			defer wg.Done()
			h := &hygieneEq{expns: map[[2]base.ExpnId]bool{}}
			for i := w; i < n; i += workers {
				def := base.DefId{Krate: c, Index: base.DefIndex(i)}
				if a.DefKey(def) != b.DefKey(def) || a.DefPathHash(def) != b.DefPathHash(def) || a.DefKind(def) != b.DefKind(def) {
					fail("%v: def key/hash/kind differ", def)
				}
				if a.Visibility(def) != b.Visibility(def) || a.DefHasTypeOrConstParams(def) != b.DefHasTypeOrConstParams(def) {
					fail("%v: visibility/generic differ", def)
				}
				if !bytes.Equal(attrText(a.Attrs(def)), attrText(b.Attrs(def))) {
					fail("%v: attrs differ", def)
				}
				if !h.expn(a.ExpnThatDefined(def), b.ExpnThatDefined(def)) {
					fail("%v: expn_that_defined differs", def)
				}
				if a.IsHirOwner(def) {
					if a.LocalDefIdToHirId(def) != b.LocalDefIdToHirId(def) {
						fail("%v: hir id differs", def)
					}
					for _, q := range []*middle.Query[base.DefId, middle.Fingerprint]{middle.OwnerSigFingerprintQuery,
						middle.OwnerBodyFingerprintQuery, middle.OwnerPosFingerprintQuery} {
						if q.Get(a, def) != q.Get(b, def) {
							fail("%v: %s differs", def, q.Name())
						}
					}
				}
				if cr, ok := b.CrateStore(c).(*Crate); ok {
					if i, ok := cr.DefIndexOfHash(a.DefPathHash(def)); !ok || b.DefPathHash(base.DefId{Krate: c, Index: i}) != a.DefPathHash(def) {
						fail("%v: DefIndexOfHash failed", def)
					}
				}
			}
		}()
	}
	wg.Wait()
	crateTables := []struct {
		name      string
		got, want any
	}{
		{"hir_crate_items", tcx2.HirCrateItems(c), tcx.HirCrateItems(c)},
		{"crate_features", tcx2.CrateFeatures(c).Names(), tcx.CrateFeatures(c).Names()},
		{"lang items", tcx2.CrateLangItemDefs(c), tcx.CrateLangItemDefs(c)},
		{"diag items", tcx2.CrateDiagnosticItemDefs(c), tcx.CrateDiagnosticItemDefs(c)},
		{"impl_headers", tcx2.ImplHeaders(c), tcx.ImplHeaders(c)},
		{"crate_trait_impls", tcx2.CrateTraitImpls(c), tcx.CrateTraitImpls(c)},
		{"crate_inherent_impls", tcx2.CrateInherentImpls(c), tcx.CrateInherentImpls(c)},
		{"codegen_roots", tcx2.CrateCodegenRoots(c), tcx.CrateCodegenRoots(c)},
	}
	for _, tb := range crateTables {
		if !deepEqualNil(tb.got, tb.want) {
			fail("%s through providers differs", tb.name)
		}
	}
	for t := middle.CrateTable(0); t <= middle.CrateTableDefs; t++ {
		k := middle.CrateTableKey{Crate: c, Table: t}
		if g, w := middle.CrateTableFingerprintQuery.Get(tcx2, k), middle.CrateTableFingerprintQuery.Get(tcx, k); g != w {
			fail("crate_table_fingerprint %d differs", t)
		}
	}
	for tr := range tcx.CrateTraitImpls(c) {
		k := middle.ImplSetKey{Trait: tr, Crate: c}
		if middle.ImplSetFingerprintQuery.Get(tcx2, k) != middle.ImplSetFingerprintQuery.Get(tcx, k) {
			fail("impl_set_fingerprint of %v differs", tr)
		}
	}
	for _, k := range tcx.Crates() {
		if tcx2.CrateVisibleSet(c).Has(k) != tcx.CrateVisibleSet(c).Has(k) {
			fail("crate_visible_set: crate %d differs", k)
		}
	}
}

// ownerDiff describes the first difference of the printed forms of two
// item owners ("" when not printable or equal).
func ownerDiff(got, want *hir.OwnerInfo) (out string) {
	defer func() {
		if recover() != nil {
			out = ""
		}
	}()
	gi, ok1 := got.OwnerNode().(*hir.Item)
	wi, ok2 := want.OwnerNode().(*hir.Item)
	if !ok1 || !ok2 {
		return ""
	}
	g, w := strings.Split(hir.PrettyItem(nil, gi, nil), "\n"), strings.Split(hir.PrettyItem(nil, wi, nil), "\n")
	for i := range min(len(g), len(w)) {
		if g[i] != w[i] {
			return fmt.Sprintf(": line %d\n got: %s\nwant: %s", i, g[i], w[i])
		}
	}
	if len(g) != len(w) {
		return fmt.Sprintf(": %d vs %d lines", len(g), len(w))
	}
	return ": printed forms equal (spans or contexts differ)"
}

type spanRec struct {
	spans []base.Span
}

func (s *spanRec) EncodeSpan(w *codec.Writer, sp base.Span)  { s.spans = append(s.spans, sp) }
func (s *spanRec) EncodeSymbol(w *codec.Writer, x string)    {}
func (s *spanRec) EncodeDefId(w *codec.Writer, d base.DefId) {}

// SpanDiff reports the first span that differs between two owners.
func SpanDiff(got, want *hir.OwnerInfo) string {
	a, b := &spanRec{}, &spanRec{}
	hir.EncodeOwner(got, a, hir.EncodeHash)
	hir.EncodeOwner(want, b, hir.EncodeHash)
	h := &hygieneEq{expns: map[[2]base.ExpnId]bool{}}
	for i := range min(len(a.spans), len(b.spans)) {
		if !h.span(a.spans[i], b.spans[i]) {
			g, w := a.spans[i], b.spans[i]
			return fmt.Sprintf("span %d: got %v marks %v, want %v marks %v", i, g, g.Ctxt.Marks(), w, w.Ctxt.Marks())
		}
	}
	return fmt.Sprintf("%d vs %d spans", len(a.spans), len(b.spans))
}

// FirstOwnerDiff returns the first owner whose OWNERS record differs
// between two encodings and the byte offset inside the record.
func FirstOwnerDiff(a, b []byte) (base.DefIndex, int, bool) {
	ca, _ := parseContainer(a)
	cb, _ := parseContainer(b)
	oa, ob := ca.secs[secOwners], cb.secs[secOwners]
	for i := 0; i < len(oa) && i < len(ob); i++ {
		if oa[i] != ob[i] {
			return base.DefIndex(le.Uint32(oa[i/ownerRecSize*ownerRecSize:])), i % ownerRecSize, true
		}
	}
	return 0, 0, len(oa) != len(ob)
}
