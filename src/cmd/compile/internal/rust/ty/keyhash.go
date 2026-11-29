package ty

import (
	"unsafe"

	"cmd/compile/internal/rust/base"
)

// Cheap hashes of query keys built from interned values: they combine the
// interner ids of the parts (pointer identity), never their contents. They
// are consistent with == on the hashed values and need not be well
// distributed (middle's tables mix them).

// HashMix combines a running key hash h with v.
func HashMix(h, v uint64) uint64 { return mix(h, v) }

// HashDefId returns h combined with d.
func HashDefId(h uint64, d base.DefId) uint64 { return hashDefId(h, d) }

// HashTy returns h combined with t's identity (0 for nil).
func HashTy(h uint64, t *Ty) uint64 {
	if t == nil {
		return mix(h, 0)
	}
	return mix(h, uint64(t.id))
}

// TypingEnv must stay free of padding (see TypingModeKind).
var _ [unsafe.Sizeof(TypingEnv{}) - 24]struct{}
var _ [24 - unsafe.Sizeof(TypingEnv{})]struct{}

// Hash returns a hash of the typing env.
func (e TypingEnv) Hash() uint64 {
	m := e.Mode
	h := mix(uint64(m.Kind), uint64(m.View.c))
	h = hashDefId(h, m.Anchor)
	return mix(h, uint64(e.ParamEnv.CallerBounds.ID()))
}

// Hash returns a hash of the instance kind.
func (k InstanceKind) Hash() uint64 {
	h := mix(uint64(k.Tag)|uint64(k.Reify)<<8, uint64(k.Index))
	if k.Flag {
		h = mix(h, 1)
	}
	h = hashDefId(h, k.Def)
	h = hashDefId(h, k.Def2)
	h = HashTy(h, k.Ty)
	return HashTy(h, k.Ty2)
}

// Hash returns a hash of the instance.
func (i Instance) Hash() uint64 { return mix(i.Def.Hash(), uint64(i.Args.ID())) }
