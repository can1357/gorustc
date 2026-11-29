package mirxform

import (
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
)

// passEraseDerefTemps turns deref temporaries into normal temporaries and
// their CopyForDeref rvalues into non-retagging copies (port of
// rustc_mir_transform/src/erase_deref_temps.rs).
var passEraseDerefTemps = &pass{name: "EraseDerefTemps", run: runEraseDerefTemps}

type eraseDerefTempsVisitor struct{ mir.MutVisitorBase }

func (v *eraseDerefTempsVisitor) VisitRvalue(rv *mir.Rvalue, _ mir.Location) {
	if c, ok := (*rv).(*mir.CopyForDeref); ok {
		// No retag: this may copy a mutable reference only temporarily.
		*rv = &mir.Use{Operand: mir.CopyOf(c.Place), NoRetag: true}
	}
}

func (v *eraseDerefTempsVisitor) VisitLocalDecl(_ mir.Local, d *mir.LocalDecl) {
	if d.IsDerefTemp() {
		d.Info = mir.LocalInfo{}
	}
}

func runEraseDerefTemps(_ *middle.Ctxt, body *mir.Body) {
	mir.WalkBodyMutPreservesCfg(&eraseDerefTempsVisitor{}, body)
}
