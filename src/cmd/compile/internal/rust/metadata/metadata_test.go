package metadata

import (
	"bytes"
	"errors"
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/codec"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/session"
	"cmd/compile/internal/rust/syntax"
	"cmd/compile/internal/rust/ty"
)

// fakeStore is the in-memory crate store of the synthetic crate.
type fakeStore struct {
	children map[base.DefIndex][]middle.ModChild
	direct   []base.CrateNum
}

func (s *fakeStore) ModuleChildren(mod base.DefId) []middle.ModChild { return s.children[mod.Index] }

func (s *fakeStore) ModuleChild(mod base.DefId, ns base.Namespace, key base.IdentKey) (middle.ModChild, bool) {
	for _, c := range s.children[mod.Index] {
		if n, _ := c.Res.Def.Tag.Namespace(); n == ns && c.Ident.Macros20Key() == key {
			return c, true
		}
	}
	return middle.ModChild{}, false
}

func (s *fakeStore) Macro(base.DefId) *middle.MacroDefData { return nil }

func (s *fakeStore) ProcMacros() []middle.MacroDefData { return nil }

func (s *fakeStore) ExpnThatDefined(base.DefId) base.ExpnId { return base.RootExpn }

func (s *fakeStore) ExpnParentModule(base.ExpnId) (base.DefId, bool) { return base.NoDef, false }

func (s *fakeStore) DirectDeps() []base.CrateNum { return s.direct }

func (s *fakeStore) Loads() []middle.CrateLoad {
	out := make([]middle.CrateLoad, len(s.direct))
	for i, c := range s.direct {
		out[i] = middle.CrateLoad{Crate: c, Direct: true}
	}
	return out
}

// synthCrate builds a session with crates b (0), a (1, encoded) and main
// (2, root) and fills crate a with definitions of most kinds and its
// tables through test providers.
func synthCrate(t testing.TB) (*middle.Ctxt, base.CrateNum) {
	t.Helper()
	sm := base.NewSourceMap()
	src := "mod m { pub struct S; }\npub fn f() {}\nmacro_rules! mac {}\npub static mut ST: u8 = 0;\npub use m::S;\nenum E { V }\nimpl X for S {}\n"
	g := &session.Graph{Root: 2, Crates: []*session.Crate{
		{Num: 0, Name: "b", StableID: 0xbbbb},
		{Num: 1, Name: "a", StableID: 0xaaaa, Edition: base.Edition2021, RootFileName: "src/lib.rs",
			Types: []session.CrateType{session.CrateRlib}, TargetCfgStamp: 77, OptLevel: 2, DebugAssertions: true,
			NativeLibs: []session.NativeLib{{Kind: "static", Name: "z", WholeArchive: true, Path: "/x/libz.a"}},
			LinkSearch: []string{"/x"}, RemapPathPrefix: []session.RemapPrefix{{From: "/src", To: "/r"}}},
		{Num: 2, Name: "main", StableID: 0xcccc},
	}}
	sess := &session.Session{Graph: g, Sources: sm, BuildID: [32]byte{1, 2, 3}}
	file := sm.AddFile("/src/a/lib.rs", []byte(src), 1, base.Edition2021)
	at := func(s string) base.Span {
		i := strings.Index(src, s)
		if i < 0 {
			t.Fatalf("no %q in source", s)
		}
		return base.Span{Lo: file.Start + base.Pos(i), Hi: file.Start + base.Pos(i+len(s))}
	}
	tcx := middle.New(sess)
	root0 := tcx.CreateCrateRoot(0, base.Span{})
	root := tcx.CreateCrateRoot(1, base.Span{Lo: file.Start, Hi: file.End()})
	def := func(parent base.DefId, k ty.DefPathDataKind, name string, d middle.DefData) base.DefId {
		return tcx.CreateDef(parent, ty.DefPathData{Kind: k, Name: name}, d)
	}
	m := def(root, ty.DPTypeNs, "m", middle.DefData{Kind: base.DefMod, Span: at("mod m")})
	s := def(m, ty.DPTypeNs, "S", middle.DefData{Kind: base.DefStruct, Span: at("pub struct S;")})
	ctor := def(s, ty.DPCtor, "", middle.DefData{Kind: base.DefCtor, CtorOf: base.CtorOfStruct, CtorKind: base.CtorConst, Span: at("S;")})
	f := def(root, ty.DPValueNs, "f", middle.DefData{Kind: base.DefFn, Span: at("pub fn f()")})
	mac := def(root, ty.DPMacroNs, "mac", middle.DefData{Kind: base.DefMacro, MacroKind: base.MacroDerive, Span: at("macro_rules! mac {}")})
	st := def(root, ty.DPValueNs, "ST", middle.DefData{Kind: base.DefStatic, StaticMut: true, StaticNested: true, Span: at("ST")})
	use := def(root, ty.DPUse, "", middle.DefData{Kind: base.DefUse, Span: at("pub use m::S;")})
	e := def(root, ty.DPTypeNs, "E", middle.DefData{Kind: base.DefEnum, Span: at("enum E")})
	v := def(e, ty.DPTypeNs, "V", middle.DefData{Kind: base.DefVariant, Span: at("V")})
	impl0 := def(root, ty.DPImpl, "", middle.DefData{Kind: base.DefImpl, ImplOfTrait: true, Span: at("impl X for S {}")})
	impl1 := def(root, ty.DPImpl, "", middle.DefData{Kind: base.DefImpl})

	vis := map[base.DefId]ty.Visibility{s: ty.VisPublic, f: ty.VisPublic, st: ty.VisPublic, use: ty.VisPublic, mac: ty.VisPublic}
	middle.VisibilityQuery.ProvideFor(tcx, func(tcx *middle.Ctxt, d base.DefId) ty.Visibility {
		if _, ok := vis[d]; ok || d.Index == 0 {
			return ty.VisPublic
		}
		return ty.VisRestricted(tcx.ParentModule(d))
	})
	middle.CrateLangItemDefsQuery.ProvideFor(tcx, func(*middle.Ctxt, base.CrateNum) []middle.NamedDef {
		return []middle.NamedDef{{Name: "sized", Def: s}, {Name: "copy", Def: f}, {Name: "sized", Def: ctor}}
	})
	middle.CrateDiagnosticItemDefsQuery.ProvideFor(tcx, func(*middle.Ctxt, base.CrateNum) []middle.NamedDef {
		return []middle.NamedDef{{Name: "Vec", Def: s}}
	})
	// The synthetic crate's owners are synthetic HIR nodes (real owners are
	// checked on real crates).
	middle.HirCrateItemsQuery.ProvideFor(tcx, func(*middle.Ctxt, base.CrateNum) *middle.ModuleItems {
		return &middle.ModuleItems{CrateRoot: base.NoDef, Submodules: []base.DefId{root, m},
			Opaques: []base.DefId{m, s, f, mac, st, use, e, impl0, impl1}, BodyOwners: []base.DefId{f, st}}
	})
	middle.HirOwnerQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) *hir.OwnerInfo {
		return &hir.OwnerInfo{Nodes: hir.NewSyntheticOwner(d)}
	})
	middle.ConstnessQuery.ProvideFor(tcx, func(*middle.Ctxt, base.DefId) ty.Constness { return ty.ConstnessNotConst })
	middle.AssociatedItemDefIdsQuery.ProvideFor(tcx, func(*middle.Ctxt, base.DefId) []base.DefId { return nil })
	middle.AttrsQuery.ProvideFor(tcx, func(*middle.Ctxt, base.DefId) []*syntax.Attribute { return nil })
	middle.DefHasTypeOrConstParamsQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) bool { return d == f })
	middle.ImplHeadersQuery.ProvideFor(tcx, func(*middle.Ctxt, base.CrateNum) []middle.ImplHeader {
		return []middle.ImplHeader{{Impl: impl0, Trait: s, SelfTyKind: middle.ImplSelfTySimplified,
			SelfTy: ty.SimplifiedType{Kind: ty.SimpAdt, Def: root0}}, {Impl: impl1, Trait: base.NoDef, SelfTyKind: middle.ImplSelfTyBlanket}}
	})
	middle.TraitImplsByTraitInCrateQuery.ProvideFor(tcx, func(*middle.Ctxt, base.CrateNum) map[base.DefId][]base.DefId {
		return map[base.DefId][]base.DefId{s: {impl0}, root0: {impl1, impl0}}
	})
	middle.CrateTraitImplsQuery.ProvideFor(tcx, func(*middle.Ctxt, base.CrateNum) map[base.DefId][]middle.ImplHeader {
		return map[base.DefId][]middle.ImplHeader{s: {{Impl: impl0, Trait: s, SelfTyKind: middle.ImplSelfTyBlanket}}}
	})
	middle.CrateInherentImplsQuery.ProvideFor(tcx, func(*middle.Ctxt, base.CrateNum) *middle.CrateInherentImpls {
		return &middle.CrateInherentImpls{InherentImpls: map[base.DefId][]base.DefId{s: {impl1}},
			IncoherentImpls: map[ty.SimplifiedType][]base.DefId{{Kind: ty.SimpStr, Def: base.NoDef}: {impl1}}}
	})
	middle.CrateMayHaveIncoherentImplsQuery.ProvideFor(tcx, func(*middle.Ctxt, base.CrateNum) bool { return true })
	middle.CrateCodegenRootsQuery.ProvideFor(tcx, func(*middle.Ctxt, base.CrateNum) []middle.RootItem {
		return []middle.RootItem{{Def: f, Generic: true, Symbol: "f_sym", Role: middle.RootExtern}}
	})
	middle.CrateNativeLibsQuery.ProvideFor(tcx, func(*middle.Ctxt, base.CrateNum) []session.NativeLib {
		return []session.NativeLib{{Kind: "dylib", Name: "m"}}
	})
	middle.CrateCodegenAttrItemsQuery.ProvideFor(tcx, func(*middle.Ctxt, base.CrateNum) []base.DefId { return []base.DefId{f, st} })
	middle.CrateLinkForeignModsQuery.ProvideFor(tcx, func(*middle.Ctxt, base.CrateNum) []middle.LinkForeignMod { return nil })
	middle.HirModuleItemsQuery.ProvideFor(tcx, func(_ *middle.Ctxt, mod base.DefId) *middle.ModuleItems {
		if mod == m {
			return &middle.ModuleItems{CrateRoot: base.NoDef, FreeItems: []base.DefId{s}}
		}
		return &middle.ModuleItems{CrateRoot: base.NoDef, Submodules: []base.DefId{m},
			FreeItems: []base.DefId{m, f, mac, st, use, e, impl1, impl0}, BodyOwners: []base.DefId{st, f}}
	})
	middle.CrateFeaturesQuery.ProvideFor(tcx, func(*middle.Ctxt, base.CrateNum) *middle.Features {
		return middle.NewFeatures([]string{"rustc_attrs", "lang_items"})
	})
	middle.CrateVisibleSetQuery.ProvideFor(tcx, func(_ *middle.Ctxt, c base.CrateNum) *middle.CrateSet {
		set := middle.NewCrateSet(3)
		set.Add(c)
		set.Add(0)
		return set
	})
	id := func(name string, sp base.Span) base.Ident { return base.Ident{Name: name, Span: sp} }
	tcx.SetCrateStore(1, &fakeStore{direct: []base.CrateNum{0}, children: map[base.DefIndex][]middle.ModChild{
		root.Index: {
			{Ident: id("m", at("m ")), Res: hir.DefRes(hir.Kind(base.DefMod), m), Vis: ty.VisRestricted(root)},
			{Ident: id("f", at("f()")), Res: hir.DefRes(hir.Kind(base.DefFn), f), Vis: ty.VisPublic},
			{Ident: id("mac", at("mac")), Res: hir.DefRes(hir.MacroDefKind(hir.MacroKindsBang|hir.MacroKindsDerive), mac), Vis: ty.VisPublic},
			{Ident: id("ST", at("ST")), Res: hir.DefRes(hir.StaticDefKind(hir.Unsafe, hir.Mut, false), st), Vis: ty.VisPublic},
			{Ident: id("E", at("E ")), Res: hir.DefRes(hir.Kind(base.DefEnum), e), Vis: ty.VisRestricted(root)},
			{Ident: id("S", at("S;\nenum")), Res: hir.DefRes(hir.Kind(base.DefStruct), s), Vis: ty.VisPublic, Reexport: []base.DefId{use}},
			{Ident: id("S", at("S;\nenum")), Res: hir.DefRes(hir.CtorDefKind(base.CtorOfStruct, base.CtorConst), ctor), Vis: ty.VisPublic, Reexport: []base.DefId{use}},
			{Ident: id("b", base.Span{}), Res: hir.DefRes(hir.Kind(base.DefMod), root0), Vis: ty.VisRestricted(root)},
		},
		m.Index: {{Ident: id("S", at("S;")), Res: hir.DefRes(hir.Kind(base.DefStruct), s), Vis: ty.VisPublic}},
		e.Index: {{Ident: id("V", at("V")), Res: hir.DefRes(hir.Kind(base.DefVariant), v), Vis: ty.VisPublic}},
	}})
	return tcx, 1
}

func TestSyntheticRoundtrip(t *testing.T) {
	tcx, c := synthCrate(t)
	b1, err := Encode(tcx, c)
	if err != nil {
		t.Fatal(err)
	}
	b2, err := Encode(tcx, c)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(b1, b2) {
		t.Fatal("two encodes differ")
	}
	for _, data := range [][]byte{b1, Rlib(b1)} {
		tcx2 := middle.New(tcx.Sess())
		cr, err := Load(tcx2, c, data)
		if err != nil {
			t.Fatal(err)
		}
		CheckLoaded(t, tcx, c, cr)
		if got := tcx2.DefPath(base.DefId{Krate: c, Index: 2}).StringNoCrateVerbose(); got != "::m::S" {
			t.Errorf("DefPath through the installed table = %q", got)
		}
		h := cr.Header()
		k := tcx.Crate(c)
		if h.Name != "a" || h.StableCrateID != k.StableID || h.CfgStamp != 77 || h.OptLevel != 2 || !h.DebugAssertions ||
			h.RootFileName != "src/lib.rs" || len(h.NativeLibs) != 1 || h.NativeLibs[0] != k.NativeLibs[0] ||
			len(h.Remap) != 1 || h.Remap[0] != k.RemapPathPrefix[0] || h.BuildID != tcx.Sess().BuildID ||
			len(h.Deps) != 1 || h.Deps[0] != (Dep{StableCrateID: 0xbbbb, Name: "b", Direct: true}) {
			t.Errorf("header %+v", h)
		}
	}
	pm := EncodeProcMacroCrate(&Header{Name: "pm", StableCrateID: 0xaaaa, BuildID: tcx.Sess().BuildID},
		[]middle.MacroDefData{{Kind: middle.MacroDefProcDerive, Name: "Ser", MacroKinds: hir.MacroKindsDerive, HelperAttrs: []string{"serde"},
			ProcMacro: middle.ProcMacroRef{Dylib: "/x/libpm.so", Name: "Ser"}}})
	pcr, err := Load(middle.New(tcx.Sess()), c, pm)
	if err != nil {
		t.Fatal(err)
	}
	if err := pcr.Verify(); err != nil {
		t.Fatal(err)
	}
	if ps := pcr.ProcMacros(); len(ps) != 1 || ps[0].HelperAttrs[0] != "serde" || ps[0].ProcMacro.Dylib != "/x/libpm.so" {
		t.Errorf("proc macros %+v", ps)
	}
	if ch, ok := pcr.ModuleChild(base.DefId{Krate: c}, base.MacroNS, base.IdentKey{Name: "Ser"}); !ok || pcr.Macro(ch.Res.DefId).Name != "Ser" {
		t.Errorf("proc macro child %+v %v", ch, ok)
	}
	h, err := ReadHeader(Rlib(b1))
	if err != nil || h.Name != "a" {
		t.Fatalf("ReadHeader(rlib) = %+v, %v", h, err)
	}
}

func TestLoadRejects(t *testing.T) {
	tcx, c := synthCrate(t)
	b, err := Encode(tcx, c)
	if err != nil {
		t.Fatal(err)
	}
	other := *tcx.Sess()
	other.BuildID = [32]byte{9}
	if _, err := Load(middle.New(&other), c, b); err == nil || !strings.Contains(err.Error(), "different gorustc") {
		t.Errorf("build id mismatch: %v", err)
	}
	if _, err := Load(middle.New(tcx.Sess()), 0, b); err == nil || !strings.Contains(err.Error(), "stable crate id") {
		t.Errorf("stable id mismatch: %v", err)
	}
	bad := bytes.Clone(b)
	bad[offVersion]++
	if _, err := Load(middle.New(tcx.Sess()), c, bad); err == nil || !strings.Contains(err.Error(), "format version") {
		t.Errorf("version mismatch: %v", err)
	}
}

// TestCorrupt truncates and mutates an encoding: loading or verifying must
// fail with an error (or succeed), never crash.
func TestCorrupt(t *testing.T) {
	tcx, c := synthCrate(t)
	b, err := Encode(tcx, c)
	if err != nil {
		t.Fatal(err)
	}
	try := func(data []byte) error {
		cr, err := Load(middle.New(tcx.Sess()), c, data)
		if err != nil {
			return err
		}
		return cr.Verify()
	}
	for n := 0; n < len(b); n += 1 + n/16 {
		if err := try(b[:n]); err == nil {
			t.Errorf("truncation to %d bytes accepted", n)
		}
	}
	if _, err := Member(Rlib(b)[:len(arMagic)+arHdrSize+10]); err == nil {
		t.Error("truncated rlib accepted")
	}
	ct, _ := parseContainer(b)
	// Hygiene and source tables are validated by base; mutate the rest.
	var mutable []int
	for id, s := range ct.secs {
		if sectionID(id) == secSources || sectionID(id) == secHygiene || len(s) == 0 {
			continue
		}
		off := int(le.Uint64(b[prefixSize+id*dirEntrySize+8:]))
		for i := range s {
			mutable = append(mutable, off+i)
		}
	}
	rng := rand.New(rand.NewPCG(1, 2))
	for range 2000 {
		bad := bytes.Clone(b)
		for range 1 + rng.IntN(4) {
			bad[mutable[rng.IntN(len(mutable))]] ^= byte(1 + rng.IntN(255))
		}
		if err := try(bad); err != nil {
			var ce *CorruptError
			if !errors.As(err, &ce) && !strings.Contains(err.Error(), "corrupt") {
				t.Fatalf("unexpected error kind: %v", err)
			}
		}
	}
}

// TestStableTags pins the byte values DEFS stores for kinds that only
// borrow checking will create, so that reordering the enums is noticed
// (and the format version bumped).
func TestStableTags(t *testing.T) {
	if base.DefLifetimeParam != 26 || ty.DPLifetimeNs != 8 || ty.DPOpaqueLifetime != 13 {
		t.Errorf("stored tags changed: DefLifetimeParam=%d DPLifetimeNs=%d DPOpaqueLifetime=%d: bump FormatVersion and update this test",
			base.DefLifetimeParam, ty.DPLifetimeNs, ty.DPOpaqueLifetime)
	}
}

// TestEncodedTypeShapes fails when a type the tables encode field by field
// gains or loses a field: the encoder and decoder must be extended (and
// FormatVersion bumped) before the count here is updated.
func TestEncodedTypeShapes(t *testing.T) {
	shapes := []struct {
		v      any
		fields int
	}{
		{middle.AssocItemHeader{}, 6},
		{middle.ImplHeader{}, 4},
		{middle.RootItem{}, 5},
		{middle.MacroDefData{}, 13},
		{middle.ModChild{}, 4},
		{middle.LinkForeignMod{}, 2},
		{middle.ModuleItems{}, 10},
		{middle.CrateInherentImpls{}, 2},
		{session.NativeLib{}, 7},
		{ty.SimplifiedType{}, 4},
		{hir.Res{}, 7},
		{hir.DefKind{}, 8},
		{middle.DefData{}, 11},
	}
	for _, s := range shapes {
		if n := reflect.TypeOf(s.v).NumField(); n != s.fields {
			t.Errorf("%T has %d fields, metadata encodes %d: extend the codec", s.v, n, s.fields)
		}
	}
}

var testSectionOnce sync.Once

const testSection = SectionID(firstOpaque) + 60

// TestOpaqueSection registers a section that writes a DefId, a symbol and
// a span through the encoder's hooks and reads them back after loading.
func TestOpaqueSection(t *testing.T) {
	registered := false
	testSectionOnce.Do(func() {
		RegisterSection(testSection, "TEST", func(tcx *middle.Ctxt, c base.CrateNum, h EncodeHooks) ([]byte, error) {
			var w codec.Writer
			h.EncodeDefId(&w, base.DefId{Krate: c, Index: 2})
			h.EncodeSymbol(&w, "opaque")
			h.EncodeSpan(&w, tcx.DefData(base.DefId{Krate: c, Index: 2}).Span)
			return w.Bytes(), nil
		}, func(*middle.Ctxt) { registered = true })
	})
	tcx, c := synthCrate(t)
	b, err := Encode(tcx, c)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(SectionSizes(b), func(s SectionSize) bool { return s.Name == "TEST" }) {
		t.Fatal("no TEST section in the file")
	}
	tcx2 := middle.New(tcx.Sess())
	cr, err := Load(tcx2, c, b)
	if err != nil {
		t.Fatal(err)
	}
	Register(tcx2)
	if !registered || CrateOf(tcx2, c) != cr || CrateOf(tcx2, 0) != nil {
		t.Fatalf("registration/lookup: %v %v", registered, CrateOf(tcx2, c))
	}
	r := codec.NewReader(cr.Section(testSection))
	d, s, sp := cr.DecodeDefId(r), cr.DecodeSymbol(r), cr.DecodeSpan(r)
	if d != (base.DefId{Krate: c, Index: 2}) || s != "opaque" || sp.Lo != tcx.DefData(d).Span.Lo || !r.Done() {
		t.Errorf("decoded %v %q %v", d, s, sp)
	}
	if len(cr.Section(SectionMIR)) != 0 {
		t.Error("absent section not empty")
	}
}
