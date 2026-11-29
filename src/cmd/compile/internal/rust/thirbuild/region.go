package thirbuild

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/thir"
)

// Region scope resolution: a port of rustc_hir_analysis/src/check/region.rs.
// It builds the middle.ScopeTree of a body (terminating scopes, statement
// and remainder scopes, if/match-guard condition scopes, the edition-2024
// `if let` rescoping and tail-expression scopes) together with the
// extended temporary scopes of `let` initializers (temporary lifetime
// extension, including `super let`). rustc has no separate rvalue-scopes
// pass at this commit: extended temporaries are recorded here, in
// ScopeTree.extended_temp_scopes. The backwards-incompatible-scope records
// only feed a lint and are not computed.

// optScope is an Option<Scope>.
type optScope struct {
	scope thir.Scope
	ok    bool
}

func some(s thir.Scope) optScope { return optScope{s, true} }

// scopeContext is rustc's Context: the scope new variables are declared in
// and the region parent of expressions.
type scopeContext struct {
	varParent optScope
	parent    optScope
}

// scopeResolver is rustc's ScopeResolutionVisitor, resolving one body:
// nested bodies (closures, inline consts) get trees of their own. While
// walking it counts the HIR nodes, which size the THIR of the body.
type scopeResolver struct {
	hir.VisitorBase
	tcx  *middle.Ctxt
	sm   *base.SourceMap
	tree *middle.ScopeTree
	cx   scopeContext
	// extendedSuperLets maps the pattern of a `super let` in a block whose
	// value is lifetime-extended by an enclosing `let` to the extended
	// scope (ok false: extended to 'static). Allocated on first use.
	extendedSuperLets map[hir.ItemLocalId]optScope
	n                 hirCounts
}

// hirCounts counts the HIR nodes of a body.
type hirCounts struct {
	exprs, paths, calls, lits, blocks, stmts, lets, arms, pats, bindings int
}

// regionScopeTree is the provider of middle.RegionScopeTreeQuery (rustc
// region_scope_tree, per body).
func regionScopeTree(tcx *middle.Ctxt, def base.DefId) *middle.ScopeTree {
	tree := new(middle.ScopeTree)
	body := tcx.HirMaybeBodyOwnedBy(def)
	if body == nil {
		tree.Init(hir.InvalidHirId)
		return tree
	}
	new(scopeResolver).resolve(tcx, def, body, tree)
	return tree
}

// resolve computes into tree the scope tree of the body of def and counts
// its HIR nodes. A nested body (closure, inline const) is resolved with
// the node scope of its expression as the parent of its call site, as in
// the walk of the enclosing body.
func (v *scopeResolver) resolve(tcx *middle.Ctxt, def base.DefId, body *hir.Body, tree *middle.ScopeTree) hirCounts {
	v.init(tcx, body, tree)
	if tcx.IsHirOwner(def) {
		// The body's ids are the owner's (all but the signature's).
		tree.Reserve(0, hir.ItemLocalId(tcx.HirOwnerNodes(def).NumNodes()-1))
	} else if tcx.TypeckRoot(def) != def {
		v.cx.parent = some(thir.NodeScope(tcx.LocalDefIdToHirId(def).Local))
	}
	v.VisitBody(body)
	return v.n
}

// ResolveScopes computes the scope tree of a typeck root's body (without
// its nested bodies).
func ResolveScopes(tcx *middle.Ctxt, body *hir.Body) *middle.ScopeTree {
	tree := new(middle.ScopeTree)
	v := new(scopeResolver)
	v.init(tcx, body, tree)
	v.VisitBody(body)
	return tree
}

func (v *scopeResolver) init(tcx *middle.Ctxt, body *hir.Body, tree *middle.ScopeTree) {
	tree.Init(body.Value.HirId)
	*v = scopeResolver{tcx: tcx, sm: tcx.Sess().Sources, tree: tree}
	v.Self = v
}

func (v *scopeResolver) atLeast2024(sp base.Span) bool {
	return spanEdition(v.tcx, v.sm, sp, v.tree.RootBody.Owner.Krate) >= base.Edition2024
}

// spanEdition is rustc Span::edition: the edition of the span's expansion
// or source file, and the crate's edition for synthesized spans outside
// any file.
func spanEdition(tcx *middle.Ctxt, sm *base.SourceMap, sp base.Span, krate base.CrateNum) base.Edition {
	if sp.Ctxt == base.RootCtxt && sm.File(sp.Lo) == nil {
		return tcx.Edition(krate)
	}
	return sp.Edition(sm)
}

func (v *scopeResolver) recordVarLifetime(varId hir.ItemLocalId) {
	// var_parent is None in bodiless extern fn declarations.
	if v.cx.varParent.ok {
		v.tree.RecordVarScope(varId, v.cx.varParent.scope)
	}
}

// recordChildScope records the current parent (if any) as the parent of
// child.
func (v *scopeResolver) recordChildScope(child thir.Scope) {
	v.tree.RecordScopeParent(child, v.cx.parent.scope, v.cx.parent.ok)
}

// enterScope records the current parent as the parent of child and makes
// child the current parent.
func (v *scopeResolver) enterScope(child thir.Scope) {
	v.recordChildScope(child)
	v.cx.parent = some(child)
}

// enterNodeScopeWithDtor enters the node scope of id, preceded by its
// destruction scope when it is terminating.
func (v *scopeResolver) enterNodeScopeWithDtor(id hir.ItemLocalId, terminating bool) {
	if terminating {
		v.enterScope(thir.MakeScope(id, thir.ScopeDestruction))
	}
	v.enterScope(thir.NodeScope(id))
}

func (v *scopeResolver) enterBody(id hir.HirId, f func()) {
	outer := v.cx
	v.enterScope(thir.MakeScope(id.Local, thir.ScopeCallSite))
	v.enterScope(thir.MakeScope(id.Local, thir.ScopeArguments))
	f()
	v.cx = outer
}

// VisitBlock resolves a block that is not terminating.
func (v *scopeResolver) VisitBlock(b *hir.Block) { v.resolveBlock(b, false) }

// VisitBody resolves a body: the fn or closure body is a root scope with
// its parameters parented to the call site; const bodies get an outer
// destruction scope and the lifetime-extension rules of a `let`
// initializer (with 'static as the extended scope).
func (v *scopeResolver) VisitBody(body *hir.Body) {
	owner := v.tcx.HirBodyOwnerDefId(body.Id())
	v.enterBody(body.Value.HirId, func() {
		if v.tcx.BodyOwnerKind(owner).IsFnOrClosure() {
			v.cx.varParent = v.cx.parent
			for _, p := range body.Params {
				v.VisitPat(p.Pat)
			}
			v.resolveExpr(body.Value, true)
		} else {
			v.cx.varParent = optScope{}
			v.enterScope(thir.MakeScope(body.Value.HirId.Local, thir.ScopeDestruction))
			v.resolveLocal(nil, body.Value, letRegular)
		}
	})
}

// VisitArm resolves a match arm.
func (v *scopeResolver) VisitArm(a *hir.Arm) {
	v.n.arms++
	prev := v.cx
	v.enterNodeScopeWithDtor(a.HirId.Local, true)
	v.cx.varParent = v.cx.parent
	v.resolvePat(a.Pat)
	if a.Guard != nil {
		// Bindings and temporaries of `if let` guards are dropped before
		// the arm's pattern bindings; the scope extends over the body.
		v.enterScope(thir.MakeScope(a.HirId.Local, thir.ScopeMatchGuard))
		v.cx.varParent = v.cx.parent
		v.resolveCond(a.Guard)
	}
	v.resolveExpr(a.Body, false)
	v.cx = prev
}

// VisitPat records the lifetime of bindings.
func (v *scopeResolver) VisitPat(p *hir.Pat) { v.resolvePat(p) }

func (v *scopeResolver) resolvePat(p *hir.Pat) {
	v.n.pats++
	if _, ok := p.Kind.(*hir.PatBinding); ok {
		v.n.bindings++
		v.recordVarLifetime(p.HirId.Local)
	}
	hir.WalkPat(v, p)
}

// VisitStmt resolves a statement: every statement but `super let` is a
// terminating scope.
func (v *scopeResolver) VisitStmt(s *hir.Stmt) {
	v.n.stmts++
	if l, ok := s.Kind.(*hir.LetStmt); ok && l.Super {
		// `super let` does not start a new scope:
		// `{ super let x = identity(&temp()); &x }.method();` behaves as
		// `(&identity(&temp())).method();`.
		hir.WalkStmt(v, s)
		return
	}
	prevParent := v.cx.parent
	v.enterNodeScopeWithDtor(s.HirId.Local, true)
	hir.WalkStmt(v, s)
	v.cx.parent = prevParent
}

// VisitExpr resolves a non-terminating expression.
func (v *scopeResolver) VisitExpr(e *hir.Expr) { v.resolveExpr(e, false) }

// VisitLocal resolves a `let` statement.
func (v *scopeResolver) VisitLocal(l *hir.LetStmt) {
	v.n.lets++
	kind := letRegular
	if l.Super {
		kind = letSuper
	}
	v.resolveLocal(l.Pat, l.Init, kind)
}

// VisitInlineConst skips the body of an inline const: it is a nested body
// with a tree of its own.
func (v *scopeResolver) VisitInlineConst(*hir.ConstBlock) {}

func (v *scopeResolver) resolveBlock(blk *hir.Block, terminating bool) {
	v.n.blocks++
	prev := v.cx
	// Statements are terminating scopes, so their temporaries die at the
	// end of the statement; temporaries of the tail expression live until
	// the end of the terminating scope surrounding the block (before
	// edition 2024, where the tail is itself terminating).
	v.enterNodeScopeWithDtor(blk.HirId.Local, terminating)
	v.cx.varParent = v.cx.parent
	for i := len(blk.Stmts) - 1; i >= 0; i-- {
		if _, ok := blk.Stmts[i].Kind.(*hir.LetStmt); ok {
			v.tree.ReserveRemainders(blk.HirId.Local, i+1)
			break
		}
	}

	for i, stmt := range blk.Stmts {
		switch k := stmt.Kind.(type) {
		case *hir.LetStmt:
			if k.Els != nil {
				// let-else: the else block is resolved in the enclosing
				// scope, so that even extended temporaries are dropped
				// inside this block.
				prevCx := v.cx
				v.enterScope(thir.RemainderScope(blk.HirId.Local, uint32(i)))
				v.cx.varParent = v.cx.parent
				v.VisitStmt(stmt)
				prevCx, v.cx = v.cx, prevCx
				v.resolveBlock(k.Els, true)
				v.cx = prevCx
			} else {
				// Each declaration introduces a subscope covering the rest
				// of the block, parented to the previous one.
				v.enterScope(thir.RemainderScope(blk.HirId.Local, uint32(i)))
				v.cx.varParent = v.cx.parent
				v.VisitStmt(stmt)
			}
		case *hir.StmtItem:
			// Items are not lowered to THIR or MIR.
		case *hir.StmtExpr, *hir.StmtSemi:
			v.VisitStmt(stmt)
		default:
			base.Bugf("thirbuild: unexpected statement %T", stmt.Kind)
		}
	}
	if blk.Expr != nil {
		v.resolveExpr(blk.Expr, v.atLeast2024(blk.Span))
	}
	v.cx = prev
}

// resolveCond resolves an `if` condition or match guard, terminating
// unless it is a `let` or a `&&`/`||` chain (whose operands are terminated
// individually).
func (v *scopeResolver) resolveCond(cond *hir.Expr) {
	terminate := true
	switch k := cond.Kind.(type) {
	case *hir.LetExpr:
		terminate = false
	case *hir.ExprBinary:
		if k.Op.Node.IsLazy() {
			terminate = false
		}
	}
	v.resolveExpr(cond, terminate)
}

func isLazyBinary(e *hir.Expr) bool {
	b, ok := e.Kind.(*hir.ExprBinary)
	return ok && b.Op.Node.IsLazy()
}

func isLet(e *hir.Expr) bool {
	_, ok := e.Kind.(*hir.LetExpr)
	return ok
}

func (v *scopeResolver) resolveExpr(e *hir.Expr, terminating bool) {
	v.n.exprs++
	switch e.Kind.(type) {
	case *hir.ExprPath:
		v.n.paths++
	case *hir.ExprCall, *hir.ExprMethodCall:
		v.n.calls++
	case *hir.ExprLit:
		v.n.lits++
	}
	prev := v.cx
	v.enterNodeScopeWithDtor(e.HirId.Local, terminating)

	switch k := e.Kind.(type) {
	case *hir.ExprBinary:
		if !k.Op.Node.IsLazy() {
			hir.WalkExpr(v, e)
			break
		}
		// `&&` / `||` operands are bools evaluated in order, so their
		// temporaries can be dropped right away, except for `let`s whose
		// temporaries must live into the success branch. The leading LHS
		// of a chain is the only LHS that is not itself a lazy binop.
		terminateLhs := !isLet(k.Lhs) && !isLazyBinary(k.Lhs)
		terminateRhs := !isLet(k.Rhs)
		v.resolveExpr(k.Lhs, terminateLhs)
		v.resolveExpr(k.Rhs, terminateRhs)
	case *hir.Closure:
		// Closures are nested bodies with trees of their own.
	case *hir.ExprAssignOp:
		// The evaluation order of compound assignment depends on
		// overloading; visiting the RHS first matches the primitive case,
		// and scopes do not depend on it.
		v.VisitExpr(k.Rhs)
		v.VisitExpr(k.Lhs)
	case *hir.ExprIf:
		exprCx := v.cx
		data := thir.ScopeIfThen
		if v.atLeast2024(e.Span) {
			data = thir.ScopeIfThenRescope
		}
		v.enterScope(thir.MakeScope(k.Then.HirId.Local, data))
		v.cx.varParent = v.cx.parent
		v.resolveCond(k.Cond)
		v.resolveExpr(k.Then, true)
		v.cx = exprCx
		if k.Else != nil {
			v.resolveExpr(k.Else, true)
		}
	case *hir.ExprLoop:
		v.resolveBlock(k.Body, true)
	case *hir.ExprDropTemps:
		// `DropTemps(e)` behaves like `{ let _t = e; _t }`.
		v.resolveExpr(k.Expr, true)
	default:
		hir.WalkExpr(v, e)
	}

	v.cx = prev
}

type letKind uint8

const (
	letRegular letKind = iota
	letSuper
)

// resolveLocal resolves a `let` (pat nil for const bodies), recording the
// extended temporary scopes of its initializer: a subexpression of the
// initializer gets the scope of the let's bindings when
//
//	A. the pattern matches P& (has explicit `ref` bindings) and the
//	   subexpression matches ET (an rvalue or a place based on one), or
//	C. the initializer matches E& (borrows an rvalue that ends up in
//	   memory owned by the bindings).
func (v *scopeResolver) resolveLocal(pat *hir.Pat, init *hir.Expr, kind letKind) {
	extend := true
	if kind == letSuper {
		if s, ok := v.extendedSuperLets[pat.HirId.Local]; ok {
			// Extended by a parent `let`: `let a = { super let b = temp();
			// &b };` behaves as `let a = &temp();`.
			delete(v.extendedSuperLets, pat.HirId.Local)
			v.cx.varParent = s
		} else {
			// Not extended: the bindings live as long as the block's
			// result would, i.e. up to the enclosing temporary scope;
			// child `super let`s and tail temporaries are not extended.
			if v.cx.varParent.ok {
				v.cx.varParent = some(v.tree.DefaultTemporaryScope(v.cx.varParent.scope))
			}
			extend = false
		}
	}

	if init != nil && extend {
		v.recordRvalueScopeIfBorrowExpr(init, v.cx.varParent)
		if pat != nil && isBindingPat(pat) {
			recordSubexprExtendedTempScopes(v.tree, init, v.cx.varParent)
		}
	}

	// Initializer first, then the pattern (the else block is visited by
	// the caller), matching intravisit order.
	if init != nil {
		v.VisitExpr(init)
	}
	if pat != nil {
		v.VisitPat(pat)
	}
}

// isBindingPat reports whether pat matches the P& grammar: it contains an
// explicit `ref` binding (implicit refs from match ergonomics need a
// borrowed initializer, which is covered by E&).
func isBindingPat(pat *hir.Pat) bool {
	switch k := pat.Kind.(type) {
	case *hir.PatBinding:
		return k.Mode.ByRef.Yes
	case *hir.PatStruct:
		for _, f := range k.Fields {
			if isBindingPat(f.Pat) {
				return true
			}
		}
		return false
	case *hir.PatSlice:
		for _, p := range k.Before {
			if isBindingPat(p) {
				return true
			}
		}
		if k.Slice != nil && isBindingPat(k.Slice) {
			return true
		}
		for _, p := range k.After {
			if isBindingPat(p) {
				return true
			}
		}
		return false
	case *hir.PatOr:
		return anyBindingPat(k.Pats)
	case *hir.PatTupleStruct:
		return anyBindingPat(k.Pats)
	case *hir.PatTuple:
		return anyBindingPat(k.Pats)
	case *hir.PatDeref:
		return isBindingPat(k.Sub)
	case *hir.PatGuard:
		return isBindingPat(k.Sub)
	}
	return false
}

func anyBindingPat(pats []*hir.Pat) bool {
	for _, p := range pats {
		if isBindingPat(p) {
			return true
		}
	}
	return false
}

// recordRvalueScopeIfBorrowExpr records extended temporary scopes when
// expr matches the E& grammar:
//
//	E& = & ET | StructName { ..., f: E&, ... } | [ ..., E&, ... ]
//	   | ( ..., E&, ... ) | {...; E&} | { super let ... = E&; ... }
//	   | if _ { ...; E& } else { ...; E& } | match _ { ..., _ => E&, ... }
//	   | E& as ... | TupleCtor(..., E&, ...)
func (v *scopeResolver) recordRvalueScopeIfBorrowExpr(expr *hir.Expr, blk optScope) {
	switch k := expr.Kind.(type) {
	case *hir.ExprAddrOf:
		v.recordRvalueScopeIfBorrowExpr(k.Expr, blk)
		recordSubexprExtendedTempScopes(v.tree, k.Expr, blk)
	case *hir.ExprStruct:
		for _, f := range k.Fields {
			v.recordRvalueScopeIfBorrowExpr(f.Expr, blk)
		}
	case *hir.ExprArray:
		for _, e := range k.Elems {
			v.recordRvalueScopeIfBorrowExpr(e, blk)
		}
	case *hir.ExprTup:
		for _, e := range k.Elems {
			v.recordRvalueScopeIfBorrowExpr(e, blk)
		}
	case *hir.ExprCast:
		v.recordRvalueScopeIfBorrowExpr(k.Expr, blk)
	case *hir.ExprBlock:
		if k.Block.Expr != nil {
			v.recordRvalueScopeIfBorrowExpr(k.Block.Expr, blk)
		}
		for _, s := range k.Block.Stmts {
			if l, ok := s.Kind.(*hir.LetStmt); ok && l.Super {
				if v.extendedSuperLets == nil {
					v.extendedSuperLets = map[hir.ItemLocalId]optScope{}
				}
				v.extendedSuperLets[l.Pat.HirId.Local] = blk
			}
		}
	case *hir.ExprIf:
		v.recordRvalueScopeIfBorrowExpr(k.Then, blk)
		if k.Else != nil {
			v.recordRvalueScopeIfBorrowExpr(k.Else, blk)
		}
	case *hir.ExprMatch:
		for _, a := range k.Arms {
			v.recordRvalueScopeIfBorrowExpr(a.Body, blk)
		}
	case *hir.ExprCall:
		// Tuple constructors behave like braced struct literals:
		// `Some(&temp())` extends like `Some { 0: &temp() }`.
		if p, ok := k.Fn.Kind.(*hir.ExprPath); ok {
			if q, ok := p.QPath.(*hir.QPathResolved); ok && q.QSelf == nil {
				res := q.Path.Res
				if res.Kind == hir.ResSelfCtor || res.Kind == hir.ResDef && res.Def.Tag == base.DefCtor && res.Def.CtorKind == base.CtorFn {
					for _, a := range k.Args {
						v.recordRvalueScopeIfBorrowExpr(a, blk)
					}
				}
			}
		}
	}
}

// recordSubexprExtendedTempScopes gives every expression of the ET chain
// of expr (`*ET | ET[...] | ET.f | &ET | <rvalue>`) the extended temporary
// scope lifetime: MIR building may ask for the temporary scope of any
// expression of the chain.
func recordSubexprExtendedTempScopes(tree *middle.ScopeTree, expr *hir.Expr, lifetime optScope) {
	for {
		tree.RecordExtendedTempScope(expr.HirId.Local, lifetime.scope, lifetime.ok)
		switch k := expr.Kind.(type) {
		case *hir.ExprAddrOf:
			expr = k.Expr
		case *hir.ExprUnary:
			if k.Op != hir.UnDeref {
				return
			}
			expr = k.Expr
		case *hir.ExprFieldAccess:
			expr = k.Expr
		case *hir.ExprIndex:
			expr = k.Base
		default:
			return
		}
	}
}
