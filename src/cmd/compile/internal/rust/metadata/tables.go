package metadata

import (
	"encoding/binary"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/codec"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/session"
	"cmd/compile/internal/rust/syntax"
	"cmd/compile/internal/rust/ty"
)

// Per-definition and per-crate tables beyond the definition table. Each
// is a sparse per-definition table or a varint stream decoded when its
// (memoized) query asks.

// ---- ATTRS: sparse, attributes of every definition that has some ----

func (e *encoder) encodeAttrs() []byte {
	var s sparseWriter
	for i := range e.tcx.NumDefs(e.c) {
		attrs := e.tcx.Attrs(base.DefId{Krate: e.c, Index: base.DefIndex(i)})
		if len(attrs) == 0 {
			continue
		}
		syntax.EncodeAttrs(s.add(uint32(i)), attrs, e)
	}
	return s.bytes()
}

// Attrs returns the attributes written on def (attrs).
func (cr *Crate) Attrs(def base.DefId) []*syntax.Attribute {
	defer cr.recoverCorrupt()
	r := cr.sparseAt(secAttrs, def.Index)
	if r == nil {
		return nil
	}
	return syntax.DecodeAttrs(r, cr)
}

// ---- MACROS: {nproc, proc macro defs}, then sparse macro definitions ----

func (e *encoder) encodeMacros() []byte {
	var w codec.Writer
	procs := e.store.ProcMacros()
	w.Int(len(procs))
	var s sparseWriter
	for i := range e.tcx.NumDefs(e.c) {
		def := base.DefId{Krate: e.c, Index: base.DefIndex(i)}
		if e.tcx.DefKind(def) != base.DefMacro {
			continue
		}
		m := e.store.Macro(def)
		if m == nil {
			continue
		}
		e.writeMacro(s.add(uint32(i)), m)
	}
	for _, p := range procs {
		w.Uvarint(uint64(e.str.ref(p.Name)))
	}
	return append(binary.LittleEndian.AppendUint32(nil, uint32(w.Len())), append(w.Bytes(), s.bytes()...)...)
}

func (e *encoder) writeMacro(w *codec.Writer, m *middle.MacroDefData) {
	w.Byte(byte(m.Kind))
	e.EncodeSymbol(w, m.Name)
	e.EncodeSpan(w, m.Span)
	w.Byte(byte(m.MacroKinds))
	syntax.EncodeTokens(w, m.Body, e)
	w.Byte(byte(m.Transparency))
	w.Byte(byte(m.Edition))
	w.Bool(m.LocalInnerMacros)
	w.Bool(m.MacroExport)
	e.writeSymbols(w, m.AllowInternalUnstable)
	e.EncodeSymbol(w, m.BuiltinName)
	e.writeSymbols(w, m.HelperAttrs)
	e.EncodeSymbol(w, m.ProcMacro.Dylib)
	e.EncodeSymbol(w, m.ProcMacro.Name)
}

func (e *encoder) writeSymbols(w *codec.Writer, ss []string) {
	w.Int(len(ss))
	for _, s := range ss {
		e.EncodeSymbol(w, s)
	}
}

func (cr *Crate) readSymbols(r *codec.Reader) []string {
	n := r.Int()
	if n == 0 {
		return nil
	}
	out := make([]string, n)
	for i := range out {
		out[i] = cr.DecodeSymbol(r)
	}
	return out
}

func (cr *Crate) readMacro(r *codec.Reader) *middle.MacroDefData {
	m := &middle.MacroDefData{Kind: middle.MacroDefKind(r.Byte())}
	m.Name = cr.DecodeSymbol(r)
	m.Span = cr.readSpan(r)
	m.MacroKinds = hir.MacroKinds(r.Byte())
	m.Body = syntax.DecodeTokens(r, cr)
	m.Transparency = base.Transparency(r.Byte())
	m.Edition = base.Edition(r.Byte())
	m.LocalInnerMacros = r.Bool()
	m.MacroExport = r.Bool()
	m.AllowInternalUnstable = cr.readSymbols(r)
	m.BuiltinName = cr.DecodeSymbol(r)
	m.HelperAttrs = cr.readSymbols(r)
	m.ProcMacro.Dylib = cr.DecodeSymbol(r)
	m.ProcMacro.Name = cr.DecodeSymbol(r)
	return m
}

func (cr *Crate) macroSparse() []byte {
	b := cr.secs[secMacros]
	return b[4+le.Uint32(b):]
}

// Macro implements middle.CrateStore: the definition of macro def, nil if
// def is not a macro of the crate. Decoded once per definition.
func (cr *Crate) Macro(def base.DefId) *middle.MacroDefData {
	if def.Krate != cr.num {
		return nil
	}
	if v, ok := cr.macros.Load(def.Index); ok {
		return v.(*middle.MacroDefData)
	}
	defer cr.recoverCorrupt()
	r := sparseIn(cr.macroSparse(), def.Index)
	if r == nil {
		return nil
	}
	v, _ := cr.macros.LoadOrStore(def.Index, cr.readMacro(r))
	return v.(*middle.MacroDefData)
}

// ProcMacros implements middle.CrateStore: the macros of a proc-macro crate
// in declaration order.
func (cr *Crate) ProcMacros() []middle.MacroDefData {
	defer cr.recoverCorrupt()
	b := cr.secs[secMacros]
	r := codec.NewReader(b[4 : 4+le.Uint32(b)])
	n := r.Int()
	if n == 0 {
		return nil
	}
	names := make(map[string]int, n)
	for i := range n {
		names[cr.DecodeSymbol(r)] = i
	}
	out := make([]middle.MacroDefData, n)
	sp := cr.macroSparse()
	for _, i := range sparseDefsIn(sp) {
		m := cr.readMacro(sparseIn(sp, i))
		if k, ok := names[m.Name]; ok {
			out[k] = *m
		}
	}
	return out
}

// sparseIn is sparseAt over a sparse table embedded in a section.
func sparseIn(b []byte, def base.DefIndex) *codec.Reader {
	c := Crate{}
	c.secs[secAttrs] = b
	return c.sparseAt(secAttrs, def)
}

func sparseDefsIn(b []byte) []base.DefIndex {
	c := Crate{}
	c.secs[secAttrs] = b
	return c.sparseDefs(secAttrs)
}

// ---- EXPN: sparse expn_that_defined of definitions made by macros ----

func (e *encoder) encodeExpn() []byte {
	var s sparseWriter
	for i := range e.tcx.NumDefs(e.c) {
		x := e.store.ExpnThatDefined(base.DefId{Krate: e.c, Index: base.DefIndex(i)})
		if x != base.RootExpn {
			e.spans.Expn(s.add(uint32(i)), x)
		}
	}
	return s.bytes()
}

// ExpnThatDefined implements middle.CrateStore (expn_that_defined).
func (cr *Crate) ExpnThatDefined(def base.DefId) base.ExpnId {
	defer cr.recoverCorrupt()
	r := cr.sparseAt(secExpn, def.Index)
	if r == nil {
		return base.RootExpn
	}
	return cr.spans().Expn(r)
}

// ExpnParentModule implements middle.CrateStore: the scope module of an
// AST-pass or derive expansion, recorded in the hygiene table.
func (cr *Crate) ExpnParentModule(x base.ExpnId) (base.DefId, bool) { return base.ExpnScopeModule(x) }

// ---- ASSOCHDRS: sparse assoc_item_header of source associated items ----

func (e *encoder) encodeAssocHeaders() []byte {
	var s sparseWriter
	for i := range e.tcx.NumDefs(e.c) {
		def := base.DefId{Krate: e.c, Index: base.DefIndex(i)}
		d := e.tcx.DefData(def)
		switch d.Kind {
		case base.DefAssocFn, base.DefAssocConst, base.DefAssocTy:
		default:
			continue
		}
		if d.Path.Data.Kind == ty.DPAnonAssocTy {
			continue
		}
		h := e.tcx.AssocItemHeader(def)
		w := s.add(uint32(i))
		w.Byte(byte(h.Kind))
		e.EncodeSymbol(w, h.Name)
		w.Bool(h.HasSelf)
		w.Byte(byte(h.Defaultness))
		e.writeLocalDefs(w, h.RpitOpaques, "opaque")
		w.Bool(h.TraitItem.IsValid())
		if h.TraitItem.IsValid() {
			e.writeDefRef(w, h.TraitItem)
		}
	}
	return s.bytes()
}

// AssocItemHeader returns assoc_item_header of def.
func (cr *Crate) AssocItemHeader(def base.DefId) middle.AssocItemHeader {
	defer cr.recoverCorrupt()
	r := cr.sparseAt(secAssocHeaders, def.Index)
	if r == nil {
		base.Bugf("metadata: %v is not an associated item of crate %s", def, cr.name())
	}
	var h middle.AssocItemHeader
	h.Kind = ty.AssocKind(r.Byte())
	h.Name = cr.DecodeSymbol(r)
	h.HasSelf = r.Bool()
	h.Defaultness = hir.Defaultness(r.Byte())
	h.RpitOpaques = cr.readLocalDefs(r)
	h.TraitItem = base.NoDef
	if r.Bool() {
		h.TraitItem = cr.readDefRef(r)
	}
	return h
}

func (e *encoder) writeLocalDefs(w *codec.Writer, ds []base.DefId, what string) {
	w.Int(len(ds))
	for _, d := range ds {
		w.Uvarint(uint64(e.localIndex(d, what)))
	}
}

func (cr *Crate) readLocalDefs(r *codec.Reader) []base.DefId {
	n := r.Int()
	if n == 0 {
		return nil
	}
	out := make([]base.DefId, n)
	for i := range out {
		out[i] = cr.localDef(uint32(r.Uvarint()))
	}
	return out
}

func (e *encoder) writeDefRefs(w *codec.Writer, ds []base.DefId) {
	w.Int(len(ds))
	for _, d := range ds {
		e.writeDefRef(w, d)
	}
}

func (cr *Crate) readDefRefs(r *codec.Reader) []base.DefId {
	n := r.Int()
	if n == 0 {
		return nil
	}
	out := make([]base.DefId, n)
	for i := range out {
		out[i] = cr.readDefRef(r)
	}
	return out
}

// defKey orders DefIds of several crates independently of session
// numbering: stable crate id, then def-path hash.
func (e *encoder) defKey(d base.DefId) []byte {
	b := binary.BigEndian.AppendUint64(nil, e.tcx.Crate(d.Krate).StableID)
	return binary.BigEndian.AppendUint64(b, e.tcx.DefPathHash(d))
}

// ---- impl tables ----

func (e *encoder) writeSimplified(w *codec.Writer, s ty.SimplifiedType) {
	w.Byte(byte(s.Kind))
	w.Byte(s.Sub)
	w.Varint(int64(s.N))
	w.Bool(s.Def.IsValid())
	if s.Def.IsValid() {
		e.writeDefRef(w, s.Def)
	}
}

func (cr *Crate) readSimplified(r *codec.Reader) ty.SimplifiedType {
	s := ty.SimplifiedType{Kind: ty.SimplifiedTypeKind(r.Byte()), Sub: r.Byte(), N: int(r.Varint()), Def: base.NoDef}
	if r.Bool() {
		s.Def = cr.readDefRef(r)
	}
	return s
}

func (e *encoder) writeImplHeader(w *codec.Writer, h middle.ImplHeader) {
	w.Uvarint(uint64(e.localIndex(h.Impl, "impl")))
	w.Bool(h.Trait.IsValid())
	if h.Trait.IsValid() {
		e.writeDefRef(w, h.Trait)
	}
	w.Byte(byte(h.SelfTyKind))
	if h.SelfTyKind == middle.ImplSelfTySimplified {
		e.writeSimplified(w, h.SelfTy)
	}
}

func (cr *Crate) readImplHeader(r *codec.Reader) middle.ImplHeader {
	h := middle.ImplHeader{Impl: cr.localDef(uint32(r.Uvarint())), Trait: base.NoDef}
	if r.Bool() {
		h.Trait = cr.readDefRef(r)
	}
	h.SelfTyKind = middle.ImplSelfTyKind(r.Byte())
	if h.SelfTyKind == middle.ImplSelfTySimplified {
		h.SelfTy = cr.readSimplified(r)
	}
	return h
}

func (e *encoder) encodeImplHeaders() []byte {
	var w codec.Writer
	hs := e.tcx.ImplHeaders(e.c)
	w.Int(len(hs))
	for _, h := range hs {
		e.writeImplHeader(&w, h)
	}
	return w.Bytes()
}

// ImplHeaders returns impl_headers of the crate.
func (cr *Crate) ImplHeaders() []middle.ImplHeader {
	defer cr.recoverCorrupt()
	r := codec.NewReader(cr.secs[secImplHeaders])
	n := r.Int()
	if n == 0 {
		return nil
	}
	out := make([]middle.ImplHeader, n)
	for i := range out {
		out[i] = cr.readImplHeader(r)
	}
	return out
}

func (e *encoder) encodeTraitImplsByTrait() []byte {
	var w codec.Writer
	m := e.tcx.TraitImplsByTraitInCrate(e.c)
	w.Int(len(m))
	for _, tr := range sortedKeys(m, e.defKey) {
		e.writeDefRef(&w, tr)
		e.writeLocalDefs(&w, m[tr], "impl")
	}
	return w.Bytes()
}

// TraitImplsByTrait returns trait_impls_by_trait_in_crate of the crate.
func (cr *Crate) TraitImplsByTrait() map[base.DefId][]base.DefId {
	defer cr.recoverCorrupt()
	r := codec.NewReader(cr.secs[secTraitImplsByTrait])
	n := r.Int()
	out := make(map[base.DefId][]base.DefId, n)
	for range n {
		tr := cr.readDefRef(r)
		out[tr] = cr.readLocalDefs(r)
	}
	return out
}

func (e *encoder) encodeCrateTraitImpls() []byte {
	var w codec.Writer
	m := e.tcx.CrateTraitImpls(e.c)
	w.Int(len(m))
	for _, tr := range sortedKeys(m, e.defKey) {
		e.writeDefRef(&w, tr)
		w.Int(len(m[tr]))
		for _, h := range m[tr] {
			e.writeImplHeader(&w, h)
		}
	}
	return w.Bytes()
}

// CrateTraitImpls returns crate_trait_impls of the crate.
func (cr *Crate) CrateTraitImpls() map[base.DefId][]middle.ImplHeader {
	defer cr.recoverCorrupt()
	r := codec.NewReader(cr.secs[secCrateTraitImpls])
	n := r.Int()
	out := make(map[base.DefId][]middle.ImplHeader, n)
	for range n {
		tr := cr.readDefRef(r)
		hs := make([]middle.ImplHeader, r.Int())
		for i := range hs {
			hs[i] = cr.readImplHeader(r)
		}
		out[tr] = hs
	}
	return out
}

func (e *encoder) encodeInherentImpls() []byte {
	var w codec.Writer
	w.Bool(e.tcx.CrateMayHaveIncoherentImpls(e.c))
	ii := e.tcx.CrateInherentImpls(e.c)
	w.Int(len(ii.InherentImpls))
	for _, d := range sortedKeys(ii.InherentImpls, e.defKey) {
		e.writeDefRef(&w, d)
		e.writeLocalDefs(&w, ii.InherentImpls[d], "impl")
	}
	w.Int(len(ii.IncoherentImpls))
	simpKey := func(s ty.SimplifiedType) []byte {
		b := []byte{byte(s.Kind), s.Sub}
		b = binary.BigEndian.AppendUint64(b, uint64(s.N))
		if s.Def.IsValid() {
			b = append(b, e.defKey(s.Def)...)
		}
		return b
	}
	for _, s := range sortedKeys(ii.IncoherentImpls, simpKey) {
		e.writeSimplified(&w, s)
		e.writeLocalDefs(&w, ii.IncoherentImpls[s], "impl")
	}
	return w.Bytes()
}

// MayHaveIncoherentImpls returns crate_may_have_incoherent_impls.
func (cr *Crate) MayHaveIncoherentImpls() bool {
	b := cr.secs[secInherentImpls]
	return len(b) > 0 && b[0] != 0
}

// InherentImpls returns crate_inherent_impls of the crate.
func (cr *Crate) InherentImpls() *middle.CrateInherentImpls {
	defer cr.recoverCorrupt()
	r := codec.NewReader(cr.secs[secInherentImpls])
	r.Bool()
	n := r.Int()
	out := &middle.CrateInherentImpls{InherentImpls: make(map[base.DefId][]base.DefId, n)}
	for range n {
		d := cr.readDefRef(r)
		out.InherentImpls[d] = cr.readLocalDefs(r)
	}
	n = r.Int()
	out.IncoherentImpls = make(map[ty.SimplifiedType][]base.DefId, n)
	for range n {
		s := cr.readSimplified(r)
		out.IncoherentImpls[s] = cr.readLocalDefs(r)
	}
	return out
}

// ---- codegen roots, native libs, codegen-attribute items, #[link] blocks ----

func (e *encoder) encodeRoots() []byte {
	var w codec.Writer
	rs := e.tcx.CrateCodegenRoots(e.c)
	w.Int(len(rs))
	for _, r := range rs {
		w.Uvarint(uint64(e.localIndex(r.Def, "codegen root")))
		w.Bool(r.Generic)
		w.Byte(byte(r.Linkage))
		e.EncodeSymbol(&w, r.Symbol)
		w.Byte(byte(r.Role))
	}
	return w.Bytes()
}

// CodegenRoots returns crate_codegen_roots of the crate.
func (cr *Crate) CodegenRoots() []middle.RootItem {
	defer cr.recoverCorrupt()
	r := codec.NewReader(cr.secs[secRoots])
	n := r.Int()
	if n == 0 {
		return nil
	}
	out := make([]middle.RootItem, n)
	for i := range out {
		out[i] = middle.RootItem{Def: cr.localDef(uint32(r.Uvarint())), Generic: r.Bool(), Linkage: middle.Linkage(r.Byte()),
			Symbol: cr.DecodeSymbol(r), Role: middle.RootRole(r.Byte())}
	}
	return out
}

func (e *encoder) encodeNativeLibs() []byte {
	var w codec.Writer
	ls := e.tcx.CrateNativeLibs(e.c)
	w.Int(len(ls))
	for _, l := range ls {
		writeNativeLib(&w, l)
	}
	return w.Bytes()
}

func writeNativeLib(w *codec.Writer, l session.NativeLib) {
	w.String(l.Kind)
	w.String(l.Name)
	w.Bool(l.Verbatim)
	w.Bool(l.WholeArchive)
	w.Bool(l.NoBundle)
	w.Bool(l.NoAsNeeded)
	w.String(l.Path)
}

func readNativeLib(r *codec.Reader) session.NativeLib {
	return session.NativeLib{Kind: r.String(), Name: r.String(), Verbatim: r.Bool(), WholeArchive: r.Bool(),
		NoBundle: r.Bool(), NoAsNeeded: r.Bool(), Path: r.String()}
}

// NativeLibs returns crate_native_libs of the crate.
func (cr *Crate) NativeLibs() []session.NativeLib {
	defer cr.recoverCorrupt()
	r := codec.NewReader(cr.secs[secNativeLibs])
	n := r.Int()
	if n == 0 {
		return nil
	}
	out := make([]session.NativeLib, n)
	for i := range out {
		out[i] = readNativeLib(r)
	}
	return out
}

func (e *encoder) encodeCodegenAttrItems() []byte {
	var w codec.Writer
	e.writeLocalDefs(&w, e.tcx.CrateCodegenAttrItems(e.c), "codegen attribute item")
	return w.Bytes()
}

// CodegenAttrItems returns crate_codegen_attr_items of the crate.
func (cr *Crate) CodegenAttrItems() []base.DefId {
	defer cr.recoverCorrupt()
	return cr.readLocalDefs(codec.NewReader(cr.secs[secCodegenAttrItems]))
}

func (e *encoder) encodeLinkForeignMods() []byte {
	var w codec.Writer
	ms := e.tcx.CrateLinkForeignMods(e.c)
	w.Int(len(ms))
	for _, m := range ms {
		w.Uvarint(uint64(e.localIndex(m.Def, "extern block")))
		w.Bool(m.RustAbi)
	}
	return w.Bytes()
}

// LinkForeignMods returns crate_link_foreign_mods of the crate.
func (cr *Crate) LinkForeignMods() []middle.LinkForeignMod {
	defer cr.recoverCorrupt()
	r := codec.NewReader(cr.secs[secLinkForeignMods])
	n := r.Int()
	if n == 0 {
		return nil
	}
	out := make([]middle.LinkForeignMod, n)
	for i := range out {
		out[i] = middle.LinkForeignMod{Def: cr.localDef(uint32(r.Uvarint())), RustAbi: r.Bool()}
	}
	return out
}
