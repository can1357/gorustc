package mir

import (
	"sync"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/ty"
)

// MirSource identifies what a body is the code of: an instance kind (item
// or shim) and optionally one of the item's promoted constants.
type MirSource struct {
	Instance ty.InstanceKind
	Promoted OptPromoted
}

// ItemSource returns the source of def's own body.
func ItemSource(def base.DefId) MirSource { return MirSource{Instance: ty.Item(def)} }

// DefId returns the def of the instance.
func (s MirSource) DefId() base.DefId { return s.Instance.DefId() }

// CoroutineInfo is the coroutine-specific part of a body (rustc
// CoroutineInfo).
type CoroutineInfo struct {
	// YieldTy and ResumeTy are set until the coroutine transform runs.
	YieldTy  *ty.Ty
	ResumeTy *ty.Ty
	// CoroutineDrop is the drop shim body, set by the coroutine
	// transform; CoroutineDropAsync / CoroutineDropProxyAsync are the
	// async drop variants.
	CoroutineDrop           *Body
	CoroutineDropAsync      *Body
	CoroutineDropProxyAsync *Body
	// CoroutineLayout is set by the coroutine transform.
	CoroutineLayout *CoroutineLayout
	CoroutineKind   ty.CoroutineKind
}

// MentionedItemKind is the variant of a [MentionedItem].
type MentionedItemKind uint8

const (
	// MentionedFn: a called function of type Ty.
	MentionedFn MentionedItemKind = iota
	// MentionedDrop: the drop glue of Ty.
	MentionedDrop
	// MentionedUnsizeCast: an unsizing cast from Ty to Target.
	MentionedUnsizeCast
	// MentionedClosure: a closure of type Ty coerced to a fn pointer.
	MentionedClosure
)

// MentionedItem is an item a body mentions that must be collected even if
// optimizations remove the mention (rustc MentionedItem).
type MentionedItem struct {
	Kind   MentionedItemKind
	Ty     *ty.Ty
	Target *ty.Ty
}

// LocalKind classifies a local by position.
type LocalKind uint8

const (
	LocalTemp LocalKind = iota
	LocalArg
	LocalReturnPointer
)

// LocalInfoKind is the variant of a [LocalInfo].
type LocalInfoKind uint8

const (
	// LocalBoring: nothing interesting.
	LocalBoring LocalInfoKind = iota
	// LocalUser: a user variable or parameter; Binding says how it was
	// bound.
	LocalUser
	// LocalStaticRef: a temporary holding a reference to static Def
	// (IsThreadLocal for thread locals).
	LocalStaticRef
	// LocalConstRef: a temporary holding a reference to const Def.
	LocalConstRef
	// LocalAggregateTemp: a temporary for an aggregate field.
	LocalAggregateTemp
	// LocalBlockTailTemp: a temporary of a block tail expression;
	// TailResultIgnored says whether the block's value is unused.
	LocalBlockTailTemp
	// LocalIfThenRescopeTemp: a temporary of an `if let` scrutinee
	// subject to edition 2024 rescoping.
	LocalIfThenRescopeTemp
	// LocalDerefTemp: a temporary written only by CopyForDeref and read
	// only through a deref.
	LocalDerefTemp
)

// BindingFormKind is how a user local was bound (rustc BindingForm).
type BindingFormKind uint8

const (
	// BindingVar: `let`/pattern binding or parameter; ByRef says whether
	// it is a `ref` binding.
	BindingVar BindingFormKind = iota
	// BindingImplicitSelf: the implicit `self` parameter.
	BindingImplicitSelf
	// BindingRefForGuard: the reference to a binding used in a match
	// guard.
	BindingRefForGuard
)

// LocalInfo is extra information about a local (rustc LocalInfo, reduced
// to what MIR passes and the printer use; borrowck diagnostics data is
// dropped).
type LocalInfo struct {
	Kind              LocalInfoKind
	Binding           BindingFormKind
	ByRef             bool
	Def               base.DefId
	IsThreadLocal     bool
	TailResultIgnored bool
	Span              base.Span
}

// LocalDecl declares a local (rustc LocalDecl; user type annotations are
// not modelled).
type LocalDecl struct {
	Mutability ty.Mutability
	Ty         *ty.Ty
	SourceInfo SourceInfo
	Info       LocalInfo
}

// NewLocalDecl returns a mutable boring local of type t.
func NewLocalDecl(t *ty.Ty, span base.Span) LocalDecl {
	return LocalDecl{Mutability: ty.Mut, Ty: t, SourceInfo: OutermostSourceInfo(span)}
}

// Immutable returns d marked immutable.
func (d LocalDecl) Immutable() LocalDecl { d.Mutability = ty.Immut; return d }

// IsUserVariable reports whether the local is a user variable.
func (d *LocalDecl) IsUserVariable() bool { return d.Info.Kind == LocalUser }

// IsDerefTemp reports whether the local is a deref temporary.
func (d *LocalDecl) IsDerefTemp() bool { return d.Info.Kind == LocalDerefTemp }

// IsRefToStatic reports whether the local holds a reference to a static.
func (d *LocalDecl) IsRefToStatic() bool { return d.Info.Kind == LocalStaticRef }

// IsRefToThreadLocal reports whether the local holds a reference to a
// thread local.
func (d *LocalDecl) IsRefToThreadLocal() bool {
	return d.Info.Kind == LocalStaticRef && d.Info.IsThreadLocal
}

// VarDebugInfoFragment says which part of a composite variable a debug
// entry covers.
type VarDebugInfoFragment struct {
	Ty         *ty.Ty
	Projection []PlaceElem
}

// VarDebugInfo names a user variable and where its value lives (rustc
// VarDebugInfo). Value is a place unless Const is set.
type VarDebugInfo struct {
	Name       string
	SourceInfo SourceInfo
	Composite  *VarDebugInfoFragment
	Place      Place
	Const      *ConstOperand
	// ArgumentIndex is the 1-based parameter index, 0 if not a
	// parameter.
	ArgumentIndex uint16
}

// InlinedCall records the callee and call site of an inlined scope.
type InlinedCall struct {
	Instance ty.Instance
	CallSite base.Span
}

// SourceScopeData is a lexical scope, kept for the call-site tracking of
// inlined code (`#[track_caller]` locations, panic locations).
type SourceScopeData struct {
	Span        base.Span
	ParentScope SourceScope
	// Inlined is set on the root scope of an inlined callee.
	Inlined *InlinedCall
	// InlinedParentScope is the nearest enclosing scope that is the root
	// of an inlined callee, or NoSourceScope.
	InlinedParentScope SourceScope
}

// BasicBlockData is a basic block: statements and a terminator.
type BasicBlockData struct {
	Statements []Statement
	Terminator *Terminator
	IsCleanup  bool
}

// Term returns the terminator; it must be set.
func (b *BasicBlockData) Term() *Terminator {
	if b.Terminator == nil {
		base.Bugf("mir: block has no terminator")
	}
	return b.Terminator
}

// BasicBlocks is the block list of a body with lazily computed CFG caches
// (rustc BasicBlocks). Reading through [BasicBlocks.Get] / [BasicBlocks.Len]
// is safe from many goroutines. Any change to blocks or terminators must go
// through [BasicBlocks.Mut] (or be followed by Invalidate), which drops the
// caches.
type BasicBlocks struct {
	blocks []BasicBlockData
	cache  *cfgCache
}

type cfgCache struct {
	predOnce sync.Once
	preds    [][]BasicBlock
	rpoOnce  sync.Once
	rpo      []BasicBlock
	domOnce  sync.Once
	dom      *Dominators
}

// NewBasicBlocks wraps blocks.
func NewBasicBlocks(blocks []BasicBlockData) BasicBlocks {
	return BasicBlocks{blocks: blocks, cache: new(cfgCache)}
}

// Len returns the number of blocks.
func (b *BasicBlocks) Len() int { return len(b.blocks) }

// Get returns block bb for reading.
func (b *BasicBlocks) Get(bb BasicBlock) *BasicBlockData { return &b.blocks[bb] }

// All returns the blocks for reading.
func (b *BasicBlocks) All() []BasicBlockData { return b.blocks }

// Mut returns the blocks for modification and invalidates the CFG caches
// (rustc as_mut).
func (b *BasicBlocks) Mut() []BasicBlockData {
	b.cache = new(cfgCache)
	return b.blocks
}

// Push appends a block, invalidating the caches, and returns its index.
func (b *BasicBlocks) Push(d BasicBlockData) BasicBlock {
	b.cache = new(cfgCache)
	b.blocks = append(b.blocks, d)
	return BasicBlock(len(b.blocks) - 1)
}

// SetBlocks replaces all blocks, invalidating the caches.
func (b *BasicBlocks) SetBlocks(blocks []BasicBlockData) {
	b.cache = new(cfgCache)
	b.blocks = blocks
}

// Invalidate drops the CFG caches after an in-place change made through
// pointers obtained earlier.
func (b *BasicBlocks) Invalidate() { b.cache = new(cfgCache) }

// Predecessors returns the predecessors of every block (rustc
// predecessors), each list in order of discovery, cached.
func (b *BasicBlocks) Predecessors() [][]BasicBlock {
	c := b.cache
	c.predOnce.Do(func() { c.preds = computePredecessors(b.blocks) })
	return c.preds
}

// ReversePostorder returns the reverse postorder of the blocks reachable
// from the start block (rustc reverse_postorder), cached.
func (b *BasicBlocks) ReversePostorder() []BasicBlock {
	c := b.cache
	c.rpoOnce.Do(func() {
		po := Postorder(b)
		rpo := make([]BasicBlock, len(po))
		for i, bb := range po {
			rpo[len(po)-1-i] = bb
		}
		c.rpo = rpo
	})
	return c.rpo
}

// Dominators returns the dominator tree of the CFG (rustc dominators),
// cached.
func (b *BasicBlocks) Dominators() *Dominators {
	c := b.cache
	c.domOnce.Do(func() { c.dom = ComputeDominators(b) })
	return c.dom
}

// IsCfgCyclic reports whether the CFG has a cycle reachable from start.
func (b *BasicBlocks) IsCfgCyclic() bool {
	n := len(b.blocks)
	if n == 0 {
		return false
	}
	state := make([]uint8, n) // 0 unvisited, 1 on stack, 2 done
	type frame struct {
		bb   BasicBlock
		succ []BasicBlock
		i    int
	}
	stack := []frame{{StartBlock, Successors(b.blocks[0].Term()), 0}}
	state[0] = 1
	for len(stack) > 0 {
		f := &stack[len(stack)-1]
		if f.i == len(f.succ) {
			state[f.bb] = 2
			stack = stack[:len(stack)-1]
			continue
		}
		s := f.succ[f.i]
		f.i++
		switch state[s] {
		case 1:
			return true
		case 0:
			state[s] = 1
			stack = append(stack, frame{s, Successors(b.blocks[s].Term()), 0})
		}
	}
	return false
}

func computePredecessors(blocks []BasicBlockData) [][]BasicBlock {
	preds := make([][]BasicBlock, len(blocks))
	var buf [8]BasicBlock
	for i := range blocks {
		if blocks[i].Terminator == nil {
			continue
		}
		for _, s := range AppendSuccessors(buf[:0], blocks[i].Terminator) {
			preds[s] = append(preds[s], BasicBlock(i))
		}
	}
	return preds
}

// Body is the MIR of a function, constant, static, promoted or shim (rustc
// Body). Bodies returned by queries are shared and immutable: a pass that
// changes a body works on [Body.Clone].
type Body struct {
	BasicBlocks BasicBlocks
	Phase       MirPhase
	Source      MirSource
	// SourceScopes; scope 0 is the outermost scope.
	SourceScopes []SourceScopeData
	Coroutine    *CoroutineInfo
	// LocalDecls: return place, ArgCount arguments, then variables and
	// temporaries.
	LocalDecls []LocalDecl
	ArgCount   int
	// SpreadArg is the local whose tuple type is spread into separate
	// arguments for "rust-call" functions, or NoLocal.
	SpreadArg    Local
	VarDebugInfo []VarDebugInfo
	Span         base.Span
	// RequiredConsts are constants that must evaluate successfully for
	// the body to be valid; set by the required-consts pass.
	RequiredConsts []ConstOperand
	// MentionedItems are items that must be collected for the body;
	// set by the mentioned-items pass.
	MentionedItems []Spanned[MentionedItem]
	// IsPolymorphic reports whether the body mentions generic
	// parameters.
	IsPolymorphic bool
}

// NewBody returns a body in phase Built (rustc Body::new). There must be
// at least ArgCount+1 locals.
func NewBody(source MirSource, blocks []BasicBlockData, scopes []SourceScopeData, locals []LocalDecl, argCount int, debugInfo []VarDebugInfo, span base.Span, coroutine *CoroutineInfo) *Body {
	if len(locals) <= argCount {
		base.Bugf("mir: expected at least %d locals, got %d", argCount+1, len(locals))
	}
	b := &Body{
		BasicBlocks:  NewBasicBlocks(blocks),
		Source:       source,
		SourceScopes: scopes,
		Coroutine:    coroutine,
		LocalDecls:   locals,
		ArgCount:     argCount,
		SpreadArg:    NoLocal,
		VarDebugInfo: debugInfo,
		Span:         span,
	}
	b.IsPolymorphic = b.HasParam()
	return b
}

// NewCfgOnlyBody returns a body with only blocks (rustc new_cfg_only), for
// graph algorithms and tests.
func NewCfgOnlyBody(blocks []BasicBlockData) *Body {
	return &Body{BasicBlocks: NewBasicBlocks(blocks), SpreadArg: NoLocal}
}

// Block returns block bb for reading.
func (b *Body) Block(bb BasicBlock) *BasicBlockData { return b.BasicBlocks.Get(bb) }

// LocalKind classifies l.
func (b *Body) LocalKind(l Local) LocalKind {
	switch {
	case l == ReturnPlace:
		return LocalReturnPointer
	case int(l) <= b.ArgCount:
		return LocalArg
	}
	return LocalTemp
}

// ReturnTy returns the type of the return place.
func (b *Body) ReturnTy() *ty.Ty { return b.LocalDecls[ReturnPlace].Ty }

// Args returns the argument locals 1..=ArgCount.
func (b *Body) Args() []Local {
	ls := make([]Local, b.ArgCount)
	for i := range ls {
		ls[i] = Local(i + 1)
	}
	return ls
}

// VarsAndTemps returns the first and one-past-last local that is neither
// the return place nor an argument.
func (b *Body) VarsAndTemps() (Local, Local) {
	return Local(b.ArgCount + 1), Local(len(b.LocalDecls))
}

// SourceInfoAt returns the source info of the statement or terminator at
// loc.
func (b *Body) SourceInfoAt(loc Location) SourceInfo {
	bd := b.Block(loc.Block)
	if loc.StatementIndex < len(bd.Statements) {
		return bd.Statements[loc.StatementIndex].SourceInfo
	}
	if loc.StatementIndex != len(bd.Statements) {
		base.Bugf("mir: location %v out of range", loc)
	}
	return bd.Term().SourceInfo
}

// TerminatorLoc returns the location of bb's terminator.
func (b *Body) TerminatorLoc(bb BasicBlock) Location {
	return Location{bb, len(b.Block(bb).Statements)}
}

// StmtAt returns the statement at loc, or nil and the terminator.
func (b *Body) StmtAt(loc Location) (*Statement, *Terminator) {
	bd := b.Block(loc.Block)
	if loc.StatementIndex < len(bd.Statements) {
		return &bd.Statements[loc.StatementIndex], nil
	}
	return nil, bd.Term()
}

// YieldTy returns the coroutine yield type, or nil.
func (b *Body) YieldTy() *ty.Ty {
	if b.Coroutine == nil {
		return nil
	}
	return b.Coroutine.YieldTy
}

// ResumeTy returns the coroutine resume type, or nil.
func (b *Body) ResumeTy() *ty.Ty {
	if b.Coroutine == nil {
		return nil
	}
	return b.Coroutine.ResumeTy
}

// CoroutineLayoutRaw returns the coroutine layout computed by the
// coroutine transform, or nil.
func (b *Body) CoroutineLayoutRaw() *CoroutineLayout {
	if b.Coroutine == nil {
		return nil
	}
	return b.Coroutine.CoroutineLayout
}

// CoroutineDrop returns the coroutine drop shim, or nil.
func (b *Body) CoroutineDrop() *Body {
	if b.Coroutine == nil {
		return nil
	}
	return b.Coroutine.CoroutineDrop
}

// CoroutineKind returns the coroutine kind; the zero value if b is not a
// coroutine.
func (b *Body) CoroutineKind() ty.CoroutineKind {
	if b.Coroutine == nil {
		return ty.CoroutineKind{}
	}
	return b.Coroutine.CoroutineKind
}

// InlinedCallOf returns the inlined call scope s belongs to, walking to
// the nearest inlined root, or nil (used for `#[track_caller]` locations).
func (b *Body) InlinedCallOf(s SourceScope) *InlinedCall {
	for s != NoSourceScope && int(s) < len(b.SourceScopes) {
		d := &b.SourceScopes[s]
		if d.Inlined != nil {
			return d.Inlined
		}
		s = d.InlinedParentScope
	}
	return nil
}

// HasParam reports whether any type in the body mentions a generic
// parameter (rustc has_non_region_param).
func (b *Body) HasParam() bool {
	found := false
	VisitTypes(b, func(t *ty.Ty) bool {
		if t.Flags()&ty.HasParam != 0 {
			found = true
			return false
		}
		return true
	}, func(c *ty.Const) bool {
		if c.HasParam() {
			found = true
			return false
		}
		return true
	})
	return found
}

// Clone returns a deep copy of b that can be modified without affecting
// b (the replacement for rustc's Steal: passes clone the input body).
// Interned data (types, projections, allocations) and the coroutine drop
// shim bodies are shared.
func (b *Body) Clone() *Body {
	c := *b
	blocks := make([]BasicBlockData, b.BasicBlocks.Len())
	for i, bd := range b.BasicBlocks.All() {
		blocks[i] = bd.Clone()
	}
	c.BasicBlocks = NewBasicBlocks(blocks)
	c.SourceScopes = cloneSlice(b.SourceScopes)
	for i := range c.SourceScopes {
		if in := c.SourceScopes[i].Inlined; in != nil {
			cp := *in
			c.SourceScopes[i].Inlined = &cp
		}
	}
	c.LocalDecls = cloneSlice(b.LocalDecls)
	c.VarDebugInfo = cloneSlice(b.VarDebugInfo)
	for i := range c.VarDebugInfo {
		v := &c.VarDebugInfo[i]
		if v.Composite != nil {
			f := VarDebugInfoFragment{Ty: v.Composite.Ty, Projection: cloneSlice(v.Composite.Projection)}
			v.Composite = &f
		}
		v.Const = cloneConstOperand(v.Const)
	}
	c.RequiredConsts = cloneSlice(b.RequiredConsts)
	c.MentionedItems = cloneSlice(b.MentionedItems)
	if b.Coroutine != nil {
		ci := *b.Coroutine
		if l := ci.CoroutineLayout; l != nil {
			cl := *l
			cl.FieldTys = cloneSlice(l.FieldTys)
			cl.VariantFields = make([][]CoroutineSavedLocal, len(l.VariantFields))
			for i, f := range l.VariantFields {
				cl.VariantFields[i] = cloneSlice(f)
			}
			cl.VariantSourceInfo = cloneSlice(l.VariantSourceInfo)
			ci.CoroutineLayout = &cl
		}
		c.Coroutine = &ci
	}
	return &c
}

func cloneSlice[T any](s []T) []T {
	if s == nil {
		return nil
	}
	return append(make([]T, 0, len(s)), s...)
}

func cloneConstOperand(c *ConstOperand) *ConstOperand {
	if c == nil {
		return nil
	}
	cp := *c
	return &cp
}

// CloneOperand returns op with its constant (if any) copied, so that the
// copy can be mutated independently.
func CloneOperand(op Operand) Operand {
	op.Const = cloneConstOperand(op.Const)
	return op
}

func cloneOperands(ops []Operand) []Operand {
	out := cloneSlice(ops)
	for i := range out {
		out[i].Const = cloneConstOperand(out[i].Const)
	}
	return out
}

func cloneArgs(args []Spanned[Operand]) []Spanned[Operand] {
	out := cloneSlice(args)
	for i := range out {
		out[i].Node.Const = cloneConstOperand(out[i].Node.Const)
	}
	return out
}

// Clone returns a deep copy of the block.
func (b *BasicBlockData) Clone() BasicBlockData {
	c := BasicBlockData{IsCleanup: b.IsCleanup, Statements: make([]Statement, len(b.Statements))}
	for i, s := range b.Statements {
		c.Statements[i] = s.Clone()
	}
	if b.Terminator != nil {
		c.Terminator = &Terminator{SourceInfo: b.Terminator.SourceInfo, Kind: CloneTerminatorKind(b.Terminator.Kind)}
	}
	return c
}

// Clone returns a deep copy of the statement.
func (s Statement) Clone() Statement {
	if s.Rvalue != nil {
		s.Rvalue = CloneRvalue(s.Rvalue)
	}
	if s.Intrinsic != nil {
		in := *s.Intrinsic
		in.Src, in.Dst, in.Count = CloneOperand(in.Src), CloneOperand(in.Dst), CloneOperand(in.Count)
		s.Intrinsic = &in
	}
	return s
}

// CloneRvalue returns a deep copy of rv.
func CloneRvalue(rv Rvalue) Rvalue {
	switch rv := rv.(type) {
	case *Use:
		c := *rv
		c.Operand = CloneOperand(c.Operand)
		return &c
	case *Repeat:
		c := *rv
		c.Operand = CloneOperand(c.Operand)
		return &c
	case *Ref:
		c := *rv
		return &c
	case *ThreadLocalRef:
		c := *rv
		return &c
	case *RawPtr:
		c := *rv
		return &c
	case *Cast:
		c := *rv
		c.Operand = CloneOperand(c.Operand)
		return &c
	case *BinaryOp:
		c := *rv
		c.Lhs, c.Rhs = CloneOperand(c.Lhs), CloneOperand(c.Rhs)
		return &c
	case *UnaryOp:
		c := *rv
		c.Operand = CloneOperand(c.Operand)
		return &c
	case *Discriminant:
		c := *rv
		return &c
	case *Aggregate:
		k := *rv.Kind
		return &Aggregate{Kind: &k, Operands: cloneOperands(rv.Operands)}
	case *CopyForDeref:
		c := *rv
		return &c
	case *WrapUnsafeBinder:
		c := *rv
		c.Operand = CloneOperand(c.Operand)
		return &c
	case *Reborrow:
		c := *rv
		return &c
	}
	base.Bugf("mir: CloneRvalue of %T", rv)
	return nil
}

// CloneTerminatorKind returns a deep copy of k.
func CloneTerminatorKind(k TerminatorKind) TerminatorKind {
	switch k := k.(type) {
	case *Goto:
		c := *k
		return &c
	case *SwitchInt:
		c := *k
		c.Discr = CloneOperand(k.Discr)
		c.Targets = SwitchTargets{Values: cloneSlice(k.Targets.Values), Targets: cloneSlice(k.Targets.Targets)}
		return &c
	case *UnwindResume:
		return &UnwindResume{}
	case *UnwindTerminate:
		c := *k
		return &c
	case *Return:
		return &Return{}
	case *Unreachable:
		return &Unreachable{}
	case *Drop:
		c := *k
		return &c
	case *Call:
		c := *k
		c.Func = CloneOperand(k.Func)
		c.Args = cloneArgs(k.Args)
		return &c
	case *TailCall:
		c := *k
		c.Func = CloneOperand(k.Func)
		c.Args = cloneArgs(k.Args)
		return &c
	case *Assert:
		c := *k
		c.Cond = CloneOperand(k.Cond)
		m := *k.Msg
		m.A, m.B = CloneOperand(m.A), CloneOperand(m.B)
		c.Msg = &m
		return &c
	case *Yield:
		c := *k
		c.Value = CloneOperand(k.Value)
		return &c
	case *CoroutineDrop:
		return &CoroutineDrop{}
	case *InlineAsm:
		c := *k
		c.Operands = cloneSlice(k.Operands)
		for i := range c.Operands {
			op := &c.Operands[i]
			op.Value = CloneOperand(op.Value)
			op.Const = cloneConstOperand(op.Const)
		}
		c.Targets = cloneSlice(k.Targets)
		return &c
	}
	base.Bugf("mir: CloneTerminatorKind of %T", k)
	return nil
}

// AsmMacroOf converts the HIR asm macro kind.
func AsmMacroOf(m hir.AsmMacro) InlineAsmMacro {
	if m == hir.AsmMacroNakedAsm {
		return AsmMacroNakedAsm
	}
	return AsmMacroAsm
}

// ConstQualifs are the qualifs of a const item's final value used by
// promotion (rustc ConstQualifs).
type ConstQualifs struct {
	HasMutInterior    bool
	NeedsDrop         bool
	NeedsNonConstDrop bool
}

// WithPromoted is a body together with its promoted constants' bodies
// (rustc mir_promoted's result). The two are stolen separately: Body by
// mir_drops_elaborated_and_const_checked, Promoted by promoted_mir.
type WithPromoted struct {
	Body     *Steal[Body]
	Promoted *Steal[[]*Body]
}

// TrivialConst is the value of a constant whose body is trivially its
// value (rustc trivial_const's Some((ConstValue, Ty))).
type TrivialConst struct {
	Val ConstValue
	Ty  *ty.Ty
}
