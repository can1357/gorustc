package middle

import (
	"encoding/binary"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
)

// Local providers of the owner fingerprints (dependency recording): the
// HIR owner content hashes of hir.HashOwner in signature and body mode,
// with the edit-stable span, context and DefId forms of
// hir.StableHashHooks, exactly as the metadata encoder computes them for
// its OWNERS table (whose extern providers serve upstream crates), and the
// owner's absolute base position.

func init() {
	OwnerSigFingerprintQuery.Provide(func(tcx *Ctxt, def base.DefId) Fingerprint {
		return tcx.ownerHash(def, hir.EncodeSignatureHash)
	})
	OwnerBodyFingerprintQuery.Provide(func(tcx *Ctxt, def base.DefId) Fingerprint {
		return tcx.ownerHash(def, hir.EncodeBodyHash)
	})
	OwnerPosFingerprintQuery.Provide(ownerPosFingerprint)
}

// ownerOf returns the HIR owner containing def.
func (tcx *Ctxt) ownerOf(def base.DefId) base.DefId {
	if tcx.IsHirOwner(def) {
		return def
	}
	return tcx.LocalDefIdToHirId(def).Owner
}

// stableHasher returns the compilation's stable hasher of expansions and
// syntax contexts.
func (tcx *Ctxt) stableHasher() *base.StableHasher {
	g := tcx.g
	g.stableHasherOnce.Do(func() {
		g.stableHasher = base.NewStableHasher(g.sess.Sources, stableEnv{&Ctxt{g: g}})
	})
	return g.stableHasher
}

type stableEnv struct{ tcx *Ctxt }

func (e stableEnv) DefPathHash(d base.DefId) uint64 { return e.tcx.DefPathHash(d) }

func (stableEnv) SpanAnchor(base.Pos) (uint64, base.Pos, bool) { return 0, 0, false }

func (tcx *Ctxt) ownerHash(def base.DefId, mode hir.EncodeMode) Fingerprint {
	// Fingerprints are base inputs, never dependencies themselves: the
	// owner reads below must not record (they would cycle through
	// RecordOwnerSig/Body).
	tcx.noRecord++
	defer func() { tcx.noRecord-- }()
	owner := tcx.ownerOf(def)
	info := tcx.HirOwnerInfo(owner)
	h := hir.HashOwner(info, &hir.StableHashHooks{Sources: tcx.Sess().Sources, Base: hir.OwnerSpan(info.OwnerNode()),
		DefPathHash: tcx.DefPathHash, CtxtHash: tcx.stableHasher().CtxtStableHash}, mode)
	return Fingerprint{binary.LittleEndian.Uint64(h[:8]), binary.LittleEndian.Uint64(h[8:])}
}

// ownerPosFingerprint hashes the owner's base position as rustc's
// diagnostics and Location constants see it: the file's name, the line and
// the (character) column of the owner span's start.
func ownerPosFingerprint(tcx *Ctxt, def base.DefId) Fingerprint {
	tcx.noRecord++
	defer func() { tcx.noRecord-- }()
	owner := tcx.ownerOf(def)
	sp := hir.OwnerSpan(tcx.HirOwnerInfo(owner).OwnerNode())
	if f := tcx.Sess().Sources.File(sp.Lo); f != nil && !sp.IsDummy() {
		line, col := f.CharLineCol(sp.Lo)
		return OwnerPosFingerprintOf(tcx.SourceFileName(f), line, col)
	}
	return Fingerprint{}
}

// OwnerPosFingerprintOf is the owner position fingerprint of an owner
// starting at line and (character) column col of the file named name (as
// SourceFileName names it); metadata's extern provider must use it.
func OwnerPosFingerprintOf(name string, line, col int) Fingerprint {
	var h fpHasher
	h.str(name)
	h.u64(uint64(line)<<32 | uint64(col))
	return h.sum()
}

// fpHasher is a deterministic 128-bit hash (no per-process seed:
// fingerprints are persisted).
type fpHasher struct{ a, b uint64 }

func (h *fpHasher) u64(v uint64) {
	h.a = (h.a ^ v) * 0x9E3779B97F4A7C15
	h.b = (h.b+v)*0xC2B2AE3D27D4EB4F ^ h.a>>29
}

func (h *fpHasher) str(s string) {
	h.u64(uint64(len(s)))
	for len(s) >= 8 {
		h.u64(binary.LittleEndian.Uint64([]byte(s[:8])))
		s = s[8:]
	}
	var t uint64
	for i := range len(s) {
		t |= uint64(s[i]) << (8 * i)
	}
	h.u64(t)
}

func (h *fpHasher) sum() Fingerprint { return Fingerprint{h.a ^ h.b>>31, h.b ^ h.a>>17} }
