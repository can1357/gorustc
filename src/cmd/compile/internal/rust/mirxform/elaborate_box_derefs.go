package mirxform

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/mirutil"
	"cmd/compile/internal/rust/ty"
)

// passElaborateBoxDerefs turns derefs of a Box into derefs of the pointer
// inside it, since a Box is not a pointer (port of
// rustc_mir_transform/src/elaborate_box_derefs.rs).
var passElaborateBoxDerefs = &pass{name: "ElaborateBoxDerefs", run: runElaborateBoxDerefs}

type elaborateBoxDerefVisitor struct {
	mir.MutVisitorBase
	tcx   *middle.Ctxt
	decls []mir.LocalDecl
	patch *mir.MirPatch
}

func (v *elaborateBoxDerefVisitor) VisitPlace(place *mir.Place, ctx mir.PlaceContext, loc mir.Location) {
	baseTy := v.decls[place.Local].Ty
	// Derefer ensures that derefs are always the first projection.
	if place.IsIndirectFirstProjection() && baseTy.IsBox() {
		si := v.decls[place.Local].SourceInfo
		ptrTy := ty.NewImmPtr(baseTy.BoxedTy())
		ptrLocal := v.patch.NewTemp(ptrTy, si.Span)
		// Project to the first field (a BoxRaw) and transmute it.
		fieldPlace := mirutil.ProjectToField(v.tcx, v.decls, mir.PlaceFromLocal(place.Local), 0)
		v.patch.AddAssign(loc, mir.PlaceFromLocal(ptrLocal),
			&mir.Cast{Kind: mir.SimpleCast(mir.CastBoxDerefTransmute), Operand: mir.CopyOf(fieldPlace), Ty: ptrTy})
		place.Local = ptrLocal
	}
	mir.SuperPlaceMut(v, place, ctx, loc)
}

func runElaborateBoxDerefs(tcx *middle.Ctxt, body *mir.Body) {
	boxDef, ok := tcx.LangItem(middle.LangItemOwnedBox)
	if !ok {
		return
	}
	uniqueDid := tcx.AdtDef(boxDef).NonEnumVariant().Fields[0].Did
	uniqueTy := tcx.TypeOf(uniqueDid)
	if uniqueTy.Kind() != ty.Adt {
		base.Bugf("elaborate box derefs: expected Box to contain Unique")
	}
	uniqueDef := uniqueTy.AdtDef()
	nonnullTy := tcx.TypeOf(uniqueDef.NonEnumVariant().Fields[0].Did)
	if nonnullTy.Kind() != ty.Adt {
		base.Bugf("elaborate box derefs: expected Unique to contain NonNull")
	}
	nonnullDef := nonnullTy.AdtDef()

	v := &elaborateBoxDerefVisitor{tcx: tcx, decls: body.LocalDecls, patch: mir.NewMirPatch(body)}
	for bb := range body.BasicBlocks.Len() {
		mir.WalkBasicBlockMut(v, body, mir.BasicBlock(bb))
	}
	v.patch.Apply(body)

	for i := range body.VarDebugInfo {
		d := &body.VarDebugInfo[i]
		if d.Const != nil {
			continue
		}
		var newProj []mir.PlaceElem
		changed := false
		d.Place.IterProjections(func(b mir.Place, elem mir.PlaceElem) bool {
			baseTy := mirutil.PlaceTyOf(tcx, body.LocalDecls, b).Ty
			if elem.Kind == mir.ProjDeref && baseTy.IsBox() {
				if !changed {
					newProj = append(newProj, b.Projection.Slice()...)
					changed = true
				}
				pointee := baseTy.BoxedTy()
				args := ty.NewArgsFromTys(pointee)
				ptrTy := ty.NewImmPtr(pointee)
				patTy := ty.NewPat(ptrTy, ty.NotNullPattern)
				newProj = append(newProj,
					mir.FieldElem(0, ty.NewAdt(uniqueDef, args)),
					mir.FieldElem(0, ty.NewAdt(nonnullDef, args)),
					// Projecting into a pattern type is fine in debug info.
					mir.FieldElem(0, patTy),
					mir.FieldElem(0, ptrTy),
					mir.DerefElem)
			} else if changed {
				newProj = append(newProj, elem)
			}
			return true
		})
		if changed {
			d.Place.Projection = mir.NewProjection(newProj...)
		}
	}
}
