package metadata

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/codec"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/syntax"
	"cmd/compile/internal/rust/ty"
)

// EncodeProcMacroCrate writes the metadata of a proc-macro crate compiled
// by the real rustc (hybrid mode): header h, a crate root and one public
// macro definition per entry of macros (DefIndex i+1, in order), exported
// from the root. Macro spans and bodies are not recorded. h.Deps, the
// hashes and BuildID are written as given.
func EncodeProcMacroCrate(h *Header, macros []middle.MacroDefData) []byte {
	e := &encoder{str: newStrtab(), spans: base.NewSpanEncoder(base.NewSourceMap(), 0, func(k base.CrateNum) (uint32, bool) { return 0, k == 0 })}
	n := 1 + len(macros)
	defs := make([]byte, n*defRecSize)
	root := ty.DisambiguatedDefPathData{Data: ty.DefPathData{Kind: ty.DPCrateRoot}}
	rootDPH := middle.DefPathHashOf(h.StableCrateID, 0, root)
	putDef := func(i int, parent uint32, kind base.DefKind, p ty.DisambiguatedDefPathData, dph uint64) {
		rec := defs[i*defRecSize:]
		le.PutUint64(rec[defOffDPH:], dph)
		le.PutUint32(rec[defOffParent:], parent)
		le.PutUint32(rec[defOffName:], e.str.ref(p.Data.Name))
		le.PutUint32(rec[defOffDisamb:], p.Disambiguator)
		le.PutUint32(rec[defOffVisMod:], uint32(base.InvalidDefIndex))
		rec[defOffKind] = byte(kind)
		rec[defOffPath] = byte(p.Data.Kind)
		le.PutUint16(rec[defOffFlags:], defFlagVisPublic)
	}
	putDef(0, uint32(base.InvalidDefIndex), base.DefMod, root, rootDPH)
	var children []middle.ModChild
	var ms sparseWriter
	seen := map[string]uint32{}
	for i, m := range macros {
		p := ty.DisambiguatedDefPathData{Data: ty.DefPathData{Kind: ty.DPMacroNs, Name: m.Name}, Disambiguator: seen[m.Name]}
		seen[m.Name]++
		putDef(i+1, 0, base.DefMacro, p, middle.DefPathHashOf(h.StableCrateID, rootDPH, p))
		def := base.DefId{Index: base.DefIndex(i + 1)}
		children = append(children, middle.ModChild{Ident: base.Ident{Name: m.Name},
			Res: hir.DefRes(hir.MacroDefKind(m.MacroKinds), def), Vis: ty.VisPublic})
		m.Span, m.Body = base.Span{}, syntax.TokenStream{}
		e.writeMacro(ms.add(uint32(i+1)), &m)
	}
	var pw codec.Writer
	pw.Int(len(macros))
	for _, m := range macros {
		pw.Uvarint(uint64(e.str.ref(m.Name)))
	}
	procs := pw.Bytes()
	e.store = staticStore{0: children}
	var secs [maxSections][]byte
	secs[secDeps] = encodeDeps(h.Deps, e.str)
	secs[secDefs] = defs
	secs[secModChild] = e.encodeModChildren([]base.DefIndex{0})
	secs[secModItems] = e.encodeModItemsOf(&middle.ModuleItems{CrateRoot: base.DefId{}, Submodules: []base.DefId{{}}},
		map[base.DefIndex]*middle.ModuleItems{0: {CrateRoot: base.NoDef}})
	secs[secMacros] = append(le.AppendUint32(nil, uint32(len(procs))), append(procs, ms.bytes()...)...)
	empty := new(sparseWriter).bytes()
	secs[secAttrs], secs[secExpn], secs[secAssocHeaders] = empty, empty, empty
	for _, id := range []sectionID{secImplHeaders, secTraitImplsByTrait, secCrateTraitImpls, secRoots, secNativeLibs,
		secCodegenAttrItems, secLinkForeignMods} {
		secs[id] = []byte{0}
	}
	secs[secInherentImpls] = []byte{0, 0, 0}
	secs[secHygiene], secs[secSources] = e.spans.Finish(e.writeDefRef, nil)
	secs[secStr] = e.str.buf
	secs[secHeader] = encodeHeader(h)
	return buildFile(h.BuildID, h.StableCrateID, schemaHash(), &secs)
}

// EncodeHeaderOnly writes a metadata file with header h whose tables are
// empty (a crate with only its root module): the inverse of [ReadHeader]
// for driver tests.
func EncodeHeaderOnly(h *Header) []byte { return EncodeProcMacroCrate(h, nil) }

// staticStore serves fixed module children (synthetic crates).
type staticStore map[base.DefIndex][]middle.ModChild

func (s staticStore) ModuleChildren(mod base.DefId) []middle.ModChild { return s[mod.Index] }
func (s staticStore) ModuleChild(base.DefId, base.Namespace, base.IdentKey) (middle.ModChild, bool) {
	return middle.ModChild{}, false
}
func (staticStore) Macro(base.DefId) *middle.MacroDefData           { return nil }
func (staticStore) ProcMacros() []middle.MacroDefData               { return nil }
func (staticStore) ExpnThatDefined(base.DefId) base.ExpnId          { return base.RootExpn }
func (staticStore) ExpnParentModule(base.ExpnId) (base.DefId, bool) { return base.NoDef, false }
func (staticStore) DirectDeps() []base.CrateNum                     { return nil }
func (staticStore) Loads() []middle.CrateLoad                       { return nil }
