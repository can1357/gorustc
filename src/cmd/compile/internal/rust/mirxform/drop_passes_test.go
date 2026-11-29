package mirxform

import (
	"testing"

	"cmd/compile/internal/rust/session"
)

// packedStruct declares `#[repr(packed(pack))] struct name { fields }`.
func (w *world) packedStruct(name string, pack uint64, fields ...field) {
	w.structDef(name, nil, fields...).Repr.Pack = pack
}

// declDropPassCases declares the items of testdata/{packed,box_derefs,derefer}/cases.rs.
func declDropPassCases(w *world) {
	w.tupleStruct("S", nil, "i32")
	w.dropImpl("S")
	w.packedStruct("Pk", 1, field{"a", "u8"}, field{"s", "S"})
	w.structDef("W", nil, field{"b", "Box<(i32, S)>"})
	w.fn("packed", nil, "()", "Pk")
	w.fn("packed_field", nil, "()", "Pk")
	w.fn("box_deref", nil, "i32", "Box<i32>")
	w.fn("box_field", nil, "i32", "&mut W")
	w.fn("deref_chain", nil, "i32", "&&mut (i32, i32)")
	w.fn("deref_box_ref", nil, "i32", "&Box<S>")
}

func TestAddMovesForPackedDrops(t *testing.T) {
	runElabCases(t, "packed", []elabCase{
		{"packed", session.PanicUnwind, declDropPassCases},
		{"packed_field", session.PanicUnwind, declDropPassCases},
	}, passAddMovesForPackedDrops)
}

func TestElaborateBoxDerefs(t *testing.T) {
	runElabCases(t, "box_derefs", []elabCase{
		{"box_deref", session.PanicUnwind, declDropPassCases},
		{"box_field", session.PanicUnwind, declDropPassCases},
		{"deref_box_ref", session.PanicUnwind, declDropPassCases},
	}, passElaborateBoxDerefs)
}

func TestDerefer(t *testing.T) {
	runElabCases(t, "derefer", []elabCase{
		{"box_field", session.PanicUnwind, declDropPassCases},
		{"deref_box_ref", session.PanicUnwind, declDropPassCases},
		{"deref_chain", session.PanicUnwind, declDropPassCases},
	}, passDerefer)
}

func TestEraseDerefTemps(t *testing.T) {
	runElabCases(t, "derefer", []elabCase{
		{"box_field_erase", session.PanicUnwind, declDropPassCases},
		{"deref_box_ref_erase", session.PanicUnwind, declDropPassCases},
		{"deref_chain_erase", session.PanicUnwind, declDropPassCases},
	}, passEraseDerefTemps)
}

func TestRemoveUninitDrops(t *testing.T) {
	decl := func(w *world) {
		w.tupleStruct("S", nil, "i32")
		w.dropImpl("S")
		w.fn("forget", []string{"T"}, "()", "T")
		w.fn("unwrap_or_zero", nil, "i32", "Option<S>")
		w.fn("moved", nil, "S", "(S, i32)")
	}
	runElabCases(t, "remove_uninit_drops", []elabCase{
		{"moved", session.PanicUnwind, decl},
		{"unwrap_or_zero", session.PanicUnwind, decl},
	}, passRemoveUninitDrops)
}
