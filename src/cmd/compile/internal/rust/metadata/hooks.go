package metadata

import (
	"encoding/binary"
	"fmt"
	"slices"
	"sort"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/codec"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/syntax"
)

// The encoder and the crate are the context hooks of the token, attribute
// and HIR codecs: spans through the span codec, strings through STR,
// DefIds as DefRefs.

var (
	_ hir.CodecHooks  = (*encoder)(nil)
	_ hir.DecodeHooks = (*Crate)(nil)
)

// EncodeSpan implements syntax.SpanEncoder.
func (e *encoder) EncodeSpan(w *codec.Writer, sp base.Span) { e.spans.Span(w, sp) }

// EncodeSymbol implements syntax.SpanEncoder.
func (e *encoder) EncodeSymbol(w *codec.Writer, s string) { w.Uvarint(uint64(e.str.ref(s))) }

// EncodeDefId implements hir.CodecHooks.
func (e *encoder) EncodeDefId(w *codec.Writer, d base.DefId) { e.writeDefRef(w, d) }

// DecodeSpan implements syntax.SpanDecoder.
func (cr *Crate) DecodeSpan(r *codec.Reader) base.Span { return cr.readSpan(r) }

// DecodeSymbol implements syntax.SpanDecoder: a view of the STR section.
func (cr *Crate) DecodeSymbol(r *codec.Reader) string { return cr.str(r.Uvarint()) }

// AttrIds implements syntax.SpanDecoder: decoded attributes get ids from
// the crate's own generator (attribute ids only distinguish attributes of
// one crate's expansion).
func (cr *Crate) AttrIds() *syntax.AttrIdGenerator { return &cr.attrIds }

// DecodeDefId implements hir.DecodeHooks.
func (cr *Crate) DecodeDefId(r *codec.Reader) base.DefId { return cr.readDefRef(r) }

// A sparse per-definition table: {n u32}, n × {def u32, off u32} sorted by
// def, then a stream; off is relative to the stream.

const sparseRec = 8

type sparseWriter struct {
	dir  []byte
	body codec.Writer
}

// add starts the record of def; defs must be added in increasing order.
func (s *sparseWriter) add(def uint32) *codec.Writer {
	s.dir = binary.LittleEndian.AppendUint32(s.dir, def)
	s.dir = binary.LittleEndian.AppendUint32(s.dir, uint32(s.body.Len()))
	return &s.body
}

func (s *sparseWriter) bytes() []byte {
	out := binary.LittleEndian.AppendUint32(make([]byte, 0, 4+len(s.dir)+s.body.Len()), uint32(len(s.dir)/sparseRec))
	out = append(out, s.dir...)
	return append(out, s.body.Bytes()...)
}

// sparseAt returns a reader at the record of def in sparse section sec,
// or nil if def has none.
func (cr *Crate) sparseAt(sec sectionID, def base.DefIndex) *codec.Reader {
	b := cr.secs[sec]
	n := int(le.Uint32(b))
	dir := b[4 : 4+n*sparseRec]
	i := sort.Search(n, func(i int) bool { return le.Uint32(dir[i*sparseRec:]) >= uint32(def) })
	if i == n || le.Uint32(dir[i*sparseRec:]) != uint32(def) {
		return nil
	}
	r := codec.NewReader(b[4+n*sparseRec:])
	r.Seek(int(le.Uint32(dir[i*sparseRec+4:])))
	return r
}

// sparseDefs returns the definitions with a record in sparse section sec.
func (cr *Crate) sparseDefs(sec sectionID) []base.DefIndex {
	b := cr.secs[sec]
	n := int(le.Uint32(b))
	out := make([]base.DefIndex, n)
	for i := range out {
		out[i] = base.DefIndex(le.Uint32(b[4+i*sparseRec:]))
	}
	return out
}

func checkSparse(b []byte) error {
	if len(b) < 4 || 4+uint64(le.Uint32(b))*sparseRec > uint64(len(b)) {
		return fmt.Errorf("directory out of bounds")
	}
	return nil
}

// sortedKeys returns the keys of m ordered by key, which must be distinct.
func sortedKeys[K comparable, V any](m map[K]V, key func(K) []byte) []K {
	ks := make([]K, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	slices.SortFunc(ks, func(a, b K) int { return compareBytes(key(a), key(b)) })
	return ks
}

func compareBytes(a, b []byte) int {
	for i := range min(len(a), len(b)) {
		if a[i] != b[i] {
			return int(a[i]) - int(b[i])
		}
	}
	return len(a) - len(b)
}
