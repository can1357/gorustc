package metadata

import (
	"encoding/binary"
	"fmt"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
)

// LANG and DIAG: n × {name StrRef u32, def DefIndex u32} in the order the
// crate_lang_item_defs / crate_diagnostic_item_defs queries return them.

const namedRecSize = 8

func (e *encoder) encodeNamed(items []middle.NamedDef, what string) []byte {
	out := make([]byte, 0, len(items)*namedRecSize)
	for _, it := range items {
		out = binary.LittleEndian.AppendUint32(out, e.str.ref(it.Name))
		out = binary.LittleEndian.AppendUint32(out, e.localIndex(it.Def, what))
	}
	return out
}

func (cr *Crate) named(sec sectionID) []middle.NamedDef {
	b := cr.secs[sec]
	n := len(b) / namedRecSize
	if n == 0 {
		return nil
	}
	out := make([]middle.NamedDef, n)
	for i := range out {
		rec := b[i*namedRecSize:]
		name, ok := strAt(cr.secs[secStr], binary.LittleEndian.Uint32(rec))
		if !ok {
			cr.corrupt("bad name in %v", sec)
		}
		out[i] = middle.NamedDef{Name: name, Def: cr.localDef(binary.LittleEndian.Uint32(rec[4:]))}
	}
	return out
}

// LangItems returns the crate's lang item candidates (crate_lang_item_defs).
func (cr *Crate) LangItems() []middle.NamedDef { return cr.named(secLang) }

// DiagnosticItems returns the crate's diagnostic items
// (crate_diagnostic_item_defs).
func (cr *Crate) DiagnosticItems() []middle.NamedDef { return cr.named(secDiag) }

func (cr *Crate) verifyNamed(sec sectionID) error {
	b := cr.secs[sec]
	if len(b)%namedRecSize != 0 {
		return fmt.Errorf("%v size %d", sec, len(b))
	}
	for i := 0; i < len(b); i += namedRecSize {
		if _, ok := strAt(cr.secs[secStr], binary.LittleEndian.Uint32(b[i:])); !ok {
			return fmt.Errorf("%v: bad name", sec)
		}
		if binary.LittleEndian.Uint32(b[i+4:]) >= uint32(cr.NumDefs()) {
			return fmt.Errorf("%v: bad definition", sec)
		}
	}
	return nil
}

// localDef converts a DefIndex of this crate read from a table, checking
// its range.
func (cr *Crate) localDef(i uint32) base.DefId {
	if i >= uint32(cr.NumDefs()) {
		cr.corrupt("definition index %d out of range", i)
	}
	return base.DefId{Krate: cr.num, Index: base.DefIndex(i)}
}
