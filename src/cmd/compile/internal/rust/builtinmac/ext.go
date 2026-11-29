package builtinmac

import (
	"strconv"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/syntax"
)

// ExtCtxt is the context builtin macros run in: the driver's [Host] plus the
// AST-building helpers of rustc_expand::build and the span helpers of
// rustc_expand::base::ExtCtxt. It is cheap to create; the driver makes one
// per invocation with [NewExtCtxt].
type ExtCtxt struct {
	Host Host
}

// NewExtCtxt returns a context over h.
func NewExtCtxt(h Host) *ExtCtxt { return &ExtCtxt{Host: h} }

// SourceMap returns the source map of the parse session.
func (cx *ExtCtxt) SourceMap() *base.SourceMap { return cx.Host.ParseSess().SourceMap }

// expn returns the current expansion id.
func (cx *ExtCtxt) expn() base.ExpnId { return cx.Host.CurrentExpansion() }

// CallSite returns the span of the current invocation.
func (cx *ExtCtxt) CallSite() base.Span { return cx.expn().CallSite() }

// WithDefSiteCtxt is rustc's `ExtCtxt::with_def_site_ctxt`: sp with the
// def-site (opaque) context of the current expansion.
func (cx *ExtCtxt) WithDefSiteCtxt(sp base.Span) base.Span { return sp.WithDefSiteCtxt(cx.expn()) }

// WithCallSiteCtxt is rustc's `ExtCtxt::with_call_site_ctxt`.
func (cx *ExtCtxt) WithCallSiteCtxt(sp base.Span) base.Span { return sp.WithCallSiteCtxt(cx.expn()) }

// WithMixedSiteCtxt is rustc's `ExtCtxt::with_mixed_site_ctxt`.
func (cx *ExtCtxt) WithMixedSiteCtxt(sp base.Span) base.Span {
	return sp.WithMixedSiteCtxt(cx.expn())
}

// ExpansionCause is rustc's `ExtCtxt::expansion_cause`: the span of the
// macro invocation that originally caused the current expansion, stopping
// at `include!`.
func (cx *ExtCtxt) ExpansionCause() (base.Span, bool) { return cx.expn().ExpansionCause() }

// NewParser returns a parser over macro argument tokens (rustc's
// `new_parser_from_tts`).
func (cx *ExtCtxt) NewParser(ts syntax.TokenStream) *syntax.Parser {
	return syntax.NewParser(cx.Host.ParseSess(), ts)
}

// spanEdition returns the edition tokens at sp are interpreted under.
func (cx *ExtCtxt) spanEdition(sp base.Span) base.Edition {
	if sp.Ctxt == base.RootCtxt && cx.SourceMap().File(sp.Lo) == nil {
		return cx.Host.Crate().Edition
	}
	return sp.Edition(cx.SourceMap())
}

// withSpanPos is rustc's `Ident::with_span_pos`: id with the position of sp
// and its own hygiene context.
func withSpanPos(id base.Ident, sp base.Span) base.Ident {
	return base.Ident{Name: id.Name, Span: sp.WithCtxt(id.Span.Ctxt)}
}

// shrinkToLo returns the empty span at the start of sp.
func shrinkToLo(sp base.Span) base.Span { sp.Hi = sp.Lo; return sp }

// shrinkToHi returns the empty span at the end of sp.
func shrinkToHi(sp base.Span) base.Span { sp.Lo = sp.Hi; return sp }

// ident returns an identifier.
func ident(name string, sp base.Span) base.Ident { return base.Ident{Name: name, Span: sp} }

// StdPath returns `$crate::c0::...::cN` with the `$crate` segment in the
// def-site context of the current expansion (rustc's `std_path`).
func (cx *ExtCtxt) StdPath(span base.Span, components ...string) syntax.Path {
	return cx.StdPathAll(span, components, nil)
}

// StdPathAll is StdPath with generic arguments on the last segment.
func (cx *ExtCtxt) StdPathAll(span base.Span, components []string, args []syntax.GenericArg) syntax.Path {
	if len(components) == 0 {
		base.Bugf("cannot construct empty path")
	}
	segs := make([]syntax.PathSegment, 0, len(components)+1)
	segs = append(segs, syntax.PathSegment{Ident: ident(syntax.KwDollarCrate, cx.WithDefSiteCtxt(base.Span{}))})
	for _, c := range components[:len(components)-1] {
		segs = append(segs, syntax.PathSegment{Ident: ident(c, span)})
	}
	return cx.buildPath(span, segs, ident(components[len(components)-1], span), args)
}

// Path returns a path of idents, each moved to span's position (rustc's
// `path`).
func (cx *ExtCtxt) Path(span base.Span, idents ...base.Ident) syntax.Path {
	return cx.PathAll(span, idents, nil)
}

// PathIdent returns a one-segment path (rustc's `path_ident`).
func (cx *ExtCtxt) PathIdent(span base.Span, id base.Ident) syntax.Path {
	return syntax.Path{Span: span, Segments: []syntax.PathSegment{{Ident: withSpanPos(id, span)}}}
}

// PathName returns a one-segment path named name at span (rustc's
// `path_name`).
func (cx *ExtCtxt) PathName(span base.Span, name string) syntax.Path {
	return syntax.PathFromIdent(ident(name, span))
}

// PathAll returns a path with generic args on its last segment (rustc's
// `path_all`).
func (cx *ExtCtxt) PathAll(span base.Span, idents []base.Ident, args []syntax.GenericArg) syntax.Path {
	if len(idents) == 0 {
		base.Bugf("cannot construct empty path")
	}
	segs := make([]syntax.PathSegment, 0, len(idents))
	for _, id := range idents[:len(idents)-1] {
		segs = append(segs, syntax.PathSegment{Ident: withSpanPos(id, span)})
	}
	return cx.buildPath(span, segs, withSpanPos(idents[len(idents)-1], span), args)
}

func (cx *ExtCtxt) buildPath(span base.Span, segs []syntax.PathSegment, last base.Ident, args []syntax.GenericArg) syntax.Path {
	var ga syntax.GenericArgs
	if len(args) > 0 {
		aa := make([]syntax.AngleBracketedArg, len(args))
		for i, a := range args {
			aa[i] = a
		}
		ga = &syntax.AngleBracketedArgs{Span: span, Args: aa}
	}
	segs = append(segs, syntax.PathSegment{Ident: last, Args: ga})
	return syntax.Path{Span: span, Segments: segs}
}

// MacroCall returns `path!(tokens)` with both delimiters at span.
func (cx *ExtCtxt) MacroCall(span base.Span, path syntax.Path, delim syntax.Delimiter, tokens syntax.TokenStream) *syntax.MacCall {
	return &syntax.MacCall{Path: path, Args: &syntax.DelimArgs{
		DSpan: syntax.DelimSpan{Open: span, Close: span}, Delim: delim, Tokens: tokens}}
}

// Ty returns a type node.
func (cx *ExtCtxt) Ty(span base.Span, kind syntax.TyKind) *syntax.Ty {
	return &syntax.Ty{Span: span, Kind: kind}
}

// TyInfer returns `_`.
func (cx *ExtCtxt) TyInfer(span base.Span) *syntax.Ty { return cx.Ty(span, &syntax.TyInfer{}) }

// TyPath returns a path type spanning the path.
func (cx *ExtCtxt) TyPath(path syntax.Path) *syntax.Ty {
	return cx.Ty(path.Span, &syntax.TyPath{Path: path})
}

// TyIdent returns a one-segment path type.
func (cx *ExtCtxt) TyIdent(span base.Span, id base.Ident) *syntax.Ty {
	return cx.TyPath(cx.PathIdent(span, id))
}

// TyName returns a one-segment path type named name.
func (cx *ExtCtxt) TyName(span base.Span, name string) *syntax.Ty {
	return cx.TyPath(cx.PathName(span, name))
}

// AnonConst returns an anonymous constant wrapping an expression of kind.
func (cx *ExtCtxt) AnonConst(span base.Span, kind syntax.ExprKind) *syntax.AnonConst {
	return &syntax.AnonConst{Value: &syntax.Expr{Span: span, Kind: kind}}
}

// AnonConstBlock returns an anonymous constant wrapping a block.
func (cx *ExtCtxt) AnonConstBlock(b *syntax.Block) *syntax.AnonConst {
	return cx.AnonConst(b.Span, &syntax.ExprBlock{Block: b})
}

// ConstIdent returns an anonymous constant naming ident.
func (cx *ExtCtxt) ConstIdent(span base.Span, id base.Ident) *syntax.AnonConst {
	return cx.AnonConst(span, &syntax.ExprPath{Path: cx.PathIdent(span, id)})
}

// TyRef returns `&'lt mut ty`; lifetime may be nil.
func (cx *ExtCtxt) TyRef(span base.Span, ty *syntax.Ty, lifetime *syntax.Lifetime, mutbl syntax.Mutability) *syntax.Ty {
	return cx.Ty(span, &syntax.TyRef{Lifetime: lifetime, Elem: ty, Mut: mutbl})
}

// TyPtr returns `*mut ty` / `*const ty`.
func (cx *ExtCtxt) TyPtr(span base.Span, ty *syntax.Ty, mutbl syntax.Mutability) *syntax.Ty {
	return cx.Ty(span, &syntax.TyPtr{Elem: ty, Mut: mutbl})
}

// TyUnit returns `()`.
func (cx *ExtCtxt) TyUnit(span base.Span) *syntax.Ty { return cx.Ty(span, &syntax.TyTup{}) }

// TySelf returns `Self`.
func (cx *ExtCtxt) TySelf(span base.Span) *syntax.Ty {
	return cx.TyPath(cx.PathName(span, syntax.KwSelfUpper))
}

// TySelfRef returns `&Self`.
func (cx *ExtCtxt) TySelfRef(span base.Span) *syntax.Ty {
	return cx.TyRef(span, cx.TySelf(span), nil, syntax.MutNot)
}

// TyParam returns a type parameter (rustc's `typaram`).
func (cx *ExtCtxt) TyParam(id base.Ident, bounds []syntax.GenericBound, def *syntax.Ty) *syntax.GenericParam {
	return &syntax.GenericParam{Ident: id, Bounds: bounds, Kind: &syntax.GenericParamType{Default: def}}
}

// LifetimeParam returns a lifetime parameter.
func (cx *ExtCtxt) LifetimeParam(id base.Ident, bounds []syntax.GenericBound) *syntax.GenericParam {
	return &syntax.GenericParam{Ident: id, Bounds: bounds, Kind: &syntax.GenericParamLifetime{}}
}

// WhereOutlives returns the predicate `'left: 'right`.
func (cx *ExtCtxt) WhereOutlives(left, right syntax.Lifetime) *syntax.WherePredicate {
	r := right
	return &syntax.WherePredicate{Kind: &syntax.WhereRegionPredicate{
		Lifetime: left, Bounds: []syntax.GenericBound{&r}}}
}

// ConstParam returns a const parameter; its span is dummy as in rustc.
func (cx *ExtCtxt) ConstParam(id base.Ident, bounds []syntax.GenericBound, ty *syntax.Ty, def *syntax.AnonConst) *syntax.GenericParam {
	return &syntax.GenericParam{Ident: id, Bounds: bounds, Kind: &syntax.GenericParamConst{Ty: ty, Default: def}}
}

// TraitRef returns a trait reference.
func (cx *ExtCtxt) TraitRef(path syntax.Path) syntax.TraitRef { return syntax.TraitRef{Path: path} }

// PolyTraitRef returns a trait bound, `[const] Trait` when isConst.
func (cx *ExtCtxt) PolyTraitRef(span base.Span, path syntax.Path, isConst bool) *syntax.PolyTraitRef {
	var m syntax.TraitBoundModifiers
	if isConst {
		m.Constness = syntax.BoundConstness{Kind: syntax.BoundConstMaybe}
	}
	return &syntax.PolyTraitRef{Modifiers: m, TraitRef: cx.TraitRef(path), Span: span}
}

// TraitBound returns a trait bound spanning the path.
func (cx *ExtCtxt) TraitBound(path syntax.Path, isConst bool) syntax.GenericBound {
	return cx.PolyTraitRef(path.Span, path, isConst)
}

// Lifetime returns a lifetime use at span's position.
func (cx *ExtCtxt) Lifetime(span base.Span, id base.Ident) syntax.Lifetime {
	return syntax.Lifetime{Ident: withSpanPos(id, span)}
}

// LifetimeStatic returns `'static`.
func (cx *ExtCtxt) LifetimeStatic(span base.Span) syntax.Lifetime {
	return cx.Lifetime(span, ident(syntax.KwStaticLifetime, span))
}

// StmtExpr returns an expression statement without semicolon.
func (cx *ExtCtxt) StmtExpr(e *syntax.Expr) *syntax.Stmt {
	return &syntax.Stmt{Span: e.Span, Kind: &syntax.StmtExpr{Expr: e}}
}

// StmtLet returns `let [mut] name = ex;`.
func (cx *ExtCtxt) StmtLet(sp base.Span, mutbl bool, name string, ex *syntax.Expr) *syntax.Stmt {
	return cx.StmtLetTy(sp, mutbl, name, nil, ex)
}

// StmtLetTy returns `let [mut] name: ty = ex;`; ty may be nil.
func (cx *ExtCtxt) StmtLetTy(sp base.Span, mutbl bool, name string, ty *syntax.Ty, ex *syntax.Expr) *syntax.Stmt {
	var pat *syntax.Pat
	if mutbl {
		pat = cx.PatNameBindingMode(sp, name, syntax.BindingMode{Mut: syntax.MutMut})
	} else {
		pat = cx.PatName(sp, name)
	}
	return cx.StmtLocal(&syntax.Local{Pat: pat, Ty: ty, Init: ex, Span: sp}, sp)
}

// StmtLetTypeOnly returns `let _: ty;`.
func (cx *ExtCtxt) StmtLetTypeOnly(span base.Span, ty *syntax.Ty) *syntax.Stmt {
	return cx.StmtLocal(&syntax.Local{Pat: cx.PatWild(span), Ty: ty, Span: span}, span)
}

// StmtLocal wraps a local in a statement.
func (cx *ExtCtxt) StmtLocal(l *syntax.Local, span base.Span) *syntax.Stmt {
	return &syntax.Stmt{Span: span, Kind: l}
}

// StmtItem wraps an item in a statement.
func (cx *ExtCtxt) StmtItem(sp base.Span, it *syntax.Item) *syntax.Stmt {
	return &syntax.Stmt{Span: sp, Kind: &syntax.StmtItem{Item: it}}
}

// BlockExpr returns `{ e }`.
func (cx *ExtCtxt) BlockExpr(e *syntax.Expr) *syntax.Block {
	return cx.Block(e.Span, []*syntax.Stmt{{Span: e.Span, Kind: &syntax.StmtExpr{Expr: e}}})
}

// Block returns `{ stmts }`.
func (cx *ExtCtxt) Block(span base.Span, stmts []*syntax.Stmt) *syntax.Block {
	return &syntax.Block{Stmts: stmts, Span: span}
}

// Expr returns an expression node.
func (cx *ExtCtxt) Expr(span base.Span, kind syntax.ExprKind) *syntax.Expr {
	return &syntax.Expr{Span: span, Kind: kind}
}

// ExprPath returns a path expression spanning the path.
func (cx *ExtCtxt) ExprPath(path syntax.Path) *syntax.Expr {
	return cx.Expr(path.Span, &syntax.ExprPath{Path: path})
}

// ExprIdent returns a one-segment path expression.
func (cx *ExtCtxt) ExprIdent(span base.Span, id base.Ident) *syntax.Expr {
	return cx.ExprPath(cx.PathIdent(span, id))
}

// ExprSelf returns `self`.
func (cx *ExtCtxt) ExprSelf(span base.Span) *syntax.Expr {
	return cx.ExprIdent(span, ident(syntax.KwSelfLower, span))
}

// ExprName returns a path expression named name.
func (cx *ExtCtxt) ExprName(span base.Span, name string) *syntax.Expr {
	return cx.ExprIdent(span, ident(name, span))
}

// ExprMacroCall returns a macro call expression.
func (cx *ExtCtxt) ExprMacroCall(span base.Span, call *syntax.MacCall) *syntax.Expr {
	return cx.Expr(span, call)
}

// ExprBinary returns `lhs op rhs` with the operator spanning sp.
func (cx *ExtCtxt) ExprBinary(sp base.Span, op syntax.BinOpKind, lhs, rhs *syntax.Expr) *syntax.Expr {
	return cx.Expr(sp, &syntax.ExprBinary{Op: syntax.BinOp{Kind: op, Span: sp}, Lhs: lhs, Rhs: rhs})
}

// ExprDeref returns `*e`.
func (cx *ExtCtxt) ExprDeref(sp base.Span, e *syntax.Expr) *syntax.Expr {
	return cx.Expr(sp, &syntax.ExprUnary{Op: syntax.UnDeref, Expr: e})
}

// ExprAddrOf returns `&e`.
func (cx *ExtCtxt) ExprAddrOf(sp base.Span, e *syntax.Expr) *syntax.Expr {
	return cx.Expr(sp, &syntax.ExprAddrOf{Kind: syntax.BorrowRef, Mut: syntax.MutNot, Expr: e})
}

// ExprParen returns `(e)`.
func (cx *ExtCtxt) ExprParen(sp base.Span, e *syntax.Expr) *syntax.Expr {
	return cx.Expr(sp, &syntax.ExprParen{Expr: e})
}

// ExprMethodCall returns `expr.ident(args)`.
func (cx *ExtCtxt) ExprMethodCall(span base.Span, expr *syntax.Expr, id base.Ident, args []*syntax.Expr) *syntax.Expr {
	return cx.Expr(span, &syntax.MethodCall{Seg: syntax.PathSegment{Ident: id}, Receiver: expr, Args: args, Span: span})
}

// ExprCall returns `expr(args)`.
func (cx *ExtCtxt) ExprCall(span base.Span, expr *syntax.Expr, args []*syntax.Expr) *syntax.Expr {
	return cx.Expr(span, &syntax.ExprCall{Func: expr, Args: args})
}

// ExprCallIdent returns `id(args)`.
func (cx *ExtCtxt) ExprCallIdent(span base.Span, id base.Ident, args []*syntax.Expr) *syntax.Expr {
	return cx.Expr(span, &syntax.ExprCall{Func: cx.ExprIdent(span, id), Args: args})
}

// ExprCallGlobal returns `fn_path(args)`.
func (cx *ExtCtxt) ExprCallGlobal(sp base.Span, fnPath syntax.Path, args []*syntax.Expr) *syntax.Expr {
	return cx.ExprCall(sp, cx.ExprPath(fnPath), args)
}

// ExprBlock returns a block expression.
func (cx *ExtCtxt) ExprBlock(b *syntax.Block) *syntax.Expr {
	return cx.Expr(b.Span, &syntax.ExprBlock{Block: b})
}

// FieldImm returns the struct expression field `ident: e`.
func (cx *ExtCtxt) FieldImm(span base.Span, id base.Ident, e *syntax.Expr) *syntax.ExprField {
	return &syntax.ExprField{Ident: withSpanPos(id, span), Expr: e, Span: span}
}

// ExprStruct returns `path { fields }`.
func (cx *ExtCtxt) ExprStruct(span base.Span, path syntax.Path, fields []*syntax.ExprField) *syntax.Expr {
	return cx.Expr(span, &syntax.StructExpr{Path: path, Fields: fields})
}

// ExprStructIdent returns `id { fields }`.
func (cx *ExtCtxt) ExprStructIdent(span base.Span, id base.Ident, fields []*syntax.ExprField) *syntax.Expr {
	return cx.ExprStruct(span, cx.PathIdent(span, id), fields)
}

// ExprUsize returns the literal `nusize`.
func (cx *ExtCtxt) ExprUsize(span base.Span, n uint64) *syntax.Expr {
	return cx.Expr(span, &syntax.ExprLit{Lit: syntax.Lit{Kind: syntax.LitInteger,
		Symbol: strconv.FormatUint(n, 10), Suffix: "usize"}})
}

// ExprU32 returns the literal `nu32`.
func (cx *ExtCtxt) ExprU32(span base.Span, n uint32) *syntax.Expr {
	return cx.Expr(span, &syntax.ExprLit{Lit: syntax.Lit{Kind: syntax.LitInteger,
		Symbol: strconv.FormatUint(uint64(n), 10), Suffix: "u32"}})
}

// ExprBool returns `true` or `false`.
func (cx *ExtCtxt) ExprBool(span base.Span, value bool) *syntax.Expr {
	return cx.Expr(span, &syntax.ExprLit{Lit: syntax.Lit{Kind: syntax.LitBool, Symbol: strconv.FormatBool(value)}})
}

// ExprStr returns the string literal of s (escaped as rustc's
// `escape_string_symbol`).
func (cx *ExtCtxt) ExprStr(span base.Span, s string) *syntax.Expr {
	return cx.Expr(span, &syntax.ExprLit{Lit: syntax.Lit{Kind: syntax.LitStr, Symbol: syntax.EscapeStringSymbol(s)}})
}

// ExprByteStr returns the byte string literal of b.
func (cx *ExtCtxt) ExprByteStr(span base.Span, b []byte) *syntax.Expr {
	return cx.Expr(span, &syntax.ExprLit{Lit: syntax.Lit{Kind: syntax.LitByteStr, Symbol: syntax.EscapeByteStrSymbol(b)}})
}

// ExprArray returns `[exprs]`.
func (cx *ExtCtxt) ExprArray(sp base.Span, exprs []*syntax.Expr) *syntax.Expr {
	return cx.Expr(sp, &syntax.ExprArray{Elems: exprs})
}

// ExprArrayRef returns `&[exprs]`.
func (cx *ExtCtxt) ExprArrayRef(sp base.Span, exprs []*syntax.Expr) *syntax.Expr {
	return cx.ExprAddrOf(sp, cx.ExprArray(sp, exprs))
}

// ExprSome returns `$crate::option::Option::Some(expr)`.
func (cx *ExtCtxt) ExprSome(sp base.Span, expr *syntax.Expr) *syntax.Expr {
	return cx.ExprCallGlobal(sp, cx.StdPath(sp, "option", "Option", "Some"), []*syntax.Expr{expr})
}

// ExprNone returns `$crate::option::Option::None`.
func (cx *ExtCtxt) ExprNone(sp base.Span) *syntax.Expr {
	return cx.ExprPath(cx.StdPath(sp, "option", "Option", "None"))
}

// ExprTuple returns `(exprs)`.
func (cx *ExtCtxt) ExprTuple(sp base.Span, exprs []*syntax.Expr) *syntax.Expr {
	return cx.Expr(sp, &syntax.ExprTup{Elems: exprs})
}

// ExprOk returns `$crate::result::Result::Ok(expr)`.
func (cx *ExtCtxt) ExprOk(sp base.Span, expr *syntax.Expr) *syntax.Expr {
	return cx.ExprCallGlobal(sp, cx.StdPath(sp, "result", "Result", "Ok"), []*syntax.Expr{expr})
}

// ExprCallIntrinsic returns `$crate::intrinsics::name(args)`.
func (cx *ExtCtxt) ExprCallIntrinsic(span base.Span, intrinsic string, args []*syntax.Expr) *syntax.Expr {
	return cx.ExprCallGlobal(span, cx.StdPath(span, "intrinsics", intrinsic), args)
}

// Pat returns a pattern node.
func (cx *ExtCtxt) Pat(span base.Span, kind syntax.PatKind) *syntax.Pat {
	return &syntax.Pat{Span: span, Kind: kind}
}

// PatWild returns `_`.
func (cx *ExtCtxt) PatWild(span base.Span) *syntax.Pat { return cx.Pat(span, &syntax.PatWild{}) }

// PatName returns a by-value binding of name.
func (cx *ExtCtxt) PatName(span base.Span, name string) *syntax.Pat {
	return cx.PatNameBindingMode(span, name, syntax.BindingMode{})
}

// PatNameBindingMode returns a binding of name with the given mode.
func (cx *ExtCtxt) PatNameBindingMode(span base.Span, name string, ann syntax.BindingMode) *syntax.Pat {
	return cx.Pat(span, &syntax.PatIdent{Binding: ann, Ident: ident(name, span)})
}

// PatPath returns a path pattern.
func (cx *ExtCtxt) PatPath(span base.Span, path syntax.Path) *syntax.Pat {
	return cx.Pat(span, &syntax.PatPath{Path: path})
}

// PatTupleStruct returns `path(subpats)`.
func (cx *ExtCtxt) PatTupleStruct(span base.Span, path syntax.Path, subpats []*syntax.Pat) *syntax.Pat {
	return cx.Pat(span, &syntax.PatTupleStruct{Path: path, Pats: subpats})
}

// PatStruct returns `path { fields }`.
func (cx *ExtCtxt) PatStruct(span base.Span, path syntax.Path, fields []*syntax.PatField) *syntax.Pat {
	return cx.Pat(span, &syntax.PatStruct{Path: path, Fields: fields})
}

// PatTuple returns `(pats)`.
func (cx *ExtCtxt) PatTuple(span base.Span, pats []*syntax.Pat) *syntax.Pat {
	return cx.Pat(span, &syntax.PatTuple{Pats: pats})
}

// PatSome returns `$crate::option::Option::Some(pat)`.
func (cx *ExtCtxt) PatSome(span base.Span, pat *syntax.Pat) *syntax.Pat {
	return cx.PatTupleStruct(span, cx.StdPath(span, "option", "Option", "Some"), []*syntax.Pat{pat})
}

// Arm returns `pat => expr`.
func (cx *ExtCtxt) Arm(span base.Span, pat *syntax.Pat, expr *syntax.Expr) *syntax.Arm {
	return &syntax.Arm{Pat: pat, Body: expr, Span: span}
}

// ExprMatch returns `match arg { arms }`.
func (cx *ExtCtxt) ExprMatch(span base.Span, arg *syntax.Expr, arms []*syntax.Arm) *syntax.Expr {
	return cx.Expr(span, &syntax.ExprMatch{Scrutinee: arg, Arms: arms, Kind: syntax.MatchPrefix})
}

// ExprIf returns `if cond { then } else { els }`; els may be nil.
func (cx *ExtCtxt) ExprIf(span base.Span, cond, then, els *syntax.Expr) *syntax.Expr {
	var e *syntax.Expr
	if els != nil {
		e = cx.ExprBlock(cx.BlockExpr(els))
	}
	return cx.Expr(span, &syntax.ExprIf{Cond: cond, Then: cx.BlockExpr(then), Else: e})
}

// Closure returns `|ids| body` with inferred parameter types.
func (cx *ExtCtxt) Closure(span base.Span, ids []string, body *syntax.Expr) *syntax.Expr {
	params := make([]*syntax.Param, len(ids))
	for i, id := range ids {
		params[i] = cx.Param(span, id, cx.TyInfer(span))
	}
	decl := cx.FnDecl(params, syntax.FnRetTy{Span: span})
	return cx.Expr(span, &syntax.Closure{
		CaptureClause: syntax.CaptureBy{Kind: syntax.CaptureByRef},
		FnDecl:        decl,
		Body:          body,
		FnDeclSpan:    span,
		FnArgSpan:     span,
	})
}

// Param returns the parameter `name: ty`.
func (cx *ExtCtxt) Param(span base.Span, name string, ty *syntax.Ty) *syntax.Param {
	return &syntax.Param{Pat: cx.PatName(span, name), Span: span, Ty: ty}
}

// FnDecl returns a function declaration.
func (cx *ExtCtxt) FnDecl(inputs []*syntax.Param, output syntax.FnRetTy) *syntax.FnDecl {
	return &syntax.FnDecl{Inputs: inputs, Output: output}
}

// Item returns an item with inherited visibility.
func (cx *ExtCtxt) Item(span base.Span, attrs []*syntax.Attribute, kind syntax.ItemKind) *syntax.Item {
	return &syntax.Item{Attrs: attrs, Kind: kind, Span: span,
		Vis: syntax.Visibility{Span: shrinkToLo(span), Kind: syntax.VisInherited}}
}

// ItemTraitImpl returns `impl<generics> Trait for SelfTy { items }`.
func (cx *ExtCtxt) ItemTraitImpl(span base.Span, attrs []*syntax.Attribute, generics syntax.Generics,
	safety syntax.Safety, isConst bool, traitRef syntax.TraitRef, selfTy *syntax.Ty, items []*syntax.AssocItem) *syntax.Item {
	return cx.Item(span, attrs, &syntax.Impl{
		Generics:  generics,
		OfTrait:   &syntax.TraitImplHeader{Safety: safety, TraitRef: traitRef},
		Constness: syntax.Const{Yes: isConst},
		SelfTy:    selfTy,
		Items:     items,
	})
}

// ItemStatic returns `static ident: ty = expr;`.
func (cx *ExtCtxt) ItemStatic(span base.Span, attrs []*syntax.Attribute, id base.Ident, ty *syntax.Ty,
	mutability syntax.Mutability, expr *syntax.Expr) *syntax.Item {
	return cx.Item(span, attrs, &syntax.StaticItem{Ident: id, Ty: ty, Mutability: mutability, Expr: expr})
}

// ItemConst returns `const ident: ty = body;`; body may be nil.
func (cx *ExtCtxt) ItemConst(span base.Span, id base.Ident, ty *syntax.Ty, body *syntax.Expr) *syntax.Item {
	return cx.Item(span, nil, &syntax.ConstItem{Ident: id, Ty: ty, Body: body})
}

// ItemConstUnderscore returns `const _: () = { body };`.
func (cx *ExtCtxt) ItemConstUnderscore(span base.Span, body *syntax.Block) *syntax.Item {
	return cx.ItemConst(span, ident(syntax.KwUnderscore, span), cx.TyUnit(span), cx.ExprBlock(body))
}

// ItemFn returns a function with implicit defaultness.
func (cx *ExtCtxt) ItemFn(sig syntax.FnSig, id base.Ident, generics syntax.Generics, body *syntax.Block) *syntax.Fn {
	return &syntax.Fn{Sig: sig, Ident: id, Generics: generics, Body: body}
}

func (cx *ExtCtxt) attrIds() *syntax.AttrIdGenerator { return cx.Host.ParseSess().AttrIds }

// AttrWord returns `#[name]`.
func (cx *ExtCtxt) AttrWord(name string, span base.Span) *syntax.Attribute {
	return syntax.MkAttrWord(cx.attrIds(), syntax.AttrOuter, name, span, cx.spanEdition(span))
}

// AttrNameValueStr returns `#[name = "val"]`; span is used for both the
// identifier and the value.
func (cx *ExtCtxt) AttrNameValueStr(name, val string, span base.Span) *syntax.Attribute {
	return syntax.MkAttrNameValueStr(cx.attrIds(), syntax.AttrOuter, name, val, span, cx.spanEdition(span))
}

// AttrNestedWord returns `#[outer(inner)]`.
func (cx *ExtCtxt) AttrNestedWord(outer, inner string, span base.Span) *syntax.Attribute {
	return syntax.MkAttrNestedWord(cx.attrIds(), syntax.AttrOuter, outer, inner, span, cx.spanEdition(span))
}

// AttrNested returns an outer attribute built from an item, without
// tokens (rustc's `attr_nested`).
func (cx *ExtCtxt) AttrNested(inner syntax.AttrItem, span base.Span) *syntax.Attribute {
	return syntax.MkAttrFromItem(cx.attrIds(), inner, syntax.TokenStream{}, syntax.AttrOuter, span)
}

// EmptyGenerics returns generics without parameters.
func (cx *ExtCtxt) EmptyGenerics(span base.Span) syntax.Generics {
	return syntax.Generics{WhereClause: syntax.WhereClause{Span: span}, Span: span}
}

// GeneratedAttr returns a generated outer attribute.
func (cx *ExtCtxt) GeneratedAttr(span base.Span, g syntax.GeneratedAttr) *syntax.Attribute {
	return &syntax.Attribute{Kind: syntax.AttrGenerated, Generated: g, ID: cx.attrIds().MkAttrId(),
		Span: span, Style: syntax.AttrOuter}
}
