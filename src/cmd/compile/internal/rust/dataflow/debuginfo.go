package dataflow

import "cmd/compile/internal/rust/mir"

// DebuginfoLocals returns the set of locals that appear in the var debug
// info of body (rustc debuginfo::debuginfo_locals): the local of every
// place-valued entry and the index locals of its projection.
func DebuginfoLocals(body *mir.Body) *DenseBitSet[mir.Local] {
	set := NewDenseBitSet[mir.Local](len(body.LocalDecls))
	for i := range body.VarDebugInfo {
		d := &body.VarDebugInfo[i]
		if d.Const != nil {
			continue
		}
		set.Insert(d.Place.Local)
		for _, e := range d.Place.Projection.Slice() {
			if e.Kind == mir.ProjIndex {
				set.Insert(e.Local)
			}
		}
	}
	return set
}
