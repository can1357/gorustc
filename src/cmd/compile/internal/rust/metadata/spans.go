package metadata

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/codec"
	"cmd/compile/internal/rust/middle"
)

// stableHashEnv supplies the encoder's stable expansion hashes with
// def-path hashes. Spans are not anchored to owners yet: positions are
// hashed absolutely until the OWNERS table records owner bases.
type stableHashEnv struct{ tcx *middle.Ctxt }

func (h stableHashEnv) DefPathHash(d base.DefId) uint64 { return h.tcx.DefPathHash(d) }

func (stableHashEnv) SpanAnchor(base.Pos) (uint64, base.Pos, bool) { return 0, 0, false }

func putSpanRecord(b []byte, r base.SpanRecord) {
	le.PutUint32(b, r.File)
	le.PutUint32(b[4:], r.Lo)
	le.PutUint32(b[8:], r.Hi)
	le.PutUint32(b[12:], r.Ctxt)
}

func getSpanRecord(b []byte) base.SpanRecord {
	return base.SpanRecord{File: le.Uint32(b), Lo: le.Uint32(b[4:]), Hi: le.Uint32(b[8:]), Ctxt: le.Uint32(b[12:])}
}

// spans returns the crate's span decoder, created on first use.
func (cr *Crate) spans() *base.SpanDecoder {
	cr.spansOnce.Do(func() {
		cr.spanDec = base.NewSpanDecoder(cr.num, cr.sess.Sources, cr.secs[secHygiene], cr.secs[secSources],
			cr.readDefRef, cr.depSpans)
	})
	return cr.spanDec
}

// depSpans returns the span decoder of dependency number k.
func (cr *Crate) depSpans(k uint32) *base.SpanDecoder {
	dep := cr.depCrate(uint64(k))
	up, ok := cr.tcx.CrateStore(dep).(*Crate)
	if !ok {
		base.Bugf("metadata: crate %s refers to spans of crate %s, which is not loaded from metadata", cr.name(), cr.sess.Graph.Crates[dep].Name)
	}
	return up.spans()
}

// readSpan decodes a span written by the encoder's span encoder.
func (cr *Crate) readSpan(r *codec.Reader) base.Span { return cr.spans().Span(r) }
