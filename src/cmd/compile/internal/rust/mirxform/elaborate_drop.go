package mirxform

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/dataflow"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/mirutil"
	"cmd/compile/internal/rust/ty"
)

// Port of rustc_mir_transform/src/elaborate_drop.rs: the shared drop
// elaborator used by drop elaboration and the drop glue shims.

// dropStyle describes how/if a value should be dropped (rustc DropStyle).
type dropStyle uint8

const (
	// dropStyleDead: the value is already dead at the drop location.
	dropStyleDead dropStyle = iota
	// dropStyleStatic: the value is always initialized at the drop.
	dropStyleStatic
	// dropStyleConditional: whether to drop depends on the drop flag.
	dropStyleConditional
	// dropStyleOpen: only the fields of the value are dropped.
	dropStyleOpen
)

// dropFlagMode says which drop flags an operation affects (rustc
// DropFlagMode).
type dropFlagMode uint8

const (
	// dropFlagShallow: only the top-level drop flag.
	dropFlagShallow dropFlagMode = iota
	// dropFlagDeep: the top-level flag and those of all contained fields.
	dropFlagDeep
)

// unwind says where to unwind to if a drop panics (rustc
// elaborate_drop::Unwind): to block bb, or nowhere when already in cleanup
// (a panic aborts).
type unwind struct {
	bb        mir.BasicBlock
	inCleanup bool
}

// unwindTo is Unwind::To(bb).
func unwindTo(bb mir.BasicBlock) unwind { return unwind{bb: bb} }

// unwindInCleanup is Unwind::InCleanup.
var unwindInCleanup = unwind{bb: mir.NoBlock, inCleanup: true}

func (u unwind) isCleanup() bool { return u.inCleanup }

func (u unwind) intoAction() mir.UnwindAction {
	if u.inCleanup {
		return mir.UnwindActionTerminate(mir.TerminateInCleanup)
	}
	return mir.UnwindActionCleanup(u.bb)
}

func (u unwind) mapBlock(f func(mir.BasicBlock) mir.BasicBlock) unwind {
	if u.inCleanup {
		return u
	}
	return unwindTo(f(u.bb))
}

// dropElaborator decides what happens at a drop terminator (rustc
// DropElaborator trait). P is the move path type; users that do not track
// move paths instantiate it with a unit type. Optional paths/operands are
// returned with an ok flag.
type dropElaborator[P any] interface {
	patch() *mir.MirPatch
	body() *mir.Body
	tcx() *middle.Ctxt
	typingEnv() ty.TypingEnv
	allowAsyncDrops() bool

	// dropStyle returns how path should be dropped, given mode.
	dropStyle(path P, mode dropFlagMode) dropStyle
	// getDropFlag returns the drop flag of path as an operand, if any.
	getDropFlag(path P) (mir.Operand, bool)
	// dropFlagsFor returns the drop flag of path, and with a deep mode those
	// of all its child paths.
	dropFlagsFor(path P, mode dropFlagMode) []mir.Place

	fieldSubpath(path P, field mir.FieldIdx) (P, bool)
	derefSubpath(path P) (P, bool)
	downcastSubpath(path P, variant mir.VariantIdx) (P, bool)
	arraySubpath(path P, index, size uint64) (P, bool)
}

// optPath is an Option<D::Path>.
type optPath[P any] struct {
	path P
	ok   bool
}

type placePath[P any] struct {
	place mir.Place
	path  optPath[P]
}

type dropCtxt[P any] struct {
	e          dropElaborator[P]
	sourceInfo mir.SourceInfo
	place      mir.Place
	path       P
	succ       mir.BasicBlock
	unwind     unwind
	dropline   mir.BasicBlock // NoBlock: None
}

// elaborateDrop elaborates the drop of place/path and patches bb's
// terminator to execute it; succ, unwind and dropline (NoBlock if none)
// are the continuations. When it returns, the elaborator's patch holds the
// changes (rustc elaborate_drop).
func elaborateDrop[P any](e dropElaborator[P], sourceInfo mir.SourceInfo, place mir.Place, path P, succ mir.BasicBlock, unwind unwind, bb mir.BasicBlock, dropline mir.BasicBlock) {
	c := dropCtxt[P]{e: e, sourceInfo: sourceInfo, place: place, path: path, succ: succ, unwind: unwind, dropline: dropline}
	c.elaborateDrop(bb)
}

func (c *dropCtxt[P]) tcx() *middle.Ctxt { return c.e.tcx() }

func (c *dropCtxt[P]) placeTy(place mir.Place) *ty.Ty {
	b := c.e.body()
	if int(place.Local) < len(b.LocalDecls) {
		return mirutil.PlaceTyOf(c.tcx(), b.LocalDecls, place).Ty
	}
	return mirutil.PlaceTyFromTy(c.e.patch().LocalTy(place.Local)).MultiProjectionTy(c.tcx(), place.Projection.Slice()).Ty
}

func (c *dropCtxt[P]) buildDrop(bb mir.BasicBlock) {
	dropTy := c.placeTy(c.place)
	if !c.e.patch().Block(c.e.body(), bb).IsCleanup {
		c.checkAsyncDrop(dropTy)
	}
	c.e.patch().PatchTerminator(bb, &mir.Drop{Place: c.place, Target: c.succ, Unwind: c.unwind.intoAction(), Drop: mir.NoBlock})
}

// checkAsyncDrop is rustc check_if_can_async_drop for the case where it
// would return true: async drops are produced only with the async_drop
// feature inside async coroutines, which this compiler does not support
// yet. Types needing async drop from other crates without the feature are
// not detected.
func (c *dropCtxt[P]) checkAsyncDrop(dropTy *ty.Ty) {
	b := c.e.body()
	if !c.e.allowAsyncDrops() || b.Coroutine == nil || !b.Coroutine.CoroutineKind.IsAsyncDesugaring() {
		return
	}
	if dropTy == c.placeTy(mir.PlaceFromLocal(1)) {
		return
	}
	if c.tcx().FeatureEnabled(b.Source.DefId().Krate, "async_drop") {
		base.Unsupportedf(c.sourceInfo.Span, "drop elaboration: async drop of %v in an async coroutine (feature async_drop)", dropTy)
	}
}

func (c *dropCtxt[P]) elaborateDrop(bb mir.BasicBlock) {
	switch c.e.dropStyle(c.path, dropFlagDeep) {
	case dropStyleDead:
		c.e.patch().PatchTerminator(bb, &mir.Goto{Target: c.succ})
	case dropStyleStatic:
		c.buildDrop(bb)
	case dropStyleConditional:
		dropBB := c.completeDrop(c.succ, c.unwind)
		c.e.patch().PatchTerminator(bb, &mir.Goto{Target: dropBB})
	case dropStyleOpen:
		dropBB := c.openDrop()
		c.e.patch().PatchTerminator(bb, &mir.Goto{Target: dropBB})
	}
}

// movePathsForFields returns the place and move path of each field of
// variant that needs dropping.
func (c *dropCtxt[P]) movePathsForFields(basePlace mir.Place, variantPath P, variant *ty.VariantDef, args ty.GenericArgs) []placePath[P] {
	tcx := c.tcx()
	env := c.e.typingEnv()
	if k := env.Mode.Kind; k != ty.TypingPostAnalysis && k != ty.TypingCodegen {
		base.Bugf("drop elaboration: typing mode %v is not post-analysis", k)
	}
	out := make([]placePath[P], 0, len(variant.Fields))
	for i := range variant.Fields {
		f := mir.FieldIdx(i)
		sub, ok := c.e.fieldSubpath(variantPath, f)
		fieldTy := tcx.TypeOfInstantiated(variant.Fields[i].Did, args)
		if n, ok := tcx.TryNormalizeErasingRegions(env, fieldTy); ok {
			fieldTy = n
		}
		pp := placePath[P]{basePlace.ProjectDeeper(mir.FieldElem(f, fieldTy)), optPath[P]{sub, ok}}
		if c.shouldRetainForLadder(pp) {
			out = append(out, pp)
		}
	}
	return out
}

func (c *dropCtxt[P]) sub(place mir.Place, path P, succ mir.BasicBlock, unwind unwind, dropline mir.BasicBlock) *dropCtxt[P] {
	return &dropCtxt[P]{e: c.e, sourceInfo: c.sourceInfo, place: place, path: path, succ: succ, unwind: unwind, dropline: dropline}
}

func (c *dropCtxt[P]) dropSubpath(place mir.Place, path optPath[P], succ mir.BasicBlock, unwind unwind, dropline mir.BasicBlock) mir.BasicBlock {
	if path.ok {
		return c.sub(place, path.path, succ, unwind, dropline).elaboratedDropBlock()
	}
	// Using c.path conditions the drop on our own drop flag.
	return c.sub(place, c.path, succ, unwind, dropline).completeDrop(succ, unwind)
}

// dropHalfladder creates one half of the drop ladder for fields and returns
// its steps in reverse order, the first dropping 0 fields.
func (c *dropCtxt[P]) dropHalfladder(unwindLadder []unwind, droplineLadder []mir.BasicBlock, succ mir.BasicBlock, fields []placePath[P]) []mir.BasicBlock {
	out := make([]mir.BasicBlock, 0, len(fields)+1)
	out = append(out, succ)
	for i := range fields {
		if i >= len(unwindLadder) || i >= len(droplineLadder) {
			break
		}
		f := fields[len(fields)-1-i]
		succ = c.dropSubpath(f.place, f.path, succ, unwindLadder[i], droplineLadder[i])
		out = append(out, succ)
	}
	return out
}

func (c *dropCtxt[P]) dropLadderBottom() (mir.BasicBlock, unwind, mir.BasicBlock) {
	// Clear the "master" drop flag at the end: it protects the ADT's
	// discriminant, which is invalidated after the ADT is dropped.
	return c.dropFlagResetBlock(dropFlagShallow, c.succ, c.unwind), c.unwind, c.dropline
}

func (c *dropCtxt[P]) shouldRetainForLadder(pp placePath[P]) bool {
	if !c.tcx().NeedsDrop(c.e.typingEnv(), c.placeTy(pp.place)) {
		return false
	}
	if pp.path.ok && c.e.dropStyle(pp.path.path, dropFlagDeep) == dropStyleDead {
		return false
	}
	return true
}

// dropLadder creates a full drop ladder of two connected half-ladders (and
// a dropline ladder in coroutines). It does not clear the master drop flag.
func (c *dropCtxt[P]) dropLadder(fields []placePath[P], succ mir.BasicBlock, uw unwind, dropline mir.BasicBlock) (mir.BasicBlock, unwind, mir.BasicBlock) {
	if uw.isCleanup() && dropline != mir.NoBlock {
		base.Bugf("drop elaboration: dropline set for cleanup drop ladder")
	}
	kept := fields[:0:0]
	for _, f := range fields {
		if c.shouldRetainForLadder(f) {
			kept = append(kept, f)
		}
	}
	fields = kept

	droplineLadder := make([]mir.BasicBlock, len(fields)+1)
	for i := range droplineLadder {
		droplineLadder[i] = mir.NoBlock
	}
	unwindLadder := make([]unwind, len(fields)+1)
	for i := range unwindLadder {
		unwindLadder[i] = unwindInCleanup
	}
	if !uw.isCleanup() {
		half := c.dropHalfladder(unwindLadder, droplineLadder, uw.bb, fields)
		unwindLadder = make([]unwind, len(half))
		for i, bb := range half {
			unwindLadder[i] = unwindTo(bb)
		}
	}
	if dropline != mir.NoBlock {
		droplineLadder = c.dropHalfladder(unwindLadder, droplineLadder, dropline, fields)
	}
	normal := c.dropHalfladder(unwindLadder, droplineLadder, succ, fields)
	return normal[len(normal)-1], unwindLadder[len(unwindLadder)-1], droplineLadder[len(droplineLadder)-1]
}

func (c *dropCtxt[P]) openDropForTuple(tys []*ty.Ty) mir.BasicBlock {
	fields := make([]placePath[P], len(tys))
	for i, t := range tys {
		sub, ok := c.e.fieldSubpath(c.path, mir.FieldIdx(i))
		fields[i] = placePath[P]{c.place.ProjectDeeper(mir.FieldElem(mir.FieldIdx(i), t)), optPath[P]{sub, ok}}
	}
	succ, uw, dropline := c.dropLadderBottom()
	bb, _, _ := c.dropLadder(fields, succ, uw, dropline)
	return bb
}

// openDropForBoxContents drops the T contained in a Box<T> if it has not
// been moved out of.
func (c *dropCtxt[P]) openDropForBoxContents(adt *ty.AdtDef, args ty.GenericArgs, succ mir.BasicBlock, uw unwind, dropline mir.BasicBlock) mir.BasicBlock {
	tcx := c.tcx()
	uniqueTy := tcx.TypeOfInstantiated(adt.NonEnumVariant().Fields[0].Did, args)
	uniqueVariant := uniqueTy.AdtDef().NonEnumVariant()
	nonnullTy := tcx.TypeOfInstantiated(uniqueVariant.Fields[0].Did, args)
	ptrTy := ty.NewImmPtr(args.TypeAt(0))

	uniquePlace := c.place.ProjectDeeper(mir.FieldElem(0, uniqueTy))
	nonnullPlace := uniquePlace.ProjectDeeper(mir.FieldElem(0, nonnullTy))

	ptrLocal := c.newTemp(ptrTy)
	interior := mir.PlaceFromLocal(ptrLocal).Deref()
	ip, ok := c.e.derefSubpath(c.path)
	doDropBB := c.dropSubpath(interior, optPath[P]{ip, ok}, succ, uw, dropline)

	return c.newBlockWithStatements(uw, []mir.Statement{c.assign(mir.PlaceFromLocal(ptrLocal),
		&mir.Cast{Kind: mir.SimpleCast(mir.CastTransmute), Operand: mir.CopyOf(nonnullPlace), Ty: ptrTy})},
		&mir.Goto{Target: doDropBB})
}

func (c *dropCtxt[P]) hasDtor(adt *ty.AdtDef) bool { return c.tcx().AdtDestructor(adt.Did) != nil }

func (c *dropCtxt[P]) openDropForAdt(adt *ty.AdtDef, args ty.GenericArgs) mir.BasicBlock {
	if len(adt.Variants) == 0 {
		return c.newBlock(c.unwind, &mir.Unreachable{})
	}
	var contentsSucc, contentsDropline mir.BasicBlock
	var contentsUnwind unwind
	if adt.IsUnion() || adt.IsManuallyDrop() {
		if c.hasDtor(adt) {
			if _, ok := c.e.getDropFlag(c.path); ok {
				base.Bugf("drop elaboration: open dropping partially moved union at %v", c.sourceInfo.Span)
			}
		}
		contentsSucc, contentsUnwind, contentsDropline = c.succ, c.unwind, c.dropline
	} else {
		contentsSucc, contentsUnwind, contentsDropline = c.openDropForAdtContents(adt, args)
	}
	if !c.hasDtor(adt) {
		return contentsSucc
	}
	var destructorBlock mir.BasicBlock
	if adt.IsBox() {
		// Drop the inside of the box before running the destructor.
		succ := c.destructorCallBlockSync(contentsSucc, contentsUnwind)
		uw := contentsUnwind.mapBlock(func(u mir.BasicBlock) mir.BasicBlock {
			return c.destructorCallBlockSync(u, unwindInCleanup)
		})
		dropline := mir.NoBlock
		if contentsDropline != mir.NoBlock {
			dropline = c.destructorCallBlockSync(contentsDropline, contentsUnwind)
		}
		destructorBlock = c.openDropForBoxContents(adt, args, succ, uw, dropline)
	} else {
		destructorBlock = c.destructorCallBlock(contentsSucc, contentsUnwind, contentsDropline)
	}
	return c.dropFlagTestBlock(destructorBlock, contentsSucc, contentsUnwind)
}

func (c *dropCtxt[P]) openDropForAdtContents(adt *ty.AdtDef, args ty.GenericArgs) (mir.BasicBlock, unwind, mir.BasicBlock) {
	succ, uw, dropline := c.dropLadderBottom()
	if !adt.IsEnum() {
		fields := c.movePathsForFields(c.place, c.path, adt.Variant(0), args)
		return c.dropLadder(fields, succ, uw, dropline)
	}
	return c.openDropForMultivariant(adt, args, succ, uw, dropline)
}

// adtDiscriminants returns the discriminant bits of every variant of an
// enum (rustc AdtDef::discriminants).
func adtDiscriminants(tcx *middle.Ctxt, adt *ty.AdtDef) []ty.Discr {
	return adt.Discriminants(func(d base.DefId) base.Uint128 {
		cv, err := tcx.ConstEvalPoly(d)
		if err != nil {
			base.Bugf("drop elaboration: explicit discriminant of %v: %v", adt.Did, err)
		}
		s, ok := cv.TryToScalarInt()
		if !ok {
			base.Bugf("drop elaboration: explicit discriminant of %v is not an integer", adt.Did)
		}
		return s.Data()
	})
}

func (c *dropCtxt[P]) openDropForMultivariant(adt *ty.AdtDef, args ty.GenericArgs, succ mir.BasicBlock, uw unwind, dropline mir.BasicBlock) (mir.BasicBlock, unwind, mir.BasicBlock) {
	n := len(adt.Variants)
	values := make([]base.Uint128, 0, n)
	normalBlocks := make([]mir.BasicBlock, 0, n)
	var unwindBlocks, droplineBlocks []mir.BasicBlock
	haveOtherwiseWithDropGlue, haveOtherwise := false, false
	tcx := c.tcx()

	for vi, discr := range adtDiscriminants(tcx, adt) {
		variant := adt.Variant(vi)
		variantPath, ok := c.e.downcastSubpath(c.path, mir.VariantIdx(vi))
		if ok {
			basePlace := c.place.ProjectDeeper(mir.DowncastElem(variant.Name, mir.VariantIdx(vi)))
			fields := c.movePathsForFields(basePlace, variantPath, variant, args)
			values = append(values, discr.Val)
			if !uw.isCleanup() {
				// A duplicate half-ladder keeps the "funclet can't have 2
				// successor funclets" MSVC requirement.
				unwindLadder := make([]unwind, len(fields)+1)
				droplineLadder := make([]mir.BasicBlock, len(fields)+1)
				for i := range unwindLadder {
					unwindLadder[i], droplineLadder[i] = unwindInCleanup, mir.NoBlock
				}
				half := c.dropHalfladder(unwindLadder, droplineLadder, uw.bb, fields)
				unwindBlocks = append(unwindBlocks, half[len(half)-1])
			}
			normal, _, dropBB := c.dropLadder(fields, succ, uw, dropline)
			normalBlocks = append(normalBlocks, normal)
			if dropline != mir.NoBlock {
				droplineBlocks = append(droplineBlocks, dropBB)
			}
		} else {
			haveOtherwise = true
			env := c.e.typingEnv()
			for i := range variant.Fields {
				if tcx.NeedsDrop(env, tcx.TypeOfInstantiated(variant.Fields[i].Did, args)) {
					haveOtherwiseWithDropGlue = true
					break
				}
			}
		}
	}

	switch {
	case !haveOtherwise:
		values = values[:len(values)-1]
	case !haveOtherwiseWithDropGlue:
		normalBlocks = append(normalBlocks, succ)
		if !uw.isCleanup() {
			unwindBlocks = append(unwindBlocks, uw.bb)
		}
		if dropline != mir.NoBlock {
			droplineBlocks = append(droplineBlocks, dropline)
		}
	default:
		normalBlocks = append(normalBlocks, c.dropBlock(succ, uw))
		if !uw.isCleanup() {
			unwindBlocks = append(unwindBlocks, c.dropBlock(uw.bb, unwindInCleanup))
		}
		if dropline != mir.NoBlock {
			droplineBlocks = append(droplineBlocks, c.dropBlock(dropline, uw))
		}
	}

	normal := c.adtSwitchBlock(adt, normalBlocks, values, succ, uw)
	uwOut := uw.mapBlock(func(u mir.BasicBlock) mir.BasicBlock {
		return c.adtSwitchBlock(adt, unwindBlocks, values, u, unwindInCleanup)
	})
	dlOut := mir.NoBlock
	if dropline != mir.NoBlock {
		dlOut = c.adtSwitchBlock(adt, droplineBlocks, values, dropline, uw)
	}
	return normal, uwOut, dlOut
}

func (c *dropCtxt[P]) adtSwitchBlock(adt *ty.AdtDef, blocks []mir.BasicBlock, values []base.Uint128, succ mir.BasicBlock, uw unwind) mir.BasicBlock {
	allEqual := len(blocks) > 0
	for _, b := range blocks {
		if b != blocks[0] {
			allEqual = false
			break
		}
	}
	var switchBlock mir.BasicBlock
	if allEqual {
		switchBlock = blocks[0]
	} else {
		// If something is present within the enum, the discriminant
		// (tracked by the rest path) must be initialized; never switch on it
		// after it is freed.
		discrTy := adt.Repr.DiscrType().ToTy()
		discr := mir.PlaceFromLocal(c.newTemp(discrTy))
		switchBlock = c.newBlockWithStatements(uw,
			[]mir.Statement{c.assign(discr, &mir.Discriminant{Place: c.place})},
			&mir.SwitchInt{Discr: mir.MoveOf(discr), Targets: mir.NewSwitchTargets(values, blocks[:len(values)], blocks[len(blocks)-1])})
	}
	return c.dropFlagTestBlock(switchBlock, succ, uw)
}

func (c *dropCtxt[P]) destructorCallBlockSync(succ mir.BasicBlock, uw unwind) mir.BasicBlock {
	tcx := c.tcx()
	dropTrait := tcx.RequireLangItem(middle.LangItemDrop, base.Span{})
	dropFn := tcx.AssociatedItemDefIds(dropTrait)[0]
	t := c.placeTy(c.place)

	refTy := ty.NewMutRef(t)
	refPlace := mir.PlaceFromLocal(c.newTemp(refTy))
	unitTemp := mir.PlaceFromLocal(c.newTemp(ty.Types.Unit))

	return c.newBlockWithStatements(uw,
		[]mir.Statement{c.assign(refPlace, &mir.Ref{Kind: mir.BorrowMut, Place: c.place})},
		&mir.Call{
			Func:        mirutil.FunctionHandle(tcx, dropFn, ty.NewArgsFromTys(t), c.sourceInfo.Span),
			Args:        []mir.Spanned[mir.Operand]{{Node: mir.MoveOf(refPlace)}},
			Destination: unitTemp,
			Target:      succ,
			Unwind:      uw.intoAction(),
			CallSource:  mir.CallMisc,
			FnSpan:      c.sourceInfo.Span,
		})
}

func (c *dropCtxt[P]) destructorCallBlock(succ mir.BasicBlock, uw unwind, dropline mir.BasicBlock) mir.BasicBlock {
	if !uw.isCleanup() {
		c.checkAsyncDrop(c.placeTy(c.place))
	}
	return c.destructorCallBlockSync(succ, uw)
}

// dropLoop creates a loop that drops an array:
//
//	loop-block: can_go = cur == len; if can_go then succ else drop-block
//	drop-block: ptr = &raw mut P[cur]; cur = cur + 1; drop(*ptr)
func (c *dropCtxt[P]) dropLoop(succ mir.BasicBlock, cur, length mir.Local, ety *ty.Ty, uw unwind, dropline mir.BasicBlock) mir.BasicBlock {
	ptr := mir.PlaceFromLocal(c.newTemp(ty.NewMutPtr(ety)))
	canGo := mir.PlaceFromLocal(c.newTemp(ty.Types.Bool))
	one := c.constantUsize(1)
	curP := mir.PlaceFromLocal(cur)

	dropBlock := c.newBlockWithStatements(uw, []mir.Statement{
		c.assign(ptr, &mir.RawPtr{Kind: mir.RawPtrMut, Place: c.place.ProjectDeeper(mir.IndexElem(cur))}),
		c.assign(curP, &mir.BinaryOp{Op: mir.BinAdd, Lhs: mir.MoveOf(curP), Rhs: one}),
	}, &mir.Unreachable{})

	loopBlock := c.newBlockWithStatements(uw, []mir.Statement{
		c.assign(canGo, &mir.BinaryOp{Op: mir.BinEq, Lhs: mir.CopyOf(curP), Rhs: mir.CopyOf(mir.PlaceFromLocal(length))}),
	}, mir.NewIf(mir.MoveOf(canGo), succ, dropBlock))

	if !uw.isCleanup() {
		c.checkAsyncDrop(ety)
	}
	c.e.patch().PatchTerminator(dropBlock, &mir.Drop{Place: ptr.Deref(), Target: loopBlock, Unwind: uw.intoAction(), Drop: mir.NoBlock})
	return loopBlock
}

func (c *dropCtxt[P]) openDropForArray(arrayTy, ety *ty.Ty, size uint64, haveSize bool) mir.BasicBlock {
	if haveSize {
		// Record the subslices that are dropped and the indexes kept
		// (moved out of with array patterns), not every element.
		type projKind struct {
			drop       bool
			start, end uint64
			path       P
		}
		var ranges []projKind
		dropping := true
		var start uint64
		for i := uint64(0); i < size; i++ {
			path, ok := c.e.arraySubpath(c.path, i, size)
			if dropping && ok {
				ranges = append(ranges, projKind{drop: true, start: start, end: i})
				dropping = false
			} else if !dropping && !ok {
				dropping = true
				start = i
			}
			if ok {
				ranges = append(ranges, projKind{start: i, path: path})
			}
		}
		if len(ranges) != 0 {
			if dropping {
				ranges = append(ranges, projKind{drop: true, start: start, end: size})
			}
			fields := make([]placePath[P], len(ranges))
			for i, r := range ranges {
				if r.drop {
					fields[i] = placePath[P]{place: c.place.ProjectDeeper(mir.SubsliceElem(r.start, r.end, false))}
				} else {
					fields[i] = placePath[P]{c.place.ProjectDeeper(mir.ConstantIndexElem(r.start, size, false)), optPath[P]{r.path, true}}
				}
			}
			succ, uw, dropline := c.dropLadderBottom()
			bb, _, _ := c.dropLadder(fields, succ, uw, dropline)
			return bb
		}
	}

	arrayPtrTy := ty.NewMutPtr(arrayTy)
	arrayPtr := c.newTemp(arrayPtrTy)
	slicePtrTy := ty.NewMutPtr(ty.NewSlice(ety))
	slicePtr := c.newTemp(slicePtrTy)

	arrayPlace := c.place
	c.place = mir.PlaceFromLocal(slicePtr).Deref()
	sliceBlock := c.dropLoopTrioForSlice(ety)
	c.place = arrayPlace

	return c.newBlockWithStatements(c.unwind, []mir.Statement{
		c.assign(mir.PlaceFromLocal(arrayPtr), &mir.RawPtr{Kind: mir.RawPtrMut, Place: c.place}),
		c.assign(mir.PlaceFromLocal(slicePtr), &mir.Cast{
			Kind:    mir.PointerCoercionCast(ty.PointerCoercion{Kind: ty.Unsize}, mir.CoercionImplicit),
			Operand: mir.MoveOf(mir.PlaceFromLocal(arrayPtr)),
			Ty:      slicePtrTy,
		}),
	}, &mir.Goto{Target: sliceBlock})
}

// dropLoopTrioForSlice creates the drop loops of c.place (`*_n`) for the
// normal, unwind and coroutine-drop paths.
func (c *dropCtxt[P]) dropLoopTrioForSlice(ety *ty.Ty) mir.BasicBlock {
	length := c.newTemp(ty.Types.Usize)
	cur := c.newTemp(ty.Types.Usize)

	uw := c.unwind.mapBlock(func(u mir.BasicBlock) mir.BasicBlock {
		return c.dropLoop(u, cur, length, ety, unwindInCleanup, mir.NoBlock)
	})
	dropline := mir.NoBlock
	if c.dropline != mir.NoBlock {
		dropline = c.dropLoop(c.dropline, cur, length, ety, uw, mir.NoBlock)
	}
	loopBlock := c.dropLoop(c.succ, cur, length, ety, uw, dropline)

	if s := c.place.Projection.Slice(); len(s) != 1 || s[0].Kind != mir.ProjDeref {
		base.Bugf("drop elaboration: expected place for slice drop to be *_n, got %v at %v", c.place, c.sourceInfo.Span)
	}

	dropBlock := c.newBlockWithStatements(uw, []mir.Statement{
		c.assign(mir.PlaceFromLocal(length), &mir.UnaryOp{Op: mir.UnPtrMetadata, Operand: mir.CopyOf(mir.PlaceFromLocal(c.place.Local))}),
		c.assign(mir.PlaceFromLocal(cur), &mir.Use{Operand: c.constantUsize(0)}),
	}, &mir.Goto{Target: loopBlock})

	resetBlock := c.dropFlagResetBlock(dropFlagDeep, dropBlock, uw)
	return c.dropFlagTestBlock(resetBlock, c.succ, uw)
}

// openDrop creates an "open" drop of a partially moved value: a drop
// ladder over its fields.
func (c *dropCtxt[P]) openDrop() mir.BasicBlock {
	t := c.placeTy(c.place)
	switch t.Kind() {
	case ty.Closure:
		return c.openDropForTuple(t.ClosureArgs().UpvarTys())
	case ty.CoroutineClosure:
		return c.openDropForTuple(t.CoroutineClosureArgs().UpvarTys())
	case ty.Coroutine:
		// Only the upvars: reached only for the self argument of the
		// coroutine's own resume function.
		return c.openDropForTuple(t.CoroutineArgs().UpvarTys())
	case ty.Tuple:
		return c.openDropForTuple(t.TupleFields().Slice())
	case ty.Adt:
		return c.openDropForAdt(t.AdtDef(), t.Args())
	case ty.Dynamic:
		return c.completeDrop(c.succ, c.unwind)
	case ty.Array:
		size, ok := t.ArrayLen().TryToTargetUsize()
		return c.openDropForArray(t, t.Elem(), size, ok)
	case ty.Slice:
		return c.dropLoopTrioForSlice(t.Elem())
	}
	base.Bugf("drop elaboration: open drop from non-ADT %v at %v", t, c.sourceInfo.Span)
	return mir.NoBlock
}

func (c *dropCtxt[P]) completeDrop(succ mir.BasicBlock, uw unwind) mir.BasicBlock {
	dropBlock := c.dropBlock(succ, uw)
	return c.dropFlagTestBlock(dropBlock, succ, uw)
}

// dropFlagResetBlock creates a block that clears the drop flag (and with a
// deep mode those of all children).
func (c *dropCtxt[P]) dropFlagResetBlock(mode dropFlagMode, succ mir.BasicBlock, uw unwind) mir.BasicBlock {
	if uw.isCleanup() {
		// The drop flag isn't read again on the unwind path.
		return succ
	}
	flags := c.e.dropFlagsFor(c.path, mode)
	if len(flags) == 0 {
		return succ
	}
	stmts := make([]mir.Statement, len(flags))
	for i, f := range flags {
		stmts[i] = c.assign(f, &mir.Use{Operand: c.constantBool(dataflow.Absent.Value())})
	}
	return c.newBlockWithStatements(uw, stmts, &mir.Goto{Target: succ})
}

func (c *dropCtxt[P]) elaboratedDropBlock() mir.BasicBlock {
	blk := c.newBlock(c.unwind, &mir.Drop{Place: c.place, Target: c.succ, Unwind: c.unwind.intoAction(), Drop: c.dropline})
	c.elaborateDrop(blk)
	return blk
}

func (c *dropCtxt[P]) dropBlock(target mir.BasicBlock, uw unwind) mir.BasicBlock {
	if !uw.isCleanup() {
		c.checkAsyncDrop(c.placeTy(c.place))
	}
	return c.newBlock(uw, &mir.Drop{Place: c.place, Target: target, Unwind: uw.intoAction(), Drop: mir.NoBlock})
}

// dropFlagTestBlock returns the block that tests the drop flag and goes to
// onSet or onUnset, or one of them directly when statically known.
func (c *dropCtxt[P]) dropFlagTestBlock(onSet, onUnset mir.BasicBlock, uw unwind) mir.BasicBlock {
	switch c.e.dropStyle(c.path, dropFlagShallow) {
	case dropStyleDead:
		return onUnset
	case dropStyleStatic:
		return onSet
	}
	flag, ok := c.e.getDropFlag(c.path)
	if !ok {
		base.Bugf("drop elaboration: conditional drop without drop flag at %v", c.sourceInfo.Span)
	}
	return c.newBlock(uw, mir.NewIf(flag, onSet, onUnset))
}

func (c *dropCtxt[P]) newBlock(uw unwind, k mir.TerminatorKind) mir.BasicBlock {
	return c.e.patch().NewBlock(mir.BasicBlockData{Terminator: &mir.Terminator{SourceInfo: c.sourceInfo, Kind: k}, IsCleanup: uw.isCleanup()})
}

func (c *dropCtxt[P]) newBlockWithStatements(uw unwind, stmts []mir.Statement, k mir.TerminatorKind) mir.BasicBlock {
	return c.e.patch().NewBlock(mir.BasicBlockData{Statements: stmts, Terminator: &mir.Terminator{SourceInfo: c.sourceInfo, Kind: k}, IsCleanup: uw.isCleanup()})
}

func (c *dropCtxt[P]) newTemp(t *ty.Ty) mir.Local { return c.e.patch().NewTemp(t, c.sourceInfo.Span) }

func (c *dropCtxt[P]) constantUsize(v uint64) mir.Operand {
	return mir.ConstantOf(&mir.ConstOperand{Span: c.sourceInfo.Span, Const: mir.UsizeConst(v)})
}

func (c *dropCtxt[P]) constantBool(v bool) mir.Operand {
	return mir.ConstantOf(&mir.ConstOperand{Span: c.sourceInfo.Span, Const: mir.BoolConst(v)})
}

func (c *dropCtxt[P]) assign(lhs mir.Place, rv mir.Rvalue) mir.Statement {
	return mir.NewAssign(c.sourceInfo, lhs, rv)
}
