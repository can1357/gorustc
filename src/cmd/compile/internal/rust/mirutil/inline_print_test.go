package mirutil

import (
	"strings"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/ty"
)

// TestInlinedScopePrinting checks rustc's ` (inlined #[track_caller] f)`
// scope annotation for callees with an implicit caller location.
func TestInlinedScopePrinting(t *testing.T) {
	fe := newFidelityEnv(t)
	tc := fe.fnDef(fe.roots["a"], "tracked")
	plain := fe.fnDef(fe.roots["a"], "plain")
	middle.CodegenFnAttrsQuery.ProvideFor(fe.tcx, func(_ *middle.Ctxt, def base.DefId) *middle.CodegenFnAttrs {
		if def == tc {
			return &middle.CodegenFnAttrs{Flags: middle.AttrTrackCaller}
		}
		return &middle.CodegenFnAttrs{}
	})
	inlined := func(def base.DefId) mir.SourceScopeData {
		return mir.SourceScopeData{ParentScope: 0, InlinedParentScope: mir.NoSourceScope,
			Inlined: &mir.InlinedCall{Instance: ty.Instance{Def: ty.InstanceKind{Tag: ty.InstItem, Def: def}}}}
	}
	b := mir.NewBody(mir.ItemSource(fe.byName["f28_unit"]), []mir.BasicBlockData{{Terminator: &mir.Terminator{Kind: &mir.Return{}}}},
		[]mir.SourceScopeData{{ParentScope: mir.NoSourceScope, InlinedParentScope: mir.NoSourceScope}, inlined(tc), inlined(plain)},
		[]mir.LocalDecl{mir.NewLocalDecl(ty.Types.Unit, base.Span{})}, 0, nil, base.Span{}, nil)
	got := PrintBody(fe.tcx, b)
	for _, want := range []string{
		"    scope 1 (inlined #[track_caller] tracked) {\n",
		"    scope 2 (inlined plain) {\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
}
