package mirutil

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/ty"
)

// RuntimeChecksValue returns the value of a RuntimeChecks operand when
// code is generated for crate c (rustc RuntimeChecks::value with the
// codegen crate's session): ub_checks follow debug assertions (there is no
// -Zub-checks), overflow checks follow -C overflow-checks, contract checks
// are off.
func RuntimeChecksValue(tcx *middle.Ctxt, c base.CrateNum, k mir.RuntimeChecks) bool {
	cr := tcx.Crate(c)
	switch k {
	case mir.UbChecks:
		return cr.DebugAssertions
	case mir.OverflowChecks:
		return cr.OverflowChecks
	}
	return false
}

// TryConstMonoSwitchInt evaluates the discriminant of a SwitchInt
// terminator of block d when it is known for instance i: a constant, a
// RuntimeChecks operand, or a place assigned a constant by the block's
// last non-storage statement (rustc Body::try_const_mono_switchint).
// codegenCrate selects the session RuntimeChecks are read from.
func TryConstMonoSwitchInt(tcx *middle.Ctxt, i ty.Instance, codegenCrate base.CrateNum, d *mir.BasicBlockData) (base.Uint128, *mir.SwitchTargets, bool) {
	sw, ok := d.Term().Kind.(*mir.SwitchInt)
	if !ok {
		return base.Uint128{}, nil, false
	}
	evalMono := func(c *mir.ConstOperand) (base.Uint128, bool) {
		env := ty.FullyMonomorphized
		return TryEvalBits(tcx, MonomorphizeMirConst(tcx, i, env, c.Const), env)
	}
	switch sw.Discr.Kind {
	case mir.OpConstant:
		bits, ok := evalMono(sw.Discr.Const)
		return bits, &sw.Targets, ok
	case mir.OpRuntimeChecks:
		var bits base.Uint128
		if RuntimeChecksValue(tcx, codegenCrate, sw.Discr.Checks) {
			bits = base.U128From64(1)
		}
		return bits, &sw.Targets, true
	}
	for j := len(d.Statements) - 1; j >= 0; j-- {
		s := &d.Statements[j]
		if s.Kind == mir.StmtStorageLive || s.Kind == mir.StmtStorageDead {
			continue
		}
		place, rv, ok := s.AsAssign()
		if !ok || place != sw.Discr.Place {
			return base.Uint128{}, nil, false
		}
		if u, ok := rv.(*mir.Use); ok && u.Operand.Kind == mir.OpConstant {
			bits, ok := evalMono(u.Operand.Const)
			return bits, &sw.Targets, ok
		}
		return base.Uint128{}, nil, false
	}
	return base.Uint128{}, nil, false
}

// MonoSuccessors returns the successors of block d for instance i,
// pruning SwitchInt targets that cannot be taken (rustc
// BasicBlockData::mono_successors).
func MonoSuccessors(tcx *middle.Ctxt, i ty.Instance, codegenCrate base.CrateNum, d *mir.BasicBlockData) []mir.BasicBlock {
	if bits, targets, ok := TryConstMonoSwitchInt(tcx, i, codegenCrate, d); ok {
		return []mir.BasicBlock{targets.TargetForValue(bits)}
	}
	return mir.Successors(d.Term())
}

// MonoReachable returns, per block of b, whether it may be reached in
// instance i (rustc mono_reachable_as_bitset); false positives are
// allowed.
func MonoReachable(tcx *middle.Ctxt, i ty.Instance, codegenCrate base.CrateNum, b *mir.Body) []bool {
	n := b.BasicBlocks.Len()
	visited := make([]bool, n)
	work := []mir.BasicBlock{mir.StartBlock}
	for len(work) > 0 {
		bb := work[len(work)-1]
		work = work[:len(work)-1]
		if visited[bb] {
			continue
		}
		visited[bb] = true
		for _, s := range MonoSuccessors(tcx, i, codegenCrate, b.Block(bb)) {
			if !visited[s] {
				work = append(work, s)
			}
		}
	}
	return visited
}

// MonoReachableReversePostorder returns the reverse postorder of the
// blocks reachable in instance i (rustc
// mono_reachable_reverse_postorder).
func MonoReachableReversePostorder(tcx *middle.Ctxt, i ty.Instance, codegenCrate base.CrateNum, b *mir.Body) []mir.BasicBlock {
	po := mir.PostorderWith(b.BasicBlocks.Len(), mir.StartBlock, func(bb mir.BasicBlock) []mir.BasicBlock {
		return MonoSuccessors(tcx, i, codegenCrate, b.Block(bb))
	})
	for l, r := 0, len(po)-1; l < r; l, r = l+1, r-1 {
		po[l], po[r] = po[r], po[l]
	}
	return po
}

// CallerLocationSpan returns the span whose location `#[track_caller]`
// code at si reports: inside inlined `#[track_caller]` callees it walks out
// to their call sites, stopping at the innermost non-track_caller inlined
// function; if every inlined scope is track_caller, ok is false and the
// caller's own location argument applies (rustc
// Body::caller_location_span).
func CallerLocationSpan(tcx *middle.Ctxt, b *mir.Body, si mir.SourceInfo) (span base.Span, ok bool) {
	for {
		sd := &b.SourceScopes[si.Scope]
		if in := sd.Inlined; in != nil {
			if !tcx.RequiresCallerLocation(in.Instance.Def) {
				return si.Span, true
			}
			si.Span = in.CallSite
		}
		if sd.InlinedParentScope == mir.NoSourceScope {
			break
		}
		si.Scope = sd.InlinedParentScope
	}
	return si.Span, false
}
