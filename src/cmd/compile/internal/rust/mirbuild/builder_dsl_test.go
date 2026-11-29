package mirbuild_test

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/syntax"
	"cmd/compile/internal/rust/thir"
	"cmd/compile/internal/rust/ty"
	"maps"
	"slices"
)

// The body DSL: tests describe a body as a HIR-shaped tree (as rustc's AST
// lowering produces it, desugarings included) whose nodes carry their
// type-checked types and adjustments. Body.finish then
//
//   - numbers the nodes (ItemLocalIds) and builds a minimal fake HIR owner
//     (node table, bodies, local defs) for the queries MIR building makes
//     about HIR (body lookup, scope spans);
//   - computes the region scope tree with a port of
//     thirbuild/region.go (rustc_hir_analysis/src/check/region.rs) over
//     the tree, so tests never write scopes by hand;
//   - lowers the tree to THIR the way thirbuild/cx.go, expr.go and
//     pattern.go do (rustc_mir_build/src/thir/cx): every HIR expression is
//     wrapped in an ExprScope, adjustments are applied inside it, method
//     callees get no scope, captured places are lowered at the closure;
//   - records closure captures in the typeck results and registers
//     everything with the env's fake providers.

// ek is the kind of an Expr.
type ek uint8

const (
	eLit ek = iota
	eVar
	eFnItem
	eConst
	eCall
	eMethodCall
	eBinary
	eUnary
	eAddrOf
	eRawAddrOf
	eAssign
	eAssignOp
	eField
	eIndex
	eBlock
	eIf
	eLoop
	eMatch
	eLet
	eBreak
	eContinue
	eReturn
	eTuple
	eArray
	eRepeat
	eStruct
	eCtorCall
	eUnitCtor
	eCast
	eDropTemps
	eClosure
	eYield
	eByUse

	// Adjustments: not HIR nodes; applied to the HIR expression they wrap.
	aNeverToAny
	aDeref
	aBorrow
	aPointer
)

func (k ek) isAdjustment() bool { return k >= aNeverToAny }

// Expr is a HIR expression (or an adjustment of one) with its type.
type Expr struct {
	kind ek
	ty   *ty.Ty
	subs []*Expr // operands, in HIR order

	blk     *Block // eBlock, eLoop
	arms    []*Arm
	pat     *Pat // eLet
	v       *Var
	bin     hir.BinOpKind
	un      hir.UnOp
	aop     hir.AssignOpKind
	mutbl   ty.Mutability
	bk      thir.BorrowKind // aBorrow
	lit     hir.Lit
	neg     bool
	adt     *ty.AdtDef
	vidx    int
	fields  []int // eStruct field indices (parallel to subs), eField index
	fru     []*ty.Ty
	args    ty.GenericArgs
	def     base.DefId
	label   *Label // eBreak, eContinue
	clo     *Closure
	count   *ty.Const
	pc      ty.PointerCoercion
	source  hir.MatchSource
	hasElse bool
	// loopMatch marks a `#[loop_match]` loop (eLoop), constCont a
	// `#[const_continue]` break (eBreak).
	loopMatch bool
	constCont bool
	attrs     []*syntax.Attribute

	id hir.ItemLocalId
	h  *hir.Expr
}

// Label is the target of break and continue: a loop or a labeled block.
// Create it with Body.label before the loop or block that declares it.
type Label struct {
	loop  *Expr
	block *Block
}

func (l *Label) id() hir.ItemLocalId {
	if l.loop != nil {
		return l.loop.id
	}
	if l.block != nil {
		return l.block.id
	}
	base.Bugf("test: label without target")
	return 0
}

// Block is a block; the type is the tail's (or unit) unless overridden.
type Block struct {
	stmts    []*Stmt
	tail     *Expr
	ty       *ty.Ty
	targeted bool
	id       hir.ItemLocalId
	h        *hir.Block
}

// Stmt is a `let` (pat, init, els) or an expression statement (expr).
type Stmt struct {
	isLet bool
	pat   *Pat
	init  *Expr
	els   *Block
	expr  *Expr
	attrs []*syntax.Attribute
	id    hir.ItemLocalId
	letId hir.ItemLocalId
	h     *hir.Stmt
}

// Arm is a match arm.
type Arm struct {
	pat   *Pat
	guard *Expr
	body  *Expr
	id    hir.ItemLocalId
}

// pk is the kind of a Pat.
type pk uint8

const (
	pWild pk = iota
	pBind
	pVariant
	pLeaf
	pDeref
	pConst
	pRange
	pSlice
	pArray
	pOr
)

// Pat is a pattern with its type (the type of the matched place).
type Pat struct {
	kind     pk
	ty       *ty.Ty
	v        *Var
	sub      *Pat
	fps      []fieldPat
	adt      *ty.AdtDef
	vidx     int
	val      *ty.Const
	lo, hi   thir.PatRangeBoundary
	end      hir.RangeEnd
	prefix   []*Pat
	slice    *Pat
	suffix   []*Pat
	alts     []*Pat
	implicit bool // pDeref inserted by match ergonomics (no HIR node)

	id hir.ItemLocalId
	h  *hir.Pat
}

type fieldPat struct {
	field int
	p     *Pat
}

// Var is a local variable: its binding name, binding mode, and type (a
// reference for `ref` bindings).
type Var struct {
	name    string
	ty      *ty.Ty
	mode    hir.BindingMode
	body    *Body
	primary *Pat
}

func (v *Var) hirId() hir.HirId {
	if v.primary == nil {
		base.Bugf("test: variable %s is never bound", v.name)
	}
	return hir.HirId{Owner: v.body.root.def, Local: v.primary.id}
}

// Param is a fn or closure parameter.
type Param struct {
	pat   *Pat
	ty    *ty.Ty
	attrs []*syntax.Attribute
	id    hir.ItemLocalId
	h     *hir.Param
}

// Capture is a place captured by a closure: a variable and field
// projections, captured by value or by reference.
type Capture struct {
	v      *Var
	fields []int
	kind   ty.UpvarCapture
}

// Closure is a closure or coroutine; its body is a nested Body.
type Closure struct {
	body      *Body
	def       base.DefId
	ty        *ty.Ty
	caps      []Capture
	kind      ty.ClosureKind
	coroutine bool
	expr      *Expr
}

// Body is the body of a fn or closure under construction.
type Body struct {
	e      *env
	def    base.DefId
	root   *Body // the typeck root's body (itself for fns)
	params []*Param
	value  *Expr
	output *ty.Ty
	clo    *Closure

	// Root only: the fake HIR owner being built.
	nodes     []hir.ParentedNode
	attrMap   map[hir.ItemLocalId][]*syntax.Attribute
	bodies    map[hir.ItemLocalId]*hir.Body
	localDefs map[base.DefId]hir.ItemLocalId
	closures  []*Closure
}

// ---- bodies ----

// fn declares a local fn with return type output and starts its body.
func (e *env) fn(name string, output *ty.Ty) *Body {
	d := e.def(e.local, ty.DPValueNs, name, base.DefFn)
	f := &Body{e: e, def: d, output: output}
	f.root = f
	return f
}

// param adds a by-value parameter binding and returns its variable.
func (f *Body) param(name string, t *ty.Ty) *Var {
	v := f.newVar(name, t, hir.BindingNone)
	f.paramPat(bind(v), t)
	return v
}

// paramMut adds a `mut` parameter binding.
func (f *Body) paramMut(name string, t *ty.Ty) *Var {
	v := f.newVar(name, t, hir.BindingMut)
	f.paramPat(bind(v), t)
	return v
}

// paramPat adds a parameter with an arbitrary pattern.
func (f *Body) paramPat(p *Pat, t *ty.Ty) {
	f.params = append(f.params, &Param{pat: p, ty: t})
}

// paramAttr gives the last parameter the outer attributes src (e.g.
// `#[allow(unused_variables)]`).
func (f *Body) paramAttr(src string) {
	p := f.params[len(f.params)-1]
	p.attrs = append(p.attrs, parseAttrs(src)...)
}

// attr gives expression x the outer attributes src; adjustments pass them
// to the HIR expression.
func (x *Expr) attr(src string) *Expr {
	h := hirOf(x)
	h.attrs = append(h.attrs, parseAttrs(src)...)
	return x
}

// attr gives statement s the outer attributes src. As rustc aliases them,
// a `let` has them on its statement and LetStmt nodes, an expression
// statement on the statement and the expression.
func (s *Stmt) attr(src string) *Stmt {
	a := parseAttrs(src)
	s.attrs = append(s.attrs, a...)
	if !s.isLet {
		h := hirOf(s.expr)
		h.attrs = append(h.attrs, a...)
	}
	return s
}

// parseAttrs parses outer attributes with the real parser.
func parseAttrs(src string) []*syntax.Attribute {
	ts, err := syntax.Lex(src, 1, syntax.LexOptions{Edition: base.Edition2024, Strip: syntax.StripNothing})
	if err != nil {
		base.Bugf("test: lex %q: %v", src, err)
	}
	sess := syntax.NewParseSess(nil)
	sess.DefaultEdition = base.Edition2024
	p := syntax.NewParser(sess, ts)
	attrs, err := p.ParseOuterAttributes()
	if err != nil || p.Token().Kind != syntax.TokEOF {
		base.Bugf("test: parse attributes %q: %v", src, err)
	}
	return attrs
}

func (f *Body) newVar(name string, t *ty.Ty, mode hir.BindingMode) *Var {
	return &Var{name: name, ty: t, mode: mode, body: f}
}

// local declares a variable of this body (bind it with bind).
func (f *Body) local(name string, t *ty.Ty) *Var { return f.newVar(name, t, hir.BindingNone) }

// localMut declares a `mut` variable.
func (f *Body) localMut(name string, t *ty.Ty) *Var { return f.newVar(name, t, hir.BindingMut) }

// localRef declares a `ref` binding of a place of type t (the variable
// has type &t).
func (f *Body) localRef(name string, t *ty.Ty) *Var {
	return f.newVar(name, ty.NewImmRef(t), hir.BindingRef)
}

// closure starts a closure of the given kind returning output, capturing
// caps in order, nested in body f.
func (f *Body) closure(kind ty.ClosureKind, output *ty.Ty, caps ...Capture) *Closure {
	e := f.e
	def := e.tcx.CreateDef(f.def, ty.DefPathData{Kind: ty.DPClosure}, middle.DefData{Kind: base.DefClosure, Span: e.sp})
	c := &Closure{def: def, caps: caps, kind: kind}
	c.body = &Body{e: e, def: def, root: f.root, output: output, clo: c}
	sig := ty.NewFnSig([]*ty.Ty{ty.NewTup()}, output, false, ty.Safe, ty.AbiRustCall)
	kindTy := []*ty.Ty{T.I8, T.I16, T.I32}[kind]
	c.ty = ty.NewClosure(def, ty.NewClosureArgs(e.identityArgs(f.root.def), kindTy, ty.NewFnPtr(sig), ty.NewTup(e.captureTys(caps)...)).Args)
	e.typeOf[def] = c.ty
	f.root.closures = append(f.root.closures, c)
	return c
}

// coroutine starts a `#[coroutine]` closure yielding yield and returning
// output (resume type `()`).
func (f *Body) coroutine(yield, output *ty.Ty, caps ...Capture) *Closure {
	e := f.e
	def := e.tcx.CreateDef(f.def, ty.DefPathData{Kind: ty.DPClosure}, middle.DefData{Kind: base.DefClosure, Span: e.sp})
	c := &Closure{def: def, caps: caps, coroutine: true, kind: ty.ClosureFnOnce}
	c.body = &Body{e: e, def: def, root: f.root, output: output, clo: c}
	c.ty = ty.NewCoroutine(def, ty.NewCoroutineArgs(e.identityArgs(f.root.def), T.Unit, T.Unit, yield, output, ty.NewTup(e.captureTys(caps)...)).Args)
	e.typeOf[def] = c.ty
	e.coroKinds[def] = ty.CoroutineKind{Tag: ty.PlainCoroutine, Movability: ty.Movable}
	f.root.closures = append(f.root.closures, c)
	return c
}

// set sets the closure's body expression.
func (c *Closure) set(value *Expr) { c.body.value = value }

func (e *env) captureTys(caps []Capture) []*ty.Ty {
	out := make([]*ty.Ty, len(caps))
	for i, c := range caps {
		t := e.placeTy(c)
		if c.kind.Kind == ty.CaptureByRef {
			t = ty.NewRef(t, c.kind.Borrow.ToMutblLossy())
		}
		out[i] = t
	}
	return out
}

// capRef, capMut and capMove capture v (projected through fields) by
// shared reference, mutable reference and value.
func capRef(v *Var, fields ...int) Capture {
	return Capture{v: v, fields: fields, kind: ty.ByRefCapture(ty.BorrowImmutable)}
}

func capMut(v *Var, fields ...int) Capture {
	return Capture{v: v, fields: fields, kind: ty.ByRefCapture(ty.BorrowMutable)}
}

func capMove(v *Var, fields ...int) Capture {
	return Capture{v: v, fields: fields, kind: ty.UpvarCapture{Kind: ty.CaptureByValue}}
}

// placeTy is the type of the captured place.
func (e *env) placeTy(c Capture) *ty.Ty {
	t := c.v.ty
	for _, f := range c.fields {
		t = e.fieldTy(t, f)
	}
	return t
}

// fieldTy is the type of field i of a tuple or struct type.
func (e *env) fieldTy(t *ty.Ty, i int) *ty.Ty {
	switch t.Kind() {
	case ty.Tuple:
		return t.TupleFields().Slice()[i]
	case ty.Adt:
		return e.variantFieldTy(t, 0, i)
	}
	base.Bugf("test: field %d of %v", i, t)
	return nil
}

// variantFieldTy is the type of field i of variant v of ADT type t.
func (e *env) variantFieldTy(t *ty.Ty, v, i int) *ty.Ty {
	return ty.Instantiate(e.typeOf[t.AdtDef().Variant(v).Fields[i].Did], t.Args())
}

// ---- expressions ----

func (f *Body) x(k ek, t *ty.Ty, subs ...*Expr) *Expr { return &Expr{kind: k, ty: t, subs: subs} }

// lit is an integer literal of type t.
func (f *Body) lit(v int64, t *ty.Ty) *Expr {
	x := f.x(eLit, t)
	if v < 0 {
		x.neg = true
		v = -v
	}
	x.lit = hir.Lit{Kind: hir.LitInt, Int: base.U128From64(uint64(v))}
	return x
}

func (f *Body) boolLit(b bool) *Expr {
	x := f.x(eLit, T.Bool)
	x.lit = hir.Lit{Kind: hir.LitBool, Bool: b}
	return x
}

func (f *Body) charLit(c rune) *Expr {
	x := f.x(eLit, T.Char)
	x.lit = hir.Lit{Kind: hir.LitChar, Char: c}
	return x
}

// floatLit is a float literal written text (negated if neg).
func (f *Body) floatLit(text string, neg bool, t *ty.Ty) *Expr {
	x := f.x(eLit, t)
	x.lit = hir.Lit{Kind: hir.LitFloat, Str: text}
	x.neg = neg
	return x
}

func (f *Body) strLit(s string) *Expr {
	x := f.x(eLit, T.StaticStr)
	x.lit = hir.Lit{Kind: hir.LitStr, Str: s}
	return x
}

// v uses a variable.
func (f *Body) v(v *Var) *Expr {
	x := f.x(eVar, v.ty)
	x.v = v
	return x
}

// fnItem is a path to fn def with generic args.
func (f *Body) fnItem(def base.DefId, args ty.GenericArgs) *Expr {
	x := f.x(eFnItem, ty.NewFnDef(def, args))
	x.def, x.args = def, args
	return x
}

// namedConst is a path to a const item.
func (f *Body) namedConst(def base.DefId) *Expr {
	x := f.x(eConst, f.e.typeOf[def])
	x.def = def
	return x
}

func (f *Body) retTy(def base.DefId, args ty.GenericArgs) *ty.Ty {
	sig := f.e.fnSigs[def]
	if sig == nil {
		base.Bugf("test: no signature for %v", def)
	}
	return ty.Instantiate(sig.Output(), args)
}

// call calls non-generic fn def.
func (f *Body) call(def base.DefId, args ...*Expr) *Expr {
	return f.callG(def, ty.GenericArgs{}, args...)
}

// callG calls fn def with generic arguments gargs.
func (f *Body) callG(def base.DefId, gargs ty.GenericArgs, args ...*Expr) *Expr {
	callee := f.fnItem(def, gargs)
	return f.x(eCall, f.retTy(def, gargs), append([]*Expr{callee}, args...)...)
}

// method is a method call `recv.m(args)` resolved to def with gargs;
// args[0] is the (adjusted) receiver.
func (f *Body) method(def base.DefId, gargs ty.GenericArgs, args ...*Expr) *Expr {
	x := f.x(eMethodCall, f.retTy(def, gargs), args...)
	x.def, x.args = def, gargs
	return x
}

// bin is a binary operator; comparisons and && / || are bool.
func (f *Body) bin(op hir.BinOpKind, l, r *Expr) *Expr {
	t := l.ty
	switch op {
	case hir.BinEq, hir.BinNe, hir.BinLt, hir.BinLe, hir.BinGt, hir.BinGe, hir.BinAnd, hir.BinOr:
		t = T.Bool
	}
	x := f.x(eBinary, t, l, r)
	x.bin = op
	return x
}

func (f *Body) and(l, r *Expr) *Expr { return f.bin(hir.BinAnd, l, r) }
func (f *Body) or(l, r *Expr) *Expr  { return f.bin(hir.BinOr, l, r) }

func (f *Body) un(op hir.UnOp, a *Expr) *Expr {
	t := a.ty
	if op == hir.UnDeref {
		t = a.ty.Elem()
	}
	x := f.x(eUnary, t, a)
	x.un = op
	return x
}

// deref is `*a`.
func (f *Body) deref(a *Expr) *Expr { return f.un(hir.UnDeref, a) }

// ref and refMut are `&a` and `&mut a`.
func (f *Body) ref(a *Expr) *Expr {
	x := f.x(eAddrOf, ty.NewImmRef(a.ty), a)
	x.mutbl = ty.Immut
	return x
}

func (f *Body) refMut(a *Expr) *Expr {
	x := f.x(eAddrOf, ty.NewMutRef(a.ty), a)
	x.mutbl = ty.Mut
	return x
}

// raw is `&raw const a` / `&raw mut a`.
func (f *Body) raw(m ty.Mutability, a *Expr) *Expr {
	x := f.x(eRawAddrOf, ty.NewPtr(a.ty, m), a)
	x.mutbl = m
	return x
}

func (f *Body) assign(l, r *Expr) *Expr { return f.x(eAssign, T.Unit, l, r) }

func (f *Body) assignOp(op hir.AssignOpKind, l, r *Expr) *Expr {
	x := f.x(eAssignOp, T.Unit, l, r)
	x.aop = op
	return x
}

// field is `a.i` on a struct or tuple.
func (f *Body) field(a *Expr, i int) *Expr {
	x := f.x(eField, f.e.fieldTy(a.ty, i), a)
	x.fields = []int{i}
	return x
}

func (f *Body) index(a, i *Expr) *Expr { return f.x(eIndex, a.ty.Elem(), a, i) }

// block makes a block expression from statements (*Stmt) and an optional
// trailing expression (*Expr, last).
func (f *Body) block(items ...any) *Expr {
	b := f.blk(items...)
	x := f.x(eBlock, b.ty)
	x.blk = b
	return x
}

// blk makes a Block (see block).
func (f *Body) blk(items ...any) *Block {
	b := &Block{ty: T.Unit}
	for i, it := range items {
		switch it := it.(type) {
		case *Stmt:
			b.stmts = append(b.stmts, it)
		case *Expr:
			if i != len(items)-1 {
				base.Bugf("test: block tail must be last")
			}
			b.tail = it
			b.ty = it.ty
		default:
			base.Bugf("test: bad block item %T", it)
		}
	}
	return b
}

// typed overrides the type of x (a diverging block has type `!`).
func (x *Expr) typed(t *ty.Ty) *Expr {
	x.ty = t
	if x.blk != nil && x.kind == eBlock {
		x.blk.ty = t
	}
	return x
}

// let_ is `let p = init;` (init may be nil).
func (f *Body) let_(p *Pat, init *Expr) *Stmt { return &Stmt{isLet: true, pat: p, init: init} }

// letElse is `let p = init else els;` (els a block expression).
func (f *Body) letElse(p *Pat, init, els *Expr) *Stmt {
	return &Stmt{isLet: true, pat: p, init: init, els: els.blk}
}

// semi is an expression statement.
func (f *Body) semi(x *Expr) *Stmt { return &Stmt{expr: x} }

// if_ is `if cond then else els` (els nil, a block or an if); its type
// is then's unless typed.
func (f *Body) if_(cond, then, els *Expr) *Expr {
	t := then.ty
	if els == nil {
		t = T.Unit
	}
	x := f.x(eIf, t, cond, then)
	if els != nil {
		x.subs = append(x.subs, els)
		x.hasElse = true
	}
	return x
}

// label returns a fresh break/continue target.
func (f *Body) label() *Label { return &Label{} }

// loop is `loop { items }` targeted by l (may be nil), of type t.
func (f *Body) loop(l *Label, t *ty.Ty, items ...any) *Expr {
	x := f.x(eLoop, t)
	x.blk = f.blk(items...)
	x.blk.ty = T.Unit
	if l != nil {
		l.loop = x
	}
	return x
}

// labeled is the labeled block `'l: { items }` of type t.
func (f *Body) labeled(l *Label, t *ty.Ty, items ...any) *Expr {
	x := f.block(items...)
	x.typed(t)
	x.blk.targeted = true
	l.block = x.blk
	return x
}

// brk is `break` (value may be nil) to l; type `!`.
func (f *Body) brk(l *Label, value *Expr) *Expr {
	x := f.x(eBreak, T.Never)
	if value != nil {
		x.subs = []*Expr{value}
	}
	x.label = l
	return x
}

func (f *Body) cont(l *Label) *Expr {
	x := f.x(eContinue, T.Never)
	x.label = l
	return x
}

func (f *Body) ret(value *Expr) *Expr {
	x := f.x(eReturn, T.Never)
	if value != nil {
		x.subs = []*Expr{value}
	}
	return x
}

// while_ is `'l: while cond { items }` as rustc lowers it:
// `'l: loop { if cond { items } else { break } }` (the loop block's tail is
// the if).
func (f *Body) while_(l *Label, cond *Expr, items ...any) *Expr {
	if l == nil {
		l = f.label()
	}
	// `break` is an expression statement without semicolon, checked
	// against `()`; the else block then diverges and the if coerces it.
	els := f.block(f.semi(f.neverToAny(f.brk(l, nil), T.Unit))).typed(T.Never)
	ifx := f.if_(cond, f.block(items...), f.neverToAny(els, T.Unit))
	return f.loop(l, T.Unit, ifx)
}

// forLoop is `'l: for pat in head { items }` over an iterator type it
// (into_iter is the identity) yielding item, as rustc lowers it:
//
//	DropTemps(match IntoIterator::into_iter(head) {
//	    mut iter => 'l: loop {
//	        match Iterator::next(&mut iter) { None => break, Some(pat) => { items } };
//	    },
//	})
func (f *Body) forLoop(l *Label, pat *Pat, head *Expr, it, item *ty.Ty, items ...any) *Expr {
	e := f.e
	if l == nil {
		l = f.label()
	}
	iter := f.localMut("iter", it)
	opt := e.optionOf(item)
	next := f.callG(e.iterNext, ty.NewArgsFromTys(it), f.reborrowMut(f.refMut(f.v(iter))))
	inner := f.match_(next, T.Unit, hir.MatchSource{Kind: hir.MatchForLoopDesugar},
		f.arm(variant(opt, 0), f.neverToAny(f.brk(l, nil), T.Unit)),
		f.arm(variant(opt, 1, fp(0, pat)), f.block(items...)))
	loop := f.loop(l, T.Unit, f.semi(inner))
	outer := f.match_(f.callG(e.intoIter, ty.NewArgsFromTys(it), head), T.Unit, hir.MatchSource{Kind: hir.MatchForLoopDesugar},
		f.arm(bind(iter), loop))
	return f.x(eDropTemps, T.Unit, outer)
}

// whileLet is `'l: while let pat = init { items }`:
// `'l: loop { if let pat = init { items } else { break } }`.
func (f *Body) whileLet(l *Label, pat *Pat, init *Expr, items ...any) *Expr {
	return f.while_(l, f.letExpr(pat, init), items...)
}

// match_ is a match of type t.
func (f *Body) match_(scrut *Expr, t *ty.Ty, src hir.MatchSource, arms ...*Arm) *Expr {
	x := f.x(eMatch, t, scrut)
	x.arms = arms
	x.source = src
	return x
}

// match is a normal `match`.
func (f *Body) match(scrut *Expr, t *ty.Ty, arms ...*Arm) *Expr {
	return f.match_(scrut, t, hir.MatchSource{}, arms...)
}

func (f *Body) arm(p *Pat, body *Expr) *Arm { return &Arm{pat: p, body: body} }

func (f *Body) armIf(p *Pat, guard, body *Expr) *Arm { return &Arm{pat: p, guard: guard, body: body} }

// letExpr is the `let p = init` of if-let and let chains.
func (f *Body) letExpr(p *Pat, init *Expr) *Expr {
	x := f.x(eLet, T.Bool, init)
	x.pat = p
	return x
}

func (f *Body) tuple(es ...*Expr) *Expr {
	tys := make([]*ty.Ty, len(es))
	for i, x := range es {
		tys[i] = x.ty
	}
	return f.x(eTuple, ty.NewTup(tys...), es...)
}

func (f *Body) unit() *Expr { return f.tuple() }

func (f *Body) array(elem *ty.Ty, es ...*Expr) *Expr {
	return f.x(eArray, ty.NewArrayUsize(elem, uint64(len(es))), es...)
}

func (f *Body) repeat(v *Expr, n uint64) *Expr {
	x := f.x(eRepeat, ty.NewArrayUsize(v.ty, n), v)
	x.count = ty.NewUsizeConst(n)
	return x
}

// fe is a field of a struct expression.
type fe struct {
	field int
	x     *Expr
}

// strct is `Adt::Variant { fields.. }` (base non-nil for `..base`).
func (f *Body) strct(t *ty.Ty, vidx int, fields []fe, base_ *Expr) *Expr {
	x := f.x(eStruct, t)
	x.adt, x.vidx, x.args = t.AdtDef(), vidx, t.Args()
	for _, fl := range fields {
		x.subs = append(x.subs, fl.x)
		x.fields = append(x.fields, fl.field)
	}
	if base_ != nil {
		x.subs = append(x.subs, base_)
		for i := range t.AdtDef().Variant(vidx).Fields {
			x.fru = append(x.fru, f.e.variantFieldTy(t, vidx, i))
		}
	}
	return x
}

// ctor is a call of the tuple constructor of variant vidx of t.
func (f *Body) ctor(t *ty.Ty, vidx int, args ...*Expr) *Expr {
	x := f.x(eCtorCall, t, args...)
	x.adt, x.vidx, x.args = t.AdtDef(), vidx, t.Args()
	return x
}

// unitCtor is the unit struct/variant vidx of t used as a value.
func (f *Body) unitCtor(t *ty.Ty, vidx int) *Expr {
	x := f.x(eUnitCtor, t)
	x.adt, x.vidx, x.args = t.AdtDef(), vidx, t.Args()
	return x
}

func (f *Body) cast(a *Expr, t *ty.Ty) *Expr { return f.x(eCast, t, a) }

// closureExpr is the closure expression of c.
func (f *Body) closureExpr(c *Closure) *Expr {
	x := f.x(eClosure, c.ty)
	x.clo = c
	c.expr = x
	return x
}

// byUse is `a.use`.
func (f *Body) byUse(a *Expr) *Expr { return f.x(eByUse, a.ty, a) }

// loopMatch is `#[loop_match] 'l: loop { state = 'blk: { match state {
// arms } }; }` where state is a place expression of type t (the match
// scrutinee is a second use of it); the loop has type `()`.
func (f *Body) loopMatch(l, blk *Label, state func() *Expr, t *ty.Ty, arms ...*Arm) *Expr {
	m := f.match(state(), t, arms...)
	x := f.loop(l, T.Unit, f.semi(f.assign(state(), f.labeled(blk, t, m))))
	x.loopMatch = true
	return x
}

// constContinue is `#[const_continue] break 'blk value`.
func (f *Body) constContinue(blk *Label, value *Expr) *Expr {
	x := f.brk(blk, value)
	x.constCont = true
	return x
}

// yield_ is `yield v` (resume type `()`).
func (f *Body) yield_(v *Expr) *Expr { return f.x(eYield, T.Unit, v) }

// Adjustments.

// neverToAny coerces a `!` expression to t.
func (f *Body) neverToAny(a *Expr, t *ty.Ty) *Expr { return f.x(aNeverToAny, t, a) }

// autoDeref is a builtin deref adjustment.
func (f *Body) autoDeref(a *Expr) *Expr { return f.x(aDeref, a.ty.Elem(), a) }

// autoRef is an autoref adjustment of kind bk.
func (f *Body) autoRef(a *Expr, bk thir.BorrowKind) *Expr {
	x := f.x(aBorrow, ty.NewRef(a.ty, bk.Mutability()), a)
	x.bk = bk
	return x
}

// reborrowMut is the `&mut *a` reborrow coercion of a `&mut` fn
// argument; argument coercions allow two-phase borrows.
func (f *Body) reborrowMut(a *Expr) *Expr {
	return f.autoRef(f.autoDeref(a), thir.BorrowMutTwoPhase)
}

// unsize is an unsizing pointer coercion to t.
func (f *Body) unsize(a *Expr, t *ty.Ty) *Expr {
	x := f.x(aPointer, t, a)
	x.pc = ty.PointerCoercion{Kind: ty.Unsize}
	return x
}

// ---- patterns ----

// bind binds v (by value or `ref`, per its mode); the first binding of a
// variable is its primary one.
func bind(v *Var) *Pat { return bindSub(v, nil) }

// bindSub is `v @ sub`.
func bindSub(v *Var, sub *Pat) *Pat {
	t := v.ty
	if v.mode.ByRef.Yes {
		t = t.Elem()
	}
	p := &Pat{kind: pBind, ty: t, v: v, sub: sub}
	if v.primary == nil {
		v.primary = p
	}
	return p
}

func wild(t *ty.Ty) *Pat { return &Pat{kind: pWild, ty: t} }

func fp(field int, p *Pat) fieldPat { return fieldPat{field, p} }

// variant matches variant vidx of enum type t.
func variant(t *ty.Ty, vidx int, fps ...fieldPat) *Pat {
	return &Pat{kind: pVariant, ty: t, adt: t.AdtDef(), vidx: vidx, fps: fps}
}

// leaf matches a struct or tuple.
func leaf(t *ty.Ty, fps ...fieldPat) *Pat { return &Pat{kind: pLeaf, ty: t, fps: fps} }

// tuplePat matches a tuple positionally.
func tuplePat(ps ...*Pat) *Pat {
	tys := make([]*ty.Ty, len(ps))
	var fps []fieldPat
	for i, p := range ps {
		tys[i] = p.ty
		fps = append(fps, fp(i, p))
	}
	return leaf(ty.NewTup(tys...), fps...)
}

// derefPat is the match-ergonomics deref of a reference of type t
// (implicit) or an explicit `&p`.
func derefPat(t *ty.Ty, sub *Pat, implicit bool) *Pat {
	return &Pat{kind: pDeref, ty: t, sub: sub, implicit: implicit}
}

// pint matches the integer v of type t.
func pint(v int64, t *ty.Ty) *Pat {
	return &Pat{kind: pConst, ty: t, val: ty.NewValueConst(t, ty.LeafValTree(scalarOf(v, t)))}
}

func pbool(b bool) *Pat {
	return &Pat{kind: pConst, ty: T.Bool, val: ty.NewBoolConst(b)}
}

// pstr matches the string s: `&str` patterns are a deref of a str
// constant.
func pstr(s string) *Pat {
	cs := make([]*ty.Const, len(s))
	for i := range len(s) {
		cs[i] = ty.NewValueConst(T.U8, ty.LeafValTree(ty.NewScalarInt(base.U128From64(uint64(s[i])), 1)))
	}
	inner := &Pat{kind: pConst, ty: T.Str, val: ty.NewValueConst(T.Str, ty.BranchValTree(cs...))}
	return &Pat{kind: pDeref, ty: T.StaticStr, sub: inner, implicit: true}
}

// prange matches lo..hi or lo..=hi of integer type t.
func prange(lo, hi int64, incl bool, t *ty.Ty) *Pat {
	end := hir.RangeExcluded
	if incl {
		end = hir.RangeIncluded
	}
	return &Pat{kind: pRange, ty: t, lo: thir.FiniteBoundary(ty.LeafValTree(scalarOf(lo, t))), hi: thir.FiniteBoundary(ty.LeafValTree(scalarOf(hi, t))), end: end}
}

func por(t *ty.Ty, alts ...*Pat) *Pat { return &Pat{kind: pOr, ty: t, alts: alts} }

// pslice matches a slice of type t: prefix, optional rest, suffix.
func pslice(t *ty.Ty, prefix []*Pat, rest *Pat, suffix []*Pat) *Pat {
	return &Pat{kind: pSlice, ty: t, prefix: prefix, slice: rest, suffix: suffix}
}

func parray(t *ty.Ty, prefix []*Pat, rest *Pat, suffix []*Pat) *Pat {
	return &Pat{kind: pArray, ty: t, prefix: prefix, slice: rest, suffix: suffix}
}

// scalarOf is the scalar of integer v of type t.
func scalarOf(v int64, t *ty.Ty) ty.ScalarInt {
	var bits uint
	switch t.Kind() {
	case ty.Int:
		bits = t.IntTy().BitWidth()
	case ty.Uint:
		bits = t.UintTy().BitWidth()
	default:
		base.Bugf("test: not an integer type %v", t)
	}
	u := base.U128From64(uint64(v))
	if v < 0 {
		u = base.Uint128{Lo: uint64(v), Hi: ^uint64(0)}
	}
	if bits < 128 {
		u = u.And(base.U128From64(1).Shl(bits).Sub(base.U128From64(1)))
	}
	return ty.NewScalarInt(u, uint8(bits/8))
}

// ---- finishing ----

// finish completes fn body f with value (a block expression): it numbers
// the HIR, computes the scope tree, lowers f and its closures to THIR and
// registers the results. It returns f's def.
func (f *Body) finish(value *Expr) base.DefId {
	e := f.e
	if f.root != f {
		base.Bugf("test: finish on a closure body")
	}
	f.value = value
	inputs := make([]*ty.Ty, len(f.params))
	for i, p := range f.params {
		inputs[i] = p.ty
	}
	e.fnSigs[f.def] = ty.NewFnSig(inputs, f.output, false, ty.Safe, ty.AbiRust)
	e.typeOf[f.def] = ty.NewFnDef(f.def, e.identityArgs(f.def))

	// Number the nodes and build the fake HIR owner.
	f.bodies = map[hir.ItemLocalId]*hir.Body{}
	f.attrMap = map[hir.ItemLocalId][]*syntax.Attribute{}
	f.localDefs = map[base.DefId]hir.ItemLocalId{f.def: 0}
	f.nodes = []hir.ParentedNode{{Parent: hir.InvalidLocalId}}
	hb := f.numberBody(f, 0)
	f.nodes[0].Node = &hir.Item{
		OwnerId: f.def,
		Kind: &hir.ItemFn{
			Sig:     hir.FnSig{Decl: &hir.FnDecl{Splatted: -1}, Span: e.sp},
			Ident:   base.Ident{Name: e.tcx.ItemName(f.def), Span: e.sp},
			Body:    hb.Id(),
			HasBody: true,
		},
		Span: e.sp,
	}
	var attrKeys []hir.ItemLocalId
	var attrVals [][]*syntax.Attribute
	for k, v := range f.attrMap {
		attrKeys = append(attrKeys, k)
		attrVals = append(attrVals, v)
	}
	e.owners[f.def] = &hir.OwnerInfo{
		Nodes: hir.NewOwnerNodes(f.def, f.nodes, slices.Collect(maps.Values(f.bodies)), f.localDefs),
		Attrs: hir.NewAttributeMap(attrKeys, attrVals, nil),
	}

	// The region scope tree of the whole typeck root.
	r := &resolver{tree: middle.NewScopeTree(f.hirId(f.value.id))}
	r.resolveBody(f)
	e.trees[f.def] = r.tree

	// THIR of the fn and of every closure.
	e.thirs[f.def] = lowerBody(f)
	tr := ty.NewTypeckResults(f.def)
	for _, c := range f.closures {
		e.thirs[c.def] = lowerBody(c.body)
		if len(c.caps) > 0 {
			l := &ty.RootVariableMinCaptureList{}
			for _, cp := range c.caps {
				root := cp.v.hirId()
				places, _ := l.Get(root)
				l.Set(root, append(places, f.capturedPlace(c, cp)))
			}
			tr.SetClosureMinCaptures(c.def, l)
		}
	}
	tr.Freeze()
	e.typeck[f.def] = tr
	return f.def
}

func (f *Body) hirId(l hir.ItemLocalId) hir.HirId { return hir.HirId{Owner: f.root.def, Local: l} }

// capturedPlace is the typeck record of capture cp of closure c.
func (f *Body) capturedPlace(c *Closure, cp Capture) ty.CapturedPlace {
	place := ty.HirPlace{
		BaseTy: cp.v.ty,
		Base:   ty.HirPlaceBase{Kind: ty.PlaceUpvar, Upvar: ty.NewUpvarId(cp.v.hirId(), c.def)},
	}
	t := cp.v.ty
	for _, fld := range cp.fields {
		t = f.e.fieldTy(t, fld)
		place.Projections = append(place.Projections, ty.HirProjection{Ty: t, Kind: ty.FieldProjection(fld, 0)})
	}
	m := ty.Immut
	if cp.v.mode.Mut == hir.Mut {
		m = ty.Mut
	}
	return ty.CapturedPlace{
		VarIdent:   base.Ident{Name: cp.v.name, Span: f.e.sp},
		Place:      place,
		Info:       ty.CaptureInfo{CaptureKindExprId: hir.InvalidHirId, PathExprId: hir.InvalidHirId, CaptureKind: cp.kind},
		Mutability: m,
	}
}

// ---- numbering and fake HIR ----

func (f *Body) newNode(parent hir.ItemLocalId) hir.ItemLocalId {
	f.nodes = append(f.nodes, hir.ParentedNode{Parent: parent})
	return hir.ItemLocalId(len(f.nodes) - 1)
}

func (f *Body) setNode(id hir.ItemLocalId, n hir.Node) { f.nodes[id].Node = n }

func (f *Body) setAttrs(id hir.ItemLocalId, attrs []*syntax.Attribute) {
	if len(attrs) > 0 {
		f.attrMap[id] = attrs
	}
}

// numberBody numbers body b (of root f), parented to parent, and returns
// its HIR body.
func (f *Body) numberBody(b *Body, parent hir.ItemLocalId) *hir.Body {
	hb := &hir.Body{}
	for _, p := range b.params {
		p.id = f.newNode(parent)
		p.h = &hir.Param{HirId: f.hirId(p.id), Span: f.e.sp, TySpan: f.e.sp}
		f.setNode(p.id, p.h)
		f.setAttrs(p.id, p.attrs)
		p.h.Pat = f.numberPat(p.pat, p.id)
		hb.Params = append(hb.Params, p.h)
	}
	hb.Value = f.numberExpr(b.value, parent)
	f.bodies[b.value.id] = hb
	return hb
}

// hirOf skips adjustments.
func hirOf(x *Expr) *Expr {
	for x.kind.isAdjustment() {
		x = x.subs[0]
	}
	return x
}

func (f *Body) numberExpr(x *Expr, parent hir.ItemLocalId) *hir.Expr {
	if x.kind.isAdjustment() {
		return f.numberExpr(x.subs[0], parent)
	}
	sp := f.e.sp
	x.id = f.newNode(parent)
	x.h = &hir.Expr{HirId: f.hirId(x.id), Span: sp, Kind: &hir.ExprErr{}}
	f.setNode(x.id, x.h)
	f.setAttrs(x.id, x.attrs)
	for _, s := range x.subs {
		f.numberExpr(s, x.id)
	}
	switch x.kind {
	case eBlock:
		x.h.Kind = &hir.ExprBlock{Block: f.numberBlock(x.blk, x.id)}
	case eLoop:
		f.numberBlock(x.blk, x.id)
	case eMatch:
		for _, a := range x.arms {
			a.id = f.newNode(x.id)
			ha := &hir.Arm{HirId: f.hirId(a.id), Span: sp}
			f.setNode(a.id, ha)
			ha.Pat = f.numberPat(a.pat, a.id)
			if a.guard != nil {
				ha.Guard = f.numberExpr(a.guard, a.id)
			}
			ha.Body = f.numberExpr(a.body, a.id)
		}
	case eLet:
		f.numberPat(x.pat, x.id)
	case eClosure:
		c := x.clo
		f.localDefs[c.def] = x.id
		hb := f.numberBody(c.body, x.id)
		x.h.Kind = &hir.Closure{DefId: c.def, FnDecl: &hir.FnDecl{Splatted: -1}, Body: hb.Id(), FnDeclSpan: sp, FnArgSpan: sp}
	}
	return x.h
}

func (f *Body) numberBlock(b *Block, parent hir.ItemLocalId) *hir.Block {
	sp := f.e.sp
	b.id = f.newNode(parent)
	b.h = &hir.Block{HirId: f.hirId(b.id), Span: sp, TargetedByBreak: b.targeted}
	f.setNode(b.id, b.h)
	for _, s := range b.stmts {
		s.id = f.newNode(b.id)
		s.h = &hir.Stmt{HirId: f.hirId(s.id), Span: sp}
		f.setNode(s.id, s.h)
		f.setAttrs(s.id, s.attrs)
		if s.isLet {
			s.letId = f.newNode(s.id)
			f.setAttrs(s.letId, s.attrs)
			l := &hir.LetStmt{HirId: f.hirId(s.letId), Span: sp}
			f.setNode(s.letId, l)
			if s.init != nil {
				l.Init = f.numberExpr(s.init, s.letId)
			}
			l.Pat = f.numberPat(s.pat, s.letId)
			if s.els != nil {
				l.Els = f.numberBlock(s.els, s.letId)
			}
			s.h.Kind = l
		} else {
			s.h.Kind = &hir.StmtSemi{Expr: f.numberExpr(s.expr, s.id)}
		}
		b.h.Stmts = append(b.h.Stmts, s.h)
	}
	if b.tail != nil {
		b.h.Expr = f.numberExpr(b.tail, b.id)
	}
	return b.h
}

// numberPat numbers a pattern; implicit derefs have no node of their own.
func (f *Body) numberPat(p *Pat, parent hir.ItemLocalId) *hir.Pat {
	if p.kind == pDeref && p.implicit {
		return f.numberPat(p.sub, parent)
	}
	p.id = f.newNode(parent)
	p.h = &hir.Pat{HirId: f.hirId(p.id), Span: f.e.sp, Kind: &hir.PatWild{}, DefaultBindingModes: true}
	f.setNode(p.id, p.h)
	if p.kind == pBind {
		p.h.Kind = &hir.PatBinding{Mode: p.v.mode, Ident: base.Ident{Name: p.v.name, Span: f.e.sp}}
	}
	for _, s := range subPats(p) {
		f.numberPat(s, p.id)
	}
	if p.kind == pBind {
		// The primary binding is numbered by now (it comes first).
		p.h.Kind.(*hir.PatBinding).VarHirId = p.v.hirId()
	}
	return p.h
}

func subPats(p *Pat) []*Pat {
	var out []*Pat
	if p.sub != nil {
		out = append(out, p.sub)
	}
	for _, x := range p.fps {
		out = append(out, x.p)
	}
	out = append(out, p.prefix...)
	if p.slice != nil {
		out = append(out, p.slice)
	}
	out = append(out, p.suffix...)
	out = append(out, p.alts...)
	return out
}

// ---- region scope resolution (port of thirbuild/region.go) ----

type optScope struct {
	scope thir.Scope
	ok    bool
}

func some(s thir.Scope) optScope { return optScope{s, true} }

type resolver struct {
	tree      *middle.ScopeTree
	varParent optScope
	parent    optScope
}

type rcx struct{ varParent, parent optScope }

func (r *resolver) save() rcx     { return rcx{r.varParent, r.parent} }
func (r *resolver) restore(c rcx) { r.varParent, r.parent = c.varParent, c.parent }

func (r *resolver) enterScope(child thir.Scope) {
	r.tree.RecordScopeParent(child, r.parent.scope, r.parent.ok)
	r.parent = some(child)
}

func (r *resolver) enterNodeScopeWithDtor(id hir.ItemLocalId, terminating bool) {
	if terminating {
		r.enterScope(thir.MakeScope(id, thir.ScopeDestruction))
	}
	r.enterScope(thir.NodeScope(id))
}

func (r *resolver) recordVarLifetime(id hir.ItemLocalId) {
	if r.varParent.ok {
		r.tree.RecordVarScope(id, r.varParent.scope)
	}
}

// resolveBody is VisitBody for a fn or closure body.
func (r *resolver) resolveBody(b *Body) {
	outer := r.save()
	id := b.value.id
	r.enterScope(thir.MakeScope(id, thir.ScopeCallSite))
	r.enterScope(thir.MakeScope(id, thir.ScopeArguments))
	r.varParent = r.parent
	for _, p := range b.params {
		r.resolvePat(p.pat)
	}
	r.resolveExpr(b.value, true)
	r.restore(outer)
}

func (r *resolver) resolvePat(p *Pat) {
	if p.kind == pBind {
		r.recordVarLifetime(p.id)
	}
	for _, s := range subPats(p) {
		r.resolvePat(s)
	}
}

func (r *resolver) resolveArm(a *Arm) {
	prev := r.save()
	r.enterNodeScopeWithDtor(a.id, true)
	r.varParent = r.parent
	r.resolvePat(a.pat)
	if a.guard != nil {
		r.enterScope(thir.MakeScope(a.id, thir.ScopeMatchGuard))
		r.varParent = r.parent
		r.resolveCond(a.guard)
	}
	r.resolveExpr(a.body, false)
	r.restore(prev)
}

func (r *resolver) resolveStmt(s *Stmt) {
	prevParent := r.parent
	r.enterNodeScopeWithDtor(s.id, true)
	if s.isLet {
		r.resolveLocal(s.pat, s.init)
	} else {
		r.resolveExpr(s.expr, false)
	}
	r.parent = prevParent
}

func (r *resolver) resolveBlock(b *Block, terminating bool) {
	prev := r.save()
	r.enterNodeScopeWithDtor(b.id, terminating)
	r.varParent = r.parent
	for i, s := range b.stmts {
		switch {
		case s.isLet && s.els != nil:
			prevCx := r.save()
			r.enterScope(thir.RemainderScope(b.id, uint32(i)))
			r.varParent = r.parent
			r.resolveStmt(s)
			inner := r.save()
			r.restore(prevCx)
			r.resolveBlock(s.els, true)
			r.restore(inner)
		case s.isLet:
			r.enterScope(thir.RemainderScope(b.id, uint32(i)))
			r.varParent = r.parent
			r.resolveStmt(s)
		default:
			r.resolveStmt(s)
		}
	}
	if b.tail != nil {
		// Edition 2024: the tail expression is a terminating scope.
		r.resolveExpr(b.tail, true)
	}
	r.restore(prev)
}

func isLazy(x *Expr) bool {
	h := hirOf(x)
	return h.kind == eBinary && (h.bin == hir.BinAnd || h.bin == hir.BinOr)
}

func isLetExpr(x *Expr) bool { return hirOf(x).kind == eLet }

func (r *resolver) resolveCond(cond *Expr) {
	r.resolveExpr(cond, !isLetExpr(cond) && !isLazy(cond))
}

func (r *resolver) resolveExpr(x *Expr, terminating bool) {
	h := hirOf(x)
	prev := r.save()
	r.enterNodeScopeWithDtor(h.id, terminating)
	switch h.kind {
	case eBinary:
		if isLazy(h) {
			l, rr := h.subs[0], h.subs[1]
			r.resolveExpr(l, !isLetExpr(l) && !isLazy(l))
			r.resolveExpr(rr, !isLetExpr(rr))
			break
		}
		r.walkExpr(h)
	case eClosure:
		r.resolveBody(h.clo.body)
	case eAssignOp:
		r.resolveExpr(h.subs[1], false)
		r.resolveExpr(h.subs[0], false)
	case eIf:
		exprCx := r.save()
		then := hirOf(h.subs[1])
		r.enterScope(thir.MakeScope(then.id, thir.ScopeIfThenRescope))
		r.varParent = r.parent
		r.resolveCond(h.subs[0])
		r.resolveExpr(h.subs[1], true)
		r.restore(exprCx)
		if h.hasElse {
			r.resolveExpr(h.subs[2], true)
		}
	case eLoop:
		r.resolveBlock(h.blk, true)
	case eDropTemps:
		r.resolveExpr(h.subs[0], true)
	default:
		r.walkExpr(h)
	}
	r.restore(prev)
}

// walkExpr visits the children of h as intravisit's walk_expr.
func (r *resolver) walkExpr(h *Expr) {
	for _, s := range h.subs {
		r.resolveExpr(s, false)
	}
	switch h.kind {
	case eBlock:
		r.resolveBlock(h.blk, false)
	case eMatch:
		for _, a := range h.arms {
			r.resolveArm(a)
		}
	case eLet:
		r.resolvePat(h.pat)
	}
}

// resolveLocal resolves `let pat = init` and records the extended
// temporary scopes of its initializer.
func (r *resolver) resolveLocal(pat *Pat, init *Expr) {
	if init != nil {
		r.recordRvalueScopeIfBorrowExpr(init, r.varParent)
		if pat != nil && isBindingPat(pat) {
			r.recordSubexprExtendedTempScopes(init, r.varParent)
		}
		r.resolveExpr(init, false)
	}
	if pat != nil {
		r.resolvePat(pat)
	}
}

// isBindingPat is the P& grammar: the pattern has an explicit `ref`
// binding (implicit derefs are invisible in HIR, explicit `&p` is not
// P&).
func isBindingPat(p *Pat) bool {
	switch p.kind {
	case pBind:
		return p.v.mode.ByRef.Yes
	case pDeref:
		return p.implicit && isBindingPat(p.sub)
	case pRange, pConst, pWild:
		return false
	}
	for _, s := range subPats(p) {
		if isBindingPat(s) {
			return true
		}
	}
	return false
}

func (r *resolver) recordRvalueScopeIfBorrowExpr(x *Expr, blk optScope) {
	h := hirOf(x)
	switch h.kind {
	case eAddrOf, eRawAddrOf:
		r.recordRvalueScopeIfBorrowExpr(h.subs[0], blk)
		r.recordSubexprExtendedTempScopes(h.subs[0], blk)
	case eStruct, eArray, eTuple, eCtorCall:
		for _, s := range h.subs {
			r.recordRvalueScopeIfBorrowExpr(s, blk)
		}
	case eCast:
		r.recordRvalueScopeIfBorrowExpr(h.subs[0], blk)
	case eBlock:
		if h.blk.tail != nil {
			r.recordRvalueScopeIfBorrowExpr(h.blk.tail, blk)
		}
	case eIf:
		r.recordRvalueScopeIfBorrowExpr(h.subs[1], blk)
		if h.hasElse {
			r.recordRvalueScopeIfBorrowExpr(h.subs[2], blk)
		}
	case eMatch:
		for _, a := range h.arms {
			r.recordRvalueScopeIfBorrowExpr(a.body, blk)
		}
	}
}

func (r *resolver) recordSubexprExtendedTempScopes(x *Expr, lifetime optScope) {
	for {
		h := hirOf(x)
		r.tree.RecordExtendedTempScope(h.id, lifetime.scope, lifetime.ok)
		switch {
		case h.kind == eAddrOf || h.kind == eRawAddrOf || h.kind == eField || h.kind == eIndex:
			x = h.subs[0]
		case h.kind == eUnary && h.un == hir.UnDeref:
			x = h.subs[0]
		default:
			return
		}
	}
}

// ---- THIR lowering (as thirbuild) ----

type lowerer struct {
	b  *Body
	th *thir.Thir
	sp base.Span
}

// lowerBody lowers body b (thirbuild thirBody).
func lowerBody(b *Body) middle.ThirBody {
	inputs := make([]*ty.Ty, len(b.params))
	for i, p := range b.params {
		inputs[i] = p.ty
	}
	abi := ty.AbiRust
	if b.clo != nil {
		abi = ty.AbiRustCall
	}
	if c := b.clo; c != nil && c.coroutine && len(inputs) == 0 {
		inputs = []*ty.Ty{T.Unit}
	}
	sig := ty.NewFnSig(inputs, b.output, false, ty.Safe, abi)
	l := &lowerer{b: b, th: thir.New(thir.BodyTy{Kind: thir.BodyFn, Sig: sig}), sp: b.e.sp}
	if c := b.clo; c != nil {
		envTy := c.ty
		if !c.coroutine {
			switch c.kind {
			case ty.ClosureFn:
				envTy = ty.NewImmRef(c.ty)
			case ty.ClosureFnMut:
				envTy = ty.NewMutRef(c.ty)
			}
		}
		l.th.PushParam(thir.Param{Ty: envTy, HirId: hir.InvalidHirId})
	}
	for _, p := range b.params {
		l.th.PushParam(thir.Param{Pat: l.pat(p.pat), Ty: p.ty, TySpan: l.sp, HasTySpan: true, HirId: b.hirId(p.id)})
	}
	if c := b.clo; c != nil && c.coroutine && len(b.params) == 0 {
		l.th.PushParam(thir.Param{Ty: T.Unit, HirId: hir.InvalidHirId})
	}
	return middle.ThirBody{Thir: l.th, Expr: l.mirror(b.value)}
}

func (l *lowerer) push(x thir.Expr) thir.ExprId { return l.th.PushExpr(x) }

func (l *lowerer) mirrors(xs []*Expr) []thir.ExprId {
	out := make([]thir.ExprId, len(xs))
	for i, x := range xs {
		out[i] = l.mirror(x)
	}
	return out
}

// mirror lowers an expression with its adjustments inside its scope.
func (l *lowerer) mirror(x *Expr) thir.ExprId {
	var adjs []*Expr
	h := x
	for h.kind.isAdjustment() {
		adjs = append(adjs, h)
		h = h.subs[0]
	}
	expr := l.unadjusted(h)
	for i := len(adjs) - 1; i >= 0; i-- {
		expr = l.adjust(h, expr, adjs[i])
	}
	value := l.push(expr)
	return l.push(thir.Expr{
		TempScopeId: h.id,
		Ty:          expr.Ty,
		Span:        l.sp,
		Kind:        &thir.ExprScope{RegionScope: thir.NodeScope(h.id), HirId: l.b.hirId(h.id), Value: value},
	})
}

func (l *lowerer) adjust(h *Expr, expr thir.Expr, a *Expr) thir.Expr {
	var kind thir.ExprKind
	switch a.kind {
	case aNeverToAny:
		if a.ty.IsNever() {
			return expr
		}
		kind = &thir.ExprNeverToAny{Source: l.push(expr)}
	case aDeref:
		kind = &thir.ExprDeref{Arg: l.push(expr)}
	case aBorrow:
		kind = &thir.ExprBorrow{BorrowKind: a.bk, Arg: l.push(expr)}
	case aPointer:
		kind = &thir.ExprPointerCoercion{Cast: a.pc, Source: l.push(expr)}
	}
	return thir.Expr{TempScopeId: h.id, Ty: a.ty, Span: l.sp, Kind: kind}
}

func mutBorrowKind(m ty.Mutability) thir.BorrowKind {
	if m == ty.Mut {
		return thir.BorrowMut
	}
	return thir.BorrowShared
}

func (l *lowerer) unadjusted(h *Expr) thir.Expr {
	mk := func(k thir.ExprKind) thir.Expr { return thir.Expr{TempScopeId: h.id, Ty: h.ty, Span: l.sp, Kind: k} }
	s := h.subs
	switch h.kind {
	case eLit:
		return mk(&thir.ExprLiteral{Lit: h.lit, Neg: h.neg})
	case eVar:
		return mk(l.convertVar(h.v))
	case eFnItem:
		return mk(&thir.ExprZstLiteral{})
	case eConst:
		return mk(&thir.ExprNamedConst{DefId: h.def, Args: h.args})
	case eCall:
		return mk(&thir.ExprCall{Ty: s[0].ty, Fun: l.mirror(s[0]), Args: l.mirrors(s[1:]), FromHirCall: true, FnSpan: l.sp})
	case eMethodCall:
		calleeTy := ty.NewFnDef(h.def, h.args)
		callee := l.push(thir.Expr{TempScopeId: h.id, Ty: calleeTy, Span: l.sp, Kind: &thir.ExprZstLiteral{}})
		return mk(&thir.ExprCall{Ty: calleeTy, Fun: callee, Args: l.mirrors(s), FromHirCall: true, FnSpan: l.sp})
	case eBinary:
		switch h.bin {
		case hir.BinAnd:
			return mk(&thir.ExprLogicalOp{Op: thir.LogicalAnd, Lhs: l.mirror(s[0]), Rhs: l.mirror(s[1])})
		case hir.BinOr:
			return mk(&thir.ExprLogicalOp{Op: thir.LogicalOr, Lhs: l.mirror(s[0]), Rhs: l.mirror(s[1])})
		}
		return mk(&thir.ExprBinary{Op: h.bin, Lhs: l.mirror(s[0]), Rhs: l.mirror(s[1])})
	case eUnary:
		switch h.un {
		case hir.UnDeref:
			return mk(&thir.ExprDeref{Arg: l.mirror(s[0])})
		case hir.UnNeg:
			if inner := hirOf(s[0]); inner == s[0] && inner.kind == eLit && !inner.neg {
				return mk(&thir.ExprLiteral{Lit: inner.lit, Neg: true})
			}
		}
		return mk(&thir.ExprUnary{Op: h.un, Arg: l.mirror(s[0])})
	case eAddrOf:
		return mk(&thir.ExprBorrow{BorrowKind: mutBorrowKind(h.mutbl), Arg: l.mirror(s[0])})
	case eRawAddrOf:
		return mk(&thir.ExprRawBorrow{Mutability: h.mutbl, Arg: l.mirror(s[0])})
	case eAssign:
		return mk(&thir.ExprAssign{Lhs: l.mirror(s[0]), Rhs: l.mirror(s[1])})
	case eAssignOp:
		return mk(&thir.ExprAssignOp{Op: h.aop, Lhs: l.mirror(s[0]), Rhs: l.mirror(s[1])})
	case eField:
		return mk(&thir.ExprField{Lhs: l.mirror(s[0]), VariantIndex: 0, Name: h.fields[0]})
	case eIndex:
		return mk(&thir.ExprIndex{Lhs: l.mirror(s[0]), Index: l.mirror(s[1])})
	case eBlock:
		return mk(&thir.ExprBlock{Block: l.block(h.blk)})
	case eIf:
		then := hirOf(s[1])
		r := &thir.ExprIf{IfThenScope: thir.MakeScope(then.id, thir.ScopeIfThenRescope), Cond: l.mirror(s[0]), Then: l.mirror(s[1])}
		if h.hasElse {
			r.Else, r.HasElse = l.mirror(s[2]), true
		}
		return mk(r)
	case eLoop:
		if h.loopMatch {
			return mk(l.loopMatch(h))
		}
		blk := l.block(h.blk)
		body := l.push(thir.Expr{Ty: h.blk.ty, TempScopeId: h.blk.id, Span: l.sp, Kind: &thir.ExprBlock{Block: blk}})
		return mk(&thir.ExprLoop{Body: body})
	case eMatch:
		scrut := l.mirror(s[0])
		arms := make([]thir.ArmId, len(h.arms))
		for i, a := range h.arms {
			arms[i] = l.arm(a)
		}
		return mk(&thir.ExprMatch{Scrutinee: scrut, Arms: arms, MatchSource: h.source})
	case eLet:
		return mk(&thir.ExprLet{Expr: l.mirror(s[0]), Pat: l.pat(h.pat)})
	case eBreak:
		if h.constCont {
			return mk(&thir.ExprConstContinue{Label: thir.NodeScope(h.label.id()), Value: l.mirror(s[0])})
		}
		b := &thir.ExprBreak{Label: thir.NodeScope(h.label.id())}
		if len(s) > 0 {
			b.Value, b.HasValue = l.mirror(s[0]), true
		}
		return mk(b)
	case eContinue:
		return mk(&thir.ExprContinue{Label: thir.NodeScope(h.label.id())})
	case eReturn:
		r := &thir.ExprReturn{}
		if len(s) > 0 {
			r.Value, r.HasValue = l.mirror(s[0]), true
		}
		return mk(r)
	case eTuple:
		return mk(&thir.ExprTuple{Fields: l.mirrors(s)})
	case eArray:
		return mk(&thir.ExprArray{Fields: l.mirrors(s)})
	case eRepeat:
		return mk(&thir.ExprRepeat{Value: l.mirror(s[0]), Count: h.count})
	case eStruct:
		r := &thir.AdtExpr{AdtDef: h.adt, VariantIndex: h.vidx, Args: h.args}
		for i, fi := range h.fields {
			r.Fields = append(r.Fields, thir.FieldExpr{Name: fi, Expr: l.mirror(s[i])})
		}
		if h.fru != nil {
			r.Base = thir.AdtExprBase{Kind: thir.AdtBaseBase, Fru: thir.FruInfo{Base: l.mirror(s[len(s)-1]), FieldTypes: h.fru}}
		}
		return mk(r)
	case eCtorCall:
		r := &thir.AdtExpr{AdtDef: h.adt, VariantIndex: h.vidx, Args: h.args}
		for i, a := range s {
			r.Fields = append(r.Fields, thir.FieldExpr{Name: i, Expr: l.mirror(a)})
		}
		return mk(r)
	case eUnitCtor:
		return mk(&thir.AdtExpr{AdtDef: h.adt, VariantIndex: h.vidx, Args: h.args})
	case eCast:
		return mk(&thir.ExprCast{Source: l.mirror(s[0])})
	case eDropTemps:
		return mk(&thir.ExprValueExpr{Source: l.mirror(s[0])})
	case eClosure:
		return mk(l.closure(h))
	case eYield:
		return mk(&thir.ExprYield{Value: l.mirror(s[0])})
	case eByUse:
		return mk(&thir.ExprByUse{Expr: l.mirror(s[0]), Span: l.sp})
	}
	base.Bugf("test: unexpected expression kind %d", h.kind)
	return thir.Expr{}
}

// loopMatch lowers a `#[loop_match]` loop (thirbuild loopMatch): only the
// state place, the match scrutinee and the arms get THIR nodes.
func (l *lowerer) loopMatch(h *Expr) thir.ExprKind {
	var body *Expr
	switch b := h.blk; {
	case len(b.stmts) == 0 && b.tail != nil:
		body = b.tail
	case len(b.stmts) == 1 && b.tail == nil && !b.stmts[0].isLet:
		body = b.stmts[0].expr
	default:
		base.Bugf("test: malformed #[loop_match] body")
	}
	assign := hirOf(body)
	rhs := hirOf(assign.subs[1])
	if assign.kind != eAssign || rhs.kind != eBlock || rhs.blk.tail == nil || hirOf(rhs.blk.tail).kind != eMatch {
		base.Bugf("test: malformed #[loop_match] body")
	}
	m := hirOf(rhs.blk.tail)
	state := l.mirror(assign.subs[0])
	scrut := l.mirror(m.subs[0])
	arms := make([]thir.ArmId, len(m.arms))
	for i, a := range m.arms {
		arms[i] = l.arm(a)
	}
	return &thir.ExprLoopMatch{
		State:       state,
		RegionScope: thir.NodeScope(rhs.blk.id),
		MatchData:   thir.LoopMatchMatchData{Scrutinee: scrut, Arms: arms, Span: l.sp},
	}
}

func (l *lowerer) arm(a *Arm) thir.ArmId {
	arm := thir.Arm{Pattern: l.pat(a.pat), HirId: l.b.hirId(a.id), Scope: thir.NodeScope(a.id), Span: l.sp}
	if a.guard != nil {
		arm.Guard, arm.HasGuard = l.mirror(a.guard), true
	}
	arm.Body = l.mirror(a.body)
	return l.th.PushArm(arm)
}

// convertVar refers to a variable: an upvar if it belongs to an
// enclosing body.
func (l *lowerer) convertVar(v *Var) thir.ExprKind {
	id := thir.LocalVarId{HirId: v.hirId()}
	if v.body != l.b && l.b.clo != nil {
		return &thir.ExprUpvarRef{ClosureDefId: l.b.def, VarHirId: id}
	}
	return &thir.ExprVarRef{Id: id}
}

// closure lowers a closure expression with its captured places (thirbuild
// closureExpr / captureUpvar).
func (l *lowerer) closure(h *Expr) thir.ExprKind {
	c := h.clo
	r := &thir.ClosureExpr{ClosureId: c.def, Args: ty.UpvarArgsOf(c.ty)}
	if c.coroutine {
		r.Movability, r.HasMovability = ty.Movable, true
	}
	upvarTys := l.b.e.captureTys(c.caps)
	for i, cp := range c.caps {
		place := thir.Expr{TempScopeId: h.id, Ty: cp.v.ty, Span: l.sp, Kind: l.convertVar(cp.v)}
		t := cp.v.ty
		for _, fld := range cp.fields {
			t = l.b.e.fieldTy(t, fld)
			place = thir.Expr{TempScopeId: h.id, Ty: t, Span: l.sp, Kind: &thir.ExprField{Lhs: l.push(place), VariantIndex: 0, Name: fld}}
		}
		if cp.kind.Kind == ty.CaptureByRef {
			bk := thir.BorrowShared
			switch cp.kind.Borrow {
			case ty.BorrowUniqueImmutable:
				bk = thir.BorrowMutClosureCapture
			case ty.BorrowMutable:
				bk = thir.BorrowMut
			}
			place = thir.Expr{TempScopeId: h.id, Ty: upvarTys[i], Span: l.sp, Kind: &thir.ExprBorrow{BorrowKind: bk, Arg: l.push(place)}}
		}
		r.Upvars = append(r.Upvars, l.push(place))
	}
	return r
}

func (l *lowerer) block(b *Block) thir.BlockId {
	var stmts []thir.StmtId
	for i, s := range b.stmts {
		if !s.isLet {
			stmts = append(stmts, l.th.PushStmt(thir.Stmt{Kind: &thir.StmtExpr{Scope: thir.NodeScope(s.id), Expr: l.mirror(s.expr)}}))
			continue
		}
		st := &thir.StmtLet{
			RemainderScope: thir.RemainderScope(b.id, uint32(i)),
			InitScope:      thir.NodeScope(s.id),
			HirId:          l.b.hirId(s.letId),
			Span:           l.sp,
		}
		if s.els != nil {
			st.ElseBlock, st.HasElse = l.block(s.els), true
		}
		st.Pattern = l.pat(s.pat)
		if s.init != nil {
			st.Initializer, st.HasInitializer = l.mirror(s.init), true
		}
		stmts = append(stmts, l.th.PushStmt(thir.Stmt{Kind: st}))
	}
	blk := thir.Block{TargetedByBreak: b.targeted, RegionScope: thir.NodeScope(b.id), Span: l.sp, Stmts: stmts}
	if b.tail != nil {
		blk.Expr, blk.HasExpr = l.mirror(b.tail), true
	}
	return l.th.PushBlock(blk)
}

func (l *lowerer) pats(ps []*Pat) []thir.Pat {
	out := make([]thir.Pat, len(ps))
	for i, p := range ps {
		out[i] = *l.pat(p)
	}
	return out
}

func (l *lowerer) fieldPats(fps []fieldPat) []thir.FieldPat {
	out := make([]thir.FieldPat, len(fps))
	for i, x := range fps {
		out[i] = thir.FieldPat{Field: x.field, Pattern: *l.pat(x.p)}
	}
	return out
}

func (l *lowerer) pat(p *Pat) *thir.Pat {
	var kind thir.PatKind
	switch p.kind {
	case pWild:
		kind = &thir.PatWild{}
	case pBind:
		b := &thir.PatBinding{Name: p.v.name, Mode: p.v.mode, Var: thir.LocalVarId{HirId: p.v.hirId()}, Ty: p.v.ty, IsPrimary: p == p.v.primary}
		if p.sub != nil {
			b.Subpattern = l.pat(p.sub)
		}
		kind = b
	case pVariant:
		kind = &thir.PatVariant{AdtDef: p.adt, Args: p.ty.Args(), VariantIndex: p.vidx, Subpatterns: l.fieldPats(p.fps)}
	case pLeaf:
		kind = &thir.PatLeaf{Subpatterns: l.fieldPats(p.fps)}
	case pDeref:
		kind = &thir.PatDeref{Pin: hir.NotPinned, Subpattern: l.pat(p.sub)}
	case pConst:
		kind = &thir.PatConstant{Value: p.val}
	case pRange:
		kind = &thir.PatRange{Lo: p.lo, Hi: p.hi, End: p.end, Ty: p.ty}
	case pSlice, pArray:
		var rest *thir.Pat
		if p.slice != nil {
			rest = l.pat(p.slice)
		}
		if p.kind == pSlice {
			kind = &thir.PatSlice{Prefix: l.pats(p.prefix), Slice: rest, Suffix: l.pats(p.suffix)}
		} else {
			kind = &thir.PatArray{Prefix: l.pats(p.prefix), Slice: rest, Suffix: l.pats(p.suffix)}
		}
	case pOr:
		kind = &thir.PatOr{Pats: l.pats(p.alts)}
	}
	return &thir.Pat{Ty: p.ty, Span: l.sp, Kind: kind}
}
