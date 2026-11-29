package ty

// Stable hashing (perf-design §3.4.2, §3.5): a 128-bit content hash of ty
// values that is equal across sessions and processes. It shares the
// encoder's traversal in local mode with session-independent leaves: a
// DefId is its def-path hash, a symbol its text, and the bounds of a trait
// object are ordered by def-path hash instead of by DefId. The hash is the
// first 16 bytes of the SHA-256 of that stream.

import (
	"cmp"
	"crypto/sha256"
	"slices"
	"strconv"
	"strings"
	"sync"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/codec"
)

// HashEnv supplies the session-independent identity of definitions. If it
// also implements EncodeSpan(w *codec.Writer, sp base.Span), spans of
// item-level values are hashed through it (in an edit-stable form of its
// choosing); otherwise spans are not part of the hash.
type HashEnv interface {
	// DefPathHash returns the def-path hash of d.
	DefPathHash(d base.DefId) uint64
}

type spanHashEnv interface {
	EncodeSpan(w *codec.Writer, sp base.Span)
}

type hashHooks struct{ env HashEnv }

func (h hashHooks) EncodeDefId(w *codec.Writer, d base.DefId) { w.U64(h.env.DefPathHash(d)) }
func (h hashHooks) EncodeSymbol(w *codec.Writer, s string)    { w.String(s) }
func (h hashHooks) EncodeSpan(w *codec.Writer, sp base.Span) {
	if s, ok := h.env.(spanHashEnv); ok {
		s.EncodeSpan(w, sp)
	}
}

// NewHashEnc returns an encoder in hashing mode: feed it values with its
// methods, then call [Enc.Sum]. Release it when done.
func NewHashEnc(env HashEnv) *Enc {
	e := encPool.Get().(*Enc)
	e.hw.Reset()
	e.hh = hashHooks{env}
	e.w, e.h, e.env, e.mode = &e.hw, &e.hh, env, modeHash
	return e
}

// Sum returns the stable hash of the values written since NewHashEnc or
// the previous Sum, and starts a new hash.
func (e *Enc) Sum() [16]byte {
	if e.mode != modeHash {
		base.Bugf("ty codec: Sum of an encoder that is not hashing")
	}
	s := sha256.Sum256(e.hw.Bytes())
	e.hw.Reset()
	clear(e.tys)
	clear(e.args)
	clear(e.preds)
	return [16]byte(s[:16])
}

// StableHashTy returns the stable hash of t. The helpers below start the
// stream with a class byte, so values of different classes never collide.
func StableHashTy(env HashEnv, t *Ty) [16]byte {
	e := NewHashEnc(env)
	e.w.Byte('T')
	e.Ty(t)
	s := e.Sum()
	e.Release()
	return s
}

// StableHashArgs returns the stable hash of a.
func StableHashArgs(env HashEnv, a GenericArgs) [16]byte {
	e := NewHashEnc(env)
	e.w.Byte('A')
	e.Args(a)
	s := e.Sum()
	e.Release()
	return s
}

// StableHashInstance returns the stable hash of i, the content part of the
// instance-cache key (perf-design §3.5).
func StableHashInstance(env HashEnv, i Instance) [16]byte {
	e := NewHashEnc(env)
	e.w.Byte('I')
	e.Instance(i)
	s := e.Sum()
	e.Release()
	return s
}

// canonicalExistentials returns the bounds of a trait object in the
// session-independent order: the principal, then projections, then auto
// traits, each group by def-path hash.
func (e *Enc) canonicalExistentials(eps []ExistentialPredicate) []ExistentialPredicate {
	e.eps = append(e.eps[:0], eps...)
	slices.SortStableFunc(e.eps, func(a, b ExistentialPredicate) int {
		if c := cmp.Compare(a.Kind, b.Kind); c != 0 || a.Kind == ExTrait {
			return c
		}
		return cmp.Compare(e.env.DefPathHash(a.Def), e.env.DefPathHash(b.Def))
	})
	return e.eps
}

// FormatVersion is bumped by hand on changes to the ty codec's format that
// SchemaHash does not capture.
const FormatVersion = 1

var (
	schemaOnce sync.Once
	schemaHash uint64
)

// SchemaHash returns a hash of the ty codec's schema: the format version
// and every enum the encoding writes as a tag (type, const, predicate,
// pattern, alias, instance and generic-parameter kinds, ABIs, the
// well-known types). The metadata header stores it; a mismatch means the
// file was written by an incompatible encoder.
func SchemaHash() uint64 {
	schemaOnce.Do(func() {
		var b strings.Builder
		b.WriteString("ty-codec v" + strconv.Itoa(FormatVersion) + "\n")
		b.WriteString(strings.Join(kindNames[:], ",") + "\n")
		b.WriteString(strings.Join(abiNames[:], ",") + "\n")
		counts := []int{
			int(FreshFloatTy) + 1, int(Free) + 1, int(ConstError) + 1, int(FreshConst) + 1,
			int(PredAmbiguous) + 1, int(AnonConst) + 1, int(ExAutoTrait) + 1, int(PatNotNull) + 1,
			int(InstAsyncDropGlue) + 1, int(ReifyVtable) + 1, int(ConstParamKind) + 1, int(AdtEnum) + 1,
			int(AdtIsMaybeDangling), int(AssocType) + 1, int(ContainerTraitImpl) + 1, int(RpititImpl) + 1,
			int(SpecializationAlwaysApplicable) + 1, int(PlainCoroutine) + 1, int(IntegerI128) + 1,
			numWellKnown, noTy, noConst, tagRegionOutlives, tagTypeOutlives, lifetimeParam, argRegion,
		}
		for _, c := range counts {
			b.WriteString(strconv.Itoa(c) + ",")
		}
		for v := range uint64(noTy) {
			b.WriteString(wellKnownTy(v).String() + ",")
		}
		s := sha256.Sum256([]byte(b.String()))
		for _, x := range s[:8] {
			schemaHash = schemaHash<<8 | uint64(x)
		}
	})
	return schemaHash
}
