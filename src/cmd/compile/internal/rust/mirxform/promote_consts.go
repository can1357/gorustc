package mirxform

// Promotion of borrows of constant rvalues (port of
// rustc_mir_transform/src/promote_consts.rs).
//
// The rvalues considered constant are trees of temps, each with exactly one
// initialization, holding a constant value with no interior mutability.
// They are moved into new MIR constant bodies ("promoteds") and the borrow
// is replaced by a borrow through a reference read from
// `const <item>::promoted[N]`.

import (
	"math"
	"slices"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/mirutil"
	"cmd/compile/internal/rust/ty"
)

// promoteTemps is rustc's PromoteTemps::run_pass: it extracts the
// promotable borrows of body into promoted bodies, rewrites body to read
// them, and returns the promoteds in Promoted index order. Each promoted
// has Source.Promoted set and is in phase AnalysisInitial.
func promoteTemps(tcx *middle.Ctxt, body *mir.Body) []*mir.Body {
	if body.ReturnTy().HasError() || body.Source.Promoted.IsSome() {
		return nil
	}
	cx := newConstCx(tcx, body)
	temps, candidates := collectTempsAndCandidates(cx)
	candidates = validateCandidates(cx, temps, candidates)
	return promoteCandidates(body, tcx, temps, candidates)
}

// tempStateKind is the variant of a tempState.
type tempStateKind uint8

const (
	// tempUndefined: no references to the temp.
	tempUndefined tempStateKind = iota
	// tempDefined: one direct assignment and any number of direct uses;
	// a borrow of the temp is promotable if the assigned value is.
	tempDefined
	// tempUnpromotable: any other combination of assignments and uses.
	tempUnpromotable
	// tempPromotedOut: the temp was part of an extracted rvalue and
	// needs cleanup.
	tempPromotedOut
)

// tempState is the state of a temporary during collection and promotion
// (rustc TempState). location, uses and valid are meaningful for
// tempDefined; valid caches a successful validation.
type tempState struct {
	kind     tempStateKind
	location mir.Location
	uses     int
	valid    bool
}

// collector finds the temps' states and the borrow candidates (rustc
// Collector).
type collector struct {
	mir.VisitorBase
	cx         *constCx
	temps      []tempState
	candidates []mir.Location
}

func (c *collector) VisitLocal(l mir.Local, ctx mir.PlaceContext, loc mir.Location) {
	// Only temporaries and the return place are of interest.
	switch c.cx.body.LocalKind(l) {
	case mir.LocalArg:
		return
	case mir.LocalTemp:
		if c.cx.body.LocalDecls[l].IsUserVariable() {
			return
		}
	}
	// Drops are ignored (a promoted temp is constant, so its drop is a
	// no-op), as are non-uses.
	if ctx.IsDrop() || !ctx.IsUse() {
		return
	}
	t := &c.temps[l]
	switch t.kind {
	case tempUndefined:
		if ctx == mir.CtxStore || ctx == mir.CtxCall {
			*t = tempState{kind: tempDefined, location: loc}
		} else {
			t.kind = tempUnpromotable
		}
	case tempDefined:
		// Borrows are always allowed, even mutable ones, to promote
		// mutable borrows of some ZSTs such as `&mut []`.
		if ctx == mir.CtxBorrow || ctx.IsNonMutatingUse() {
			t.uses++
			return
		}
		*t = tempState{kind: tempUnpromotable}
	case tempUnpromotable, tempPromotedOut:
		*t = tempState{kind: tempUnpromotable}
	}
}

func (c *collector) VisitRvalue(rv mir.Rvalue, loc mir.Location) {
	mir.SuperRvalue(c, rv, loc)
	if _, ok := rv.(*mir.Ref); ok {
		c.candidates = append(c.candidates, loc)
	}
}

func collectTempsAndCandidates(cx *constCx) ([]tempState, []mir.Location) {
	c := &collector{cx: cx, temps: make([]tempState, len(cx.body.LocalDecls))}
	for _, bb := range cx.body.BasicBlocks.ReversePostorder() {
		mir.WalkBasicBlock(c, cx.body, bb)
	}
	return c.temps, c.candidates
}

// validator checks whether the locals of a candidate are promotable
// (rustc Validator).
type validator struct {
	cx    *constCx
	temps []tempState
	// promotionSafeBlocks caches the blocks that are guaranteed to run if
	// the body returns; calls are only promoted there in const and static
	// initializers.
	promotionSafeBlocks []bool
}

func validateCandidates(cx *constCx, temps []tempState, candidates []mir.Location) []mir.Location {
	v := &validator{cx: cx, temps: temps}
	return slices.DeleteFunc(candidates, func(c mir.Location) bool { return !v.validateCandidate(c) })
}

// candidateRef returns the borrow of a candidate statement.
func candidateRef(body *mir.Body, loc mir.Location) *mir.Ref {
	s, _ := body.StmtAt(loc)
	if s != nil {
		if _, rv, ok := s.AsAssign(); ok {
			if r, ok := rv.(*mir.Ref); ok {
				return r
			}
		}
	}
	base.Bugf("mirxform: promotion candidate at %v is not a borrow", loc)
	return nil
}

func (v *validator) validateCandidate(c mir.Location) bool {
	r := candidateRef(v.cx.body, c)
	// Only interior borrows of promotable temps can be promoted.
	if !v.validateLocal(r.Place.Local) {
		return false
	}
	if !v.validateRef(r.Kind, r.Place) {
		return false
	}
	// Projections are not promoted, but anything involving a deref is
	// rejected.
	for _, e := range r.Place.Projection.Slice() {
		if e.Kind == mir.ProjDeref {
			return false
		}
	}
	return true
}

// qualifLocal reports whether the value assigned to temp l has q.
func (v *validator) qualifLocal(q qualif, l mir.Local) bool {
	t := v.temps[l]
	if t.kind != tempDefined {
		return false
	}
	s, term := v.cx.body.StmtAt(t.location)
	if s != nil {
		_, rv, ok := s.AsAssign()
		if !ok {
			base.Bugf("mirxform: %v is not an assignment", t.location)
		}
		return inRvalue(v.cx, q, func(l mir.Local) bool { return v.qualifLocal(q, l) }, rv)
	}
	if _, ok := term.Kind.(*mir.Call); !ok {
		base.Bugf("mirxform: temp %v defined by %s", l, term.Kind.Name())
	}
	return q.inAnyValueOfTy(v.cx, v.cx.body.LocalDecls[l].Ty)
}

func (v *validator) validateLocal(l mir.Local) bool {
	t := v.temps[l]
	if t.kind != tempDefined {
		return false
	}
	// Values that need dropping cannot be promoted: the promoted value
	// would not get dropped.
	if v.qualifLocal(qualifNeedsDrop, l) {
		return false
	}
	if t.valid {
		return true
	}
	var ok bool
	s, term := v.cx.body.StmtAt(t.location)
	if s != nil {
		_, rv, isAssign := s.AsAssign()
		if !isAssign {
			base.Bugf("mirxform: %v is not an assignment", t.location)
		}
		ok = v.validateRvalue(rv)
	} else {
		switch k := term.Kind.(type) {
		case *mir.Call:
			ok = v.validateCall(&k.Func, k.Args, t.location.Block)
		case *mir.Yield:
			ok = false
		default:
			base.Bugf("mirxform: %s not promotable", term.Kind.Name())
		}
	}
	if ok {
		v.temps[l].valid = true
	} else {
		v.temps[l] = tempState{kind: tempUnpromotable}
	}
	return ok
}

func (v *validator) validatePlace(place mir.PlaceRef) bool {
	b, elem, ok := place.LastProjection()
	if !ok {
		return v.validateLocal(place.Local)
	}
	switch elem.Kind {
	case mir.ProjConstantIndex, mir.ProjSubslice, mir.ProjUnwrapUnsafeBinder:
	case mir.ProjPhantomDeref, mir.ProjOpaqueCast, mir.ProjDowncast:
		return false
	case mir.ProjDeref:
		// A by-value use of a static is `*STATIC_ADDR`; promote it
		// only inside statics, for non-thread-local, non-foreign statics.
		if !v.isStaticDeref(b) {
			return false
		}
	case mir.ProjIndex:
		// Only indexing an array with a known in-bounds index.
		if !v.isKnownInBoundsIndex(b, elem.Local) || !v.validateLocal(elem.Local) {
			return false
		}
	case mir.ProjField:
		if v.cx.placeTy(b).Ty.IsUnion() {
			return false
		}
	}
	return v.validatePlace(b)
}

// isStaticDeref reports whether `*b` reads a static that may be promoted:
// b is a temp assigned the address of a static, inside a static.
func (v *validator) isStaticDeref(b mir.PlaceRef) bool {
	l, ok := b.AsLocal()
	if !ok || v.temps[l].kind != tempDefined {
		return false
	}
	c := v.useConstantAt(v.temps[l].location)
	if c == nil {
		return false
	}
	did, ok := checkStaticPtr(v.cx.tcx, c)
	return ok && v.cx.isStatic() && !v.cx.tcx.IsThreadLocalStatic(did) && !v.cx.tcx.IsForeignItem(did)
}

// isKnownInBoundsIndex reports whether index temp idx holds a constant
// that is in bounds of the array b.
func (v *validator) isKnownInBoundsIndex(b mir.PlaceRef, idx mir.Local) bool {
	if v.temps[idx].kind != tempDefined {
		return false
	}
	c := v.useConstantAt(v.temps[idx].location)
	if c == nil || !v.shouldEvaluateForPromotionChecks(c.Const) {
		return false
	}
	i, ok := mirutil.TryEvalTargetUsize(v.cx.tcx, c.Const, v.cx.typingEnv)
	if !ok {
		return false
	}
	bt := v.cx.placeTy(b).Ty
	if bt.Kind() != ty.Array {
		return false
	}
	n, ok := bt.ArrayLen().TryToTargetUsize()
	return ok && i < n
}

// useConstantAt returns c if the statement at loc is `_ = const c`.
func (v *validator) useConstantAt(loc mir.Location) *mir.ConstOperand {
	s, _ := v.cx.body.StmtAt(loc)
	if s == nil {
		return nil
	}
	if _, rv, ok := s.AsAssign(); ok {
		if u, ok := rv.(*mir.Use); ok {
			return u.Operand.Constant()
		}
	}
	return nil
}

// checkStaticPtr returns the static c points to, if c is the address of a
// static (rustc ConstOperand::check_static_ptr).
func checkStaticPtr(tcx *middle.Ctxt, c *mir.ConstOperand) (base.DefId, bool) {
	s, ok := c.Const.TryToScalar()
	if !ok || !s.IsPtr {
		return base.NoDef, false
	}
	ga := tcx.GlobalAlloc(s.Ptr.Prov.AllocId())
	if ga.Kind != mir.GlobalStatic {
		return base.NoDef, false
	}
	if tcx.IsThreadLocalStatic(ga.Def) {
		base.Bugf("mirxform: constant pointing to thread local static %s", tcx.DefPathStr(ga.Def))
	}
	return ga.Def, true
}

func (v *validator) validateOperand(op *mir.Operand) bool {
	switch op.Kind {
	case mir.OpCopy, mir.OpMove:
		return v.validatePlace(op.Place.AsRef())
	case mir.OpRuntimeChecks:
		// Behaves differently in const eval and at run time.
		return false
	}
	if did, ok := checkStaticPtr(v.cx.tcx, op.Const); ok {
		// Only statics may refer to other statics.
		if !v.cx.isStatic() || v.cx.tcx.IsThreadLocalStatic(did) {
			return false
		}
	}
	return true
}

func (v *validator) validateRef(k mir.BorrowKind, place mir.Place) bool {
	if k == mir.BorrowShared {
		return !v.qualifLocal(qualifHasMutInterior, place.Local)
	}
	// Of the zero-sized values, only `&mut []` may be borrowed mutably.
	t := v.cx.placeTy(place.AsRef()).Ty
	if t.Kind() != ty.Array {
		return false
	}
	n, ok := t.ArrayLen().TryToTargetUsize()
	return ok && n == 0
}

func (v *validator) validateRvalue(rv mir.Rvalue) bool {
	switch rv := rv.(type) {
	case *mir.Use:
		// The promoted is read with retagging, so values that were not
		// retagged are not promoted.
		if rv.NoRetag {
			return false
		}
		return v.validateOperand(&rv.Operand)
	case *mir.Repeat:
		return v.validateOperand(&rv.Operand)
	case *mir.WrapUnsafeBinder:
		return v.validateOperand(&rv.Operand)
	case *mir.CopyForDeref:
		op := mir.CopyOf(rv.Place)
		return v.validateOperand(&op)
	case *mir.Discriminant:
		return v.validatePlace(rv.Place.AsRef())
	case *mir.ThreadLocalRef:
		return false
	case *mir.Cast:
		// Pointer-to-integer casts are not possible in consts.
		if rv.Kind.Kind == mir.CastPointerExposeProvenance {
			return false
		}
		return v.validateOperand(&rv.Operand)
	case *mir.UnaryOp:
		// Neg, Not and PtrMetadata never fail.
		return v.validateOperand(&rv.Operand)
	case *mir.BinaryOp:
		return v.validateBinaryOp(rv)
	case *mir.RawPtr:
		// `&raw *r` reborrows of references are fine; using the pointer
		// is not.
		if b, e, ok := rv.Place.AsRef().LastProjection(); ok && e.Kind == mir.ProjDeref {
			if v.cx.placeTy(b).Ty.Kind() == ty.Ref {
				return v.validatePlace(b)
			}
		}
		return false
	case *mir.Ref:
		// Reborrows are treated like copies of the reference.
		simplified := rv.Place.AsRef()
		if b, e, ok := simplified.LastProjection(); ok && e.Kind == mir.ProjDeref {
			if v.cx.placeTy(b).Ty.Kind() == ty.Ref {
				simplified = b
			}
		}
		if !v.validatePlace(simplified) {
			return false
		}
		return v.validateRef(rv.Kind, rv.Place)
	case *mir.Reborrow:
		return false
	case *mir.Aggregate:
		for i := range rv.Operands {
			if !v.validateOperand(&rv.Operands[i]) {
				return false
			}
		}
		return true
	}
	base.Bugf("mirxform: validateRvalue of %T", rv)
	return false
}

func (v *validator) validateBinaryOp(rv *mir.BinaryOp) bool {
	lhsTy := mirutil.OperandTy(v.cx.tcx, v.cx.body.LocalDecls, &rv.Lhs)
	if k := lhsTy.Kind(); k == ty.RawPtr || k == ty.FnPtr {
		// Raw and fn pointer operations are not allowed in consts.
		if !rv.Op.IsComparison() && rv.Op != mir.BinOffset {
			base.Bugf("mirxform: binary op %s on pointers", rv.Op.Name())
		}
		return false
	}
	if (rv.Op == mir.BinDiv || rv.Op == mir.BinRem) && lhsTy.IsIntegral() {
		// Integer division: the RHS must be a known non-zero constant.
		rhs, ok := v.knownScalarInt(&rv.Rhs)
		if !ok || rhs.Data().IsZero() {
			return false
		}
		// For signed division, `int::MIN / -1` must be excluded too.
		bits := uint(rhs.Size()) * 8
		if lhsTy.IsSigned() && rhs.Signed() == base.U128FromI64(-1) {
			lhs, ok := v.knownScalarInt(&rv.Lhs)
			min := base.U128From64(1).Shl(bits - 1).SignExtend(bits)
			if !ok || lhs.Signed() == min {
				return false
			}
		}
	}
	return v.validateOperand(&rv.Lhs) && v.validateOperand(&rv.Rhs)
}

// knownScalarInt evaluates a constant operand to an integer for the
// division checks.
func (v *validator) knownScalarInt(op *mir.Operand) (ty.ScalarInt, bool) {
	c := op.Constant()
	if c == nil || !v.shouldEvaluateForPromotionChecks(c.Const) {
		return ty.ScalarInt{}, false
	}
	return mirutil.TryEvalScalarInt(v.cx.tcx, c.Const, v.cx.typingEnv)
}

// computePromotionSafeBlocks returns the blocks definitely executed if the
// body returns successfully: the chain from the start block through
// gotos, returning calls, drops and asserts (rustc promotion_safe_blocks;
// the walk stops at a block already in the chain, where rustc would loop
// forever).
func computePromotionSafeBlocks(body *mir.Body) []bool {
	safe := make([]bool, body.BasicBlocks.Len())
	bb := mir.StartBlock
	for !safe[bb] {
		safe[bb] = true
		switch k := body.Block(bb).Term().Kind.(type) {
		case *mir.Goto:
			bb = k.Target
		case *mir.Call:
			if k.Target == mir.NoBlock {
				return safe
			}
			bb = k.Target
		case *mir.Drop:
			bb = k.Target
		case *mir.Assert:
			bb = k.Target
		default:
			return safe
		}
	}
	return safe
}

func (v *validator) validateCall(callee *mir.Operand, args []mir.Spanned[mir.Operand], block mir.BasicBlock) bool {
	if !v.validateOperand(callee) {
		return false
	}
	for i := range args {
		if !v.validateOperand(&args[i].Node) {
			return false
		}
	}
	// `#[rustc_promotable]` functions may be promoted anywhere.
	fnTy := mirutil.OperandTy(v.cx.tcx, v.cx.body.LocalDecls, callee)
	if fnTy.Kind() == ty.FnDef && isPromotableConstFn(v.cx.tcx, fnTy.DefId()) {
		return true
	}
	// For backwards compatibility, const fn calls are promoted in const
	// and static initializers (not inline consts), in blocks that are
	// not dead code.
	if !v.cx.hasConstKind || (v.cx.constKind != hir.ConstContextConst && !v.cx.isStatic()) {
		return false
	}
	if fnTy.Kind() != ty.FnDef || !v.cx.tcx.IsConstFn(fnTy.DefId()) {
		return false
	}
	if v.promotionSafeBlocks == nil {
		v.promotionSafeBlocks = computePromotionSafeBlocks(v.cx.body)
	}
	return v.promotionSafeBlocks[block]
}

// isPromotableConstFn is rustc's is_promotable_const_fn: a const fn with
// const stability marked `#[rustc_promotable]` (the attribute is only
// accepted together with a const stability attribute).
func isPromotableConstFn(tcx *middle.Ctxt, def base.DefId) bool {
	return tcx.IsConstFn(def) && tcx.LookupConstStability(def) != nil && tcx.HasAttr(def, "rustc_promotable")
}

// shouldEvaluateForPromotionChecks reports whether c may be evaluated
// during promotion: evaluating inline consts would cycle through the
// borrow check of their typeck root.
func (v *validator) shouldEvaluateForPromotionChecks(c mir.Const) bool {
	switch c.Kind {
	case mir.ConstTy:
		return false
	case mir.ConstVal:
		return true
	}
	tcx := v.cx.tcx
	return tcx.DefKind(c.Uneval.Def) != base.DefAnonConst ||
		tcx.AnonConstKindOf(c.Uneval.Def) != middle.AnonConstNonTypeSystemInline
}

// promoter builds one promoted body from a candidate (rustc Promoter).
type promoter struct {
	mir.MutVisitorBase
	tcx             *middle.Ctxt
	source          *mir.Body
	promoted        *mir.Body
	temps           *[]tempState
	extraStatements *[]extraStatement
	// requiredConsts assembles the promoted's required consts.
	requiredConsts []mir.ConstOperand
	// keepOriginal keeps nested temps in the source as well.
	keepOriginal bool
	// addToRequired adds the promoted to the source's required consts;
	// set when a call is promoted.
	addToRequired bool
}

// extraStatement is a statement to insert before loc in the source.
type extraStatement struct {
	loc  mir.Location
	stmt mir.Statement
}

func (p *promoter) newBlock() mir.BasicBlock {
	return p.promoted.BasicBlocks.Push(mir.BasicBlockData{
		Terminator: &mir.Terminator{SourceInfo: mir.OutermostSourceInfo(p.promoted.Span), Kind: &mir.Return{}},
	})
}

func (p *promoter) assign(dest mir.Local, rv mir.Rvalue, span base.Span) {
	blocks := p.promoted.BasicBlocks.Mut()
	last := &blocks[len(blocks)-1]
	last.Statements = append(last.Statements, mir.NewAssign(mir.OutermostSourceInfo(span), mir.PlaceFromLocal(dest), rv))
}

// promoteTemp copies the initialization of temp into the promoted,
// recursing through temps, and returns the promoted's local for it.
func (p *promoter) promoteTemp(temp mir.Local) mir.Local {
	oldKeep := p.keepOriginal
	t := (*p.temps)[temp]
	if t.kind != tempDefined || t.uses == 0 {
		base.Bugf("mirxform: %v not promotable: %+v", temp, t)
	}
	if t.uses > 1 {
		p.keepOriginal = true
	}
	loc := t.location
	if !p.keepOriginal {
		(*p.temps)[temp] = tempState{kind: tempPromotedOut}
	}

	decl := &p.source.LocalDecls[temp]
	newTemp := mir.Local(len(p.promoted.LocalDecls))
	p.promoted.LocalDecls = append(p.promoted.LocalDecls, mir.NewLocalDecl(decl.Ty, decl.SourceInfo.Span))

	// Take the rvalue or call out of the source, or duplicate it.
	srcBlocks := p.source.BasicBlocks.Mut()
	bd := &srcBlocks[loc.Block]
	if loc.StatementIndex < len(bd.Statements) {
		s := &bd.Statements[loc.StatementIndex]
		if s.Kind != mir.StmtAssign {
			base.Bugf("mirxform: %v is not an assignment", loc)
		}
		var rv mir.Rvalue
		if p.keepOriginal {
			rv = mir.CloneRvalue(s.Rvalue)
		} else {
			rv = s.Rvalue
			s.Rvalue = &mir.Use{Operand: mir.ZeroSizedConstant(ty.Types.Unit, s.SourceInfo.Span)}
		}
		span := s.SourceInfo.Span
		mir.SuperRvalueMut(p, &rv, loc)
		p.assign(newTemp, rv, span)
	} else {
		term := bd.Term()
		var kind mir.TerminatorKind
		if p.keepOriginal {
			kind = mir.CloneTerminatorKind(term.Kind)
		} else {
			c, ok := term.Kind.(*mir.Call)
			if !ok || c.Target == mir.NoBlock {
				base.Bugf("mirxform: %s not promotable", term.Kind.Name())
			}
			kind = term.Kind
			term.Kind = &mir.Goto{Target: c.Target}
		}
		call, ok := kind.(*mir.Call)
		if !ok {
			base.Bugf("mirxform: %s not promotable", kind.Name())
		}
		// The promoted involves a call and may fail to evaluate: it must
		// be a required const of the source so the failure is not lost.
		p.addToRequired = true
		mir.WalkOperandMut(p, &call.Func, loc)
		for i := range call.Args {
			mir.WalkOperandMut(p, &call.Args[i].Node, loc)
		}
		last := mir.BasicBlock(p.promoted.BasicBlocks.Len() - 1)
		newTarget := p.newBlock()
		p.promoted.BasicBlocks.Mut()[last].Terminator = &mir.Terminator{
			SourceInfo: mir.OutermostSourceInfo(term.SourceInfo.Span),
			Kind: &mir.Call{
				Func:        call.Func,
				Args:        call.Args,
				Destination: mir.PlaceFromLocal(newTemp),
				Target:      newTarget,
				Unwind:      mir.UnwindActionContinue,
				CallSource:  call.CallSource,
				FnSpan:      call.FnSpan,
			},
		}
	}
	p.keepOriginal = oldKeep
	return newTemp
}

// promoteCandidate builds the promoted with index next for the borrow at
// candidate and rewrites the borrow in the source.
func (p *promoter) promoteCandidate(candidate mir.Location, next mir.Promoted) *mir.Body {
	def := p.source.Source.DefId()
	blocks := p.source.BasicBlocks.Mut()
	s := &blocks[candidate.Block].Statements[candidate.StatementIndex]
	r := candidateRef(p.source, candidate)

	// Use the underlying local for this (necessarily interior) borrow.
	t := p.source.LocalDecls[r.Place.Local].Ty
	span := s.SourceInfo.Span
	refTy := ty.NewRef(t, r.Kind.Mutability())

	// The promoted operand.
	p.promoted.Span = span
	p.promoted.LocalDecls[mir.ReturnPlace] = mir.NewLocalDecl(refTy, span)
	uneval := mir.UnevaluatedConst{Def: def, Args: p.tcx.IdentityArgs(def), Promoted: mir.SomePromoted(next)}
	promotedOp := mir.ConstOperand{Span: span, Const: mir.UnevaluatedOf(uneval, refTy)}

	// A temp holds the promoted reference, since `*r` needs a local.
	promotedRef := mir.Local(len(p.source.LocalDecls))
	refDecl := mir.NewLocalDecl(refTy, span)
	refDecl.SourceInfo = s.SourceInfo
	p.source.LocalDecls = append(p.source.LocalDecls, refDecl)
	*p.temps = append(*p.temps, tempState{kind: tempUnpromotable})

	opCopy := promotedOp
	*p.extraStatements = append(*p.extraStatements, extraStatement{
		loc:  candidate,
		stmt: mir.NewAssign(s.SourceInfo, mir.PlaceFromLocal(promotedRef), &mir.Use{Operand: mir.ConstantOf(&opCopy)}),
	})

	// The source now borrows through the reference; the promoted borrows
	// the original local.
	orig := r.Place.Local
	r.Place = mir.Place{Local: promotedRef, Projection: mir.NewProjection(mir.DerefElem).Append(r.Place.Projection.Slice()...)}
	var rv mir.Rvalue = &mir.Ref{Kind: r.Kind, Place: mir.PlaceFromLocal(orig)}

	if p.newBlock() != mir.StartBlock {
		base.Bugf("mirxform: promoted does not start at bb0")
	}
	mir.SuperRvalueMut(p, &rv, mir.Location{Block: mir.StartBlock, StatementIndex: math.MaxInt})
	p.assign(mir.ReturnPlace, rv, p.promoted.Span)

	if p.addToRequired {
		p.source.RequiredConsts = append(p.source.RequiredConsts, promotedOp)
	}
	p.promoted.RequiredConsts = p.requiredConsts
	return p.promoted
}

// VisitLocal replaces temporaries by their promoted copies.
func (p *promoter) VisitLocal(l *mir.Local, _ mir.PlaceContext, _ mir.Location) {
	if p.source.LocalKind(*l) == mir.LocalTemp {
		*l = p.promoteTemp(*l)
	}
}

// VisitConstOperand records required consts; the constant's type needs
// no visit.
func (p *promoter) VisitConstOperand(c *mir.ConstOperand, _ mir.Location) {
	if c.Const.IsRequiredConst() {
		p.requiredConsts = append(p.requiredConsts, *c)
	}
}

func promoteCandidates(body *mir.Body, tcx *middle.Ctxt, temps []tempState, candidates []mir.Location) []*mir.Body {
	if len(candidates) == 0 {
		return nil
	}
	var promotions []*mir.Body
	var extra []extraStatement
	// Candidates are visited in reverse, in case they are nested.
	for i := len(candidates) - 1; i >= 0; i-- {
		c := candidates[i]
		s := &body.Block(c.Block).Statements[c.StatementIndex]
		if l, ok := s.Place.AsLocal(); ok && s.Kind == mir.StmtAssign && temps[l].kind == tempPromotedOut {
			// Already promoted.
			continue
		}

		scope := body.SourceScopes[body.SourceInfoAt(c).Scope]
		scope.ParentScope = mir.NoSourceScope
		if scope.Inlined != nil {
			in := *scope.Inlined
			scope.Inlined = &in
		}
		// The return place is declared `!` until the candidate's type is
		// known.
		promoted := mir.NewBody(body.Source, nil, []mir.SourceScopeData{scope},
			[]mir.LocalDecl{mir.NewLocalDecl(ty.Types.Never, body.Span)}, 0, nil, body.Span, nil)
		promoted.Phase = mir.PhaseAnalysisInitial

		p := &promoter{tcx: tcx, source: body, promoted: promoted, temps: &temps, extraStatements: &extra}
		// Bind the visitor; visiting a RuntimeChecks operand is a no-op.
		mir.WalkOperandMut(p, &mir.Operand{Kind: mir.OpRuntimeChecks}, mir.StartLocation)
		next := mir.Promoted(len(promotions))
		promoted = p.promoteCandidate(c, next)
		promoted.Source.Promoted = mir.SomePromoted(next)
		promotions = append(promotions, promoted)
	}

	// Insert the extra statements in reverse location order, so that
	// earlier locations stay valid.
	slices.SortFunc(extra, func(a, b extraStatement) int {
		if a.loc.Block != b.loc.Block {
			return int(b.loc.Block) - int(a.loc.Block)
		}
		return b.loc.StatementIndex - a.loc.StatementIndex
	})
	blocks := body.BasicBlocks.Mut()
	for _, e := range extra {
		bd := &blocks[e.loc.Block]
		bd.Statements = slices.Insert(bd.Statements, e.loc.StatementIndex, e.stmt)
	}

	// Eliminate assignments to, storage markers of and drops of promoted
	// temps.
	promotedOut := func(l mir.Local) bool { return temps[l].kind == tempPromotedOut }
	for i := range blocks {
		bd := &blocks[i]
		bd.Statements = slices.DeleteFunc(bd.Statements, func(s mir.Statement) bool {
			switch s.Kind {
			case mir.StmtAssign:
				l, ok := s.Place.AsLocal()
				return ok && promotedOut(l)
			case mir.StmtStorageLive, mir.StmtStorageDead:
				return promotedOut(s.Local)
			}
			return false
		})
		if d, ok := bd.Term().Kind.(*mir.Drop); ok {
			if l, ok := d.Place.AsLocal(); ok && promotedOut(l) {
				bd.Terminator.Kind = &mir.Goto{Target: d.Target}
			}
		}
	}
	return promotions
}
