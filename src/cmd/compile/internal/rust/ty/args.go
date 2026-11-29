package ty

import (
	"cmd/compile/internal/rust/base"
)

// Env is the part of the query context that pure type operations need. It
// is implemented by *middle.Ctxt.
type Env interface {
	// GenericsOf returns the generics of an item (rustc generics_of).
	GenericsOf(def base.DefId) *Generics
}

// GenericArg is a generic argument: a type or a const (lifetimes are
// erased). The zero value is "no argument" and is never stored in a
// [GenericArgs].
type GenericArg struct {
	ty *Ty
	ct *Const
}

// TypeArg wraps a type as a generic argument.
func TypeArg(t *Ty) GenericArg {
	if t == nil {
		base.Bugf("ty: TypeArg(nil)")
	}
	return GenericArg{ty: t}
}

// ConstArg wraps a const as a generic argument.
func ConstArg(c *Const) GenericArg {
	if c == nil {
		base.Bugf("ty: ConstArg(nil)")
	}
	return GenericArg{ct: c}
}

// Ty returns the type if a is a type argument, else nil.
func (a GenericArg) Ty() *Ty { return a.ty }

// Const returns the const if a is a const argument, else nil.
func (a GenericArg) Const() *Const { return a.ct }

// IsType reports whether a is a type argument.
func (a GenericArg) IsType() bool { return a.ty != nil }

// IsConst reports whether a is a const argument.
func (a GenericArg) IsConst() bool { return a.ct != nil }

// IsZero reports whether a is the zero GenericArg (no argument).
func (a GenericArg) IsZero() bool { return a.ty == nil && a.ct == nil }

// ExpectTy returns the type of a type argument and reports a bug otherwise.
func (a GenericArg) ExpectTy() *Ty {
	if a.ty == nil {
		base.Bugf("ty: expected a type argument, found %v", a)
	}
	return a.ty
}

// ExpectConst returns the const of a const argument and reports a bug
// otherwise.
func (a GenericArg) ExpectConst() *Const {
	if a.ct == nil {
		base.Bugf("ty: expected a const argument, found %v", a)
	}
	return a.ct
}

// Flags returns the flags of the argument.
func (a GenericArg) Flags() TypeFlags {
	if a.ty != nil {
		return a.ty.flags
	}
	if a.ct != nil {
		return a.ct.flags
	}
	return 0
}

// Term converts a to a [Term].
func (a GenericArg) Term() Term { return Term(a) }

func (a GenericArg) hash() uint64 {
	if a.ty != nil {
		return uint64(a.ty.id)
	}
	if a.ct != nil {
		return uint64(a.ct.id) | 1<<32
	}
	return 0
}

func (a GenericArg) String() string { return printArg(nil, a, false) }

// Term is the right-hand side of a projection: a type or a const.
type Term struct {
	ty *Ty
	ct *Const
}

// TypeTerm wraps a type as a term.
func TypeTerm(t *Ty) Term { return Term(TypeArg(t)) }

// ConstTerm wraps a const as a term.
func ConstTerm(c *Const) Term { return Term(ConstArg(c)) }

// Ty returns the type if t is a type term, else nil.
func (t Term) Ty() *Ty { return t.ty }

// Const returns the const if t is a const term, else nil.
func (t Term) Const() *Const { return t.ct }

// IsZero reports whether t is the zero Term.
func (t Term) IsZero() bool { return t.ty == nil && t.ct == nil }

// Arg converts t to a [GenericArg].
func (t Term) Arg() GenericArg { return GenericArg(t) }

// Flags returns the flags of the term.
func (t Term) Flags() TypeFlags { return GenericArg(t).Flags() }

func (t Term) String() string { return GenericArg(t).String() }

// GenericArgs is an interned list of generic arguments. The zero value is the
// empty list. Two GenericArgs are equal (==) iff their elements are.
//
// For an item with generics, the list holds the parent's arguments first,
// then the item's own (rustc's layout, without lifetimes).
type GenericArgs struct{ p *listData[GenericArg] }

// NewArgs interns a list of arguments. The slice is copied.
func NewArgs(args ...GenericArg) GenericArgs {
	for _, a := range args {
		if a.IsZero() {
			base.Bugf("ty: NewArgs: zero GenericArg")
		}
	}
	return GenericArgs{argsTable.intern(args)}
}

// NewArgsFromTys interns a list of type arguments.
func NewArgsFromTys(tys ...*Ty) GenericArgs {
	if len(tys) == 0 {
		return GenericArgs{}
	}
	var buf [8]GenericArg
	s := buf[:0]
	for _, t := range tys {
		s = append(s, TypeArg(t))
	}
	return GenericArgs{argsTable.intern(s)}
}

// Len returns the number of arguments.
func (a GenericArgs) Len() int {
	if a.p == nil {
		return 0
	}
	return len(a.p.elems)
}

// IsEmpty reports whether the list is empty.
func (a GenericArgs) IsEmpty() bool { return a.p == nil }

// At returns argument i.
func (a GenericArgs) At(i int) GenericArg { return a.p.elems[i] }

// Slice returns the arguments. The slice is shared and must not be
// modified.
func (a GenericArgs) Slice() []GenericArg {
	if a.p == nil {
		return nil
	}
	return a.p.elems
}

// ID returns the interner id of the list (0 for the empty list).
func (a GenericArgs) ID() uint32 {
	if a.p == nil {
		return 0
	}
	return a.p.id
}

// Flags returns the union of the flags of the arguments.
func (a GenericArgs) Flags() TypeFlags {
	if a.p == nil {
		return 0
	}
	return a.p.flags
}

// HasParam reports whether an argument contains a parameter.
func (a GenericArgs) HasParam() bool { return a.Flags()&HasParam != 0 }

// HasInfer reports whether an argument contains an inference variable.
func (a GenericArgs) HasInfer() bool { return a.Flags()&HasInfer != 0 }

// TypeAt returns argument i, which must be a type.
func (a GenericArgs) TypeAt(i int) *Ty {
	if i >= a.Len() {
		base.Bugf("ty: TypeAt(%d) out of range for %v", i, a)
	}
	return a.p.elems[i].ExpectTy()
}

// ConstAt returns argument i, which must be a const.
func (a GenericArgs) ConstAt(i int) *Const {
	if i >= a.Len() {
		base.Bugf("ty: ConstAt(%d) out of range for %v", i, a)
	}
	return a.p.elems[i].ExpectConst()
}

// Prefix returns the first n arguments.
func (a GenericArgs) Prefix(n int) GenericArgs {
	if n == a.Len() {
		return a
	}
	return GenericArgs{argsTable.intern(a.Slice()[:n])}
}

// Suffix returns the arguments from index n on.
func (a GenericArgs) Suffix(n int) GenericArgs {
	if n == 0 {
		return a
	}
	return GenericArgs{argsTable.intern(a.Slice()[n:])}
}

// Append returns a followed by more.
func (a GenericArgs) Append(more ...GenericArg) GenericArgs {
	if len(more) == 0 {
		return a
	}
	s := make([]GenericArg, 0, a.Len()+len(more))
	s = append(append(s, a.Slice()...), more...)
	return NewArgs(s...)
}

// Concat returns a followed by b.
func (a GenericArgs) Concat(b GenericArgs) GenericArgs {
	if a.IsEmpty() {
		return b
	}
	return a.Append(b.Slice()...)
}

// Types returns the type arguments, in order.
func (a GenericArgs) Types() []*Ty {
	var out []*Ty
	for _, x := range a.Slice() {
		if x.ty != nil {
			out = append(out, x.ty)
		}
	}
	return out
}

// Consts returns the const arguments, in order.
func (a GenericArgs) Consts() []*Const {
	var out []*Const
	for _, x := range a.Slice() {
		if x.ct != nil {
			out = append(out, x.ct)
		}
	}
	return out
}

// IntoTypeList returns the arguments as a type list; every argument must be
// a type.
func (a GenericArgs) IntoTypeList() TyList {
	tys := make([]*Ty, a.Len())
	for i, x := range a.Slice() {
		tys[i] = x.ExpectTy()
	}
	return NewTyList(tys...)
}

// TypeForDef returns the argument for the parameter def.
func (a GenericArgs) TypeForDef(def *GenericParamDef) GenericArg {
	if int(def.Index) >= a.Len() {
		base.Bugf("ty: TypeForDef: parameter %s (index %d) out of range for %v", def.Name, def.Index, a)
	}
	return a.p.elems[def.Index]
}

// AsClosure views a as closure arguments.
func (a GenericArgs) AsClosure() ClosureArgs { return ClosureArgs{a} }

// AsCoroutine views a as coroutine arguments.
func (a GenericArgs) AsCoroutine() CoroutineArgs { return CoroutineArgs{a} }

// AsCoroutineClosure views a as coroutine-closure arguments.
func (a GenericArgs) AsCoroutineClosure() CoroutineClosureArgs { return CoroutineClosureArgs{a} }

// AsInlineConst views a as inline-const arguments.
func (a GenericArgs) AsInlineConst() InlineConstArgs { return InlineConstArgs{a} }

// RebaseOnto replaces the arguments belonging to sourceAncestor's generics
// (the first generics_of(sourceAncestor).Count() arguments) with target
// (rustc GenericArgs::rebase_onto).
func (a GenericArgs) RebaseOnto(env Env, sourceAncestor base.DefId, target GenericArgs) GenericArgs {
	n := env.GenericsOf(sourceAncestor).Count()
	return target.Concat(a.Suffix(n))
}

// TruncateTo keeps the first g.Count() arguments (rustc truncate_to).
func (a GenericArgs) TruncateTo(g *Generics) GenericArgs { return a.Prefix(g.Count()) }

func (a GenericArgs) String() string {
	var p printer
	p.writeArgList(a)
	return p.String()
}

// ArgsForItem builds the arguments of def by calling mk for every parameter
// of def and its parents, in order (rustc GenericArgs::for_item). mk
// receives the parameter and the arguments built so far.
func ArgsForItem(env Env, def base.DefId, mk func(param *GenericParamDef, prev []GenericArg) GenericArg) GenericArgs {
	g := env.GenericsOf(def)
	args := make([]GenericArg, 0, g.Count())
	args = fillItem(env, args, g, mk)
	return NewArgs(args...)
}

func fillItem(env Env, args []GenericArg, g *Generics, mk func(*GenericParamDef, []GenericArg) GenericArg) []GenericArg {
	if g.Parent.IsValid() {
		args = fillItem(env, args, env.GenericsOf(g.Parent), mk)
	}
	return fillSingle(args, g, mk)
}

func fillSingle(args []GenericArg, g *Generics, mk func(*GenericParamDef, []GenericArg) GenericArg) []GenericArg {
	for i := range g.OwnParams {
		p := &g.OwnParams[i]
		a := mk(p, args)
		if int(p.Index) != len(args) {
			base.Bugf("ty: generic parameter %s has index %d, expected %d", p.Name, p.Index, len(args))
		}
		args = append(args, a)
	}
	return args
}

// ExtendTo extends a to the full argument list of def, calling mk for the
// missing parameters (rustc GenericArgs::extend_to).
func (a GenericArgs) ExtendTo(env Env, def base.DefId, mk func(param *GenericParamDef, prev []GenericArg) GenericArg) GenericArgs {
	return ArgsForItem(env, def, func(p *GenericParamDef, prev []GenericArg) GenericArg {
		if int(p.Index) < a.Len() {
			return a.At(int(p.Index))
		}
		return mk(p, prev)
	})
}

// IdentityArgs returns the arguments mapping every parameter of def (and
// its parents) to itself (rustc GenericArgs::identity_for_item).
func IdentityArgs(env Env, def base.DefId) GenericArgs {
	return ArgsForItem(env, def, func(p *GenericParamDef, _ []GenericArg) GenericArg {
		return p.ToArg()
	})
}

// ExtendWithError extends orig to the full argument list of def, using
// error types/consts for the missing parameters.
func ExtendWithError(env Env, def base.DefId, orig []GenericArg) GenericArgs {
	return ArgsForItem(env, def, func(p *GenericParamDef, _ []GenericArg) GenericArg {
		if int(p.Index) < len(orig) {
			return orig[p.Index]
		}
		return p.ToError()
	})
}

// TyList is an interned list of types (rustc &List<Ty>). The zero value is
// the empty list.
type TyList struct{ p *listData[*Ty] }

// NewTyList interns a list of types. The slice is copied.
func NewTyList(tys ...*Ty) TyList {
	for _, t := range tys {
		if t == nil {
			base.Bugf("ty: NewTyList: nil type")
		}
	}
	return TyList{tysTable.intern(tys)}
}

// Len returns the number of types.
func (l TyList) Len() int {
	if l.p == nil {
		return 0
	}
	return len(l.p.elems)
}

// IsEmpty reports whether the list is empty.
func (l TyList) IsEmpty() bool { return l.p == nil }

// At returns type i.
func (l TyList) At(i int) *Ty { return l.p.elems[i] }

// Slice returns the types. The slice is shared and must not be modified.
func (l TyList) Slice() []*Ty {
	if l.p == nil {
		return nil
	}
	return l.p.elems
}

// ID returns the interner id of the list (0 for the empty list).
func (l TyList) ID() uint32 {
	if l.p == nil {
		return 0
	}
	return l.p.id
}

// Flags returns the union of the flags of the types.
func (l TyList) Flags() TypeFlags {
	if l.p == nil {
		return 0
	}
	return l.p.flags
}

// Args returns the types as a generic argument list.
func (l TyList) Args() GenericArgs { return NewArgsFromTys(l.Slice()...) }
