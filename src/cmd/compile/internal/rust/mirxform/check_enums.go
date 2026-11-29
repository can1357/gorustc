package mirxform

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/layout"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/mirutil"
	"cmd/compile/internal/rust/ty"
)

// passCheckEnums inserts checks that values transmuted to enums have a
// valid discriminant; with UB checks enabled this is part of their
// semantics (rustc check_enums.rs CheckEnums).
var passCheckEnums = &pass{name: "CheckEnums", run: checkEnums, policy: func(c *passCtx) bool { return c.ubChecks() }}

// enumCheckKind is the variant of an [enumCheck].
type enumCheckKind uint8

const (
	// enumCheckUninhabited: an uninhabited enum built from an inhabited
	// value.
	enumCheckUninhabited enumCheckKind = iota
	// enumCheckDirect: an enum without niche, whose valid discriminants
	// are validDiscrs.
	enumCheckDirect
	// enumCheckWithNiche: an enum with a niche tag at offset whose valid
	// values are validRange.
	enumCheckWithNiche
)

// enumCheck is one check to insert (rustc EnumCheckType).
type enumCheck struct {
	kind     enumCheckKind
	sourceOp mir.Operand
	// discrTy / discrSize: the tag's integer type and size.
	discrTy     *ty.Ty
	discrSize   layout.Size
	opSize      layout.Size
	validDiscrs []base.Uint128
	offset      layout.Size
	validRange  layout.WrappingRange
}

func checkEnums(tcx *middle.Ctxt, body *mir.Body) {
	// The checks panic: without a panic implementation, inserting them
	// could make valid code fail to compile.
	if _, ok := tcx.LangItem(middle.LangItemPanicImpl); !ok {
		return
	}
	env := bodyTypingEnv(tcx, body)
	blocks := body.BasicBlocks.Mut()
	// Iterate backwards: insertions only move locations already handled.
	for b := len(blocks) - 1; b >= 0; b-- {
		block := mir.BasicBlock(b)
		for si := len(blocks[b].Statements) - 1; si >= 0; si-- {
			loc := mir.Location{Block: block, StatementIndex: si}
			s := &blocks[b].Statements[si]
			sourceInfo := s.SourceInfo
			f := &enumFinder{tcx: tcx, decls: body.LocalDecls, env: env}
			mir.WalkStatement(f, s, loc)
			for _, c := range f.enums {
				var newBlock mir.BasicBlock
				blocks, newBlock = splitBlock(blocks, loc)
				switch {
				case (c.kind == enumCheckDirect || c.kind == enumCheckWithNiche) && c.opSize == 0:
					// A ZST is never a valid discriminant of an inhabited
					// enum; typeck rejects that.
					base.Bugf("CheckEnums: enum discriminant built from a zero-sized type")
				case c.kind == enumCheckDirect:
					blocks = insertDirectEnumCheck(tcx, &body.LocalDecls, blocks, block, c, sourceInfo, newBlock)
				case c.kind == enumCheckUninhabited:
					insertUninhabitedEnumCheck(&body.LocalDecls, &blocks[b], sourceInfo, newBlock)
				default:
					insertNicheCheck(tcx, &body.LocalDecls, &blocks[b], c, sourceInfo, newBlock)
				}
			}
		}
	}
	body.BasicBlocks.SetBlocks(blocks)
}

// enumFinder finds transmutes to enums and decides which checks they
// need (rustc EnumFinder).
type enumFinder struct {
	mir.VisitorBase
	tcx   *middle.Ctxt
	decls []mir.LocalDecl
	env   ty.TypingEnv
	enums []enumCheck
}

// primitiveIntTy is rustc Primitive::to_int_ty.
func primitiveIntTy(p layout.Primitive) *ty.Ty {
	switch p.Kind {
	case layout.PrimInt:
		if p.Signed {
			return ty.NewInt([...]ty.IntTy{ty.I8, ty.I16, ty.I32, ty.I64, ty.I128}[p.Int])
		}
		return ty.NewUint([...]ty.UintTy{ty.U8, ty.U16, ty.U32, ty.U64, ty.U128}[p.Int])
	case layout.PrimPointer:
		// The pointer-sized integer, unsigned.
		return ty.Types.U64
	}
	base.Bugf("CheckEnums: float tag %v", p)
	return nil
}

func (f *enumFinder) VisitRvalue(rv mir.Rvalue, _ mir.Location) {
	cast, ok := rv.(*mir.Cast)
	if !ok || cast.Kind.Kind != mir.CastTransmute || !cast.Ty.IsEnum() {
		return
	}
	adt := cast.Ty.AdtDef()
	enumLayout, err := f.tcx.LayoutOf(f.env, cast.Ty)
	if err != nil {
		return
	}
	opLayout, err := f.tcx.LayoutOf(f.env, mirutil.OperandTy(f.tcx, f.decls, &cast.Operand))
	if err != nil {
		return
	}
	v := &enumLayout.Variants
	switch {
	case v.Kind == layout.VariantsEmpty:
		if opLayout.Uninhabited {
			return
		}
		// Building an uninhabited enum from an inhabited value is
		// always UB.
		f.enums = append(f.enums, enumCheck{kind: enumCheckUninhabited})
	case v.Kind == layout.VariantsSingle:
		// Single-variant enums are always fine.
	case v.Tag.Union:
		return
	case v.TagEncoding.Kind == layout.TagDirect:
		var valid []base.Uint128
		for _, d := range mirutil.EnumDiscriminants(f.tcx, adt) {
			valid = append(valid, d.Val)
		}
		f.enums = append(f.enums, enumCheck{
			kind: enumCheckDirect, sourceOp: mir.CloneOperand(cast.Operand.ToCopy()),
			discrTy: primitiveIntTy(v.Tag.Value), discrSize: v.Tag.Value.Size(),
			opSize: opLayout.Size, validDiscrs: valid,
		})
	default:
		f.enums = append(f.enums, enumCheck{
			kind: enumCheckWithNiche, sourceOp: mir.CloneOperand(cast.Operand.ToCopy()),
			discrTy: primitiveIntTy(v.Tag.Value), discrSize: v.Tag.Value.Size(),
			opSize: opLayout.Size, offset: enumLayout.Fields.Offset(v.TagField), validRange: v.Tag.ValidRange,
		})
	}
}

// u128Const returns the u128 constant v at si.
func u128Const(v base.Uint128, si mir.SourceInfo) mir.Operand {
	return mir.ConstantOf(&mir.ConstOperand{Span: si.Span, Const: mir.ScalarConst(mir.ScalarFromUint(v, 16), ty.Types.U128)})
}

// insertDiscrCastToU128 appends to d the statements reading the
// discriminant (at offset, if the operand is wider) of c's operand as a
// u128, and returns the place holding it (rustc
// insert_discr_cast_to_u128).
func insertDiscrCastToU128(tcx *middle.Ctxt, decls *[]mir.LocalDecl, d *mir.BasicBlockData, c *enumCheck, offset layout.Size, si mir.SourceInfo) mir.Place {
	var castKind mir.CastKindTag
	var bits mir.Operand
	if c.discrSize < c.opSize {
		// View the operand as [MaybeUninit<u8>; N] and take the bytes of
		// the discriminant.
		mu := tcx.NewGenericAdt(middle.LangItemMaybeUninit, ty.Types.U8)
		muArrayTy := ty.NewArrayUsize(mu, uint64(c.opSize))
		muArray := pushDecl(decls, muArrayTy, si)
		d.Statements = append(d.Statements, mir.NewAssign(si, muArray, &mir.Cast{Kind: mir.SimpleCast(mir.CastTransmute), Operand: c.sourceOp, Ty: muArrayTy}))
		smaller := muArray.ProjectDeeper(mir.SubsliceElem(uint64(offset), uint64(offset+c.discrSize), false))
		castKind, bits = mir.CastTransmute, mir.CopyOf(smaller)
	} else {
		var intTy *ty.Ty
		switch c.opSize {
		case 1:
			intTy = ty.Types.U8
		case 2:
			intTy = ty.Types.U16
		case 4:
			intTy = ty.Types.U32
		case 8:
			intTy = ty.Types.U64
		case 16:
			intTy = ty.Types.U128
		default:
			base.Bugf("CheckEnums: discriminant with invalid size, has %d bytes", c.opSize)
		}
		opAsInt := pushDecl(decls, intTy, si)
		d.Statements = append(d.Statements, mir.NewAssign(si, opAsInt, &mir.Cast{Kind: mir.SimpleCast(mir.CastTransmute), Operand: c.sourceOp, Ty: intTy}))
		castKind, bits = mir.CastIntToInt, mir.CopyOf(opAsInt)
	}
	// Cast to the discriminant's integer type, then to u128.
	inDiscrTy := pushDecl(decls, c.discrTy, si)
	d.Statements = append(d.Statements, mir.NewAssign(si, inDiscrTy, &mir.Cast{Kind: mir.SimpleCast(castKind), Operand: bits, Ty: c.discrTy}))
	discr := pushDecl(decls, ty.Types.U128, si)
	d.Statements = append(d.Statements, mir.NewAssign(si, discr, &mir.Cast{Kind: mir.SimpleCast(mir.CastIntToInt), Operand: mir.CopyOf(inDiscrTy), Ty: ty.Types.U128}))
	return discr
}

// insertDirectEnumCheck switches on the masked discriminant to newBlock
// for valid values and to a new failing assert block otherwise (rustc
// insert_direct_enum_check).
func insertDirectEnumCheck(tcx *middle.Ctxt, decls *[]mir.LocalDecl, blocks []mir.BasicBlockData, current mir.BasicBlock, c enumCheck, si mir.SourceInfo, newBlock mir.BasicBlock) []mir.BasicBlockData {
	blocks = append(blocks, mir.BasicBlockData{})
	invalid := mir.BasicBlock(len(blocks) - 1)
	d := &blocks[current]
	discr := insertDiscrCastToU128(tcx, decls, d, &c, 0, si)

	// Mask out the bits of the discriminant type.
	masked := pushDecl(decls, ty.Types.U128, si)
	d.Statements = append(d.Statements, mir.NewAssign(si, masked, &mir.BinaryOp{Op: mir.BinBitAnd, Lhs: mir.CopyOf(discr), Rhs: u128Const(c.discrSize.UnsignedIntMax(), si)}))

	values := make([]base.Uint128, len(c.validDiscrs))
	targets := make([]mir.BasicBlock, len(c.validDiscrs))
	for i, v := range c.validDiscrs {
		values[i], targets[i] = c.discrSize.Truncate(v), newBlock
	}
	d.Terminator = &mir.Terminator{SourceInfo: si, Kind: &mir.SwitchInt{Discr: mir.CopyOf(masked), Targets: mir.NewSwitchTargets(values, targets, invalid)}}

	// Panic on an invalid discriminant; the panic function is nounwind.
	blocks[invalid].Terminator = &mir.Terminator{SourceInfo: si, Kind: &mir.Assert{
		Cond:     mir.ConstantOf(&mir.ConstOperand{Span: si.Span, Const: mir.BoolConst(false)}),
		Expected: true,
		Target:   newBlock,
		Msg:      &mir.AssertKind{Kind: mir.AssertInvalidEnumConstruction, A: mir.CopyOf(masked)},
		Unwind:   mir.UnwindActionUnreachable,
	}}
	return blocks
}

// insertUninhabitedEnumCheck asserts false (rustc
// insert_uninhabited_enum_check).
func insertUninhabitedEnumCheck(decls *[]mir.LocalDecl, d *mir.BasicBlockData, si mir.SourceInfo, newBlock mir.BasicBlock) {
	isOk := pushDecl(decls, ty.Types.Bool, si)
	d.Statements = append(d.Statements, mir.NewAssign(si, isOk, &mir.Use{Operand: mir.ConstantOf(&mir.ConstOperand{Span: si.Span, Const: mir.BoolConst(false)})}))
	d.Terminator = &mir.Terminator{SourceInfo: si, Kind: &mir.Assert{
		Cond:     mir.CopyOf(isOk),
		Expected: true,
		Target:   newBlock,
		Msg:      &mir.AssertKind{Kind: mir.AssertInvalidEnumConstruction, A: u128Const(base.Uint128{}, si)},
		Unwind:   mir.UnwindActionUnreachable,
	}}
}

// insertNicheCheck asserts that the tag is in the niche's valid range
// (rustc insert_niche_check).
func insertNicheCheck(tcx *middle.Ctxt, decls *[]mir.LocalDecl, d *mir.BasicBlockData, c enumCheck, si mir.SourceInfo, newBlock mir.BasicBlock) {
	discr := insertDiscrCastToU128(tcx, decls, d, &c, c.offset, si)
	start := u128Const(c.validRange.Start, si)
	endStartDiff := u128Const(c.validRange.End.Sub(c.validRange.Start), si)

	diff := pushDecl(decls, ty.Types.U128, si)
	d.Statements = append(d.Statements, mir.NewAssign(si, diff, &mir.BinaryOp{Op: mir.BinSub, Lhs: mir.CopyOf(discr), Rhs: start}))
	// The range wraps around: compare the distance from its start.
	isOk := pushDecl(decls, ty.Types.Bool, si)
	d.Statements = append(d.Statements, mir.NewAssign(si, isOk, &mir.BinaryOp{Op: mir.BinLe, Lhs: mir.CopyOf(diff), Rhs: endStartDiff}))

	d.Terminator = &mir.Terminator{SourceInfo: si, Kind: &mir.Assert{
		Cond:     mir.CopyOf(isOk),
		Expected: true,
		Target:   newBlock,
		Msg:      &mir.AssertKind{Kind: mir.AssertInvalidEnumConstruction, A: mir.CopyOf(discr)},
		Unwind:   mir.UnwindActionUnreachable,
	}}
}
