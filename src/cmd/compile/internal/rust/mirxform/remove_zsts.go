package mirxform

// Port of rustc_mir_transform/src/remove_zsts.rs: removes operations on
// zero-sized places and turns zero-sized operands into constants.

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/mirutil"
	"cmd/compile/internal/rust/ty"
)

var passRemoveZsts = &pass{name: "RemoveZsts", run: removeZsts, policy: mirOptLevelAtLeast(1)}

func removeZsts(tcx *middle.Ctxt, body *mir.Body) {
	// Coroutines need optimized MIR for their layout: avoid the cycle.
	if tcx.TypeOf(body.Source.DefId()).IsCoroutine() {
		return
	}
	r := &zstReplacer{tcx: tcx, env: bodyTypingEnv(tcx, body), decls: body.LocalDecls}
	for i := range body.VarDebugInfo {
		r.visitVarDebugInfo(&body.VarDebugInfo[i])
	}
	for i := range body.BasicBlocks.All() {
		mir.WalkBasicBlockMut(r, body, mir.BasicBlock(i))
	}
}

type zstReplacer struct {
	mir.MutVisitorBase
	tcx   *middle.Ctxt
	env   ty.TypingEnv
	decls []mir.LocalDecl
}

// triviallyZst is a cheap check avoiding layout_of: (true, true) is
// definitely a ZST, (false, true) definitely not, ok=false unknown.
func triviallyZst(tcx *middle.Ctxt, t *ty.Ty) (zst, ok bool) {
	switch t.Kind() {
	case ty.FnDef, ty.Never:
		return true, true
	case ty.Tuple:
		if t.TupleFields().IsEmpty() {
			return true, true
		}
	case ty.Array:
		if n, ok := t.ArrayLen().TryToTargetUsize(); ok && n == 0 {
			return true, true
		}
	case ty.Bool, ty.Char, ty.Int, ty.Uint, ty.Float, ty.RawPtr, ty.Ref, ty.FnPtr:
		return false, true
	case ty.Coroutine:
		// Load bearing for async_drop_in_place::{closure}: its layout
		// must not be computed before MIR analysis is done.
		if tcx.IsAsyncDropInPlaceCoroutine(t.DefId()) {
			return false, true
		}
	}
	return false, false
}

func (r *zstReplacer) knownToBeZst(t *ty.Ty) bool {
	if zst, ok := triviallyZst(r.tcx, t); ok {
		return zst
	}
	l, err := r.tcx.LayoutOf(r.env, t)
	return err == nil && l.IsZST()
}

func (r *zstReplacer) makeZst(t *ty.Ty) *mir.ConstOperand {
	return &mir.ConstOperand{Span: base.Span{}, Const: mir.ZeroSizedConst(t)}
}

func (r *zstReplacer) visitVarDebugInfo(d *mir.VarDebugInfo) {
	if d.Const != nil {
		return
	}
	t := mirutil.PlaceTyOf(r.tcx, r.decls, d.Place).Ty
	if r.knownToBeZst(t) {
		d.Const = r.makeZst(t)
		d.Place = mir.Place{}
	}
}

func (r *zstReplacer) VisitOperand(op *mir.Operand, _ mir.Location) {
	if op.Kind == mir.OpConstant {
		return
	}
	t := mirutil.OperandTy(r.tcx, r.decls, op)
	if r.knownToBeZst(t) {
		*op = mir.ConstantOf(r.makeZst(t))
	}
}

func (r *zstReplacer) VisitStatement(s *mir.Statement, loc mir.Location) {
	var place mir.Place
	hasPlace := false
	switch s.Kind {
	case mir.StmtAssign:
		if mir.IsSafeToRemove(s.Rvalue) {
			place, hasPlace = s.Place, true
		}
	case mir.StmtSetDiscriminant:
		place, hasPlace = s.Place, true
	case mir.StmtStorageLive, mir.StmtStorageDead:
		if r.knownToBeZst(r.decls[s.Local].Ty) {
			s.MakeNop()
		}
		return
	}
	// Under move-elimination semantics direct ZST writes still allocate
	// the base local; only indirect ones are removed here.
	if hasPlace && place.IsIndirect() && r.knownToBeZst(mirutil.PlaceTyOf(r.tcx, r.decls, place).Ty) {
		s.MakeNop()
		return
	}
	mir.SuperStatementMut(r, s, loc)
}
