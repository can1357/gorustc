package metadata

import (
	"slices"
	"sync"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/codec"
	"cmd/compile/internal/rust/middle"
)

// SectionID identifies an opaque section: a section whose bytes another
// package produces at encode time and decodes itself at load time (the
// owners of the data encode, decode and provide it). Ids are stable parts
// of the format.
type SectionID uint32

const (
	// SectionSigs holds the item signature tables (collect).
	SectionSigs SectionID = SectionID(firstOpaque) + iota
	// SectionMIR holds the polymorphic MIR of sysroot bodies (mir).
	SectionMIR
)

// EncodeHooks are the crate encoder's context codecs: definitions as
// DefRefs through the dependency table, strings through STR, spans through
// the span and hygiene tables. A section that writes these through the
// hooks decodes them with the [*Crate]'s DecodeDefId, DecodeSymbol and
// DecodeSpan.
type EncodeHooks interface {
	EncodeDefId(w *codec.Writer, d base.DefId)
	EncodeSymbol(w *codec.Writer, s string)
	EncodeSpan(w *codec.Writer, sp base.Span)
}

type opaqueSection struct {
	id       SectionID
	name     string
	produce  func(tcx *middle.Ctxt, c base.CrateNum, h EncodeHooks) ([]byte, error)
	register func(tcx *middle.Ctxt)
}

var opaque struct {
	mu   sync.Mutex
	secs []opaqueSection // sorted by id
}

// RegisterSection registers opaque section id under name, during package
// initialization. [Encode] calls produce after its own tables, in id
// order, while the span and hygiene tables are still open; a nil result
// omits the section. [Register] calls register (if non-nil) after the
// metadata providers, so that the section's owner can chain its extern
// providers. A section missing at load time reads as empty.
func RegisterSection(id SectionID, name string, produce func(tcx *middle.Ctxt, c base.CrateNum, h EncodeHooks) ([]byte, error),
	register func(tcx *middle.Ctxt)) {
	if id < SectionID(firstOpaque) || id >= SectionID(maxSections) {
		base.Bugf("metadata: opaque section id %d out of range", id)
	}
	opaque.mu.Lock()
	defer opaque.mu.Unlock()
	for _, s := range opaque.secs {
		if s.id == id {
			base.Bugf("metadata: opaque section %d registered twice (%s, %s)", id, s.name, name)
		}
	}
	opaque.secs = append(opaque.secs, opaqueSection{id, name, produce, register})
	slices.SortFunc(opaque.secs, func(a, b opaqueSection) int { return int(a.id) - int(b.id) })
}

func opaqueSections() []opaqueSection {
	opaque.mu.Lock()
	defer opaque.mu.Unlock()
	return slices.Clone(opaque.secs)
}

func opaqueName(id SectionID) string {
	for _, s := range opaqueSections() {
		if s.id == id {
			return s.name
		}
	}
	return ""
}

// encodeOpaque runs the registered producers.
func (e *encoder) encodeOpaque(secs *[maxSections][]byte) {
	for _, s := range opaqueSections() {
		b, err := s.produce(e.tcx, e.c, e)
		if err != nil {
			e.failf("section %s: %v", s.name, err)
		}
		secs[s.id] = b
	}
}

// Section returns opaque section id of the crate as a view of the mapped
// bytes (empty if the file has none).
func (cr *Crate) Section(id SectionID) []byte {
	if id < SectionID(firstOpaque) || id >= SectionID(maxSections) {
		return nil
	}
	return cr.secs[id]
}

// CrateOf returns the metadata of crate c in the compilation of tcx, or
// nil if c is not loaded from metadata.
func CrateOf(tcx *middle.Ctxt, c base.CrateNum) *Crate {
	cr, _ := tcx.CrateStore(c).(*Crate)
	return cr
}
