package mirxform

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/layout"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/mirutil"
	"cmd/compile/internal/rust/syntax"
	"cmd/compile/internal/rust/ty"
)

// The InstSimplify variants perform peephole optimizations on rvalues and
// calls (rustc instsimplify.rs InstSimplify).
var (
	passInstSimplifyBeforeInline     = &pass{name: "InstSimplify-before-inline", run: instSimplify, policy: mirOptLevelAtLeast(1)}
	passInstSimplifyAfterSimplifyCfg = &pass{name: "InstSimplify-after-simplifycfg", run: instSimplify, policy: mirOptLevelAtLeast(1)}
)

func instSimplify(tcx *middle.Ctxt, body *mir.Body) {
	krate := body.Source.DefId().Krate
	if !syntax.ContainsAttrName(tcx.HirKrateAttrs(krate), "rustc_preserve_ub_checks") {
		mir.WalkBodyMut(&simplifyUbCheck{value: tcx.Crate(krate).UbChecks}, body)
	}
	ctx := &instSimplifyCtx{tcx: tcx, body: body, env: bodyTypingEnv(tcx, body)}
	blocks := body.BasicBlocks.Mut()
	for i := range blocks {
		block := &blocks[i]
		for si := range block.Statements {
			s := &block.Statements[si]
			if s.Kind != mir.StmtAssign {
				continue
			}
			ctx.simplifyBoolCmp(&s.Rvalue)
			ctx.simplifyRefDeref(&s.Rvalue)
			ctx.simplifyPtrAggregate(&s.Rvalue)
			ctx.simplifyCast(&s.Rvalue)
			ctx.simplifyRepeatedAggregate(&s.Rvalue)
			ctx.simplifyRepeatOnce(&s.Rvalue)
		}
		term := block.Term()
		ctx.simplifyPrimitiveClone(term, &block.Statements)
		ctx.simplifySizeOrAlignOfVal(term, &block.Statements)
		ctx.simplifyRawEq(term, &block.Statements)
		ctx.simplifyIntrinsicAssert(term, &block.Statements)
		ctx.simplifyNounwindCall(term)
		simplifyDuplicateSwitchTargets(term)
	}
}

type instSimplifyCtx struct {
	tcx  *middle.Ctxt
	body *mir.Body
	env  ty.TypingEnv
}

func (c *instSimplifyCtx) operandTy(op *mir.Operand) *ty.Ty {
	return mirutil.OperandTy(c.tcx, c.body.LocalDecls, op)
}

// simplifyRepeatedAggregate turns `[c, c, c, c, c]` (five or more equal
// constants) into `[c; N]`.
func (c *instSimplifyCtx) simplifyRepeatedAggregate(rv *mir.Rvalue) {
	agg, ok := (*rv).(*mir.Aggregate)
	if !ok || agg.Kind.Kind != mir.AggArray || len(agg.Operands) < 5 {
		return
	}
	first := agg.Operands[0].Constant()
	if first == nil {
		return
	}
	firstVal, err := mirutil.ConstEval(c.tcx, first.Const, c.env, first.Span)
	if err != nil {
		return
	}
	for _, op := range agg.Operands[1:] {
		f := op.Constant()
		if f == nil {
			return
		}
		v, err := mirutil.ConstEval(c.tcx, f.Const, c.env, f.Span)
		if err != nil || v != firstVal {
			return
		}
	}
	*rv = &mir.Repeat{Operand: mir.CloneOperand(agg.Operands[0]), Count: ty.NewUsizeConst(uint64(len(agg.Operands)))}
}

// simplifyBoolCmp turns comparisons with boolean constants into the
// operand or its negation.
func (c *instSimplifyCtx) simplifyBoolCmp(rv *mir.Rvalue) {
	b, ok := (*rv).(*mir.BinaryOp)
	if !ok || (b.Op != mir.BinEq && b.Op != mir.BinNe) {
		return
	}
	av, aok := tryEvalBoolOperand(&b.Lhs)
	bv, bok := tryEvalBoolOperand(&b.Rhs)
	eq := b.Op == mir.BinEq
	switch {
	case eq && bok && bv, !eq && bok && !bv:
		// Eq(a, true), Ne(a, false) => a
		*rv = &mir.Use{Operand: b.Lhs}
	case eq && aok && av, !eq && aok && !av:
		// Eq(true, b), Ne(false, b) => b
		*rv = &mir.Use{Operand: b.Rhs}
	case eq && aok && !av, !eq && aok && av:
		// Eq(false, b), Ne(true, b) => Not(b)
		*rv = &mir.UnaryOp{Op: mir.UnNot, Operand: b.Rhs}
	case eq && bok && !bv, !eq && bok && bv:
		// Eq(a, false), Ne(a, true) => Not(a)
		*rv = &mir.UnaryOp{Op: mir.UnNot, Operand: b.Lhs}
	}
}

func tryEvalBoolOperand(op *mir.Operand) (bool, bool) {
	k := op.Constant()
	if k == nil || !k.Ty().IsBool() {
		return false, false
	}
	return k.Const.TryToBool()
}

// simplifyRefDeref turns `&(*a)` / `&raw (*a)` of a's own type into `a`.
// This MIR does not distinguish two-phase borrows, so the copy always
// retags.
func (c *instSimplifyCtx) simplifyRefDeref(rv *mir.Rvalue) {
	var place mir.Place
	switch r := (*rv).(type) {
	case *mir.Ref:
		place = r.Place
	case *mir.RawPtr:
		place = r.Place
	default:
		return
	}
	base, elem, ok := place.LastProjection()
	if !ok || elem.Kind != mir.ProjDeref {
		return
	}
	decls := c.body.LocalDecls
	if mirutil.RvalueTy(c.tcx, decls, *rv) != mirutil.PlaceTyOf(c.tcx, decls, base).Ty {
		return
	}
	*rv = &mir.Use{Operand: mir.CopyOf(base)}
}

// simplifyPtrAggregate turns `*const T from (p, ())` into `p as *const T
// (PtrToPtr)`.
func (c *instSimplifyCtx) simplifyPtrAggregate(rv *mir.Rvalue) {
	agg, ok := (*rv).(*mir.Aggregate)
	if !ok || agg.Kind.Kind != mir.AggRawPtr || !c.operandTy(&agg.Operands[1]).IsUnit() {
		return
	}
	*rv = &mir.Cast{Kind: mir.SimpleCast(mir.CastPtrToPtr), Operand: agg.Operands[0], Ty: ty.NewPtr(agg.Kind.Ty, agg.Kind.Mutbl)}
}

// intWidth is rustc's IntTy/UintTy::bit_width: None (0) for the
// pointer-sized types.
func intWidth(t *ty.Ty) uint {
	switch t.Kind() {
	case ty.Int:
		if t.IntTy() == ty.Isize {
			return 0
		}
		return t.IntTy().BitWidth()
	case ty.Uint:
		if t.UintTy() == ty.Usize {
			return 0
		}
		return t.UintTy().BitWidth()
	}
	base.Bugf("intWidth of %v", t)
	return 0
}

// simplifyCast removes casts to the operand's own type and turns
// transmutes between same-width signed and unsigned integers into
// IntToInt casts.
func (c *instSimplifyCtx) simplifyCast(rv *mir.Rvalue) {
	cast, ok := (*rv).(*mir.Cast)
	if !ok {
		return
	}
	opTy := c.operandTy(&cast.Operand)
	if opTy == cast.Ty {
		*rv = &mir.Use{Operand: cast.Operand}
		return
	}
	if cast.Kind.Kind != mir.CastTransmute {
		return
	}
	a, b := opTy.Kind(), cast.Ty.Kind()
	if (a == ty.Int && b == ty.Uint || a == ty.Uint && b == ty.Int) && intWidth(opTy) == intWidth(cast.Ty) {
		cast.Kind = mir.SimpleCast(mir.CastIntToInt)
	}
}

// simplifyRepeatOnce turns `[x; 1]` into `[x]`.
func (c *instSimplifyCtx) simplifyRepeatOnce(rv *mir.Rvalue) {
	r, ok := (*rv).(*mir.Repeat)
	if !ok {
		return
	}
	if n, ok := r.Count.TryToTargetUsize(); !ok || n != 1 {
		return
	}
	*rv = &mir.Aggregate{Kind: &mir.AggregateKind{Kind: mir.AggArray, Ty: c.operandTy(&r.Operand)}, Operands: []mir.Operand{r.Operand}}
}

// simplifyPrimitiveClone turns `Clone::clone(&x)` of a trivially Copy type
// into `*&x`.
func (c *instSimplifyCtx) simplifyPrimitiveClone(term *mir.Terminator, stmts *[]mir.Statement) {
	call, ok := term.Kind.(*mir.Call)
	if !ok || call.Target == mir.NoBlock || len(call.Args) != 1 {
		return
	}
	fnDef, _, ok := call.Func.ConstFnDef()
	if !ok {
		return
	}
	arg := &call.Args[0].Node
	argTy := c.operandTy(arg)
	if argTy.Kind() != ty.Ref || argTy.Mutbl() != ty.Immut {
		return
	}
	if !c.tcx.IsLangItem(fnDef, middle.LangItemCloneFn) || !middle.IsTriviallyPureCloneCopy(argTy.Elem()) {
		return
	}
	argPlace, ok := arg.GetPlace()
	if !ok {
		return
	}
	*stmts = append(*stmts, mir.NewAssign(term.SourceInfo, call.Destination, &mir.Use{Operand: mir.CopyOf(argPlace.Deref())}))
	term.Kind = &mir.Goto{Target: call.Target}
}

// simplifySizeOrAlignOfVal turns `size_of_val` / `align_of_val` calls that
// need not look at the value into the SIZE / ALIGN lang item constants.
func (c *instSimplifyCtx) simplifySizeOrAlignOfVal(term *mir.Terminator, stmts *[]mir.Statement) {
	si := term.SourceInfo
	call, ok := term.Kind.(*mir.Call)
	if !ok || call.Target == mir.NoBlock || len(call.Args) != 1 {
		return
	}
	fnDef, generics, ok := call.Func.ConstFnDef()
	if !ok {
		return
	}
	var item middle.LangItem
	switch {
	case c.tcx.IsIntrinsic(fnDef, "size_of_val"):
		item = middle.LangItemSizeOf
	case c.tcx.IsIntrinsic(fnDef, "align_of_val"):
		item = middle.LangItemAlignOf
	default:
		return
	}
	genericTy := generics.TypeAt(0)
	t := genericTy
	if !c.tcx.IsSized(c.env, genericTy) {
		if item != middle.LangItemAlignOf || genericTy.Kind() != ty.Slice {
			return
		}
		t = genericTy.Elem()
	}
	constDef := c.tcx.RequireLangItem(item, si.Span)
	op := mirutil.UnevaluatedConstant(c.tcx, constDef, ty.NewArgsFromTys(t), si.Span)
	*stmts = append(*stmts, mir.NewAssign(si, call.Destination, &mir.Use{Operand: op}))
	term.Kind = &mir.Goto{Target: call.Target}
}

// simplifyRawEq turns `raw_eq::<T>(a, b)` for T of an integer's size into
// `Eq` of the operands transmuted to that integer.
func (c *instSimplifyCtx) simplifyRawEq(term *mir.Terminator, stmts *[]mir.Statement) {
	tcx := c.tcx
	si := term.SourceInfo
	span := si.Span
	call, ok := term.Kind.(*mir.Call)
	if !ok || call.Target == mir.NoBlock || len(call.Args) != 2 {
		return
	}
	fnDef, generics, ok := call.Func.ConstFnDef()
	if !ok || !tcx.IsIntrinsic(fnDef, "raw_eq") {
		return
	}
	genericTy := generics.TypeAt(0)
	l, err := tcx.LayoutOf(c.env, genericTy)
	if err != nil {
		return
	}
	integer, ok := layout.IntegerFromSize(l.Size)
	if !ok {
		return
	}
	refTy := ty.NewImmRef(genericTy)
	uintTy := ty.NewUint([...]ty.UintTy{ty.U8, ty.U16, ty.U32, ty.U64, ty.U128}[integer])
	transmute := func(op mir.Operand) mir.Operand {
		refLocal := c.pushLocal(mir.NewLocalDecl(refTy, span))
		*stmts = append(*stmts, mir.NewAssign(si, mir.PlaceFromLocal(refLocal), &mir.Use{Operand: mir.CloneOperand(op)}))
		intLocal := c.pushLocal(mir.NewLocalDecl(uintTy, span))
		*stmts = append(*stmts, mir.NewAssign(si, mir.PlaceFromLocal(intLocal), &mir.Cast{
			Kind: mir.SimpleCast(mir.CastTransmute), Operand: mir.CopyOf(mir.PlaceFromLocal(refLocal).Deref()), Ty: uintTy,
		}))
		return mir.MoveOf(mir.PlaceFromLocal(intLocal))
	}
	lhs := transmute(call.Args[0].Node)
	rhs := transmute(call.Args[1].Node)
	*stmts = append(*stmts, mir.NewAssign(si, call.Destination, &mir.BinaryOp{Op: mir.BinEq, Lhs: lhs, Rhs: rhs}))
	term.Kind = &mir.Goto{Target: call.Target}
}

func (c *instSimplifyCtx) pushLocal(d mir.LocalDecl) mir.Local {
	c.body.LocalDecls = append(c.body.LocalDecls, d)
	return mir.Local(len(c.body.LocalDecls) - 1)
}

// simplifyNounwindCall marks calls of functions that cannot unwind as
// such.
func (c *instSimplifyCtx) simplifyNounwindCall(term *mir.Terminator) {
	call, ok := term.Kind.(*mir.Call)
	if !ok {
		return
	}
	def, _, ok := call.Func.ConstFnDef()
	if !ok {
		return
	}
	bodyTy := c.tcx.TypeOf(def)
	var abi ty.Abi
	switch bodyTy.Kind() {
	case ty.FnDef:
		abi = c.tcx.FnSig(def).Abi()
	case ty.Closure:
		abi = ty.AbiRustCall
	case ty.Coroutine:
		abi = ty.AbiRust
	default:
		base.Bugf("InstSimplify: unexpected body type %v", bodyTy)
	}
	if !fnCanUnwind(c.tcx, def, abi) {
		call.Unwind = mir.UnwindActionUnreachable
	}
}

// simplifyIntrinsicAssert resolves `assert_inhabited` / `assert_zero_valid`
// / `assert_mem_uninitialized_valid` calls whose outcome is known: a goto
// when they pass, a diverging call when they panic.
func (c *instSimplifyCtx) simplifyIntrinsicAssert(term *mir.Terminator, stmts *[]mir.Statement) {
	call, ok := term.Kind.(*mir.Call)
	if !ok || call.Target == mir.NoBlock {
		return
	}
	funcTy := c.operandTy(&call.Func)
	if funcTy.Kind() != ty.FnDef {
		return
	}
	intrinsic := c.tcx.Intrinsic(funcTy.DefId())
	if intrinsic == nil {
		return
	}
	args := funcTy.Args()
	if args.Len() == 0 {
		return
	}
	var req middle.ValidityRequirement
	switch intrinsic.Name {
	case "assert_inhabited":
		req = middle.ValidityInhabited
	case "assert_zero_valid":
		req = middle.ValidityZero
	case "assert_mem_uninitialized_valid":
		req = middle.ValidityUninitMitigated0x01Fill
	default:
		return
	}
	valid, err := c.tcx.CheckValidityRequirement(req, c.env, args.At(0).ExpectTy())
	if err != nil {
		// The layout is not known: leave the call alone.
		return
	}
	if !valid {
		// The assertion panics: the call diverges.
		call.Target = mir.NoBlock
		return
	}
	// The assertion passes: initialize its unit result and go on.
	*stmts = append(*stmts, mir.NewAssign(term.SourceInfo, call.Destination, &mir.Use{Operand: mir.ZeroSizedConstant(ty.Types.Unit, term.SourceInfo.Span)}))
	term.Kind = &mir.Goto{Target: call.Target}
}

// simplifyUbCheck replaces `UbChecks` operands with the crate's
// -Zub-checks setting (rustc SimplifyUbCheck).
type simplifyUbCheck struct {
	mir.MutVisitorBase
	value bool
}

func (v *simplifyUbCheck) VisitOperand(op *mir.Operand, _ mir.Location) {
	if op.Kind == mir.OpRuntimeChecks && op.Checks == mir.UbChecks {
		*op = mir.ConstantOf(&mir.ConstOperand{Const: mir.BoolConst(v.value)})
	}
}
