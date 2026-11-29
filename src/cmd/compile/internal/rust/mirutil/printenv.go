package mirutil

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/ty"
)

// PrintEnv returns the MIR printer environment over tcx.
func PrintEnv(tcx *middle.Ctxt) mir.PrintEnv { return printEnv{tcx} }

// PrintBody formats b like rustc's MIR dumps (see mir.PrintBody).
func PrintBody(tcx *middle.Ctxt, b *mir.Body) string { return mir.PrintBody(PrintEnv(tcx), b) }

type printEnv struct{ *middle.Ctxt }

func (e printEnv) StaticMutability(def base.DefId) ty.Mutability {
	if e.IsMutableStatic(def) {
		return ty.Mut
	}
	return ty.Immut
}

func (e printEnv) ClosureCaptureNames(def base.DefId) []string {
	caps := e.ClosureCaptures(def)
	names := make([]string, len(caps))
	for i, c := range caps {
		names[i] = c.ToSymbol()
	}
	return names
}

func (e printEnv) TryGetGlobalAlloc(id mir.AllocId) (mir.GlobalAlloc, bool) {
	return e.AllocMap().TryGet(id)
}

func (e printEnv) EvalStaticInitializer(def base.DefId) (*mir.Allocation, bool) {
	a, err := e.Ctxt.EvalStaticInitializer(def)
	return a, err == nil
}

func (e printEnv) DestructureConst(v mir.ConstValue, t *ty.Ty) (mir.VariantIdx, []mir.ConstValue, []*ty.Ty, bool) {
	return DestructureConst(e.Ctxt, v, t)
}
