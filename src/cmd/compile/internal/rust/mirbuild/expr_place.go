package mirbuild

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/thir"
	"cmd/compile/internal/rust/ty"
)

// placeBase is the outermost place of a placeBuilder: a local, or an upvar
// of the closure being built whose capture is not known until enough
// projections are applied (rustc PlaceBase).
type placeBase struct {
	upvar        bool
	local        mir.Local
	varHirId     thir.LocalVarId
	closureDefId base.DefId
}

// placeBuilder builds a place projection by projection (rustc
// PlaceBuilder). Methods return new builders; projections are interned
// lists, so extending a builder allocates nothing once the list exists.
type placeBuilder struct {
	base       placeBase
	projection mir.Projection
}

func placeBuilderFromLocal(l mir.Local) placeBuilder {
	return placeBuilder{base: placeBase{local: l}}
}

func placeBuilderFromPlace(p mir.Place) placeBuilder {
	return placeBuilder{base: placeBase{local: p.Local}, projection: p.Projection}
}

func (p placeBuilder) Base() placeBase { return p.base }

func (p placeBuilder) project(e mir.PlaceElem) placeBuilder { return p.cloneProject(e) }

func (p placeBuilder) cloneProject(e mir.PlaceElem) placeBuilder {
	return placeBuilder{base: p.base, projection: p.projection.Append(e)}
}

func (p placeBuilder) field(f mir.FieldIdx, t *ty.Ty) placeBuilder {
	return p.project(mir.FieldElem(f, t))
}

func (p placeBuilder) deref() placeBuilder { return p.project(mir.DerefElem) }

func (p placeBuilder) downcast(adt *ty.AdtDef, v mir.VariantIdx) placeBuilder {
	return p.project(mir.DowncastElem(adt.Variant(int(v)).Name, v))
}

func (p placeBuilder) index(l mir.Local) placeBuilder { return p.project(mir.IndexElem(l)) }

func (p placeBuilder) toPlace(b *Builder) mir.Place {
	pl, ok := p.tryToPlace(b)
	if !ok {
		base.Bugf("mirbuild: could not resolve upvar %v + %v", p.base.varHirId, p.projection.Slice())
	}
	return pl
}

func (p placeBuilder) tryToPlace(b *Builder) (mir.Place, bool) {
	r := p
	if res, ok := p.resolveUpvar(b); ok {
		r = res
	}
	if r.base.upvar {
		return mir.Place{}, false
	}
	return mir.Place{Local: r.base.local, Projection: r.projection}, true
}

// resolveUpvar resolves an upvar-based builder to the capture field it
// goes through (rustc resolve_upvar); false if p is not an upvar or the
// place is not captured.
func (p placeBuilder) resolveUpvar(b *Builder) (placeBuilder, bool) {
	if !p.base.upvar {
		return placeBuilder{}, false
	}
	return toUpvarsResolvedPlaceBuilder(b, p.base.varHirId, p.projection.Slice())
}

// convertToHirProjectionsAndTruncateForCapture is rustc's function of the
// same name.
func convertToHirProjectionsAndTruncateForCapture(projs []mir.PlaceElem) []ty.HirProjectionKind {
	var out []ty.HirProjectionKind
	variant, hasVariant := 0, false
loop:
	for _, e := range projs {
		var k ty.HirProjectionKind
		switch e.Kind {
		case mir.ProjDeref:
			k = ty.HirProjectionKind{Tag: ty.ProjDeref}
		case mir.ProjPhantomDeref:
			continue
		case mir.ProjField:
			v := 0
			if hasVariant {
				v = variant
			}
			k = ty.FieldProjection(int(e.Index), v)
		case mir.ProjDowncast:
			variant, hasVariant = int(e.Index), true
			continue
		case mir.ProjUnwrapUnsafeBinder:
			k = ty.HirProjectionKind{Tag: ty.ProjUnwrapUnsafeBinder}
		case mir.ProjOpaqueCast:
			continue
		default:
			break loop
		}
		hasVariant = false
		out = append(out, k)
	}
	return out
}

func toUpvarsResolvedPlaceBuilder(b *Builder, varHirId thir.LocalVarId, projection []mir.PlaceElem) (placeBuilder, bool) {
	hirProjs := convertToHirProjectionsAndTruncateForCapture(projection)
	idx := -1
	for i := range b.upvars {
		c := &b.upvars[i]
		if c.varLocalId != varHirId.HirId.Local {
			continue
		}
		cps := c.capturedPlace.Place.Projections
		if len(cps) > len(hirProjs) {
			continue
		}
		match := true
		for j := range cps {
			if cps[j].Kind != hirProjs[j] {
				match = false
				break
			}
		}
		if match {
			idx = i
			break
		}
	}
	if idx < 0 {
		return placeBuilder{}, false
	}
	c := &b.upvars[idx]
	r := placeBuilderFromPlace(c.usePlace)
	r.projection = r.projection.Append(stripPrefix(c.capturedPlace.Place.BaseTy, projection, c.capturedPlace.Place.Projections)...)
	return r, true
}

// stripPrefix returns the projections remaining after the captured
// prefix (rustc strip_prefix).
func stripPrefix(baseTy *ty.Ty, projections []mir.PlaceElem, prefix []ty.HirProjection) []mir.PlaceElem {
	var it []mir.PlaceElem
	for _, e := range projections {
		if e.Kind != mir.ProjOpaqueCast {
			it = append(it, e)
		}
	}
	next := func(k mir.ProjectionKind) {
		if len(it) == 0 || it[0].Kind != k {
			base.Bugf("mirbuild: strip_prefix: expected projection kind %d", k)
		}
		it = it[1:]
	}
	for _, p := range prefix {
		switch p.Kind.Tag {
		case ty.ProjDeref:
			next(mir.ProjDeref)
		case ty.ProjField:
			if baseTy.IsEnum() {
				next(mir.ProjDowncast)
			}
			next(mir.ProjField)
		case ty.ProjOpaqueCast:
			next(mir.ProjOpaqueCast)
		case ty.ProjUnwrapUnsafeBinder:
			next(mir.ProjUnwrapUnsafeBinder)
		default:
			base.Bugf("mirbuild: unexpected projection kind %v", p.Kind)
		}
		baseTy = p.Ty
	}
	return it
}

func (b *Builder) asPlace(block mir.BasicBlock, e thir.ExprId) (mir.BasicBlock, mir.Place) {
	block, pb := b.asPlaceBuilder(block, e)
	return block, pb.toPlace(b)
}

func (b *Builder) asPlaceBuilder(block mir.BasicBlock, e thir.ExprId) (mir.BasicBlock, placeBuilder) {
	return b.exprAsPlace(block, e, ty.Mut, nil)
}

func (b *Builder) asReadOnlyPlace(block mir.BasicBlock, e thir.ExprId) (mir.BasicBlock, mir.Place) {
	block, pb := b.exprAsPlace(block, e, ty.Immut, nil)
	return block, pb.toPlace(b)
}

// exprAsPlace is rustc's expr_as_place. fakeBorrowTemps is nil outside an
// index expression.
func (b *Builder) exprAsPlace(block mir.BasicBlock, e thir.ExprId, m ty.Mutability, fakeBorrowTemps *[]mir.Local) (mir.BasicBlock, placeBuilder) {
	expr := b.thir.Expr(e)
	si := b.sourceInfo(expr.Span)
	switch k := expr.Kind.(type) {
	case *thir.ExprScope:
		var pb placeBuilder
		block = b.inScope(k.RegionScope, si, explicitLint(k.HirId), func() mir.BasicBlock {
			var bb mir.BasicBlock
			bb, pb = b.exprAsPlace(block, k.Value, m, fakeBorrowTemps)
			return bb
		})
		return block, pb
	case *thir.ExprField:
		lhs := b.thir.Expr(k.Lhs)
		block, pb := b.exprAsPlace(block, k.Lhs, m, fakeBorrowTemps)
		if lhs.Ty.Kind() == ty.Adt && lhs.Ty.AdtDef().IsEnum() {
			pb = pb.downcast(lhs.Ty.AdtDef(), mir.VariantIdx(k.VariantIndex))
		}
		return block, pb.field(mir.FieldIdx(k.Name), expr.Ty)
	case *thir.ExprDeref:
		block, pb := b.exprAsPlace(block, k.Arg, m, fakeBorrowTemps)
		return block, pb.deref()
	case *thir.ExprIndex:
		return b.lowerIndexExpression(block, k.Lhs, k.Index, m, fakeBorrowTemps, expr.Span, si)
	case *thir.ExprUpvarRef:
		return block, placeBuilder{base: placeBase{upvar: true, varHirId: k.VarHirId, closureDefId: k.ClosureDefId}}
	case *thir.ExprVarRef:
		if b.isBoundVarInGuard(k.Id) {
			return block, placeBuilderFromLocal(b.varLocalId(k.Id, refWithinGuard)).deref()
		}
		return block, placeBuilderFromLocal(b.varLocalId(k.Id, outsideGuard))
	case *thir.ExprPlaceTypeAscription:
		return b.exprAsPlace(block, k.Source, m, fakeBorrowTemps)
	case *thir.ExprValueTypeAscription:
		var tmp mir.Local
		block, tmp = b.asTemp(block, b.temporaryScope(k.Source), k.Source, m)
		return block, placeBuilderFromLocal(tmp)
	case *thir.ExprPlaceUnwrapUnsafeBinder:
		block, pb := b.exprAsPlace(block, k.Source, m, fakeBorrowTemps)
		return block, pb.project(mir.UnwrapUnsafeBinderElem(expr.Ty))
	case *thir.ExprValueUnwrapUnsafeBinder:
		var tmp mir.Local
		block, tmp = b.asTemp(block, b.temporaryScope(k.Source), k.Source, m)
		return block, placeBuilderFromLocal(tmp).project(mir.UnwrapUnsafeBinderElem(expr.Ty))
	}
	var tmp mir.Local
	block, tmp = b.asTemp(block, b.temporaryScope(e), e, m)
	return block, placeBuilderFromLocal(tmp)
}

// lowerIndexExpression lowers `base[index]` with a bounds check (rustc
// lower_index_expression). Fake borrows are borrowck-only: their
// temporaries are still allocated, but not assigned or read.
func (b *Builder) lowerIndexExpression(block mir.BasicBlock, baseE, index thir.ExprId, m ty.Mutability, fakeBorrowTemps *[]mir.Local, span base.Span, si mir.SourceInfo) (mir.BasicBlock, placeBuilder) {
	var own []mir.Local
	isOutermost := fakeBorrowTemps == nil
	if isOutermost {
		fakeBorrowTemps = &own
	}
	block, basePlace := b.exprAsPlace(block, baseE, m, fakeBorrowTemps)
	var idx mir.Local
	block, idx = b.asTemp(block, b.temporaryScope(index), index, ty.Immut)
	block = b.boundsCheck(block, basePlace, idx, span, si)
	if !isOutermost {
		b.addFakeBorrowsOfBase(basePlace.toPlace(b), fakeBorrowTemps, span)
	}
	return block, basePlace.index(idx)
}

// lenOfSliceOrArray returns the length of an array or slice place (rustc
// len_of_slice_or_array; the array case's FakeRead is not emitted).
func (b *Builder) lenOfSliceOrArray(block mir.BasicBlock, place mir.Place, span base.Span, si mir.SourceInfo) mir.Operand {
	pt := b.placeTy(place)
	switch pt.Kind() {
	case ty.Array:
		return mir.ConstantOf(b.cfg.a.consts.put(mir.ConstOperand{Span: span, Const: mir.TyConstOf(ty.Types.Usize, pt.ArrayLen())}))
	case ty.Slice:
		var ptrOrRef mir.Operand
		s := place.Projection.Slice()
		if len(s) == 1 && s[0].Kind == mir.ProjDeref && middle.IsTriviallyPureCloneCopy(b.localDecls[place.Local].Ty) {
			ptrOrRef = mir.CopyOf(mir.PlaceFromLocal(place.Local))
		} else {
			slicePtr := b.temp(ty.NewPtr(pt, ty.Immut), span)
			b.cfg.pushAssign(block, si, slicePtr, b.cfg.a.rawPtrs.put(mir.RawPtr{Kind: mir.RawPtrFakeForPtrMetadata, Place: place}))
			ptrOrRef = mir.MoveOf(slicePtr)
		}
		l := b.temp(ty.Types.Usize, span)
		b.cfg.pushAssign(block, si, l, b.cfg.a.unOps.put(mir.UnaryOp{Op: mir.UnPtrMetadata, Operand: ptrOrRef}))
		return mir.MoveOf(l)
	}
	base.Bugf("mirbuild: len called on place of type %v", pt)
	return mir.Operand{}
}

func (b *Builder) boundsCheck(block mir.BasicBlock, slice placeBuilder, index mir.Local, span base.Span, si mir.SourceInfo) mir.BasicBlock {
	place := slice.toPlace(b)
	l := b.lenOfSliceOrArray(block, place, span, si)
	lt := b.temp(ty.Types.Bool, span)
	b.cfg.pushAssign(block, si, lt, b.cfg.a.binOps.put(mir.BinaryOp{Op: mir.BinLt, Lhs: mir.CopyOf(mir.PlaceFromLocal(index)), Rhs: l.ToCopy()}))
	msg := b.cfg.a.assertMsgs.put(mir.AssertKind{Kind: mir.AssertBoundsCheck, A: l, B: mir.CopyOf(mir.PlaceFromLocal(index))})
	return b.assert(block, mir.MoveOf(lt), true, msg, span)
}

// addFakeBorrowsOfBase allocates the fake-borrow temporaries rustc creates
// for nested slice indexing (the borrows themselves are borrowck-only).
func (b *Builder) addFakeBorrowsOfBase(basePlace mir.Place, temps *[]mir.Local, span base.Span) {
	if b.placeTy(basePlace).Kind() != ty.Slice {
		return
	}
	s := basePlace.Projection.Slice()
	for i := len(s) - 1; i >= 0; i-- {
		prefix := mir.NewPlace(basePlace.Local, s[:i]...)
		switch s[i].Kind {
		case mir.ProjDeref:
			t := ty.NewRef(b.placeTy(prefix), ty.Immut)
			*temps = append(*temps, b.pushLocal(mir.NewLocalDecl(t, span)))
		case mir.ProjIndex:
			if b.placeTy(prefix).Kind() == ty.Slice {
				return
			}
		}
	}
}
