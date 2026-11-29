package mirxform

import (
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/mirutil"
	"cmd/compile/internal/rust/ty"
)

// passAddMovesForPackedDrops moves values dropped inside a packed struct
// to an aligned temporary before dropping them (port of
// rustc_mir_transform/src/add_moves_for_packed_drops.rs):
//
//	StorageLive(tmp); tmp = move foo.data; drop(tmp) -> next
//	next: StorageDead(tmp)
var passAddMovesForPackedDrops = &pass{name: "AddMovesForPackedDrops", run: runAddMovesForPackedDrops}

func runAddMovesForPackedDrops(tcx *middle.Ctxt, body *mir.Body) {
	patch := mir.NewMirPatch(body)
	// Used during the analysis-to-runtime transition: the typing mode is
	// set explicitly.
	env := tcx.TypingEnvPostAnalysis(body.Source.DefId())
	for i, bd := range body.BasicBlocks.All() {
		term := bd.Term()
		d, ok := term.Kind.(*mir.Drop)
		if !ok {
			continue
		}
		if _, _, unaligned := placeUnalignment(tcx, body.LocalDecls, env, d.Place); !unaligned {
			continue
		}
		loc := mir.Location{Block: mir.BasicBlock(i), StatementIndex: len(bd.Statements)}
		si := term.SourceInfo
		temp := patch.NewTemp(mirutil.PlaceTyOf(tcx, body.LocalDecls, d.Place).Ty, si.Span)
		deadBlock := patch.NewBlock(mir.BasicBlockData{
			Statements: []mir.Statement{mir.NewStorageDead(si, temp)},
			Terminator: &mir.Terminator{SourceInfo: si, Kind: &mir.Goto{Target: d.Target}},
			IsCleanup:  bd.IsCleanup,
		})
		patch.AddStatement(loc, mir.Statement{Kind: mir.StmtStorageLive, Local: temp})
		patch.AddAssign(loc, mir.PlaceFromLocal(temp), &mir.Use{Operand: mir.MoveOf(d.Place)})
		patch.PatchTerminator(loc.Block, &mir.Drop{Place: mir.PlaceFromLocal(temp), Target: deadBlock, Unwind: d.Unwind, Replace: d.Replace, Drop: d.Drop})
	}
	patch.Apply(body)
}

// placeUnalignment reports whether place may be less aligned than its
// type requires because it is inside a packed type, returning the ADT and
// packed alignment (bytes) of its most packed projection (port of
// rustc_const_eval::util::place_unalignment).
func placeUnalignment(tcx *middle.Ctxt, decls []mir.LocalDecl, env ty.TypingEnv, place mir.Place) (*ty.AdtDef, uint64, bool) {
	adt, pack, ok := mostPackedProjection(tcx, decls, place)
	if !ok {
		return nil, 0, false
	}
	t := mirutil.PlaceTyOf(tcx, decls, place).Ty
	if l, err := tcx.LayoutOf(env, t); err == nil && l.Align.Bytes() <= pack {
		if l.IsSized() {
			return nil, 0, false
		}
		if k := tcx.StructTailForCodegen(t, env).Kind(); k == ty.Slice || k == ty.Str {
			return nil, 0, false
		}
	}
	// The layout is unknown or too aligned: conservatively unaligned.
	return adt, pack, true
}

// mostPackedProjection returns the ADT and pack of the projection of
// place, up to the last Deref, with the lowest pack.
func mostPackedProjection(tcx *middle.Ctxt, decls []mir.LocalDecl, place mir.Place) (*ty.AdtDef, uint64, bool) {
	elems := place.Projection.Slice()
	var best *ty.AdtDef
	var bestPack uint64
	for i := len(elems) - 1; i >= 0; i-- {
		if elems[i].Kind == mir.ProjDeref {
			break
		}
		bt := mirutil.PlaceRefTyOf(tcx, decls, mir.PlaceRef{Local: place.Local, Projection: elems[:i]}).Ty
		if bt.Kind() != ty.Adt {
			continue
		}
		adt := bt.AdtDef()
		if p := adt.Repr.Pack; p != 0 && (best == nil || p < bestPack) {
			best, bestPack = adt, p
		}
	}
	return best, bestPack, best != nil
}
