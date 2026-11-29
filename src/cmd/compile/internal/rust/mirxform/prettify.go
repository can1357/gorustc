package mirxform

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
)

// passReorderBasicBlocks puts the blocks in reverse postorder, and
// passReorderLocals numbers locals in order of first use; both only make
// MIR easier to read and are off unless enabled with -Zmir-enable-passes
// (rustc prettify.rs).
var (
	passReorderBasicBlocks = &pass{name: "ReorderBasicBlocks", run: reorderBasicBlocks, policy: func(*passCtx) bool { return false }}
	passReorderLocals      = &pass{name: "ReorderLocals", run: reorderLocals, policy: func(*passCtx) bool { return false }}
)

func reorderBasicBlocks(_ *middle.Ctxt, body *mir.Body) {
	rpo := body.BasicBlocks.ReversePostorder()
	sorted := true
	for i := 1; i < len(rpo); i++ {
		if rpo[i-1] > rpo[i] {
			sorted = false
			break
		}
	}
	if sorted {
		return
	}
	blocks := body.BasicBlocks.Mut()
	if len(rpo) != len(blocks) {
		base.Bugf("ReorderBasicBlocks: %d of %d blocks reachable", len(rpo), len(blocks))
	}
	// m maps old block numbers to new ones (the inverse of rpo).
	m := make([]mir.BasicBlock, len(rpo))
	for i, bb := range rpo {
		m[bb] = mir.BasicBlock(i)
	}
	permuted := make([]mir.BasicBlockData, len(blocks))
	for i := range blocks {
		mir.SuccessorsMut(blocks[i].Term(), func(s *mir.BasicBlock) { *s = m[*s] })
		permuted[m[i]] = blocks[i]
	}
	body.BasicBlocks.SetBlocks(permuted)
}

// localFinder lists locals in order of first use (rustc LocalFinder).
type localFinder struct {
	mir.VisitorBase
	order []mir.Local
	seen  []bool
}

func (f *localFinder) track(l mir.Local) {
	if !f.seen[l] {
		f.seen[l] = true
		f.order = append(f.order, l)
	}
}

func (f *localFinder) VisitLocal(l mir.Local, ctx mir.PlaceContext, _ mir.Location) {
	// Storage markers do not count: a local may be assigned much later.
	if ctx.IsUse() {
		f.track(l)
	}
}

func reorderLocals(_ *middle.Ctxt, body *mir.Body) {
	n := len(body.LocalDecls)
	f := &localFinder{order: make([]mir.Local, 0, n), seen: make([]bool, n)}
	// The return place and the arguments keep their numbers.
	for l := 0; l <= body.ArgCount; l++ {
		f.track(mir.Local(l))
	}
	for bb := range body.BasicBlocks.Len() {
		mir.WalkBasicBlock(f, body, mir.BasicBlock(bb))
	}
	// Locals never used in blocks (debuginfo only, storage markers only).
	for l := range n {
		f.track(mir.Local(l))
	}
	sorted := true
	for i, l := range f.order {
		if l != mir.Local(i) {
			sorted = false
			break
		}
	}
	if sorted {
		return
	}
	m := make([]mir.Local, n)
	for i, l := range f.order {
		m[l] = mir.Local(i)
	}
	mir.WalkBodyMutPreservesCfg(&localUpdater{m: m}, body)
	decls := make([]mir.LocalDecl, n)
	for i := range body.LocalDecls {
		decls[m[i]] = body.LocalDecls[i]
	}
	body.LocalDecls = decls
}
