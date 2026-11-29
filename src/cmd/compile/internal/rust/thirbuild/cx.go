// Package thirbuild builds the THIR of a body from its HIR and
// ty.TypeckResults, and the body's region scope tree. It ports
// rustc_mir_build/src/thir (cx/, pattern/ minus exhaustiveness checking and
// the structural-match diagnostics, constant.rs, util.rs) and
// rustc_hir_analysis/src/check/region.rs, and provides the thir_body and
// region_scope_tree queries.
//
// Checks that only reject invalid programs are not ported: unsafety
// checking, match exhaustiveness (rustc_pattern_analysis) and the
// structural-match / PartialEq checks of constants in patterns. User type
// annotations are not propagated (they only feed borrowck).
package thirbuild

import (
	"fmt"
	"strings"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/syntax"
	"cmd/compile/internal/rust/thir"
	"cmd/compile/internal/rust/ty"
)

// Provide registers the providers of thir_body and region_scope_tree.
func Provide() {
	middle.ThirBodyQuery.Provide(thirBody)
	middle.RegionScopeTreeQuery.Provide(regionScopeTree)
}

// UnprettyThirTree renders the THIR of every body owner of the local crate
// as rustc's -Zunpretty=thir-tree (the ThirTree arm of
// rustc_driver_impl/src/pretty.rs): `{:?}` of the owner, a newline, the
// tree, and a blank line.
func UnprettyThirTree(tcx *middle.Ctxt) string {
	cfg := RustcPrintConfig(tcx)
	var out strings.Builder
	for _, def := range tcx.HirCrateItems(tcx.LocalCrate()).BodyOwners {
		out.WriteString(cfg.Def(def))
		out.WriteString(":\n")
		out.WriteString(ThirTree(tcx, def, cfg))
		out.WriteString("\n\n")
	}
	return out.String()
}

// RustcPrintConfig renders leaf values as rustc's Debug impls do: DefIds
// as `DefId(0:7 ~ krate[0000]::path)` (the crate hash is not computed),
// HirIds as `HirId(DefId(..).N)`, spans as `file:L:C: L:C (#0)`, types
// and consts as their rustc Debug (thir.TyDebug, thir.ConstDebug).
func RustcPrintConfig(tcx *middle.Ctxt) thir.PrintConfig {
	def := func(d base.DefId) string {
		return fmt.Sprintf("DefId(%d:%d ~ %s[0000]%s)", d.Krate, d.Index, tcx.CrateName(d.Krate), tcx.DefPath(d).StringNoCrateVerbose())
	}
	return thir.PrintConfig{
		Env: tcx,
		Def: def,
		HirId: func(id hir.HirId) string {
			return fmt.Sprintf("HirId(%s.%d)", def(id.Owner), id.Local)
		},
		Span:  func(sp base.Span) string { return tcx.SpanString(sp) + " (#0)" },
		Ty:    func(t *ty.Ty) string { return thir.TyDebug(tcx, def, t) },
		Const: func(c *ty.Const) string { return thir.ConstDebug(tcx, def, c) },
	}
}

// ThirTree builds the THIR of def and renders it like rustc's
// -Zunpretty=thir-tree.
func ThirTree(tcx *middle.Ctxt, def base.DefId, cfg thir.PrintConfig) string {
	b := tcx.ThirBody(def)
	if cfg.Env == nil {
		cfg.Env = tcx
	}
	return thir.Print(b.Thir, b.Expr, cfg)
}

// thirBody is the provider of middle.ThirBodyQuery (rustc thir_body).
func thirBody(tcx *middle.Ctxt, def base.DefId) middle.ThirBody {
	body := tcx.HirBodyOwnedBy(def)
	c := newCx(tcx, def)
	// One walk of the HIR resolves the region scopes and counts the nodes
	// the THIR is sized by.
	n := c.res.resolve(tcx, def, body, &c.tree)
	c.reserve(n, len(body.Params))
	ownerId := tcx.LocalDefIdToHirId(def)
	if decl := tcx.HirFnDeclByHirId(ownerId); decl != nil {
		if p, ok := c.closureEnvParam(def, ownerId); ok {
			c.thir.PushParam(p)
		}
		c.explicitParams(ownerId, decl, body)
		// The resume argument of a coroutine may be missing; it is then `()`.
		if tcx.IsCoroutine(def) && len(body.Params) == 0 {
			c.thir.PushParam(thir.Param{Ty: ty.Types.Unit, HirId: hir.InvalidHirId})
		}
	}
	expr := c.mirrorExpr(body.Value)
	return middle.ThirBody{Thir: c.thir, Expr: expr, ScopeTree: &c.tree}
}

// reserve sizes the THIR's node slices and the first chunks of the
// arena's slabs for a body with HIR node counts n, in the inline buffers
// when they fit. Every HIR expression becomes a Scope expression around
// its lowered form, plus expressions for adjustments.
func (c *cx) reserve(n hirCounts, params int) {
	b, a, t := &c.inl, &c.a, &c.t
	t.Exprs = thir.Buffer(b.exprs[:], 2*n.exprs+params+1)
	t.Stmts = thir.Buffer(b.stmts[:], n.stmts)
	t.Blocks = thir.Buffer(b.blocks[:], n.blocks)
	t.Params = thir.Buffer(b.params[:], params+1)
	t.Arms = thir.Buffer[thir.Arm](nil, n.arms)
	a.exprScope.Init(b.scopes[:], n.exprs)
	a.exprVarRef.Init(b.varRefs[:], n.paths)
	a.pat.Init(b.pats[:], n.pats)
	a.patBinding.Init(b.bindings[:], n.bindings)
	a.exprCall.Init(b.calls[:], n.calls)
	a.exprLiteral.Init(b.lits[:], n.lits)
	a.stmtExpr.Init(b.stmtExpr[:], n.stmts-n.lets)
	a.exprIds.Init(b.exprIds[:], 2*n.calls)
	a.stmtIds.Init(b.stmtIds[:], n.stmts)
	a.exprBlock.Init(nil, n.blocks)
	a.stmtLet.Init(nil, n.lets)
	a.armIds.Init(nil, n.arms)
}

// cx is rustc's ThirBuildCx: the state of lowering one body.
type cx struct {
	tcx       *middle.Ctxt
	sm        *base.SourceMap
	thir      *thir.Thir
	typingEnv ty.TypingEnv
	tr        *ty.TypeckResults
	// bodyOwner is the body being lowered (a closure for closure bodies).
	bodyOwner base.DefId
	upvars    *middle.UpvarMap
	upvarsSet bool
	// t is the THIR (thir points to it), tree its region scope tree, a
	// the slabs its nodes are carved from and inl their first chunks: all
	// one allocation with the cx, which lives as long as the THIR.
	t    thir.Thir
	tree middle.ScopeTree
	res  scopeResolver
	a    arena
	inl  inlineBufs
}

func newCx(tcx *middle.Ctxt, def base.DefId) *cx {
	tr := tcx.Typeck(def)
	hirId := tcx.LocalDefIdToHirId(def)
	var bodyType thir.BodyTy
	switch tcx.BodyOwnerKind(def) {
	case hir.BodyOwnerFn, hir.BodyOwnerClosure:
		// The fully liberated signature.
		bodyType = thir.BodyTy{Kind: thir.BodyFn, Sig: tr.LiberatedFnSigs().Index(hirId)}
	case hir.BodyOwnerGlobalAsm:
		bodyType = thir.BodyTy{Kind: thir.BodyGlobalAsm, Ty: tr.NodeType(hirId)}
	default:
		// Const, inline const, static: the revealed type of the item.
		bodyType = thir.BodyTy{Kind: thir.BodyConst, Ty: tr.NodeType(hirId)}
	}
	if syntax.ContainsAttrName(tcx.HirAttrs(hirId), "custom_mir") {
		base.Unsupportedf(tcx.DefSpan(def), "#[custom_mir] bodies")
	}
	root := tcx.TypeckRoot(def)
	c := &cx{
		tcx: tcx,
		sm:  tcx.Sess().Sources,
		t:   thir.Thir{BodyType: bodyType},
		// rustc TypingEnv::post_typeck_through_borrowck_for_mir_build.
		typingEnv: ty.TypingEnv{Mode: ty.TypingMode{Kind: ty.TypingPostTypeck, Anchor: root}, ParamEnv: tcx.ParamEnv(def)},
		tr:        tr,
		bodyOwner: def,
	}
	c.thir = &c.t
	return c
}

func (c *cx) atLeast2024(sp base.Span) bool {
	return spanEdition(c.tcx, c.sm, sp, c.bodyOwner.Krate) >= base.Edition2024
}

// closureEnvTy is rustc's closure_env_ty: how a closure of the given kind
// receives its environment.
func closureEnvTy(closureTy *ty.Ty, kind ty.ClosureKind) *ty.Ty {
	switch kind {
	case ty.ClosureFn:
		return ty.NewImmRef(closureTy)
	case ty.ClosureFnMut:
		return ty.NewMutRef(closureTy)
	}
	return closureTy
}

func (c *cx) closureEnvParam(def base.DefId, exprId hir.HirId) (thir.Param, bool) {
	if c.tcx.DefKind(def) != base.DefClosure {
		return thir.Param{}, false
	}
	closureTy := c.tr.NodeType(exprId)
	p := thir.Param{HirId: hir.InvalidHirId}
	switch closureTy.Kind() {
	case ty.Coroutine:
		p.Ty = closureTy
	case ty.Closure:
		p.Ty = closureEnvTy(closureTy, closureTy.ClosureArgs().Kind())
	case ty.CoroutineClosure:
		p.Ty = closureEnvTy(closureTy, closureTy.CoroutineClosureArgs().Kind())
	default:
		base.Bugf("thirbuild: unexpected closure type %v", closureTy)
	}
	return p, true
}

func (c *cx) explicitParams(ownerId hir.HirId, decl *hir.FnDecl, body *hir.Body) {
	sig := c.tr.LiberatedFnSigs().Index(ownerId)
	inputs := sig.Inputs()
	for i, param := range body.Params {
		p := thir.Param{HirId: param.HirId}
		// Inferred closure argument types have no type span.
		if i < len(decl.Inputs) && param.Pat.Span != decl.Inputs[i].Span {
			p.TySpan, p.HasTySpan = decl.Inputs[i].Span, true
		}
		if i == 0 && decl.ImplicitSelf != hir.ImplicitSelfNone {
			p.SelfKind = decl.ImplicitSelf
		}
		if decl.CVariadic && i == len(decl.Inputs) {
			// The VaList parameter of a C-variadic fn is not in the
			// signature.
			vaList := c.tcx.RequireLangItem(middle.LangItemVaList, param.Span)
			p.Ty = c.tcx.TypeOf(vaList)
		} else {
			p.Ty = inputs[i]
		}
		p.Pat = c.patternFromHir(param.Pat)
		c.thir.PushParam(p)
	}
}

// mirrorBlock lowers a block (rustc mirror_block).
func (c *cx) mirrorBlock(b *hir.Block) thir.BlockId {
	stmts := c.mirrorStmts(b.HirId.Local, b.Stmts)
	blk := thir.Block{
		TargetedByBreak: b.TargetedByBreak,
		RegionScope:     thir.NodeScope(b.HirId.Local),
		Span:            b.Span,
		Stmts:           stmts,
	}
	if b.Rules.Unsafe {
		if b.Rules.Source == hir.UserProvided {
			blk.SafetyMode = thir.BlockSafety{Kind: thir.BlockExplicitUnsafe, HirId: b.HirId}
		} else {
			blk.SafetyMode = thir.BlockSafety{Kind: thir.BlockBuiltinUnsafe}
		}
	}
	if b.Expr != nil {
		blk.Expr, blk.HasExpr = c.mirrorExpr(b.Expr), true
	}
	return c.thir.PushBlock(blk)
}

func (c *cx) mirrorStmts(blockId hir.ItemLocalId, stmts []*hir.Stmt) []thir.StmtId {
	out := c.a.stmtIds.Make(len(stmts))[:0]
	for i, stmt := range stmts {
		switch k := stmt.Kind.(type) {
		case *hir.StmtExpr:
			out = append(out, c.thir.PushStmt(thir.Stmt{Kind: c.a.stmtExpr.New(thir.StmtExpr{Scope: thir.NodeScope(stmt.HirId.Local), Expr: c.mirrorExpr(k.Expr)})}))
		case *hir.StmtSemi:
			out = append(out, c.thir.PushStmt(thir.Stmt{Kind: c.a.stmtExpr.New(thir.StmtExpr{Scope: thir.NodeScope(stmt.HirId.Local), Expr: c.mirrorExpr(k.Expr)})}))
		case *hir.StmtItem:
			// Items are not part of the body's MIR.
		case *hir.LetStmt:
			s := c.a.stmtLet.New(thir.StmtLet{
				RemainderScope: thir.RemainderScope(blockId, uint32(i)),
				InitScope:      thir.NodeScope(stmt.HirId.Local),
				HirId:          k.HirId,
				Span:           k.Span,
			})
			if k.Els != nil {
				s.ElseBlock, s.HasElse = c.mirrorBlock(k.Els), true
			}
			s.Pattern = c.patternFromHir(k.Pat)
			if k.Init != nil {
				// `let <PAT> = <INIT>` without the else block.
				if k.Init.Span.Ctxt == k.Span.Ctxt && k.Span.Lo <= k.Init.Span.Hi && k.Init.Span.Hi <= k.Span.Hi {
					s.Span.Hi = k.Init.Span.Hi
				}
				s.Initializer, s.HasInitializer = c.mirrorExpr(k.Init), true
			}
			out = append(out, c.thir.PushStmt(thir.Stmt{Kind: s}))
		default:
			base.Bugf("thirbuild: unexpected statement %T", stmt.Kind)
		}
	}
	return out
}
