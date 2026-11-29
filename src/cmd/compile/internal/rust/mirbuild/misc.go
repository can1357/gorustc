package mirbuild

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/mirutil"
	"cmd/compile/internal/rust/ty"
)

// temp creates a fresh temporary of type t (rustc temp).
func (b *Builder) temp(t *ty.Ty, span base.Span) mir.Place {
	b.localDecls = append(b.localDecls, mir.NewLocalDecl(t, span))
	return mir.PlaceFromLocal(mir.Local(len(b.localDecls) - 1))
}

func (b *Builder) pushLocal(d mir.LocalDecl) mir.Local {
	b.localDecls = append(b.localDecls, d)
	return mir.Local(len(b.localDecls) - 1)
}

func (b *Builder) literalOperand(span base.Span, c mir.Const) mir.Operand {
	return mir.ConstantOf(b.cfg.a.consts.put(mir.ConstOperand{Span: span, Const: c}))
}

// constFromBits is rustc's Const::from_bits for integer, bool and char
// types.
func (b *Builder) constFromBits(bits base.Uint128, t *ty.Ty) mir.Const {
	return mir.ScalarConst(mir.ScalarFromUint(bits, uint8(primitiveSize(t))), t)
}

func (b *Builder) zeroLiteral(span base.Span, t *ty.Ty) mir.Operand {
	return b.literalOperand(span, b.constFromBits(base.Uint128{}, t))
}

func (b *Builder) pushUsize(block mir.BasicBlock, si mir.SourceInfo, v uint64) mir.Place {
	tmp := b.temp(ty.Types.Usize, si.Span)
	b.cfg.pushAssignConstant(block, si, tmp, mir.ConstOperand{Span: si.Span, Const: mir.UsizeConst(v)})
	return tmp
}

func (b *Builder) consumeByCopyOrMove(p mir.Place) mir.Operand {
	if b.isCopy(b.placeTy(p)) {
		return mir.CopyOf(p)
	}
	return mir.MoveOf(p)
}

func (b *Builder) placeTy(p mir.Place) *ty.Ty {
	return mirutil.PlaceTyOf(b.tcx, b.localDecls, p).Ty
}

func (b *Builder) operandTy(o mir.Operand) *ty.Ty {
	if o.IsPlace() {
		return b.placeTy(o.Place)
	}
	if o.Kind == mir.OpConstant {
		return o.Const.Ty()
	}
	return ty.Types.Bool
}

// needsDrop is memoized per body: the query's fast path recomputes drop
// components on every call.
func (b *Builder) needsDrop(t *ty.Ty) bool {
	m := b.s.needDrop
	if v, ok := m[t]; ok {
		return v
	}
	v := b.tcx.NeedsDrop(b.typingEnv, t)
	if m == nil {
		m = make(map[*ty.Ty]bool)
		b.s.needDrop = m
	}
	m[t] = v
	return v
}

func (b *Builder) isCopy(t *ty.Ty) bool { return b.tcx.IsCopyModuloRegions(b.typingEnv, t) }

// primitiveSize returns the size in bytes of an integer, float, bool or
// char type (rustc Ty::primitive_size).
func primitiveSize(t *ty.Ty) uint {
	switch t.Kind() {
	case ty.Bool:
		return 1
	case ty.Char:
		return 4
	case ty.Int:
		return intBits(t.IntTy().BitWidth()) / 8
	case ty.Uint:
		return intBits(t.UintTy().BitWidth()) / 8
	case ty.Float:
		switch t.FloatTy() {
		case ty.F16:
			return 2
		case ty.F32:
			return 4
		case ty.F64:
			return 8
		}
		return 16
	}
	base.Bugf("mirbuild: primitive_size of %v", t)
	return 0
}

// intBits maps the pointer-sized width 0 to 64 bits.
func intBits(w uint) uint {
	if w == 0 {
		return 64
	}
	return w
}
