package mirxform

import (
	"slices"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/dataflow"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/mirutil"
	"cmd/compile/internal/rust/ty"
)

// passMatchBranchSimplification merges the targets of a SwitchInt whose
// blocks differ only in statements that can be computed from the switch
// value into the switching block (rustc match_branches.rs
// MatchBranchSimplification).
var passMatchBranchSimplification = &pass{name: "MatchBranchSimplification", run: matchBranchSimplification, policy: mirOptLevelAtLeast(2)}

func matchBranchSimplification(tcx *middle.Ctxt, body *mir.Body) {
	env := bodyTypingEnv(tcx, body)
	changed := false
	for bb := range body.BasicBlocks.Len() {
		if !candidateMatch(body, mir.BasicBlock(bb)) {
			continue
		}
		if simplifyMatch(tcx, env, body, mir.BasicBlock(bb)) {
			changed = true
		}
	}
	if changed {
		simplifyCfg(tcx, body)
	}
}

// simplifyMatchCtx is rustc's SimplifyMatch: the state of unifying the
// targets of one switch.
type simplifyMatchCtx struct {
	tcx      *middle.Ctxt
	env      ty.TypingEnv
	patch    *mir.MirPatch
	body     *mir.Body
	switchBB mir.BasicBlock
	discr    *mir.Operand
	// discrLocal is the temporary holding the switch value, created on
	// first use (NoLocal until then).
	discrLocal mir.Local
	discrTy    *ty.Ty
	borrowed   *dataflow.DenseBitSet[mir.Local]
}

// caseConst is a switch value with the constant its target assigns.
type caseConst struct {
	value base.Uint128
	c     *mir.ConstOperand
}

// caseRvalue is a switch value with the rvalue its target assigns.
type caseRvalue struct {
	value base.Uint128
	rv    mir.Rvalue
}

// caseStmt is a switch value with a statement of its target.
type caseStmt struct {
	value base.Uint128
	s     *mir.Statement
}

func (m *simplifyMatchCtx) getDiscrLocal() mir.Local {
	if m.discrLocal == mir.NoLocal {
		si := m.body.Block(m.switchBB).Term().SourceInfo
		m.discrLocal = m.patch.NewTemp(m.discrTy, si.Span)
	}
	return m.discrLocal
}

// unifyIfEqualConst unifies assignments of equal constants.
func (m *simplifyMatchCtx) unifyIfEqualConst(dest mir.Place, consts []caseConst, otherwise *mir.ConstOperand) (mir.Statement, bool) {
	first := consts[0].c
	firstVal, err := mirutil.ConstEval(m.tcx, first.Const, m.env, first.Span)
	if err != nil {
		return mir.Statement{}, false
	}
	same := func(c *mir.ConstOperand) bool {
		v, err := mirutil.ConstEval(m.tcx, c.Const, m.env, c.Span)
		return err == nil && v == firstVal
	}
	for _, c := range consts[1:] {
		if !same(c.c) {
			return mir.Statement{}, false
		}
	}
	if otherwise != nil && !same(otherwise) {
		return mir.Statement{}, false
	}
	// The retag modes of the original assignments are not known.
	return mir.NewAssign(mir.SourceInfo{}, dest, &mir.Use{Operand: mir.ConstantOf(cloneConstOperand(first)), NoRetag: true}), true
}

func cloneConstOperand(c *mir.ConstOperand) *mir.ConstOperand {
	n := *c
	return &n
}

// unifyByEqOp unifies boolean constant assignments where the first case
// differs from all others into an Eq / Ne comparison with the switch
// value.
func (m *simplifyMatchCtx) unifyByEqOp(dest mir.Place, consts []caseConst, otherwise *mir.ConstOperand) (mir.Statement, bool) {
	firstCase, first := consts[0].value, consts[0].c
	if !first.Ty().IsBool() {
		return mir.Statement{}, false
	}
	firstBool, ok := mirutil.TryEvalBool(m.tcx, first.Const, m.env)
	if !ok {
		return mir.Statement{}, false
	}
	differs := func(c *mir.ConstOperand) bool {
		v, ok := mirutil.TryEvalBool(m.tcx, c.Const, m.env)
		return ok && v == !firstBool
	}
	for _, c := range consts[1:] {
		if !differs(c.c) {
			return mir.Statement{}, false
		}
	}
	if otherwise != nil && !differs(otherwise) {
		return mir.Statement{}, false
	}
	l, lerr := m.tcx.LayoutOf(m.env, m.discrTy)
	if lerr != nil {
		base.Bugf("MatchBranchSimplification: no layout for %v", m.discrTy)
	}
	constCmp := mir.ConstFromScalar(m.discrTy, mir.ScalarFromUint(firstCase, uint8(l.Size)), base.Span{})
	op := mir.BinNe
	if firstBool {
		op = mir.BinEq
	}
	rv := &mir.BinaryOp{Op: op, Lhs: mir.CopyOf(mir.PlaceFromLocal(m.getDiscrLocal())), Rhs: constCmp}
	return mir.NewAssign(mir.SourceInfo{}, dest, rv), true
}

// unifyByIntToInt unifies integer constant assignments equal to the
// switch value cast with IntToInt.
func (m *simplifyMatchCtx) unifyByIntToInt(dest mir.Place, consts []caseConst) (mir.Statement, bool) {
	first := consts[0].c
	if !first.Ty().IsIntegral() {
		return mir.Statement{}, false
	}
	discrLayout, err := m.tcx.LayoutOf(m.env, m.discrTy)
	if err != nil {
		base.Bugf("MatchBranchSimplification: no layout for %v", m.discrTy)
	}
	for _, c := range consts {
		s, ok := mirutil.TryEvalScalarInt(m.tcx, c.c.Const, m.env)
		if !ok || !canCast(c.value, discrLayout.Ty, uint8(discrLayout.Size), c.c.Ty(), s) {
			return mir.Statement{}, false
		}
	}
	operand := mir.CopyOf(mir.PlaceFromLocal(m.getDiscrLocal()))
	var rv mir.Rvalue
	if first.Ty() == m.discrTy {
		rv = &mir.Use{Operand: operand, NoRetag: true}
	} else {
		rv = &mir.Cast{Kind: mir.SimpleCast(mir.CastIntToInt), Operand: operand, Ty: first.Ty()}
	}
	return mir.NewAssign(mir.SourceInfo{}, dest, rv), true
}

// unifyByCopy unifies assignments that each rebuild the switched-on enum
// value (the variant without fields, or a copy of the value) into a copy
// of it.
func (m *simplifyMatchCtx) unifyByCopy(dest mir.Place, rvals []caseRvalue) (mir.Statement, bool) {
	tcx, decls := m.tcx, m.body.LocalDecls
	// The switch must read `_d = discriminant(src)` with src the copy
	// source.
	stmts := m.body.Block(m.switchBB).Statements
	if len(stmts) == 0 {
		return mir.Statement{}, false
	}
	last := &stmts[len(stmts)-1]
	if last.Kind != mir.StmtAssign {
		return mir.Statement{}, false
	}
	dr, ok := last.Rvalue.(*mir.Discriminant)
	if !ok {
		return mir.Statement{}, false
	}
	if p, ok := m.discr.GetPlace(); !ok || p != last.Place {
		return mir.Statement{}, false
	}
	src := dr.Place
	srcTy := mirutil.PlaceTyOf(tcx, decls, src)
	if !srcTy.Ty.IsEnum() || srcTy.Variant != mirutil.NoVariant {
		return mir.Statement{}, false
	}
	destTy := mirutil.PlaceTyOf(tcx, decls, dest)
	if destTy.Ty != srcTy.Ty || destTy.Variant != mirutil.NoVariant {
		return mir.Statement{}, false
	}
	adt := destTy.Ty.AdtDef()
	if src.IsIndirect() {
		// An indirect source may only be copied when the destination is
		// never borrowed.
		if m.borrowed == nil {
			m.borrowed = dataflow.BorrowedLocals(m.body)
		}
		if m.borrowed.Contains(dest.Local) {
			return mir.Statement{}, false
		}
	} else if src.Local == dest.Local {
		// Source and destination are fields of the same local.
		return mir.Statement{}, false
	}
	var discrs []ty.Discr
	discrOf := func(v mir.VariantIdx) base.Uint128 {
		if discrs == nil {
			discrs = mirutil.EnumDiscriminants(tcx, adt)
		}
		return discrs[v].Val
	}
	for _, r := range rvals {
		switch rv := r.rv.(type) {
		case *mir.Use:
			switch rv.Operand.Kind {
			case mir.OpConstant:
				c := rv.Operand.Const
				if c.Const.Kind != mir.ConstVal {
					return mir.Statement{}, false
				}
				// `_3 = const Foo::B` can be `_3 = copy *_1`.
				if !c.Const.Ty.IsEnum() {
					return mir.Statement{}, false
				}
				variant, _, _, ok := mirutil.DestructureConst(tcx, c.Const.Val, c.Const.Ty)
				if !ok || len(adt.Variants[variant].Fields) != 0 {
					return mir.Statement{}, false
				}
				if mirutil.EnumDiscriminants(tcx, c.Const.Ty.AdtDef())[variant].Val != r.value {
					return mir.Statement{}, false
				}
			case mir.OpCopy:
				if rv.Operand.Place != src {
					return mir.Statement{}, false
				}
			default:
				return mir.Statement{}, false
			}
		case *mir.Aggregate:
			// `_3 = Foo::B` can be `_3 = copy *_1`.
			k := rv.Kind
			if k.Kind != mir.AggAdt || k.ActiveField != mir.NoField || len(rv.Operands) != 0 || discrOf(k.Variant) != r.value {
				return mir.Statement{}, false
			}
		default:
			return mir.Statement{}, false
		}
	}
	// The retag modes of the original assignments are not known.
	return mir.NewAssign(mir.SourceInfo{}, dest, &mir.Use{Operand: mir.CopyOf(src), NoRetag: true}), true
}

// tryUnifyStmts returns a statement replacing the statements at index of
// all cases (and otherwise, if reachable).
func (m *simplifyMatchCtx) tryUnifyStmts(index int, stmts []caseStmt, otherwise *mir.Statement) (mir.Statement, bool) {
	if s, ok := identicalStmts(stmts, otherwise); ok {
		return s, true
	}
	dest, rvals, otherRv, ok := candidateAssign(stmts, otherwise)
	if !ok {
		return mir.Statement{}, false
	}
	if consts, otherConst, ok := candidateConst(rvals, otherRv, otherwise != nil); ok {
		if s, ok := m.unifyIfEqualConst(dest, consts, otherConst); ok {
			return s, true
		}
		if s, ok := m.unifyByEqOp(dest, consts, otherConst); ok {
			return s, true
		}
		// Requires the otherwise to be unreachable.
		if otherwise == nil {
			if s, ok := m.unifyByIntToInt(dest, consts); ok {
				return s, true
			}
		}
	}
	// Only the first statement is known to be safe for new dereferences;
	// overlapping assignments cannot be created; the otherwise must be
	// unreachable.
	if index == 0 && dest.IsStableOffset() && otherwise == nil {
		if s, ok := m.unifyByCopy(dest, rvals); ok {
			return s, true
		}
	}
	return mir.Statement{}, false
}

// candidateMatch reports whether switchBB ends in a SwitchInt on a place
// whose distinct targets (other than itself) all have the same number of
// statements and the same terminator.
func candidateMatch(body *mir.Body, switchBB mir.BasicBlock) bool {
	sw, ok := body.Block(switchBB).Term().Kind.(*mir.SwitchInt)
	if !ok || !sw.Discr.IsPlace() {
		return false
	}
	if slices.Contains(sw.Targets.Targets, switchBB) {
		return false
	}
	if !sw.Targets.IsDistinct() {
		return false
	}
	var first *mir.BasicBlockData
	for _, t := range sw.Targets.Targets {
		d := body.Block(t)
		if isEmptyUnreachable(d) {
			continue
		}
		if first == nil {
			first = d
			continue
		}
		if len(d.Statements) != len(first.Statements) || !terminatorKindEq(d.Term().Kind, first.Term().Kind) {
			return false
		}
	}
	return true
}

func simplifyMatch(tcx *middle.Ctxt, env ty.TypingEnv, body *mir.Body, switchBB mir.BasicBlock) bool {
	sw := body.Block(switchBB).Term().Kind.(*mir.SwitchInt)
	m := &simplifyMatchCtx{
		tcx: tcx, env: env, patch: mir.NewMirPatch(body), body: body, switchBB: switchBB,
		discr: &sw.Discr, discrLocal: mir.NoLocal, discrTy: mirutil.OperandTy(tcx, body.LocalDecls, &sw.Discr),
	}
	type reachableCase struct {
		value base.Uint128
		bb    mir.BasicBlock
	}
	var cases []reachableCase
	for i, v := range sw.Targets.Values {
		if t := sw.Targets.Targets[i]; !isEmptyUnreachable(body.Block(t)) {
			cases = append(cases, reachableCase{v, t})
		}
	}
	otherwise := sw.Targets.Otherwise()
	otherwiseReachable := !isEmptyUnreachable(body.Block(otherwise))
	// With a single reachable target the terminator becomes a goto.
	if len(cases) == 1 && !otherwiseReachable || len(cases) == 0 && otherwiseReachable {
		removeSuccessorsFromSwitch(tcx, switchBB, body, m.patch, func(bb mir.BasicBlock) bool { return isEmptyUnreachable(body.Block(bb)) })
		m.patch.Apply(body)
		return true
	}
	if len(cases) == 0 {
		return false
	}
	firstCaseBB := cases[0].bb
	stmtLen := len(body.Block(firstCaseBB).Statements)
	newStmts := make([]mir.Statement, 0, stmtLen)
	stmts := make([]caseStmt, 0, len(cases))
	// Check at each position whether the statements can be unified.
	for index := range stmtLen {
		stmts = stmts[:0]
		var other *mir.Statement
		if otherwiseReachable {
			other = &body.Block(otherwise).Statements[index]
		}
		for _, c := range cases {
			stmts = append(stmts, caseStmt{c.value, &body.Block(c.bb).Statements[index]})
		}
		s, ok := m.tryUnifyStmts(index, stmts, other)
		if !ok {
			return false
		}
		newStmts = append(newStmts, s)
	}

	parentEnd := mir.Location{Block: switchBB, StatementIndex: len(body.Block(switchBB).Statements)}
	patch := m.patch
	if m.discrLocal != mir.NoLocal {
		patch.AddStatement(parentEnd, mir.NewStorageLive(mir.SourceInfo{}, m.discrLocal))
		patch.AddAssign(parentEnd, mir.PlaceFromLocal(m.discrLocal), &mir.Use{Operand: mir.CloneOperand(sw.Discr), NoRetag: true})
	}
	for _, s := range newStmts {
		patch.AddStatement(parentEnd, s)
	}
	if m.discrLocal != mir.NoLocal {
		patch.AddStatement(parentEnd, mir.NewStorageDead(mir.SourceInfo{}, m.discrLocal))
	}
	patch.PatchTerminator(switchBB, mir.CloneTerminatorKind(body.Block(firstCaseBB).Term().Kind))
	patch.Apply(body)
	return true
}

// canCast reports whether the switch value srcVal of type srcTy (size
// bytes) cast with IntToInt to castTy is target.
func canCast(srcVal base.Uint128, srcTy *ty.Ty, size uint8, castTy *ty.Ty, target ty.ScalarInt) bool {
	from := ty.NewScalarInt(srcVal, size)
	var v base.Uint128
	switch srcTy.Kind() {
	case ty.Uint:
		v = from.Data()
	case ty.Int:
		v = from.Signed()
	default:
		// Other integer representations (such as char) are not handled.
		return false
	}
	var bits uint
	switch castTy.Kind() {
	case ty.Int:
		bits = castTy.IntTy().BitWidth()
	case ty.Uint:
		bits = castTy.UintTy().BitWidth()
	default:
		return false
	}
	return ty.NewScalarInt(v.Truncate(bits), uint8(bits/8)) == target
}

// candidateAssign returns the common destination of the statements if
// all are assignments to it, with their rvalues.
func candidateAssign(stmts []caseStmt, otherwise *mir.Statement) (mir.Place, []caseRvalue, mir.Rvalue, bool) {
	dest, _, ok := stmts[0].s.AsAssign()
	if !ok {
		return mir.Place{}, nil, nil, false
	}
	var otherRv mir.Rvalue
	if otherwise != nil {
		od, rv, ok := otherwise.AsAssign()
		if !ok || od != dest {
			return mir.Place{}, nil, nil, false
		}
		otherRv = rv
	}
	rvals := make([]caseRvalue, len(stmts))
	for i, c := range stmts {
		d, rv, ok := c.s.AsAssign()
		if !ok || d != dest {
			return mir.Place{}, nil, nil, false
		}
		rvals[i] = caseRvalue{c.value, rv}
	}
	return dest, rvals, otherRv, true
}

// candidateConst returns the constants if all rvalues are constant uses
// (whatever their retag mode).
func candidateConst(rvals []caseRvalue, otherwise mir.Rvalue, hasOtherwise bool) ([]caseConst, *mir.ConstOperand, bool) {
	useConst := func(rv mir.Rvalue) *mir.ConstOperand {
		if u, ok := rv.(*mir.Use); ok {
			return u.Operand.Constant()
		}
		return nil
	}
	var otherConst *mir.ConstOperand
	if hasOtherwise {
		if otherConst = useConst(otherwise); otherConst == nil {
			return nil, nil, false
		}
	}
	consts := make([]caseConst, len(rvals))
	for i, r := range rvals {
		c := useConst(r.rv)
		if c == nil {
			return nil, nil, false
		}
		consts[i] = caseConst{r.value, c}
	}
	return consts, otherConst, true
}

// identicalStmts returns a copy of the statement if all statements are
// equal.
func identicalStmts(stmts []caseStmt, otherwise *mir.Statement) (mir.Statement, bool) {
	first := stmts[0].s
	for _, c := range stmts[1:] {
		if !statementKindEq(first, c.s) {
			return mir.Statement{}, false
		}
	}
	if otherwise != nil && !statementKindEq(first, otherwise) {
		return mir.Statement{}, false
	}
	return first.Clone(), true
}

// statementKindEq reports whether a and b have equal kinds (rustc
// StatementKind's PartialEq; source infos are not compared).
func statementKindEq(a, b *mir.Statement) bool {
	if a.Kind != b.Kind {
		return false
	}
	switch a.Kind {
	case mir.StmtAssign:
		return a.Place == b.Place && rvalueEq(a.Rvalue, b.Rvalue)
	case mir.StmtSetDiscriminant:
		return a.Place == b.Place && a.VariantIndex == b.VariantIndex
	case mir.StmtStorageLive, mir.StmtStorageDead:
		return a.Local == b.Local
	case mir.StmtIntrinsic:
		x, y := a.Intrinsic, b.Intrinsic
		if x.Kind != y.Kind || !operandEq(&x.Src, &y.Src) {
			return false
		}
		return x.Kind == mir.IntrinsicAssume || operandEq(&x.Dst, &y.Dst) && operandEq(&x.Count, &y.Count)
	}
	return true
}

// operandEq reports whether a and b are equal operands (constants
// compared by value and span).
func operandEq(a, b *mir.Operand) bool {
	if a.Kind != b.Kind {
		return false
	}
	switch a.Kind {
	case mir.OpCopy, mir.OpMove:
		return a.Place == b.Place
	case mir.OpConstant:
		return *a.Const == *b.Const
	}
	return a.Checks == b.Checks
}

func operandsEq(a, b []mir.Operand) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !operandEq(&a[i], &b[i]) {
			return false
		}
	}
	return true
}

func argsEq(a, b []mir.Spanned[mir.Operand]) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Span != b[i].Span || !operandEq(&a[i].Node, &b[i].Node) {
			return false
		}
	}
	return true
}

// rvalueEq reports whether a and b are equal rvalues.
func rvalueEq(a, b mir.Rvalue) bool {
	switch x := a.(type) {
	case *mir.Use:
		y, ok := b.(*mir.Use)
		return ok && x.NoRetag == y.NoRetag && operandEq(&x.Operand, &y.Operand)
	case *mir.Repeat:
		y, ok := b.(*mir.Repeat)
		return ok && x.Count == y.Count && operandEq(&x.Operand, &y.Operand)
	case *mir.Ref:
		y, ok := b.(*mir.Ref)
		return ok && *x == *y
	case *mir.ThreadLocalRef:
		y, ok := b.(*mir.ThreadLocalRef)
		return ok && *x == *y
	case *mir.RawPtr:
		y, ok := b.(*mir.RawPtr)
		return ok && *x == *y
	case *mir.Cast:
		y, ok := b.(*mir.Cast)
		return ok && x.Kind == y.Kind && x.Ty == y.Ty && operandEq(&x.Operand, &y.Operand)
	case *mir.BinaryOp:
		y, ok := b.(*mir.BinaryOp)
		return ok && x.Op == y.Op && operandEq(&x.Lhs, &y.Lhs) && operandEq(&x.Rhs, &y.Rhs)
	case *mir.UnaryOp:
		y, ok := b.(*mir.UnaryOp)
		return ok && x.Op == y.Op && operandEq(&x.Operand, &y.Operand)
	case *mir.Discriminant:
		y, ok := b.(*mir.Discriminant)
		return ok && *x == *y
	case *mir.Aggregate:
		y, ok := b.(*mir.Aggregate)
		return ok && *x.Kind == *y.Kind && operandsEq(x.Operands, y.Operands)
	case *mir.CopyForDeref:
		y, ok := b.(*mir.CopyForDeref)
		return ok && *x == *y
	case *mir.WrapUnsafeBinder:
		y, ok := b.(*mir.WrapUnsafeBinder)
		return ok && x.Ty == y.Ty && operandEq(&x.Operand, &y.Operand)
	case *mir.Reborrow:
		y, ok := b.(*mir.Reborrow)
		return ok && *x == *y
	}
	base.Bugf("rvalueEq of %T", a)
	return false
}

func assertKindEq(a, b *mir.AssertKind) bool {
	return a.Kind == b.Kind && a.Op == b.Op && a.Coroutine == b.Coroutine && operandEq(&a.A, &b.A) && operandEq(&a.B, &b.B)
}

// terminatorKindEq reports whether a and b are equal terminator kinds.
func terminatorKindEq(a, b mir.TerminatorKind) bool {
	switch x := a.(type) {
	case *mir.Goto:
		y, ok := b.(*mir.Goto)
		return ok && *x == *y
	case *mir.SwitchInt:
		y, ok := b.(*mir.SwitchInt)
		return ok && operandEq(&x.Discr, &y.Discr) && slices.Equal(x.Targets.Values, y.Targets.Values) && slices.Equal(x.Targets.Targets, y.Targets.Targets)
	case *mir.UnwindResume:
		_, ok := b.(*mir.UnwindResume)
		return ok
	case *mir.UnwindTerminate:
		y, ok := b.(*mir.UnwindTerminate)
		return ok && *x == *y
	case *mir.Return:
		_, ok := b.(*mir.Return)
		return ok
	case *mir.Unreachable:
		_, ok := b.(*mir.Unreachable)
		return ok
	case *mir.Drop:
		y, ok := b.(*mir.Drop)
		return ok && *x == *y
	case *mir.Call:
		y, ok := b.(*mir.Call)
		return ok && operandEq(&x.Func, &y.Func) && argsEq(x.Args, y.Args) && x.Destination == y.Destination &&
			x.Target == y.Target && x.Unwind == y.Unwind && x.CallSource == y.CallSource && x.FnSpan == y.FnSpan
	case *mir.TailCall:
		y, ok := b.(*mir.TailCall)
		return ok && operandEq(&x.Func, &y.Func) && argsEq(x.Args, y.Args) && x.FnSpan == y.FnSpan
	case *mir.Assert:
		y, ok := b.(*mir.Assert)
		return ok && operandEq(&x.Cond, &y.Cond) && x.Expected == y.Expected && assertKindEq(x.Msg, y.Msg) &&
			x.Target == y.Target && x.Unwind == y.Unwind
	case *mir.Yield:
		y, ok := b.(*mir.Yield)
		return ok && operandEq(&x.Value, &y.Value) && x.Resume == y.Resume && x.ResumeArg == y.ResumeArg && x.Drop == y.Drop
	case *mir.CoroutineDrop:
		_, ok := b.(*mir.CoroutineDrop)
		return ok
	case *mir.InlineAsm:
		y, ok := b.(*mir.InlineAsm)
		if !ok || x.AsmMacro != y.AsmMacro || x.Options != y.Options || x.Unwind != y.Unwind ||
			!slices.Equal(x.Template, y.Template) || !slices.Equal(x.LineSpans, y.LineSpans) ||
			!slices.Equal(x.Targets, y.Targets) || len(x.Operands) != len(y.Operands) {
			return false
		}
		for i := range x.Operands {
			p, q := &x.Operands[i], &y.Operands[i]
			if p.Kind != q.Kind || p.Reg != q.Reg || p.Late != q.Late || p.HasPlace != q.HasPlace || p.Place != q.Place ||
				p.Def != q.Def || p.TargetIndex != q.TargetIndex || !operandEq(&p.Value, &q.Value) ||
				(p.Const == nil) != (q.Const == nil) || p.Const != nil && *p.Const != *q.Const {
				return false
			}
		}
		return true
	}
	base.Bugf("terminatorKindEq of %T", a)
	return false
}
