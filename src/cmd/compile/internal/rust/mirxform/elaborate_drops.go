package mirxform

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/dataflow"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/mirutil"
	"cmd/compile/internal/rust/ty"
)

// passElaborateDrops refines Drop terminators to run destructors only on
// initialized places, inserting drop flags where initialization is only
// known at run time (port of rustc_mir_transform/src/elaborate_drops.rs).
var passElaborateDrops = &pass{name: "ElaborateDrops", run: runElaborateDrops}

func runElaborateDrops(tcx *middle.Ctxt, body *mir.Body) {
	// Used during the analysis-to-runtime transition: the typing mode is
	// set explicitly.
	env := tcx.TypingEnvPostAnalysis(body.Source.DefId())
	md := dataflow.GatherMoves(body, tcx, func(t *ty.Ty) bool { return tcx.NeedsDrop(env, t) })

	inits := dataflow.NewMaybeInitializedPlaces(tcx, body, md).
		ExcludeInactiveInOtherwise().
		SkippingUnreachableUnwind().
		IterateToFixpoint().Cursor(body)
	deadUnwinds := computeDeadUnwinds(body, inits)
	uninits := dataflow.NewMaybeUninitializedPlaces(tcx, body, md).
		MarkInactiveVariantsAsUninit().
		SkippingUnreachableUnwind(deadUnwinds).
		IterateToFixpoint().Cursor(body)

	flags := make([]mir.Local, len(md.MovePaths))
	for i := range flags {
		flags[i] = mir.NoLocal
	}
	c := &elaborateDropsCtxt{
		tcxv:      tcx,
		bodyv:     body,
		md:        md,
		env:       env,
		inits:     inits,
		uninits:   uninits,
		dropFlags: flags,
		patchv:    mir.NewMirPatch(body),
	}
	c.elaborate().Apply(body)
}

// computeDeadUnwinds records drop terminators whose unwind edge is
// unreachable because they can't drop anything.
func computeDeadUnwinds(body *mir.Body, inits *dataflow.ResultsCursor[*dataflow.MaybeInitializedPlacesDomain]) *dataflow.DenseBitSet[mir.BasicBlock] {
	dead := dataflow.NewDenseBitSet[mir.BasicBlock](body.BasicBlocks.Len())
	a := inits.Analysis().(*dataflow.MaybeInitializedPlaces)
	for i, bd := range body.BasicBlocks.All() {
		d, ok := bd.Term().Kind.(*mir.Drop)
		if !ok || d.Unwind.Kind != mir.UnwindCleanup {
			continue
		}
		bb := mir.BasicBlock(i)
		inits.SeekBeforePrimaryEffect(body.TerminatorLoc(bb))
		if a.IsUnwindDead(d.Place, inits.Get()) {
			dead.Insert(bb)
		}
	}
	return dead
}

type elaborateDropsCtxt struct {
	tcxv      *middle.Ctxt
	bodyv     *mir.Body
	md        *dataflow.MoveData
	env       ty.TypingEnv
	inits     *dataflow.ResultsCursor[*dataflow.MaybeInitializedPlacesDomain]
	uninits   *dataflow.ResultsCursor[*dataflow.MaybeUninitializedPlacesDomain]
	dropFlags []mir.Local // by move path; NoLocal: none
	patchv    *mir.MirPatch
}

func (c *elaborateDropsCtxt) patch() *mir.MirPatch    { return c.patchv }
func (c *elaborateDropsCtxt) body() *mir.Body         { return c.bodyv }
func (c *elaborateDropsCtxt) tcx() *middle.Ctxt       { return c.tcxv }
func (c *elaborateDropsCtxt) typingEnv() ty.TypingEnv { return c.env }
func (c *elaborateDropsCtxt) allowAsyncDrops() bool   { return true }

func (c *elaborateDropsCtxt) seekBefore(loc mir.Location) {
	c.inits.SeekBeforePrimaryEffect(loc)
	c.uninits.SeekBeforePrimaryEffect(loc)
}

func (c *elaborateDropsCtxt) maybeInitUninit(path dataflow.MovePathIndex) (bool, bool) {
	return c.inits.Get().Contains(path), c.uninits.Get().Contains(path)
}

func (c *elaborateDropsCtxt) dropStyle(path dataflow.MovePathIndex, mode dropFlagMode) dropStyle {
	var maybeInit, maybeUninit, multipart bool
	if mode == dropFlagShallow {
		maybeInit, maybeUninit = c.maybeInitUninit(path)
	} else {
		children := 0
		dataflow.OnAllChildrenBits(c.md, path, func(child dataflow.MovePathIndex) {
			i, u := c.maybeInitUninit(child)
			maybeInit = maybeInit || i
			maybeUninit = maybeUninit || u
			children++
		})
		multipart = children != 1
	}
	switch {
	case !maybeInit:
		return dropStyleDead
	case !maybeUninit:
		return dropStyleStatic
	case !multipart:
		return dropStyleConditional
	}
	return dropStyleOpen
}

func (c *elaborateDropsCtxt) dropFlagsFor(path dataflow.MovePathIndex, mode dropFlagMode) []mir.Place {
	var flags []mir.Place
	if mode == dropFlagShallow {
		if f := c.dropFlags[path]; f != mir.NoLocal {
			flags = append(flags, mir.PlaceFromLocal(f))
		}
		return flags
	}
	dataflow.OnAllChildrenBits(c.md, path, func(child dataflow.MovePathIndex) {
		if f := c.dropFlags[child]; f != mir.NoLocal {
			flags = append(flags, mir.PlaceFromLocal(f))
		}
	})
	return flags
}

func (c *elaborateDropsCtxt) fieldSubpath(path dataflow.MovePathIndex, field mir.FieldIdx) (dataflow.MovePathIndex, bool) {
	return dataflow.MovePathChildrenMatching(c.md, path, func(e mir.PlaceElem) bool { return e.IsFieldTo(field) })
}

func (c *elaborateDropsCtxt) arraySubpath(path dataflow.MovePathIndex, index, size uint64) (dataflow.MovePathIndex, bool) {
	return dataflow.MovePathChildrenMatching(c.md, path, func(e mir.PlaceElem) bool {
		if e.Kind != mir.ProjConstantIndex {
			return false
		}
		if e.FromEnd {
			base.Bugf("drop elaboration: from_end used for array element ConstantIndex")
		}
		return e.Offset == index
	})
}

func (c *elaborateDropsCtxt) derefSubpath(path dataflow.MovePathIndex) (dataflow.MovePathIndex, bool) {
	return dataflow.MovePathChildrenMatching(c.md, path, func(e mir.PlaceElem) bool { return e.Kind == mir.ProjDeref })
}

func (c *elaborateDropsCtxt) downcastSubpath(path dataflow.MovePathIndex, v mir.VariantIdx) (dataflow.MovePathIndex, bool) {
	return dataflow.MovePathChildrenMatching(c.md, path, func(e mir.PlaceElem) bool { return e.IsDowncastTo(v) })
}

func (c *elaborateDropsCtxt) getDropFlag(path dataflow.MovePathIndex) (mir.Operand, bool) {
	if f := c.dropFlags[path]; f != mir.NoLocal {
		return mir.CopyOf(mir.PlaceFromLocal(f)), true
	}
	return mir.Operand{}, false
}

func (c *elaborateDropsCtxt) createDropFlag(path dataflow.MovePathIndex, span base.Span) {
	if c.dropFlags[path] == mir.NoLocal {
		c.dropFlags[path] = c.patchv.NewTemp(ty.Types.Bool, span)
	}
}

// elaborate creates the patch that elaborates all drops of the body.
func (c *elaborateDropsCtxt) elaborate() *mir.MirPatch {
	c.collectDropFlags()
	c.elaborateDrops()
	c.dropFlagsOnInit()
	c.dropFlagsForFnRets()
	c.dropFlagsForArgs()
	c.dropFlagsForLocs()
	return c.patchv
}

func (c *elaborateDropsCtxt) collectDropFlags() {
	for i, bd := range c.bodyv.BasicBlocks.All() {
		term := bd.Term()
		d, ok := term.Kind.(*mir.Drop)
		if !ok {
			continue
		}
		bb := mir.BasicBlock(i)
		lr := c.md.RevLookup.Find(d.Place.AsRef())
		if !lr.Exact {
			// Parent(Some): an untracked drop of a deref temp or behind a
			// pointer; rustc only reports a delayed bug here.
			continue
		}
		c.seekBefore(c.bodyv.TerminatorLoc(bb))
		dataflow.OnAllChildrenBits(c.md, lr.Path, func(child dataflow.MovePathIndex) {
			if i, u := c.maybeInitUninit(child); i && u {
				c.createDropFlag(child, term.SourceInfo.Span)
			}
		})
	}
}

func (c *elaborateDropsCtxt) elaborateDrops() {
	// Mirrors collectDropFlags.
	for i, bd := range c.bodyv.BasicBlocks.All() {
		term := bd.Term()
		d, ok := term.Kind.(*mir.Drop)
		if !ok {
			continue
		}
		bb := mir.BasicBlock(i)
		// A place that needs no drop has no move path; remove the useless
		// unconditional drop now.
		if !c.tcxv.NeedsDrop(c.env, mirutil.PlaceTyOf(c.tcxv, c.bodyv.LocalDecls, d.Place).Ty) {
			c.patchv.PatchTerminator(bb, &mir.Goto{Target: d.Target})
			continue
		}
		lr := c.md.RevLookup.Find(d.Place.AsRef())
		switch {
		case lr.Exact:
			var uw unwind
			switch {
			case bd.IsCleanup:
				uw = unwindInCleanup
			case d.Unwind.Kind == mir.UnwindCleanup:
				uw = unwindTo(d.Unwind.Block)
			case d.Unwind.Kind == mir.UnwindContinue:
				uw = unwindTo(c.patchv.ResumeBlock())
			case d.Unwind.Kind == mir.UnwindUnreachable:
				uw = unwindTo(c.patchv.UnreachableCleanupBlock())
			default:
				if d.Unwind.Reason == mir.TerminateInCleanup {
					base.Bugf("drop elaboration: InCleanup terminate reason outside a cleanup block")
				}
				uw = unwindTo(c.patchv.TerminateBlock(d.Unwind.Reason))
			}
			c.seekBefore(c.bodyv.TerminatorLoc(bb))
			elaborateDrop[dataflow.MovePathIndex](c, term.SourceInfo, d.Place, lr.Path, d.Target, uw, bb, d.Drop)
		case lr.Path == dataflow.NoMovePath:
		default:
			if !d.Replace {
				base.Bugf("drop elaboration: drop of untracked value %v at %v", bb, term.SourceInfo.Span)
			}
			// A drop and replace behind a pointer/array: borrowck requires
			// the location to be initialized, so keep the drop.
			if bd.IsCleanup {
				base.Bugf("drop elaboration: untracked drop-and-replace in cleanup block %v", bb)
			}
		}
	}
}

func (c *elaborateDropsCtxt) constantBool(span base.Span, v bool) mir.Rvalue {
	return &mir.Use{Operand: mir.ConstantOf(&mir.ConstOperand{Span: span, Const: mir.BoolConst(v)})}
}

func (c *elaborateDropsCtxt) setDropFlag(loc mir.Location, path dataflow.MovePathIndex, val dataflow.DropFlagState) {
	if f := c.dropFlags[path]; f != mir.NoLocal {
		span := c.patchv.SourceInfoForLocation(c.bodyv, loc).Span
		c.patchv.AddAssign(loc, mir.PlaceFromLocal(f), c.constantBool(span, val.Value()))
	}
}

func (c *elaborateDropsCtxt) dropFlagsOnInit() {
	loc := mir.Location{Block: mir.StartBlock}
	span := c.patchv.SourceInfoForLocation(c.bodyv, loc).Span
	for _, f := range c.dropFlags {
		if f != mir.NoLocal {
			c.patchv.AddAssign(loc, mir.PlaceFromLocal(f), c.constantBool(span, false))
		}
	}
}

func (c *elaborateDropsCtxt) dropFlagsForFnRets() {
	for i, bd := range c.bodyv.BasicBlocks.All() {
		call, ok := bd.Term().Kind.(*mir.Call)
		if !ok || call.Target == mir.NoBlock || call.Unwind.Kind != mir.UnwindCleanup {
			continue
		}
		if c.patchv.IsTermPatched(mir.BasicBlock(i)) {
			base.Bugf("drop elaboration: call terminator of %v was patched", i)
		}
		loc := mir.Location{Block: call.Target}
		lr := c.md.RevLookup.Find(call.Destination.AsRef())
		dataflow.OnLookupResultBits(c.md, lr, func(child dataflow.MovePathIndex) {
			c.setDropFlag(loc, child, dataflow.Present)
		})
	}
}

func (c *elaborateDropsCtxt) dropFlagsForArgs() {
	loc := mir.Location{Block: mir.StartBlock}
	dataflow.DropFlagEffectsForFunctionEntry(c.bodyv, c.md, func(path dataflow.MovePathIndex, ds dataflow.DropFlagState) {
		c.setDropFlag(loc, path, ds)
	})
}

func (c *elaborateDropsCtxt) dropFlagsForLocs() {
	// Only the old blocks: blocks created by drop elaboration update their
	// drop flags themselves.
	for i, bd := range c.bodyv.BasicBlocks.All() {
		bb := mir.BasicBlock(i)
		for si := 0; si <= len(bd.Statements); si++ {
			if si == len(bd.Statements) {
				switch bd.Term().Kind.(type) {
				case *mir.Drop:
					continue
				case *mir.UnwindResume:
				default:
					if c.patchv.IsTermPatched(bb) {
						base.Bugf("drop elaboration: terminator of %v was patched", bb)
					}
				}
			}
			loc := mir.Location{Block: bb, StatementIndex: si}
			dataflow.DropFlagEffectsForLocation(c.bodyv, c.md, loc, func(path dataflow.MovePathIndex, ds dataflow.DropFlagState) {
				c.setDropFlag(loc, path, ds)
			})
		}
		// A critical edge may follow this call: mark the return as
		// initialized before the call.
		if call, ok := bd.Term().Kind.(*mir.Call); ok && call.Target != mir.NoBlock && call.Unwind.Kind != mir.UnwindCleanup {
			loc := mir.Location{Block: bb, StatementIndex: len(bd.Statements)}
			lr := c.md.RevLookup.Find(call.Destination.AsRef())
			dataflow.OnLookupResultBits(c.md, lr, func(child dataflow.MovePathIndex) {
				c.setDropFlag(loc, child, dataflow.Present)
			})
		}
	}
}
