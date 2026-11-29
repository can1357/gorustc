package infer

import (
	"fmt"

	"cmd/compile/internal/rust/base"

	"cmd/compile/internal/rust/ty"
)

// OpportunisticVarResolver replaces every inference variable it can with
// its value, recursively, and leaves unresolved variables as the roots of
// their classes (rustc DeepResolverIgnoringRegions, formerly
// OpportunisticVarResolver behind resolve_vars_if_possible). It does not
// modify inference state other than path compression.
type OpportunisticVarResolver struct {
	infcx      *InferCtxt
	cacheCount int
	cache      map[*ty.Ty]*ty.Ty
}

// NewOpportunisticVarResolver returns a resolver for infcx.
func NewOpportunisticVarResolver(infcx *InferCtxt) *OpportunisticVarResolver {
	return &OpportunisticVarResolver{infcx: infcx}
}

// FoldTy implements [ty.TypeFolder].
func (r *OpportunisticVarResolver) FoldTy(t *ty.Ty) *ty.Ty {
	if t.Flags()&ty.HasInfer == 0 {
		return t
	}
	if res, ok := r.cache[t]; ok {
		return res
	}
	res := ty.SuperFoldTy(r, r.infcx.ShallowResolve(t))
	// rustc DelayedMap: only start caching after a few insertions.
	if r.cacheCount < relCacheCutoff {
		r.cacheCount++
	} else {
		if r.cache == nil {
			r.cache = make(map[*ty.Ty]*ty.Ty)
		}
		r.cache[t] = res
	}
	return res
}

// FoldConst implements [ty.TypeFolder].
func (r *OpportunisticVarResolver) FoldConst(c *ty.Const) *ty.Const {
	if c.Flags()&ty.HasInfer == 0 {
		return c
	}
	return ty.SuperFoldConst(r, r.infcx.ShallowResolveConst(c))
}

// ResolveVarsIfPossible replaces every known inference variable in v by
// its value, recursively; unresolved variables are left as the roots of
// their classes (rustc resolve_vars_if_possible /
// deeply_resolve_ignoring_regions). Values without variables are returned
// without traversal.
func ResolveVarsIfPossible[T ty.Foldable[T]](infcx *InferCtxt, v T) T {
	if infcx.dead != nil {
		infcx.dead.check()
	}
	if v.Flags()&ty.HasInfer == 0 {
		return v
	}
	if infcx.resBusy {
		return v.FoldWith(&OpportunisticVarResolver{infcx: infcx})
	}
	infcx.resBusy = true
	r := &infcx.resolver
	r.infcx = infcx
	res := v.FoldWith(r)
	if len(r.cache) > maxPooledMap {
		r.cache = nil
	} else {
		clear(r.cache)
	}
	r.cacheCount = 0
	infcx.resBusy = false
	return res
}

// ResolveTy is [ResolveVarsIfPossible] for a type.
func (infcx *InferCtxt) ResolveTy(t *ty.Ty) *ty.Ty {
	if t.Flags()&ty.HasInfer == 0 {
		return t
	}
	return ResolveVarsIfPossible(infcx, t)
}

// FixupError reports a variable that remained unresolved in
// [FullyResolve] (rustc FixupError).
type FixupError struct {
	Unresolved TyOrConstInferVar
}

func (e *FixupError) Error() string {
	return fmt.Sprintf("unresolved inference variable %v#%d", e.Unresolved.Kind, e.Unresolved.Index)
}

func (k TyOrConstInferVarKind) String() string {
	return [...]string{"type", "integer", "float", "const"}[k]
}

// fullResolver is rustc FullTypeResolver.
type fullResolver struct {
	infcx *InferCtxt
	err   *FixupError
}

func (r *fullResolver) FoldTy(t *ty.Ty) *ty.Ty {
	if r.err != nil || t.Flags()&ty.HasInfer == 0 {
		return t
	}
	t = r.infcx.ShallowResolve(t)
	if t.Kind() == ty.Infer {
		v, ok := TyOrConstInferVarFromTy(t)
		if !ok {
			base.Bugf("infer: unexpected type in full type resolver: %v", t)
		}
		r.err = &FixupError{Unresolved: v}
		return t
	}
	return ty.SuperFoldTy(r, t)
}

func (r *fullResolver) FoldConst(c *ty.Const) *ty.Const {
	if r.err != nil || c.Flags()&ty.HasInfer == 0 {
		return c
	}
	c = r.infcx.ShallowResolveConst(c)
	if c.Kind() == ty.ConstInfer {
		v, ok := TyOrConstInferVarFromConst(c)
		if !ok {
			base.Bugf("infer: unexpected const in full type resolver: %v", c)
		}
		r.err = &FixupError{Unresolved: v}
		return c
	}
	return ty.SuperFoldConst(r, c)
}

// FullyResolve resolves every inference variable in v, failing with a
// *FixupError naming the first variable that is still unknown (rustc
// fully_resolve / deeply_resolve_via_region_graph). It is used by
// writeback.
func FullyResolve[T ty.Foldable[T]](infcx *InferCtxt, v T) (T, error) {
	if infcx.dead != nil {
		infcx.dead.check()
	}
	if v.Flags()&ty.HasInfer == 0 {
		return v, nil
	}
	r := &infcx.full
	if r.infcx != nil {
		r = &fullResolver{}
	}
	r.infcx = infcx
	res := v.FoldWith(r)
	err := r.err
	*r = fullResolver{}
	if err != nil {
		var zero T
		return zero, err
	}
	return res, nil
}

// ResolveNumericLiteralsWithDefault replaces `{integer}` with i32 and
// `{float}` with f64 (rustc resolve_numeric_literals_with_default, a
// diagnostics helper that callers also use for printing).
func ResolveNumericLiteralsWithDefault[T ty.Foldable[T]](infcx *InferCtxt, v T) T {
	if v.Flags()&(ty.HasInfer|ty.HasFresh) == 0 {
		return v
	}
	f := &ty.BottomUpFolder{TyOp: func(t *ty.Ty) *ty.Ty {
		if t.Kind() == ty.Infer {
			switch t.InferTy().Kind {
			case ty.IntVar, ty.FreshIntTy:
				return ty.Types.I32
			case ty.FloatVar, ty.FreshFloatTy:
				return ty.Types.F64
			}
		}
		return t
	}}
	return v.FoldWith(f)
}
