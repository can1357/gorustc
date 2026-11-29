package codegen

import (
	"cmd/compile/internal/rust/layout"
	"cmd/compile/internal/rust/mir"
)

// This file is a port of rustc_codegen_ssa/src/mir/analyze.rs: it decides
// which locals live in backend variables ("operand locals": immediates,
// scalar pairs and ZSTs whose address is never taken and that are never
// partially written) and which need a stack slot. This is the main lever
// for the quality of unoptimized code.
//
// Unlike rustc, an operand local may be assigned any number of times: the
// backend builds SSA form for variables itself, so the dominance
// requirement of rustc's analysis is unnecessary.

// ssaLayout reports whether values of l can live in variables.
func ssaLayout(l layout.TyAndLayout) bool {
	switch l.BackendRepr.Kind {
	case layout.ReprScalar, layout.ReprScalarPair:
		return true
	case layout.ReprMemory:
		return l.IsZST()
	}
	return false
}

// memoryLocals returns, per local, whether it needs a stack slot.
func (fx *fnCx) memoryLocals() []bool {
	b := fx.mir
	mem := fx.mem
	for i := range mem {
		if !ssaLayout(fx.localLayouts[i]) {
			mem[i] = true
		}
	}
	if b.SpreadArg != mir.NoLocal {
		mem[b.SpreadArg] = true
	}
	store := func(p mir.Place) {
		if !p.Projection.IsEmpty() && !p.IsIndirectFirstProjection() {
			mem[p.Local] = true
		}
	}
	addr := func(p mir.Place) {
		if !p.IsIndirectFirstProjection() {
			mem[p.Local] = true
		}
	}
	consume := func(p mir.Place) {
		l := fx.localLayouts[p.Local]
		for _, e := range p.Projection.Slice() {
			switch e.Kind {
			case mir.ProjDeref:
				return
			case mir.ProjField:
				if l.BackendRepr.Kind != layout.ReprScalar && l.BackendRepr.Kind != layout.ReprScalarPair {
					mem[p.Local] = true
					return
				}
				l = fx.lcx.FieldOf(l, int(e.Field()))
			case mir.ProjOpaqueCast, mir.ProjUnwrapUnsafeBinder:
				l = fx.layoutOf(fx.monomorphize(e.Ty))
			default:
				mem[p.Local] = true
				return
			}
		}
	}
	operand := func(o *mir.Operand) {
		if o.IsPlace() {
			consume(o.Place)
		}
	}
	for bb := range b.BasicBlocks.Len() {
		if !fx.reachable[bb] {
			continue
		}
		d := b.Block(mir.BasicBlock(bb))
		for i := range d.Statements {
			s := &d.Statements[i]
			switch s.Kind {
			case mir.StmtAssign:
				store(s.Place)
				switch rv := s.Rvalue.(type) {
				case *mir.Ref:
					addr(rv.Place)
				case *mir.RawPtr:
					addr(rv.Place)
				case *mir.Discriminant:
					consume(rv.Place)
				case *mir.CopyForDeref:
					consume(rv.Place)
				case *mir.Reborrow:
					consume(rv.Place)
				default:
					visitRvalueOperands(s.Rvalue, operand)
				}
			case mir.StmtSetDiscriminant:
				addr(s.Place)
			case mir.StmtIntrinsic:
				in := s.Intrinsic
				operand(&in.Src)
				if in.Kind == mir.IntrinsicCopyNonOverlapping {
					operand(&in.Dst)
					operand(&in.Count)
				}
			}
		}
		switch t := d.Term().Kind.(type) {
		case *mir.SwitchInt:
			operand(&t.Discr)
		case *mir.Drop:
			addr(t.Place)
		case *mir.Call:
			operand(&t.Func)
			for i := range t.Args {
				operand(&t.Args[i].Node)
			}
			store(t.Destination)
		case *mir.TailCall:
			operand(&t.Func)
			for i := range t.Args {
				operand(&t.Args[i].Node)
			}
		case *mir.Assert:
			operand(&t.Cond)
			operand(&t.Msg.A)
			operand(&t.Msg.B)
		case *mir.InlineAsm:
			for i := range t.Operands {
				op := &t.Operands[i]
				switch op.Kind {
				case mir.AsmOpIn:
					operand(&op.Value)
				case mir.AsmOpInOut:
					operand(&op.Value)
					if op.HasPlace {
						store(op.Place)
					}
				case mir.AsmOpOut:
					if op.HasPlace {
						store(op.Place)
					}
				}
			}
		}
	}
	return mem
}

// visitRvalueOperands calls f for each operand of rv.
func visitRvalueOperands(rv mir.Rvalue, f func(*mir.Operand)) {
	switch rv := rv.(type) {
	case *mir.Use:
		f(&rv.Operand)
	case *mir.Repeat:
		f(&rv.Operand)
	case *mir.Cast:
		f(&rv.Operand)
	case *mir.BinaryOp:
		f(&rv.Lhs)
		f(&rv.Rhs)
	case *mir.UnaryOp:
		f(&rv.Operand)
	case *mir.Aggregate:
		for i := range rv.Operands {
			f(&rv.Operands[i])
		}
	case *mir.WrapUnsafeBinder:
		f(&rv.Operand)
	}
}
