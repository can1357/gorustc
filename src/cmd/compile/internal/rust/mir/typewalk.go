package mir

import "cmd/compile/internal/rust/ty"

// VisitTypes calls fty for every type and fconst for every type-system
// constant stored in b (local types, projection types, rvalue and
// aggregate types and args, constants), stopping when a callback returns
// false. It is the TypeVisitable walk of rustc's Body.
func VisitTypes(b *Body, fty func(*ty.Ty) bool, fconst func(*ty.Const) bool) {
	w := typeWalker{fty: fty, fconst: fconst}
	w.body(b)
}

type typeWalker struct {
	fty    func(*ty.Ty) bool
	fconst func(*ty.Const) bool
	stop   bool
}

func (w *typeWalker) ty(t *ty.Ty) {
	if !w.stop && t != nil && !w.fty(t) {
		w.stop = true
	}
}

func (w *typeWalker) tconst(c *ty.Const) {
	if !w.stop && c != nil && !w.fconst(c) {
		w.stop = true
	}
}

func (w *typeWalker) args(a ty.GenericArgs) {
	for _, g := range a.Slice() {
		if g.IsType() {
			w.ty(g.Ty())
		} else {
			w.tconst(g.Const())
		}
	}
}

func (w *typeWalker) body(b *Body) {
	for i := range b.LocalDecls {
		w.ty(b.LocalDecls[i].Ty)
	}
	for _, bd := range b.BasicBlocks.All() {
		for i := range bd.Statements {
			w.stmt(&bd.Statements[i])
		}
		if bd.Terminator != nil {
			w.term(bd.Terminator)
		}
		if w.stop {
			return
		}
	}
	for i := range b.VarDebugInfo {
		v := &b.VarDebugInfo[i]
		if v.Const != nil {
			w.constant(&v.Const.Const)
		} else {
			w.place(v.Place)
		}
		if v.Composite != nil {
			w.ty(v.Composite.Ty)
			for _, e := range v.Composite.Projection {
				w.ty(e.Ty)
			}
		}
	}
	for i := range b.RequiredConsts {
		w.constant(&b.RequiredConsts[i].Const)
	}
	for _, m := range b.MentionedItems {
		w.ty(m.Node.Ty)
		w.ty(m.Node.Target)
	}
	if c := b.Coroutine; c != nil {
		w.ty(c.YieldTy)
		w.ty(c.ResumeTy)
	}
}

func (w *typeWalker) place(p Place) {
	for _, e := range p.Projection.Slice() {
		w.ty(e.Ty)
	}
}

func (w *typeWalker) constant(c *Const) {
	w.ty(c.Ty)
	switch c.Kind {
	case ConstTy:
		w.tconst(c.TyConst)
	case ConstUnevaluated:
		w.args(c.Uneval.Args)
	}
}

func (w *typeWalker) operand(o *Operand) {
	switch o.Kind {
	case OpCopy, OpMove:
		w.place(o.Place)
	case OpConstant:
		w.constant(&o.Const.Const)
	}
}

func (w *typeWalker) stmt(s *Statement) {
	switch s.Kind {
	case StmtAssign:
		w.place(s.Place)
		w.rvalue(s.Rvalue)
	case StmtSetDiscriminant:
		w.place(s.Place)
	case StmtIntrinsic:
		w.operand(&s.Intrinsic.Src)
		if s.Intrinsic.Kind == IntrinsicCopyNonOverlapping {
			w.operand(&s.Intrinsic.Dst)
			w.operand(&s.Intrinsic.Count)
		}
	}
}

func (w *typeWalker) rvalue(rv Rvalue) {
	switch rv := rv.(type) {
	case *Use:
		w.operand(&rv.Operand)
	case *Repeat:
		w.operand(&rv.Operand)
		w.tconst(rv.Count)
	case *Ref:
		w.place(rv.Place)
	case *RawPtr:
		w.place(rv.Place)
	case *Cast:
		w.operand(&rv.Operand)
		w.ty(rv.Ty)
	case *BinaryOp:
		w.operand(&rv.Lhs)
		w.operand(&rv.Rhs)
	case *UnaryOp:
		w.operand(&rv.Operand)
	case *Discriminant:
		w.place(rv.Place)
	case *Aggregate:
		w.ty(rv.Kind.Ty)
		w.args(rv.Kind.Args)
		for i := range rv.Operands {
			w.operand(&rv.Operands[i])
		}
	case *CopyForDeref:
		w.place(rv.Place)
	case *WrapUnsafeBinder:
		w.operand(&rv.Operand)
		w.ty(rv.Ty)
	case *Reborrow:
		w.ty(rv.Ty)
		w.place(rv.Place)
	}
}

func (w *typeWalker) term(t *Terminator) {
	switch k := t.Kind.(type) {
	case *SwitchInt:
		w.operand(&k.Discr)
	case *Drop:
		w.place(k.Place)
	case *Call:
		w.operand(&k.Func)
		for i := range k.Args {
			w.operand(&k.Args[i].Node)
		}
		w.place(k.Destination)
	case *TailCall:
		w.operand(&k.Func)
		for i := range k.Args {
			w.operand(&k.Args[i].Node)
		}
	case *Assert:
		w.operand(&k.Cond)
		w.operand(&k.Msg.A)
		w.operand(&k.Msg.B)
	case *Yield:
		w.operand(&k.Value)
		w.place(k.ResumeArg)
	case *InlineAsm:
		for i := range k.Operands {
			op := &k.Operands[i]
			switch op.Kind {
			case AsmOpIn:
				w.operand(&op.Value)
			case AsmOpOut:
				if op.HasPlace {
					w.place(op.Place)
				}
			case AsmOpInOut:
				w.operand(&op.Value)
				if op.HasPlace {
					w.place(op.Place)
				}
			case AsmOpConst, AsmOpSymFn:
				w.constant(&op.Const.Const)
			}
		}
	}
}
