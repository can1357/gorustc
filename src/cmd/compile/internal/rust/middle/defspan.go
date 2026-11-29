package middle

import (
	"cmd/compile/internal/rust/base"
)

// DefSpan returns the span of def as rustc's def_span: the HIR "header" span
// of the definition (HirSpan: a closure's `|args|`, a fn's signature, an
// item up to its name and generics) once HIR is available. It falls back to
// the span recorded when the definition was created (DefData.Span) for
// synthetic definitions and when no HIR provider is registered (before
// lowering, and in unit tests). Calling it during name resolution lowers
// the definition's owner, so resolution must use DefData(def).Span.
func (tcx *Ctxt) DefSpan(def base.DefId) base.Span {
	d := tcx.DefData(def)
	if d.Kind == base.DefSyntheticCoroutineBody || !HirOwnerQuery.HasProvider(tcx) {
		return d.Span
	}
	if _, ok := tcx.HirGetIfLocal(def); !ok {
		return d.Span
	}
	return tcx.HirSpan(tcx.LocalDefIdToHirId(def))
}
