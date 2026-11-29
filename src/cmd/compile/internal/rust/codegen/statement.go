package codegen

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/mir"
)

// This file is a port of rustc_codegen_ssa/src/mir/statement.rs.

// codegenStatement generates one statement.
func (fx *fnCx) codegenStatement(s *mir.Statement) {
	switch s.Kind {
	case mir.StmtAssign:
		fx.codegenAssign(s.Place, s.Rvalue)
	case mir.StmtSetDiscriminant:
		fx.codegenSetDiscr(fx.codegenPlace(s.Place), s.VariantIndex)
	case mir.StmtIntrinsic:
		in := s.Intrinsic
		switch in.Kind {
		case mir.IntrinsicAssume:
			// A hint only.
		case mir.IntrinsicCopyNonOverlapping:
			dst := fx.codegenOperand(&in.Dst)
			src := fx.codegenOperand(&in.Src)
			count := fx.codegenOperand(&in.Count)
			pointee, _ := dst.layout.Ty.BuiltinDeref(true)
			size := int64(fx.layoutOf(pointee).Size)
			n := fx.fb.Imul(fx.asInt(fx.immOf(count).lo), fx.usizeConst(size))
			fx.fb.MemcpyDyn(fx.ptrData(dst), fx.ptrData(src), n)
		}
	case mir.StmtStorageLive, mir.StmtStorageDead, mir.StmtConstEvalCounter, mir.StmtNop:
	default:
		base.Bugf("codegen: statement kind %s", s.Kind.Name())
	}
}

// codegenAssign generates `place = rv`.
func (fx *fnCx) codegenAssign(p mir.Place, rv mir.Rvalue) {
	if l, ok := p.AsLocal(); ok && fx.locals[l].kind == localOperand {
		op := fx.codegenRvalueOperand(rv, fx.localLayouts[l])
		fx.writeOperandVars(fx.locals[l], op)
		return
	}
	dest := fx.codegenPlace(p)
	fx.codegenRvalue(dest, rv)
}

// storeToPlace writes an operand to a MIR place (an operand local or
// memory).
func (fx *fnCx) storeToPlace(p mir.Place, op operandRef) {
	if l, ok := p.AsLocal(); ok && fx.locals[l].kind == localOperand {
		fx.writeOperandVars(fx.locals[l], op)
		return
	}
	fx.storeOperand(op, fx.codegenPlace(p))
}
