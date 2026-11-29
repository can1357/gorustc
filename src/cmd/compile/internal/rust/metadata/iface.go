package metadata

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/codec"
	"cmd/compile/internal/rust/syntax"
)

// ifaceHooks encode tokens and attributes for the interface hash: no
// spans, strings as text.
type ifaceHooks struct{}

func (ifaceHooks) EncodeSpan(*codec.Writer, base.Span)    {}
func (ifaceHooks) EncodeSymbol(w *codec.Writer, s string) { w.String(s) }

// interfaceBytes is the non-HIR input of the interface hash: everything
// downstream analysis can observe about the crate, free of positions and
// of encoder-assigned offsets (definitions are named by def-path hash).
func (e *encoder) interfaceBytes(secs *[maxSections][]byte, modLike []base.DefIndex) []byte {
	tcx, c := e.tcx, e.c
	var w codec.Writer
	key := func(d base.DefId) { w.Raw(e.defKey(d)) }
	n := tcx.NumDefs(c)
	for i := range n {
		def := base.DefId{Krate: c, Index: base.DefIndex(i)}
		rec := secs[secDefs][i*defRecSize:]
		key(def)
		w.Byte(rec[defOffKind])
		w.U16(le.Uint16(rec[defOffFlags:]))
		if vis := tcx.Visibility(def); !vis.Public {
			key(vis.Module)
		}
		if attrs := tcx.Attrs(def); len(attrs) > 0 {
			syntax.EncodeAttrs(&w, attrs, ifaceHooks{})
		}
		if tcx.DefKind(def) == base.DefMacro {
			if m := e.store.Macro(def); m != nil {
				w.Byte(byte(m.Kind))
				w.String(m.Name)
				syntax.EncodeTokens(&w, m.Body, ifaceHooks{})
				w.Byte(byte(m.Transparency))
				w.Bool(m.LocalInnerMacros)
				w.Bool(m.MacroExport)
				w.String(m.BuiltinName)
				for _, s := range m.HelperAttrs {
					w.String(s)
				}
			}
		}
	}
	for _, m := range modLike {
		mod := base.DefId{Krate: c, Index: m}
		children := e.store.ModuleChildren(mod)
		key(mod)
		w.Int(len(children))
		for _, ch := range children {
			w.String(ch.Ident.Name)
			w.Byte(byte(ch.Res.Kind))
			w.Byte(byte(ch.Res.Def.Tag))
			w.Byte(byte(ch.Res.Prim))
			if ch.Res.DefId.IsValid() {
				key(ch.Res.DefId)
			}
			w.Bool(ch.Vis.Public)
			if !ch.Vis.Public {
				key(ch.Vis.Module)
			}
			for _, r := range ch.Reexport {
				key(r)
			}
		}
	}
	for _, it := range tcx.CrateLangItemDefs(c) {
		w.String(it.Name)
		key(it.Def)
	}
	for _, it := range tcx.CrateDiagnosticItemDefs(c) {
		w.String(it.Name)
		key(it.Def)
	}
	for _, f := range tcx.CrateFeatures(c).Names() {
		w.String(f)
	}
	for _, h := range tcx.ImplHeaders(c) {
		key(h.Impl)
		if h.Trait.IsValid() {
			key(h.Trait)
		}
		w.Byte(byte(h.SelfTyKind))
		w.Byte(byte(h.SelfTy.Kind))
		w.Byte(h.SelfTy.Sub)
		w.Varint(int64(h.SelfTy.N))
		if h.SelfTy.Def.IsValid() {
			key(h.SelfTy.Def)
		}
	}
	for _, r := range tcx.CrateCodegenRoots(c) {
		key(r.Def)
		w.Bool(r.Generic)
		w.Byte(byte(r.Linkage))
		w.String(r.Symbol)
		w.Byte(byte(r.Role))
	}
	return w.Bytes()
}
