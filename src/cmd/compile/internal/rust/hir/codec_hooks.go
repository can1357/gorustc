package hir

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/codec"
	"cmd/compile/internal/rust/syntax"
)

// RawCodecHooks are identity hooks for [EncodeOwner]/[DecodeOwner]:
// spans as global positions and contexts, strings inline, DefIds as
// (crate number, index). They are only meaningful within one process
// (tests, in-memory roundtrips).
type RawCodecHooks struct {
	syntax.RawSpanHooks
}

// EncodeDefId writes the crate number and index.
func (RawCodecHooks) EncodeDefId(w *codec.Writer, d base.DefId) {
	w.Uvarint(uint64(d.Krate))
	w.Uvarint(uint64(d.Index))
}

// DecodeDefId reads what EncodeDefId wrote.
func (RawCodecHooks) DecodeDefId(r *codec.Reader) base.DefId {
	k := base.CrateNum(r.Uvarint())
	return base.DefId{Krate: k, Index: base.DefIndex(r.Uvarint())}
}

// StableHashHooks write the edit-stable forms of HIR leaves that the
// owner content hash ([HashOwner]) is computed from:
//
//   - a span in the file of the owner is its offset from Base.Lo and its
//     length, so inserting text above the owner or editing another owner
//     leaves the hash unchanged; a span in another file is that file's
//     name, the file-relative offset and the length; a span ending in
//     another file than it starts in has length 0;
//   - a non-root syntax context is CtxtHash (base's stable context hash,
//     independent of context numbering);
//   - a DefId is its def-path hash;
//   - strings are their text.
//
// The owner's absolute position is not part of the hash; consumers whose
// output embeds positions must key on Base separately.
type StableHashHooks struct {
	Sources *base.SourceMap
	// Base is the owner's span (typically [OwnerSpan] of the owner node).
	Base        base.Span
	DefPathHash func(base.DefId) uint64
	CtxtHash    func(base.SyntaxCtxt) [16]byte

	baseFile *base.SourceFile
	resolved bool
}

// EncodeSpan writes the edit-stable form of sp.
func (h *StableHashHooks) EncodeSpan(w *codec.Writer, sp base.Span) {
	if !h.resolved {
		h.baseFile = h.Sources.File(h.Base.Lo)
		h.resolved = true
	}
	f := h.Sources.File(sp.Lo)
	if f != nil && (sp.Hi < sp.Lo || sp.Hi > f.End()) {
		// A span whose end lies in another file is hashed as the partial
		// span at its start (as base's span codec stores it, and rustc
		// does): the distance between files depends on load order.
		sp.Hi = sp.Lo
	}
	switch {
	case sp.IsDummy():
		w.Byte(0)
	case f != nil && f == h.baseFile:
		w.Byte(1)
		w.Varint(int64(sp.Lo) - int64(h.Base.Lo))
		w.Varint(int64(sp.Hi) - int64(sp.Lo))
	case f != nil:
		w.Byte(2)
		w.String(f.Name)
		w.Uvarint(uint64(sp.Lo - f.Start))
		w.Varint(int64(sp.Hi) - int64(sp.Lo))
	default:
		base.Bugf("StableHashHooks: span %v is in no source file", sp)
	}
	if sp.Ctxt == base.RootCtxt {
		w.Byte(0)
		return
	}
	w.Byte(1)
	c := h.CtxtHash(sp.Ctxt)
	w.Raw(c[:])
}

// EncodeSymbol writes s.
func (h *StableHashHooks) EncodeSymbol(w *codec.Writer, s string) { w.String(s) }

// EncodeDefId writes the def-path hash of d.
func (h *StableHashHooks) EncodeDefId(w *codec.Writer, d base.DefId) { w.U64(h.DefPathHash(d)) }
