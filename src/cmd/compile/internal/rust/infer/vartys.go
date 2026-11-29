package infer

import (
	"sync/atomic"

	"cmd/compile/internal/rust/ty"
)

// Interned inference-variable types and consts are the same in every
// inference context (`?3` is one *ty.Ty process-wide), so the low indices
// are cached in process-wide tables filled on first use. This keeps
// creating and resolving variables free of interner lookups.

const varCacheSize = 1 << 12

var (
	tyVarCache    [varCacheSize]atomic.Pointer[ty.Ty]
	intVarCache   [varCacheSize]atomic.Pointer[ty.Ty]
	floatVarCache [varCacheSize]atomic.Pointer[ty.Ty]
	constVarCache [varCacheSize]atomic.Pointer[ty.Const]
	freshCache    [3][varCacheSize]atomic.Pointer[ty.Ty]
	freshCtCache  [varCacheSize]atomic.Pointer[ty.Const]
)

func cachedInferTy(cache *[varCacheSize]atomic.Pointer[ty.Ty], kind ty.InferKind, i uint32) *ty.Ty {
	if i >= varCacheSize {
		return ty.NewInfer(ty.InferTy{Kind: kind, Index: i})
	}
	if t := cache[i].Load(); t != nil {
		return t
	}
	t := ty.NewInfer(ty.InferTy{Kind: kind, Index: i})
	cache[i].Store(t)
	return t
}

// tyVarTy returns the type of type variable v.
func tyVarTy(v uint32) *ty.Ty { return cachedInferTy(&tyVarCache, ty.TyVar, v) }

// intVarTy returns the type of integer variable v.
func intVarTy(v uint32) *ty.Ty { return cachedInferTy(&intVarCache, ty.IntVar, v) }

// floatVarTy returns the type of float variable v.
func floatVarTy(v uint32) *ty.Ty { return cachedInferTy(&floatVarCache, ty.FloatVar, v) }

// constVarConst returns the const of const variable v.
func constVarConst(v uint32) *ty.Const {
	if v >= varCacheSize {
		return ty.NewInferConst(ty.InferConst{Kind: ty.ConstVar, Index: v})
	}
	if c := constVarCache[v].Load(); c != nil {
		return c
	}
	c := ty.NewInferConst(ty.InferConst{Kind: ty.ConstVar, Index: v})
	constVarCache[v].Store(c)
	return c
}

// freshTy returns the fresh type of kind (FreshTy, FreshIntTy or
// FreshFloatTy) with index i.
func freshTy(kind ty.InferKind, i uint32) *ty.Ty {
	return cachedInferTy(&freshCache[kind-ty.FreshTy], kind, i)
}

// freshConst returns the fresh const with index i.
func freshConst(i uint32) *ty.Const {
	if i >= varCacheSize {
		return ty.NewInferConst(ty.InferConst{Kind: ty.FreshConst, Index: i})
	}
	if c := freshCtCache[i].Load(); c != nil {
		return c
	}
	c := ty.NewInferConst(ty.InferConst{Kind: ty.FreshConst, Index: i})
	freshCtCache[i].Store(c)
	return c
}
