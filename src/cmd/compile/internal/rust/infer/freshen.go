package infer

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/ty"
)

// TypeFreshener replaces every unresolved inference variable by a "fresh"
// variable (FreshTy/FreshIntTy/FreshFloatTy/FreshConst) numbered in order
// of first occurrence, and every resolved one by its value, so that the
// result summarizes what inference knows so far and can key a cache (rustc
// TypeFreshener). Variables of the same class map to the same fresh
// variable. A freshener may be reused across values; [TypeFreshener.Reset]
// restarts the numbering. For one-off freshening use [FreshenNew], which
// reuses a freshener owned by the inference context.
type TypeFreshener struct {
	infcx *InferCtxt
	// tyKeys and constKeys map variable roots to fresh indices: the fresh
	// index of tyKeys[i] is i. Values have few variables, so a linear scan
	// beats a map; past linearLimit entries the maps take over.
	tyKeys    []ty.InferTy
	constKeys []uint32
	tyMap     map[ty.InferTy]uint32
	constMap  map[uint32]uint32
}

const linearLimit = 32

// NewTypeFreshener returns a freshener for infcx. Fresheners come from a
// slab owned by infcx and recycled by [InferCtxt.Release], so creating one
// per selection context costs no allocation once the context's pool entry
// is warm; like everything obtained from infcx, the freshener must not be
// used after Release.
func NewTypeFreshener(infcx *InferCtxt) *TypeFreshener {
	f := infcx.freshSlab.get()
	f.Init(infcx)
	return f
}

// freshenerChunk is the number of fresheners per slab chunk.
const freshenerChunk = 32

// freshenerSlab hands out fresheners from fixed-size chunks (never
// reallocated, so handed-out pointers stay valid) until reset.
type freshenerSlab struct {
	chunks [][]TypeFreshener
	n      int
}

func (s *freshenerSlab) get() *TypeFreshener {
	c, i := s.n/freshenerChunk, s.n%freshenerChunk
	if c == len(s.chunks) {
		s.chunks = append(s.chunks, make([]TypeFreshener, freshenerChunk))
	}
	s.n++
	return &s.chunks[c][i]
}

// reset makes every freshener available again, keeping at most keep
// chunks.
func (s *freshenerSlab) reset(keep int) {
	for _, c := range s.chunks[:min(len(s.chunks), (s.n+freshenerChunk-1)/freshenerChunk)] {
		for i := range c {
			c[i].infcx = nil
			c[i].tyMap, c[i].constMap = nil, nil
		}
	}
	if len(s.chunks) > keep {
		clear(s.chunks[keep:])
		s.chunks = s.chunks[:keep]
	}
	s.n = 0
}

// Init makes f a fresh freshener for infcx, keeping its storage. It lets a
// freshener be embedded by value in a longer-lived structure (for example
// a selection context) instead of allocated with [NewTypeFreshener].
func (f *TypeFreshener) Init(infcx *InferCtxt) {
	if f.infcx != nil && f.infcx.dead != nil {
		f.infcx.dead.check()
	}
	if infcx.dead != nil {
		infcx.dead.check()
	}
	f.infcx = infcx
	f.Reset()
}

// Reset forgets every fresh variable handed out.
func (f *TypeFreshener) Reset() {
	f.tyKeys = f.tyKeys[:0]
	f.constKeys = f.constKeys[:0]
	f.tyMap, f.constMap = nil, nil
}

// Freshen freshens v with f. Values without inference variables are
// returned without traversal.
func Freshen[T ty.Foldable[T]](f *TypeFreshener, v T) T {
	if f.infcx == nil {
		base.Bugf("infer: freshener used after its inference context was released")
	}
	if f.infcx.dead != nil {
		f.infcx.dead.check()
	}
	if v.Flags()&ty.HasInfer == 0 {
		return v
	}
	return v.FoldWith(f)
}

// FreshenNew freshens v with a new freshener (numbering from zero), using
// a scratch freshener of infcx so that nothing is allocated (rustc's
// `self.freshener()` per call). Values without inference variables are
// returned without traversal.
func FreshenNew[T ty.Foldable[T]](infcx *InferCtxt, v T) T {
	if infcx.dead != nil {
		infcx.dead.check()
	}
	if v.Flags()&ty.HasInfer == 0 {
		return v
	}
	if infcx.freshBusy {
		return v.FoldWith(NewTypeFreshener(infcx))
	}
	infcx.freshBusy = true
	f := &infcx.freshener
	f.infcx = infcx
	f.Reset()
	r := v.FoldWith(f)
	infcx.freshBusy = false
	return r
}

func (f *TypeFreshener) freshenTy(input ty.InferTy, kind ty.InferKind) *ty.Ty {
	var idx uint32
	found := false
	if f.tyMap != nil {
		idx, found = f.tyMap[input]
	} else {
		for i, k := range f.tyKeys {
			if k == input {
				idx, found = uint32(i), true
				break
			}
		}
	}
	if !found {
		idx = uint32(len(f.tyKeys))
		f.tyKeys = append(f.tyKeys, input)
		if f.tyMap != nil || len(f.tyKeys) > linearLimit {
			if f.tyMap == nil {
				f.tyMap = make(map[ty.InferTy]uint32, 2*linearLimit)
				for i, k := range f.tyKeys {
					f.tyMap[k] = uint32(i)
				}
			}
			f.tyMap[input] = idx
		}
	}
	return freshTy(kind, idx)
}

func (f *TypeFreshener) freshenConst(root uint32) *ty.Const {
	var idx uint32
	found := false
	if f.constMap != nil {
		idx, found = f.constMap[root]
	} else {
		for i, k := range f.constKeys {
			if k == root {
				idx, found = uint32(i), true
				break
			}
		}
	}
	if !found {
		idx = uint32(len(f.constKeys))
		f.constKeys = append(f.constKeys, root)
		if f.constMap != nil || len(f.constKeys) > linearLimit {
			if f.constMap == nil {
				f.constMap = make(map[uint32]uint32, 2*linearLimit)
				for i, k := range f.constKeys {
					f.constMap[k] = uint32(i)
				}
			}
			f.constMap[root] = idx
		}
	}
	return freshConst(idx)
}

// FoldTy implements [ty.TypeFolder].
func (f *TypeFreshener) FoldTy(t *ty.Ty) *ty.Ty {
	if f.infcx == nil {
		base.Bugf("infer: freshener used after its inference context was released")
	}
	if t.Flags()&ty.HasInfer == 0 {
		return t
	}
	if t.Kind() != ty.Infer {
		return ty.SuperFoldTy(f, t)
	}
	v := t.InferTy()
	infcx := f.infcx
	switch v.Kind {
	case ty.TyVar:
		root, val := infcx.tyEq.probe(v.Index)
		if val.known != nil {
			return f.FoldTy(val.known)
		}
		return f.freshenTy(ty.InferTy{Kind: ty.TyVar, Index: root}, ty.FreshTy)
	case ty.IntVar:
		root, val := infcx.ints.probe(v.Index)
		if val.Kind != IntUnknown {
			return intValueTy(val)
		}
		return f.freshenTy(ty.InferTy{Kind: ty.IntVar, Index: root}, ty.FreshIntTy)
	case ty.FloatVar:
		root, val := infcx.floats.probe(v.Index)
		if val.Known {
			return ty.NewFloat(val.Float)
		}
		return f.freshenTy(ty.InferTy{Kind: ty.FloatVar, Index: root}, ty.FreshFloatTy)
	}
	base.Bugf("infer: trying to freshen already-freshened type %v", t)
	return nil
}

// FoldConst implements [ty.TypeFolder].
func (f *TypeFreshener) FoldConst(c *ty.Const) *ty.Const {
	if f.infcx == nil {
		base.Bugf("infer: freshener used after its inference context was released")
	}
	if c.Flags()&ty.HasInfer == 0 {
		return c
	}
	if c.Kind() != ty.ConstInfer {
		return ty.SuperFoldConst(f, c)
	}
	v := c.InferConst()
	if v.Kind != ty.ConstVar {
		base.Bugf("infer: trying to freshen already-freshened const %v", c)
	}
	root, val := f.infcx.consts.probe(v.Index)
	if val.known != nil {
		return f.FoldConst(val.known)
	}
	return f.freshenConst(root)
}
