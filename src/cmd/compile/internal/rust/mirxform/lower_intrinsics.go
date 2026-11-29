package mirxform

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/mirutil"
	"cmd/compile/internal/rust/ty"
)

// passLowerIntrinsics replaces calls of intrinsics that have a direct MIR
// equivalent by that MIR: arithmetic becomes BinaryOp, transmute a
// Transmute cast, assume / copy_nonoverlapping non-diverging intrinsic
// statements, and so on (rustc LowerIntrinsics). It is required: codegen
// and const eval do not implement these intrinsics as calls.
var passLowerIntrinsics = &pass{name: "LowerIntrinsics", run: lowerIntrinsics}

func lowerIntrinsics(tcx *middle.Ctxt, body *mir.Body) {
	decls := body.LocalDecls
	blocks := body.BasicBlocks.Mut()
	for i := range blocks {
		block := &blocks[i]
		term := block.Term()
		call, ok := term.Kind.(*mir.Call)
		if !ok {
			continue
		}
		fty := mirutil.OperandTy(tcx, decls, &call.Func)
		if fty.Kind() != ty.FnDef {
			continue
		}
		intrinsic := tcx.Intrinsic(fty.DefId())
		if intrinsic == nil {
			continue
		}
		args := fty.Args()
		si := term.SourceInfo
		assign := func(rv mir.Rvalue) {
			block.Statements = append(block.Statements, mir.NewAssign(si, call.Destination, rv))
		}
		assignUnit := func() {
			assign(&mir.Use{Operand: mir.ZeroSizedConstant(ty.Types.Unit, si.Span)})
		}
		gotoTarget := func() {
			term.Kind = &mir.Goto{Target: callTarget(call, intrinsic.Name)}
		}
		switch name := intrinsic.Name; name {
		case "unreachable":
			term.Kind = &mir.Unreachable{}
		case "ub_checks", "overflow_checks", "contract_checks":
			var op mir.RuntimeChecks
			switch name {
			case "ub_checks":
				op = mir.UbChecks
			case "contract_checks":
				op = mir.ContractChecks
			default:
				op = mir.OverflowChecks
			}
			assign(&mir.Use{Operand: mir.RuntimeChecksOf(op)})
			gotoTarget()
		case "forget":
			assignUnit()
			gotoTarget()
		case "copy_nonoverlapping":
			a := takeArgs(call, 3, name)
			block.Statements = append(block.Statements, mir.Statement{SourceInfo: si, Kind: mir.StmtIntrinsic,
				Intrinsic: &mir.NonDivergingIntrinsic{Kind: mir.IntrinsicCopyNonOverlapping, Src: a[0], Dst: a[1], Count: a[2]}})
			assignUnit()
			gotoTarget()
		case "assume":
			a := takeArgs(call, 1, name)
			block.Statements = append(block.Statements, mir.Statement{SourceInfo: si, Kind: mir.StmtIntrinsic,
				Intrinsic: &mir.NonDivergingIntrinsic{Kind: mir.IntrinsicAssume, Src: a[0]}})
			assignUnit()
			gotoTarget()
		case "wrapping_add", "wrapping_sub", "wrapping_mul", "three_way_compare", "unchecked_add", "unchecked_sub",
			"unchecked_mul", "unchecked_div", "unchecked_rem", "unchecked_shl", "unchecked_shr",
			"add_with_overflow", "sub_with_overflow", "mul_with_overflow":
			a := takeArgs(call, 2, name)
			assign(&mir.BinaryOp{Op: intrinsicBinOp(name), Lhs: a[0], Rhs: a[1]})
			gotoTarget()
		case "read_via_copy":
			a := takeArgs(call, 1, name)
			l, ok := operandLocal(a[0])
			if !ok {
				base.Bugf("mirxform: read_via_copy: only passing a local is supported")
			}
			assign(&mir.Use{Operand: mir.CopyOf(mir.PlaceFromLocal(l).Deref())})
			if call.Target == mir.NoBlock {
				// No target means this read something uninhabited, so it
				// must be unreachable.
				term.Kind = &mir.Unreachable{}
			} else {
				term.Kind = &mir.Goto{Target: call.Target}
			}
		case "discriminant_value":
			// write_via_move is already lowered during MIR building.
			a := takeArgs(call, 1, name)
			p, ok := a[0].GetPlace()
			if !ok {
				base.Bugf("mirxform: discriminant_value: argument is not a place")
			}
			assign(&mir.Discriminant{Place: p.Deref()})
			gotoTarget()
		case "offset":
			a := takeArgs(call, 2, name)
			assign(&mir.BinaryOp{Op: mir.BinOffset, Lhs: a[0], Rhs: a[1]})
			gotoTarget()
		case "slice_get_unchecked":
			a := takeArgs(call, 2, name)
			p, ok := a[0].GetPlace()
			if !ok || p.IsIndirect() {
				base.Bugf("mirxform: slice_get_unchecked: pointer argument must be a direct place")
			}
			idx, ok := operandLocal(a[1])
			if !ok {
				base.Bugf("mirxform: slice_get_unchecked: index argument must be a local")
			}
			place := p.ProjectDeeper(mir.DerefElem, mir.IndexElem(idx))
			ret := args.TypeAt(0)
			var rv mir.Rvalue
			switch ret.Kind() {
			case ty.RawPtr:
				rv = &mir.RawPtr{Kind: mir.RawPtrKindFrom(ret.Mutbl()), Place: place}
			case ty.Ref:
				k := mir.BorrowShared
				if ret.Mutbl() == ty.Mut {
					k = mir.BorrowMut
				}
				rv = &mir.Ref{Kind: k, Place: place}
			default:
				base.Bugf("mirxform: slice_get_unchecked: unknown return type %v", ret)
			}
			assign(rv)
			gotoTarget()
		case "transmute", "transmute_unchecked":
			dst := mirutil.PlaceTyOf(tcx, decls, call.Destination).Ty
			a := takeArgs(call, 1, name)
			// Always emit the cast, even if we transmute to an uninhabited
			// type, because that lets CTFE and codegen generate better
			// error messages when such a transmute actually ends up
			// reachable.
			assign(&mir.Cast{Kind: mir.SimpleCast(mir.CastTransmute), Operand: a[0], Ty: dst})
			if call.Target != mir.NoBlock {
				term.Kind = &mir.Goto{Target: call.Target}
			} else {
				term.Kind = &mir.Unreachable{}
			}
		case "aggregate_raw_ptr":
			a := takeArgs(call, 2, name)
			pt := args.TypeAt(0)
			if pt.Kind() != ty.RawPtr {
				base.Bugf("mirxform: return type of aggregate_raw_ptr intrinsic must be a raw pointer, not %v", pt)
			}
			assign(&mir.Aggregate{Kind: &mir.AggregateKind{Kind: mir.AggRawPtr, Ty: pt.Elem(), Mutbl: pt.Mutbl()},
				Operands: []mir.Operand{a[0], a[1]}})
			gotoTarget()
		case "ptr_metadata":
			a := takeArgs(call, 1, name)
			assign(&mir.UnaryOp{Op: mir.UnPtrMetadata, Operand: a[0]})
			gotoTarget()
		}
	}
}

// intrinsicBinOp returns the operator of an intrinsic lowered to a
// BinaryOp.
func intrinsicBinOp(name string) mir.BinOp {
	switch name {
	case "wrapping_add":
		return mir.BinAdd
	case "wrapping_sub":
		return mir.BinSub
	case "wrapping_mul":
		return mir.BinMul
	case "three_way_compare":
		return mir.BinCmp
	case "unchecked_add":
		return mir.BinAddUnchecked
	case "unchecked_sub":
		return mir.BinSubUnchecked
	case "unchecked_mul":
		return mir.BinMulUnchecked
	case "unchecked_div":
		return mir.BinDiv
	case "unchecked_rem":
		return mir.BinRem
	case "unchecked_shl":
		return mir.BinShlUnchecked
	case "unchecked_shr":
		return mir.BinShrUnchecked
	case "add_with_overflow":
		return mir.BinAddWithOverflow
	case "sub_with_overflow":
		return mir.BinSubWithOverflow
	case "mul_with_overflow":
		return mir.BinMulWithOverflow
	}
	base.Bugf("mirxform: %s is not a binary-operator intrinsic", name)
	return 0
}

// takeArgs returns the n argument operands of an intrinsic call and
// clears them from the call (rustc take_array).
func takeArgs(call *mir.Call, n int, name string) []mir.Operand {
	if len(call.Args) != n {
		base.Bugf("mirxform: wrong arguments for %s intrinsic: %d, want %d", name, len(call.Args), n)
	}
	ops := make([]mir.Operand, n)
	for i, a := range call.Args {
		ops[i] = a.Node
	}
	call.Args = nil
	return ops
}

// callTarget returns the return target of an intrinsic call that must
// return.
func callTarget(call *mir.Call, name string) mir.BasicBlock {
	if call.Target == mir.NoBlock {
		base.Bugf("mirxform: call of %s intrinsic has no return target", name)
	}
	return call.Target
}

// operandLocal returns the local of a copy/move operand of a plain local.
func operandLocal(op mir.Operand) (mir.Local, bool) {
	if p, ok := op.GetPlace(); ok {
		return p.AsLocal()
	}
	return mir.NoLocal, false
}
