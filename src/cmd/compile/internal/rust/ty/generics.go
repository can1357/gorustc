package ty

import (
	"cmd/compile/internal/rust/base"
)

// GenericParamKind distinguishes type and const parameters (lifetime
// parameters do not exist in this model).
type GenericParamKind uint8

const (
	TypeParamKind GenericParamKind = iota
	ConstParamKind
)

// GenericParamDef is one generic parameter of an item.
type GenericParamDef struct {
	Name string
	Def  base.DefId
	// Index is the parameter's position in the item's GenericArgs.
	Index uint32
	Kind  GenericParamKind
	// HasDefault: the parameter has a default (type_of(Def) for types,
	// const_param_default(Def) for consts).
	HasDefault bool
	// Synthetic: the parameter comes from `impl Trait` in argument
	// position.
	Synthetic bool
	// PureWrtDrop: `#[may_dangle]`.
	PureWrtDrop bool
}

// ToArg returns the parameter as a generic argument (a Param type or
// const).
func (p *GenericParamDef) ToArg() GenericArg {
	if p.Kind == TypeParamKind {
		return TypeArg(NewParam(p.Index, p.Name))
	}
	return ConstArg(NewParamConst(p.Index, p.Name))
}

// ToError returns an error argument of the parameter's kind.
func (p *GenericParamDef) ToError() GenericArg {
	if p.Kind == TypeParamKind {
		return TypeArg(Types.Error)
	}
	return ConstArg(ErrorConst)
}

// Generics describes the generic parameters of an item (rustc Generics,
// without lifetimes). Parameters are numbered from the root of the parent
// chain: the parent's ParentCount+len(OwnParams) parameters come first.
// Generics values are immutable once built.
type Generics struct {
	// Parent is the item whose parameters are in scope, or base.NoDef.
	Parent      base.DefId
	ParentCount int
	OwnParams   []GenericParamDef
	// ParamDefIdToIndex maps the def of every own parameter to its index.
	ParamDefIdToIndex map[base.DefId]uint32
	// HasSelf: the item has an implicit `Self` parameter at index 0 (traits
	// and their items).
	HasSelf bool
	// OwnLifetimes is the number of the item's own early-bound lifetime
	// parameters, which are erased and absent from OwnParams and
	// GenericArgs. It only matters for printing: rustc prints each erased
	// lifetime argument as `'_` (`Chars<'_>`, `Cow<'_, str>`). Late-bound
	// lifetimes of fns are not counted.
	OwnLifetimes int
}

// NewGenerics builds generics, filling in ParamDefIdToIndex.
func NewGenerics(parent base.DefId, parentCount int, own []GenericParamDef, hasSelf bool) *Generics {
	g := &Generics{Parent: parent, ParentCount: parentCount, OwnParams: own, HasSelf: hasSelf}
	if len(own) > 0 {
		g.ParamDefIdToIndex = make(map[base.DefId]uint32, len(own))
		for i := range own {
			if int(own[i].Index) != parentCount+i {
				base.Bugf("ty: generic parameter %s has index %d, expected %d", own[i].Name, own[i].Index, parentCount+i)
			}
			g.ParamDefIdToIndex[own[i].Def] = own[i].Index
		}
	}
	return g
}

// Count returns the total number of parameters including the parents'.
func (g *Generics) Count() int { return g.ParentCount + len(g.OwnParams) }

// IsEmpty reports whether the item and its parents have no parameters.
func (g *Generics) IsEmpty() bool { return g.Count() == 0 }

// IsOwnEmpty reports whether the item has no own parameters.
func (g *Generics) IsOwnEmpty() bool { return len(g.OwnParams) == 0 }

// HasOwnSelf reports whether the item itself declares `Self` (a trait).
func (g *Generics) HasOwnSelf() bool { return g.HasSelf && !g.Parent.IsValid() }

// OwnCounts returns the number of own type and const parameters.
func (g *Generics) OwnCounts() (types, consts int) {
	for i := range g.OwnParams {
		if g.OwnParams[i].Kind == TypeParamKind {
			types++
		} else {
			consts++
		}
	}
	return
}

// OwnDefaults returns the number of own type and const parameters with
// defaults.
func (g *Generics) OwnDefaults() (types, consts int) {
	for i := range g.OwnParams {
		p := &g.OwnParams[i]
		if !p.HasDefault {
			continue
		}
		if p.Kind == TypeParamKind {
			types++
		} else {
			consts++
		}
	}
	return
}

// RequiresMonomorphization reports whether the item or a parent has a
// parameter.
func (g *Generics) RequiresMonomorphization() bool { return g.Count() > 0 }

// ParamAt returns the parameter with the given index, looking through the
// parent chain.
func (g *Generics) ParamAt(env Env, index int) *GenericParamDef {
	for {
		if index >= g.ParentCount {
			i := index - g.ParentCount
			if i >= len(g.OwnParams) {
				base.Bugf("ty: generic parameter index %d out of range", index)
			}
			return &g.OwnParams[i]
		}
		g = env.GenericsOf(g.Parent)
	}
}

// TypeParamDef returns the definition of a type parameter.
func (g *Generics) TypeParamDef(env Env, p ParamTy) *GenericParamDef {
	d := g.ParamAt(env, int(p.Index))
	if d.Kind != TypeParamKind {
		base.Bugf("ty: expected type parameter at %d, found %s", p.Index, d.Name)
	}
	return d
}

// ConstParamDef returns the definition of a const parameter.
func (g *Generics) ConstParamDef(env Env, p ParamConst) *GenericParamDef {
	d := g.ParamAt(env, int(p.Index))
	if d.Kind != ConstParamKind {
		base.Bugf("ty: expected const parameter at %d, found %s", p.Index, d.Name)
	}
	return d
}

// ParamDefIdIndex returns the index of the parameter def, looking through
// the parent chain.
func (g *Generics) ParamDefIdIndex(env Env, def base.DefId) (uint32, bool) {
	for {
		if i, ok := g.ParamDefIdToIndex[def]; ok {
			return i, true
		}
		if !g.Parent.IsValid() {
			return 0, false
		}
		g = env.GenericsOf(g.Parent)
	}
}

// HasImplTrait reports whether an own parameter is synthetic.
func (g *Generics) HasImplTrait() bool {
	for i := range g.OwnParams {
		if g.OwnParams[i].Synthetic {
			return true
		}
	}
	return false
}

// OwnArgs returns the arguments for the item's own parameters, excluding
// `Self`.
func (g *Generics) OwnArgs(args []GenericArg) []GenericArg {
	own := args[g.ParentCount : g.ParentCount+len(g.OwnParams)]
	if g.HasOwnSelf() {
		own = own[1:]
	}
	return own
}

// DefaultEnv supplies parameter defaults: the type_of of a type parameter
// with a default and const_param_default of a const parameter.
type DefaultEnv interface {
	Env
	TypeOf(def base.DefId) *Ty
	ConstParamDefault(def base.DefId) *Const
}

// DefaultValue returns the default of the parameter in terms of the item's
// generics, if it has one.
func (p *GenericParamDef) DefaultValue(env DefaultEnv) (GenericArg, bool) {
	if !p.HasDefault {
		return GenericArg{}, false
	}
	if p.Kind == TypeParamKind {
		return TypeArg(env.TypeOf(p.Def)), true
	}
	return ConstArg(env.ConstParamDefault(p.Def)), true
}

// OwnArgsNoDefaults returns the arguments for the item's own parameters,
// excluding `Self` and a suffix of arguments equal to their parameter's
// default (rustc own_args_no_defaults; used for printing).
func (g *Generics) OwnArgsNoDefaults(env DefaultEnv, args GenericArgs) []GenericArg {
	start, end := g.ParentCount, g.Count()
	if g.HasOwnSelf() {
		start = 1
	}
	for i := len(g.OwnParams) - 1; i >= 0; i-- {
		p := &g.OwnParams[i]
		d, ok := p.DefaultValue(env)
		if !ok || Instantiate(d, args) != args.At(int(p.Index)) {
			break
		}
		end--
	}
	if end < start {
		end = start
	}
	return args.Slice()[start:end]
}

// GenericPredicates are the where clauses of an item, its parent's coming
// first through Parent (rustc GenericClauses / GenericPredicates).
type GenericPredicates struct {
	Parent     base.DefId
	Predicates []SpannedPredicate
}

// PredicatesEnv gives access to predicates_of for walking the parent chain.
type PredicatesEnv interface {
	PredicatesOf(def base.DefId) *GenericPredicates
}

// Instantiate returns the predicates of the item and all its parents,
// instantiated with args (parents first).
func (p *GenericPredicates) Instantiate(env PredicatesEnv, args GenericArgs) []SpannedPredicate {
	var out []SpannedPredicate
	return p.instantiateInto(env, out, args)
}

func (p *GenericPredicates) instantiateInto(env PredicatesEnv, out []SpannedPredicate, args GenericArgs) []SpannedPredicate {
	if p.Parent.IsValid() {
		out = env.PredicatesOf(p.Parent).instantiateInto(env, out, args)
	}
	for _, sp := range p.Predicates {
		out = append(out, SpannedPredicate{Pred: Instantiate(sp.Pred, args), Span: sp.Span})
	}
	return out
}

// InstantiateOwn returns only the item's own predicates instantiated with
// args.
func (p *GenericPredicates) InstantiateOwn(args GenericArgs) []SpannedPredicate {
	out := make([]SpannedPredicate, len(p.Predicates))
	for i, sp := range p.Predicates {
		out[i] = SpannedPredicate{Pred: Instantiate(sp.Pred, args), Span: sp.Span}
	}
	return out
}

// InstantiateIdentity returns the predicates of the item and all its
// parents, uninstantiated.
func (p *GenericPredicates) InstantiateIdentity(env PredicatesEnv) []SpannedPredicate {
	var out []SpannedPredicate
	if p.Parent.IsValid() {
		out = env.PredicatesOf(p.Parent).InstantiateIdentity(env)
	}
	return append(out, p.Predicates...)
}
