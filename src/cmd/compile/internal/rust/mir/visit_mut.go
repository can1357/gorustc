package mir

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/ty"
)

// MutVisitor is a MIR visitor that may rewrite what it visits (rustc
// mir::visit::MutVisitor). Every implementation embeds [MutVisitorBase],
// which supplies the default walking behavior; override methods to
// intercept nodes and call the matching SuperMut* function to continue.
// Leaves are passed by pointer so they can be replaced: locals, types,
// type-system constants, generic args, spans, scopes, rvalues. Place
// projections are rewritten through ProcessProjectionElem and reinterned.
type MutVisitor interface {
	VisitBody(b *Body)
	VisitBasicBlockData(bb BasicBlock, d *BasicBlockData)
	VisitSourceScopeData(d *SourceScopeData)
	VisitStatement(s *Statement, loc Location)
	VisitAssign(place *Place, rv *Rvalue, loc Location)
	VisitTerminator(t *Terminator, loc Location)
	VisitAssertMessage(msg *AssertKind, loc Location)
	VisitRvalue(rv *Rvalue, loc Location)
	VisitOperand(op *Operand, loc Location)
	VisitPlace(place *Place, ctx PlaceContext, loc Location)
	// ProcessProjectionElem returns a replacement for e, or false to
	// keep it.
	ProcessProjectionElem(e PlaceElem, loc Location) (PlaceElem, bool)
	VisitConstOperand(c *ConstOperand, loc Location)
	VisitTyConst(c **ty.Const, loc Location)
	VisitTy(t **ty.Ty, ctx TyContext)
	VisitArgs(args *ty.GenericArgs, loc Location)
	VisitLocalDecl(l Local, d *LocalDecl)
	VisitVarDebugInfo(v *VarDebugInfo)
	VisitLocal(l *Local, ctx PlaceContext, loc Location)
	VisitSourceInfo(si *SourceInfo)
	VisitSpan(sp *base.Span)
	VisitSourceScope(s *SourceScope)
	mutVisitorBase() *MutVisitorBase
}

// MutVisitorBase provides the default implementation of every
// [MutVisitor] method.
type MutVisitorBase struct{ self MutVisitor }

func (b *MutVisitorBase) mutVisitorBase() *MutVisitorBase { return b }

func bindMutVisitor(v MutVisitor) MutVisitor {
	if b := v.mutVisitorBase(); b.self == nil {
		b.self = v
	}
	return v
}

// WalkBodyMut visits b with v, invalidating the CFG caches (rustc
// visit_body on a MutVisitor).
func WalkBodyMut(v MutVisitor, b *Body) {
	b.BasicBlocks.Invalidate()
	bindMutVisitor(v).VisitBody(b)
}

// WalkBodyMutPreservesCfg visits b with v; v must not change the CFG
// (rustc visit_body_preserves_cfg).
func WalkBodyMutPreservesCfg(v MutVisitor, b *Body) { bindMutVisitor(v).VisitBody(b) }

// WalkStatementMut visits s at loc with v.
func WalkStatementMut(v MutVisitor, s *Statement, loc Location) {
	bindMutVisitor(v).VisitStatement(s, loc)
}

// WalkTerminatorMut visits t at loc with v.
func WalkTerminatorMut(v MutVisitor, t *Terminator, loc Location) {
	bindMutVisitor(v).VisitTerminator(t, loc)
}

// WalkBasicBlockMut visits block bb of b with v.
func WalkBasicBlockMut(v MutVisitor, b *Body, bb BasicBlock) {
	bindMutVisitor(v).VisitBasicBlockData(bb, b.BasicBlocks.Get(bb))
}

// WalkOperandMut visits op at loc with v.
func WalkOperandMut(v MutVisitor, op *Operand, loc Location) {
	bindMutVisitor(v).VisitOperand(op, loc)
}

// WalkPlaceMut visits place at loc in ctx with v.
func WalkPlaceMut(v MutVisitor, p *Place, ctx PlaceContext, loc Location) {
	bindMutVisitor(v).VisitPlace(p, ctx, loc)
}

func (b *MutVisitorBase) VisitBody(body *Body) { SuperBodyMut(b.self, body) }
func (b *MutVisitorBase) VisitBasicBlockData(bb BasicBlock, d *BasicBlockData) {
	SuperBasicBlockDataMut(b.self, bb, d)
}
func (b *MutVisitorBase) VisitSourceScopeData(d *SourceScopeData) { SuperSourceScopeDataMut(b.self, d) }
func (b *MutVisitorBase) VisitStatement(s *Statement, loc Location) {
	SuperStatementMut(b.self, s, loc)
}
func (b *MutVisitorBase) VisitAssign(p *Place, rv *Rvalue, loc Location) {
	b.self.VisitPlace(p, CtxStore, loc)
	b.self.VisitRvalue(rv, loc)
}
func (b *MutVisitorBase) VisitTerminator(t *Terminator, loc Location) {
	SuperTerminatorMut(b.self, t, loc)
}
func (b *MutVisitorBase) VisitAssertMessage(m *AssertKind, loc Location) {
	n := assertOperands(m.Kind)
	if n >= 1 {
		b.self.VisitOperand(&m.A, loc)
	}
	if n == 2 {
		b.self.VisitOperand(&m.B, loc)
	}
}
func (b *MutVisitorBase) VisitRvalue(rv *Rvalue, loc Location)   { SuperRvalueMut(b.self, rv, loc) }
func (b *MutVisitorBase) VisitOperand(op *Operand, loc Location) { SuperOperandMut(b.self, op, loc) }
func (b *MutVisitorBase) VisitPlace(p *Place, ctx PlaceContext, loc Location) {
	SuperPlaceMut(b.self, p, ctx, loc)
}
func (b *MutVisitorBase) ProcessProjectionElem(e PlaceElem, loc Location) (PlaceElem, bool) {
	return SuperProcessProjectionElem(b.self, e, loc)
}
func (b *MutVisitorBase) VisitConstOperand(c *ConstOperand, loc Location) {
	SuperConstOperandMut(b.self, c, loc)
}
func (b *MutVisitorBase) VisitTyConst(**ty.Const, Location)   {}
func (b *MutVisitorBase) VisitTy(**ty.Ty, TyContext)          {}
func (b *MutVisitorBase) VisitArgs(*ty.GenericArgs, Location) {}
func (b *MutVisitorBase) VisitLocalDecl(l Local, d *LocalDecl) {
	b.self.VisitSourceInfo(&d.SourceInfo)
	b.self.VisitTy(&d.Ty, TyContext{Kind: TyCtxLocalDecl, Local: l, SourceInfo: d.SourceInfo})
}
func (b *MutVisitorBase) VisitVarDebugInfo(d *VarDebugInfo)         { SuperVarDebugInfoMut(b.self, d) }
func (b *MutVisitorBase) VisitLocal(*Local, PlaceContext, Location) {}
func (b *MutVisitorBase) VisitSourceInfo(si *SourceInfo) {
	b.self.VisitSpan(&si.Span)
	b.self.VisitSourceScope(&si.Scope)
}
func (b *MutVisitorBase) VisitSpan(*base.Span)          {}
func (b *MutVisitorBase) VisitSourceScope(*SourceScope) {}

// SuperBodyMut walks a body as [SuperBody] does.
func SuperBodyMut(v MutVisitor, b *Body) {
	if c := b.Coroutine; c != nil {
		if c.YieldTy != nil {
			v.VisitTy(&c.YieldTy, TyContext{Kind: TyCtxYieldTy, SourceInfo: OutermostSourceInfo(b.Span)})
		}
		if c.ResumeTy != nil {
			v.VisitTy(&c.ResumeTy, TyContext{Kind: TyCtxResumeTy, SourceInfo: OutermostSourceInfo(b.Span)})
		}
	}
	for i := range b.VarDebugInfo {
		v.VisitVarDebugInfo(&b.VarDebugInfo[i])
	}
	blocks := b.BasicBlocks.All()
	for i := range blocks {
		v.VisitBasicBlockData(BasicBlock(i), &blocks[i])
	}
	for i := range b.SourceScopes {
		v.VisitSourceScopeData(&b.SourceScopes[i])
	}
	// Like rustc's `&mut body.return_ty()`, the return type is visited
	// as a copy: the declaration of _0 below is the one that changes, so
	// folding visitors fold it exactly once.
	rt := b.ReturnTy()
	v.VisitTy(&rt, TyContext{Kind: TyCtxReturnTy, SourceInfo: OutermostSourceInfo(b.Span)})
	for i := range b.LocalDecls {
		v.VisitLocalDecl(Local(i), &b.LocalDecls[i])
	}
	v.VisitSpan(&b.Span)
	for i := range b.RequiredConsts {
		v.VisitConstOperand(&b.RequiredConsts[i], StartLocation)
	}
}

// SuperBasicBlockDataMut visits statements then the terminator.
func SuperBasicBlockDataMut(v MutVisitor, bb BasicBlock, d *BasicBlockData) {
	for i := range d.Statements {
		v.VisitStatement(&d.Statements[i], Location{bb, i})
	}
	if d.Terminator != nil {
		v.VisitTerminator(d.Terminator, Location{bb, len(d.Statements)})
	}
}

// SuperSourceScopeDataMut visits a scope's span, parents and callee.
func SuperSourceScopeDataMut(v MutVisitor, d *SourceScopeData) {
	v.VisitSpan(&d.Span)
	if d.ParentScope != NoSourceScope {
		v.VisitSourceScope(&d.ParentScope)
	}
	if in := d.Inlined; in != nil {
		v.VisitSpan(&in.CallSite)
		if in.Instance.Def.Ty != nil {
			v.VisitTy(&in.Instance.Def.Ty, tyAt(StartLocation))
		}
		if in.Instance.Def.Ty2 != nil {
			v.VisitTy(&in.Instance.Def.Ty2, tyAt(StartLocation))
		}
		v.VisitArgs(&in.Instance.Args, StartLocation)
	}
	if d.InlinedParentScope != NoSourceScope {
		v.VisitSourceScope(&d.InlinedParentScope)
	}
}

// SuperStatementMut visits the parts of a statement.
func SuperStatementMut(v MutVisitor, s *Statement, loc Location) {
	v.VisitSourceInfo(&s.SourceInfo)
	switch s.Kind {
	case StmtAssign:
		v.VisitAssign(&s.Place, &s.Rvalue, loc)
	case StmtSetDiscriminant:
		v.VisitPlace(&s.Place, CtxSetDiscriminant, loc)
	case StmtStorageLive:
		v.VisitLocal(&s.Local, CtxStorageLive, loc)
	case StmtStorageDead:
		v.VisitLocal(&s.Local, CtxStorageDead, loc)
	case StmtIntrinsic:
		v.VisitOperand(&s.Intrinsic.Src, loc)
		if s.Intrinsic.Kind == IntrinsicCopyNonOverlapping {
			v.VisitOperand(&s.Intrinsic.Dst, loc)
			v.VisitOperand(&s.Intrinsic.Count, loc)
		}
	}
}

// SuperTerminatorMut visits the parts of a terminator.
func SuperTerminatorMut(v MutVisitor, t *Terminator, loc Location) {
	v.VisitSourceInfo(&t.SourceInfo)
	switch k := t.Kind.(type) {
	case *Return:
		l := ReturnPlace
		v.VisitLocal(&l, CtxMove, loc)
		if l != ReturnPlace {
			base.Bugf("mir: MutVisitor tried to mutate the return place of a return terminator")
		}
	case *SwitchInt:
		v.VisitOperand(&k.Discr, loc)
	case *Drop:
		v.VisitPlace(&k.Place, CtxDrop, loc)
	case *Call:
		v.VisitSpan(&k.FnSpan)
		v.VisitOperand(&k.Func, loc)
		for i := range k.Args {
			v.VisitOperand(&k.Args[i].Node, loc)
		}
		v.VisitPlace(&k.Destination, CtxCall, loc)
	case *TailCall:
		v.VisitSpan(&k.FnSpan)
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

// SuperRvalueMut visits the parts of an rvalue.
func SuperRvalueMut(v MutVisitor, rvp *Rvalue, loc Location) {
	switch rv := (*rvp).(type) {
	case *Use:
		v.VisitOperand(&rv.Operand, loc)
	case *Repeat:
		v.VisitOperand(&rv.Operand, loc)
		v.VisitTyConst(&rv.Count, loc)
	case *ThreadLocalRef:
	case *Ref:
		ctx := CtxSharedBorrow
		if rv.Kind == BorrowMut {
			ctx = CtxBorrow
		}
		v.VisitPlace(&rv.Place, ctx, loc)
	case *Reborrow:
		v.VisitTy(&rv.Ty, tyAt(loc))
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
		v.VisitTy(&rv.Ty, tyAt(loc))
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
			v.VisitTy(&rv.Kind.Ty, tyAt(loc))
		case AggAdt, AggClosure, AggCoroutine, AggCoroutineClosure:
			v.VisitArgs(&rv.Kind.Args, loc)
		}
		for i := range rv.Operands {
			v.VisitOperand(&rv.Operands[i], loc)
		}
	case *WrapUnsafeBinder:
		v.VisitOperand(&rv.Operand, loc)
		v.VisitTy(&rv.Ty, tyAt(loc))
	default:
		base.Bugf("mir: SuperRvalueMut of %T", rv)
	}
}

// SuperOperandMut visits the place or constant of an operand.
func SuperOperandMut(v MutVisitor, op *Operand, loc Location) {
	switch op.Kind {
	case OpCopy:
		v.VisitPlace(&op.Place, CtxCopy, loc)
	case OpMove:
		v.VisitPlace(&op.Place, CtxMove, loc)
	case OpConstant:
		v.VisitConstOperand(op.Const, loc)
	}
}

// SuperPlaceMut visits the base local and rewrites the projections that
// ProcessProjectionElem replaces.
func SuperPlaceMut(v MutVisitor, p *Place, ctx PlaceContext, loc Location) {
	v.VisitLocal(&p.Local, ctx, loc)
	elems := p.Projection.Slice()
	var changed []PlaceElem
	for i, e := range elems {
		if ne, ok := v.ProcessProjectionElem(e, loc); ok {
			if changed == nil {
				changed = append([]PlaceElem(nil), elems...)
			}
			changed[i] = ne
		}
	}
	if changed != nil {
		p.Projection = NewProjection(changed...)
	}
}

// SuperProcessProjectionElem visits the index local or type of a
// projection and returns the rewritten element if either changed.
func SuperProcessProjectionElem(v MutVisitor, e PlaceElem, loc Location) (PlaceElem, bool) {
	switch e.Kind {
	case ProjIndex:
		l := e.Local
		v.VisitLocal(&l, CtxCopy, loc)
		if l != e.Local {
			e.Local = l
			return e, true
		}
	case ProjField, ProjOpaqueCast, ProjUnwrapUnsafeBinder:
		t := e.Ty
		v.VisitTy(&t, tyAt(loc))
		if t != e.Ty {
			e.Ty = t
			return e, true
		}
	}
	return e, false
}

// SuperConstOperandMut visits the span and the type or ty::Const.
func SuperConstOperandMut(v MutVisitor, c *ConstOperand, loc Location) {
	v.VisitSpan(&c.Span)
	if c.Const.Kind == ConstTy {
		v.VisitTyConst(&c.Const.TyConst, loc)
	} else {
		v.VisitTy(&c.Const.Ty, tyAt(loc))
	}
}

// SuperVarDebugInfoMut visits the fragment types and the value.
func SuperVarDebugInfoMut(v MutVisitor, d *VarDebugInfo) {
	v.VisitSourceInfo(&d.SourceInfo)
	if c := d.Composite; c != nil {
		v.VisitTy(&c.Ty, tyAt(StartLocation))
		for i := range c.Projection {
			v.VisitTy(&c.Projection[i].Ty, tyAt(StartLocation))
		}
	}
	if d.Const != nil {
		v.VisitConstOperand(d.Const, StartLocation)
	} else {
		v.VisitPlace(&d.Place, CtxVarDebugInfo, StartLocation)
	}
}
