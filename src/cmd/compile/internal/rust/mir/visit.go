package mir

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/ty"
)

// PlaceContext says how a place or local is used (rustc PlaceContext with
// its NonMutatingUse / MutatingUse / NonUse sub-enums flattened). Fake
// borrows, place mentions and user type ascriptions do not exist in this
// MIR.
type PlaceContext uint8

const (
	// Non-mutating uses.
	CtxInspect PlaceContext = iota
	CtxCopy
	CtxMove
	CtxSharedBorrow
	CtxRawBorrow
	CtxProjection

	// Mutating uses.
	CtxStore
	CtxSetDiscriminant
	CtxAsmOutput
	CtxCall
	CtxYield
	CtxDrop
	CtxBorrow
	CtxMutRawBorrow
	CtxMutProjection

	// Non-uses.
	CtxStorageLive
	CtxStorageDead
	CtxVarDebugInfo
)

var placeContextNames = [...]string{
	"NonMutatingUse(Inspect)", "NonMutatingUse(Copy)", "NonMutatingUse(Move)", "NonMutatingUse(SharedBorrow)",
	"NonMutatingUse(RawBorrow)", "NonMutatingUse(Projection)",
	"MutatingUse(Store)", "MutatingUse(SetDiscriminant)", "MutatingUse(AsmOutput)", "MutatingUse(Call)",
	"MutatingUse(Yield)", "MutatingUse(Drop)", "MutatingUse(Borrow)", "MutatingUse(RawBorrow)", "MutatingUse(Projection)",
	"NonUse(StorageLive)", "NonUse(StorageDead)", "NonUse(VarDebugInfo)",
}

func (c PlaceContext) String() string { return placeContextNames[c] }

// IsMutatingUse reports whether the use may change the value.
func (c PlaceContext) IsMutatingUse() bool { return c >= CtxStore && c <= CtxMutProjection }

// IsNonMutatingUse reports whether c is a read-only use.
func (c PlaceContext) IsNonMutatingUse() bool { return c <= CtxProjection }

// IsUse reports whether c is a use (not a storage marker or debuginfo).
func (c PlaceContext) IsUse() bool { return c < CtxStorageLive }

// IsDrop reports whether c is a drop.
func (c PlaceContext) IsDrop() bool { return c == CtxDrop }

// IsBorrow reports whether c is a shared or mutable borrow.
func (c PlaceContext) IsBorrow() bool { return c == CtxSharedBorrow || c == CtxBorrow }

// IsAddressOf reports whether c is a raw borrow.
func (c PlaceContext) IsAddressOf() bool { return c == CtxRawBorrow || c == CtxMutRawBorrow }

// MayObserveAddress reports whether c may reveal the place's address.
func (c PlaceContext) MayObserveAddress() bool {
	switch c {
	case CtxSharedBorrow, CtxRawBorrow, CtxDrop, CtxBorrow, CtxMutRawBorrow, CtxAsmOutput:
		return true
	}
	return false
}

// IsStorageMarker reports whether c is StorageLive or StorageDead.
func (c PlaceContext) IsStorageMarker() bool { return c == CtxStorageLive || c == CtxStorageDead }

// IsPlaceAssignment reports whether c writes the whole place.
func (c PlaceContext) IsPlaceAssignment() bool {
	return c == CtxStore || c == CtxCall || c == CtxAsmOutput
}

// TyContextKind says where a visited type appears.
type TyContextKind uint8

const (
	// TyCtxLocalDecl: the type of local Local.
	TyCtxLocalDecl TyContextKind = iota
	// TyCtxReturnTy: the return type.
	TyCtxReturnTy
	// TyCtxYieldTy: the coroutine yield type.
	TyCtxYieldTy
	// TyCtxResumeTy: the coroutine resume type.
	TyCtxResumeTy
	// TyCtxLocation: a type at Location.
	TyCtxLocation
)

// TyContext is where a visited type appears (rustc TyContext).
type TyContext struct {
	Kind       TyContextKind
	Local      Local
	SourceInfo SourceInfo
	Location   Location
}

func tyAt(loc Location) TyContext { return TyContext{Kind: TyCtxLocation, Location: loc} }

// Visitor is a read-only MIR visitor (rustc mir::visit::Visitor). Every
// implementation embeds [VisitorBase], which supplies the default
// behavior of each method: walking into the children, as rustc's super_*
// methods do. Override a method to intercept a node, and call the
// matching Super* function to continue the default walk. Start a walk
// with one of the Walk* functions (which bind the base to v).
type Visitor interface {
	VisitBody(b *Body)
	VisitBasicBlockData(bb BasicBlock, d *BasicBlockData)
	VisitSourceScopeData(d *SourceScopeData)
	VisitStatement(s *Statement, loc Location)
	VisitAssign(place *Place, rv Rvalue, loc Location)
	VisitTerminator(t *Terminator, loc Location)
	VisitAssertMessage(msg *AssertKind, loc Location)
	VisitRvalue(rv Rvalue, loc Location)
	VisitOperand(op *Operand, loc Location)
	VisitPlace(place *Place, ctx PlaceContext, loc Location)
	VisitProjectionElem(base PlaceRef, elem PlaceElem, ctx PlaceContext, loc Location)
	VisitConstOperand(c *ConstOperand, loc Location)
	VisitTyConst(c *ty.Const, loc Location)
	VisitTy(t *ty.Ty, ctx TyContext)
	VisitArgs(args ty.GenericArgs, loc Location)
	VisitLocalDecl(l Local, d *LocalDecl)
	VisitVarDebugInfo(v *VarDebugInfo)
	VisitLocal(l Local, ctx PlaceContext, loc Location)
	VisitSourceInfo(si *SourceInfo)
	VisitSpan(sp base.Span)
	VisitSourceScope(s SourceScope)
	visitorBase() *VisitorBase
}

// VisitorBase provides the default (walking) implementation of every
// [Visitor] method. Embed it in visitor types.
type VisitorBase struct{ self Visitor }

func (b *VisitorBase) visitorBase() *VisitorBase { return b }

func bindVisitor(v Visitor) Visitor {
	if b := v.visitorBase(); b.self == nil {
		b.self = v
	}
	return v
}

// WalkBody visits b with v.
func WalkBody(v Visitor, b *Body) { bindVisitor(v).VisitBody(b) }

// WalkBasicBlock visits block bb of b with v.
func WalkBasicBlock(v Visitor, b *Body, bb BasicBlock) {
	bindVisitor(v).VisitBasicBlockData(bb, b.Block(bb))
}

// WalkStatement visits s at loc with v.
func WalkStatement(v Visitor, s *Statement, loc Location) { bindVisitor(v).VisitStatement(s, loc) }

// WalkTerminator visits t at loc with v.
func WalkTerminator(v Visitor, t *Terminator, loc Location) { bindVisitor(v).VisitTerminator(t, loc) }

// WalkRvalue visits rv at loc with v.
func WalkRvalue(v Visitor, rv Rvalue, loc Location) { bindVisitor(v).VisitRvalue(rv, loc) }

// WalkOperand visits op at loc with v.
func WalkOperand(v Visitor, op *Operand, loc Location) { bindVisitor(v).VisitOperand(op, loc) }

// WalkPlace visits place at loc in ctx with v.
func WalkPlace(v Visitor, place *Place, ctx PlaceContext, loc Location) {
	bindVisitor(v).VisitPlace(place, ctx, loc)
}

// WalkLocation visits the statement or terminator at loc (rustc
// visit_location).
func WalkLocation(v Visitor, b *Body, loc Location) {
	bindVisitor(v)
	bd := b.Block(loc.Block)
	if loc.StatementIndex == len(bd.Statements) {
		if bd.Terminator != nil {
			v.VisitTerminator(bd.Terminator, loc)
		}
		return
	}
	v.VisitStatement(&bd.Statements[loc.StatementIndex], loc)
}

func (b *VisitorBase) VisitBody(body *Body) { SuperBody(b.self, body) }
func (b *VisitorBase) VisitBasicBlockData(bb BasicBlock, d *BasicBlockData) {
	SuperBasicBlockData(b.self, bb, d)
}
func (b *VisitorBase) VisitSourceScopeData(d *SourceScopeData) { SuperSourceScopeData(b.self, d) }
func (b *VisitorBase) VisitStatement(s *Statement, loc Location) {
	SuperStatement(b.self, s, loc)
}
func (b *VisitorBase) VisitAssign(p *Place, rv Rvalue, loc Location) {
	SuperAssign(b.self, p, rv, loc)
}
func (b *VisitorBase) VisitTerminator(t *Terminator, loc Location) {
	SuperTerminator(b.self, t, loc)
}
func (b *VisitorBase) VisitAssertMessage(m *AssertKind, loc Location) {
	SuperAssertMessage(b.self, m, loc)
}
func (b *VisitorBase) VisitRvalue(rv Rvalue, loc Location)    { SuperRvalue(b.self, rv, loc) }
func (b *VisitorBase) VisitOperand(op *Operand, loc Location) { SuperOperand(b.self, op, loc) }
func (b *VisitorBase) VisitPlace(p *Place, ctx PlaceContext, loc Location) {
	SuperPlace(b.self, p, ctx, loc)
}
func (b *VisitorBase) VisitProjectionElem(base PlaceRef, e PlaceElem, ctx PlaceContext, loc Location) {
	SuperProjectionElem(b.self, base, e, ctx, loc)
}
func (b *VisitorBase) VisitConstOperand(c *ConstOperand, loc Location) {
	SuperConstOperand(b.self, c, loc)
}
func (b *VisitorBase) VisitTyConst(*ty.Const, Location)         {}
func (b *VisitorBase) VisitTy(*ty.Ty, TyContext)                {}
func (b *VisitorBase) VisitArgs(ty.GenericArgs, Location)       {}
func (b *VisitorBase) VisitLocalDecl(l Local, d *LocalDecl)     { SuperLocalDecl(b.self, l, d) }
func (b *VisitorBase) VisitVarDebugInfo(v *VarDebugInfo)        { SuperVarDebugInfo(b.self, v) }
func (b *VisitorBase) VisitLocal(Local, PlaceContext, Location) {}
func (b *VisitorBase) VisitSourceInfo(si *SourceInfo)           { SuperSourceInfo(b.self, si) }
func (b *VisitorBase) VisitSpan(base.Span)                      {}
func (b *VisitorBase) VisitSourceScope(SourceScope)             {}

// SuperBody walks a body: coroutine types, debug info, blocks, scopes,
// return type, local decls, span, required consts (rustc super_body).
func SuperBody(v Visitor, b *Body) {
	if c := b.Coroutine; c != nil {
		if c.YieldTy != nil {
			v.VisitTy(c.YieldTy, TyContext{Kind: TyCtxYieldTy, SourceInfo: OutermostSourceInfo(b.Span)})
		}
		if c.ResumeTy != nil {
			v.VisitTy(c.ResumeTy, TyContext{Kind: TyCtxResumeTy, SourceInfo: OutermostSourceInfo(b.Span)})
		}
	}
	for i := range b.VarDebugInfo {
		v.VisitVarDebugInfo(&b.VarDebugInfo[i])
	}
	for i := range b.BasicBlocks.All() {
		v.VisitBasicBlockData(BasicBlock(i), b.BasicBlocks.Get(BasicBlock(i)))
	}
	for i := range b.SourceScopes {
		v.VisitSourceScopeData(&b.SourceScopes[i])
	}
	v.VisitTy(b.ReturnTy(), TyContext{Kind: TyCtxReturnTy, SourceInfo: OutermostSourceInfo(b.Span)})
	for i := range b.LocalDecls {
		v.VisitLocalDecl(Local(i), &b.LocalDecls[i])
	}
	v.VisitSpan(b.Span)
	for i := range b.RequiredConsts {
		v.VisitConstOperand(&b.RequiredConsts[i], StartLocation)
	}
}

// SuperBasicBlockData visits the statements then the terminator.
func SuperBasicBlockData(v Visitor, bb BasicBlock, d *BasicBlockData) {
	for i := range d.Statements {
		v.VisitStatement(&d.Statements[i], Location{bb, i})
	}
	if d.Terminator != nil {
		v.VisitTerminator(d.Terminator, Location{bb, len(d.Statements)})
	}
}

// SuperSourceScopeData visits a scope's span, parents and inlined callee.
func SuperSourceScopeData(v Visitor, d *SourceScopeData) {
	v.VisitSpan(d.Span)
	if d.ParentScope != NoSourceScope {
		v.VisitSourceScope(d.ParentScope)
	}
	if in := d.Inlined; in != nil {
		v.VisitSpan(in.CallSite)
		if t := in.Instance.Def.Ty; t != nil {
			v.VisitTy(t, tyAt(StartLocation))
		}
		if t := in.Instance.Def.Ty2; t != nil {
			v.VisitTy(t, tyAt(StartLocation))
		}
		v.VisitArgs(in.Instance.Args, StartLocation)
	}
	if d.InlinedParentScope != NoSourceScope {
		v.VisitSourceScope(d.InlinedParentScope)
	}
}

// SuperStatement visits the parts of a statement with their contexts.
func SuperStatement(v Visitor, s *Statement, loc Location) {
	v.VisitSourceInfo(&s.SourceInfo)
	switch s.Kind {
	case StmtAssign:
		v.VisitAssign(&s.Place, s.Rvalue, loc)
	case StmtSetDiscriminant:
		v.VisitPlace(&s.Place, CtxSetDiscriminant, loc)
	case StmtStorageLive:
		v.VisitLocal(s.Local, CtxStorageLive, loc)
	case StmtStorageDead:
		v.VisitLocal(s.Local, CtxStorageDead, loc)
	case StmtIntrinsic:
		v.VisitOperand(&s.Intrinsic.Src, loc)
		if s.Intrinsic.Kind == IntrinsicCopyNonOverlapping {
			v.VisitOperand(&s.Intrinsic.Dst, loc)
			v.VisitOperand(&s.Intrinsic.Count, loc)
		}
	}
}

// SuperAssign visits the destination (Store) then the rvalue.
func SuperAssign(v Visitor, p *Place, rv Rvalue, loc Location) {
	v.VisitPlace(p, CtxStore, loc)
	v.VisitRvalue(rv, loc)
}

// SuperTerminator visits the parts of a terminator with their contexts.
func SuperTerminator(v Visitor, t *Terminator, loc Location) {
	v.VisitSourceInfo(&t.SourceInfo)
	switch k := t.Kind.(type) {
	case *Return:
		v.VisitLocal(ReturnPlace, CtxMove, loc)
	case *SwitchInt:
		v.VisitOperand(&k.Discr, loc)
	case *Drop:
		v.VisitPlace(&k.Place, CtxDrop, loc)
	case *Call:
		v.VisitSpan(k.FnSpan)
		v.VisitOperand(&k.Func, loc)
		for i := range k.Args {
			v.VisitOperand(&k.Args[i].Node, loc)
		}
		v.VisitPlace(&k.Destination, CtxCall, loc)
	case *TailCall:
		v.VisitSpan(k.FnSpan)
		v.VisitOperand(&k.Func, loc)
		for i := range k.Args {
			v.VisitOperand(&k.Args[i].Node, loc)
		}
	case *Assert:
		v.VisitOperand(&k.Cond, loc)
		v.VisitAssertMessage(k.Msg, loc)
	case *Yield:
		v.VisitOperand(&k.Value, loc)
		v.VisitPlace(&k.ResumeArg, CtxYield, loc)
	case *InlineAsm:
		for i := range k.Operands {
			op := &k.Operands[i]
			switch op.Kind {
			case AsmOpIn:
				v.VisitOperand(&op.Value, loc)
			case AsmOpOut:
				if op.HasPlace {
					v.VisitPlace(&op.Place, CtxAsmOutput, loc)
				}
			case AsmOpInOut:
				v.VisitOperand(&op.Value, loc)
				if op.HasPlace {
					v.VisitPlace(&op.Place, CtxAsmOutput, loc)
				}
			case AsmOpConst, AsmOpSymFn:
				v.VisitConstOperand(op.Const, loc)
			}
		}
	}
}

// assertOperands returns how many of A, B an assert message uses.
func assertOperands(k AssertKindTag) int {
	switch k {
	case AssertBoundsCheck, AssertOverflow, AssertMisalignedPointerDereference:
		return 2
	case AssertOverflowNeg, AssertDivisionByZero, AssertRemainderByZero, AssertInvalidEnumConstruction:
		return 1
	}
	return 0
}

// SuperAssertMessage visits the operands of an assert message.
func SuperAssertMessage(v Visitor, m *AssertKind, loc Location) {
	n := assertOperands(m.Kind)
	if n >= 1 {
		v.VisitOperand(&m.A, loc)
	}
	if n == 2 {
		v.VisitOperand(&m.B, loc)
	}
}

// SuperRvalue visits the parts of an rvalue with their contexts.
func SuperRvalue(v Visitor, rv Rvalue, loc Location) {
	switch rv := rv.(type) {
	case *Use:
		v.VisitOperand(&rv.Operand, loc)
	case *Repeat:
		v.VisitOperand(&rv.Operand, loc)
		v.VisitTyConst(rv.Count, loc)
	case *ThreadLocalRef:
	case *Ref:
		ctx := CtxSharedBorrow
		if rv.Kind == BorrowMut {
			ctx = CtxBorrow
		}
		v.VisitPlace(&rv.Place, ctx, loc)
	case *Reborrow:
		v.VisitTy(rv.Ty, tyAt(loc))
		ctx := CtxSharedBorrow
		if rv.Mutability == ty.Mut {
			ctx = CtxBorrow
		}
		v.VisitPlace(&rv.Place, ctx, loc)
	case *CopyForDeref:
		v.VisitPlace(&rv.Place, CtxInspect, loc)
	case *RawPtr:
		ctx := CtxRawBorrow
		switch rv.Kind {
		case RawPtrMut:
			ctx = CtxMutRawBorrow
		case RawPtrFakeForPtrMetadata:
			ctx = CtxInspect
		}
		v.VisitPlace(&rv.Place, ctx, loc)
	case *Cast:
		v.VisitOperand(&rv.Operand, loc)
		v.VisitTy(rv.Ty, tyAt(loc))
	case *BinaryOp:
		v.VisitOperand(&rv.Lhs, loc)
		v.VisitOperand(&rv.Rhs, loc)
	case *UnaryOp:
		v.VisitOperand(&rv.Operand, loc)
	case *Discriminant:
		v.VisitPlace(&rv.Place, CtxInspect, loc)
	case *Aggregate:
		switch rv.Kind.Kind {
		case AggArray, AggRawPtr:
			v.VisitTy(rv.Kind.Ty, tyAt(loc))
		case AggAdt, AggClosure, AggCoroutine, AggCoroutineClosure:
			v.VisitArgs(rv.Kind.Args, loc)
		}
		for i := range rv.Operands {
			v.VisitOperand(&rv.Operands[i], loc)
		}
	case *WrapUnsafeBinder:
		v.VisitOperand(&rv.Operand, loc)
		v.VisitTy(rv.Ty, tyAt(loc))
	default:
		base.Bugf("mir: SuperRvalue of %T", rv)
	}
}

// SuperOperand visits the place (Copy/Move context) or constant.
func SuperOperand(v Visitor, op *Operand, loc Location) {
	switch op.Kind {
	case OpCopy:
		v.VisitPlace(&op.Place, CtxCopy, loc)
	case OpMove:
		v.VisitPlace(&op.Place, CtxMove, loc)
	case OpConstant:
		v.VisitConstOperand(op.Const, loc)
	}
}

// SuperPlace visits the base local (with a Projection context if the
// place has projections and ctx is a use) and the projections from the
// outermost in.
func SuperPlace(v Visitor, p *Place, ctx PlaceContext, loc Location) {
	elems := p.Projection.Slice()
	if len(elems) > 0 && ctx.IsUse() {
		if ctx.IsMutatingUse() {
			ctx = CtxMutProjection
		} else {
			ctx = CtxProjection
		}
	}
	v.VisitLocal(p.Local, ctx, loc)
	for i := len(elems) - 1; i >= 0; i-- {
		v.VisitProjectionElem(PlaceRef{p.Local, elems[:i]}, elems[i], ctx, loc)
	}
}

// SuperProjectionElem visits the type or index local of a projection.
func SuperProjectionElem(v Visitor, _ PlaceRef, e PlaceElem, ctx PlaceContext, loc Location) {
	switch e.Kind {
	case ProjField, ProjOpaqueCast, ProjUnwrapUnsafeBinder:
		v.VisitTy(e.Ty, tyAt(loc))
	case ProjIndex:
		if ctx.IsUse() {
			ctx = CtxCopy
		}
		v.VisitLocal(e.Local, ctx, loc)
	}
}

// SuperConstOperand visits the span and the constant's type or ty::Const.
func SuperConstOperand(v Visitor, c *ConstOperand, loc Location) {
	v.VisitSpan(c.Span)
	if c.Const.Kind == ConstTy {
		v.VisitTyConst(c.Const.TyConst, loc)
	} else {
		v.VisitTy(c.Const.Ty, tyAt(loc))
	}
}

// SuperLocalDecl visits the declaration's source info and type.
func SuperLocalDecl(v Visitor, l Local, d *LocalDecl) {
	v.VisitSourceInfo(&d.SourceInfo)
	v.VisitTy(d.Ty, TyContext{Kind: TyCtxLocalDecl, Local: l, SourceInfo: d.SourceInfo})
}

// SuperVarDebugInfo visits the fragment types and the value.
func SuperVarDebugInfo(v Visitor, d *VarDebugInfo) {
	v.VisitSourceInfo(&d.SourceInfo)
	if c := d.Composite; c != nil {
		v.VisitTy(c.Ty, tyAt(StartLocation))
		for _, e := range c.Projection {
			if e.Kind != ProjField {
				base.Bugf("mir: non-field projection in debuginfo fragment")
			}
			v.VisitTy(e.Ty, tyAt(StartLocation))
		}
	}
	if d.Const != nil {
		v.VisitConstOperand(d.Const, StartLocation)
	} else {
		v.VisitPlace(&d.Place, CtxVarDebugInfo, StartLocation)
	}
}

// SuperSourceInfo visits the span and scope.
func SuperSourceInfo(v Visitor, si *SourceInfo) {
	v.VisitSpan(si.Span)
	v.VisitSourceScope(si.Scope)
}

// VisitPlacesWith calls f for every place and local use in b (rustc
// VisitPlacesWith): locals visited alone are reported as places without
// projections; Index locals of projections are reported too.
func VisitPlacesWith(b *Body, f func(p Place, ctx PlaceContext)) {
	WalkBody(&placesWith{f: f}, b)
}

type placesWith struct {
	VisitorBase
	f func(Place, PlaceContext)
}

func (p *placesWith) VisitLocal(l Local, ctx PlaceContext, _ Location) { p.f(PlaceFromLocal(l), ctx) }

func (p *placesWith) VisitPlace(pl *Place, ctx PlaceContext, loc Location) {
	p.f(*pl, ctx)
	elems := pl.Projection.Slice()
	for i := len(elems) - 1; i >= 0; i-- {
		p.VisitProjectionElem(PlaceRef{pl.Local, elems[:i]}, elems[i], ctx, loc)
	}
}
