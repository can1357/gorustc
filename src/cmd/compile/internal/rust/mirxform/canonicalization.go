package mirxform

// Port of rustc_mir_transform/src/canonicalization.rs.

import (
	"cmp"
	"strings"

	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/mirutil"
)

// canonicalizeBinaryOperands orders the operands of commutative integer
// operations and of Eq/Ne canonically (constants last, then by local and
// projections), swapping lhs and rhs and reporting whether it did (rustc
// canonicalize_binary_operands).
func canonicalizeBinaryOperands(tcx *middle.Ctxt, decls []mir.LocalDecl, op mir.BinOp, lhs, rhs *mir.Operand) bool {
	var needsIntegral bool
	switch op {
	case mir.BinEq, mir.BinNe:
	case mir.BinAdd, mir.BinAddUnchecked, mir.BinAddWithOverflow, mir.BinMul, mir.BinMulUnchecked, mir.BinMulWithOverflow,
		mir.BinBitXor, mir.BinBitAnd, mir.BinBitOr:
		needsIntegral = true
	default:
		return false
	}
	if needsIntegral && !mirutil.OperandTy(tcx, decls, lhs).IsIntegral() {
		return false
	}
	if needsSwapOperands(lhs, rhs) {
		*lhs, *rhs = *rhs, *lhs
		return true
	}
	return false
}

// swapOf maps a comparison to rustc's needs_swap: Less: no, Equal:
// undecided, Greater: yes.
func swapOf(c int) (swap, decided bool) { return c > 0, c != 0 }

func needsSwapOperands(lhs, rhs *mir.Operand) bool {
	switch {
	case lhs.Kind == mir.OpConstant && rhs.IsPlace():
		return true
	case !lhs.IsPlace() || !rhs.IsPlace():
		return false
	}
	l, r := lhs.Place, rhs.Place
	if sw, ok := swapOf(cmp.Compare(l.Local, r.Local)); ok {
		return sw
	}
	lp, rp := l.Projection.Slice(), r.Projection.Slice()
	if sw, ok := swapOf(cmp.Compare(len(lp), len(rp))); ok {
		return sw
	}
	for i := range lp {
		if sw, ok := swapOf(compareProjectionElems(lp[i], rp[i])); ok {
			return sw
		}
	}
	return false
}

// projectionRank orders projection kinds as rustc's projection_rank.
func projectionRank(e mir.PlaceElem) int {
	switch e.Kind {
	case mir.ProjDeref:
		return 0
	case mir.ProjField:
		return 1
	case mir.ProjIndex:
		return 2
	case mir.ProjConstantIndex:
		return 3
	case mir.ProjSubslice:
		return 4
	case mir.ProjDowncast:
		return 5
	case mir.ProjOpaqueCast:
		return 6
	case mir.ProjUnwrapUnsafeBinder:
		return 7
	}
	return 8
}

func boolCmp(a, b bool) int {
	switch {
	case a == b:
		return 0
	case !a:
		return -1
	}
	return 1
}

// compareProjectionElems compares two projections of the same position.
// Downcast names compare as strings (rustc compares interned Symbol
// indices, an order gorustc does not have).
func compareProjectionElems(a, b mir.PlaceElem) int {
	if a.Kind == b.Kind {
		switch a.Kind {
		case mir.ProjField:
			return cmp.Compare(a.Index, b.Index)
		case mir.ProjIndex:
			return cmp.Compare(a.Local, b.Local)
		case mir.ProjConstantIndex, mir.ProjSubslice:
			if c := cmp.Compare(a.Offset, b.Offset); c != 0 {
				return c
			}
			if c := cmp.Compare(a.MinLength, b.MinLength); c != 0 {
				return c
			}
			return boolCmp(a.FromEnd, b.FromEnd)
		case mir.ProjDowncast:
			if c := strings.Compare(a.Name, b.Name); c != 0 {
				return c
			}
			return cmp.Compare(a.Index, b.Index)
		}
	}
	return cmp.Compare(projectionRank(a), projectionRank(b))
}
