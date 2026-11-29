package lower

import (
	"fmt"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/syntax"
)

// This file ports rustc_ast_lowering/src/expr/closure.rs and the
// `move(...)` expression support of expr.rs.

// lowerExprClosureExpr lowers a closure; when its body uses `move(...)`,
// the closure is wrapped in a block that evaluates the moved expressions
// first (`{ let mut __move_expr_0 = foo; || __move_expr_0.bar }`).
func (lc *loweringContext) lowerExprClosureExpr(e *syntax.Expr, c *syntax.Closure) *hir.Expr {
	hirId := lc.lowerNodeId(e.ID)
	attrs := lc.lowerAttrs(hirId.Local, e.Attrs)
	var kind hir.ExprKind
	var state *moveExprState
	if c.CoroutineMarker != nil {
		state = lc.withMoveExprBindings(&moveExprState{}, func() {
			kind = lc.lowerExprCoroutineClosure(c, e.ID, hirId, attrs)
		})
	} else {
		kind, state = lc.lowerExprPlainClosure(c, e.ID, hirId, attrs)
	}
	ex := alloc(lc.a.NewExpr(), hir.Expr{HirId: hirId, Kind: kind, Span: e.Span})
	return lc.lowerExprWithMoveExprInitializers(ex, state,
		collectMoveExprInitializers(func(v syntax.Visitor) { v.VisitExpr(v, c.Body) }), e.Span)
}

func (lc *loweringContext) lowerExprPlainClosure(c *syntax.Closure, closureId syntax.NodeId, closureHirId hir.HirId,
	attrs []*syntax.Attribute) (hir.ExprKind, *moveExprState) {
	def := lc.localDefId(closureId)
	var bodyId hir.BodyId
	var closureKind hir.ClosureKind
	var state *moveExprState
	lc.withNewScopes(func() {
		var coro *hir.CoroutineKind
		if hasAttr(attrs, "coroutine") {
			coro = &hir.CoroutineKind{Mov: hir.Movable}
		}
		state = lc.withMoveExprBindings(&moveExprState{}, func() {
			bodyId = lc.lowerFnBody(c.FnDecl, nil, func() *hir.Expr {
				lc.coroutineKind = coro
				e := lc.lowerExpr(c.Body)
				coro = lc.coroutineKind
				return e
			})
			closureKind = lc.closureMovabilityForFn(c, coro)
		})
	})
	captures := state.explicitCaptures()
	lc.lowerLifetimeBinder(c.Binder.GenericParams)
	decl := lc.lowerFnDecl(c.FnDecl, closureId, closureHirId, fnKindClosure, nil, false)
	return alloc(lc.a.NewClosure(), hir.Closure{
		DefId:            def,
		CaptureClause:    lowerCaptureBy(c.CaptureClause),
		FnDecl:           decl,
		Body:             bodyId,
		FnDeclSpan:       c.FnDeclSpan,
		FnArgSpan:        c.FnArgSpan,
		Kind:             closureKind,
		Constness:        lowerConstness(attrs, c.Constness),
		ExplicitCaptures: captures,
	}), state
}

func (lc *loweringContext) closureMovabilityForFn(c *syntax.Closure, coro *hir.CoroutineKind) hir.ClosureKind {
	if coro == nil {
		if c.Movability == syntax.Static {
			base.Bugf("closures cannot be static")
		}
		return hir.ClosureKind{Tag: hir.ClosurePlain}
	}
	if coro.Desugared {
		base.Bugf("non-`async`/`gen` closure body turned `async`/`gen` during lowering")
	}
	mov := hir.Movable
	if c.Movability == syntax.Static {
		mov = hir.Static
	}
	return hir.ClosureKind{Tag: hir.ClosureCoroutine, Coroutine: hir.CoroutineKind{Mov: mov}}
}

// lowerExprCoroutineClosure lowers `async |x| body` into a coroutine
// closure whose body is the coroutine `|x| async move { body }`.
func (lc *loweringContext) lowerExprCoroutineClosure(c *syntax.Closure, closureId syntax.NodeId, closureHirId hir.HirId,
	attrs []*syntax.Attribute) hir.ExprKind {
	def := lc.localDefId(closureId)
	marker := c.CoroutineMarker
	var desugaring hir.CoroutineDesugaring
	switch marker.Kind {
	case syntax.CoroutineAsync:
		desugaring = hir.DesugaringAsync
	case syntax.CoroutineGen:
		desugaring = hir.DesugaringGen
	default:
		base.Bugf("only async closures and `iter!` closures are supported currently")
	}
	var bodyId hir.BodyId
	lc.withNewScopes(func() {
		inner := &syntax.FnDecl{Inputs: c.FnDecl.Inputs, Output: syntax.FnRetTy{Span: c.FnDeclSpan}}
		bodyId = lc.lowerBody(func() ([]*hir.Param, *hir.Expr) {
			params, e := lc.lowerCoroutineBodyWithMovedArguments(inner, func() *hir.Expr {
				var b *hir.Expr
				lc.withNewScopes(func() { b = lc.lowerExpr(c.Body) })
				return b
			}, c.FnDeclSpan, c.Body.Span, marker, hir.CoroutineSourceClosure)
			lc.maybeForwardTrackCaller(closureHirId, e.HirId)
			return params, e
		})
	})
	lc.lowerLifetimeBinder(c.Binder.GenericParams)
	decl := lc.lowerFnDecl(c.FnDecl, closureId, closureHirId, fnKindClosure, nil, false)
	if c.Constness.Yes {
		base.Bugf("const coroutines are not supported")
	}
	return alloc(lc.a.NewClosure(), hir.Closure{
		DefId:            def,
		CaptureClause:    lowerCaptureBy(c.CaptureClause),
		FnDecl:           decl,
		Body:             bodyId,
		FnDeclSpan:       c.FnDeclSpan,
		FnArgSpan:        c.FnArgSpan,
		Kind:             hir.ClosureKind{Tag: hir.ClosureCoroutineClosure, Desugaring: desugaring},
		Constness:        lowerConstness(attrs, c.Constness),
		ExplicitCaptures: lc.moveExprBindings[len(lc.moveExprBindings)-1].explicitCaptures(),
	})
}

// ---- move(...) expressions ----

// moveExprState records the `move(...)` expressions of one closure-like
// body (rustc's MoveExprState).
type moveExprState struct {
	occurrences []moveExprOccurrence
}

type moveExprOccurrence struct {
	id      syntax.NodeId // the `move(...)` expression
	pat     *hir.Pat      // `mut __move_expr_N`
	binding hir.HirId
}

func (s *moveExprState) explicitCaptures() []hir.ExplicitCapture {
	if s == nil || len(s.occurrences) == 0 {
		return nil
	}
	out := make([]hir.ExplicitCapture, len(s.occurrences))
	for i, o := range s.occurrences {
		out[i] = hir.ExplicitCapture{VarHirId: o.binding}
	}
	return out
}

// withMoveExprBindings runs f with state (nil: `move(...)` not allowed)
// as the innermost `move(...)` state and returns it.
func (lc *loweringContext) withMoveExprBindings(state *moveExprState, f func()) *moveExprState {
	lc.moveExprBindings = append(lc.moveExprBindings, state)
	f()
	n := len(lc.moveExprBindings) - 1
	state = lc.moveExprBindings[n]
	lc.moveExprBindings = lc.moveExprBindings[:n]
	return state
}

// recordMoveExpr allocates the synthetic local `__move_expr_N` standing
// for `move(inner)` in the innermost closure-like body.
func (lc *loweringContext) recordMoveExpr(id syntax.NodeId, inner *syntax.Expr, kwSpan base.Span) (base.Ident, hir.HirId) {
	state := lc.moveExprBindings[len(lc.moveExprBindings)-1]
	ident := base.Ident{Name: fmt.Sprintf("__move_expr_%d", len(state.occurrences)), Span: kwSpan}
	pat, binding := lc.patIdentBindingMode(inner.Span, ident, hir.BindingMut)
	state.occurrences = append(state.occurrences, moveExprOccurrence{id: id, pat: pat, binding: binding})
	return ident, binding
}

// moveExprFinder collects the operand of every `move(...)` (rustc's
// MoveExprInitializerFinder): nested items and const blocks are skipped.
type moveExprFinder struct {
	syntax.DefaultVisitor
	inits map[syntax.NodeId]*syntax.Expr
}

func (f *moveExprFinder) VisitExpr(v syntax.Visitor, e *syntax.Expr) {
	switch k := e.Kind.(type) {
	case *syntax.ExprMove:
		v.VisitExpr(v, k.Expr)
		f.inits[e.ID] = k.Expr
	case *syntax.ExprConstBlock:
	default:
		syntax.WalkExpr(v, e)
	}
}

func (f *moveExprFinder) VisitItem(syntax.Visitor, *syntax.Item) {}

func collectMoveExprInitializers(walk func(v syntax.Visitor)) map[syntax.NodeId]*syntax.Expr {
	f := &moveExprFinder{inits: map[syntax.NodeId]*syntax.Expr{}}
	walk(f)
	return f.inits
}

// lowerExprWithMoveExprInitializers wraps expr in a block binding the
// `move(...)` operands its closure-like body recorded:
// `{ let mut __move_expr_0 = <operand>; expr }`. The operands are lowered
// after the body's state was popped, so a `move(...)` inside one belongs
// to the enclosing body.
func (lc *loweringContext) lowerExprWithMoveExprInitializers(expr *hir.Expr, state *moveExprState,
	inits map[syntax.NodeId]*syntax.Expr, wholeSpan base.Span) *hir.Expr {
	if state == nil || len(state.occurrences) == 0 {
		return expr
	}
	stmts := lc.a.SlicePStmt(len(state.occurrences))[:0]
	for _, o := range state.occurrences {
		operand := inits[o.id]
		init := lc.lowerExpr(operand)
		stmts = append(stmts, lc.stmtLetPat(nil, operand.Span, init, o.pat, hir.LocalNormal))
	}
	return lc.expr(wholeSpan, alloc(lc.a.NewExprBlock(), hir.ExprBlock{Block: lc.blockAll(wholeSpan, stmts, expr)}))
}
