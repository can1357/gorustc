package ty

import (
	"cmd/compile/internal/rust/base"
)

// SimplifiedTypeKind is the variant of a [SimplifiedType].
type SimplifiedTypeKind uint8

const (
	SimpBool SimplifiedTypeKind = iota
	SimpChar
	SimpInt
	SimpUint
	SimpFloat
	SimpAdt
	SimpForeign
	SimpStr
	SimpArray
	SimpSlice
	SimpRef
	SimpPtr
	SimpNever
	SimpTuple
	// SimpMarkerTraitObject: a trait object without a non-auto principal.
	SimpMarkerTraitObject
	SimpTrait
	SimpClosure
	SimpCoroutine
	SimpCoroutineWitness
	SimpFunction
	SimpPlaceholder
	SimpError
)

// SimplifiedType is the outermost injective layer of a type (rustc
// fast_reject::SimplifiedType). It is comparable. Sub holds the
// IntTy/UintTy/FloatTy/Mutability, N the tuple length or fn arity, Def the
// ADT/foreign/trait/closure/coroutine def.
type SimplifiedType struct {
	Kind SimplifiedTypeKind
	Sub  uint8
	N    int
	Def  base.DefId
}

// TreatParams says how SimplifyType treats type parameters.
type TreatParams uint8

const (
	// TreatParamsInstantiateWithInfer treats parameters (and aliases) as
	// inference variables: the right mode for storing impls by self type.
	TreatParamsInstantiateWithInfer TreatParams = iota
	// TreatParamsAsRigid treats parameters, and aliases without inference
	// variables, as placeholders: the right mode for lookup.
	TreatParamsAsRigid
)

// AutoTraitEnv answers whether a trait is an auto trait (needed to simplify
// trait objects).
type AutoTraitEnv interface {
	TraitIsAuto(def base.DefId) bool
}

// SimplifyType returns the simplified type of t, or false if t may unify
// with types of any shape (rustc simplify_type). Trait objects whose
// principal is an auto trait need [SimplifyTypeEnv]; this variant treats
// every principal as a non-auto trait.
func SimplifyType(t *Ty, treat TreatParams) (SimplifiedType, bool) {
	return SimplifyTypeEnv(nil, t, treat)
}

// SimplifyTypeEnv is [SimplifyType] with access to auto-trait information.
// env may be nil (principals are then taken to be non-auto traits, which
// is always the case for well-formed trait objects).
func SimplifyTypeEnv(env AutoTraitEnv, t *Ty, treat TreatParams) (SimplifiedType, bool) {
	switch t.kind {
	case Bool:
		return SimplifiedType{Kind: SimpBool}, true
	case Char:
		return SimplifiedType{Kind: SimpChar}, true
	case Int:
		return SimplifiedType{Kind: SimpInt, Sub: t.sub}, true
	case Uint:
		return SimplifiedType{Kind: SimpUint, Sub: t.sub}, true
	case Float:
		return SimplifiedType{Kind: SimpFloat, Sub: t.sub}, true
	case Adt:
		return SimplifiedType{Kind: SimpAdt, Def: t.def}, true
	case Str:
		return SimplifiedType{Kind: SimpStr}, true
	case Array:
		return SimplifiedType{Kind: SimpArray}, true
	case Slice:
		return SimplifiedType{Kind: SimpSlice}, true
	case Pat:
		return SimplifyTypeEnv(env, t.elem, treat)
	case RawPtr:
		return SimplifiedType{Kind: SimpPtr, Sub: t.sub}, true
	case Dynamic:
		if p, ok := t.Preds().PrincipalDefId(); ok && (env == nil || !env.TraitIsAuto(p)) {
			return SimplifiedType{Kind: SimpTrait, Def: p}, true
		}
		return SimplifiedType{Kind: SimpMarkerTraitObject}, true
	case Ref:
		return SimplifiedType{Kind: SimpRef, Sub: t.sub}, true
	case FnDef, Closure, CoroutineClosure:
		return SimplifiedType{Kind: SimpClosure, Def: t.def}, true
	case Coroutine:
		return SimplifiedType{Kind: SimpCoroutine, Def: t.def}, true
	case CoroutineWitness:
		return SimplifiedType{Kind: SimpCoroutineWitness, Def: t.def}, true
	case Never:
		return SimplifiedType{Kind: SimpNever}, true
	case Tuple:
		return SimplifiedType{Kind: SimpTuple, N: t.TupleFields().Len()}, true
	case FnPtr:
		return SimplifiedType{Kind: SimpFunction, N: len(t.FnSig().Inputs())}, true
	case Param:
		if treat == TreatParamsAsRigid {
			return SimplifiedType{Kind: SimpPlaceholder}, true
		}
		return SimplifiedType{}, false
	case Alias:
		if treat == TreatParamsAsRigid && !t.HasInfer() {
			return SimplifiedType{Kind: SimpPlaceholder}, true
		}
		return SimplifiedType{}, false
	case Foreign:
		return SimplifiedType{Kind: SimpForeign, Def: t.def}, true
	case Error:
		return SimplifiedType{Kind: SimpError}, true
	case Infer:
		return SimplifiedType{}, false
	}
	base.Bugf("ty: SimplifyType: bad kind %v", t.kind)
	return SimplifiedType{}, false
}

// DefId returns the def of an Adt, Foreign, Trait, Closure, Coroutine or
// CoroutineWitness simplified type.
func (s SimplifiedType) DefId() (base.DefId, bool) {
	switch s.Kind {
	case SimpAdt, SimpForeign, SimpTrait, SimpClosure, SimpCoroutine, SimpCoroutineWitness:
		return s.Def, true
	}
	return base.NoDef, false
}

// DeepReject decides quickly whether two types or argument lists may
// unify, treating parameters on each side as rigid or as inference
// variables (rustc DeepRejectCtxt). Aliases may unify with anything (the
// old solver never marks aliases rigid).
type DeepReject struct {
	InstantiateLHSWithInfer bool
	InstantiateRHSWithInfer bool
}

var (
	// RelateRigidRigid treats parameters on both sides as rigid.
	RelateRigidRigid = DeepReject{}
	// RelateInferInfer treats parameters on both sides as inference
	// variables (coherence).
	RelateInferInfer = DeepReject{true, true}
	// RelateRigidInfer treats obligation-side parameters as rigid and
	// impl-side parameters as inference variables (candidate assembly).
	RelateRigidInfer = DeepReject{false, true}
)

const deepRejectStartingDepth = 8

// ArgsMayUnify reports whether obligation args may unify with impl args.
func (d DeepReject) ArgsMayUnify(obligation, impl GenericArgs) bool {
	return d.argsMayUnify(obligation, impl, deepRejectStartingDepth)
}

// TypesMayUnify reports whether lhs may unify with rhs.
func (d DeepReject) TypesMayUnify(lhs, rhs *Ty) bool {
	return d.typesMayUnify(lhs, rhs, deepRejectStartingDepth)
}

// TypesMayUnifyWithDepth is TypesMayUnify with an explicit depth limit.
func (d DeepReject) TypesMayUnifyWithDepth(lhs, rhs *Ty, depth int) bool {
	return d.typesMayUnify(lhs, rhs, depth)
}

func (d DeepReject) argsMayUnify(obl, imp GenericArgs, depth int) bool {
	a, b := obl.Slice(), imp.Slice()
	for i := range a {
		if i >= len(b) {
			break
		}
		switch {
		case a[i].ty != nil && b[i].ty != nil:
			if !d.typesMayUnify(a[i].ty, b[i].ty, depth) {
				return false
			}
		case a[i].ct != nil && b[i].ct != nil:
			if !d.constsMayUnify(a[i].ct, b[i].ct) {
				return false
			}
		default:
			base.Bugf("ty: DeepReject: argument kind mismatch: %v %v", a[i], b[i])
		}
	}
	return true
}

func (d DeepReject) typesMayUnify(lhs, rhs *Ty, depth int) bool {
	if lhs == rhs {
		return true
	}
	switch rhs.kind {
	case Param:
		if d.InstantiateRHSWithInfer {
			return true
		}
	case Error, Alias:
		return true
	case Infer:
		return varAndTyMayUnify(rhs, lhs)
	}
	if depth == 0 {
		return true
	}
	depth--

	switch lhs.kind {
	case Ref:
		return rhs.kind == Ref && lhs.sub == rhs.sub && d.typesMayUnify(lhs.elem, rhs.elem, depth)
	case Adt:
		return rhs.kind == Adt && lhs.def == rhs.def && d.argsMayUnify(lhs.args, rhs.args, depth)
	case Param:
		return d.InstantiateLHSWithInfer || (rhs.kind == Param && lhs.idx == rhs.idx && lhs.ext == rhs.ext)
	case Infer:
		return varAndTyMayUnify(lhs, rhs)
	case Alias:
		return true
	case Int, Uint, Float, Str, Bool, Char, Never, Foreign:
		return lhs == rhs
	case Tuple:
		if rhs.kind != Tuple {
			return false
		}
		l, r := lhs.TupleFields().Slice(), rhs.TupleFields().Slice()
		if len(l) != len(r) {
			return false
		}
		for i := range l {
			if !d.typesMayUnify(l[i], r[i], depth) {
				return false
			}
		}
		return true
	case Array:
		return rhs.kind == Array && d.typesMayUnify(lhs.elem, rhs.elem, depth) &&
			d.constsMayUnify(lhs.ArrayLen(), rhs.ArrayLen())
	case RawPtr:
		return rhs.kind == RawPtr && lhs.sub == rhs.sub && d.typesMayUnify(lhs.elem, rhs.elem, depth)
	case Slice:
		return rhs.kind == Slice && d.typesMayUnify(lhs.elem, rhs.elem, depth)
	case Dynamic:
		if rhs.kind != Dynamic {
			return false
		}
		lp, lok := lhs.Preds().PrincipalDefId()
		rp, rok := rhs.Preds().PrincipalDefId()
		return lok == rok && lp == rp
	case FnPtr:
		if rhs.kind != FnPtr {
			return false
		}
		ls, rs := lhs.FnSig(), rhs.FnSig()
		if ls.abi != rs.abi || ls.safety != rs.safety || ls.cvariadic != rs.cvariadic || ls.splat != rs.splat {
			return false
		}
		l, r := ls.io.Slice(), rs.io.Slice()
		if len(l) != len(r) {
			return false
		}
		for i := range l {
			if !d.typesMayUnify(l[i], r[i], depth) {
				return false
			}
		}
		return true
	case FnDef, Closure, CoroutineClosure, Coroutine, CoroutineWitness:
		return rhs.kind == lhs.kind && lhs.def == rhs.def && d.argsMayUnify(lhs.args, rhs.args, depth)
	case Pat:
		return rhs.kind == Pat && d.typesMayUnify(lhs.elem, rhs.elem, depth)
	case Error:
		return true
	}
	base.Bugf("ty: DeepReject: bad kind %v", lhs.kind)
	return false
}

func (d DeepReject) constsMayUnify(lhs, rhs *Const) bool {
	switch rhs.kind {
	case ConstParam:
		if d.InstantiateRHSWithInfer {
			return true
		}
	case ConstUnevaluated, ConstError, ConstInfer:
		return true
	}
	switch lhs.kind {
	case ConstValue:
		return rhs.kind == ConstValue && lhs.val == rhs.val
	case ConstParam:
		return d.InstantiateLHSWithInfer || (rhs.kind == ConstParam && lhs.idx == rhs.idx && lhs.name == rhs.name)
	}
	return true // Unevaluated, Error, Infer
}

// IsKnownRigid reports whether t's outermost layer cannot change by
// inference or normalization (rustc is_known_rigid).
func (t *Ty) IsKnownRigid() bool {
	switch t.kind {
	case Bool, Char, Int, Uint, Float, Adt, Foreign, Str, Array, Pat, Slice, RawPtr, Ref, FnDef,
		FnPtr, Dynamic, Closure, CoroutineClosure, Coroutine, CoroutineWitness, Never, Tuple:
		return true
	}
	return false
}

func varAndTyMayUnify(v, t *Ty) bool {
	if !t.IsKnownRigid() {
		return true
	}
	switch InferKind(v.sub) {
	case IntVar:
		return t.IsIntegral()
	case FloatVar:
		return t.IsFloatingPoint()
	}
	return true
}
