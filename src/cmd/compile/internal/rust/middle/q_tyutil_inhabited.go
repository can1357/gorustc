package middle

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/ty"
)

// Inhabitedness (rustc_middle/src/ty/inhabitedness).

// InhabitedPredicateKind is the variant of an [InhabitedPredicate].
type InhabitedPredicateKind uint8

const (
	// InhabTrue: inhabited.
	InhabTrue InhabitedPredicateKind = iota
	// InhabFalse: uninhabited.
	InhabFalse
	// InhabConstIsZero: inhabited iff Const is zero (an array of
	// uninhabited elements).
	InhabConstIsZero
	// InhabNotInModule: uninhabited inside Module (a private uninhabited
	// field), inhabited elsewhere.
	InhabNotInModule
	// InhabNotInCrate: inhabited outside crate Crate (a
	// `#[non_exhaustive]` enum is inhabited for other crates); inside it,
	// the type's real predicate A applies. This replaces rustc's
	// "foreign non-exhaustive ADT" test, which depends on the local crate.
	InhabNotInCrate
	// InhabGenericType: inhabited iff Ty is (a parameter or alias).
	InhabGenericType
	// InhabOpaqueType: inhabited unless the hidden type of the opaque
	// (Def, Args) is known and uninhabited.
	InhabOpaqueType
	// InhabAnd: A and B.
	InhabAnd
	// InhabOr: A or B.
	InhabOr
)

// InhabitedPredicate says whether a type is inhabited, depending on
// generic arguments and on the module asking (rustc InhabitedPredicate).
// Values are immutable and shared.
type InhabitedPredicate struct {
	Kind   InhabitedPredicateKind
	Const  *ty.Const
	Module base.DefId
	Crate  base.CrateNum
	Ty     *ty.Ty
	Def    base.DefId
	Args   ty.GenericArgs
	A, B   *InhabitedPredicate
}

var (
	// InhabitedTrue is the predicate of inhabited types.
	InhabitedTrue = &InhabitedPredicate{Kind: InhabTrue}
	// InhabitedFalse is the predicate of uninhabited types.
	InhabitedFalse = &InhabitedPredicate{Kind: InhabFalse}
)

func (p *InhabitedPredicate) leafEq(q *InhabitedPredicate) bool {
	if p.Kind != q.Kind {
		return false
	}
	switch p.Kind {
	case InhabTrue, InhabFalse:
		return true
	case InhabConstIsZero:
		return p.Const == q.Const
	case InhabNotInModule:
		return p.Module == q.Module
	case InhabGenericType:
		return p.Ty == q.Ty
	}
	return false
}

// And returns p ∧ q, simplified.
func (p *InhabitedPredicate) And(tcx *Ctxt, q *InhabitedPredicate) *InhabitedPredicate {
	if r := p.reduceAnd(tcx, q); r != nil {
		return r
	}
	return &InhabitedPredicate{Kind: InhabAnd, A: p, B: q}
}

// Or returns p ∨ q, simplified.
func (p *InhabitedPredicate) Or(tcx *Ctxt, q *InhabitedPredicate) *InhabitedPredicate {
	if r := p.reduceOr(tcx, q); r != nil {
		return r
	}
	return &InhabitedPredicate{Kind: InhabOr, A: p, B: q}
}

// InhabitedAll returns the conjunction of ps.
func InhabitedAll(tcx *Ctxt, ps []*InhabitedPredicate) *InhabitedPredicate {
	r := InhabitedTrue
	for _, p := range ps {
		if p.Kind == InhabFalse {
			return InhabitedFalse
		}
		r = r.And(tcx, p)
	}
	return r
}

// InhabitedAny returns the disjunction of ps.
func InhabitedAny(tcx *Ctxt, ps []*InhabitedPredicate) *InhabitedPredicate {
	r := InhabitedFalse
	for _, p := range ps {
		if p.Kind == InhabTrue {
			return InhabitedTrue
		}
		r = r.Or(tcx, p)
	}
	return r
}

func (p *InhabitedPredicate) reduceAnd(tcx *Ctxt, q *InhabitedPredicate) *InhabitedPredicate {
	switch {
	case p.Kind == InhabTrue:
		return q
	case q.Kind == InhabTrue:
		return p
	case p.Kind == InhabFalse || q.Kind == InhabFalse:
		return InhabitedFalse
	case p.leafEq(q):
		return p
	case p.Kind == InhabNotInModule && q.Kind == InhabNotInModule:
		if tcx.IsDescendantOf(p.Module, q.Module) {
			return q
		}
		if tcx.IsDescendantOf(q.Module, p.Module) {
			return p
		}
	}
	and, c := p, q
	if and.Kind != InhabAnd {
		and, c = q, p
	}
	if and.Kind == InhabAnd {
		if ac := and.A.reduceAnd(tcx, c); ac != nil {
			return ac.And(tcx, and.B)
		}
		if bc := and.B.reduceAnd(tcx, c); bc != nil {
			return &InhabitedPredicate{Kind: InhabAnd, A: and.A, B: bc}
		}
	}
	return nil
}

func (p *InhabitedPredicate) reduceOr(tcx *Ctxt, q *InhabitedPredicate) *InhabitedPredicate {
	switch {
	case p.Kind == InhabTrue || q.Kind == InhabTrue:
		return InhabitedTrue
	case p.Kind == InhabFalse:
		return q
	case q.Kind == InhabFalse:
		return p
	case p.leafEq(q):
		return p
	case p.Kind == InhabNotInModule && q.Kind == InhabNotInModule:
		if tcx.IsDescendantOf(p.Module, q.Module) {
			return p
		}
		if tcx.IsDescendantOf(q.Module, p.Module) {
			return q
		}
	}
	or, c := p, q
	if or.Kind != InhabOr {
		or, c = q, p
	}
	if or.Kind == InhabOr {
		if ac := or.A.reduceOr(tcx, c); ac != nil {
			return ac.Or(tcx, or.B)
		}
		if bc := or.B.reduceOr(tcx, c); bc != nil {
			return &InhabitedPredicate{Kind: InhabOr, A: or.A, B: bc}
		}
	}
	return nil
}

// Instantiate replaces generic types in p by their predicates under args
// (rustc InhabitedPredicate::instantiate).
func (p *InhabitedPredicate) Instantiate(tcx *Ctxt, args ty.GenericArgs) *InhabitedPredicate {
	if r := p.instantiateOpt(tcx, args); r != nil {
		return r
	}
	return p
}

func (p *InhabitedPredicate) instantiateOpt(tcx *Ctxt, args ty.GenericArgs) *InhabitedPredicate {
	switch p.Kind {
	case InhabConstIsZero:
		c := ty.Instantiate(p.Const, args)
		if n, ok := c.TryToTargetUsize(); ok {
			if n == 0 {
				return InhabitedTrue
			}
			return InhabitedFalse
		}
		return &InhabitedPredicate{Kind: InhabConstIsZero, Const: c}
	case InhabGenericType:
		return tcx.InhabitedPredicate(ty.Instantiate(p.Ty, args))
	case InhabNotInCrate:
		if a := p.A.instantiateOpt(tcx, args); a != nil {
			return &InhabitedPredicate{Kind: InhabNotInCrate, Crate: p.Crate, A: a}
		}
		return nil
	case InhabAnd:
		a := p.A.instantiateOpt(tcx, args)
		switch {
		case a == nil:
			if b := p.B.instantiateOpt(tcx, args); b != nil {
				return p.A.And(tcx, b)
			}
			return nil
		case a.Kind == InhabFalse:
			return InhabitedFalse
		}
		b := p.B.instantiateOpt(tcx, args)
		if b == nil {
			b = p.B
		}
		return a.And(tcx, b)
	case InhabOr:
		a := p.A.instantiateOpt(tcx, args)
		switch {
		case a == nil:
			if b := p.B.instantiateOpt(tcx, args); b != nil {
				return p.A.Or(tcx, b)
			}
			return nil
		case a.Kind == InhabTrue:
			return InhabitedTrue
		}
		b := p.B.instantiateOpt(tcx, args)
		if b == nil {
			b = p.B
		}
		return a.Or(tcx, b)
	case InhabOpaqueType:
		base.Bugf("middle: unexpected OpaqueType in InhabitedPredicate")
	}
	return nil
}

// inhabEval evaluates predicates (rustc apply_inner).
type inhabEval struct {
	tcx    *Ctxt
	env    ty.TypingEnv
	stack  []*ty.Ty
	module base.DefId // valid: the asking module
	crate  base.CrateNum
	// ignoreModule: NotInModule predicates evaluate to uninhabited.
	ignoreModule bool
	// anyModule: NotInModule predicates make the evaluation fail.
	anyModule bool
	failed    bool
	reveal    func(def base.DefId, args ty.GenericArgs) (*ty.Ty, bool)
}

func (e *inhabEval) apply(p *InhabitedPredicate) bool {
	switch p.Kind {
	case InhabFalse:
		return false
	case InhabTrue:
		return true
	case InhabConstIsZero:
		n, ok := p.Const.TryToTargetUsize()
		return !ok || n == 0
	case InhabNotInModule:
		switch {
		case e.ignoreModule:
			return false
		case e.anyModule:
			e.failed = true
			return true
		}
		return !e.tcx.IsDescendantOf(e.module, p.Module)
	case InhabNotInCrate:
		if e.crate != p.Crate {
			return true
		}
		return e.apply(p.A)
	case InhabGenericType:
		var np *InhabitedPredicate
		if t, ok := e.tcx.TryNormalizeErasingRegions(e.env, p.Ty); ok {
			np = e.tcx.InhabitedPredicate(t)
		} else {
			np = p
		}
		if np.Kind == InhabGenericType {
			// No more information than we started with.
			return true
		}
		return e.applyNested(p.Ty, np)
	case InhabOpaqueType:
		if e.reveal == nil {
			return true
		}
		t, ok := e.reveal(p.Def, p.Args)
		if !ok {
			return true
		}
		return e.applyNested(t, e.tcx.InhabitedPredicate(t))
	case InhabAnd:
		return e.apply(p.A) && e.apply(p.B)
	case InhabOr:
		return e.apply(p.A) || e.apply(p.B)
	}
	base.Bugf("middle: bad InhabitedPredicate kind %d", p.Kind)
	return false
}

func (e *inhabEval) applyNested(t *ty.Ty, p *InhabitedPredicate) bool {
	for _, s := range e.stack {
		if s == t {
			// Cyclic when monomorphized; this errors later.
			return true
		}
	}
	e.stack = append(e.stack, t)
	r := e.apply(p)
	e.stack = e.stack[:len(e.stack)-1]
	return r
}

// Apply reports whether the predicate's type is inhabited in env as seen
// from module (rustc InhabitedPredicate::apply).
func (p *InhabitedPredicate) Apply(tcx *Ctxt, env ty.TypingEnv, module base.DefId) bool {
	e := &inhabEval{tcx: tcx, env: env, module: module, crate: module.Krate}
	return e.apply(p)
}

// ApplyRevealingOpaque is [InhabitedPredicate.Apply] revealing opaque
// types with reveal when it knows their hidden type.
func (p *InhabitedPredicate) ApplyRevealingOpaque(tcx *Ctxt, env ty.TypingEnv, module base.DefId,
	reveal func(def base.DefId, args ty.GenericArgs) (*ty.Ty, bool)) bool {
	e := &inhabEval{tcx: tcx, env: env, module: module, crate: module.Krate, reveal: reveal}
	return e.apply(p)
}

// ApplyAnyModule is [InhabitedPredicate.Apply] for code in crate local
// without a module: ok is false if the answer depends on the module.
func (p *InhabitedPredicate) ApplyAnyModule(tcx *Ctxt, env ty.TypingEnv, local base.CrateNum) (inhabited, ok bool) {
	e := &inhabEval{tcx: tcx, env: env, crate: local, anyModule: true}
	r := e.apply(p)
	return r, !e.failed
}

// ApplyIgnoreModule is [InhabitedPredicate.Apply] treating privately
// uninhabited types as uninhabited, for code in crate local.
func (p *InhabitedPredicate) ApplyIgnoreModule(tcx *Ctxt, env ty.TypingEnv, local base.CrateNum) bool {
	e := &inhabEval{tcx: tcx, env: env, crate: local, ignoreModule: true}
	return e.apply(p)
}

// InhabitedPredicate returns the inhabitedness predicate of t (rustc
// Ty::inhabited_predicate). t must not contain inference variables.
func (tcx *Ctxt) InhabitedPredicate(t *ty.Ty) *InhabitedPredicate {
	switch t.Kind() {
	case ty.Adt:
		a := t.AdtDef()
		if a.IsUnion() {
			// Unions are always considered inhabited.
			return InhabitedTrue
		}
		p := InhabitedPredicateTypeQuery.Get(tcx, t)
		if a.IsVariantListNonExhaustive() && p.Kind != InhabTrue {
			// Non-exhaustive enums of other crates are inhabited.
			return &InhabitedPredicate{Kind: InhabNotInCrate, Crate: a.Did.Krate, A: p}
		}
		return p
	case ty.Never:
		return InhabitedFalse
	case ty.Param:
		return &InhabitedPredicate{Kind: InhabGenericType, Ty: t}
	case ty.Alias:
		if t.AliasKind() == ty.Opaque {
			a := t.Alias()
			return &InhabitedPredicate{Kind: InhabOpaqueType, Def: a.Def, Args: a.Args}
		}
		return &InhabitedPredicate{Kind: InhabGenericType, Ty: t}
	case ty.Tuple:
		if t.TupleFields().Len() == 0 {
			return InhabitedTrue
		}
		return InhabitedPredicateTypeQuery.Get(tcx, t)
	case ty.Array:
		return InhabitedPredicateTypeQuery.Get(tcx, t)
	}
	// References and other types are inhabited.
	return InhabitedTrue
}

// IsInhabitedFrom reports whether t is visibly inhabited from module
// (rustc Ty::is_inhabited_from).
func (tcx *Ctxt) IsInhabitedFrom(t *ty.Ty, module base.DefId, env ty.TypingEnv) bool {
	return tcx.InhabitedPredicate(t).Apply(tcx, env, module)
}

// IsPrivatelyUninhabited reports whether t is uninhabited regardless of
// visibility, for code in crate local (rustc Ty::is_privately_uninhabited).
func (tcx *Ctxt) IsPrivatelyUninhabited(t *ty.Ty, env ty.TypingEnv, local base.CrateNum) bool {
	return !tcx.InhabitedPredicate(t).ApplyIgnoreModule(tcx, env, local)
}

// IsOpsemInhabited reports whether t may have valid values at the
// operational-semantics level; t must be monomorphic and normalized (rustc
// Ty::is_opsem_inhabited).
func (tcx *Ctxt) IsOpsemInhabited(t *ty.Ty, env ty.TypingEnv) bool {
	c := &OpsemInhabitedCtx{Tcx: tcx, Env: env}
	return c.IsInhabitedTy(t)
}

// OpsemInhabitedCtx computes opsem inhabitedness (rustc
// OpsemInhabitedCtx). Seen is nil outside the
// is_opsem_inhabited_adt_cached query.
type OpsemInhabitedCtx struct {
	Tcx       *Ctxt
	Env       ty.TypingEnv
	Seen      map[base.DefId]bool
	StopAtRef bool
}

// IsInhabitedTy reports whether t is opsem-inhabited.
func (c *OpsemInhabitedCtx) IsInhabitedTy(t *ty.Ty) bool {
	switch t.Kind() {
	case ty.Int, ty.Uint, ty.Float, ty.Bool, ty.Char, ty.Str, ty.Foreign, ty.RawPtr, ty.FnPtr,
		ty.FnDef, ty.Dynamic, ty.Slice, ty.Error:
		return true
	case ty.Never:
		return false
	case ty.Ref:
		if c.StopAtRef {
			return true
		}
		return c.IsInhabitedTy(t.Elem())
	case ty.Tuple:
		return c.all(t.TupleFields().Slice())
	case ty.Array:
		n, ok := t.ArrayLen().TryToTargetUsize()
		if !ok {
			base.Bugf("middle: non-normalized array length in IsOpsemInhabited: %v", t)
		}
		return n == 0 || c.IsInhabitedTy(t.Elem())
	case ty.Pat:
		return c.IsInhabitedTy(t.Elem())
	case ty.Closure:
		return c.all(t.ClosureArgs().UpvarTys())
	case ty.Coroutine:
		return c.all(t.CoroutineArgs().UpvarTys())
	case ty.CoroutineClosure:
		return c.all(t.CoroutineClosureArgs().UpvarTys())
	case ty.Adt:
		return c.IsInhabitedAdtTy(t)
	}
	base.Bugf("middle: non-normalized type in IsOpsemInhabited: %v", t)
	return false
}

func (c *OpsemInhabitedCtx) all(tys []*ty.Ty) bool {
	for _, t := range tys {
		if !c.IsInhabitedTy(t) {
			return false
		}
	}
	return true
}

// IsInhabitedAdtTy reports whether ADT type t is opsem-inhabited: some
// variant has only inhabited fields.
func (c *OpsemInhabitedCtx) IsInhabitedAdtTy(t *ty.Ty) bool {
	a := t.AdtDef()
	if a.IsUnion() {
		return true
	}
	if c.Seen == nil {
		return IsOpsemInhabitedAdtCachedQuery.Get(c.Tcx, TyInput{c.Env, t})
	}
	newAdt := !c.Seen[a.Did]
	c.Seen[a.Did] = true
	prev := c.StopAtRef
	c.StopAtRef = c.StopAtRef || !newAdt
	inhabited := false
	for vi := range a.Variants {
		all := true
		for _, f := range a.Variants[vi].Fields {
			ft := c.Tcx.TypeOfInstantiated(f.Did, t.Args())
			n, ok := c.Tcx.TryNormalizeErasingRegions(c.Env, ft)
			if ok && !c.IsInhabitedTy(n) {
				all = false
				break
			}
		}
		if all {
			inhabited = true
			break
		}
	}
	c.StopAtRef = prev
	if newAdt {
		delete(c.Seen, a.Did)
	}
	return inhabited
}

// InhabitedPredicateForDef returns the inhabitedness of struct, enum or
// variant def in terms of its generics.
func (tcx *Ctxt) InhabitedPredicateForDef(def base.DefId) *InhabitedPredicate {
	return InhabitedPredicateForDefQuery.Get(tcx, def)
}
