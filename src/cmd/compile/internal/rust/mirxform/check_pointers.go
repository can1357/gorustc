package mirxform

import (
	"slices"

	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/mirutil"
	"cmd/compile/internal/rust/ty"
)

// pointerCheck is the condition of a pointer check (true when the access
// is fine) and the panic raised otherwise (rustc PointerCheck).
type pointerCheck struct {
	cond mir.Operand
	msg  *mir.AssertKind
}

// pointerCheckInserter appends the statements computing a pointer check
// for an access in context ctx through pointer (a raw pointer to
// pointeeTy) to *stmts, pushing the locals it needs onto *decls (rustc's
// `on_finding` callback).
type pointerCheckInserter func(tcx *middle.Ctxt, pointer mir.Place, pointeeTy *ty.Ty, ctx mir.PlaceContext, decls *[]mir.LocalDecl, stmts *[]mir.Statement, si mir.SourceInfo) pointerCheck

// checkPointers inserts, before every statement that reads or writes
// through a raw pointer to a sized type not in excluded (the element type
// for arrays), a block that computes the check onFinding builds and
// asserts it, panicking with a nounwind panic otherwise (rustc
// check_pointers). With followProjections, borrows of a place through
// the pointer check the borrowed place's type instead of the pointee.
func checkPointers(tcx *middle.Ctxt, body *mir.Body, excluded []*ty.Ty, onFinding pointerCheckInserter, followProjections bool) {
	// The checks panic: without a panic implementation, inserting them
	// could make valid code fail to compile.
	if _, ok := tcx.LangItem(middle.LangItemPanicImpl); !ok {
		return
	}
	env := bodyTypingEnv(tcx, body)
	blocks := body.BasicBlocks.Mut()
	// Inserting blocks changes the locations after the insertion point;
	// iterating backwards only ever changes locations already handled.
	for b := len(blocks) - 1; b >= 0; b-- {
		block := mir.BasicBlock(b)
		for si := len(blocks[b].Statements) - 1; si >= 0; si-- {
			loc := mir.Location{Block: block, StatementIndex: si}
			s := &blocks[b].Statements[si]
			sourceInfo := s.SourceInfo
			f := &pointerFinder{tcx: tcx, decls: body.LocalDecls, env: env, excluded: excluded, followProjections: followProjections}
			mir.WalkStatement(f, s, loc)
			for _, p := range f.pointers {
				var newBlock mir.BasicBlock
				blocks, newBlock = splitBlock(blocks, loc)
				d := &blocks[b]
				c := onFinding(tcx, p.pointer, p.pointeeTy, p.ctx, &body.LocalDecls, &d.Statements, sourceInfo)
				d.Terminator = &mir.Terminator{SourceInfo: sourceInfo, Kind: &mir.Assert{
					Cond: c.cond, Expected: true, Target: newBlock, Msg: c.msg,
					// The panic functions of the checks are nounwind:
					// unwinding out of unsafe code could turn a failed
					// UB check into worse UB.
					Unwind: mir.UnwindActionUnreachable,
				}}
			}
		}
	}
	body.BasicBlocks.SetBlocks(blocks)
}

// foundPointer is a raw pointer access found by pointerFinder.
type foundPointer struct {
	pointer   mir.Place
	pointeeTy *ty.Ty
	ctx       mir.PlaceContext
}

// pointerFinder collects the accesses through raw pointers to sized types
// of one statement (rustc PointerFinder).
type pointerFinder struct {
	mir.VisitorBase
	tcx               *middle.Ctxt
	decls             []mir.LocalDecl
	env               ty.TypingEnv
	excluded          []*ty.Ty
	followProjections bool
	pointers          []foundPointer
}

func (f *pointerFinder) VisitPlace(place *mir.Place, ctx mir.PlaceContext, _ mir.Location) {
	// Only reads and writes, and borrows.
	switch ctx {
	case mir.CtxStore, mir.CtxCall, mir.CtxYield, mir.CtxDrop, mir.CtxBorrow,
		mir.CtxCopy, mir.CtxMove, mir.CtxSharedBorrow:
	default:
		return
	}
	if !place.IsIndirect() {
		return
	}
	pointer := mir.PlaceFromLocal(place.Local)
	pointerTy := f.decls[place.Local].Ty
	// Only places based on raw pointers are checked.
	if pointerTy.Kind() != ty.RawPtr {
		return
	}
	pointeeTy := pointerTy.Elem()
	// A borrow of a field projection checks the field type.
	if f.followProjections && (ctx == mir.CtxSharedBorrow || ctx == mir.CtxBorrow) {
		pointeeTy = mirutil.PlaceTyOf(f.tcx, f.decls, *place).Ty
	}
	// Only sized pointees are supported.
	if !f.tcx.IsSized(f.env, pointeeTy) {
		return
	}
	elemTy := pointeeTy
	if pointeeTy.Kind() == ty.Array {
		elemTy = pointeeTy.Elem()
	}
	if slices.Contains(f.excluded, elemTy) {
		return
	}
	f.pointers = append(f.pointers, foundPointer{pointer, pointeeTy, ctx})
}

// splitBlock moves the statements of loc's block from loc on and its
// terminator into a new block, returning the grown block list and the new
// block (rustc split_block).
func splitBlock(blocks []mir.BasicBlockData, loc mir.Location) ([]mir.BasicBlockData, mir.BasicBlock) {
	d := &blocks[loc.Block]
	tail := slices.Clone(d.Statements[loc.StatementIndex:])
	newData := mir.BasicBlockData{Statements: tail, Terminator: d.Terminator, IsCleanup: d.IsCleanup}
	d.Statements = d.Statements[:loc.StatementIndex:loc.StatementIndex]
	d.Terminator = nil
	blocks = append(blocks, newData)
	return blocks, mir.BasicBlock(len(blocks) - 1)
}

// localWithSourceInfo is rustc LocalDecl::with_source_info.
func localWithSourceInfo(t *ty.Ty, si mir.SourceInfo) mir.LocalDecl {
	return mir.LocalDecl{Mutability: ty.Mut, Ty: t, SourceInfo: si}
}

// pushDecl appends a local to *decls and returns it as a place.
func pushDecl(decls *[]mir.LocalDecl, t *ty.Ty, si mir.SourceInfo) mir.Place {
	*decls = append(*decls, localWithSourceInfo(t, si))
	return mir.PlaceFromLocal(mir.Local(len(*decls) - 1))
}

// usizeConst returns the usize constant v at span.
func usizeConst(v uint64, si mir.SourceInfo) mir.Operand {
	return mir.ConstantOf(&mir.ConstOperand{Span: si.Span, Const: mir.UsizeConst(v)})
}
