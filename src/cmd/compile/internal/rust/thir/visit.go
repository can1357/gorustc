package thir

import "cmd/compile/internal/rust/base"

// This file ports rustc_middle/src/thir/visit.rs.
//
// Every method of [Visitor] is a hook; embedding [VisitorBase] (with Self
// set to the outer visitor) provides the default behavior of walking the
// node with the matching Walk* function, as in package hir. Constants
// (ty.Const, literals) have no visit hooks, as in rustc.

// Visitor visits the nodes of one THIR body.
type Visitor interface {
	// Thir returns the body being visited.
	Thir() *Thir
	VisitExpr(e *Expr)
	VisitStmt(s *Stmt)
	VisitBlock(b *Block)
	VisitArm(a *Arm)
	VisitPat(p *Pat)
}

// VisitorBase implements every Visit method by walking the node. Self must
// be set to the embedding visitor; T is the body.
type VisitorBase struct {
	Self Visitor
	T    *Thir
}

func (b *VisitorBase) self() Visitor {
	if b.Self == nil {
		base.Bugf("thir.VisitorBase.Self not set")
	}
	return b.Self
}

// Thir returns the body.
func (b *VisitorBase) Thir() *Thir { return b.T }

// VisitExpr walks e.
func (b *VisitorBase) VisitExpr(e *Expr) { WalkExpr(b.self(), e) }

// VisitStmt walks s.
func (b *VisitorBase) VisitStmt(s *Stmt) { WalkStmt(b.self(), s) }

// VisitBlock walks blk.
func (b *VisitorBase) VisitBlock(blk *Block) { WalkBlock(b.self(), blk) }

// VisitArm walks a.
func (b *VisitorBase) VisitArm(a *Arm) { WalkArm(b.self(), a) }

// VisitPat walks p.
func (b *VisitorBase) VisitPat(p *Pat) { WalkPat(b.self(), p) }

// WalkExpr visits the children of e.
func WalkExpr(v Visitor, e *Expr) {
	t := v.Thir()
	ex := func(id ExprId) { v.VisitExpr(t.Expr(id)) }
	switch k := e.Kind.(type) {
	case *ExprScope:
		ex(k.Value)
	case *ExprIf:
		ex(k.Cond)
		ex(k.Then)
		if k.HasElse {
			ex(k.Else)
		}
	case *ExprCall:
		ex(k.Fun)
		for _, a := range k.Args {
			ex(a)
		}
	case *ExprByUse:
		ex(k.Expr)
	case *ExprDeref:
		ex(k.Arg)
	case *ExprBinary:
		ex(k.Lhs)
		ex(k.Rhs)
	case *ExprLogicalOp:
		ex(k.Lhs)
		ex(k.Rhs)
	case *ExprUnary:
		ex(k.Arg)
	case *ExprCast:
		ex(k.Source)
	case *ExprValueExpr:
		ex(k.Source)
	case *ExprNeverToAny:
		ex(k.Source)
	case *ExprPointerCoercion:
		ex(k.Source)
	case *ExprLet:
		ex(k.Expr)
		v.VisitPat(k.Pat)
	case *ExprLoop:
		ex(k.Body)
	case *ExprLoopMatch:
		ex(k.MatchData.Scrutinee)
		for _, a := range k.MatchData.Arms {
			v.VisitArm(t.Arm(a))
		}
	case *ExprMatch:
		ex(k.Scrutinee)
		for _, a := range k.Arms {
			v.VisitArm(t.Arm(a))
		}
	case *ExprBlock:
		v.VisitBlock(t.Block(k.Block))
	case *ExprAssign:
		ex(k.Lhs)
		ex(k.Rhs)
	case *ExprAssignOp:
		ex(k.Lhs)
		ex(k.Rhs)
	case *ExprField:
		ex(k.Lhs)
	case *ExprIndex:
		ex(k.Lhs)
		ex(k.Index)
	case *ExprVarRef, *ExprUpvarRef:
	case *ExprBorrow:
		ex(k.Arg)
	case *ExprRawBorrow:
		ex(k.Arg)
	case *ExprBreak:
		if k.HasValue {
			ex(k.Value)
		}
	case *ExprContinue:
	case *ExprConstContinue:
		ex(k.Value)
	case *ExprReturn:
		if k.HasValue {
			ex(k.Value)
		}
	case *ExprBecome:
		ex(k.Value)
	case *ExprConstBlock:
	case *ExprRepeat:
		ex(k.Value)
	case *ExprArray:
		for _, f := range k.Fields {
			ex(f)
		}
	case *ExprTuple:
		for _, f := range k.Fields {
			ex(f)
		}
	case *AdtExpr:
		for _, f := range k.Fields {
			ex(f.Expr)
		}
		if k.Base.Kind == AdtBaseBase {
			ex(k.Base.Fru.Base)
		}
	case *ExprPlaceTypeAscription:
		ex(k.Source)
	case *ExprValueTypeAscription:
		ex(k.Source)
	case *ExprPlaceUnwrapUnsafeBinder:
		ex(k.Source)
	case *ExprValueUnwrapUnsafeBinder:
		ex(k.Source)
	case *ExprWrapUnsafeBinder:
		ex(k.Source)
	case *ClosureExpr:
	case *ExprLiteral, *ExprNonHirLiteral, *ExprZstLiteral, *ExprNamedConst, *ExprConstParam, *ExprStaticRef:
	case *InlineAsmExpr:
		for _, op := range k.Operands {
			switch o := op.(type) {
			case *AsmIn:
				ex(o.Expr)
			case *AsmOut:
				if o.HasExpr {
					ex(o.Expr)
				}
			case *AsmInOut:
				ex(o.Expr)
			case *AsmSplitInOut:
				ex(o.InExpr)
				if o.HasOut {
					ex(o.OutExpr)
				}
			case *AsmConst, *AsmSymFn, *AsmSymStatic:
			case *AsmLabel:
				v.VisitBlock(t.Block(o.Block))
			default:
				base.Bugf("thir: unexpected asm operand %T", op)
			}
		}
	case *ExprThreadLocalRef:
	case *ExprYield:
		ex(k.Value)
	case *ExprReborrow:
		ex(k.Source)
	default:
		base.Bugf("thir: unexpected expression kind %T", e.Kind)
	}
}

// WalkStmt visits the children of s: a let's initializer, then its
// pattern, then its else block.
func WalkStmt(v Visitor, s *Stmt) {
	t := v.Thir()
	switch k := s.Kind.(type) {
	case *StmtExpr:
		v.VisitExpr(t.Expr(k.Expr))
	case *StmtLet:
		if k.HasInitializer {
			v.VisitExpr(t.Expr(k.Initializer))
		}
		v.VisitPat(k.Pattern)
		if k.HasElse {
			v.VisitBlock(t.Block(k.ElseBlock))
		}
	default:
		base.Bugf("thir: unexpected statement kind %T", s.Kind)
	}
}

// WalkBlock visits the statements and trailing expression of b.
func WalkBlock(v Visitor, b *Block) {
	t := v.Thir()
	for _, s := range b.Stmts {
		v.VisitStmt(t.Stmt(s))
	}
	if b.HasExpr {
		v.VisitExpr(t.Expr(b.Expr))
	}
}

// WalkArm visits the guard, pattern and body of a, in that order (as
// rustc).
func WalkArm(v Visitor, a *Arm) {
	t := v.Thir()
	if a.HasGuard {
		v.VisitExpr(t.Expr(a.Guard))
	}
	v.VisitPat(a.Pattern)
	v.VisitExpr(t.Expr(a.Body))
}

// WalkPat visits the subpatterns of p, and the condition of a guard
// pattern.
func WalkPat(v Visitor, p *Pat) {
	if g, ok := p.Kind.(*PatGuard); ok {
		v.VisitPat(g.Subpattern)
		v.VisitExpr(v.Thir().Expr(g.Condition))
		return
	}
	ForEachImmediateSubpat(p, v.VisitPat)
}

// ForEachImmediateSubpat calls f on each immediate subpattern of p.
func ForEachImmediateSubpat(p *Pat, f func(*Pat)) {
	switch k := p.Kind.(type) {
	case *PatMissing, *PatWild, *PatConstant, *PatRange, *PatNever, *PatError:
	case *PatBinding:
		if k.Subpattern != nil {
			f(k.Subpattern)
		}
	case *PatDeref:
		f(k.Subpattern)
	case *PatDerefPattern:
		f(k.Subpattern)
	case *PatVariant:
		for i := range k.Subpatterns {
			f(&k.Subpatterns[i].Pattern)
		}
	case *PatLeaf:
		for i := range k.Subpatterns {
			f(&k.Subpatterns[i].Pattern)
		}
	case *PatSlice:
		eachSlicePat(k.Prefix, k.Slice, k.Suffix, f)
	case *PatArray:
		eachSlicePat(k.Prefix, k.Slice, k.Suffix, f)
	case *PatOr:
		for i := range k.Pats {
			f(&k.Pats[i])
		}
	case *PatGuard:
		f(k.Subpattern)
	default:
		base.Bugf("thir: unexpected pattern kind %T", p.Kind)
	}
}

func eachSlicePat(prefix []Pat, slice *Pat, suffix []Pat, f func(*Pat)) {
	for i := range prefix {
		f(&prefix[i])
	}
	if slice != nil {
		f(slice)
	}
	for i := range suffix {
		f(&suffix[i])
	}
}
