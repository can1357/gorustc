package lower

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/syntax"
)

// This file ports rustc_ast_lowering/src/expr.rs and block.rs.

func (lc *loweringContext) lowerExprs(es []*syntax.Expr) []*hir.Expr {
	out := lc.a.SlicePExpr(len(es))
	for i, e := range es {
		out[i] = lc.lowerExpr(e)
	}
	return out
}

// lowerExpr lowers an expression (rustc's lower_expr_mut).
func (lc *loweringContext) lowerExpr(e *syntax.Expr) *hir.Expr {
	span := e.Span
	switch k := e.Kind.(type) {
	case *syntax.ExprParen:
		ex := lc.lowerExpr(k.Expr)
		if spanContains(e.Span, ex.Span) {
			ex.Span = e.Span.WithCtxt(ex.Span.Ctxt)
		}
		if len(e.Attrs) != 0 {
			old := lc.attrs[ex.HirId.Local]
			merged := append(append([]*syntax.Attribute(nil), e.Attrs...), old...)
			delete(lc.attrs, ex.HirId.Local)
			lc.lowerAttrs(ex.HirId.Local, merged)
		}
		return ex
	case *syntax.ForLoop:
		return lc.lowerExprFor(e, k)
	case *syntax.Closure:
		return lc.lowerExprClosureExpr(e, k)
	}

	hirId := lc.lowerNodeId(e.ID)
	lc.lowerAttrs(hirId.Local, e.Attrs)

	var kind hir.ExprKind
	switch k := e.Kind.(type) {
	case *syntax.ExprArray:
		kind = alloc(lc.a.NewExprArray(), hir.ExprArray{Elems: lc.lowerExprs(k.Elems)})
	case *syntax.ExprConstBlock:
		kind = lc.lowerConstBlock(k.AnonConst)
	case *syntax.ExprRepeat:
		el := lc.lowerExpr(k.Elem)
		kind = alloc(lc.a.NewExprRepeat(), hir.ExprRepeat{Elem: el, Count: lc.lowerArrayLengthToConstArg(k.Count)})
	case *syntax.ExprTup:
		kind = alloc(lc.a.NewExprTup(), hir.ExprTup{Elems: lc.lowerExprs(k.Elems)})
	case *syntax.ExprCall:
		if idx := lc.legacyConstGenericArgs(k.Func); idx != nil {
			kind = lc.lowerLegacyConstGenerics(k.Func, k.Args, idx)
		} else {
			f := lc.lowerExpr(k.Func)
			kind = alloc(lc.a.NewExprCall(), hir.ExprCall{Fn: f, Args: lc.lowerExprs(k.Args)})
		}
	case *syntax.MethodCall:
		seg := lc.lowerPathSegment(e.Span, &k.Seg, paramOptional, argsErr, disallowed(posPath), false)
		recv := lc.lowerExpr(k.Receiver)
		args := lc.lowerExprs(k.Args)
		kind = alloc(lc.a.NewExprMethodCall(), hir.ExprMethodCall{Segment: seg, Receiver: recv, Args: args, Span: k.Span})
	case *syntax.ExprBinary:
		op := hir.BinOp{Node: hir.BinOpKind(k.Op.Kind), Span: k.Op.Span}
		lhs := lc.lowerExpr(k.Lhs)
		rhs := lc.lowerExpr(k.Rhs)
		kind = alloc(lc.a.NewExprBinary(), hir.ExprBinary{Op: op, Lhs: lhs, Rhs: rhs})
	case *syntax.ExprUnary:
		kind = alloc(lc.a.NewExprUnary(), hir.ExprUnary{Op: hir.UnOp(k.Op), Expr: lc.lowerExpr(k.Expr)})
	case *syntax.ExprLit:
		kind = alloc(lc.a.NewExprLit(), hir.ExprLit{Lit: lowerLit(k.Lit, e.Span)})
	case *syntax.ExprIncludedBytes:
		kind = alloc(lc.a.NewExprLit(), hir.ExprLit{Lit: hir.Lit{Kind: hir.LitByteStr, Str: string(k.Bytes), Span: e.Span}})
	case *syntax.ExprCast:
		ex := lc.lowerExpr(k.Expr)
		kind = alloc(lc.a.NewExprCast(), hir.ExprCast{Expr: ex, Ty: lc.lowerTy(k.Ty, disallowed(posCast))})
	case *syntax.ExprType:
		ex := lc.lowerExpr(k.Expr)
		kind = alloc(lc.a.NewExprType(), hir.ExprType{Expr: ex, Ty: lc.lowerTy(k.Ty, disallowed(posCast))})
	case *syntax.ExprAddrOf:
		kind = alloc(lc.a.NewExprAddrOf(), hir.ExprAddrOf{Kind: hir.BorrowKind(k.Kind), Mutbl: hir.Mutability(k.Mut), Expr: lc.lowerExpr(k.Expr)})
	case *syntax.ExprLet:
		pat := lc.lowerPat(k.Pat)
		kind = alloc(lc.a.NewLetExpr(), hir.LetExpr{Span: k.Span, Pat: pat, Init: lc.lowerExpr(k.Expr)})
	case *syntax.ExprIf:
		kind = lc.lowerExprIf(k.Cond, k.Then, k.Else)
	case *syntax.ExprWhile:
		lc.withLoopScope(hirId, func() {
			sp := lc.markSpanWithReason(base.DesugaringWhileLoop, e.Span)
			label := lc.lowerLabel(k.Label, e.ID, hirId)
			kind = lc.lowerExprWhileInLoopScope(sp, k.Cond, k.Body, label)
		})
	case *syntax.ExprLoop:
		lc.withLoopScope(hirId, func() {
			label := lc.lowerLabel(k.Label, e.ID, hirId)
			kind = alloc(lc.a.NewExprLoop(), hir.ExprLoop{Body: lc.lowerBlock(k.Body, false), Label: label, Source: hir.LoopLoop, Span: k.Span})
		})
	case *syntax.ExprTryBlock:
		kind = lc.lowerExprTryBlock(k.Block, k.Ty)
	case *syntax.ExprMatch:
		scrut := lc.lowerExpr(k.Scrutinee)
		arms := lc.a.SlicePArm(len(k.Arms))
		for i, a := range k.Arms {
			arms[i] = lc.lowerArm(a)
		}
		src := hir.MatchSource{Kind: hir.MatchNormal}
		if k.Kind == syntax.MatchPostfix {
			src.Kind = hir.MatchPostfix
		}
		kind = alloc(lc.a.NewExprMatch(), hir.ExprMatch{Scrutinee: scrut, Arms: arms, Source: src})
	case *syntax.ExprAwait:
		kind = lc.makeLoweredAwait(k.Span, lc.lowerExpr(k.Expr), futureKindFuture)
	case *syntax.ExprMove:
		n := len(lc.moveExprBindings)
		if n == 0 || lc.moveExprBindings[n-1] == nil {
			base.Bugf("`move(...)` is only supported in closures and async/gen blocks")
		}
		ident, binding := lc.recordMoveExpr(e.ID, k.Expr, k.Span)
		res := hir.LocalRes(binding)
		seg := lc.pathSegment(ident, lc.nextId(), res)
		kind = alloc(lc.a.NewExprPath(), hir.ExprPath{QPath: alloc(lc.a.NewQPathResolved(), hir.QPathResolved{Path: alloc(lc.a.NewPath(), hir.Path{Span: e.Span, Res: res, Segments: []*hir.PathSegment{seg}})})})
	case *syntax.ExprUse:
		kind = alloc(lc.a.NewExprUse(), hir.ExprUse{Expr: lc.lowerExpr(k.Expr), Span: k.Span})
	case *syntax.ExprGen:
		var desugaring hir.CoroutineDesugaring
		switch k.Kind {
		case syntax.CoroutineAsync:
			desugaring = hir.DesugaringAsync
		case syntax.CoroutineGen:
			desugaring = hir.DesugaringGen
		default:
			desugaring = hir.DesugaringAsyncGen
		}
		state := lc.withMoveExprBindings(&moveExprState{}, func() {
			kind = lc.makeDesugaredCoroutineExpr(lowerCaptureBy(k.Capture), e.ID, nil, k.DeclSpan, e.Span, desugaring,
				hir.CoroutineSourceBlock, func() *hir.Expr {
					var b *hir.Expr
					lc.withNewScopes(func() { b = lc.lowerBlockExpr(k.Block) })
					return b
				})
		})
		ex := alloc(lc.a.NewExpr(), hir.Expr{HirId: hirId, Kind: kind, Span: span})
		return lc.lowerExprWithMoveExprInitializers(ex, state, collectMoveExprInitializers(func(v syntax.Visitor) { v.VisitBlock(v, k.Block) }), e.Span)
	case *syntax.ExprBlock:
		blockId := lc.lowerNodeId(k.Block.ID)
		label := lc.lowerLabel(k.Label, k.Block.ID, blockId)
		kind = alloc(lc.a.NewExprBlock(), hir.ExprBlock{Block: lc.lowerBlockNoalloc(blockId, k.Block, label != nil), Label: label})
	case *syntax.ExprAssign:
		kind = lc.lowerExprAssign(k.Lhs, k.Rhs, k.Span, e.Span)
	case *syntax.ExprAssignOp:
		op := hir.AssignOp{Node: hir.AssignOpKind(k.Op.Kind), Span: k.Op.Span}
		lhs := lc.lowerExpr(k.Lhs)
		kind = alloc(lc.a.NewExprAssignOp(), hir.ExprAssignOp{Op: op, Lhs: lhs, Rhs: lc.lowerExpr(k.Rhs)})
	case *syntax.ExprFieldAccess:
		kind = alloc(lc.a.NewExprFieldAccess(), hir.ExprFieldAccess{Expr: lc.lowerExpr(k.Expr), Field: k.Ident})
	case *syntax.ExprIndex:
		b := lc.lowerExpr(k.Expr)
		kind = alloc(lc.a.NewExprIndex(), hir.ExprIndex{Base: b, Index: lc.lowerExpr(k.Index), Span: k.Span})
	case *syntax.ExprRange:
		span = lc.markSpanWithReason(base.DesugaringRangeExpr, span)
		kind = lc.lowerExprRange(span, k.Start, k.End, k.Limits)
	case *syntax.ExprUnderscore:
		base.Bugf("in expressions, `_` can only be used on the left-hand side of an assignment")
	case *syntax.ExprPath:
		kind = alloc(lc.a.NewExprPath(), hir.ExprPath{QPath: lc.lowerQPath(e.ID, k.QSelf, &k.Path, paramOptional, false, disallowed(posPath), nil)})
	case *syntax.ExprBreak:
		var val *hir.Expr
		if k.Expr != nil {
			val = lc.lowerExpr(k.Expr)
		}
		kind = alloc(lc.a.NewExprBreak(), hir.ExprBreak{Dest: lc.lowerJumpDestination(e.ID, k.Label), Value: val})
	case *syntax.ExprContinue:
		kind = alloc(lc.a.NewExprContinue(), hir.ExprContinue{Dest: lc.lowerJumpDestination(e.ID, k.Label)})
	case *syntax.ExprRet:
		var val *hir.Expr
		if k.Expr != nil {
			val = lc.lowerExpr(k.Expr)
		}
		kind = lc.checkedReturn(val)
	case *syntax.ExprYeet:
		kind = lc.lowerExprYeet(e.Span, k.Expr)
	case *syntax.ExprBecome:
		kind = alloc(lc.a.NewExprBecome(), hir.ExprBecome{Expr: lc.lowerExpr(k.Expr)})
	case *syntax.InlineAsm:
		kind = lc.lowerInlineAsm(e.Span, k)
	case *syntax.FormatArgs:
		kind = lc.lowerFormatArgs(e.Span, k)
	case *syntax.ExprOffsetOf:
		kind = alloc(lc.a.NewExprOffsetOf(), hir.ExprOffsetOf{Container: lc.lowerTy(k.Container, disallowed(posOffsetOf)), Fields: k.Fields})
	case *syntax.StructExpr:
		var tail hir.StructTailExpr
		switch k.Rest.Kind {
		case syntax.StructRestBase:
			tail = hir.StructTailExpr{Kind: hir.StructTailBase, Base: lc.lowerExpr(k.Rest.Base)}
		case syntax.StructRestRest:
			tail = hir.StructTailExpr{Kind: hir.StructTailDefaultFields, Span: k.Rest.Span}
		}
		qpath := lc.lowerQPath(e.ID, k.QSelf, &k.Path, paramOptional, false, disallowed(posPath), nil)
		fields := lc.a.SlicePExprField(len(k.Fields))
		for i, f := range k.Fields {
			fields[i] = lc.lowerExprField(f)
		}
		kind = alloc(lc.a.NewExprStruct(), hir.ExprStruct{QPath: qpath, Fields: fields, Tail: tail})
	case *syntax.ExprYield:
		kind = lc.lowerExprYield(e.Span, k.Expr)
	case *syntax.ExprUnsafeBinderCast:
		ex := lc.lowerExpr(k.Expr)
		var ty *hir.Ty
		if k.Ty != nil {
			ty = lc.lowerTy(k.Ty, disallowed(posCast))
		}
		kind = alloc(lc.a.NewExprUnsafeBinderCast(), hir.ExprUnsafeBinderCast{Kind: hir.UnsafeBinderCastKind(k.Kind), Expr: ex, Ty: ty})
	case *syntax.ExprTry:
		kind = lc.lowerExprTry(e.Span, k.Expr)
	case *syntax.ExprGcaMacro:
		base.Unsupportedf(e.Span, "`gca!()` constants in expression position")
	case *syntax.MacCall:
		base.Bugf("lower: unexpanded expression macro")
	default:
		base.Bugf("lower: unknown expression kind %T", e.Kind)
	}
	return alloc(lc.a.NewExpr(), hir.Expr{HirId: hirId, Kind: kind, Span: span})
}

func (lc *loweringContext) lowerConstBlock(c *syntax.AnonConst) *hir.ConstBlock {
	var out *hir.ConstBlock
	lc.withNewScopes(func() {
		def := lc.localDefId(c.ID)
		hirId := lc.lowerNodeId(c.ID)
		var body hir.BodyId
		lc.withMoveExprBindings(nil, func() { body = lc.lowerConstBody(c.Value.Span, c.Value) })
		out = alloc(lc.a.NewConstBlock(), hir.ConstBlock{DefId: def, HirId: hirId, Body: body})
	})
	return out
}

// lowerLit converts a token literal into a HIR literal value.
func lowerLit(l syntax.Lit, sp base.Span) hir.Lit {
	v, err := syntax.LitValueFromToken(l)
	if err != nil {
		base.Bugf("invalid literal at %v: %v", sp, err)
	}
	return litValueToHir(&v, sp)
}

func litValueToHir(v *syntax.LitValue, sp base.Span) hir.Lit {
	out := hir.Lit{Span: sp}
	switch v.Kind {
	case syntax.LvStr:
		out.Kind, out.Str = hir.LitStr, v.Str
		out.Style = hir.StrStyle{Raw: v.Style.Raw, Hashes: v.Style.N}
	case syntax.LvByteStr:
		out.Kind, out.Str = hir.LitByteStr, string(v.Bytes)
		out.Style = hir.StrStyle{Raw: v.Style.Raw, Hashes: v.Style.N}
	case syntax.LvCStr:
		out.Kind, out.Str = hir.LitCStr, string(v.Bytes)
		out.Style = hir.StrStyle{Raw: v.Style.Raw, Hashes: v.Style.N}
	case syntax.LvByte:
		out.Kind, out.Byte = hir.LitByte, v.Byte
	case syntax.LvChar:
		out.Kind, out.Char = hir.LitChar, v.Char
	case syntax.LvInt:
		out.Kind, out.Int = hir.LitInt, v.Int
		out.IntType = hir.LitIntType{Kind: hir.LitIntKind(v.IntTy.Kind), Int: hir.IntTy(v.IntTy.Int), Uint: hir.UintTy(v.IntTy.Uint)}
	case syntax.LvFloat:
		out.Kind, out.Str = hir.LitFloat, v.Str
		out.FloatType = hir.LitFloatType{Suffixed: v.FloatTy.Suffixed, Ty: hir.FloatTy(v.FloatTy.Ty)}
	case syntax.LvBool:
		out.Kind, out.Bool = hir.LitBool, v.Bool
	}
	return out
}

// legacyConstGenericArgs returns the argument positions of a call to a
// `#[rustc_legacy_const_generics]` function of another crate.
func (lc *loweringContext) legacyConstGenericArgs(f *syntax.Expr) []int {
	p, ok := f.Kind.(*syntax.ExprPath)
	if !ok || p.QSelf != nil || p.Path.Segments[len(p.Path.Segments)-1].Args != nil {
		return nil
	}
	r, ok := lc.fullRes(f.ID)
	if !ok {
		return nil
	}
	def, ok := r.R.OptDefId()
	if !ok || def.Krate == lc.owner.Krate {
		return nil
	}
	a := findAttr(lc.tcx.Attrs(def), "rustc_legacy_const_generics")
	if a == nil || a.Normal.Item.Args.Kind != syntax.AttrArgsDelimited {
		return nil
	}
	var idx []int
	for _, tt := range a.Normal.Item.Args.Delim.Tokens.Trees() {
		if tt.Group != nil || tt.Token.Kind != syntax.TokLiteral {
			continue
		}
		v, err := syntax.LitValueFromToken(tt.Token.Lit())
		if err != nil || v.Kind != syntax.LvInt {
			base.Bugf("malformed `rustc_legacy_const_generics` attribute")
		}
		idx = append(idx, int(v.Int.Lo))
	}
	return idx
}

func (lc *loweringContext) lowerLegacyConstGenerics(f *syntax.Expr, args []*syntax.Expr, idx []int) hir.ExprKind {
	isLegacy := func(i int) bool {
		for _, j := range idx {
			if j == i {
				return true
			}
		}
		return false
	}
	var realArgs []*syntax.Expr
	var generic []syntax.AngleBracketedArg
	for i, a := range args {
		if !isLegacy(i) {
			realArgs = append(realArgs, a)
			continue
		}
		if willCreateDefIds(a) {
			base.Bugf("invalid argument to a legacy const generic: cannot have const blocks, closures, async blocks or items")
		}
		ac := &syntax.AnonConst{ID: a.ID, Value: a}
		if lc.synthAnon == nil {
			lc.synthAnon = map[*syntax.AnonConst]base.DefId{}
		}
		lc.synthAnon[ac] = lc.syntheticDefId(SyntheticLegacyConstArg, a.ID)
		generic = append(generic, ac)
	}
	p := f.Kind.(*syntax.ExprPath)
	path := p.Path
	path.Segments = append([]syntax.PathSegment(nil), path.Segments...)
	last := &path.Segments[len(path.Segments)-1]
	last.Args = &syntax.AngleBracketedArgs{Args: generic}
	nf := *f
	nf.Kind = &syntax.ExprPath{Path: path}
	fn := lc.lowerExpr(&nf)
	return alloc(lc.a.NewExprCall(), hir.ExprCall{Fn: fn, Args: lc.lowerExprs(realArgs)})
}

// willCreateDefIds is rustc's WillCreateDefIdsVisitor.
func willCreateDefIds(e *syntax.Expr) bool {
	v := &defCreatorFinder{}
	v.VisitExpr(v, e)
	return v.found
}

type defCreatorFinder struct {
	syntax.DefaultVisitor
	found bool
}

func (f *defCreatorFinder) VisitAnonConst(syntax.Visitor, *syntax.AnonConst) { f.found = true }
func (f *defCreatorFinder) VisitItem(syntax.Visitor, *syntax.Item)           { f.found = true }
func (f *defCreatorFinder) VisitExpr(v syntax.Visitor, e *syntax.Expr) {
	if f.found {
		return
	}
	switch e.Kind.(type) {
	case *syntax.ExprGen, *syntax.ExprConstBlock, *syntax.Closure:
		f.found = true
		return
	}
	syntax.WalkExpr(v, e)
}

func (lc *loweringContext) lowerExprIf(cond *syntax.Expr, then *syntax.Block, els *syntax.Expr) hir.ExprKind {
	c := lc.lowerExpr(cond)
	t := lc.lowerBlockExpr(then)
	out := alloc(lc.a.NewExprIf(), hir.ExprIf{Cond: c, Then: t})
	if els != nil {
		out.Else = lc.lowerExpr(els)
	}
	return out
}

// lowerExprWhileInLoopScope desugars `while cond body` into
// `loop { if cond body else { break } }`.
func (lc *loweringContext) lowerExprWhileInLoopScope(sp base.Span, cond *syntax.Expr, body *syntax.Block, label *hir.Label) hir.ExprKind {
	var c *hir.Expr
	lc.withLoopConditionScope(func() { c = lc.lowerExpr(cond) })
	then := lc.lowerBlockExpr(body)
	brk := lc.exprBreak(sp)
	stmtBreak := lc.stmtExpr(sp, brk)
	elseBlk := lc.blockAll(sp, []*hir.Stmt{stmtBreak}, nil)
	elseExpr := lc.exprBlock(elseBlk)
	ifExpr := lc.expr(sp, alloc(lc.a.NewExprIf(), hir.ExprIf{Cond: c, Then: then, Else: elseExpr}))
	blk := lc.blockExpr(ifExpr)
	return alloc(lc.a.NewExprLoop(), hir.ExprLoop{Body: blk, Label: label, Source: hir.LoopWhile, Span: withHi(sp, cond.Span.Hi)})
}

// lowerExprTryBlock desugars `try { stmts; e }` into
// `{ stmts; Try::from_output(e) }`.
func (lc *loweringContext) lowerExprTryBlock(body *syntax.Block, ty *syntax.Ty) hir.ExprKind {
	bodyId := lc.lowerNodeId(body.ID)
	scope := tryBlockScope{kind: tryScopeHomogeneous, block: bodyId}
	if ty != nil {
		scope.kind = tryScopeHeterogeneous
	}
	var whole *hir.Block
	lc.withTryBlockScope(scope, func() {
		blk := lc.lowerBlockNoalloc(bodyId, body, true)
		var trySpan base.Span
		var tail *hir.Expr
		if blk.Expr != nil {
			tail = blk.Expr
			blk.Expr = nil
			trySpan = lc.markSpanWithReason(base.DesugaringTryBlock, tail.Span)
		} else {
			trySpan = lc.markSpanWithReason(base.DesugaringTryBlock, endPoint(body.Span))
			tail = lc.exprUnit(trySpan)
		}
		okSpan := lc.markSpanWithReason(base.DesugaringTryBlock, tail.Span)
		blk.Expr = lc.wrapInTryConstructor(middle.LangItemTryTraitFromOutput, trySpan, tail, okSpan)
		whole = blk
	})
	if ty != nil {
		t := lc.lowerTy(ty, disallowed(posPath))
		be := lc.exprBlock(whole)
		return alloc(lc.a.NewExprType(), hir.ExprType{Expr: be, Ty: t})
	}
	return alloc(lc.a.NewExprBlock(), hir.ExprBlock{Block: whole})
}

func (lc *loweringContext) wrapInTryConstructor(item middle.LangItem, methodSpan base.Span, e *hir.Expr, overall base.Span) *hir.Expr {
	ctor := lc.exprLangItemPath(methodSpan, item)
	return lc.exprCall(overall, ctor, []*hir.Expr{e})
}

func (lc *loweringContext) lowerArm(a *syntax.Arm) *hir.Arm {
	pat := lc.lowerPat(a.Pat)
	var guard *hir.Expr
	if a.Guard != nil {
		guard = lc.lowerExpr(a.Guard.Cond)
	}
	hirId := lc.nextId()
	lc.lowerAttrs(hirId.Local, a.Attrs)
	isNever := pat.IsNeverPattern()
	var body *hir.Expr
	if a.Body != nil {
		body = lc.lowerExpr(a.Body)
	}
	if body == nil || isNever {
		if !isNever {
			base.Bugf("`match` arm with no body")
		}
		blk := alloc(lc.a.NewBlock(), hir.Block{HirId: lc.nextId(), Span: a.Span})
		body = alloc(lc.a.NewExpr(), hir.Expr{HirId: lc.nextId(), Kind: alloc(lc.a.NewExprLoop(), hir.ExprLoop{Body: blk, Source: hir.LoopLoop, Span: a.Span}), Span: a.Span})
	}
	return alloc(lc.a.NewArm(), hir.Arm{HirId: hirId, Pat: pat, Guard: guard, Body: body, Span: a.Span})
}

func lowerCaptureBy(c syntax.CaptureBy) hir.CaptureBy {
	switch c.Kind {
	case syntax.CaptureByValue:
		return hir.CaptureByValue
	case syntax.CaptureByUse:
		return hir.CaptureByUse
	}
	return hir.CaptureByRef
}

// makeDesugaredCoroutineExpr builds the closure expression of an
// async/gen/async gen block or fn body:
// `static move? |<_task_context?>| -> <ret> { <body> }`.
func (lc *loweringContext) makeDesugaredCoroutineExpr(capture hir.CaptureBy, closureNode syntax.NodeId, retTy *hir.FnRetTy,
	fnDeclSpan, span base.Span, desugaring hir.CoroutineDesugaring, source hir.CoroutineSource, body func() *hir.Expr) hir.ExprKind {
	closureDef := lc.localDefId(closureNode)
	coroKind := hir.CoroutineKind{Desugared: true, Desugaring: desugaring, Source: source}
	var inputs []*hir.Ty
	var params []*hir.Param
	var taskContext *hir.HirId
	if desugaring == hir.DesugaringAsync || desugaring == hir.DesugaringAsyncGen {
		unstable := lc.markSpanWithReason(base.DesugaringAsync, span)
		resumeTy := lc.makeLangItemQPath(middle.LangItemResumeTy, unstable, nil)
		inputs = []*hir.Ty{{HirId: lc.nextId(), Kind: alloc(lc.a.NewTyPath(), hir.TyPath{QPath: resumeTy}), Span: unstable}}
		pat, tcId := lc.patIdentBindingMode(span, base.Ident{Name: "_task_context"}, hir.BindingMut)
		params = []*hir.Param{{HirId: lc.nextId(), Pat: pat, TySpan: span, Span: span}}
		taskContext = &tcId
	}
	output := hir.FnRetTy{DefaultSpan: span}
	if retTy != nil {
		output = *retTy
	}
	decl := alloc(lc.a.NewFnDecl(), hir.FnDecl{Inputs: inputs, Output: output, Splatted: -1})
	bodyId := lc.lowerBody(func() ([]*hir.Param, *hir.Expr) {
		ck := coroKind
		lc.coroutineKind = &ck
		old := lc.taskContext
		if taskContext != nil {
			lc.taskContext = taskContext
		}
		res := body()
		lc.taskContext = old
		return params, res
	})
	var captures []hir.ExplicitCapture
	if n := len(lc.moveExprBindings); source == hir.CoroutineSourceBlock && n > 0 && lc.moveExprBindings[n-1] != nil {
		captures = lc.moveExprBindings[n-1].explicitCaptures()
	}
	return alloc(lc.a.NewClosure(), hir.Closure{
		DefId:            closureDef,
		CaptureClause:    capture,
		FnDecl:           decl,
		Body:             bodyId,
		FnDeclSpan:       fnDeclSpan,
		Kind:             hir.ClosureKind{Tag: hir.ClosureCoroutine, Coroutine: coroKind},
		Constness:        hir.ConstnessNot,
		ExplicitCaptures: captures,
	})
}

type futureKind uint8

const (
	futureKindFuture futureKind = iota
	futureKindAsyncIterator
)

// makeLoweredAwait desugars `<expr>.await` into the poll loop.
func (lc *loweringContext) makeLoweredAwait(awaitKwSpan base.Span, e *hir.Expr, fk futureKind) hir.ExprKind {
	fullSpan := e.Span.To(awaitKwSpan)
	isAsyncGen := false
	switch {
	case lc.coroutineKind != nil && lc.coroutineKind.Desugared && lc.coroutineKind.Desugaring == hir.DesugaringAsync:
	case lc.coroutineKind != nil && lc.coroutineKind.Desugared && lc.coroutineKind.Desugaring == hir.DesugaringAsyncGen:
		isAsyncGen = true
	default:
		base.Bugf("`await` is only allowed inside `async` functions and blocks")
	}
	span := lc.markSpanWithReason(base.DesugaringAwait, awaitKwSpan)
	genFutureSpan := lc.markSpanWithReason(base.DesugaringAwait, fullSpan)
	exprHirId := e.HirId

	awaitee := base.Ident{Name: "__awaitee"}
	awaiteePat, awaiteeHid := lc.patIdentBindingMode(genFutureSpan, awaitee, hir.BindingMut)
	taskCtx := base.Ident{Name: "_task_context"}

	var pollExpr *hir.Expr
	{
		aw := lc.exprIdent(span, awaitee, awaiteeHid)
		refMut := lc.exprMutAddrOf(span, aw)
		if lc.taskContext == nil {
			base.Bugf("use of `await` outside of an async context")
		}
		tc := lc.exprIdent(span, taskCtx, *lc.taskContext)
		newUnchecked := lc.exprCallLangItemFn(span, middle.LangItemPinNewUnchecked, []*hir.Expr{refMut})
		getContext := lc.exprCallLangItemFn(genFutureSpan, middle.LangItemGetContext, []*hir.Expr{tc})
		var call *hir.Expr
		if fk == futureKindFuture {
			call = lc.exprCallLangItemFn(span, middle.LangItemFuturePoll, []*hir.Expr{newUnchecked, getContext})
		} else {
			call = lc.exprCallLangItemFn(span, middle.LangItemAsyncIteratorPollNext, []*hir.Expr{newUnchecked, getContext})
		}
		pollExpr = lc.exprUnsafe(span, call)
	}

	loopHirId := lc.nextId()
	var readyArm *hir.Arm
	{
		x := base.Ident{Name: "result"}
		xPat, xHid := lc.patIdent(genFutureSpan, x)
		xExpr := lc.exprIdent(genFutureSpan, x, xHid)
		field := lc.singlePatField(genFutureSpan, xPat)
		readyPat := lc.patLangItemVariant(span, middle.LangItemPollReady, field)
		var brk *hir.Expr
		lc.withLoopScope(loopHirId, func() {
			brk = lc.expr(genFutureSpan, alloc(lc.a.NewExprBreak(), hir.ExprBreak{Dest: lc.lowerLoopDestination(nil), Value: xExpr}))
		})
		readyArm = lc.arm(readyPat, brk, span)
	}
	var pendingArm *hir.Arm
	{
		pendingPat := lc.patLangItemVariant(span, middle.LangItemPollPending, nil)
		empty := lc.exprBlockEmpty(span)
		pendingArm = lc.arm(pendingPat, empty, span)
	}
	innerMatch := lc.exprMatch(span, pollExpr, []*hir.Arm{readyArm, pendingArm}, hir.MatchSource{Kind: hir.MatchAwaitDesugar})
	innerMatchStmt := lc.stmtExpr(span, innerMatch)

	var yieldStmt *hir.Stmt
	{
		var yielded *hir.Expr
		if isAsyncGen {
			yielded = lc.exprLangItemPath(span, middle.LangItemAsyncGenPending)
		} else {
			yielded = lc.exprUnit(span)
		}
		y := lc.expr(span, alloc(lc.a.NewExprYield(), hir.ExprYield{Value: yielded, Source: hir.YieldSource{Await: true, AwaitExpr: exprHirId}}))
		lhs := lc.exprIdent(span, taskCtx, *lc.taskContext)
		assign := lc.expr(span, alloc(lc.a.NewExprAssign(), hir.ExprAssign{Lhs: lhs, Rhs: y, Span: span}))
		yieldStmt = lc.stmtExpr(span, assign)
	}
	loopBlock := lc.blockAll(span, []*hir.Stmt{innerMatchStmt, yieldStmt}, nil)
	loopExpr := alloc(lc.a.NewExpr(), hir.Expr{HirId: loopHirId, Kind: alloc(lc.a.NewExprLoop(), hir.ExprLoop{Body: loopBlock, Source: hir.LoopLoop, Span: span}), Span: span})
	awaiteeArm := lc.arm(awaiteePat, loopExpr, span)
	intoFuture := e
	if fk == futureKindFuture {
		intoFuture = lc.exprCallLangItemFn(span, middle.LangItemIntoFutureIntoFuture, []*hir.Expr{e})
	}
	return alloc(lc.a.NewExprMatch(), hir.ExprMatch{Scrutinee: intoFuture, Arms: []*hir.Arm{awaiteeArm}, Source: hir.MatchSource{Kind: hir.MatchAwaitDesugar}})
}

// lowerExprAssign lowers assignments, destructuring complex left-hand
// sides into a `let` and per-place assignments.
func (lc *loweringContext) lowerExprAssign(lhs, rhs *syntax.Expr, eqSpan, wholeSpan base.Span) hir.ExprKind {
	if lc.isOrdinaryAssignLhs(lhs) {
		l := lc.lowerExpr(lhs)
		r := lc.lowerExpr(rhs)
		return alloc(lc.a.NewExprAssign(), hir.ExprAssign{Lhs: l, Rhs: r, Span: eqSpan})
	}
	var assignments []*hir.Stmt
	pat := lc.destructureAssign(lhs, eqSpan, &assignments)
	r := lc.lowerExpr(rhs)
	let := lc.stmtLetPat(nil, wholeSpan, r, pat, hir.LocalAssignDesugar)
	stmts := append([]*hir.Stmt{let}, assignments...)
	return alloc(lc.a.NewExprBlock(), hir.ExprBlock{Block: lc.blockAll(wholeSpan, stmts, nil)})
}

func (lc *loweringContext) isOrdinaryAssignLhs(lhs *syntax.Expr) bool {
	switch k := lhs.Kind.(type) {
	case *syntax.ExprArray, *syntax.StructExpr, *syntax.ExprTup, *syntax.ExprUnderscore:
		return false
	case *syntax.ExprPath:
		return !lc.isUnitStructPath(lhs)
	case *syntax.ExprCall:
		return !lc.isTupleStructPath(k.Func)
	case *syntax.ExprParen:
		if r, ok := k.Expr.Kind.(*syntax.ExprRange); ok && r.Start == nil && r.End == nil && r.Limits == syntax.RangeHalfOpen {
			return false
		}
		return lc.isOrdinaryAssignLhs(k.Expr)
	}
	return true
}

func (lc *loweringContext) isTupleStructPath(e *syntax.Expr) bool {
	if _, ok := e.Kind.(*syntax.ExprPath); !ok {
		return false
	}
	if pr, ok := lc.getPartialRes(e.ID); ok && pr.UnresolvedSegments == 0 && !pr.Base.R.ExpectedInTupleStructPat() {
		return false
	}
	return true
}

func (lc *loweringContext) isUnitStructPath(e *syntax.Expr) bool {
	if _, ok := e.Kind.(*syntax.ExprPath); !ok {
		return false
	}
	if pr, ok := lc.getPartialRes(e.ID); ok && pr.UnresolvedSegments == 0 && !pr.Base.R.ExpectedInUnitStructPat() {
		return false
	}
	return true
}

func isRestExpr(e *syntax.Expr) bool {
	r, ok := e.Kind.(*syntax.ExprRange)
	return ok && r.Start == nil && r.End == nil && r.Limits == syntax.RangeHalfOpen
}

func (lc *loweringContext) destructureAssign(lhs *syntax.Expr, eqSpan base.Span, assignments *[]*hir.Stmt) *hir.Pat {
	switch k := lhs.Kind.(type) {
	case *syntax.ExprUnderscore:
		return lc.patWithoutDbm(lhs.Span, alloc(lc.a.NewPatWild(), hir.PatWild{}))
	case *syntax.ExprArray:
		pats, rest, restSpan := lc.destructureSequence(k.Elems, eqSpan, assignments)
		var kind hir.PatKind
		if rest >= 0 {
			kind = alloc(lc.a.NewPatSlice(), hir.PatSlice{Before: pats[:rest], Slice: lc.patWithoutDbm(restSpan, alloc(lc.a.NewPatWild(), hir.PatWild{})), After: pats[rest:]})
		} else {
			kind = alloc(lc.a.NewPatSlice(), hir.PatSlice{Before: pats})
		}
		return lc.patWithoutDbm(lhs.Span, kind)
	case *syntax.ExprCall:
		if p, ok := k.Func.Kind.(*syntax.ExprPath); ok && lc.isTupleStructPath(k.Func) {
			pats, rest, _ := lc.destructureSequence(k.Args, eqSpan, assignments)
			qpath := lc.lowerQPath(k.Func.ID, p.QSelf, &p.Path, paramOptional, false, disallowed(posPath), nil)
			return lc.patWithoutDbm(lhs.Span, alloc(lc.a.NewPatTupleStruct(), hir.PatTupleStruct{QPath: qpath, Pats: pats, DotDot: dotDot(rest)}))
		}
	case *syntax.ExprPath:
		if lc.isUnitStructPath(lhs) {
			qpath := lc.lowerQPath(lhs.ID, k.QSelf, &k.Path, paramOptional, false, disallowed(posPath), nil)
			pe := alloc(lc.a.NewPatExpr(), hir.PatExpr{Kind: alloc(lc.a.NewPatExprPath(), hir.PatExprPath{QPath: qpath}), HirId: lc.nextId(), Span: lhs.Span})
			return lc.patWithoutDbm(lhs.Span, pe)
		}
	case *syntax.StructExpr:
		fields := lc.a.SlicePPatField(len(k.Fields))
		for i, f := range k.Fields {
			pat := lc.destructureAssign(f.Expr, eqSpan, assignments)
			fields[i] = alloc(lc.a.NewPatField(), hir.PatField{HirId: lc.nextId(), Ident: f.Ident, Pat: pat, IsShorthand: f.IsShorthand, Span: f.Span})
		}
		qpath := lc.lowerQPath(lhs.ID, k.QSelf, &k.Path, paramOptional, false, disallowed(posPath), nil)
		sp := alloc(lc.a.NewPatStruct(), hir.PatStruct{QPath: qpath, Fields: fields})
		switch k.Rest.Kind {
		case syntax.StructRestBase:
			base.Bugf("functional record updates are not allowed in destructuring assignments")
		case syntax.StructRestRest:
			sp.HasRest, sp.RestSpan = true, k.Rest.Span
		}
		return lc.patWithoutDbm(lhs.Span, sp)
	case *syntax.ExprTup:
		pats, rest, _ := lc.destructureSequence(k.Elems, eqSpan, assignments)
		return lc.patWithoutDbm(lhs.Span, alloc(lc.a.NewPatTuple(), hir.PatTuple{Pats: pats, DotDot: dotDot(rest)}))
	case *syntax.ExprParen:
		if isRestExpr(k.Expr) {
			return lc.patWithoutDbm(lhs.Span, alloc(lc.a.NewPatTuple(), hir.PatTuple{DotDot: hir.DotDotAt(0)}))
		}
		return lc.destructureAssign(k.Expr, eqSpan, assignments)
	}
	ident := base.Ident{Name: "lhs", Span: lhs.Span}
	pat, binding := lc.patIdentMut(lhs.Span, ident)
	identExpr := lc.exprIdent(lhs.Span, ident, binding)
	assign := alloc(lc.a.NewExprAssign(), hir.ExprAssign{Lhs: lc.lowerExpr(lhs), Rhs: identExpr, Span: eqSpan})
	e := lc.expr(lhs.Span, assign)
	*assignments = append(*assignments, lc.stmtExpr(lhs.Span, e))
	return pat
}

func dotDot(rest int) hir.DotDotPos {
	if rest < 0 {
		return hir.NoDotDot
	}
	return hir.DotDotAt(rest)
}

func (lc *loweringContext) destructureSequence(elems []*syntax.Expr, eqSpan base.Span, assignments *[]*hir.Stmt) ([]*hir.Pat, int, base.Span) {
	rest := -1
	var restSpan base.Span
	var pats []*hir.Pat
	for i, e := range elems {
		if isRestExpr(e) {
			if rest >= 0 {
				base.Bugf("`..` can only be used once per pattern")
			}
			rest, restSpan = i, e.Span
			continue
		}
		pats = append(pats, lc.destructureAssign(e, eqSpan, assignments))
	}
	return pats, rest, restSpan
}

// lowerExprRangeClosed desugars `a..=b` into `RangeInclusive::new(a, b)`.
func (lc *loweringContext) lowerExprRangeClosed(sp base.Span, e1, e2 *syntax.Expr) hir.ExprKind {
	a := lc.lowerExpr(e1)
	b := lc.lowerExpr(e2)
	fnPath := lc.makeLangItemQPath(middle.LangItemRangeInclusiveNew, sp, nil)
	fnExpr := lc.expr(sp, alloc(lc.a.NewExprPath(), hir.ExprPath{QPath: fnPath}))
	return alloc(lc.a.NewExprCall(), hir.ExprCall{Fn: fnExpr, Args: []*hir.Expr{a, b}})
}

func (lc *loweringContext) lowerExprRange(sp base.Span, e1, e2 *syntax.Expr, lims syntax.RangeLimits) hir.ExprKind {
	newRange := lc.feature("new_range")
	var item middle.LangItem
	switch {
	case e1 == nil && e2 == nil && lims == syntax.RangeHalfOpen:
		item = middle.LangItemRangeFull
	case e1 != nil && e2 == nil && lims == syntax.RangeHalfOpen:
		item = pickLang(newRange, middle.LangItemRangeFromCopy, middle.LangItemRangeFrom)
	case e1 == nil && e2 != nil && lims == syntax.RangeHalfOpen:
		item = middle.LangItemRangeTo
	case e1 != nil && e2 != nil && lims == syntax.RangeHalfOpen:
		item = pickLang(newRange, middle.LangItemRangeCopy, middle.LangItemRange)
	case e1 == nil && e2 != nil:
		item = pickLang(newRange, middle.LangItemRangeToInclusiveCopy, middle.LangItemRangeToInclusive)
	case e1 != nil && e2 != nil:
		if !newRange {
			return lc.lowerExprRangeClosed(sp, e1, e2)
		}
		item = middle.LangItemRangeInclusiveCopy
	default:
		base.Bugf("inclusive range with no end")
	}
	var fields []*hir.ExprField
	add := func(name string, e *syntax.Expr) {
		fsp := lc.markSpanWithReason(base.DesugaringRangeExpr, e.Span)
		ex := lc.lowerExpr(e)
		fields = append(fields, lc.exprField(base.Ident{Name: name, Span: fsp}, ex, fsp))
	}
	if e1 != nil {
		add("start", e1)
	}
	if e2 != nil {
		name := "end"
		if item == middle.LangItemRangeInclusiveCopy || item == middle.LangItemRangeToInclusiveCopy {
			name = "last"
		}
		add(name, e2)
	}
	return alloc(lc.a.NewExprStruct(), hir.ExprStruct{QPath: lc.makeLangItemQPath(item, sp, nil), Fields: fields})
}

func pickLang(cond bool, a, b middle.LangItem) middle.LangItem {
	if cond {
		return a
	}
	return b
}

// lowerLabel records the HirId a label refers to.
func (lc *loweringContext) lowerLabel(l *syntax.Label, dest syntax.NodeId, destHir hir.HirId) *hir.Label {
	if l == nil {
		return nil
	}
	lc.identLabelToLocal[dest] = destHir.Local
	return alloc(lc.a.NewLabel(), hir.Label{Ident: l.Ident})
}

// lowerLoopDestination resolves a break/continue target; dest nil means
// the innermost loop.
func (lc *loweringContext) lowerLoopDestination(dest *labelUse) hir.Destination {
	if dest == nil {
		if lc.loopScope == nil {
			return hir.Destination{TargetId: hir.InvalidHirId}
		}
		return hir.Destination{TargetId: *lc.loopScope}
	}
	target := hir.InvalidHirId
	if t, ok := lc.r.LabelRes(dest.id); ok {
		l, ok := lc.identLabelToLocal[t]
		if !ok {
			base.Bugf("lower: label target %d not lowered", t)
		}
		target = lc.localHirId(l)
	}
	return hir.Destination{Label: alloc(lc.a.NewLabel(), hir.Label{Ident: dest.label.Ident}), TargetId: target}
}

type labelUse struct {
	id    syntax.NodeId
	label *syntax.Label
}

func (lc *loweringContext) lowerJumpDestination(id syntax.NodeId, l *syntax.Label) hir.Destination {
	if lc.isInLoopCondition && l == nil {
		return hir.Destination{TargetId: hir.InvalidHirId}
	}
	if l == nil {
		return lc.lowerLoopDestination(nil)
	}
	return lc.lowerLoopDestination(&labelUse{id: id, label: l})
}

func (lc *loweringContext) lowerExprField(f *syntax.ExprField) *hir.ExprField {
	hirId := lc.lowerNodeId(f.ID)
	lc.lowerAttrs(hirId.Local, f.Attrs)
	return alloc(lc.a.NewExprField(), hir.ExprField{HirId: hirId, Ident: f.Ident, Expr: lc.lowerExpr(f.Expr), Span: f.Span, IsShorthand: f.IsShorthand})
}

func (lc *loweringContext) lowerExprYield(sp base.Span, e *syntax.Expr) hir.ExprKind {
	var yielded *hir.Expr
	if e != nil {
		yielded = lc.lowerExpr(e)
	} else {
		yielded = lc.exprUnit(sp)
	}
	isAsyncGen := false
	switch {
	case lc.coroutineKind == nil:
		base.Bugf("`yield` can only be used in `#[coroutine]` closures, or `gen` blocks")
	case lc.coroutineKind.Desugared && lc.coroutineKind.Desugaring == hir.DesugaringAsync:
		base.Bugf("`async` coroutines are not yet supported")
	case lc.coroutineKind.Desugared && lc.coroutineKind.Desugaring == hir.DesugaringAsyncGen:
		isAsyncGen = true
	}
	if !isAsyncGen {
		return alloc(lc.a.NewExprYield(), hir.ExprYield{Value: yielded, Source: hir.YieldSource{AwaitExpr: hir.InvalidHirId}})
	}
	desugar := lc.markSpanWithReason(base.DesugaringAsync, sp)
	wrapped := lc.exprCallLangItemFn(desugar, middle.LangItemAsyncGenReady, []*hir.Expr{yielded})
	y := lc.expr(sp, alloc(lc.a.NewExprYield(), hir.ExprYield{Value: wrapped, Source: hir.YieldSource{AwaitExpr: hir.InvalidHirId}}))
	if lc.taskContext == nil {
		base.Bugf("use of `yield` outside of an async gen context")
	}
	lhs := lc.exprIdent(desugar, base.Ident{Name: "_task_context"}, *lc.taskContext)
	return alloc(lc.a.NewExprAssign(), hir.ExprAssign{Lhs: lhs, Rhs: y, Span: sp})
}

// lowerExprFor desugars `for pat in head body` (and `for await`).
func (lc *loweringContext) lowerExprFor(e *syntax.Expr, f *syntax.ForLoop) *hir.Expr {
	head := lc.lowerExpr(f.Iter)
	pat := lc.lowerPat(f.Pat)
	forSpan := lc.markSpanWithReason(base.DesugaringForLoop, e.Span)
	forCtxt := forSpan.Ctxt
	hs, _ := findAncestorInSameCtxt(head.Span, e.Span)
	headSpan := hs.WithCtxt(forCtxt)
	ps, _ := findAncestorInSameCtxt(pat.Span, e.Span)
	patSpan := ps.WithCtxt(forCtxt)

	loopHirId := lc.lowerNodeId(e.ID)
	label := lc.lowerLabel(f.Label, e.ID, loopHirId)

	var noneArm *hir.Arm
	{
		var brk *hir.Expr
		lc.withLoopScope(loopHirId, func() { brk = lc.exprBreak(forSpan) })
		p := lc.patNone(forSpan)
		noneArm = lc.arm(p, brk, forSpan)
	}
	var someArm *hir.Arm
	{
		somePat := lc.patSome(patSpan, pat)
		var bodyBlock *hir.Block
		lc.withLoopScope(loopHirId, func() { bodyBlock = lc.lowerBlock(f.Body, false) })
		bodyExpr := lc.exprBlock(bodyBlock)
		someArm = lc.arm(somePat, bodyExpr, forSpan)
	}
	iter := base.Ident{Name: "iter"}
	iterPat, iterHid := lc.patIdentBindingMode(headSpan, iter, hir.BindingMut)

	var matchExpr *hir.Expr
	{
		it := lc.exprIdent(headSpan, iter, iterHid)
		var next *hir.Expr
		if f.Kind == syntax.ForLoopFor {
			refMut := lc.exprMutAddrOf(headSpan, it)
			next = lc.exprCallLangItemFn(headSpan, middle.LangItemIteratorNext, []*hir.Expr{refMut})
		} else {
			refMut := lc.exprMutAddrOf(headSpan, it)
			pinned := lc.exprCallLangItemFn(headSpan, middle.LangItemPinNewUnchecked, []*hir.Expr{refMut})
			unsafeE := lc.exprUnsafe(headSpan, pinned)
			kind := lc.makeLoweredAwait(headSpan, unsafeE, futureKindAsyncIterator)
			next = alloc(lc.a.NewExpr(), hir.Expr{HirId: lc.nextId(), Kind: kind, Span: headSpan})
		}
		matchExpr = lc.exprMatch(headSpan, next, []*hir.Arm{noneArm, someArm}, hir.MatchSource{Kind: hir.MatchForLoopDesugar})
	}
	matchStmt := lc.stmtExpr(forSpan, matchExpr)
	loopBlock := lc.blockAll(forSpan, []*hir.Stmt{matchStmt}, nil)
	loopKind := alloc(lc.a.NewExprLoop(), hir.ExprLoop{Body: loopBlock, Label: label, Source: hir.LoopForLoop, Span: withHi(forSpan, head.Span.Hi)})
	loopExpr := alloc(lc.a.NewExpr(), hir.Expr{HirId: loopHirId, Kind: loopKind, Span: forSpan})
	iterArm := lc.arm(iterPat, loopExpr, forSpan)

	var outer *hir.Expr
	if f.Kind == syntax.ForLoopFor {
		intoIter := lc.exprCallLangItemFn(headSpan, middle.LangItemIntoIterIntoIter, []*hir.Expr{head})
		outer = lc.exprMatch(forSpan, intoIter, []*hir.Arm{iterArm}, hir.MatchSource{Kind: hir.MatchForLoopDesugar})
	} else {
		asyncIterPat, asyncIterId := lc.patIdentBindingMode(headSpan, iter, hir.BindingRefMut)
		it := lc.exprIdent(headSpan, iter, asyncIterId)
		pinned := lc.exprCallLangItemFn(headSpan, middle.LangItemPinNewUnchecked, []*hir.Expr{it})
		unsafeE := lc.exprUnsafe(headSpan, pinned)
		inner := lc.exprMatch(forSpan, unsafeE, []*hir.Arm{iterArm}, hir.MatchSource{Kind: hir.MatchForLoopDesugar})
		into := lc.exprCallLangItemFn(headSpan, middle.LangItemIntoAsyncIterIntoIter, []*hir.Expr{head})
		arm := lc.arm(asyncIterPat, inner, forSpan)
		outer = lc.exprMatch(forSpan, into, []*hir.Arm{arm}, hir.MatchSource{Kind: hir.MatchForLoopDesugar})
	}
	out := lc.exprDropTemps(forSpan, outer)
	lc.lowerAttrs(out.HirId.Local, e.Attrs)
	return out
}

// lowerExprTry desugars `expr?`.
func (lc *loweringContext) lowerExprTry(sp base.Span, sub *syntax.Expr) hir.ExprKind {
	unstable := lc.markSpanWithReason(base.DesugaringQuestionMark, sp)
	trySpan := lc.markSpanWithReason(base.DesugaringQuestionMark, endPoint(sp))
	subE := lc.lowerExpr(sub)
	scrutinee := lc.exprCallLangItemFn(unstable, middle.LangItemTryTraitBranch, []*hir.Expr{subE})

	var continueArm *hir.Arm
	{
		val := base.Ident{Name: "val"}
		valPat, valHid := lc.patIdent(sp, val)
		valExpr := lc.exprIdent(sp, val, valHid)
		contPat := lc.patCfContinue(unstable, valPat)
		continueArm = lc.arm(contPat, valExpr, trySpan)
	}
	var breakArm *hir.Arm
	{
		residual := base.Ident{Name: "residual"}
		resPat, resHid := lc.patIdent(trySpan, residual)
		resExpr := lc.exprIdent(trySpan, residual, resHid)
		ctor := middle.LangItemTryTraitFromResidual
		target := hir.InvalidHirId
		isBreak := false
		switch lc.tryScope.kind {
		case tryScopeHomogeneous:
			ctor, target, isBreak = middle.LangItemResidualIntoTryType, lc.tryScope.block, true
		case tryScopeHeterogeneous:
			target, isBreak = lc.tryScope.block, true
		}
		fromResidual := lc.wrapInTryConstructor(ctor, trySpan, resExpr, unstable)
		var ret *hir.Expr
		if isBreak {
			ret = lc.expr(trySpan, alloc(lc.a.NewExprBreak(), hir.ExprBreak{Dest: hir.Destination{TargetId: target}, Value: fromResidual}))
		} else {
			ret = lc.expr(trySpan, lc.checkedReturn(fromResidual))
		}
		breakPat := lc.patCfBreak(trySpan, resPat)
		breakArm = lc.arm(breakPat, ret, trySpan)
	}
	return alloc(lc.a.NewExprMatch(), hir.ExprMatch{Scrutinee: scrutinee, Arms: []*hir.Arm{breakArm, continueArm},
		Source: hir.MatchSource{Kind: hir.MatchTryDesugar, TryDesugarId: scrutinee.HirId}})
}

// lowerExprYeet desugars `do yeet expr`.
func (lc *loweringContext) lowerExprYeet(sp base.Span, sub *syntax.Expr) hir.ExprKind {
	var yeetedSpan base.Span
	var yeeted *hir.Expr
	if sub != nil {
		yeetedSpan, yeeted = sub.Span, lc.lowerExpr(sub)
	} else {
		yeetedSpan = lc.markSpanWithReason(base.DesugaringYeetExpr, sp)
		yeeted = lc.exprUnit(sp)
	}
	unstable := lc.markSpanWithReason(base.DesugaringYeetExpr, sp)
	fromYeet := lc.wrapInTryConstructor(middle.LangItemTryTraitFromYeet, unstable, yeeted, yeetedSpan)
	if lc.tryScope.kind != tryScopeFunction {
		return alloc(lc.a.NewExprBreak(), hir.ExprBreak{Dest: hir.Destination{TargetId: lc.tryScope.block}, Value: fromYeet})
	}
	return lc.checkedReturn(fromYeet)
}

// ---- blocks ----

func (lc *loweringContext) lowerBlock(b *syntax.Block, targetedByBreak bool) *hir.Block {
	hirId := lc.lowerNodeId(b.ID)
	return lc.lowerBlockNoalloc(hirId, b, targetedByBreak)
}

func (lc *loweringContext) lowerBlockNoalloc(hirId hir.HirId, b *syntax.Block, targetedByBreak bool) *hir.Block {
	stmts, e := lc.lowerStmts(b.Stmts)
	var rules hir.BlockCheckMode
	switch b.Rules {
	case syntax.BlockUnsafeUserProvided:
		rules = hir.BlockCheckMode{Unsafe: true, Source: hir.UserProvided}
	case syntax.BlockUnsafeCompilerGenerated:
		rules = hir.BlockCheckMode{Unsafe: true, Source: hir.CompilerGenerated}
	}
	return alloc(lc.a.NewBlock(), hir.Block{HirId: hirId, Stmts: stmts, Expr: e, Rules: rules, Span: b.Span, TargetedByBreak: targetedByBreak})
}

func (lc *loweringContext) lowerBlockExpr(b *syntax.Block) *hir.Expr {
	return lc.exprBlock(lc.lowerBlock(b, false))
}

func (lc *loweringContext) lowerStmts(ast []*syntax.Stmt) ([]*hir.Stmt, *hir.Expr) {
	var stmts []*hir.Stmt
	var tail *hir.Expr
	for i, s := range ast {
		switch k := s.Kind.(type) {
		case *syntax.Local:
			hirId := lc.lowerNodeId(s.ID)
			local := lc.lowerLocal(k)
			lc.aliasAttrs(hirId.Local, local.HirId.Local)
			stmts = append(stmts, alloc(lc.a.NewStmt(), hir.Stmt{HirId: hirId, Kind: local, Span: s.Span}))
		case *syntax.StmtItem:
			itemId := lc.lowerItemRef(k.Item)
			hirId := lc.lowerNodeId(s.ID)
			stmts = append(stmts, alloc(lc.a.NewStmt(), hir.Stmt{HirId: hirId, Kind: alloc(lc.a.NewStmtItem(), hir.StmtItem{Item: itemId}), Span: s.Span}))
		case *syntax.StmtExpr:
			e := lc.lowerExpr(k.Expr)
			if i == len(ast)-1 {
				tail = e
			} else {
				hirId := lc.lowerNodeId(s.ID)
				lc.aliasAttrs(hirId.Local, e.HirId.Local)
				stmts = append(stmts, alloc(lc.a.NewStmt(), hir.Stmt{HirId: hirId, Kind: alloc(lc.a.NewStmtExpr(), hir.StmtExpr{Expr: e}), Span: s.Span}))
			}
		case *syntax.StmtSemi:
			e := lc.lowerExpr(k.Expr)
			hirId := lc.lowerNodeId(s.ID)
			lc.aliasAttrs(hirId.Local, e.HirId.Local)
			stmts = append(stmts, alloc(lc.a.NewStmt(), hir.Stmt{HirId: hirId, Kind: alloc(lc.a.NewStmtSemi(), hir.StmtSemi{Expr: e}), Span: s.Span}))
		case *syntax.StmtEmpty:
		case *syntax.MacCallStmt:
			base.Bugf("lower: unexpanded statement macro")
		}
	}
	return stmts, tail
}

func (lc *loweringContext) lowerLocal(l *syntax.Local) *hir.LetStmt {
	var ty *hir.Ty
	if l.Ty != nil {
		itctx := featureGated(posVariable)
		if lc.feature("impl_trait_in_bindings") {
			itctx = implTraitContext{kind: itInBinding}
		}
		ty = lc.lowerTy(l.Ty, itctx)
	}
	var init *hir.Expr
	if l.Init != nil {
		init = lc.lowerExpr(l.Init)
	}
	hirId := lc.lowerNodeId(l.ID)
	pat := lc.lowerPat(l.Pat)
	var els *hir.Block
	if l.Else != nil {
		els = lc.lowerBlock(l.Else, false)
	}
	lc.lowerAttrs(hirId.Local, l.Attrs)
	return alloc(lc.a.NewLetStmt(), hir.LetStmt{HirId: hirId, Super: l.Super.Ok, Ty: ty, Pat: pat, Init: init, Els: els, Span: l.Span, Source: hir.LocalNormal})
}

// ---- HIR building helpers ----

func (lc *loweringContext) expr(sp base.Span, kind hir.ExprKind) *hir.Expr {
	return alloc(lc.a.NewExpr(), hir.Expr{HirId: lc.nextId(), Kind: kind, Span: sp})
}

func (lc *loweringContext) exprDropTemps(sp base.Span, e *hir.Expr) *hir.Expr {
	return lc.expr(sp, alloc(lc.a.NewExprDropTemps(), hir.ExprDropTemps{Expr: e}))
}

func (lc *loweringContext) exprMatch(sp base.Span, arg *hir.Expr, arms []*hir.Arm, src hir.MatchSource) *hir.Expr {
	return lc.expr(sp, alloc(lc.a.NewExprMatch(), hir.ExprMatch{Scrutinee: arg, Arms: arms, Source: src}))
}

func (lc *loweringContext) exprBreak(sp base.Span) *hir.Expr {
	return lc.expr(sp, alloc(lc.a.NewExprBreak(), hir.ExprBreak{Dest: lc.lowerLoopDestination(nil)}))
}

func (lc *loweringContext) exprMutAddrOf(sp base.Span, e *hir.Expr) *hir.Expr {
	return lc.expr(sp, alloc(lc.a.NewExprAddrOf(), hir.ExprAddrOf{Kind: hir.BorrowRef, Mutbl: hir.Mut, Expr: e}))
}

func (lc *loweringContext) exprRef(sp base.Span, e *hir.Expr) *hir.Expr {
	return lc.expr(sp, alloc(lc.a.NewExprAddrOf(), hir.ExprAddrOf{Kind: hir.BorrowRef, Mutbl: hir.Not, Expr: e}))
}

func (lc *loweringContext) exprUnit(sp base.Span) *hir.Expr {
	return lc.expr(sp, alloc(lc.a.NewExprTup(), hir.ExprTup{}))
}

func (lc *loweringContext) exprStr(sp base.Span, s string) *hir.Expr {
	return lc.expr(sp, alloc(lc.a.NewExprLit(), hir.ExprLit{Lit: hir.Lit{Kind: hir.LitStr, Str: s, Span: sp}}))
}

func (lc *loweringContext) exprByteStr(sp base.Span, b []byte) *hir.Expr {
	return lc.expr(sp, alloc(lc.a.NewExprLit(), hir.ExprLit{Lit: hir.Lit{Kind: hir.LitByteStr, Str: string(b), Span: sp}}))
}

func (lc *loweringContext) exprCall(sp base.Span, f *hir.Expr, args []*hir.Expr) *hir.Expr {
	return lc.expr(sp, alloc(lc.a.NewExprCall(), hir.ExprCall{Fn: f, Args: args}))
}

func (lc *loweringContext) exprCallLangItemFn(sp base.Span, item middle.LangItem, args []*hir.Expr) *hir.Expr {
	path := lc.exprLangItemPath(sp, item)
	return lc.exprCall(sp, path, args)
}

func (lc *loweringContext) exprLangItemPath(sp base.Span, item middle.LangItem) *hir.Expr {
	qpath := lc.makeLangItemQPath(item, sp, nil)
	return lc.expr(sp, alloc(lc.a.NewExprPath(), hir.ExprPath{QPath: qpath}))
}

// exprLangItemTypeRelative builds `<LangItem>::name`.
func (lc *loweringContext) exprLangItemTypeRelative(sp base.Span, item middle.LangItem, name string) *hir.Expr {
	qpath := lc.makeLangItemQPath(item, sp, nil)
	ty := lc.ty(sp, alloc(lc.a.NewTyPath(), hir.TyPath{QPath: qpath}))
	seg := lc.pathSegment(base.Ident{Name: name, Span: sp}, lc.nextId(), hir.ErrRes)
	return lc.expr(sp, alloc(lc.a.NewExprPath(), hir.ExprPath{QPath: alloc(lc.a.NewQPathTypeRelative(), hir.QPathTypeRelative{QSelf: ty, Segment: seg})}))
}

func (lc *loweringContext) exprIdent(sp base.Span, ident base.Ident, binding hir.HirId) *hir.Expr {
	hirId := lc.nextId()
	res := hir.LocalRes(binding)
	path := alloc(lc.a.NewPath(), hir.Path{Span: sp, Res: res, Segments: lc.oneSegment(lc.pathSegment(ident, hirId, res))})
	return lc.expr(sp, alloc(lc.a.NewExprPath(), hir.ExprPath{QPath: alloc(lc.a.NewQPathResolved(), hir.QPathResolved{Path: path})}))
}

func (lc *loweringContext) exprUnsafe(sp base.Span, e *hir.Expr) *hir.Expr {
	hirId := lc.nextId()
	blk := alloc(lc.a.NewBlock(), hir.Block{Expr: e, HirId: hirId, Rules: hir.BlockCheckMode{Unsafe: true, Source: hir.CompilerGenerated}, Span: sp})
	return lc.expr(sp, alloc(lc.a.NewExprBlock(), hir.ExprBlock{Block: blk}))
}

func (lc *loweringContext) exprBlockEmpty(sp base.Span) *hir.Expr {
	return lc.exprBlock(lc.blockAll(sp, nil, nil))
}

func (lc *loweringContext) exprBlock(b *hir.Block) *hir.Expr {
	return lc.expr(b.Span, alloc(lc.a.NewExprBlock(), hir.ExprBlock{Block: b}))
}

func (lc *loweringContext) exprField(ident base.Ident, e *hir.Expr, sp base.Span) *hir.ExprField {
	return alloc(lc.a.NewExprField(), hir.ExprField{HirId: lc.nextId(), Ident: ident, Span: sp, Expr: e})
}

func (lc *loweringContext) arm(pat *hir.Pat, e *hir.Expr, sp base.Span) *hir.Arm {
	return alloc(lc.a.NewArm(), hir.Arm{HirId: lc.nextId(), Pat: pat, Span: sp, Body: e})
}

func (lc *loweringContext) stmt(sp base.Span, kind hir.StmtKind) *hir.Stmt {
	return alloc(lc.a.NewStmt(), hir.Stmt{Span: sp, Kind: kind, HirId: lc.nextId()})
}

func (lc *loweringContext) stmtExpr(sp base.Span, e *hir.Expr) *hir.Stmt {
	return lc.stmt(sp, alloc(lc.a.NewStmtExpr(), hir.StmtExpr{Expr: e}))
}

func (lc *loweringContext) stmtLetPat(attrs []*syntax.Attribute, sp base.Span, init *hir.Expr, pat *hir.Pat, src hir.LocalSource) *hir.Stmt {
	hirId := lc.nextId()
	if len(attrs) != 0 {
		lc.setAttrs(hirId.Local, attrs)
	}
	local := alloc(lc.a.NewLetStmt(), hir.LetStmt{HirId: hirId, Init: init, Pat: pat, Source: src, Span: sp})
	return lc.stmt(sp, local)
}

func (lc *loweringContext) stmtSuperLetPat(sp base.Span, pat *hir.Pat, init *hir.Expr) *hir.Stmt {
	hirId := lc.nextId()
	local := alloc(lc.a.NewLetStmt(), hir.LetStmt{Super: true, HirId: hirId, Init: init, Pat: pat, Source: hir.LocalNormal, Span: sp})
	return lc.stmt(sp, local)
}

func (lc *loweringContext) blockExpr(e *hir.Expr) *hir.Block { return lc.blockAll(e.Span, nil, e) }

func (lc *loweringContext) blockAll(sp base.Span, stmts []*hir.Stmt, e *hir.Expr) *hir.Block {
	return alloc(lc.a.NewBlock(), hir.Block{Stmts: stmts, Expr: e, HirId: lc.nextId(), Span: sp})
}

func (lc *loweringContext) patCfContinue(sp base.Span, p *hir.Pat) *hir.Pat {
	return lc.patLangItemVariant(sp, middle.LangItemControlFlowContinue, lc.singlePatField(sp, p))
}

func (lc *loweringContext) patCfBreak(sp base.Span, p *hir.Pat) *hir.Pat {
	return lc.patLangItemVariant(sp, middle.LangItemControlFlowBreak, lc.singlePatField(sp, p))
}

func (lc *loweringContext) patSome(sp base.Span, p *hir.Pat) *hir.Pat {
	return lc.patLangItemVariant(sp, middle.LangItemOptionSome, lc.singlePatField(sp, p))
}

func (lc *loweringContext) patNone(sp base.Span) *hir.Pat {
	return lc.patLangItemVariant(sp, middle.LangItemOptionNone, nil)
}

func (lc *loweringContext) singlePatField(sp base.Span, p *hir.Pat) []*hir.PatField {
	return []*hir.PatField{{HirId: lc.nextId(), Ident: base.Ident{Name: "0", Span: sp}, Pat: p, Span: sp}}
}

func (lc *loweringContext) patLangItemVariant(sp base.Span, item middle.LangItem, fields []*hir.PatField) *hir.Pat {
	qpath := lc.makeLangItemQPath(item, sp, nil)
	return lc.pat(sp, alloc(lc.a.NewPatStruct(), hir.PatStruct{QPath: qpath, Fields: fields}))
}

func (lc *loweringContext) patIdent(sp base.Span, ident base.Ident) (*hir.Pat, hir.HirId) {
	return lc.patIdentBindingMode(sp, ident, hir.BindingNone)
}

func (lc *loweringContext) patIdentMut(sp base.Span, ident base.Ident) (*hir.Pat, hir.HirId) {
	return lc.patIdentBindingMode(sp, ident, hir.BindingNone)
}

func (lc *loweringContext) patIdentBindingMode(sp base.Span, ident base.Ident, bm hir.BindingMode) (*hir.Pat, hir.HirId) {
	hirId := lc.nextId()
	return alloc(lc.a.NewPat(), hir.Pat{HirId: hirId, Kind: alloc(lc.a.NewPatBinding(), hir.PatBinding{Mode: bm, VarHirId: hirId, Ident: ident}), Span: sp, DefaultBindingModes: true}), hirId
}

func (lc *loweringContext) pat(sp base.Span, kind hir.PatKind) *hir.Pat {
	return alloc(lc.a.NewPat(), hir.Pat{HirId: lc.nextId(), Kind: kind, Span: sp, DefaultBindingModes: true})
}

func (lc *loweringContext) patWithoutDbm(sp base.Span, kind hir.PatKind) *hir.Pat {
	return alloc(lc.a.NewPat(), hir.Pat{HirId: lc.nextId(), Kind: kind, Span: sp})
}
