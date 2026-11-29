package thir

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/ty"
)

// This file ports rustc_mir_build/src/thir/print.rs, the -Zunpretty=thir-tree
// printer. The tree layout follows rustc line by line; leaf values use
// Go-side renderings of rustc's Debug output (types, consts, spans, DefIds
// and HirIds through PrintConfig). Unmodelled fields print as their empty
// value (`user_ty: None`, `fake_reads: []`); static alloc ids and pattern
// extras (user type ascriptions) are not printed, and the pattern of a Let
// expression is printed as a tree rather than in Debug form.

// PrintConfig customizes how leaf values are rendered.
type PrintConfig struct {
	// Env names definitions inside types; may be nil.
	Env ty.PrintEnv
	// Span renders a span; nil prints "lo..hi".
	Span func(base.Span) string
	// Def renders a DefId; nil uses DefId.String.
	Def func(base.DefId) string
	// HirId renders a HirId; nil uses HirId.String.
	HirId func(hir.HirId) string
	// Const renders a const; nil uses ty.PrintConst with Env.
	Const func(*ty.Const) string
	// Ty renders a type; nil uses rustc's `{:?}` of types (Display without
	// trimmed paths, ty.Print with Env).
	Ty func(*ty.Ty) string
}

// Print renders the THIR of a body whose value is expression body, like
// rustc's thir_tree.
func Print(t *Thir, body ExprId, cfg PrintConfig) string {
	p := &printer{t: t, cfg: cfg}
	p.line(0, "params: [")
	for i := range t.Params {
		p.param(&t.Params[i], 1)
	}
	p.line(0, "]")
	p.line(0, "body:")
	p.expr(body, 1)
	return p.b.String()
}

type printer struct {
	t   *Thir
	cfg PrintConfig
	b   strings.Builder
}

const indent = "    "

func (p *printer) line(depth int, format string, args ...any) {
	for range depth {
		p.b.WriteString(indent)
	}
	if len(args) == 0 {
		p.b.WriteString(format)
	} else {
		fmt.Fprintf(&p.b, format, args...)
	}
	p.b.WriteByte('\n')
}

func (p *printer) span(s base.Span) string {
	if p.cfg.Span != nil {
		return p.cfg.Span(s)
	}
	return fmt.Sprintf("%d..%d", s.Lo, s.Hi)
}

func (p *printer) def(d base.DefId) string {
	if p.cfg.Def != nil {
		return p.cfg.Def(d)
	}
	return d.String()
}

func (p *printer) hirId(id hir.HirId) string {
	if p.cfg.HirId != nil {
		return p.cfg.HirId(id)
	}
	return id.String()
}

func (p *printer) blockSafety(s BlockSafety) string {
	switch s.Kind {
	case BlockBuiltinUnsafe:
		return "BuiltinUnsafe"
	case BlockExplicitUnsafe:
		return "ExplicitUnsafe(" + p.hirId(s.HirId) + ")"
	}
	return "Safe"
}

func (p *printer) localVar(v LocalVarId) string { return "LocalVarId(" + p.hirId(v.HirId) + ")" }

func (p *printer) ty(t *ty.Ty) string {
	if t == nil {
		return "<nil>"
	}
	if p.cfg.Ty != nil {
		return p.cfg.Ty(t)
	}
	return ty.Print(p.cfg.Env, t)
}

func (p *printer) konst(c *ty.Const) string {
	if p.cfg.Const != nil {
		return p.cfg.Const(c)
	}
	return ty.PrintConst(p.cfg.Env, c)
}

// upvarArgs renders rustc's derived Debug of UpvarArgs.
func (p *printer) upvarArgs(a ty.UpvarArgs) string {
	name := [...]string{ty.UpvarArgsClosure: "Closure", ty.UpvarArgsCoroutine: "Coroutine", ty.UpvarArgsCoroutineClosure: "CoroutineClosure"}[a.Kind]
	return name + "(" + p.args(a.Args) + ")"
}

// args renders generic args as Debug of a list, `[a, b]`.
func (p *printer) args(a ty.GenericArgs) string {
	parts := make([]string, a.Len())
	for i, g := range a.Slice() {
		switch {
		case g.IsType():
			parts[i] = p.ty(g.Ty())
		case g.IsConst():
			parts[i] = p.konst(g.Const())
		}
	}
	return "[" + strings.Join(parts, ", ") + "]"
}

func (p *printer) param(prm *Param, d int) {
	p.line(d, "Param {")
	p.line(d+1, "ty: %s", p.ty(prm.Ty))
	if prm.HasTySpan {
		p.line(d+1, "ty_span: Some(%s)", p.span(prm.TySpan))
	} else {
		p.line(d+1, "ty_span: None")
	}
	p.line(d+1, "self_kind: %s", selfKindDebug(prm.SelfKind))
	if prm.HirId.IsValid() {
		p.line(d+1, "hir_id: Some(%s)", p.hirId(prm.HirId))
	} else {
		p.line(d+1, "hir_id: None")
	}
	if prm.Pat != nil {
		p.line(d+1, "param: Some( ")
		p.pat(prm.Pat, d+2)
		p.line(d+1, ")")
	} else {
		p.line(d+1, "param: None")
	}
	p.line(d, "}")
}

func (p *printer) block(id BlockId, d int) {
	b := p.t.Block(id)
	p.line(d, "Block {")
	p.line(d+1, "targeted_by_break: %t", b.TargetedByBreak)
	p.line(d+1, "span: %s", p.span(b.Span))
	p.line(d+1, "region_scope: %v", b.RegionScope)
	p.line(d+1, "safety_mode: %s", p.blockSafety(b.SafetyMode))
	if len(b.Stmts) > 0 {
		p.line(d+1, "stmts: [")
		for _, s := range b.Stmts {
			p.stmt(s, d+2)
		}
		p.line(d+1, "]")
	} else {
		p.line(d+1, "stmts: []")
	}
	if b.HasExpr {
		p.line(d+1, "expr:")
		p.expr(b.Expr, d+2)
	} else {
		p.line(d+1, "expr: []")
	}
	p.line(d, "}")
}

func (p *printer) stmt(id StmtId, d int) {
	p.line(d, "Stmt {")
	switch k := p.t.Stmt(id).Kind.(type) {
	case *StmtExpr:
		p.line(d+1, "kind: Expr {")
		p.line(d+2, "scope: %v", k.Scope)
		p.line(d+2, "expr:")
		p.expr(k.Expr, d+3)
		p.line(d+1, "}")
	case *StmtLet:
		p.line(d+1, "kind: Let {")
		p.line(d+2, "remainder_scope: %v", k.RemainderScope)
		p.line(d+2, "init_scope: %v", k.InitScope)
		p.line(d+2, "pattern: ")
		p.pat(k.Pattern, d+3)
		p.line(d+2, ",")
		if k.HasInitializer {
			p.line(d+2, "initializer: Some(")
			p.expr(k.Initializer, d+3)
			p.line(d+2, ")")
		} else {
			p.line(d+2, "initializer: None")
		}
		if k.HasElse {
			p.line(d+2, "else_block: Some(")
			p.block(k.ElseBlock, d+3)
			p.line(d+2, ")")
		} else {
			p.line(d+2, "else_block: None")
		}
		p.line(d+2, "hir_id: %s", p.hirId(k.HirId))
		p.line(d+2, "span: %s", p.span(k.Span))
		p.line(d+1, "}")
	}
	p.line(d, "}")
}

func (p *printer) expr(id ExprId, d int) {
	e := p.t.Expr(id)
	p.line(d, "Expr {")
	p.line(d+1, "ty: %s", p.ty(e.Ty))
	p.line(d+1, "temp_scope_id: %d", e.TempScopeId)
	p.line(d+1, "span: %s", p.span(e.Span))
	p.line(d+1, "kind: ")
	p.exprKind(e.Kind, d+2)
	p.line(d, "}")
}

// labeled prints `label:` and the expression one level deeper.
func (p *printer) labeled(label string, id ExprId, d int) {
	p.line(d, "%s:", label)
	p.expr(id, d+1)
}

func (p *printer) exprList(label string, ids []ExprId, d int) {
	if len(ids) == 0 {
		p.line(d, "%s: []", label)
		return
	}
	p.line(d, "%s: [", label)
	for _, a := range ids {
		p.expr(a, d+1)
	}
	p.line(d, "]")
}

func (p *printer) exprKind(kind ExprKind, d int) {
	switch k := kind.(type) {
	case *ExprScope:
		p.line(d, "Scope {")
		p.line(d+1, "region_scope: %v", k.RegionScope)
		p.line(d+1, "hir_id: %s", p.hirId(k.HirId))
		p.labeled("value", k.Value, d+1)
		p.line(d, "}")
	case *ExprIf:
		p.line(d, "If {")
		p.line(d+1, "if_then_scope: %v", k.IfThenScope)
		p.labeled("cond", k.Cond, d+1)
		p.labeled("then", k.Then, d+1)
		if k.HasElse {
			p.labeled("else", k.Else, d+1)
		}
		p.line(d, "}")
	case *ExprCall:
		p.line(d, "Call {")
		p.line(d+1, "ty: %s", p.ty(k.Ty))
		p.line(d+1, "from_hir_call: %t", k.FromHirCall)
		p.line(d+1, "fn_span: %s", p.span(k.FnSpan))
		p.labeled("fun", k.Fun, d+1)
		p.exprList("args", k.Args, d+1)
		p.line(d, "}")
	case *ExprByUse:
		p.line(d, "ByUse {")
		p.labeled("expr", k.Expr, d+1)
		p.line(d+1, "span: %s", p.span(k.Span))
		p.line(d, "}")
	case *ExprDeref:
		p.line(d, "Deref {")
		p.expr(k.Arg, d+1)
		p.line(d, "}")
	case *ExprBinary:
		p.line(d, "Binary {")
		p.line(d+1, "op: %s", binOpDebug(k.Op))
		p.labeled("lhs", k.Lhs, d+1)
		p.labeled("rhs", k.Rhs, d+1)
		p.line(d, "}")
	case *ExprLogicalOp:
		p.line(d, "LogicalOp {")
		p.line(d+1, "op: %v", k.Op)
		p.labeled("lhs", k.Lhs, d+1)
		p.labeled("rhs", k.Rhs, d+1)
		p.line(d, "}")
	case *ExprUnary:
		p.line(d, "Unary {")
		p.line(d+1, "op: %s", unOpDebug(k.Op))
		p.labeled("arg", k.Arg, d+1)
		p.line(d, "}")
	case *ExprCast:
		p.sourceOnly("Cast", k.Source, d)
	case *ExprValueExpr:
		p.sourceOnly("ValueExpr", k.Source, d)
	case *ExprNeverToAny:
		p.sourceOnly("NeverToAny", k.Source, d)
	case *ExprPointerCoercion:
		p.line(d, "Pointer {")
		p.line(d+1, "cast: %v", k.Cast)
		p.line(d+1, "is_from_as_cast: %t", k.IsFromAsCast)
		p.labeled("source", k.Source, d+1)
		p.line(d, "}")
	case *ExprLoop:
		p.line(d, "Loop (")
		p.labeled("body", k.Body, d+1)
		p.line(d, ")")
	case *ExprLoopMatch:
		p.line(d, "LoopMatch {")
		p.labeled("state", k.State, d+1)
		p.line(d+1, "region_scope: %v", k.RegionScope)
		p.line(d+1, "match_data:")
		p.line(d+2, "LoopMatchMatchData {")
		p.line(d+3, "span: %s", p.span(k.MatchData.Span))
		p.labeled("scrutinee", k.MatchData.Scrutinee, d+3)
		p.line(d+3, "arms: [")
		for _, a := range k.MatchData.Arms {
			p.arm(a, d+4)
		}
		p.line(d+3, "]")
		p.line(d+2, "}")
		p.line(d, "}")
	case *ExprLet:
		p.line(d, "Let {")
		p.labeled("expr", k.Expr, d+1)
		p.line(d+1, "pat: %s", p.patDebug(k.Pat))
		p.line(d, "}")
	case *ExprMatch:
		p.line(d, "Match {")
		p.labeled("scrutinee", k.Scrutinee, d+1)
		p.line(d+1, "arms: [")
		for _, a := range k.Arms {
			p.arm(a, d+2)
		}
		p.line(d+1, "]")
		p.line(d+1, "match_source: %s", p.matchSourceDebug(k.MatchSource))
		p.line(d, "}")
	case *ExprBlock:
		p.block(k.Block, d)
	case *ExprAssign:
		p.line(d, "Assign {")
		p.labeled("lhs", k.Lhs, d+1)
		p.labeled("rhs", k.Rhs, d+1)
		p.line(d, "}")
	case *ExprAssignOp:
		p.line(d, "AssignOp {")
		p.line(d+1, "op: %s", assignOpDebug(k.Op))
		p.labeled("lhs", k.Lhs, d+1)
		p.labeled("rhs", k.Rhs, d+1)
		p.line(d, "}")
	case *ExprField:
		p.line(d, "Field {")
		p.line(d+1, "variant_index: %d", k.VariantIndex)
		p.line(d+1, "name: %d", k.Name)
		p.labeled("lhs", k.Lhs, d+1)
		p.line(d, "}")
	case *ExprIndex:
		p.line(d, "Index {")
		p.labeled("lhs", k.Lhs, d+1)
		p.labeled("index", k.Index, d+1)
		p.line(d, "}")
	case *ExprVarRef:
		p.line(d, "VarRef {")
		p.line(d+1, "id: %s", p.localVar(k.Id))
		p.line(d, "}")
	case *ExprUpvarRef:
		p.line(d, "UpvarRef {")
		p.line(d+1, "closure_def_id: %s", p.def(k.ClosureDefId))
		p.line(d+1, "var_hir_id: %s", p.localVar(k.VarHirId))
		p.line(d, "}")
	case *ExprBorrow:
		p.line(d, "Borrow (")
		p.line(d+1, "borrow_kind: %v", k.BorrowKind)
		p.labeled("arg", k.Arg, d+1)
		p.line(d, ")")
	case *ExprRawBorrow:
		p.line(d, "RawBorrow {")
		p.line(d+1, "mutability: %s", mutDebug(k.Mutability))
		p.labeled("arg", k.Arg, d+1)
		p.line(d, "}")
	case *ExprBreak:
		p.line(d, "Break (")
		p.line(d+1, "label: %v", k.Label)
		if k.HasValue {
			p.labeled("value", k.Value, d+1)
		}
		p.line(d, ")")
	case *ExprContinue:
		p.line(d, "Continue {")
		p.line(d+1, "label: %v", k.Label)
		p.line(d, "}")
	case *ExprConstContinue:
		p.line(d, "ConstContinue (")
		p.line(d+1, "label: %v", k.Label)
		p.labeled("value", k.Value, d+1)
		p.line(d, ")")
	case *ExprReturn:
		p.line(d, "Return {")
		p.line(d+1, "value:")
		if k.HasValue {
			p.expr(k.Value, d+2)
		}
		p.line(d, "}")
	case *ExprBecome:
		p.line(d, "Become {")
		p.labeled("value", k.Value, d+1)
		p.line(d, "}")
	case *ExprConstBlock:
		p.line(d, "ConstBlock {")
		p.line(d+1, "did: %s", p.def(k.Did))
		p.line(d+1, "args: %s", p.args(k.Args))
		p.line(d, "}")
	case *ExprRepeat:
		p.line(d, "Repeat {")
		p.line(d+1, "count: %s", p.konst(k.Count))
		p.labeled("value", k.Value, d+1)
		p.line(d, "}")
	case *ExprArray:
		p.line(d, "Array {")
		p.line(d+1, "fields: [")
		for _, f := range k.Fields {
			p.expr(f, d+2)
		}
		p.line(d+1, "]")
		p.line(d, "}")
	case *ExprTuple:
		p.line(d, "Tuple {")
		p.line(d+1, "fields: [")
		for _, f := range k.Fields {
			p.expr(f, d+2)
		}
		p.line(d+1, "]")
		p.line(d, "}")
	case *AdtExpr:
		p.line(d, "Adt {")
		p.adtExpr(k, d+1)
		p.line(d, "}")
	case *ExprPlaceTypeAscription:
		p.line(d, "PlaceTypeAscription {")
		p.line(d+1, "user_ty: None")
		p.line(d+1, "user_ty_span: %s", p.span(k.UserTySpan))
		p.labeled("source", k.Source, d+1)
		p.line(d, "}")
	case *ExprValueTypeAscription:
		p.line(d, "ValueTypeAscription {")
		p.line(d+1, "user_ty: None")
		p.line(d+1, "user_ty_span: %s", p.span(k.UserTySpan))
		p.labeled("source", k.Source, d+1)
		p.line(d, "}")
	case *ExprPlaceUnwrapUnsafeBinder:
		p.sourceOnly("PlaceUnwrapUnsafeBinder", k.Source, d)
	case *ExprValueUnwrapUnsafeBinder:
		p.sourceOnly("ValueUnwrapUnsafeBinder", k.Source, d)
	case *ExprWrapUnsafeBinder:
		p.sourceOnly("WrapUnsafeBinder", k.Source, d)
	case *ClosureExpr:
		p.line(d, "Closure {")
		p.line(d+1, "closure_expr:")
		p.closureExpr(k, d+2)
		p.line(d, "}")
	case *ExprLiteral:
		p.line(d, "Literal( lit: Spanned { node: %s, span: %s }, neg: %t)\n", litKindDebug(&k.Lit), p.span(k.Lit.Span), k.Neg)
	case *ExprNonHirLiteral:
		p.line(d, "NonHirLiteral {")
		p.line(d+1, "lit: %s", scalarDebug(k.Lit))
		p.line(d+1, "user_ty: None")
		p.line(d, "}")
	case *ExprZstLiteral:
		p.line(d, "ZstLiteral(user_ty: None)")
	case *ExprNamedConst:
		p.line(d, "NamedConst {")
		p.line(d+1, "def_id: %s", p.def(k.DefId))
		p.line(d+1, "user_ty: None")
		p.line(d+1, "args: %s", p.args(k.Args))
		p.line(d, "}")
	case *ExprConstParam:
		p.line(d, "ConstParam {")
		p.line(d+1, "def_id: %s", p.def(k.DefId))
		p.line(d+1, "param: %s/#%d", k.Param.Name, k.Param.Index)
		p.line(d, "}")
	case *ExprStaticRef:
		p.line(d, "StaticRef {")
		p.line(d+1, "def_id: %s", p.def(k.DefId))
		p.line(d+1, "ty: %s", p.ty(k.Ty))
		p.line(d, "}")
	case *InlineAsmExpr:
		p.line(d, "InlineAsm {")
		p.line(d+1, "expr:")
		p.inlineAsm(k, d+2)
		p.line(d, "}")
	case *ExprThreadLocalRef:
		p.line(d, "ThreadLocalRef {")
		p.line(d+1, "def_id: %s", p.def(k.DefId))
		p.line(d, "}")
	case *ExprYield:
		p.line(d, "Yield {")
		p.labeled("value", k.Value, d+1)
		p.line(d, "}")
	case *ExprReborrow:
		// rustc prints the field names only.
		p.line(d, "Reborrow {")
		p.line(d+1, "source:")
		p.line(d+1, "mutability:")
		p.line(d+1, "ty:")
		p.line(d, "}")
	default:
		base.Bugf("thir: unexpected expression kind %T", kind)
	}
}

func (p *printer) sourceOnly(name string, src ExprId, d int) {
	p.line(d, "%s {", name)
	p.labeled("source", src, d+1)
	p.line(d, "}")
}

func (p *printer) adtExpr(a *AdtExpr, d int) {
	p.line(d, "adt_def:")
	p.adtDef(a.AdtDef, d+1)
	p.line(d+1, "variant_index: %d", a.VariantIndex)
	p.line(d+1, "args: %s", p.args(a.Args))
	p.line(d+1, "user_ty: None")
	for _, f := range a.Fields {
		p.line(d+1, "field %d:", f.Name)
		p.expr(f.Expr, d+2)
	}
	switch a.Base.Kind {
	case AdtBaseBase:
		p.line(d+1, "base:")
		p.line(d+2, "FruInfo {")
		p.line(d+3, "base: ")
		p.expr(a.Base.Fru.Base, d+4)
		p.line(d+3, "field_types: [")
		for _, t := range a.Base.Fru.FieldTypes {
			p.line(d+4, "ty: %s", p.ty(t))
		}
		p.line(d+3, "]")
		p.line(d+2, "}")
	case AdtBaseDefaultFields:
		p.line(d+1, "base: { defaulted fields }")
	default:
		p.line(d+1, "base: None")
	}
}

func (p *printer) adtDef(a *ty.AdtDef, d int) {
	p.line(d, "AdtDef {")
	p.line(d+1, "did: %s", p.def(a.Did))
	vs := make([]string, len(a.Variants))
	for i := range a.Variants {
		vs[i] = p.variantDefDebug(&a.Variants[i])
	}
	p.line(d+1, "variants: [%s]", strings.Join(vs, ", "))
	p.line(d+1, "flags: %s", bitflagsDebug(uint64(a.Flags), adtFlagNames))
	p.line(d+1, "repr: %s", reprDebug(&a.Repr))
	p.line(d, "}")
}

var adtFlagNames = []string{"IS_ENUM", "IS_UNION", "IS_STRUCT", "HAS_CTOR", "IS_PHANTOM_DATA",
	"IS_FUNDAMENTAL", "IS_BOX", "IS_MANUALLY_DROP", "IS_VARIANT_LIST_NON_EXHAUSTIVE",
	"IS_UNSAFE_CELL", "IS_UNSAFE_PINNED", "IS_PIN", "IS_PIN_PROJECT",
	"IS_FIELD_REPRESENTING_TYPE", "IS_MAYBE_DANGLING"}

var reprFlagNames = []string{"IS_C", "IS_SIMD", "IS_TRANSPARENT", "IS_LINEAR",
	"RANDOMIZE_LAYOUT", "PASS_INDIRECTLY_IN_NON_RUSTIC_ABIS", "IS_SCALABLE"}

// bitflagsDebug renders flags like the bitflags crate's Debug: the names
// of the set bits (bit i named names[i]) joined by " | ", empty for none.
func bitflagsDebug(bits uint64, names []string) string {
	var set []string
	for i, n := range names {
		if bits&(1<<i) != 0 {
			set = append(set, n)
		}
	}
	return strings.Join(set, " | ")
}

// variantDefDebug is rustc's derived Debug of VariantDef.
func (p *printer) variantDefDebug(v *ty.VariantDef) string {
	ctor := "None"
	if v.HasCtor {
		ctor = "Some((" + [...]string{base.CtorFn: "Fn", base.CtorConst: "Const"}[v.CtorKind] + ", " + p.def(v.CtorDef) + "))"
	}
	discr := "Relative(" + strconv.Itoa(int(v.Discr.Offset)) + ")"
	if v.Discr.Kind == ty.DiscrExplicit {
		discr = "Explicit(" + p.def(v.Discr.Def) + ")"
	}
	fs := make([]string, len(v.Fields))
	for i := range v.Fields {
		f := &v.Fields[i]
		vis := "Public"
		if !f.Vis.Public {
			vis = "Restricted(ModId(" + p.def(f.Vis.Module) + "))"
		}
		value := "None"
		if f.Value.IsValid() {
			value = "Some(" + p.def(f.Value) + ")"
		}
		safety := "Safe"
		if f.Safety == ty.Unsafe {
			safety = "Unsafe"
		}
		fs[i] = "FieldDef { did: " + p.def(f.Did) + ", name: " + StrDebug(f.Name) + ", vis: " + vis +
			", mut_restriction: Unrestricted, safety: " + safety + ", value: " + value + " }"
	}
	flags := ""
	if v.FieldListNonExhaustive {
		flags = "IS_FIELD_LIST_NON_EXHAUSTIVE"
	}
	return "VariantDef { def_id: " + p.def(v.Def) + ", ctor: " + ctor + ", name: " + StrDebug(v.Name) +
		", discr: " + discr + ", fields: [" + strings.Join(fs, ", ") + "], tainted: None, flags: " + flags + " }"
}

// reprDebug is rustc's derived Debug of ReprOptions.
func reprDebug(r *ty.ReprOptions) string {
	opt := func(ok bool, s string) string {
		if !ok {
			return "None"
		}
		return "Some(" + s + ")"
	}
	intStr := ""
	if r.HasInt {
		if r.Int.Pointer {
			intStr = "Pointer(" + strconv.FormatBool(r.Int.Signed) + ")"
		} else {
			intStr = "Fixed(I" + strconv.Itoa(8*int(r.Int.Fixed.Size())) + ", " + strconv.FormatBool(r.Int.Signed) + ")"
		}
	}
	align := func(n uint64) string { return "Align(" + strconv.FormatUint(n, 10) + " bytes)" }
	return "ReprOptions { int: " + opt(r.HasInt, intStr) + ", align: " + opt(r.Align != 0, align(r.Align)) +
		", pack: " + opt(r.Pack != 0, align(r.Pack)) + ", flags: " + bitflagsDebug(uint64(r.Flags), reprFlagNames) +
		", scalable: None, field_shuffle_seed: " + strconv.FormatUint(r.FieldShuffleSeed, 10) + " }"
}

func (p *printer) arm(id ArmId, d int) {
	a := p.t.Arm(id)
	p.line(d, "Arm {")
	p.line(d+1, "pattern: ")
	p.pat(a.Pattern, d+2)
	if a.HasGuard {
		p.line(d+1, "guard: ")
		p.expr(a.Guard, d+2)
	} else {
		p.line(d+1, "guard: None")
	}
	p.line(d+1, "body: ")
	p.expr(a.Body, d+2)
	p.line(d+1, "hir_id: %s", p.hirId(a.HirId))
	p.line(d+1, "scope: %v", a.Scope)
	p.line(d+1, "span: %s", p.span(a.Span))
	p.line(d, "}")
}

func (p *printer) pat(pt *Pat, d int) {
	p.line(d, "Pat {")
	p.line(d+1, "ty: %s", p.ty(pt.Ty))
	p.line(d+1, "span: %s", p.span(pt.Span))
	p.patKind(pt.Kind, d+1)
	p.line(d, "}")
}

// patDebug renders a pattern as rustc's derived `{:?}` of thir::Pat (used
// for the pattern of a Let expression). Pattern extras are not modelled
// (`extra: None`).
func (p *printer) patDebug(pt *Pat) string {
	var b strings.Builder
	p.writePatDebug(&b, pt)
	return b.String()
}

func (p *printer) writePatDebug(b *strings.Builder, pt *Pat) {
	b.WriteString("Pat { ty: " + p.ty(pt.Ty) + ", span: " + p.span(pt.Span) + ", extra: None, kind: ")
	list := func(pats []Pat) {
		b.WriteString("[")
		for i := range pats {
			if i > 0 {
				b.WriteString(", ")
			}
			p.writePatDebug(b, &pats[i])
		}
		b.WriteString("]")
	}
	fields := func(fps []FieldPat) {
		b.WriteString("[")
		for i := range fps {
			if i > 0 {
				b.WriteString(", ")
			}
			b.WriteString("FieldPat { field: " + strconv.Itoa(fps[i].Field) + ", pattern: ")
			p.writePatDebug(b, &fps[i].Pattern)
			b.WriteString(" }")
		}
		b.WriteString("]")
	}
	opt := func(sub *Pat) {
		if sub == nil {
			b.WriteString("None")
			return
		}
		b.WriteString("Some(")
		p.writePatDebug(b, sub)
		b.WriteString(")")
	}
	slice := func(prefix []Pat, sl *Pat, suffix []Pat) {
		b.WriteString(" { prefix: ")
		list(prefix)
		b.WriteString(", slice: ")
		opt(sl)
		b.WriteString(", suffix: ")
		list(suffix)
		b.WriteString(" }")
	}
	switch k := pt.Kind.(type) {
	case *PatMissing:
		b.WriteString("Missing")
	case *PatWild:
		b.WriteString("Wild")
	case *PatNever:
		b.WriteString("Never")
	case *PatError:
		b.WriteString("Error(ErrorGuaranteed)")
	case *PatBinding:
		b.WriteString("Binding { name: " + StrDebug(k.Name) + ", mode: " + bindingModeDebug(k.Mode) +
			", var: " + p.localVar(k.Var) + ", ty: " + p.ty(k.Ty) + ", subpattern: ")
		opt(k.Subpattern)
		b.WriteString(", is_primary: " + strconv.FormatBool(k.IsPrimary) + ", is_shorthand: " + strconv.FormatBool(k.IsShorthand) + " }")
	case *PatVariant:
		// AdtDef Debug is its untrimmed path.
		b.WriteString("Variant { adt_def: " + ty.PrintDefPath(p.cfg.Env, k.AdtDef.Did, ty.GenericArgs{}) +
			", args: " + p.args(k.Args) + ", variant_index: " + strconv.Itoa(k.VariantIndex) + ", subpatterns: ")
		fields(k.Subpatterns)
		b.WriteString(" }")
	case *PatLeaf:
		b.WriteString("Leaf { subpatterns: ")
		fields(k.Subpatterns)
		b.WriteString(" }")
	case *PatDeref:
		b.WriteString("Deref { pin: " + pinDebug(k.Pin) + ", subpattern: ")
		p.writePatDebug(b, k.Subpattern)
		b.WriteString(" }")
	case *PatDerefPattern:
		b.WriteString("DerefPattern { subpattern: ")
		p.writePatDebug(b, k.Subpattern)
		borrow := "Box"
		if k.Borrow.Kind == ty.DerefPatBorrow {
			borrow = "Borrow(" + mutDebug(k.Borrow.Mutbl) + ")"
		}
		b.WriteString(", borrow: " + borrow + " }")
	case *PatConstant:
		b.WriteString("Constant { value: " + p.konst(k.Value) + " }")
	case *PatRange:
		b.WriteString("Range(PatRange { lo: " + p.boundary(k.Lo) + ", hi: " + p.boundary(k.Hi) +
			", end: " + rangeEndDebug(k.End) + ", ty: " + p.ty(k.Ty) + " })")
	case *PatSlice:
		b.WriteString("Slice")
		slice(k.Prefix, k.Slice, k.Suffix)
	case *PatArray:
		b.WriteString("Array")
		slice(k.Prefix, k.Slice, k.Suffix)
	case *PatOr:
		b.WriteString("Or { pats: ")
		list(k.Pats)
		b.WriteString(" }")
	case *PatGuard:
		b.WriteString("Guard { subpattern: ")
		p.writePatDebug(b, k.Subpattern)
		b.WriteString(", condition: e" + strconv.Itoa(int(k.Condition)) + " }")
	default:
		base.Bugf("thir: unexpected pattern kind %T", pt.Kind)
	}
	b.WriteString(" }")
}

func (p *printer) patList(label string, pats []Pat, d int) {
	p.line(d, "%s: [", label)
	for i := range pats {
		p.pat(&pats[i], d+1)
	}
	p.line(d, "]")
}

func (p *printer) fieldPats(pats []FieldPat, d int) {
	for i := range pats {
		p.pat(&pats[i].Pattern, d)
	}
}

func (p *printer) patKind(kind PatKind, d int) {
	p.line(d, "kind: PatKind {")
	switch k := kind.(type) {
	case *PatMissing:
		p.line(d+1, "Missing")
	case *PatWild:
		p.line(d+1, "Wild")
	case *PatNever:
		p.line(d+1, "Never")
	case *PatBinding:
		p.line(d+1, "Binding {")
		p.line(d+2, "name: %q", k.Name)
		p.line(d+2, "mode: %s", bindingModeDebug(k.Mode))
		p.line(d+2, "var: %s", p.localVar(k.Var))
		p.line(d+2, "ty: %s", p.ty(k.Ty))
		p.line(d+2, "is_primary: %t", k.IsPrimary)
		p.line(d+2, "is_shorthand: %t", k.IsShorthand)
		if k.Subpattern != nil {
			p.line(d+2, "subpattern: Some( ")
			p.pat(k.Subpattern, d+3)
			p.line(d+2, ")")
		} else {
			p.line(d+2, "subpattern: None")
		}
		p.line(d+1, "}")
	case *PatVariant:
		p.line(d+1, "Variant {")
		p.line(d+2, "adt_def: ")
		p.adtDef(k.AdtDef, d+3)
		p.line(d+2, "args: %s", p.args(k.Args))
		p.line(d+2, "variant_index: %d", k.VariantIndex)
		if len(k.Subpatterns) > 0 {
			p.line(d+2, "subpatterns: [")
			p.fieldPats(k.Subpatterns, d+3)
			p.line(d+2, "]")
		} else {
			p.line(d+2, "subpatterns: []")
		}
		p.line(d+1, "}")
	case *PatLeaf:
		p.line(d+1, "Leaf { ")
		p.line(d+2, "subpatterns: [")
		p.fieldPats(k.Subpatterns, d+3)
		p.line(d+2, "]")
		p.line(d+1, "}")
	case *PatDeref:
		p.line(d+1, "Deref { ")
		p.line(d+2, "pin: %s", pinDebug(k.Pin))
		p.line(d+2, "subpattern:")
		p.pat(k.Subpattern, d+2)
		p.line(d+1, "}")
	case *PatDerefPattern:
		p.line(d+1, "DerefPattern { ")
		p.line(d+2, "subpattern:")
		p.pat(k.Subpattern, d+2)
		p.line(d+1, "}")
	case *PatConstant:
		p.line(d+1, "Constant {")
		p.line(d+2, "value: %s", p.konst(k.Value))
		p.line(d+1, "}")
	case *PatRange:
		p.line(d+1, "Range ( PatRange { lo: %s, hi: %s, end: %s, ty: %s } )",
			p.boundary(k.Lo), p.boundary(k.Hi), rangeEndDebug(k.End), p.ty(k.Ty))
	case *PatSlice:
		p.line(d+1, "Slice {")
		p.slicePats(k.Prefix, k.Slice, k.Suffix, d+2)
		p.line(d+1, "}")
	case *PatArray:
		p.line(d+1, "Array {")
		p.slicePats(k.Prefix, k.Slice, k.Suffix, d+2)
		p.line(d+1, "}")
	case *PatOr:
		p.line(d+1, "Or {")
		p.patList("pats", k.Pats, d+2)
		p.line(d+1, "}")
	case *PatGuard:
		p.line(d+1, "Guard pattern: {")
		p.line(d+2, "subpattern: ")
		p.pat(k.Subpattern, d+3)
		p.line(d+2, "guard: ")
		p.expr(k.Condition, d+3)
		p.line(d+1, "}")
	case *PatError:
		p.line(d+1, "Error")
	default:
		base.Bugf("thir: unexpected pattern kind %T", kind)
	}
	p.line(d, "}")
}

func (p *printer) slicePats(prefix []Pat, slice *Pat, suffix []Pat, d int) {
	p.patList("prefix", prefix, d)
	if slice != nil {
		p.line(d, "slice: ")
		p.pat(slice, d+1)
	}
	p.patList("suffix", suffix, d)
}

func (p *printer) boundary(b PatRangeBoundary) string {
	switch b.Kind {
	case BoundaryNegInfinity:
		return "NegInfinity"
	case BoundaryPosInfinity:
		return "PosInfinity"
	}
	// PatRangeBoundary's derived Debug prints the bare value tree.
	return "Finite(" + ValTreeDebug(p.cfg.Env, p.cfg.Def, b.Value) + ")"
}

func (p *printer) closureExpr(c *ClosureExpr, d int) {
	p.line(d, "ClosureExpr {")
	p.line(d+1, "closure_id: %s", p.def(c.ClosureId))
	p.line(d+1, "args: %s", p.upvarArgs(c.Args))
	if len(c.Upvars) > 0 {
		p.line(d+1, "upvars: [")
		for _, u := range c.Upvars {
			p.expr(u, d+2)
			p.line(d+1, ",")
		}
		p.line(d+1, "]")
	} else {
		p.line(d+1, "upvars: []")
	}
	if c.HasMovability {
		p.line(d+1, "movability: Some(%s)", movabilityDebug(c.Movability))
	} else {
		p.line(d+1, "movability: None")
	}
	// Fake reads are borrowck-only and not modelled.
	p.line(d+1, "fake_reads: []")
	p.line(d, "}")
}

func (p *printer) inlineAsm(a *InlineAsmExpr, d int) {
	p.line(d, "InlineAsmExpr {")
	p.line(d+1, "asm_macro: %s", [...]string{"Asm", "GlobalAsm", "NakedAsm"}[a.AsmMacro])
	p.line(d+1, "template: [")
	for _, piece := range a.Template {
		if piece.IsPlaceholder {
			mod := "None"
			if piece.Modifier != 0 {
				mod = fmt.Sprintf("Some(%q)", piece.Modifier)
			}
			p.line(d+2, "Placeholder { operand_idx: %d, modifier: %s, span: %s }", piece.OperandIdx, mod, p.span(piece.Span))
		} else {
			p.line(d+2, "String(%q)", piece.String)
		}
	}
	p.line(d+1, "]")
	p.line(d+1, "operands: [")
	for _, op := range a.Operands {
		p.asmOperand(op, d+2)
	}
	p.line(d+1, "]")
	p.line(d+1, "options: %s", asmOptionsDebug(a.Options))
	spans := make([]string, len(a.LineSpans))
	for i, s := range a.LineSpans {
		spans[i] = p.span(s)
	}
	p.line(d+1, "line_spans: [%s]", strings.Join(spans, ", "))
	p.line(d, "}")
}

func (p *printer) asmOperand(op InlineAsmOperand, d int) {
	switch o := op.(type) {
	case *AsmIn:
		p.line(d, "InlineAsmOperand::In {")
		p.line(d+1, "reg: %s", regDebug(o.Reg))
		p.line(d+1, "expr: ")
		p.expr(o.Expr, d+2)
		p.line(d+1, "}")
	case *AsmOut:
		p.line(d, "InlineAsmOperand::Out {")
		p.line(d+1, "reg: %s", regDebug(o.Reg))
		p.line(d+1, "late: %t", o.Late)
		if o.HasExpr {
			p.line(d+1, "place: Some( ")
			p.expr(o.Expr, d+2)
			p.line(d+1, ")")
		} else {
			p.line(d+1, "place: None")
		}
		p.line(d+1, "}")
	case *AsmInOut:
		p.line(d, "InlineAsmOperand::InOut {")
		p.line(d+1, "reg: %s", regDebug(o.Reg))
		p.line(d+1, "late: %t", o.Late)
		p.line(d+1, "expr: ")
		p.expr(o.Expr, d+2)
		p.line(d+1, "}")
	case *AsmSplitInOut:
		p.line(d, "InlineAsmOperand::SplitInOut {")
		p.line(d+1, "reg: %s", regDebug(o.Reg))
		p.line(d+1, "late: %t", o.Late)
		p.line(d+1, "in_expr: ")
		p.expr(o.InExpr, d+2)
		if o.HasOut {
			p.line(d+1, "out_expr: Some( ")
			p.expr(o.OutExpr, d+2)
			p.line(d+1, ")")
		} else {
			p.line(d+1, "out_expr: None")
		}
		p.line(d+1, "}")
	case *AsmConst:
		p.line(d, "InlineAsmOperand::Const {")
		p.line(d+1, "value: Unevaluated(%s, %s, %s)", p.def(o.Def), p.args(o.Args), p.ty(o.Ty))
		p.line(d+1, "span: %s", p.span(o.Span))
		p.line(d+1, "}")
	case *AsmSymFn:
		p.line(d, "InlineAsmOperand::SymFn {")
		p.line(d+1, "value: ")
		p.expr(o.Value, d+2)
		p.line(d+1, "}")
	case *AsmSymStatic:
		p.line(d, "InlineAsmOperand::SymStatic {")
		p.line(d+1, "def_id: %s", p.def(o.DefId))
		p.line(d+1, "}")
	case *AsmLabel:
		p.line(d, "InlineAsmOperand::Block {")
		p.line(d+1, "block:")
		p.block(o.Block, d+2)
		p.line(d+1, "}")
	default:
		base.Bugf("thir: unexpected asm operand %T", op)
	}
}

// ---- Debug renderings of leaf values ----

var binOpDebugNames = [...]string{"Add", "Sub", "Mul", "Div", "Rem", "And", "Or", "BitXor", "BitAnd",
	"BitOr", "Shl", "Shr", "Eq", "Lt", "Le", "Ne", "Ge", "Gt"}

func binOpDebug(k hir.BinOpKind) string { return binOpDebugNames[k] }

// assignOpDebug is rustc's Debug of AssignOpKind (`AddAssign`).
func assignOpDebug(k hir.AssignOpKind) string { return binOpDebugNames[k.BinOp()] + "Assign" }

func unOpDebug(o hir.UnOp) string { return [...]string{"Deref", "Not", "Neg"}[o] }

func mutDebug(m ty.Mutability) string {
	if m == ty.Mut {
		return "Mut"
	}
	return "Not"
}

func hirMutDebug(m hir.Mutability) string {
	if m == hir.Mut {
		return "Mut"
	}
	return "Not"
}

func pinDebug(p hir.Pinnedness) string {
	if p == hir.Pinned {
		return "Pinned"
	}
	return "Not"
}

func bindingModeDebug(m hir.BindingMode) string {
	r := "No"
	if m.ByRef.Yes {
		r = "Yes(" + pinDebug(m.ByRef.Pinned) + ", " + hirMutDebug(m.ByRef.Mutability) + ")"
	}
	return "BindingMode(" + r + ", " + hirMutDebug(m.Mut) + ")"
}

func selfKindDebug(k hir.ImplicitSelfKind) string {
	if k == hir.ImplicitSelfNone {
		return "None"
	}
	return "Some(" + [...]string{"", "Imm", "Mut", "RefImm", "RefMut"}[k] + ")"
}

func (p *printer) matchSourceDebug(m hir.MatchSource) string {
	switch m.Kind {
	case hir.MatchTryDesugar:
		return "TryDesugar(" + p.hirId(m.TryDesugarId) + ")"
	}
	return [...]string{"Normal", "Postfix", "ForLoopDesugar", "TryDesugar", "AwaitDesugar", "FormatArgs"}[m.Kind]
}

func movabilityDebug(m ty.Movability) string {
	if m == ty.Static {
		return "Static"
	}
	return "Movable"
}

func rangeEndDebug(e hir.RangeEnd) string {
	if e == hir.RangeIncluded {
		return "Included"
	}
	return "Excluded"
}

func regDebug(r hir.InlineAsmRegOrRegClass) string {
	if r.IsClass {
		return "RegClass(" + r.Name + ")"
	}
	return "Reg(" + strconv.Quote(r.Name) + ")"
}

func asmOptionsDebug(o hir.InlineAsmOptions) string {
	names := [...]string{"PURE", "NOMEM", "READONLY", "PRESERVES_FLAGS", "NORETURN", "NOSTACK", "ATT_SYNTAX", "RAW", "MAY_UNWIND"}
	var set []string
	for i, n := range names {
		if o&(1<<i) != 0 {
			set = append(set, n)
		}
	}
	if len(set) == 0 {
		return "InlineAsmOptions(0x0)"
	}
	return "InlineAsmOptions(" + strings.Join(set, " | ") + ")"
}

// litKindDebug renders a literal like rustc's Debug of ast::LitKind.
func litKindDebug(l *hir.Lit) string {
	style := func(st hir.StrStyle) string {
		if st.Raw {
			return "Raw(" + strconv.Itoa(int(st.Hashes)) + ")"
		}
		return "Cooked"
	}
	bytes := func(s string) string {
		parts := make([]string, len(s))
		for i := range len(s) {
			parts[i] = strconv.Itoa(int(s[i]))
		}
		return "[" + strings.Join(parts, ", ") + "]"
	}
	switch l.Kind {
	case hir.LitStr:
		return "Str(" + StrDebug(l.Str) + ", " + style(l.Style) + ")"
	case hir.LitByteStr:
		return "ByteStr(" + bytes(l.Str) + ", " + style(l.Style) + ")"
	case hir.LitCStr:
		return "CStr(" + bytes(l.Str) + ", " + style(l.Style) + ")"
	case hir.LitByte:
		return "Byte(" + strconv.Itoa(int(l.Byte)) + ")"
	case hir.LitChar:
		return "Char(" + CharDebug(l.Char) + ")"
	case hir.LitInt:
		suffix := "Unsuffixed"
		switch l.IntType.Kind {
		case hir.LitIntSigned:
			suffix = "Signed(" + l.IntType.Int.NameStr() + ")"
		case hir.LitIntUnsigned:
			suffix = "Unsigned(" + l.IntType.Uint.NameStr() + ")"
		}
		return "Int(Pu128(" + l.Int.String() + "), " + suffix + ")"
	case hir.LitFloat:
		suffix := "Unsuffixed"
		if l.FloatType.Suffixed {
			suffix = "Suffixed(" + l.FloatType.Ty.NameStr() + ")"
		}
		return "Float(" + StrDebug(l.Str) + ", " + suffix + ")"
	case hir.LitBool:
		return "Bool(" + strconv.FormatBool(l.Bool) + ")"
	}
	return "Err"
}

// StrDebug quotes s like Rust's `impl Debug for str`.
func StrDebug(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, c := range s {
		writeEscapeDebug(&b, c, '"')
	}
	b.WriteByte('"')
	return b.String()
}

// CharDebug quotes c like Rust's `impl Debug for char`.
func CharDebug(c rune) string {
	var b strings.Builder
	b.WriteByte('\'')
	writeEscapeDebug(&b, c, '\'')
	b.WriteByte('\'')
	return b.String()
}

// writeEscapeDebug is Rust's char::escape_debug_ext with only quote escaped
// among the quotes. A character is `\u{..}`-escaped when core escapes it:
// control, private use, whitespace, grapheme extender (above U+02FF),
// default ignorable, format control or unassigned; Go's unicode tables
// stand in for core's.
func writeEscapeDebug(b *strings.Builder, c rune, quote rune) {
	switch c {
	case 0:
		b.WriteString(`\0`)
	case '\t':
		b.WriteString(`\t`)
	case '\r':
		b.WriteString(`\r`)
	case '\n':
		b.WriteString(`\n`)
	case '\\':
		b.WriteString(`\\`)
	case quote:
		b.WriteByte('\\')
		b.WriteRune(c)
	default:
		if needsUnicodeEscape(c) {
			b.WriteString(`\u{`)
			b.WriteString(strconv.FormatInt(int64(c), 16))
			b.WriteByte('}')
			return
		}
		b.WriteRune(c)
	}
}

func needsUnicodeEscape(c rune) bool {
	switch {
	case c >= 0x20 && c <= 0x7e, c == 0xff9e, c == 0xff9f:
		return false
	case unicode.In(c, unicode.Cc, unicode.Co, unicode.Cf, unicode.White_Space,
		unicode.Other_Default_Ignorable_Code_Point, unicode.Variation_Selector):
		return true
	case c > 0x2ff && unicode.In(c, unicode.Mn, unicode.Me, unicode.Other_Grapheme_Extend):
		return true
	}
	return !unicode.In(c, unicode.L, unicode.M, unicode.N, unicode.P, unicode.S, unicode.Z, unicode.C)
}

func scalarDebug(s ty.ScalarInt) string {
	if s.Size() == 0 {
		return "<ZST>"
	}
	h := s.Data().Big().Text(16)
	if pad := int(s.Size())*2 - len(h); pad > 0 {
		h = strings.Repeat("0", pad) + h
	}
	return "0x" + h
}
