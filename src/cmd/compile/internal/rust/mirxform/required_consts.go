package mirxform

import "cmd/compile/internal/rust/mir"

// computeRequiredConsts records in body.RequiredConsts every constant of
// the reachable blocks, in reverse postorder, whose evaluation may fail,
// so that it is evaluated even if optimizations remove its use (rustc
// RequiredConstsVisitor::compute_required_consts).
func computeRequiredConsts(body *mir.Body) {
	v := &requiredConstsVisitor{}
	for _, bb := range body.BasicBlocks.ReversePostorder() {
		mir.WalkBasicBlock(v, body, bb)
	}
	body.RequiredConsts = v.consts
}

type requiredConstsVisitor struct {
	mir.VisitorBase
	consts []mir.ConstOperand
}

func (v *requiredConstsVisitor) VisitConstOperand(c *mir.ConstOperand, _ mir.Location) {
	if c.Const.IsRequiredConst() {
		v.consts = append(v.consts, *c)
	}
}
