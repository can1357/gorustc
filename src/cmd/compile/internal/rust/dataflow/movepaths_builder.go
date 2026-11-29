package dataflow

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/mirutil"
	"cmd/compile/internal/rust/ty"
)

// moveDataBuilder is rustc MoveDataBuilder.
type moveDataBuilder struct {
	body   *mir.Body
	loc    mir.Location
	tcx    *middle.Ctxt
	data   MoveData
	filter func(*ty.Ty) bool
}

// GatherMoves computes the move paths, moves and inits of body (rustc
// MoveData::gather_moves). Only places whose type passes filter (and
// whose ancestors pass it) get move paths; drop elaboration passes
// "needs drop".
func GatherMoves(body *mir.Body, tcx *middle.Ctxt, filter func(*ty.Ty) bool) *MoveData {
	b := &moveDataBuilder{body: body, tcx: tcx, filter: filter}
	b.data.LocMap = NewLocationMap[[]MoveOutIndex](body)
	b.data.InitLocMap = NewLocationMap[[]InitIndex](body)
	b.data.RevLookup.projections = map[projKey]MovePathIndex{}
	locals := make([]MovePathIndex, len(body.LocalDecls))
	for i := range body.LocalDecls {
		d := &body.LocalDecls[i]
		locals[i] = NoMovePath
		if !d.IsDerefTemp() && filter(d.Ty) {
			locals[i] = b.newMovePath(NoMovePath, mir.PlaceFromLocal(mir.Local(i)))
		}
	}
	b.data.RevLookup.locals = locals

	b.gatherArgs()
	for bbi, bd := range body.BasicBlocks.All() {
		bb := mir.BasicBlock(bbi)
		for i := range bd.Statements {
			b.loc = mir.Location{Block: bb, StatementIndex: i}
			b.gatherStatement(&bd.Statements[i])
		}
		b.loc = mir.Location{Block: bb, StatementIndex: len(bd.Statements)}
		b.gatherTerminator(bd.Term())
	}
	return &b.data
}

// newMovePath is rustc new_move_path: the new path becomes the first
// child of parent.
func (b *moveDataBuilder) newMovePath(parent MovePathIndex, place mir.Place) MovePathIndex {
	d := &b.data
	mpi := MovePathIndex(len(d.MovePaths))
	mp := MovePath{NextSibling: NoMovePath, FirstChild: NoMovePath, Parent: parent, Place: place}
	if parent != NoMovePath {
		mp.NextSibling = d.MovePaths[parent].FirstChild
		d.MovePaths[parent].FirstChild = mpi
	}
	d.MovePaths = append(d.MovePaths, mp)
	d.PathMap = append(d.PathMap, nil)
	d.InitPathMap = append(d.InitPathMap, nil)
	return mpi
}

// addMovePath returns the child of base for elem, creating it with
// place if needed.
func (b *moveDataBuilder) addMovePath(base MovePathIndex, sub moveSubPath, place func() mir.Place) MovePathIndex {
	k := projKey{base, sub}
	if mpi, ok := b.data.RevLookup.projections[k]; ok {
		return mpi
	}
	mpi := b.newMovePath(base, place())
	b.data.RevLookup.projections[k] = mpi
	return mpi
}

// projectDeeper returns the interned place r.elem.
func projectDeeper(r mir.PlaceRef, elem mir.PlaceElem) mir.Place {
	return mir.Place{Local: r.Local, Projection: mir.NewProjection(r.Projection...).Append(elem)}
}

// movePathFor creates the move paths of place and calls onMove with the
// path moved by a move of place (rustc move_path_for): the union
// containing it if any, or one ConstantIndex path per element of a
// Subslice. Places behind references, raw pointers, types with Drop
// impls and slices get no path of their own.
func (b *moveDataBuilder) movePathFor(place mir.Place, onMove func(MovePathIndex)) {
	base := b.data.RevLookup.FindLocal(place.Local)
	if base == NoMovePath {
		return
	}
	// The first union on the path: moves out of a union move all of it.
	unionPath := NoMovePath
	tcx, decls := b.tcx, b.body.LocalDecls
	it := b.data.RevLookup.unDerefer.iterProjections(place.AsRef())
	for {
		placeRef, elem, ok := it.next()
		if !ok {
			break
		}
		placeTy := mirutil.PlaceRefTyOf(tcx, decls, placeRef).Ty
		if placeTy.HasError() {
			return
		}
		kind, sub, from, to := moveSubPathOf(elem)
		switch kind {
		case subResultSkip:
			continue
		case subResultStop:
			return
		case subResultSubslice:
			// Split the subslice into ConstantIndex paths so that move
			// paths stay disjoint, as drop elaboration expects.
			for {
				_, rest, ok := it.next()
				if !ok {
					break
				}
				if k, _, _, _ := moveSubPathOf(rest); k != subResultSkip {
					bugf("dataflow: projection after subslice in %v", place)
				}
			}
			if placeTy.Kind() != ty.Array {
				bugf("dataflow: from_end: false slice pattern of non-array type %v", placeTy)
			}
			n, ok := placeTy.ArrayLen().TryToTargetUsize()
			if !ok {
				bugf("dataflow: expected subslice projection on fixed-size array %v", placeTy)
			}
			if !b.filter(placeTy.Elem()) {
				return
			}
			for off := from; off < to; off++ {
				pe := mir.ConstantIndexElem(off, n, false)
				mpi := b.addMovePath(base, moveSubPath{subConstantIndex, off}, func() mir.Place {
					return projectDeeper(placeRef, pe)
				})
				onMove(mpi)
			}
			return
		}
		switch sub.kind {
		case subDeref:
			switch placeTy.Kind() {
			case ty.Ref, ty.RawPtr:
				return
			case ty.Adt:
				if !placeTy.AdtDef().IsBox() {
					bugf("dataflow: Adt should be a box type when Place is deref: %v", placeTy)
				}
			default:
				bugf("dataflow: when Place is Deref its type shouldn't be %v", placeTy)
			}
		case subField:
			switch placeTy.Kind() {
			case ty.Adt:
				adt := placeTy.AdtDef()
				if tcx.AdtDestructor(adt.Did) != nil {
					return
				}
				if adt.IsUnion() && unionPath == NoMovePath {
					unionPath = base
				}
			case ty.Closure, ty.CoroutineClosure, ty.Coroutine, ty.Tuple:
			default:
				bugf("dataflow: when Place contains Field its type shouldn't be %v", placeTy)
			}
		case subConstantIndex:
			switch placeTy.Kind() {
			case ty.Slice:
				return
			case ty.Array:
			default:
				bugf("dataflow: unexpected type %v for ConstantIndex", placeTy)
			}
		}
		elemTy := mirutil.PlaceTyFromTy(placeTy).ProjectionTy(tcx, elem).Ty
		if !b.filter(elemTy) {
			return
		}
		if unionPath == NoMovePath {
			base = b.addMovePath(base, sub, func() mir.Place { return projectDeeper(placeRef, elem) })
		}
	}
	if unionPath != NoMovePath {
		onMove(unionPath)
	} else {
		onMove(base)
	}
}

func bugf(format string, args ...any) { base.Bugf(format, args...) }

// createMovePath creates the paths of a place that is overwritten or
// dropped, not moved.
func (b *moveDataBuilder) createMovePath(place mir.Place) {
	b.movePathFor(place, func(MovePathIndex) {})
}

func (b *moveDataBuilder) gatherArgs() {
	for arg := mir.Local(1); int(arg) <= b.body.ArgCount; arg++ {
		path := b.data.RevLookup.FindLocal(arg)
		if path == NoMovePath {
			continue
		}
		init := InitIndex(len(b.data.Inits))
		b.data.Inits = append(b.data.Inits, Init{Path: path, Kind: InitDeep,
			Location: InitLocation{IsArgument: true, Local: arg}})
		b.data.InitPathMap[path] = append(b.data.InitPathMap[path], init)
	}
}

func (b *moveDataBuilder) gatherStatement(stmt *mir.Statement) {
	switch stmt.Kind {
	case mir.StmtAssign:
		if cfd, ok := stmt.Rvalue.(*mir.CopyForDeref); ok {
			local, ok := stmt.Place.AsLocal()
			if !ok || !b.body.LocalDecls[local].IsDerefTemp() {
				bugf("dataflow: CopyForDeref into non deref temp %v", stmt.Place)
			}
			rl := &b.data.RevLookup
			rl.unDerefer.insert(len(b.body.LocalDecls), local, cfd.Place.AsRef())
			baseLocal := rl.unDerefer.derefChain(local)[0].Local
			rl.locals[local] = rl.locals[baseLocal]
			return
		}
		b.createMovePath(stmt.Place)
		b.gatherInit(stmt.Place.AsRef(), InitDeep)
		b.gatherRvalue(stmt.Rvalue)
	case mir.StmtStorageDead:
		// Deref temps don't actually move anything.
		if !b.body.LocalDecls[stmt.Local].IsDerefTemp() {
			b.gatherMove(mir.PlaceFromLocal(stmt.Local))
		}
	case mir.StmtSetDiscriminant:
		base.Bugf("dataflow: SetDiscriminant should not exist before drop elaboration (%v)", b.loc)
	case mir.StmtStorageLive, mir.StmtIntrinsic, mir.StmtConstEvalCounter, mir.StmtNop:
	default:
		base.Bugf("dataflow: unknown statement kind %d", stmt.Kind)
	}
}

func (b *moveDataBuilder) gatherRvalue(rv mir.Rvalue) {
	switch rv := rv.(type) {
	case *mir.ThreadLocalRef, *mir.Ref, *mir.Reborrow, *mir.RawPtr, *mir.Discriminant:
	case *mir.Use:
		b.gatherOperand(&rv.Operand)
	case *mir.Repeat:
		b.gatherOperand(&rv.Operand)
	case *mir.Cast:
		b.gatherOperand(&rv.Operand)
	case *mir.UnaryOp:
		b.gatherOperand(&rv.Operand)
	case *mir.WrapUnsafeBinder:
		b.gatherOperand(&rv.Operand)
	case *mir.BinaryOp:
		b.gatherOperand(&rv.Lhs)
		b.gatherOperand(&rv.Rhs)
	case *mir.Aggregate:
		for i := range rv.Operands {
			b.gatherOperand(&rv.Operands[i])
		}
	case *mir.CopyForDeref:
		base.Bugf("dataflow: CopyForDeref rvalue outside a deref temp assignment")
	default:
		base.Bugf("dataflow: unknown rvalue %T", rv)
	}
}

func (b *moveDataBuilder) gatherTerminator(term *mir.Terminator) {
	switch k := term.Kind.(type) {
	case *mir.Goto, *mir.Return, *mir.UnwindResume, *mir.UnwindTerminate, *mir.CoroutineDrop,
		*mir.Unreachable, *mir.Drop:
		// Returning moves the return place into the caller's destination,
		// but nothing can observe it afterwards.
	case *mir.Assert:
		b.gatherOperand(&k.Cond)
	case *mir.SwitchInt:
		b.gatherOperand(&k.Discr)
	case *mir.Yield:
		b.gatherOperand(&k.Value)
		b.createMovePath(k.ResumeArg)
		b.gatherInit(k.ResumeArg.AsRef(), InitDeep)
	case *mir.Call:
		b.gatherOperand(&k.Func)
		for i := range k.Args {
			b.gatherOperand(&k.Args[i].Node)
		}
		if k.Target != mir.NoBlock {
			b.createMovePath(k.Destination)
			b.gatherInit(k.Destination.AsRef(), InitNonPanicPathOnly)
		}
	case *mir.TailCall:
		b.gatherOperand(&k.Func)
		for i := range k.Args {
			b.gatherOperand(&k.Args[i].Node)
		}
	case *mir.InlineAsm:
		for i := range k.Operands {
			op := &k.Operands[i]
			switch op.Kind {
			case mir.AsmOpIn:
				b.gatherOperand(&op.Value)
			case mir.AsmOpOut:
				if op.HasPlace {
					b.createMovePath(op.Place)
					b.gatherInit(op.Place.AsRef(), InitDeep)
				}
			case mir.AsmOpInOut:
				b.gatherOperand(&op.Value)
				if op.HasPlace {
					b.createMovePath(op.Place)
					b.gatherInit(op.Place.AsRef(), InitDeep)
				}
			}
		}
	default:
		base.Bugf("dataflow: unknown terminator %T", term.Kind)
	}
}

func (b *moveDataBuilder) gatherOperand(op *mir.Operand) {
	if op.Kind == mir.OpMove {
		b.gatherMove(op.Place)
	}
}

func (b *moveDataBuilder) gatherMove(place mir.Place) {
	b.movePathFor(place, func(mpi MovePathIndex) { b.recordMove(mpi) })
}

func (b *moveDataBuilder) recordMove(path MovePathIndex) {
	d := &b.data
	mo := MoveOutIndex(len(d.MoveOuts))
	d.MoveOuts = append(d.MoveOuts, MoveOut{Path: path, Source: b.loc})
	d.PathMap[path] = append(d.PathMap[path], mo)
	at := d.LocMap.At(b.loc)
	*at = append(*at, mo)
}

func (b *moveDataBuilder) gatherInit(place mir.PlaceRef, kind InitKind) {
	// An assignment to a union field initializes the whole union.
	if baseRef, elem, ok := place.LastProjection(); ok && elem.Kind == mir.ProjField {
		if mirutil.PlaceRefTyOf(b.tcx, b.body.LocalDecls, baseRef).Ty.IsUnion() {
			place = baseRef
		}
	}
	lr := b.data.RevLookup.Find(place)
	if !lr.Exact {
		return
	}
	d := &b.data
	init := InitIndex(len(d.Inits))
	d.Inits = append(d.Inits, Init{Path: lr.Path, Kind: kind,
		Location: InitLocation{Location: b.loc}})
	d.InitPathMap[lr.Path] = append(d.InitPathMap[lr.Path], init)
	at := d.InitLocMap.At(b.loc)
	*at = append(*at, init)
}
