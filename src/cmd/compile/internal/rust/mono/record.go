package mono

import (
	"crypto/sha256"
	"encoding/binary"

	"cmd/compile/internal/rust/codec"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/ty"
)

// ItemRecord is what the collector learned about one mono item, in a form
// independent of the session (no DefIds, instance pointers or allocation
// ids): items are named by their linker symbols, which v0 mangling makes
// unique per instance (shims included) and stable across sessions of the
// same crate graph. It is the unit a persistent mono graph or a machine
// code cache hit stores in place of re-collecting the item.
type ItemRecord struct {
	Kind mir.MonoItemKind
	// Symbol is the item's own linker symbol; "" for global_asm items,
	// which are identified by DefPathHash alone.
	Symbol string
	// DefPathHash is the def-path hash of the item's def (the instance's
	// def for functions and shims, the static, the global_asm item).
	DefPathHash uint64
	// Hash is the item's session-independent identity (ItemIdentity).
	Hash [16]byte
	// Size is rustc's size estimate (statements plus terminators).
	Size int
	// Used are the symbols of the mono items the item's code needs, in
	// discovery order, without duplicates: called/reified instances,
	// closures and their shims, drop glue, vtable methods of unsizing
	// casts, intrinsic fallbacks, panic lang items, statics, and every
	// function/static reachable through its evaluated constants. Edge
	// targets are never global_asm items.
	Used []string
	// Foreign are the symbols defined outside the program (extern-block
	// items) the item references.
	Foreign []ForeignRef
}

// ForeignRef is a reference to a foreign function or static by link name.
type ForeignRef struct {
	Symbol   string
	IsStatic bool
	// Weak marks `#[linkage = "extern_weak"]` imports.
	Weak bool
}

// Records returns the session-independent records of the collected items,
// parallel to c.Items.
func (c *Collection) Records(tcx *middle.Ctxt) []ItemRecord {
	out := make([]ItemRecord, len(c.Items))
	for i, it := range c.Items {
		r := ItemRecord{Kind: it.Kind, Symbol: c.Symbols[i], DefPathHash: tcx.DefPathHash(it.DefId()), Hash: ItemIdentity(tcx, it), Size: c.Sizes[i]}
		used := c.Usage.UsedItems(it)
		r.Used = make([]string, len(used))
		for j, u := range used {
			r.Used[j] = tcx.MonoItemSymbolName(u)
		}
		for _, d := range c.foreignOf[it] {
			a := tcx.CodegenFnAttrs(d)
			r.Foreign = append(r.Foreign, ForeignRef{
				Symbol:   tcx.MonoItemSymbolName(mir.MonoStaticItem(d)),
				IsStatic: tcx.IsStatic(d),
				Weak:     a.ImportLinkage == middle.LinkageExternalWeak,
			})
		}
		out[i] = r
	}
	return out
}

// Encode appends r to w.
func (r *ItemRecord) Encode(w *codec.Writer) {
	w.Byte(byte(r.Kind))
	w.String(r.Symbol)
	w.U64(r.DefPathHash)
	w.Raw(r.Hash[:])
	w.Int(r.Size)
	w.Int(len(r.Used))
	for _, u := range r.Used {
		w.String(u)
	}
	w.Int(len(r.Foreign))
	for _, f := range r.Foreign {
		w.String(f.Symbol)
		w.Byte(boolBits(f.IsStatic, f.Weak))
	}
}

// DecodeItemRecord reads a record written by Encode; a truncated input
// panics with *codec.Error.
func DecodeItemRecord(rd *codec.Reader) ItemRecord {
	var r ItemRecord
	r.Kind = mir.MonoItemKind(rd.Byte())
	r.Symbol = rd.String()
	r.DefPathHash = rd.U64()
	copy(r.Hash[:], rd.Raw(16))
	r.Size = rd.Int()
	if n := rd.Int(); n > 0 {
		r.Used = make([]string, n)
		for i := range r.Used {
			r.Used[i] = rd.String()
		}
	}
	if n := rd.Int(); n > 0 {
		r.Foreign = make([]ForeignRef, n)
		for i := range r.Foreign {
			r.Foreign[i].Symbol = rd.String()
			b := rd.Byte()
			r.Foreign[i].IsStatic, r.Foreign[i].Weak = b&1 != 0, b&2 != 0
		}
	}
	return r
}

// ItemIdentity returns the session-independent identity of item: the
// stable hash of the instance for functions and shims (ty's
// StableHashInstance, over def-path hashes), and a hash of a class byte
// and the def-path hash for statics ('S') and global_asm items ('A'), so
// that the three kinds cannot collide.
func ItemIdentity(tcx *middle.Ctxt, item mir.MonoItem) [16]byte {
	switch item.Kind {
	case mir.MonoFn:
		return ty.StableHashInstance(tcx, item.Instance)
	case mir.MonoStatic:
		return defIdentity('S', tcx.DefPathHash(item.Def))
	default:
		return defIdentity('A', tcx.DefPathHash(item.Def))
	}
}

func defIdentity(class byte, dph uint64) [16]byte {
	var b [9]byte
	b[0] = class
	binary.LittleEndian.PutUint64(b[1:], dph)
	sum := sha256.Sum256(b[:])
	return [16]byte(sum[:16])
}

func boolBits(a, b bool) byte {
	var x byte
	if a {
		x |= 1
	}
	if b {
		x |= 2
	}
	return x
}
