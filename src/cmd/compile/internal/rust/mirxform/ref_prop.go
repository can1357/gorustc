package mirxform

// Port of rustc_mir_transform/src/ref_prop.rs. Statement debuginfos are
// not modelled (see simplify.go), so the remapping of
// `StmtDebugInfo::AssignRef` locals is omitted.

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/dataflow"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/mirutil"
	"cmd/compile/internal/rust/ty"
)

// passReferencePropagation propagates references using the SSA analysis
// (rustc ReferencePropagation): with `_1 = &raw? mut? PLACE`, `*_1` is
// replaced by PLACE where PLACE is stable (an SSA pointer's deref with
// stable-offset projections, or a local with a single StorageLive), live
// (MaybeStorageDead), and, for mutable borrows, only if all occurrences of
// `*_1` (and of its copies) can be replaced.
var passReferencePropagation = &pass{name: "ReferencePropagation", run: referencePropagation, policy: mirOptLevelAtLeast(2)}

func referencePropagation(tcx *middle.Ctxt, body *mir.Body) {
	moveToCopyPointers(tcx, body)
	for propagateSsa(tcx, body) {
	}
}

// moveToCopyPointers turns every move of a pointer into a copy: the SSA
// analysis treats moves as reads, and pointers are passed by value anyway.
func moveToCopyPointers(tcx *middle.Ctxt, body *mir.Body) {
	v := &moveToCopyVisitor{tcx: tcx, decls: body.LocalDecls}
	for bb := range body.BasicBlocks.All() {
		mir.WalkBasicBlockMut(v, body, mir.BasicBlock(bb))
	}
}

type moveToCopyVisitor struct {
	mir.MutVisitorBase
	tcx   *middle.Ctxt
	decls []mir.LocalDecl
}

func (v *moveToCopyVisitor) VisitOperand(op *mir.Operand, loc mir.Location) {
	if op.Kind == mir.OpMove && mirutil.PlaceTyOf(v.tcx, v.decls, op.Place).Ty.IsAnyPtr() {
		op.Kind = mir.OpCopy
	}
	mir.SuperOperandMut(v, op, loc)
}

func propagateSsa(tcx *middle.Ctxt, body *mir.Body) bool {
	ssa := newSsaLocals(tcx, body, bodyTypingEnv(tcx, body))
	r := computeRefReplacement(tcx, body, ssa)
	mir.WalkBodyMutPreservesCfg(r, body)
	if r.anyReplacement {
		removeUnusedDefinitions(body)
	}
	return r.anyReplacement
}

// refValue is what a local is known to hold (rustc ref_prop::Value):
// unknown, or a pointer to place, subject to the uniqueness rule if
// needsUnique (mutable references and pointers).
type refValue struct {
	known       bool
	place       mir.Place
	needsUnique bool
}

// isMutablePtr reports whether t is `&mut T` or `*mut T` (rustc
// Ty::is_mutable_ptr).
func isMutablePtr(t *ty.Ty) bool {
	return (t.Kind() == ty.Ref || t.Kind() == ty.RawPtr) && t.Mutbl() == ty.Mut
}

// allStableOffset reports whether every projection has a stable offset.
func allStableOffset(elems []mir.PlaceElem) bool {
	for _, e := range elems {
		if !e.IsStableOffset() {
			return false
		}
	}
	return true
}

// refOptChecker decides whether a pointee may replace a deref at a
// location (rustc's can_perform_opt closure): a reborrow target is always
// fine (its storage markers are removed); a direct place must be live.
type refOptChecker struct {
	maybeDead       *dataflow.ResultsCursor[*dataflow.DenseBitSet[mir.Local]]
	storageToRemove *dataflow.DenseBitSet[mir.Local]
}

func (c *refOptChecker) canPerform(target mir.Place, loc mir.Location) bool {
	if target.IsIndirectFirstProjection() {
		c.storageToRemove.Insert(target.Local)
		return true
	}
	c.maybeDead.SeekAfterPrimaryEffect(loc)
	return !c.maybeDead.Get().Contains(target.Local)
}

type localLocation struct {
	local mir.Local
	loc   mir.Location
}

// computeRefReplacement computes the pointee of each local (rustc
// compute_replacement).
func computeRefReplacement(tcx *middle.Ctxt, body *mir.Body, ssa *ssaLocals) *refReplacer {
	n := len(body.LocalDecls)
	alwaysLive := dataflow.AlwaysStorageLiveLocals(body)
	storageLive := newStorageLiveLocals(body, alwaysLive)
	checker := &refOptChecker{
		maybeDead:       dataflow.NewMaybeStorageDead(alwaysLive).IterateToFixpoint(body).Cursor(body),
		storageToRemove: dataflow.NewDenseBitSet[mir.Local](n),
	}
	targets := make([]refValue, n)
	fullyReplaceable := fullyReplaceableLocals(ssa)

	// A place is a constant pointee if it is `(*l).stable` with l SSA, or
	// `l.stable` with l having a single StorageLive (the definition of the
	// pointer dominates its uses, hence the StorageLive dominates them
	// too unless the program has UB).
	isConstantPlace := func(p mir.Place) bool {
		elems := p.Projection.Slice()
		if len(elems) > 0 && elems[0].Kind == mir.ProjDeref {
			return ssa.isSsa(p.Local) && allStableOffset(elems[1:])
		}
		return storageLive.hasSingleStorage(p.Local) && allStableOffset(elems)
	}

	ssa.forEachAssignment(body, func(l mir.Local, rv mir.Rvalue, loc mir.Location) {
		if targets[l].known {
			base.Bugf("mirxform: ReferencePropagation visited %v twice", l)
		}
		t := body.LocalDecls[l].Ty
		if !t.IsAnyPtr() {
			return
		}
		needsUnique := isMutablePtr(t)
		if needsUnique && !fullyReplaceable.Contains(l) {
			return
		}
		var place mir.Place
		switch rv := rv.(type) {
		case *mir.Use:
			if !rv.Operand.IsPlace() {
				return
			}
			rhs, ok := rv.Operand.Place.AsLocal()
			if !ok || !ssa.isSsa(rhs) {
				return
			}
			// Only see through immutable pointers: mutable ones may not
			// be fully replaced.
			if target := targets[rhs]; !needsUnique && target.known {
				targets[l] = target
			} else {
				targets[l] = refValue{known: true, place: mir.PlaceFromLocal(rhs).Deref(), needsUnique: needsUnique}
			}
			return
		case *mir.Ref:
			place = rv.Place
		case *mir.RawPtr:
			place = rv.Place
		default:
			return
		}
		// Collapse reborrow chains through immutable pointers whose
		// pointee is live.
		if elems := place.Projection.Slice(); len(elems) > 0 && elems[0].Kind == mir.ProjDeref {
			if target := targets[place.Local]; target.known && !target.needsUnique && checker.canPerform(target.place, loc) {
				place = target.place.ProjectDeeper(elems[1:]...)
			}
		}
		if place.Local == l {
			base.Bugf("mirxform: ReferencePropagation: %v points to itself", l)
		}
		if isConstantPlace(place) {
			targets[l] = refValue{known: true, place: place, needsUnique: needsUnique}
		}
	})

	f := &refReplacementFinder{targets: targets, checker: checker, allowed: map[localLocation]struct{}{}}
	reachable := mir.ReachableBlocks(&body.BasicBlocks)
	for bb := range body.BasicBlocks.All() {
		if reachable[bb] {
			mir.WalkBasicBlock(f, body, mir.BasicBlock(bb))
		}
	}
	return &refReplacer{targets: f.targets, storageToRemove: checker.storageToRemove, allowed: f.allowed}
}

// refReplacementFinder records the (pointee local, location) pairs where
// a deref may be replaced and drops mutable pointers that cannot be
// replaced everywhere (rustc ReplacementFinder).
type refReplacementFinder struct {
	mir.VisitorBase
	targets []refValue
	checker *refOptChecker
	allowed map[localLocation]struct{}
}

func (f *refReplacementFinder) VisitPlace(place *mir.Place, ctx mir.PlaceContext, loc mir.Location) {
	if !ctx.IsUse() || !place.IsIndirectFirstProjection() {
		return
	}
	l := place.Local
	for {
		target := f.targets[l]
		if !target.known {
			return
		}
		perform := f.checker.canPerform(target.place, loc)
		switch {
		case target.place.IsIndirectFirstProjection():
			// A reborrow chain: allow it and look through it.
			if !perform {
				base.Bugf("mirxform: ReferencePropagation refused a reborrow")
			}
			f.allowed[localLocation{target.place.Local, loc}] = struct{}{}
			l = target.place.Local
			continue
		case perform:
			f.allowed[localLocation{target.place.Local, loc}] = struct{}{}
		case target.needsUnique:
			// Not fully replaceable: drop the mutable pointer.
			f.targets[l] = refValue{}
		}
		return
	}
}

// fullyReplaceableLocals returns the locals only used in `*_local` or
// non-use positions, uniformly over copy classes.
func fullyReplaceableLocals(ssa *ssaLocals) *dataflow.DenseBitSet[mir.Local] {
	r := dataflow.NewDenseBitSet[mir.Local](ssa.numLocals())
	for l := range ssa.numLocals() {
		if ssa.numDirectUses(mir.Local(l)) == 0 {
			r.Insert(mir.Local(l))
		}
	}
	ssa.meetCopyEquivalence(r)
	return r
}

// refReplacer replaces `*pattern` by its target (rustc ref_prop::Replacer).
type refReplacer struct {
	mir.MutVisitorBase
	targets         []refValue
	storageToRemove *dataflow.DenseBitSet[mir.Local]
	allowed         map[localLocation]struct{}
	anyReplacement  bool
}

func (r *refReplacer) VisitVarDebugInfo(d *mir.VarDebugInfo) {
	if d.Const == nil && d.Place.Projection.IsEmpty() {
		l := d.Place.Local
		// See through reborrows.
		for {
			t := r.targets[l]
			if !t.known {
				break
			}
			elems := t.place.Projection.Slice()
			if len(elems) != 1 || elems[0].Kind != mir.ProjDeref {
				break
			}
			l = t.place.Local
		}
		if l != d.Place.Local {
			d.Place.Local = l
			r.anyReplacement = true
		}
	}
	mir.SuperVarDebugInfoMut(r, d)
}

func (r *refReplacer) VisitPlace(place *mir.Place, ctx mir.PlaceContext, loc mir.Location) {
	for {
		elems := place.Projection.Slice()
		if len(elems) == 0 || elems[0].Kind != mir.ProjDeref {
			return
		}
		target := r.targets[place.Local]
		if !target.known {
			return
		}
		var perform bool
		switch {
		case ctx == mir.CtxVarDebugInfo:
			perform = true
			for _, e := range target.place.Projection.Slice() {
				if !e.CanUseInDebuginfo() {
					perform = false
					break
				}
			}
		case !ctx.IsUse():
			perform = true
		default:
			_, perform = r.allowed[localLocation{target.place.Local, loc}]
		}
		if !perform {
			return
		}
		*place = target.place.ProjectDeeper(elems[1:]...)
		r.anyReplacement = true
	}
}

func (r *refReplacer) VisitStatement(s *mir.Statement, loc mir.Location) {
	if (s.Kind == mir.StmtStorageLive || s.Kind == mir.StmtStorageDead) && r.storageToRemove.Contains(s.Local) {
		s.MakeNop()
	}
	// Assignments are kept: they may still be useful for debuginfo.
	mir.SuperStatementMut(r, s, loc)
}
