package metadata

import (
	"cmp"
	"fmt"
	"hash/fnv"
	"slices"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/codec"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
)

// encoder holds the state of one Encode call. It runs on one goroutine.
type encoder struct {
	tcx    *middle.Ctxt
	c      base.CrateNum
	store  middle.CrateStore
	str    *strtab
	depOf  []uint32 // DefRef dep number by session CrateNum; 0 = none
	spans  *base.SpanEncoder
	hasher *base.StableHasher
}

// encodeError carries an encoding failure to encode's recover.
type encodeError struct{ err error }

func (e *encoder) failf(format string, args ...any) {
	panic(encodeError{fmt.Errorf("metadata of crate `%s`: "+format, append([]any{e.tcx.CrateName(e.c)}, args...)...)})
}

// dep returns the DefRef dep number of crate k.
func (e *encoder) dep(k base.CrateNum) (uint32, bool) {
	if k == e.c {
		return 0, true
	}
	if int(k) < len(e.depOf) && e.depOf[k] != 0 {
		return e.depOf[k], true
	}
	return 0, false
}

// writeDefRef writes d as a DefRef: dep number and DefIndex as uvarints.
func (e *encoder) writeDefRef(w *codec.Writer, d base.DefId) {
	dep, ok := e.dep(d.Krate)
	if !ok || !d.IsValid() {
		e.failf("reference to %v outside the crate's dependency closure", d)
	}
	w.Uvarint(uint64(dep))
	w.Uvarint(uint64(d.Index))
}

// localIndex returns the DefIndex of d, which must be a definition of the
// crate being encoded.
func (e *encoder) localIndex(d base.DefId, what string) uint32 {
	if d.Krate != e.c || !d.IsValid() {
		e.failf("%s %v is not a definition of the crate", what, d)
	}
	return uint32(d.Index)
}

// Encode serializes crate c of tcx as a metadata file. The crate's eager
// phase must have run in this process, with its in-memory state registered
// as tcx.SourceStore(c) and its late resolution forced
// (resolve's ForceLateResolution, which creates the synthetic definitions
// in a deterministic order); its owners are best lowered beforehand in
// parallel (lower.LowerCrate). Encode forces every remaining lazily created
// definition (owners, associated items of traits and impls, impl and root
// tables) before writing the definition table, and fails if a definition
// of the crate is created after that: downstream sessions never create
// definitions in an upstream crate. Crates encoded in one process must be
// encoded in dependency order (expansions belong to the first crate that
// encodes them).
//
// # Errors
//
// Fails if the crate has no in-memory state, its tables refer to a
// definition outside the crate's dependency closure, or its definition
// table changed during encoding.
func Encode(tcx *middle.Ctxt, c base.CrateNum) (out []byte, err error) {
	// Encoding reads base inputs; it is not a computation whose
	// dependencies are recorded.
	tcx.Untracked(func() { out, err = encode(tcx, c) })
	return out, err
}

func encode(tcx *middle.Ctxt, c base.CrateNum) (out []byte, err error) {
	defer func() {
		if r := recover(); r != nil {
			ee, ok := r.(encodeError)
			if !ok {
				panic(r)
			}
			out, err = nil, ee.err
		}
	}()
	store := tcx.SourceStore(c)
	if store == nil {
		return nil, fmt.Errorf("metadata of crate `%s`: the crate has no in-memory state", tcx.CrateName(c))
	}
	e := &encoder{tcx: tcx, c: c, store: store, str: newStrtab(), depOf: make([]uint32, len(tcx.Crates()))}
	e.hasher = base.NewStableHasher(tcx.Sess().Sources, stableHashEnv{tcx})
	h := e.header()
	e.spans = base.NewSpanEncoder(tcx.Sess().Sources, c, e.dep)
	e.spans.SetScopeModules(store.ExpnParentModule)

	// Tables whose queries may still create definitions come first.
	for i := range tcx.NumDefs(c) {
		def := base.DefId{Krate: c, Index: base.DefIndex(i)}
		switch tcx.DefKind(def) {
		case base.DefTrait, base.DefImpl:
			tcx.AssociatedItemDefIds(def)
		}
	}
	var secs [maxSections][]byte
	var hashes []ownerHashes
	secs[secOwners], secs[secOwnerBlobs], hashes = e.encodeOwners()
	secs[secImplHeaders] = e.encodeImplHeaders()
	secs[secTraitImplsByTrait] = e.encodeTraitImplsByTrait()
	secs[secCrateTraitImpls] = e.encodeCrateTraitImpls()
	secs[secInherentImpls] = e.encodeInherentImpls()
	secs[secRoots] = e.encodeRoots()
	secs[secNativeLibs] = e.encodeNativeLibs()
	secs[secCodegenAttrItems] = e.encodeCodegenAttrItems()
	secs[secLinkForeignMods] = e.encodeLinkForeignMods()
	secs[secAssocHeaders] = e.encodeAssocHeaders()
	ndefs := tcx.NumDefs(c)

	secs[secDeps] = encodeDeps(h.Deps, e.str)
	secs[secDefs] = e.encodeDefs()
	secs[secDefPathIndex] = encodeDefPathIndex(secs[secDefs])
	secs[secLang] = e.encodeNamed(tcx.CrateLangItemDefs(c), "lang item")
	secs[secDiag] = e.encodeNamed(tcx.CrateDiagnosticItemDefs(c), "diagnostic item")
	var mods, modLike []base.DefIndex
	for i := range ndefs {
		switch k := tcx.DefKind(base.DefId{Krate: c, Index: base.DefIndex(i)}); {
		case k == base.DefMod:
			mods = append(mods, base.DefIndex(i))
			modLike = append(modLike, base.DefIndex(i))
		case isModuleLike(k):
			modLike = append(modLike, base.DefIndex(i))
		}
	}
	secs[secModChild] = e.encodeModChildren(modLike)
	secs[secModItems] = e.encodeModItems(mods)
	secs[secAttrs] = e.encodeAttrs()
	secs[secMacros] = e.encodeMacros()
	secs[secExpn] = e.encodeExpn()
	e.encodeOpaque(&secs)
	if n := tcx.NumDefs(c); n != ndefs {
		e.failf("%d definitions were created while encoding (the def table must be closed first)", n-ndefs)
	}
	secs[secHygiene], secs[secSources] = e.spans.Finish(e.writeDefRef, e.hasher)
	secs[secStr] = e.str.buf
	h.DefTableFingerprint = tcx.DefTableFingerprint(c)
	h.InterfaceHash, h.ContentHash = e.crateHashes(hashes, &secs, e.interfaceBytes(&secs, modLike))
	secs[secHeader] = encodeHeader(h)
	return buildFile(tcx.Sess().BuildID, tcx.Crate(c).StableID, schemaHash(), &secs), nil
}

// schemaHash identifies the HIR codec schema the owner blobs follow.
func schemaHash() uint64 {
	f := fnv.New64a()
	f.Write([]byte(hir.CodecSchema))
	return f.Sum64()
}

// header builds the crate header and fills the dependency numbering: the
// crates c sees (its loaded closure), ordered by name and stable id so the
// numbering does not depend on session crate numbers.
func (e *encoder) header() *Header {
	tcx, c := e.tcx, e.c
	k := tcx.Crate(c)
	h := &Header{
		FormatVersion:    FormatVersion,
		BuildID:          tcx.Sess().BuildID,
		StableCrateID:    k.StableID,
		Name:             k.Name,
		RootFileName:     k.RootFileName,
		Edition:          k.Edition,
		Types:            k.Types,
		CfgStamp:         k.TargetCfgStamp,
		IsSysroot:        k.IsSysroot,
		OptLevel:         k.OptLevel,
		OptSize:          k.OptSize,
		DebugAssertions:  k.DebugAssertions,
		OverflowChecks:   k.OverflowChecks,
		UbChecks:         k.UbChecks,
		ContractChecks:   k.ContractChecks,
		ProcMacroDylib:   k.ProcMacroDylib,
		VirtualSourceDir: k.VirtualSourceDir,
		NativeLibs:       k.NativeLibs,
		LinkSearch:       k.LinkSearch,
		Remap:            k.RemapPathPrefix,
		RemapScope:       k.RemapPathScope,
		Features:         tcx.CrateFeatures(c).Names(),
	}
	seen := tcx.CrateVisibleSet(c)
	var deps []base.CrateNum
	for _, d := range tcx.Crates() {
		if d != c && seen.Has(d) {
			deps = append(deps, d)
		}
	}
	slices.SortFunc(deps, func(a, b base.CrateNum) int {
		ka, kb := tcx.Crate(a), tcx.Crate(b)
		return cmp.Or(cmp.Compare(ka.Name, kb.Name), cmp.Compare(ka.StableID, kb.StableID))
	})
	direct := e.store.DirectDeps()
	for i, d := range deps {
		e.depOf[d] = uint32(i + 1)
		h.Deps = append(h.Deps, Dep{StableCrateID: tcx.Crate(d).StableID, Name: tcx.CrateName(d), Direct: slices.Contains(direct, d)})
	}
	for _, l := range e.store.Loads() {
		dep, ok := e.dep(l.Crate)
		if !ok || dep == 0 {
			e.failf("loaded crate %s is not in the crate's dependency closure", tcx.CrateName(l.Crate))
		}
		h.Loads = append(h.Loads, LoadedDep{Dep: int(dep), Direct: l.Direct})
	}
	return h
}
