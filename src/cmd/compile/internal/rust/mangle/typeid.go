package mangle

import (
	"crypto/sha256"
	"encoding/binary"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/ty"
)

// TypeIdHash returns the 128-bit identity of the monomorphic type t used
// by `core::any::TypeId` and the `type_id` intrinsic (the role of rustc's
// tcx.type_id_hash). It is the first 16 bytes of the SHA-256 of t's
// canonical v0 type encoding (crate disambiguators included, backreferences
// relative to the start of the encoding), read as two little-endian
// halves. The encoding depends only on definition paths, crate identities
// and structure, never on interning order, so every crate of the program
// computes the same value; distinct types have distinct encodings (closure
// and coroutine types are identified by their definition and parent
// arguments, which determine the rest of their arguments).
func TypeIdHash(tcx *middle.Ctxt, t *ty.Ty) base.Uint128 {
	if t.Flags()&ty.HasAlias != 0 {
		t = middle.NormalizeErasingRegionsOf(tcx, ty.FullyMonomorphized, t)
	}
	if t.Flags()&(ty.HasParam|ty.HasInfer|ty.HasFresh|ty.HasError) != 0 {
		base.Bugf("mangle: TypeIdHash of non-monomorphic type %v", t)
	}
	m := newMangler(tcx, "", false)
	m.printType(t)
	sum := sha256.Sum256(m.out)
	m.finishDiscard()
	return base.Uint128{Lo: binary.LittleEndian.Uint64(sum[0:8]), Hi: binary.LittleEndian.Uint64(sum[8:16])}
}
