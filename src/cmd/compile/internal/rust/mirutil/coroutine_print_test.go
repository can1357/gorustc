package mirutil

import (
	"strings"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/ty"
)

func TestCoroutineLayoutPrinting(t *testing.T) {
	fe := newFidelityEnv(t)
	m := mir.NewBitMatrix(2, 2)
	m.Insert(0, 0)
	m.Insert(0, 1)
	m.Insert(1, 0)
	m.Insert(1, 1)
	l := &mir.CoroutineLayout{
		FieldTys:         []mir.CoroutineSavedTy{{Ty: ty.Types.U32, DebuginfoName: "x"}, {Ty: ty.Types.Bool}},
		VariantFields:    [][]mir.CoroutineSavedLocal{nil, nil, nil, {0, 1}},
		StorageConflicts: m,
	}
	b := mir.NewBody(mir.ItemSource(fe.byName["f28_unit"]), []mir.BasicBlockData{{Terminator: &mir.Terminator{Kind: &mir.Return{}}}},
		[]mir.SourceScopeData{{ParentScope: mir.NoSourceScope, InlinedParentScope: mir.NoSourceScope}},
		[]mir.LocalDecl{mir.NewLocalDecl(ty.Types.Unit, base.Span{})}, 0, nil, base.Span{}, &mir.CoroutineInfo{CoroutineLayout: l})
	got := PrintBody(fe.tcx, b)
	for _, want := range []string{
		"        field _s0: u32;\n",
		"        field _s1: bool;\n",
		"            Unresumed(0): [],\n",
		"            Suspend0 (3): [_s0, _s1],\n",
		"        storage_conflicts = BitMatrix(2x2) {(_s0, _s0), (_s0, _s1), (_s1, _s0), (_s1, _s1)}\n",
		"    coroutine debug x => _s0;\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in\n%s", want, got)
		}
	}
}
