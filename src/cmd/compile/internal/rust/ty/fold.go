package ty

import (
	"iter"

	"cmd/compile/internal/rust/base"
)

// TypeFolder transforms the types and consts inside a value (rustc
// TypeFolder). Implementations typically handle the cases they care about
// and call [SuperFoldTy] / [SuperFoldConst] to recurse; they may use the
// value's flags to skip subtrees.
type TypeFolder interface {
	FoldTy(t *Ty) *Ty
	FoldConst(c *Const) *Const
}

// TypeVisitor inspects the types and consts inside a value (rustc
// TypeVisitor). Returning true stops the traversal (rustc
// ControlFlow::Break).
type TypeVisitor interface {
	VisitTy(t *Ty) bool
	VisitConst(c *Const) bool
}

// Foldable is implemented by every value that contains types: it can be
// folded, visited, and reports its flags.
type Foldable[T any] interface {
	FoldWith(f TypeFolder) T
	VisitWith(v TypeVisitor) bool
	Flags() TypeFlags
}

// FoldWith returns f.FoldTy(t).
func (t *Ty) FoldWith(f TypeFolder) *Ty { return f.FoldTy(t) }

// VisitWith returns v.VisitTy(t).
func (t *Ty) VisitWith(v TypeVisitor) bool { return v.VisitTy(t) }

// FoldWith returns f.FoldConst(c).
func (c *Const) FoldWith(f TypeFolder) *Const { return f.FoldConst(c) }

// VisitWith returns v.VisitConst(c).
func (c *Const) VisitWith(v TypeVisitor) bool { return v.VisitConst(c) }

// FoldWith folds the type or const.
func (a GenericArg) FoldWith(f TypeFolder) GenericArg {
	if a.ty != nil {
		return GenericArg{ty: f.FoldTy(a.ty)}
	}
	return GenericArg{ct: f.FoldConst(a.ct)}
}

// VisitWith visits the type or const.
func (a GenericArg) VisitWith(v TypeVisitor) bool {
	if a.ty != nil {
		return v.VisitTy(a.ty)
	}
	return v.VisitConst(a.ct)
}

// FoldWith folds the type or const.
func (t Term) FoldWith(f TypeFolder) Term { return Term(GenericArg(t).FoldWith(f)) }

// VisitWith visits the type or const.
func (t Term) VisitWith(v TypeVisitor) bool { return GenericArg(t).VisitWith(v) }

// FoldWith folds every argument; the result is a unchanged if no argument
// changed.
func (a GenericArgs) FoldWith(f TypeFolder) GenericArgs {
	s := a.Slice()
	switch len(s) {
	case 0:
		return a
	case 1:
		x := s[0].FoldWith(f)
		if x == s[0] {
			return a
		}
		return GenericArgs{argsTable.intern([]GenericArg{x})}
	}
	var buf [8]GenericArg
	var out []GenericArg
	for i, x := range s {
		y := x.FoldWith(f)
		if out == nil {
			if y == x {
				continue
			}
			if len(s) <= len(buf) {
				out = buf[:len(s)]
			} else {
				out = make([]GenericArg, len(s))
			}
			copy(out, s[:i])
		}
		out[i] = y
	}
	if out == nil {
		return a
	}
	return GenericArgs{argsTable.intern(out)}
}

// VisitWith visits every argument.
func (a GenericArgs) VisitWith(v TypeVisitor) bool {
	for _, x := range a.Slice() {
		if x.VisitWith(v) {
			return true
		}
	}
	return false
}

// FoldWith folds every type.
func (l TyList) FoldWith(f TypeFolder) TyList {
	s := l.Slice()
	var buf [8]*Ty
	var out []*Ty
	for i, x := range s {
		y := f.FoldTy(x)
		if out == nil {
			if y == x {
				continue
			}
			if len(s) <= len(buf) {
				out = buf[:len(s)]
			} else {
				out = make([]*Ty, len(s))
			}
			copy(out, s[:i])
		}
		out[i] = y
	}
	if out == nil {
		return l
	}
	return TyList{tysTable.intern(out)}
}

// VisitWith visits every type.
func (l TyList) VisitWith(v TypeVisitor) bool {
	for _, x := range l.Slice() {
		if v.VisitTy(x) {
			return true
		}
	}
	return false
}

// FoldWith folds the input and output types.
func (s *FnSig) FoldWith(f TypeFolder) *FnSig {
	io := s.io.FoldWith(f)
	if io == s.io {
		return s
	}
	return s.WithIO(io)
}

// VisitWith visits the input and output types.
func (s *FnSig) VisitWith(v TypeVisitor) bool { return s.io.VisitWith(v) }

// FoldWith folds the arguments.
func (t TraitRef) FoldWith(f TypeFolder) TraitRef { return TraitRef{t.Def, t.Args.FoldWith(f)} }

// VisitWith visits the arguments.
func (t TraitRef) VisitWith(v TypeVisitor) bool { return t.Args.VisitWith(v) }

// FoldWith folds the arguments.
func (a AliasTy) FoldWith(f TypeFolder) AliasTy { return AliasTy{a.Kind, a.Def, a.Args.FoldWith(f)} }

// VisitWith visits the arguments.
func (a AliasTy) VisitWith(v TypeVisitor) bool { return a.Args.VisitWith(v) }

// Flags returns the flags of the arguments.
func (a AliasTy) Flags() TypeFlags { return a.Args.Flags() }

// FoldWith folds the arguments.
func (a AliasTerm) FoldWith(f TypeFolder) AliasTerm {
	return AliasTerm{a.Kind, a.Def, a.Args.FoldWith(f)}
}

// VisitWith visits the arguments.
func (a AliasTerm) VisitWith(v TypeVisitor) bool { return a.Args.VisitWith(v) }

// Flags returns the flags of the arguments.
func (a AliasTerm) Flags() TypeFlags { return a.Args.Flags() }

// FoldWith folds the trait ref.
func (p TraitPredicate) FoldWith(f TypeFolder) TraitPredicate {
	return TraitPredicate{p.TraitRef.FoldWith(f), p.Polarity}
}

// VisitWith visits the trait ref.
func (p TraitPredicate) VisitWith(v TypeVisitor) bool { return p.TraitRef.VisitWith(v) }

// Flags returns the flags of the trait ref.
func (p TraitPredicate) Flags() TypeFlags { return p.TraitRef.Flags() }

// FoldWith folds the alias and term.
func (p ProjectionPredicate) FoldWith(f TypeFolder) ProjectionPredicate {
	return ProjectionPredicate{p.Alias.FoldWith(f), p.Term.FoldWith(f)}
}

// VisitWith visits the alias and term.
func (p ProjectionPredicate) VisitWith(v TypeVisitor) bool {
	return p.Alias.VisitWith(v) || p.Term.VisitWith(v)
}

// Flags returns the flags of the alias and term.
func (p ProjectionPredicate) Flags() TypeFlags { return p.Alias.Flags() | p.Term.Flags() }

// FoldWith folds the types and consts of the predicate.
func (p *Predicate) FoldWith(f TypeFolder) *Predicate {
	k := predKey{kind: p.kind, pol: p.pol, alias: p.alias, def: p.def, args: p.args.FoldWith(f)}
	if !p.term.IsZero() {
		k.term = p.term.FoldWith(f)
	}
	if p.ty != nil {
		k.ty = f.FoldTy(p.ty)
	}
	if p.ty2 != nil {
		k.ty2 = f.FoldTy(p.ty2)
	}
	if p.ct != nil {
		k.ct = f.FoldConst(p.ct)
	}
	if p.ct2 != nil {
		k.ct2 = f.FoldConst(p.ct2)
	}
	if k.args == p.args && k.term == p.term && k.ty == p.ty && k.ty2 == p.ty2 && k.ct == p.ct && k.ct2 == p.ct2 {
		return p
	}
	return internPred(k)
}

// VisitWith visits the types and consts of the predicate.
func (p *Predicate) VisitWith(v TypeVisitor) bool {
	if p.args.VisitWith(v) {
		return true
	}
	if !p.term.IsZero() && p.term.VisitWith(v) {
		return true
	}
	for _, t := range [...]*Ty{p.ty, p.ty2} {
		if t != nil && v.VisitTy(t) {
			return true
		}
	}
	for _, c := range [...]*Const{p.ct, p.ct2} {
		if c != nil && v.VisitConst(c) {
			return true
		}
	}
	return false
}

// FoldWith folds every clause.
func (c Clauses) FoldWith(f TypeFolder) Clauses {
	s := c.Slice()
	var out []*Predicate
	for i, p := range s {
		q := p.FoldWith(f)
		if out == nil {
			if q == p {
				continue
			}
			out = make([]*Predicate, len(s))
			copy(out, s[:i])
		}
		out[i] = q
	}
	if out == nil {
		return c
	}
	return Clauses{predsTable.intern(out)}
}

// VisitWith visits every clause.
func (c Clauses) VisitWith(v TypeVisitor) bool {
	for _, p := range c.Slice() {
		if p.VisitWith(v) {
			return true
		}
	}
	return false
}

// FoldWith folds the caller bounds.
func (p ParamEnv) FoldWith(f TypeFolder) ParamEnv { return ParamEnv{p.CallerBounds.FoldWith(f)} }

// VisitWith visits the caller bounds.
func (p ParamEnv) VisitWith(v TypeVisitor) bool { return p.CallerBounds.VisitWith(v) }

// Flags returns the flags of the caller bounds.
func (p ParamEnv) Flags() TypeFlags { return p.CallerBounds.Flags() }

// FoldWith folds the arguments.
func (t ExistentialTraitRef) FoldWith(f TypeFolder) ExistentialTraitRef {
	return ExistentialTraitRef{t.Def, t.Args.FoldWith(f)}
}

// VisitWith visits the arguments.
func (t ExistentialTraitRef) VisitWith(v TypeVisitor) bool { return t.Args.VisitWith(v) }

// Flags returns the flags of the arguments.
func (t ExistentialTraitRef) Flags() TypeFlags { return t.Args.Flags() }

// FoldWith folds the arguments and term.
func (p ExistentialProjection) FoldWith(f TypeFolder) ExistentialProjection {
	return ExistentialProjection{p.Def, p.Args.FoldWith(f), p.Term.FoldWith(f)}
}

// VisitWith visits the arguments and term.
func (p ExistentialProjection) VisitWith(v TypeVisitor) bool {
	return p.Args.VisitWith(v) || p.Term.VisitWith(v)
}

// Flags returns the flags of the arguments and term.
func (p ExistentialProjection) Flags() TypeFlags { return p.Args.Flags() | p.Term.Flags() }

// FoldWith folds every predicate, re-canonicalizing the list.
func (e ExistentialPredicates) FoldWith(f TypeFolder) ExistentialPredicates {
	s := e.Slice()
	var out []ExistentialPredicate
	for i, p := range s {
		q := p
		q.Args = p.Args.FoldWith(f)
		if !p.Term.IsZero() {
			q.Term = p.Term.FoldWith(f)
		}
		if out == nil {
			if q == p {
				continue
			}
			out = make([]ExistentialPredicate, len(s))
			copy(out, s[:i])
		}
		out[i] = q
	}
	if out == nil {
		return e
	}
	return NewExistentialPredicates(out...)
}

// VisitWith visits every predicate.
func (e ExistentialPredicates) VisitWith(v TypeVisitor) bool {
	for _, p := range e.Slice() {
		if p.Args.VisitWith(v) || (!p.Term.IsZero() && p.Term.VisitWith(v)) {
			return true
		}
	}
	return false
}

// FoldWith folds the pattern's bounds.
func (p *Pattern) FoldWith(f TypeFolder) *Pattern {
	switch p.kind {
	case PatRange:
		s, e := f.FoldConst(p.start), f.FoldConst(p.end)
		if s == p.start && e == p.end {
			return p
		}
		return NewRangePattern(s, e)
	case PatOr:
		ps := p.Or()
		var out []*Pattern
		for i, q := range ps {
			r := q.FoldWith(f)
			if out == nil {
				if r == q {
					continue
				}
				out = make([]*Pattern, len(ps))
				copy(out, ps[:i])
			}
			out[i] = r
		}
		if out == nil {
			return p
		}
		return NewOrPattern(out...)
	}
	return p
}

// VisitWith visits the pattern's bounds.
func (p *Pattern) VisitWith(v TypeVisitor) bool {
	switch p.kind {
	case PatRange:
		return v.VisitConst(p.start) || v.VisitConst(p.end)
	case PatOr:
		for _, q := range p.Or() {
			if q.VisitWith(v) {
				return true
			}
		}
	}
	return false
}

// FoldWith folds the instance arguments and the types in the kind.
func (i Instance) FoldWith(f TypeFolder) Instance {
	k := i.Def
	if k.Ty != nil {
		k.Ty = f.FoldTy(k.Ty)
	}
	if k.Ty2 != nil {
		k.Ty2 = f.FoldTy(k.Ty2)
	}
	return Instance{Def: k, Args: i.Args.FoldWith(f)}
}

// VisitWith visits the instance arguments and the types in the kind.
func (i Instance) VisitWith(v TypeVisitor) bool {
	if i.Def.Ty != nil && v.VisitTy(i.Def.Ty) {
		return true
	}
	if i.Def.Ty2 != nil && v.VisitTy(i.Def.Ty2) {
		return true
	}
	return i.Args.VisitWith(v)
}

// Flags returns the flags of the arguments and types.
func (i Instance) Flags() TypeFlags {
	f := i.Args.Flags()
	if i.Def.Ty != nil {
		f |= i.Def.Ty.flags
	}
	if i.Def.Ty2 != nil {
		f |= i.Def.Ty2.flags
	}
	return f
}

// SuperFoldTy folds the children of t and rebuilds it if one changed
// (rustc super_fold_with for Ty).
func SuperFoldTy(f TypeFolder, t *Ty) *Ty {
	k := *t
	switch t.kind {
	case Bool, Char, Int, Uint, Float, Str, Never, Foreign, Param, Infer, Error:
		return t
	case Adt, FnDef, Closure, CoroutineClosure, Coroutine, CoroutineWitness, Alias:
		k.args = t.args.FoldWith(f)
		if k.args == t.args {
			return t
		}
	case Array:
		k.elem = f.FoldTy(t.elem)
		n := f.FoldConst(t.ext.(*Const))
		if k.elem == t.elem && n == t.ext.(*Const) {
			return t
		}
		k.ext = n
	case Pat:
		k.elem = f.FoldTy(t.elem)
		p := t.ext.(*Pattern).FoldWith(f)
		if k.elem == t.elem && p == t.ext.(*Pattern) {
			return t
		}
		k.ext = p
	case Slice, RawPtr, Ref:
		k.elem = f.FoldTy(t.elem)
		if k.elem == t.elem {
			return t
		}
	case FnPtr:
		s := t.ext.(*FnSig).FoldWith(f)
		if s == t.ext.(*FnSig) {
			return t
		}
		k.ext = s
	case Dynamic:
		old := t.Preds()
		p := old.FoldWith(f)
		if p == old {
			return t
		}
		k.ext = p.p
	case Tuple:
		old := t.TupleFields()
		l := old.FoldWith(f)
		if l == old {
			return t
		}
		k.ext = l.p
	default:
		base.Bugf("ty: SuperFoldTy: bad kind %v", t.kind)
	}
	return internTy(&k)
}

// SuperFoldConst folds the children of c and rebuilds it if one changed.
func SuperFoldConst(f TypeFolder, c *Const) *Const {
	switch c.kind {
	case ConstValue:
		t := f.FoldTy(c.ty)
		v := c.val
		if v.isBranch && v.branch != nil {
			cs := v.branch.elems
			var out []*Const
			for i, x := range cs {
				y := f.FoldConst(x)
				if out == nil {
					if y == x {
						continue
					}
					out = make([]*Const, len(cs))
					copy(out, cs[:i])
				}
				out[i] = y
			}
			if out != nil {
				v = BranchValTree(out...)
			}
		}
		if t == c.ty && v == c.val {
			return c
		}
		return NewValueConst(t, v)
	case ConstUnevaluated:
		a := c.args.FoldWith(f)
		if a == c.args {
			return c
		}
		return NewUnevaluatedConst(UnevaluatedConst{Def: c.def, Args: a})
	}
	return c
}

// SuperVisitTy visits the children of t.
func SuperVisitTy(v TypeVisitor, t *Ty) bool {
	switch t.kind {
	case Adt, FnDef, Closure, CoroutineClosure, Coroutine, CoroutineWitness, Alias:
		return t.args.VisitWith(v)
	case Array:
		return v.VisitTy(t.elem) || v.VisitConst(t.ext.(*Const))
	case Pat:
		return v.VisitTy(t.elem) || t.ext.(*Pattern).VisitWith(v)
	case Slice, RawPtr, Ref:
		return v.VisitTy(t.elem)
	case FnPtr:
		return t.ext.(*FnSig).VisitWith(v)
	case Dynamic:
		return t.Preds().VisitWith(v)
	case Tuple:
		return t.TupleFields().VisitWith(v)
	}
	return false
}

// SuperVisitConst visits the children of c.
func SuperVisitConst(v TypeVisitor, c *Const) bool {
	switch c.kind {
	case ConstValue:
		if v.VisitTy(c.ty) {
			return true
		}
		if c.val.isBranch {
			for _, x := range c.val.Branch() {
				if v.VisitConst(x) {
					return true
				}
			}
		}
	case ConstUnevaluated:
		return c.args.VisitWith(v)
	}
	return false
}

// argFolder substitutes generic arguments for parameters (rustc ArgFolder).
// It is pointer-shaped, so converting it to TypeFolder does not allocate.
type argFolder struct{ args GenericArgs }

func (a argFolder) FoldTy(t *Ty) *Ty {
	if t.flags&HasParam == 0 {
		return t
	}
	if t.kind == Param {
		i := int(t.idx)
		if i >= a.args.Len() {
			base.Bugf("ty: type parameter %s/#%d out of range when instantiating with %v", t.ext.(string), i, a.args)
		}
		x := a.args.At(i)
		if x.ty == nil {
			base.Bugf("ty: expected a type for parameter %s/#%d, found %v when instantiating with %v", t.ext.(string), i, x, a.args)
		}
		return x.ty
	}
	return SuperFoldTy(a, t)
}

func (a argFolder) FoldConst(c *Const) *Const {
	if c.flags&HasParam == 0 {
		return c
	}
	if c.kind == ConstParam {
		i := int(c.idx)
		if i >= a.args.Len() {
			base.Bugf("ty: const parameter %s/#%d out of range when instantiating with %v", c.name, i, a.args)
		}
		x := a.args.At(i)
		if x.ct == nil {
			base.Bugf("ty: expected a const for parameter %s/#%d, found %v when instantiating with %v", c.name, i, x, a.args)
		}
		return x.ct
	}
	return SuperFoldConst(a, c)
}

// Instantiate substitutes args for the generic parameters in v (rustc
// EarlyBinder::instantiate). Values without parameters are returned
// unchanged without traversal.
func Instantiate[T Foldable[T]](v T, args GenericArgs) T {
	if v.Flags()&HasParam == 0 {
		return v
	}
	return v.FoldWith(argFolder{args})
}

// InstantiateAll substitutes args in every element of vs, returning a new
// slice.
func InstantiateAll[T Foldable[T]](vs []T, args GenericArgs) []T {
	out := make([]T, len(vs))
	for i, v := range vs {
		out[i] = Instantiate(v, args)
	}
	return out
}

// BottomUpFolder applies TyOp/CtOp to every type/const after folding its
// children (rustc BottomUpFolder). Nil ops are the identity.
type BottomUpFolder struct {
	TyOp func(*Ty) *Ty
	CtOp func(*Const) *Const
}

// FoldTy folds t's children then applies TyOp.
func (b *BottomUpFolder) FoldTy(t *Ty) *Ty {
	t = SuperFoldTy(b, t)
	if b.TyOp != nil {
		t = b.TyOp(t)
	}
	return t
}

// FoldConst folds c's children then applies CtOp.
func (b *BottomUpFolder) FoldConst(c *Const) *Const {
	c = SuperFoldConst(b, c)
	if b.CtOp != nil {
		c = b.CtOp(c)
	}
	return c
}

// Walker iterates over a type or const and everything reachable from it in
// preorder, skipping values already seen (rustc TypeWalker).
type Walker struct {
	stack       []GenericArg
	lastSubtree int
	visited     map[GenericArg]struct{}
}

// NewWalker returns a walker rooted at root.
func NewWalker(root GenericArg) *Walker {
	return &Walker{stack: []GenericArg{root}, lastSubtree: 1, visited: map[GenericArg]struct{}{}}
}

// Next returns the next value, or false when done.
func (w *Walker) Next() (GenericArg, bool) {
	for len(w.stack) > 0 {
		n := w.stack[len(w.stack)-1]
		w.stack = w.stack[:len(w.stack)-1]
		w.lastSubtree = len(w.stack)
		if _, seen := w.visited[n]; seen {
			continue
		}
		w.visited[n] = struct{}{}
		w.stack = pushInner(w.stack, n)
		return n, true
	}
	return GenericArg{}, false
}

// SkipCurrentSubtree skips the children of the value last returned by Next.
func (w *Walker) SkipCurrentSubtree() { w.stack = w.stack[:w.lastSubtree] }

// Walk returns an iterator over a and everything reachable from it.
func Walk(a GenericArg) iter.Seq[GenericArg] {
	return func(yield func(GenericArg) bool) {
		w := NewWalker(a)
		for {
			x, ok := w.Next()
			if !ok || !yield(x) {
				return
			}
		}
	}
}

// Walk returns an iterator over t and every type and const reachable from
// it, in preorder.
func (t *Ty) Walk() iter.Seq[GenericArg] { return Walk(TypeArg(t)) }

func pushArgsRev(stack []GenericArg, args GenericArgs) []GenericArg {
	s := args.Slice()
	for i := len(s) - 1; i >= 0; i-- {
		stack = append(stack, s[i])
	}
	return stack
}

func pushPat(stack []GenericArg, p *Pattern) []GenericArg {
	switch p.kind {
	case PatRange:
		stack = append(stack, ConstArg(p.end), ConstArg(p.start))
	case PatOr:
		ps := p.Or()
		for i := len(ps) - 1; i >= 0; i-- {
			stack = pushPat(stack, ps[i])
		}
	}
	return stack
}

func pushInner(stack []GenericArg, parent GenericArg) []GenericArg {
	if c := parent.ct; c != nil {
		switch c.kind {
		case ConstValue:
			stack = append(stack, TypeArg(c.ty))
		case ConstUnevaluated:
			stack = pushArgsRev(stack, c.args)
		}
		return stack
	}
	t := parent.ty
	switch t.kind {
	case Pat:
		stack = pushPat(stack, t.ext.(*Pattern))
		stack = append(stack, TypeArg(t.elem))
	case Array:
		stack = append(stack, ConstArg(t.ext.(*Const)), TypeArg(t.elem))
	case Slice, RawPtr, Ref:
		stack = append(stack, TypeArg(t.elem))
	case Alias, Adt, Closure, CoroutineClosure, Coroutine, CoroutineWitness, FnDef:
		stack = pushArgsRev(stack, t.args)
	case Dynamic:
		ps := t.Preds().Slice()
		for i := len(ps) - 1; i >= 0; i-- {
			p := ps[i]
			if p.Kind == ExAutoTrait {
				continue
			}
			stack = pushArgsRev(stack, p.Args)
			if !p.Term.IsZero() {
				stack = append(stack, GenericArg(p.Term))
			}
		}
	case Tuple:
		s := t.TupleFields().Slice()
		for i := len(s) - 1; i >= 0; i-- {
			stack = append(stack, TypeArg(s[i]))
		}
	case FnPtr:
		s := t.ext.(*FnSig).io.Slice()
		for i := len(s) - 1; i >= 0; i-- {
			stack = append(stack, TypeArg(s[i]))
		}
	}
	return stack
}
