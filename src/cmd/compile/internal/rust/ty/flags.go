package ty

// TypeFlags summarize what a type, const, argument list or predicate
// contains, so that folders and queries can skip work. They are computed
// once at interning time (rustc_type_ir::flags, minus region flags).
type TypeFlags uint32

const (
	// HasTyParam: contains a type parameter.
	HasTyParam TypeFlags = 1 << iota
	// HasCtParam: contains a const parameter.
	HasCtParam
	// HasTyInfer: contains a type inference variable (TyVar/IntVar/FloatVar).
	HasTyInfer
	// HasCtInfer: contains a const inference variable.
	HasCtInfer
	// HasTyProjection: contains a projection alias type.
	HasTyProjection
	// HasTyFreeAlias: contains a free (lazy) type alias.
	HasTyFreeAlias
	// HasTyOpaque: contains an opaque type.
	HasTyOpaque
	// HasTyInherent: contains an inherent associated type.
	HasTyInherent
	// HasCtProjection: contains an unevaluated constant.
	HasCtProjection
	// HasError: contains an Error type or const.
	HasError
	// HasTyFresh: contains a fresh type variable (FreshTy and friends).
	HasTyFresh
	// HasCtFresh: contains a fresh const variable.
	HasCtFresh
	// HasTyCoroutine: contains a Coroutine type.
	HasTyCoroutine
)

const (
	// HasParam: contains a type or const parameter.
	HasParam = HasTyParam | HasCtParam
	// HasInfer: contains an inference variable (rustc NEEDS_INFER).
	HasInfer = HasTyInfer | HasCtInfer
	// HasFresh: contains a fresh variable.
	HasFresh = HasTyFresh | HasCtFresh
	// HasAlias: contains something that may need normalization.
	HasAlias = HasTyProjection | HasTyFreeAlias | HasTyOpaque | HasTyInherent | HasCtProjection
	// HasFreeLocalNames: contains names only meaningful in the current
	// item or inference context (parameters, inference/fresh variables).
	HasFreeLocalNames = HasParam | HasInfer | HasFresh
	// StillFurtherSpecializable: a substitution or inference could still
	// change the value.
	StillFurtherSpecializable = HasParam | HasInfer
)

// Intersects reports whether f and g share a flag.
func (f TypeFlags) Intersects(g TypeFlags) bool { return f&g != 0 }

// Contains reports whether f has every flag of g.
func (f TypeFlags) Contains(g TypeFlags) bool { return f&g == g }

// HasParam reports whether t contains a type or const parameter.
func (t *Ty) HasParam() bool { return t.flags&HasParam != 0 }

// HasInfer reports whether t contains an inference variable.
func (t *Ty) HasInfer() bool { return t.flags&HasInfer != 0 }

// HasError reports whether t contains an error.
func (t *Ty) HasError() bool { return t.flags&HasError != 0 }

// HasAliases reports whether t contains an alias type or unevaluated const
// (rustc has_aliases / needs normalization).
func (t *Ty) HasAliases() bool { return t.flags&HasAlias != 0 }

// HasOpaque reports whether t contains an opaque type.
func (t *Ty) HasOpaque() bool { return t.flags&HasTyOpaque != 0 }

// HasProjections reports whether t contains a projection, inherent or free
// alias type, or an unevaluated const (anything but opaques).
func (t *Ty) HasProjections() bool {
	return t.flags&(HasTyProjection|HasTyInherent|HasTyFreeAlias|HasCtProjection) != 0
}

// StillFurtherSpecializable reports whether t contains parameters or
// inference variables.
func (t *Ty) StillFurtherSpecializable() bool { return t.flags&StillFurtherSpecializable != 0 }

// IsGlobal reports whether t has no free local names (parameters,
// inference or fresh variables).
func (t *Ty) IsGlobal() bool { return t.flags&HasFreeLocalNames == 0 }

func argsFlags(args []GenericArg) TypeFlags {
	var f TypeFlags
	for _, a := range args {
		f |= a.Flags()
	}
	return f
}

func tysFlags(tys []*Ty) TypeFlags {
	var f TypeFlags
	for _, t := range tys {
		f |= t.flags
	}
	return f
}

func epsFlags(eps []ExistentialPredicate) TypeFlags {
	var f TypeFlags
	for _, p := range eps {
		f |= p.Args.Flags() | p.Term.Flags()
	}
	return f
}

func predsFlags(ps []*Predicate) TypeFlags {
	var f TypeFlags
	for _, p := range ps {
		f |= p.flags
	}
	return f
}

func constsFlags(cs []*Const) TypeFlags {
	var f TypeFlags
	for _, c := range cs {
		f |= c.flags
	}
	return f
}

func patsFlags(ps []*Pattern) TypeFlags {
	var f TypeFlags
	for _, p := range ps {
		f |= p.flags
	}
	return f
}

// computeTyFlags computes the flags of a type under construction.
func computeTyFlags(t *Ty) TypeFlags {
	switch t.kind {
	case Bool, Char, Int, Uint, Float, Never, Str, Foreign:
		return 0
	case Error:
		return HasError
	case Param:
		return HasTyParam
	case Infer:
		switch InferKind(t.sub) {
		case FreshTy, FreshIntTy, FreshFloatTy:
			return HasTyFresh
		}
		return HasTyInfer
	case Adt, FnDef, Closure, CoroutineClosure, CoroutineWitness:
		return t.args.Flags()
	case Coroutine:
		return HasTyCoroutine | t.args.Flags()
	case Alias:
		f := t.args.Flags()
		switch AliasTyKind(t.sub) {
		case Projection:
			f |= HasTyProjection
		case Free:
			f |= HasTyFreeAlias
		case Opaque:
			f |= HasTyOpaque
		case Inherent:
			f |= HasTyInherent
		}
		return f
	case Dynamic:
		return t.ext.(*listData[ExistentialPredicate]).flags
	case Array:
		return t.elem.flags | t.ext.(*Const).flags
	case Pat:
		return t.elem.flags | t.ext.(*Pattern).flags
	case Slice, RawPtr, Ref:
		return t.elem.flags
	case Tuple:
		return TyList{t.ext.(*listData[*Ty])}.Flags()
	case FnPtr:
		return t.ext.(*FnSig).io.Flags()
	}
	panic("ty: computeTyFlags: bad kind")
}
