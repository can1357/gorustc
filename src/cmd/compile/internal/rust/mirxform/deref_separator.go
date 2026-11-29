package mirxform

import (
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/mirutil"
)

// passDerefer splits places so that a Deref only appears as their first
// projection, introducing deref temporaries (port of
// rustc_mir_transform/src/deref_separator.rs).
var passDerefer = &pass{name: "Derefer", run: func(tcx *middle.Ctxt, body *mir.Body) { derefFinder(tcx, body, true) }}

type derefChecker struct {
	mir.MutVisitorBase
	tcx              *middle.Ctxt
	patch            *mir.MirPatch
	decls            []mir.LocalDecl
	addDerefMetadata bool
}

func (c *derefChecker) VisitPlace(place *mir.Place, ctx mir.PlaceContext, loc mir.Location) {
	elems := place.Projection.Slice()
	if len(elems) == 0 || ctx == mir.CtxVarDebugInfo {
		return
	}
	lastDeref := -1
	for i, e := range elems {
		if e.Kind == mir.ProjDeref {
			lastDeref = i
		}
	}
	if lastDeref < 1 {
		return
	}
	placeLocal := place.Local
	lastLen := 0
	orig := *place
	for idx, e := range elems {
		if idx == 0 || e.Kind != mir.ProjDeref {
			continue
		}
		pref := mir.PlaceRef{Local: orig.Local, Projection: elems[:idx]}
		t := mirutil.PlaceRefTyOf(c.tcx, c.decls, pref).Ty
		info := mir.LocalInfo{}
		if c.addDerefMetadata {
			info.Kind = mir.LocalDerefTemp
		}
		temp := c.patch.NewLocalWithInfo(t, c.decls[orig.Local].SourceInfo.Span, info)
		// The temp covers p_ref's projections not yet covered.
		derefPlace := mir.NewPlace(placeLocal, elems[lastLen:idx]...)
		var rv mir.Rvalue
		if c.addDerefMetadata {
			rv = &mir.CopyForDeref{Place: derefPlace}
		} else {
			rv = &mir.Use{Operand: mir.CopyOf(derefPlace), NoRetag: true}
		}
		c.patch.AddAssign(loc, mir.PlaceFromLocal(temp), rv)
		placeLocal = temp
		lastLen = idx
		if idx == lastDeref {
			*place = mir.NewPlace(temp, elems[idx:]...)
		}
	}
}

// derefFinder rewrites body so derefs only appear as the first place
// projection; addDerefMetadata marks the temporaries as deref temps
// assigned with CopyForDeref (rustc deref_finder).
func derefFinder(tcx *middle.Ctxt, body *mir.Body, addDerefMetadata bool) {
	c := &derefChecker{tcx: tcx, patch: mir.NewMirPatch(body), decls: body.LocalDecls, addDerefMetadata: addDerefMetadata}
	for bb := range body.BasicBlocks.Len() {
		mir.WalkBasicBlockMut(c, body, mir.BasicBlock(bb))
	}
	c.patch.Apply(body)
}
