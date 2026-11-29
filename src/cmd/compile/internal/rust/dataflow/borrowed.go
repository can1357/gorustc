package dataflow

import "cmd/compile/internal/rust/mir"

// MaybeBorrowedLocals is the forward analysis of the locals a pointer or
// reference may point to (rustc MaybeBorrowedLocals), a limited alias
// analysis used e.g. to find the locals live across a coroutine yield.
type MaybeBorrowedLocals struct {
	AnalysisDefaults[*DenseBitSet[mir.Local]]
}

// borrowedLocalsGenStatement gens the local borrowed (by reference, raw
// pointer or reborrow) by stmt, unless the borrow is through a deref.
func borrowedLocalsGenStatement(state *DenseBitSet[mir.Local], stmt *mir.Statement) {
	if stmt.Kind != mir.StmtAssign {
		return
	}
	var p mir.Place
	switch rv := stmt.Rvalue.(type) {
	case *mir.RawPtr:
		p = rv.Place
	case *mir.Ref:
		p = rv.Place
	case *mir.Reborrow:
		p = rv.Place
	default:
		return
	}
	if !p.IsIndirect() {
		state.Insert(p.Local)
	}
}

// borrowedLocalsGenTerminator gens a dropped local: drop glue may call
// Drop::drop with `&mut self` and leak the pointer (rust-lang/rust#61069).
func borrowedLocalsGenTerminator(state *DenseBitSet[mir.Local], term *mir.Terminator) {
	if d, ok := term.Kind.(*mir.Drop); ok && !d.Place.IsIndirect() {
		state.Insert(d.Place.Local)
	}
}

// IterateToFixpoint runs the analysis on body.
func (a *MaybeBorrowedLocals) IterateToFixpoint(body *mir.Body) *Results[*DenseBitSet[mir.Local]] {
	return IterateToFixpoint(a, body)
}

// BottomValue is the empty set (nothing borrowed).
func (*MaybeBorrowedLocals) BottomValue(body *mir.Body) *DenseBitSet[mir.Local] {
	return NewDenseBitSet[mir.Local](len(body.LocalDecls))
}

// InitializeStartBlock does nothing: no local is aliased on entry.
func (*MaybeBorrowedLocals) InitializeStartBlock(*mir.Body, *DenseBitSet[mir.Local]) {}

// ApplyPrimaryStatementEffect gens borrows; StorageDead invalidates all
// pointers to the local.
func (*MaybeBorrowedLocals) ApplyPrimaryStatementEffect(state *DenseBitSet[mir.Local], stmt *mir.Statement, _ mir.Location) {
	borrowedLocalsGenStatement(state, stmt)
	if stmt.Kind == mir.StmtStorageDead {
		state.Kill(stmt.Local)
	}
}

// ApplyPrimaryTerminatorEffect gens dropped locals.
func (*MaybeBorrowedLocals) ApplyPrimaryTerminatorEffect(state *DenseBitSet[mir.Local], term *mir.Terminator, _ mir.Location) {
	borrowedLocalsGenTerminator(state, term)
}

// BorrowedLocals returns the locals borrowed anywhere in body (rustc
// borrowed_locals).
func BorrowedLocals(body *mir.Body) *DenseBitSet[mir.Local] {
	s := NewDenseBitSet[mir.Local](len(body.LocalDecls))
	for _, bd := range body.BasicBlocks.All() {
		for i := range bd.Statements {
			borrowedLocalsGenStatement(s, &bd.Statements[i])
		}
		borrowedLocalsGenTerminator(s, bd.Term())
	}
	return s
}
