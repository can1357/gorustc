package mirxform

import (
	"fmt"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/mirutil"
	"cmd/compile/internal/rust/ty"
)

// validateBody checks the structural invariants of body for its phase and
// reports the first violation through base.Bugf, naming when (the pipeline
// point being validated) and the location (rustc Validator).
//
// It ports rustc's CfgChecker completely (edges, cleanup/unwind rules,
// statements and terminators allowed per phase, critical call edges,
// packed places in calls, locals and scopes in range) and the TypeChecker
// checks that need no inference context: place projections are typed
// with mirutil, field, assignment, aggregate and copy_nonoverlapping types
// are compared after normalization (subtyping is equality without
// regions), operand kinds of binary/unary operators, casts and
// terminators are checked. Not ported: the checks rustc runs only under
// -Zvalidate-mir, the debuginfo-statement and free-region checks (neither
// exists in this MIR), and unsafe binders (not modelled in ty).
func validateBody(tcx *middle.Ctxt, body *mir.Body, when string) {
	// Intrinsic and virtual call bodies are never instantiated in codegen.
	switch body.Source.Instance.Tag {
	case ty.InstIntrinsic, ty.InstVirtual:
		return
	}
	def := body.Source.DefId()
	canUnwind := true
	// Before AbortUnwindingCalls has run, any body may unwind.
	if body.Phase > mir.PhaseRuntimeInitial && isFnLike(tcx.DefKind(def)) {
		bodyTy := tcx.TypeOf(def)
		var abi ty.Abi
		switch bodyTy.Kind() {
		case ty.FnDef:
			abi = tcx.FnSig(bodyTy.DefId()).Abi()
		case ty.Closure, ty.CoroutineClosure:
			abi = ty.AbiRustCall
		case ty.Coroutine:
			abi = ty.AbiRust
		case ty.Error:
			return
		default:
			base.Bugf("mirxform: validate: unexpected body type %v", bodyTy)
		}
		canUnwind = fnCanUnwind(tcx, def, abi)
	}
	v := &validation{tcx: tcx, body: body, callerBody: body, when: when, canUnwind: canUnwind, env: bodyTypingEnv(tcx, body)}
	mir.WalkBody(&validateCfg{v: v}, body)
	v.checkCleanupControlFlow()
	mir.WalkBody(&validateTypes{v: v}, body)
}

// validateTypesOf runs the type checks on body in env and returns the
// failures instead of reporting them (rustc validate_types, used by the
// inliner on instantiated callee bodies). callerBody is the body being
// optimized: it provides its own coroutine layout, whose query may be in
// progress.
func validateTypesOf(tcx *middle.Ctxt, env ty.TypingEnv, body, callerBody *mir.Body) []string {
	v := &validation{tcx: tcx, body: body, callerBody: callerBody, when: "validate_types", env: env, collect: true}
	mir.WalkBody(&validateTypes{v: v}, body)
	return v.failures
}

// isFnLike reports whether k is a function-like body owner (rustc
// DefKind::is_fn_like).
func isFnLike(k base.DefKind) bool {
	switch k {
	case base.DefFn, base.DefAssocFn, base.DefClosure, base.DefSyntheticCoroutineBody:
		return true
	}
	return false
}

// validation is the state shared by the CFG and type checkers.
type validation struct {
	tcx  *middle.Ctxt
	body *mir.Body
	// callerBody is body, or the caller a callee body is validated for.
	callerBody *mir.Body
	// collect records failures in failures instead of reporting them.
	collect    bool
	failures   []string
	when       string
	env        ty.TypingEnv
	canUnwind  bool
	unwindEdge int
}

func (v *validation) fail(loc mir.Location, format string, args ...any) {
	if v.collect {
		v.failures = append(v.failures, fmt.Sprintf("%v: ", loc)+fmt.Sprintf(format, args...))
		return
	}
	base.Bugf("broken MIR in %v (%s) at %v:\n%s", v.body.Source.Instance, v.when, loc, fmt.Sprintf(format, args...))
}

func (v *validation) blocks() []mir.BasicBlockData { return v.body.BasicBlocks.All() }

// validateCfg checks the structure of the MIR: everything that is stable
// under instantiation of generic parameters (rustc CfgChecker).
type validateCfg struct {
	mir.VisitorBase
	v        *validation
	valueBuf map[base.Uint128]struct{}
}

type validateEdge uint8

const (
	validateEdgeNormal validateEdge = iota
	validateEdgeUnwind
)

func (k validateEdge) String() string {
	if k == validateEdgeUnwind {
		return "Unwind"
	}
	return "Normal"
}

func (c *validateCfg) checkEdge(loc mir.Location, bb mir.BasicBlock, kind validateEdge) {
	v := c.v
	if bb == mir.StartBlock {
		v.fail(loc, "start block must not have predecessors")
	}
	blocks := v.blocks()
	if int(bb) >= len(blocks) {
		v.fail(loc, "encountered jump to invalid basic block %v", bb)
	}
	src, dst := blocks[loc.Block].IsCleanup, blocks[bb].IsCleanup
	switch {
	case !src && !dst && kind == validateEdgeNormal, src && dst && kind == validateEdgeNormal:
		// Normal edges stay inside cleanup or non-cleanup code.
	case !src && dst && kind == validateEdgeUnwind:
		v.unwindEdge++
	default:
		v.fail(loc, "%v edge to %v violates unwind invariants (cleanup %v -> %v)", kind, bb, src, dst)
	}
}

func (c *validateCfg) checkUnwindEdge(loc mir.Location, u mir.UnwindAction) {
	v := c.v
	isCleanup := v.blocks()[loc.Block].IsCleanup
	switch u.Kind {
	case mir.UnwindCleanup:
		if isCleanup {
			v.fail(loc, "`UnwindAction::Cleanup` in cleanup block")
		}
		c.checkEdge(loc, u.Block, validateEdgeUnwind)
	case mir.UnwindContinue:
		if isCleanup {
			v.fail(loc, "`UnwindAction::Continue` in cleanup block")
		}
		if !v.canUnwind {
			v.fail(loc, "`UnwindAction::Continue` in no-unwind function")
		}
	case mir.UnwindTerminateAction:
		if u.Reason == mir.TerminateInCleanup && !isCleanup {
			v.fail(loc, "`UnwindAction::Terminate(InCleanup)` in a non-cleanup block")
		}
	}
}

func (c *validateCfg) isCriticalCallEdge(target mir.BasicBlock, u mir.UnwindAction) bool {
	if target == mir.NoBlock {
		return false
	}
	return (u.Kind == mir.UnwindCleanup || u.Kind == mir.UnwindTerminateAction) &&
		len(c.v.body.BasicBlocks.Predecessors()[target]) > 1
}

// checkCleanupControlFlow checks that the cleanup blocks form a forest
// after contracting every cleanup region to its dominating root: the
// blocks dominated by a cleanup root all continue to the same cleanup
// region (rustc check_cleanup_control_flow; its cycle check looks at one
// parent edge per block and can never fire, since self edges are
// skipped, so it is not ported).
func (v *validation) checkCleanupControlFlow() {
	if v.unwindEdge <= 1 {
		return
	}
	blocks := v.blocks()
	// The CFG checks passed, so every successor is a valid block.
	reachable := make([]bool, len(blocks))
	for _, bb := range mir.Preorder(&v.body.BasicBlocks) {
		reachable[bb] = true
	}
	doms := v.body.BasicBlocks.Dominators()
	postContract := make([]mir.BasicBlock, len(blocks))
	for i := range postContract {
		postContract[i] = mir.NoBlock
	}
	var path []mir.BasicBlock
	contract := func(bb mir.BasicBlock) mir.BasicBlock {
		var root mir.BasicBlock
		for {
			if r := postContract[bb]; r != mir.NoBlock {
				root = r
				break
			}
			parent := doms.ImmediateDominator(bb)
			if parent == mir.NoBlock {
				base.Bugf("mirxform: validate: cleanup block %v has no immediate dominator", bb)
			}
			path = append(path, bb)
			if !blocks[parent].IsCleanup {
				root = bb
				break
			}
			bb = parent
		}
		for _, b := range path {
			postContract[b] = root
		}
		path = path[:0]
		return root
	}
	parent := make([]mir.BasicBlock, len(blocks))
	for i := range parent {
		parent[i] = mir.NoBlock
	}
	var buf []mir.BasicBlock
	for i := range blocks {
		if !blocks[i].IsCleanup || !reachable[i] {
			continue
		}
		bb := contract(mir.BasicBlock(i))
		buf = mir.AppendSuccessors(buf[:0], blocks[i].Term())
		for _, s := range buf {
			s = contract(s)
			if s == bb {
				continue
			}
			switch p := parent[bb]; {
			case p == mir.NoBlock:
				parent[bb] = s
			case p != s:
				v.fail(mir.Location{Block: bb}, "Cleanup control flow violation: The blocks dominated by %v have edges to both %v and %v", bb, s, p)
			}
		}
	}
}

func (c *validateCfg) VisitLocal(l mir.Local, _ mir.PlaceContext, loc mir.Location) {
	if int(l) >= len(c.v.body.LocalDecls) {
		c.v.fail(loc, "local %v has no corresponding declaration in `body.local_decls`", l)
	}
}

func (c *validateCfg) VisitStatement(s *mir.Statement, loc mir.Location) {
	if s.Kind == mir.StmtSetDiscriminant && c.v.body.Phase < mir.PhaseRuntimeInitial {
		c.v.fail(loc, "`SetDiscriminant`is not allowed until deaggregation")
	}
	mir.SuperStatement(c, s, loc)
}

func (c *validateCfg) VisitTerminator(t *mir.Terminator, loc mir.Location) {
	v := c.v
	body := v.body
	switch k := t.Kind.(type) {
	case *mir.Goto:
		c.checkEdge(loc, k.Target, validateEdgeNormal)
	case *mir.SwitchInt:
		for _, target := range k.Targets.Targets {
			c.checkEdge(loc, target, validateEdgeNormal)
		}
		if c.valueBuf == nil {
			c.valueBuf = make(map[base.Uint128]struct{})
		}
		clear(c.valueBuf)
		for _, val := range k.Targets.Values {
			c.valueBuf[val] = struct{}{}
		}
		if len(c.valueBuf) != len(k.Targets.Values) {
			v.fail(loc, "duplicated values in `SwitchInt` terminator: %v", k.Targets.Values)
		}
	case *mir.Drop:
		c.checkEdge(loc, k.Target, validateEdgeNormal)
		c.checkUnwindEdge(loc, k.Unwind)
		if k.Drop != mir.NoBlock {
			c.checkEdge(loc, k.Drop, validateEdgeNormal)
			if body.Phase >= mir.PhaseRuntimeInitial {
				v.fail(loc, "`async drop` should have been removed after drop elaboration")
			}
		}
	case *mir.Call:
		if k.Target != mir.NoBlock {
			c.checkEdge(loc, k.Target, validateEdgeNormal)
		}
		c.checkUnwindEdge(loc, k.Unwind)
		// Codegen assumes that there are no critical call edges, to
		// simplify inserting code along the return edge of a call.
		if body.Phase >= mir.PhaseRuntimeOptimized && c.isCriticalCallEdge(k.Target, k.Unwind) {
			v.fail(loc, "encountered critical edge in `Call` terminator")
		}
		// The destination and moved arguments may be passed by reference
		// to the callee, which expects aligned memory.
		if _, _, packed := mostPackedProjection(v.tcx, body.LocalDecls, k.Destination); packed {
			v.fail(loc, "encountered packed place in `Call` terminator destination")
		}
		c.checkCallCommon(loc, &k.Func, k.Args)
	case *mir.TailCall:
		c.checkCallCommon(loc, &k.Func, k.Args)
	case *mir.Assert:
		c.checkEdge(loc, k.Target, validateEdgeNormal)
		c.checkUnwindEdge(loc, k.Unwind)
	case *mir.Yield:
		if body.Coroutine == nil {
			v.fail(loc, "`Yield` cannot appear outside coroutine bodies")
		}
		if body.Phase >= mir.PhaseRuntimeInitial {
			v.fail(loc, "`Yield` should have been replaced by coroutine lowering")
		}
		c.checkEdge(loc, k.Resume, validateEdgeNormal)
		if k.Drop != mir.NoBlock {
			c.checkEdge(loc, k.Drop, validateEdgeNormal)
		}
	case *mir.InlineAsm:
		for _, target := range k.Targets {
			c.checkEdge(loc, target, validateEdgeNormal)
		}
		c.checkUnwindEdge(loc, k.Unwind)
	case *mir.CoroutineDrop:
		if body.Coroutine == nil {
			v.fail(loc, "`CoroutineDrop` cannot appear outside coroutine bodies")
		}
		if body.Phase >= mir.PhaseRuntimeInitial {
			v.fail(loc, "`CoroutineDrop` should have been replaced by coroutine lowering")
		}
	case *mir.UnwindResume:
		if !v.blocks()[loc.Block].IsCleanup {
			v.fail(loc, "Cannot `UnwindResume` from non-cleanup basic block")
		}
		if !v.canUnwind {
			v.fail(loc, "Cannot `UnwindResume` in a function that cannot unwind")
		}
	case *mir.UnwindTerminate:
		if !v.blocks()[loc.Block].IsCleanup {
			v.fail(loc, "Cannot `UnwindTerminate` from non-cleanup basic block")
		}
	case *mir.Return:
		if v.blocks()[loc.Block].IsCleanup {
			v.fail(loc, "Cannot `Return` from cleanup basic block")
		}
	case *mir.Unreachable:
	}
	mir.SuperTerminator(c, t, loc)
}

// checkCallCommon checks the arguments and callee of a call or tail call.
func (c *validateCfg) checkCallCommon(loc mir.Location, fn *mir.Operand, args []mir.Spanned[mir.Operand]) {
	v := c.v
	for i := range args {
		if a := args[i].Node; a.Kind == mir.OpMove {
			if _, _, packed := mostPackedProjection(v.tcx, v.body.LocalDecls, a.Place); packed {
				v.fail(loc, "encountered `Move` of a packed place in `Call` terminator")
			}
		}
	}
	if v.body.Phase >= mir.PhaseRuntimeOptimized {
		if ft := mirutil.OperandTy(v.tcx, v.body.LocalDecls, fn); ft.Kind() == ty.FnDef &&
			v.tcx.CodegenFnAttrs(ft.DefId()).Inline == middle.InlineForce {
			v.fail(loc, "`#[rustc_force_inline]`-annotated function not inlined")
		}
	}
}

func (c *validateCfg) VisitSourceScope(s mir.SourceScope) {
	if int(s) >= len(c.v.body.SourceScopes) {
		base.Bugf("broken MIR in %v (%s):\ninvalid source scope %v", c.v.body.Source.Instance, c.v.when, s)
	}
}

// validateTypes checks the typing invariants that need no inference
// context (rustc TypeChecker, see validateBody).
type validateTypes struct {
	mir.VisitorBase
	v *validation
}

// assignValidTypes reports whether a value of type src can be assigned to
// a place of type dest (rustc mir_assign_valid_types). Without regions,
// subtyping is equality after normalization; opaque types are accepted
// because revealing them needs the defining scope.
func (c *validateTypes) assignValidTypes(src, dest *ty.Ty) bool {
	if src == dest {
		return true
	}
	if src.HasOpaque() || dest.HasOpaque() {
		return true
	}
	s, ok1 := c.v.tcx.TryNormalizeErasingRegions(c.v.env, src)
	d, ok2 := c.v.tcx.TryNormalizeErasingRegions(c.v.env, dest)
	return ok1 && ok2 && s == d
}

func (c *validateTypes) placeTy(r mir.PlaceRef) mirutil.PlaceTy {
	return mirutil.PlaceRefTyOf(c.v.tcx, c.v.body.LocalDecls, r)
}

func (c *validateTypes) operandTy(op *mir.Operand) *ty.Ty {
	return mirutil.OperandTy(c.v.tcx, c.v.body.LocalDecls, op)
}

func (c *validateTypes) VisitProjectionElem(r mir.PlaceRef, e mir.PlaceElem, ctx mir.PlaceContext, loc mir.Location) {
	v := c.v
	switch e.Kind {
	case mir.ProjDeref:
		if v.body.Phase >= mir.PhaseRuntimeInitial {
			if bt := c.placeTy(r).Ty; bt.IsBox() {
				v.fail(loc, "%v dereferenced after ElaborateBoxDerefs", bt)
			}
		}
	case mir.ProjField:
		c.checkField(r, e, loc)
	case mir.ProjIndex:
		switch it := c.placeTy(r).Ty; it.Kind() {
		case ty.Array, ty.Slice:
		default:
			v.fail(loc, "%v cannot be indexed", it)
		}
		if int(e.Local) < len(v.body.LocalDecls) {
			if t := v.body.LocalDecls[e.Local].Ty; t != ty.Types.Usize {
				v.fail(loc, "bad index (%v != usize)", t)
			}
		}
	case mir.ProjConstantIndex:
		switch it := c.placeTy(r).Ty; it.Kind() {
		case ty.Array:
			if e.FromEnd {
				v.fail(loc, "arrays should not be indexed from end")
			}
		case ty.Slice:
		default:
			v.fail(loc, "%v cannot be indexed", it)
		}
		if e.FromEnd {
			if e.Offset > e.MinLength {
				v.fail(loc, "constant index with offset -%d out of bounds of min length %d", e.Offset, e.MinLength)
			}
		} else if e.Offset >= e.MinLength {
			v.fail(loc, "constant index with offset %d out of bounds of min length %d", e.Offset, e.MinLength)
		}
	case mir.ProjSubslice:
		switch it := c.placeTy(r).Ty; it.Kind() {
		case ty.Array:
			if e.FromEnd {
				v.fail(loc, "arrays should not be subsliced from end")
			}
		case ty.Slice:
			if !e.FromEnd {
				v.fail(loc, "slices should be subsliced from end")
			}
		default:
			v.fail(loc, "%v cannot be indexed", it)
		}
		if !e.FromEnd && e.Offset > e.MinLength {
			v.fail(loc, "backwards subslice %d..%d", e.Offset, e.MinLength)
		}
	case mir.ProjOpaqueCast:
		if v.body.Phase >= mir.PhaseRuntimeInitial {
			v.fail(loc, "explicit opaque type cast to `%v` after `PostAnalysisNormalize`", e.Ty)
		}
	}
	mir.SuperProjectionElem(c, r, e, ctx, loc)
}

// checkField checks that field projection e of the place r exists and
// has the type it records.
func (c *validateTypes) checkField(r mir.PlaceRef, e mir.PlaceElem, loc mir.Location) {
	v := c.v
	tcx := v.tcx
	pt := c.placeTy(r)
	f := int(e.Field())
	outOfBounds := func() { v.fail(loc, "Out of bounds field %d for %v", f, pt.Ty) }
	check := func(fty *ty.Ty) {
		if !c.assignValidTypes(e.Ty, fty) {
			v.fail(loc, "Field projection `%v.%d` specified type `%v`, but actual type is `%v`", r.ToPlace(), f, e.Ty, fty)
		}
	}
	t := pt.Ty
	if t.Kind() == ty.Alias && t.AliasKind() == ty.Opaque {
		t = tcx.TypeOfInstantiated(t.DefId(), t.Args())
	}
	switch t.Kind() {
	case ty.Tuple:
		fs := t.TupleFields()
		if f >= fs.Len() {
			outOfBounds()
		}
		check(fs.At(f))
	case ty.Pat:
		// Debuginfo may project into pattern types.
		check(t.Elem())
	case ty.Adt:
		adt := t.AdtDef()
		if adt.Repr.Simd() {
			v.fail(loc, "Projecting into SIMD type %v is banned by MCP#838", t)
		}
		if tcx.IsLangItem(adt.Did, middle.LangItemDynMetadata) {
			v.fail(loc, "You can't project to field %d of `DynMetadata` because layout is weird and thinks it doesn't have fields.", f)
		}
		vi := 0
		if pt.Variant != mirutil.NoVariant {
			vi = int(pt.Variant)
		}
		fields := adt.Variant(vi).Fields
		if f >= len(fields) {
			outOfBounds()
		}
		check(tcx.TypeOfInstantiated(fields[f].Did, t.Args()))
	case ty.Closure:
		up := t.ClosureArgs().UpvarTys()
		if f >= len(up) {
			outOfBounds()
		}
		check(up[f])
	case ty.CoroutineClosure:
		up := t.CoroutineClosureArgs().UpvarTys()
		if f >= len(up) {
			outOfBounds()
		}
		check(up[f])
	case ty.Coroutine:
		if pt.Variant == mirutil.NoVariant {
			up := t.CoroutineArgs().UpvarTys()
			if f >= len(up) {
				outOfBounds()
			}
			check(up[f])
			return
		}
		layout := c.coroutineLayout(t)
		if layout == nil {
			v.fail(loc, "No coroutine layout for %v", t)
		}
		if int(pt.Variant) >= len(layout.VariantFields) || f >= len(layout.VariantFields[pt.Variant]) {
			outOfBounds()
		}
		local := layout.VariantFields[pt.Variant][f]
		if int(local) >= len(layout.FieldTys) {
			v.fail(loc, "Out of bounds local %d for %v", local, t)
		}
		check(ty.Instantiate(layout.FieldTys[local].Ty, t.Args()))
	default:
		v.fail(loc, "%v does not have fields", pt.Ty)
	}
}

// coroutineLayout returns the layout of coroutine type t. The body being
// validated provides it when it is that coroutine (or its by-move body),
// since its layout query may still be in progress.
func (c *validateTypes) coroutineLayout(t *ty.Ty) *mir.CoroutineLayout {
	tcx, body := c.v.tcx, c.v.callerBody
	def, bodyDef := t.DefId(), body.Source.DefId()
	if def == bodyDef {
		if l := body.CoroutineLayoutRaw(); l != nil {
			return l
		}
		return tcx.CoroutineLayout(def, t.Args())
	}
	if tcx.DefKind(bodyDef) == base.DefSyntheticCoroutineBody {
		if k, ok := t.CoroutineArgs().KindTy().ToOptClosureKind(); ok && k == ty.ClosureFnOnce {
			return body.CoroutineLayoutRaw()
		}
	}
	return tcx.CoroutineLayout(def, t.Args())
}

func (c *validateTypes) VisitVarDebugInfo(d *mir.VarDebugInfo) {
	v := c.v
	if comp := d.Composite; comp != nil {
		if comp.Ty.IsUnion() || comp.Ty.IsEnum() {
			v.fail(mir.StartLocation, "invalid type %v in debuginfo for %q", comp.Ty, d.Name)
		}
		if len(comp.Projection) == 0 {
			v.fail(mir.StartLocation, "invalid empty projection in debuginfo for %q", d.Name)
		}
		for _, e := range comp.Projection {
			if e.Kind != mir.ProjField {
				v.fail(mir.StartLocation, "illegal projection %v in debuginfo for %q", comp.Projection, d.Name)
			}
		}
	}
	if d.Const == nil {
		for _, e := range d.Place.Projection.Slice() {
			if !e.CanUseInDebuginfo() {
				v.fail(mir.StartLocation, "illegal place %v in debuginfo for %q", d.Place, d.Name)
			}
		}
	}
	mir.SuperVarDebugInfo(c, d)
}

func (c *validateTypes) VisitPlace(p *mir.Place, ctx mir.PlaceContext, loc mir.Location) {
	v := c.v
	// Computing the type reports ill-typed projections.
	c.placeTy(p.AsRef())
	elems := p.Projection.Slice()
	if v.body.Phase >= mir.PhaseRuntimeInitial && len(elems) > 1 && ctx != mir.CtxVarDebugInfo {
		for _, e := range elems[1:] {
			if e.Kind == mir.ProjDeref {
				v.fail(loc, "place %v has deref as a later projection (it is only permitted as the first projection)", *p)
			}
		}
	}
	// Every Downcast must be followed by a Field.
	for i := 0; i < len(elems); i++ {
		if elems[i].Kind == mir.ProjDowncast {
			i++
			if i >= len(elems) || elems[i].Kind != mir.ProjField {
				v.fail(loc, "place %v has `Downcast` projection not followed by `Field`", *p)
			}
		}
	}
	if v.body.LocalDecls[p.Local].IsDerefTemp() && !p.IsIndirectFirstProjection() {
		if _, isLocal := p.AsLocal(); ctx != mir.CtxStore || !isLocal {
			v.fail(loc, "`DerefTemp` locals must only be dereferenced or directly assigned to")
		}
	}
	if v.body.Phase < mir.PhaseRuntimeInitial {
		for i, e := range elems {
			if e.Kind != mir.ProjSubslice {
				continue
			}
			for _, t := range elems[i+1:] {
				if t.Kind == mir.ProjConstantIndex || t.Kind == mir.ProjSubslice {
					v.fail(loc, "place %v has `ConstantIndex` or `Subslice` after `Subslice`", *p)
				}
			}
			break
		}
	}
	mir.SuperPlace(c, p, ctx, loc)
}

// checkKind fails unless ok, with msg formatted with t.
func (c *validateTypes) checkKind(loc mir.Location, ok bool, msg string, t *ty.Ty) {
	if !ok {
		c.v.fail(loc, msg, t)
	}
}

func tyKindIn(t *ty.Ty, kinds ...ty.Kind) bool {
	for _, k := range kinds {
		if t.Kind() == k {
			return true
		}
	}
	return false
}

func (c *validateTypes) VisitRvalue(rv mir.Rvalue, loc mir.Location) {
	v := c.v
	switch rv := rv.(type) {
	case *mir.CopyForDeref:
		if v.body.Phase >= mir.PhaseRuntimeInitial {
			v.fail(loc, "`CopyForDeref` should have been removed in runtime MIR")
		}
	case *mir.Aggregate:
		c.checkAggregate(rv, loc)
	case *mir.BinaryOp:
		c.checkBinaryOp(rv, loc)
	case *mir.UnaryOp:
		a := c.operandTy(&rv.Operand)
		switch rv.Op {
		case mir.UnNeg:
			c.checkKind(loc, tyKindIn(a, ty.Int, ty.Float), "Cannot negate type %v", a)
		case mir.UnNot:
			c.checkKind(loc, tyKindIn(a, ty.Int, ty.Uint, ty.Bool), "Cannot binary not type %v", a)
		case mir.UnPtrMetadata:
			c.checkKind(loc, tyKindIn(a, ty.RawPtr, ty.Ref), "Cannot PtrMetadata non-pointer non-reference type %v", a)
		}
	case *mir.Cast:
		c.checkCast(rv, loc)
	case *mir.Use, *mir.Ref, *mir.Reborrow, *mir.Repeat, *mir.ThreadLocalRef, *mir.RawPtr, *mir.Discriminant, *mir.WrapUnsafeBinder:
	default:
		base.Bugf("mirxform: validate: unknown rvalue %T", rv)
	}
	mir.SuperRvalue(c, rv, loc)
}

func (c *validateTypes) checkAggregate(rv *mir.Aggregate, loc mir.Location) {
	v := c.v
	tcx := v.tcx
	k := rv.Kind
	fieldsMatch := func(dests []*ty.Ty, what string) {
		if len(dests) != len(rv.Operands) {
			v.fail(loc, "%s has the wrong number of initialized fields", what)
		}
		for i := range rv.Operands {
			if !c.assignValidTypes(c.operandTy(&rv.Operands[i]), dests[i]) {
				v.fail(loc, "%s field has the wrong type", what)
			}
		}
	}
	switch k.Kind {
	case mir.AggTuple:
	case mir.AggArray:
		for i := range rv.Operands {
			if !c.assignValidTypes(c.operandTy(&rv.Operands[i]), k.Ty) {
				v.fail(loc, "array field has the wrong type")
			}
		}
	case mir.AggAdt:
		adt := tcx.AdtDef(k.Def)
		if k.ActiveField != mir.NoField {
			if !adt.IsUnion() || k.Variant != 0 {
				base.Bugf("mirxform: validate: active field on a non-union aggregate of %v", k.Def)
			}
			dest := tcx.NormalizeErasingRegions(v.env, tcx.TypeOfInstantiated(adt.NonEnumVariant().Fields[k.ActiveField].Did, k.Args))
			if len(rv.Operands) != 1 {
				v.fail(loc, "unions should have one initialized field")
			}
			if !c.assignValidTypes(c.operandTy(&rv.Operands[0]), dest) {
				v.fail(loc, "union field has the wrong type")
			}
			return
		}
		if adt.IsUnion() {
			base.Bugf("mirxform: validate: union aggregate of %v without active field", k.Def)
		}
		variant := adt.Variant(int(k.Variant))
		if len(variant.Fields) != len(rv.Operands) {
			v.fail(loc, "adt %v has the wrong number of initialized fields, expected %d, found %d", k.Def, len(rv.Operands), len(variant.Fields))
		}
		for i := range min(len(variant.Fields), len(rv.Operands)) {
			dest := tcx.NormalizeErasingRegions(v.env, tcx.TypeOfInstantiated(variant.Fields[i].Did, k.Args))
			if !c.assignValidTypes(c.operandTy(&rv.Operands[i]), dest) {
				v.fail(loc, "adt field has the wrong type")
			}
		}
	case mir.AggClosure:
		fieldsMatch(k.Args.AsClosure().UpvarTys(), "closure")
	case mir.AggCoroutine:
		fieldsMatch(k.Args.AsCoroutine().UpvarTys(), "coroutine")
	case mir.AggCoroutineClosure:
		fieldsMatch(ty.CoroutineClosureArgs{Args: k.Args}.UpvarTys(), "coroutine-closure")
	case mir.AggRawPtr:
		// Only intrinsic lowering introduces it.
		if !v.body.Phase.IsRuntime() {
			v.fail(loc, "RawPtr should be in runtime MIR only")
		}
		if len(rv.Operands) != 2 {
			v.fail(loc, "raw pointer aggregate must have 2 fields")
		}
		dataTy := c.operandTy(&rv.Operands[0])
		metaTy := c.operandTy(&rv.Operands[1])
		if dataTy.Kind() == ty.RawPtr {
			if dataTy.Mutbl() != k.Mutbl {
				v.fail(loc, "input and output mutability must match")
			}
			if !tcx.IsSized(v.env, dataTy.Elem()) {
				v.fail(loc, "input pointer must be thin")
			}
		} else {
			v.fail(loc, "first operand to raw pointer aggregate must be a raw pointer")
		}
		if k.Ty.IsSlice() {
			if !c.assignValidTypes(metaTy, ty.Types.Usize) {
				v.fail(loc, "slice metadata must be usize")
			}
		} else if tcx.IsSized(v.env, k.Ty) && metaTy != ty.Types.Unit {
			v.fail(loc, "metadata for pointer-to-thin must be unit")
		}
	}
}

// binOpRightHomogeneous reports whether the right operand of op has the
// type of the left one (rustc binop_right_homogeneous).
func binOpRightHomogeneous(op mir.BinOp) bool {
	switch op {
	case mir.BinOffset, mir.BinShl, mir.BinShlUnchecked, mir.BinShr, mir.BinShrUnchecked:
		return false
	}
	return true
}

func (c *validateTypes) checkBinaryOp(rv *mir.BinaryOp, loc mir.Location) {
	v := c.v
	a, b := c.operandTy(&rv.Lhs), c.operandTy(&rv.Rhs)
	op := rv.Op
	if binOpRightHomogeneous(op) {
		if op.IsComparison() {
			if !c.assignValidTypes(a, b) {
				v.fail(loc, "Cannot %s compare incompatible types %v and %v", op.Name(), a, b)
			}
		} else if a != b {
			v.fail(loc, "Cannot perform binary op %s on unequal types %v and %v", op.Name(), a, b)
		}
	}
	both := func(msg string, kinds ...ty.Kind) {
		for _, x := range []*ty.Ty{a, b} {
			c.checkKind(loc, tyKindIn(x, kinds...), msg, x)
		}
	}
	switch op {
	case mir.BinOffset:
		c.checkKind(loc, a.Kind() == ty.RawPtr, "Cannot offset non-pointer type %v", a)
		if b != ty.Types.Isize && b != ty.Types.Usize {
			v.fail(loc, "Cannot offset by non-isize type %v", b)
		}
	case mir.BinEq, mir.BinLt, mir.BinLe, mir.BinNe, mir.BinGe, mir.BinGt:
		both("Cannot "+op.Name()+" compare type %v", ty.Bool, ty.Char, ty.Int, ty.Uint, ty.Float, ty.RawPtr, ty.FnPtr)
	case mir.BinCmp:
		both("Cannot three-way compare non-integer type %v", ty.Char, ty.Uint, ty.Int)
	case mir.BinAddUnchecked, mir.BinAddWithOverflow, mir.BinSubUnchecked, mir.BinSubWithOverflow,
		mir.BinMulUnchecked, mir.BinMulWithOverflow, mir.BinShl, mir.BinShlUnchecked, mir.BinShr, mir.BinShrUnchecked:
		both("Cannot "+op.Name()+" non-integer type %v", ty.Uint, ty.Int)
	case mir.BinBitAnd, mir.BinBitOr, mir.BinBitXor:
		both("Cannot perform bitwise op "+op.Name()+" on type %v", ty.Uint, ty.Int, ty.Bool)
	case mir.BinAdd, mir.BinSub, mir.BinMul, mir.BinDiv, mir.BinRem:
		both("Cannot perform arithmetic "+op.Name()+" on type %v", ty.Uint, ty.Int, ty.Float)
	}
}

func (c *validateTypes) checkCast(rv *mir.Cast, loc mir.Location) {
	v := c.v
	tcx := v.tcx
	opTy, target := c.operandTy(&rv.Operand), rv.Ty
	kind := rv.Kind.Kind.Name()
	in := func(ok bool, what string) {
		c.checkKind(loc, ok, "CastKind::"+kind+" input must be "+what+", not %v", opTy)
	}
	out := func(ok bool, what string) {
		c.checkKind(loc, ok, "CastKind::"+kind+" output must be "+what+", not %v", target)
	}
	switch rv.Kind.Kind {
	case mir.CastPointerExposeProvenance, mir.CastPointerWithExposedProvenance:
	case mir.CastPointerCoercion:
		switch rv.Kind.Coercion.Kind {
		case ty.ReifyFnPointer:
			in(opTy.Kind() == ty.FnDef, "a fn item")
			out(target.Kind() == ty.FnPtr, "a fn pointer")
		case ty.UnsafeFnPointer:
			in(opTy.Kind() == ty.FnPtr, "a fn pointer")
			out(target.Kind() == ty.FnPtr, "a fn pointer")
		case ty.ClosureFnPointer:
			in(opTy.Kind() == ty.Closure, "a closure")
			out(target.Kind() == ty.FnPtr, "a fn pointer")
		case ty.MutToConstPointer:
			in(opTy.Kind() == ty.RawPtr && opTy.Mutbl() == ty.Mut, "a raw mut pointer")
			out(target.Kind() == ty.RawPtr && target.Mutbl() == ty.Immut, "a raw const pointer")
			if v.body.Phase >= mir.PhaseAnalysisPostCleanup {
				v.fail(loc, "After borrowck, MIR disallows %s(MutToConstPointer)", kind)
			}
		case ty.ArrayToPointer:
			in(opTy.Kind() == ty.RawPtr, "a raw pointer")
			out(target.Kind() == ty.RawPtr, "a raw pointer")
			if v.body.Phase >= mir.PhaseAnalysisPostCleanup {
				v.fail(loc, "After borrowck, MIR disallows %s(ArrayToPointer)", kind)
			}
		case ty.Unsize:
			// Pointers being unsize coerced must implement CoerceUnsized.
			coerce := tcx.RequireLangItem(middle.LangItemCoerceUnsized, v.body.SourceInfoAt(loc).Span)
			pred := ty.NewTraitRef(coerce, ty.TypeArg(opTy), ty.TypeArg(target)).ToPredicate()
			if pred.Flags()&ty.HasTyOpaque == 0 && !tcx.PredicateMustHold(v.env, pred) {
				v.fail(loc, "Unsize coercion, but `%v` isn't coercible to `%v`", opTy, target)
			}
		}
	case mir.CastIntToInt, mir.CastIntToFloat:
		inOK := opTy.IsIntegral() || opTy.IsChar() || opTy.IsBool()
		outOK := target.IsNumeric() || target.IsChar()
		if !inOK || !outOK {
			v.fail(loc, "Wrong cast kind %s for the type %v", kind, opTy)
		}
	case mir.CastFnPtrToPtr:
		in(opTy.Kind() == ty.FnPtr, "a fn pointer")
		out(target.Kind() == ty.RawPtr, "a raw pointer")
	case mir.CastPtrToPtr:
		in(opTy.Kind() == ty.RawPtr, "a raw pointer")
		out(target.Kind() == ty.RawPtr, "a raw pointer")
	case mir.CastFloatToFloat, mir.CastFloatToInt:
		if !opTy.IsFloatingPoint() || !target.IsNumeric() {
			v.fail(loc, "Trying to cast non 'Float' as %s into %v", kind, target)
		}
	case mir.CastTransmute, mir.CastBoxDerefTransmute:
		// A MIR Transmute is well-formed for any two Sized types, just
		// potentially UB to run.
		if !c.isSizedNormalized(opTy) {
			v.fail(loc, "Cannot transmute from non-`Sized` type %v", opTy)
		}
		if !c.isSizedNormalized(target) {
			v.fail(loc, "Cannot transmute to non-`Sized` type %v", target)
		}
		if rv.Kind.Kind == mir.CastBoxDerefTransmute && target.Kind() != ty.RawPtr {
			v.fail(loc, "Cannot BoxDerefTransmute to non-pointer type %v", target)
		}
	case mir.CastSubtype:
		if !c.assignValidTypes(opTy, target) {
			v.fail(loc, "Failed subtyping %v and %v", opTy, target)
		}
	}
}

func (c *validateTypes) isSizedNormalized(t *ty.Ty) bool {
	if n, ok := c.v.tcx.TryNormalizeErasingRegions(c.v.env, t); ok {
		t = n
	}
	return c.v.tcx.IsSized(c.v.env, t)
}

func (c *validateTypes) VisitStatement(s *mir.Statement, loc mir.Location) {
	v := c.v
	decls := v.body.LocalDecls
	switch s.Kind {
	case mir.StmtAssign:
		left := mirutil.PlaceTyOf(v.tcx, decls, s.Place).Ty
		right := mirutil.RvalueTy(v.tcx, decls, s.Rvalue)
		if !c.assignValidTypes(right, left) {
			v.fail(loc, "encountered assignment to %v with incompatible types:\nleft-hand side has type: %v\nright-hand side has type: %v", s.Place, left, right)
		}
		if l, ok := s.Place.AsLocal(); ok && decls[l].IsDerefTemp() {
			if _, isCopy := s.Rvalue.(*mir.CopyForDeref); !isCopy {
				v.fail(loc, "assignment to a `DerefTemp` must use `CopyForDeref`")
			}
		}
	case mir.StmtIntrinsic:
		in := s.Intrinsic
		if in.Kind == mir.IntrinsicAssume {
			if t := c.operandTy(&in.Src); !t.IsBool() {
				v.fail(loc, "`assume` argument must be `bool`, but got: `%v`", t)
			}
			break
		}
		srcTy := c.operandTy(&in.Src)
		srcPointee, ok := srcTy.BuiltinDeref(true)
		if !ok {
			v.fail(loc, "Expected src to be ptr in copy_nonoverlapping, got: %v", srcTy)
		}
		dstTy := c.operandTy(&in.Dst)
		dstPointee, ok := dstTy.BuiltinDeref(true)
		if !ok {
			v.fail(loc, "Expected dst to be ptr in copy_nonoverlapping, got: %v", dstTy)
		}
		if !c.assignValidTypes(srcPointee, dstPointee) {
			v.fail(loc, "bad arg (%v != %v)", srcPointee, dstPointee)
		}
		if t := c.operandTy(&in.Count); t != ty.Types.Usize {
			v.fail(loc, "bad arg (%v != usize)", t)
		}
	case mir.StmtSetDiscriminant:
		if v.body.Phase < mir.PhaseRuntimeInitial {
			v.fail(loc, "`SetDiscriminant`is not allowed until deaggregation")
		}
		pt := mirutil.PlaceTyOf(v.tcx, decls, s.Place).Ty
		if !(pt.Kind() == ty.Adt || pt.Kind() == ty.Coroutine || pt.Kind() == ty.Alias && pt.AliasKind() == ty.Opaque) {
			v.fail(loc, "`SetDiscriminant` is only allowed on ADTs and coroutines, not %v", pt)
		}
	}
	mir.SuperStatement(c, s, loc)
}

func (c *validateTypes) VisitTerminator(t *mir.Terminator, loc mir.Location) {
	v := c.v
	switch k := t.Kind.(type) {
	case *mir.SwitchInt:
		st := c.operandTy(&k.Discr)
		var bits uint
		switch st.Kind() {
		case ty.Uint:
			bits = st.UintTy().BitWidth()
		case ty.Int:
			bits = st.IntTy().BitWidth()
		case ty.Char:
			bits = 32
		case ty.Bool:
			bits = 1
		default:
			base.Bugf("mirxform: validate: unhandled switch type %v", st)
		}
		for _, val := range k.Targets.Values {
			if val.Truncate(bits) != val {
				v.fail(loc, "the value %v is not a proper %v", val, st)
			}
		}
	case *mir.Call:
		c.checkCallee(&k.Func, t, loc)
	case *mir.TailCall:
		c.checkCallee(&k.Func, t, loc)
	case *mir.Assert:
		if ct := c.operandTy(&k.Cond); ct != ty.Types.Bool {
			v.fail(loc, "encountered non-boolean condition of type %v in `Assert` terminator", ct)
		}
	}
	mir.SuperTerminator(c, t, loc)
}

func (c *validateTypes) checkCallee(fn *mir.Operand, t *mir.Terminator, loc mir.Location) {
	if ft := c.operandTy(fn); ft.Kind() != ty.FnPtr && ft.Kind() != ty.FnDef {
		c.v.fail(loc, "encountered non-callable type %v in `%s` terminator", ft, t.Kind.Name())
	}
}

func (c *validateTypes) VisitLocalDecl(l mir.Local, d *mir.LocalDecl) {
	if d.IsDerefTemp() {
		if c.v.body.Phase >= mir.PhaseRuntimeInitial {
			c.v.fail(mir.StartLocation, "`DerefTemp` should have been removed in runtime MIR")
		} else if _, ok := d.Ty.BuiltinDeref(true); !ok {
			c.v.fail(mir.StartLocation, "`DerefTemp` should only be used for dereferenceable types")
		}
	}
	mir.SuperLocalDecl(c, l, d)
}
