package hir

import "cmd/compile/internal/rust/base"

// IsSyntacticPlaceExpr reports whether e looks like a place expression,
// without considering deref adjustments (true even for `CONST.field`).
func (e *Expr) IsSyntacticPlaceExpr() bool {
	return e.IsPlaceExpr(func(*Expr) bool { return true })
}

// IsPlaceExpr reports whether e is a place expression; allowProjectionsFrom
// says whether a field or index projection of the given base counts as a
// place.
func (e *Expr) IsPlaceExpr(allowProjectionsFrom func(*Expr) bool) bool {
	switch k := e.Kind.(type) {
	case *ExprPath:
		if r, ok := k.QPath.(*QPathResolved); ok {
			res := r.Path.Res
			return res.Kind == ResLocal || res.IsDef(base.DefStatic) || res.Kind == ResErr
		}
		return false
	case *ExprType:
		return k.Expr.IsPlaceExpr(allowProjectionsFrom)
	case *ExprUnsafeBinderCast:
		return k.Expr.IsPlaceExpr(allowProjectionsFrom)
	case *ExprUnary:
		return k.Op == UnDeref
	case *ExprFieldAccess:
		return allowProjectionsFrom(k.Expr) || k.Expr.IsPlaceExpr(allowProjectionsFrom)
	case *ExprIndex:
		return allowProjectionsFrom(k.Base) || k.Base.IsPlaceExpr(allowProjectionsFrom)
	case *ExprErr:
		return true
	}
	return false
}

// IsConstantForZeroRepeat reports whether MIR building treats e as a
// constant when lowering `[e; 0]` as `[]`.
func (e *Expr) IsConstantForZeroRepeat() bool {
	switch k := e.Kind.(type) {
	case *ConstBlock, *ExprLit:
		return true
	case *ExprCast:
		return k.Expr.IsConstantForZeroRepeat()
	case *ExprType:
		return k.Expr.IsConstantForZeroRepeat()
	case *ExprPath:
		switch q := k.QPath.(type) {
		case *QPathResolved:
			if q.Path.Res.Kind != ResDef {
				return false
			}
			switch q.Path.Res.Def.Tag {
			case base.DefConst, base.DefConstParam, base.DefAssocConst:
				return true
			}
			return false
		case *QPathTypeRelative:
			return true
		}
	}
	return false
}

// IsSizeLit reports whether e is an integer literal usable as usize
// (unsuffixed or `usize`-suffixed).
func (e *Expr) IsSizeLit() bool {
	l, ok := e.Kind.(*ExprLit)
	if !ok || l.Lit.Kind != LitInt {
		return false
	}
	t := l.Lit.IntType
	return t.Kind == LitIntUnsuffixed || (t.Kind == LitIntUnsigned && t.Uint == Usize)
}

// PeelDropTemps strips ExprDropTemps wrappers.
func (e *Expr) PeelDropTemps() *Expr {
	for {
		d, ok := e.Kind.(*ExprDropTemps)
		if !ok {
			return e
		}
		e = d.Expr
	}
}

// PeelBlocks strips blocks that consist of only a trailing expression
// (statements are ignored, as in rustc).
func (e *Expr) PeelBlocks() *Expr {
	for {
		b, ok := e.Kind.(*ExprBlock)
		if !ok || b.Block.Expr == nil {
			return e
		}
		e = b.Block.Expr
	}
}

// PeelBorrows strips `&` / `&mut` / `&raw` operators.
func (e *Expr) PeelBorrows() *Expr {
	for {
		a, ok := e.Kind.(*ExprAddrOf)
		if !ok {
			return e
		}
		e = a.Expr
	}
}

// CanHaveSideEffects reports whether evaluating e may have side effects
// (a conservative approximation used for diagnostics and lints).
func (e *Expr) CanHaveSideEffects() bool {
	switch k := e.PeelDropTemps().Kind.(type) {
	case *ExprPath, *ExprLit, *ExprOffsetOf, *ExprUse:
		return false
	case *ExprType:
		return k.Expr.CanHaveSideEffects()
	case *ExprUnary:
		return k.Expr.CanHaveSideEffects()
	case *ExprFieldAccess:
		return k.Expr.CanHaveSideEffects()
	case *ExprIndex:
		return k.Base.CanHaveSideEffects()
	case *ExprAddrOf:
		return k.Expr.CanHaveSideEffects()
	case *ExprCast:
		return k.Expr.CanHaveSideEffects()
	case *ExprUnsafeBinderCast:
		return k.Expr.CanHaveSideEffects()
	case *ExprBinary:
		return k.Lhs.CanHaveSideEffects() || k.Rhs.CanHaveSideEffects()
	case *ExprStruct:
		for _, f := range k.Fields {
			if f.Expr.CanHaveSideEffects() {
				return true
			}
		}
		return k.Tail.Kind == StructTailBase && k.Tail.Base.CanHaveSideEffects()
	case *ExprArray:
		return anySideEffects(k.Elems)
	case *ExprTup:
		return anySideEffects(k.Elems)
	case *ExprCall:
		if p, ok := k.Fn.Kind.(*ExprPath); ok {
			if r, ok := p.QPath.(*QPathResolved); ok && r.QSelf == nil {
				res := r.Path.Res
				if res.IsDef(base.DefCtor) && res.Def.CtorKind == base.CtorFn {
					return anySideEffects(k.Args)
				}
			}
		}
		return true
	case *ExprRepeat:
		return k.Elem.CanHaveSideEffects()
	}
	return true
}

func anySideEffects(es []*Expr) bool {
	for _, e := range es {
		if e.CanHaveSideEffects() {
			return true
		}
	}
	return false
}

// IsApproximatelyPattern reports whether e looks like a pattern.
func (e *Expr) IsApproximatelyPattern() bool {
	switch e.Kind.(type) {
	case *ExprArray, *ExprCall, *ExprTup, *ExprLit, *ExprPath, *ExprStruct:
		return true
	}
	return false
}

// MethodIdent returns the method name of a method call, looking through
// unary operators and borrows.
func (e *Expr) MethodIdent() (base.Ident, bool) {
	switch k := e.Kind.(type) {
	case *ExprMethodCall:
		return k.Segment.Ident, true
	case *ExprUnary:
		return k.Expr.MethodIdent()
	case *ExprAddrOf:
		return k.Expr.MethodIdent()
	}
	return base.Ident{}, false
}

// EquivalentForIndexing reports whether e and o are the same for the
// purposes of an indexing operation (`v[i]` borrowed twice with `i`).
func (e *Expr) EquivalentForIndexing(o *Expr) bool {
	switch a := e.Kind.(type) {
	case *ExprLit:
		if b, ok := o.Kind.(*ExprLit); ok {
			return a.Lit.SameValue(&b.Lit)
		}
	case *ExprPath:
		b, ok := o.Kind.(*ExprPath)
		if !ok {
			return false
		}
		ra, ok1 := a.QPath.(*QPathResolved)
		rb, ok2 := b.QPath.(*QPathResolved)
		return ok1 && ok2 && ra.QSelf == nil && rb.QSelf == nil && ra.Path.Res == rb.Path.Res
	case *ExprStruct:
		b, ok := o.Kind.(*ExprStruct)
		if !ok || a.Tail.Kind != StructTailNone || b.Tail.Kind != StructTailNone {
			return false
		}
		ra, ok1 := a.QPath.(*QPathResolved)
		rb, ok2 := b.QPath.(*QPathResolved)
		if !ok1 || !ok2 || ra.QSelf != nil || rb.QSelf != nil ||
			ra.Path.Res.Kind != ResDef || rb.Path.Res.Kind != ResDef ||
			ra.Path.Res.DefId != rb.Path.Res.DefId {
			return false
		}
		if !IsRangeLiteral(e) || !IsRangeLiteral(o) {
			return false
		}
		for i := range min(len(a.Fields), len(b.Fields)) {
			if !a.Fields[i].Expr.EquivalentForIndexing(b.Fields[i].Expr) {
				return false
			}
		}
		return true
	}
	return false
}

var rangeStructNames = map[string]bool{
	"RangeFrom": true, "RangeFull": true, "Range": true, "RangeToInclusive": true, "RangeTo": true,
	"RangeFromCopy": true, "RangeCopy": true, "RangeInclusiveCopy": true, "RangeToInclusiveCopy": true,
}

// IsRangeLiteral reports whether e is a built-in range expression (`a..b`,
// `..`, `a..=b`, ...) as produced by AST lowering: a struct literal of a
// range type or a call of `range_inclusive_new`, with a RangeExpr
// desugaring span.
func IsRangeLiteral(e *Expr) bool {
	switch k := e.Kind.(type) {
	case *ExprStruct:
		r, ok := k.QPath.(*QPathResolved)
		if !ok || r.QSelf != nil || k.Tail.Kind != StructTailNone || len(r.Path.Segments) == 0 {
			return false
		}
		return rangeStructNames[r.Path.LastSegment().Ident.Name] &&
			e.Span.IsDesugaring(base.DesugaringRangeExpr)
	case *ExprCall:
		p, ok := k.Fn.Kind.(*ExprPath)
		if !ok {
			return false
		}
		r, ok := p.QPath.(*QPathResolved)
		if !ok || r.QSelf != nil || len(r.Path.Segments) == 0 {
			return false
		}
		return r.Path.LastSegment().Ident.Name == "range_inclusive_new" &&
			e.Span.IsDesugaring(base.DesugaringRangeExpr)
	}
	return false
}

// ExprNeedsParens reports whether e needs parentheses for a prefix or
// postfix suggestion (casts, binary operators, range literals).
func ExprNeedsParens(e *Expr) bool {
	switch e.Kind.(type) {
	case *ExprCast, *ExprBinary:
		return true
	}
	return IsRangeLiteral(e)
}
