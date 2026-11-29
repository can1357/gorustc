package collect

import (
	"encoding/binary"
	"hash"
	"hash/fnv"
	"slices"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/ty"
)

// Fingerprints for dependency recording (middle/deps.go): a cached result
// that read the impls of a trait in a crate, or a crate-level table, stays
// valid while the fingerprint is unchanged. This is the single local
// provider of both queries; metadata's extern providers for upstream crates
// must compute the same values. Definitions are hashed by def-path hash, so
// the fingerprints are stable across sessions.

func init() {
	providers = append(providers, func() {
		middle.ImplSetFingerprintQuery.Provide(implSetFingerprint)
		middle.CrateTableFingerprintQuery.Provide(crateTableFingerprint)
	})
}

type fpHasher struct {
	tcx *middle.Ctxt
	h   hash.Hash
	b   [binary.MaxVarintLen64]byte
}

func newFPHasher(tcx *middle.Ctxt) *fpHasher { return &fpHasher{tcx: tcx, h: fnv.New128a()} }

func (f *fpHasher) u64(v uint64) { f.h.Write(f.b[:binary.PutUvarint(f.b[:], v)]) }

func (f *fpHasher) str(s string) {
	f.u64(uint64(len(s)))
	f.h.Write([]byte(s))
}

func (f *fpHasher) def(d base.DefId) {
	if !d.IsValid() {
		f.u64(0)
		return
	}
	f.u64(f.tcx.DefPathHash(d))
}

func (f *fpHasher) simplified(st ty.SimplifiedType) {
	f.u64(uint64(st.Kind))
	f.u64(uint64(st.Sub))
	f.u64(uint64(st.N))
	f.def(st.Def)
}

func (f *fpHasher) sum() middle.Fingerprint {
	s := f.h.Sum(nil)
	return middle.Fingerprint{binary.LittleEndian.Uint64(s[:8]), binary.LittleEndian.Uint64(s[8:])}
}

// implSetFingerprint hashes the impls of key.Trait in key.Crate (none is a
// valid, hashed state): each impl's def-path hash and simplified self type,
// in definition order.
func implSetFingerprint(tcx *middle.Ctxt, key middle.ImplSetKey) middle.Fingerprint {
	f := newFPHasher(tcx)
	f.def(key.Trait)
	hs := tcx.CrateTraitImpls(key.Crate)[key.Trait]
	f.u64(uint64(len(hs)))
	for _, h := range hs {
		f.def(h.Impl)
		f.u64(uint64(h.SelfTyKind))
		f.simplified(h.SelfTy)
	}
	return f.sum()
}

// crateTableFingerprint hashes crate-level table key.Table of key.Crate.
func crateTableFingerprint(tcx *middle.Ctxt, key middle.CrateTableKey) middle.Fingerprint {
	f := newFPHasher(tcx)
	f.u64(uint64(key.Table))
	flag := func(b bool) {
		v := uint64(0)
		if b {
			v = 1
		}
		f.u64(v)
	}
	switch key.Table {
	case middle.CrateTableCodegenRoots:
		rows := tcx.CrateCodegenRoots(key.Crate)
		f.u64(uint64(len(rows)))
		for _, r := range rows {
			f.def(r.Def)
			flag(r.Generic)
			f.u64(uint64(r.Linkage))
			f.str(r.Symbol)
			f.u64(uint64(r.Role))
		}
	case middle.CrateTableNativeLibs:
		libs := tcx.CrateNativeLibs(key.Crate)
		f.u64(uint64(len(libs)))
		for _, l := range libs {
			f.str(l.Kind)
			f.str(l.Name)
			flag(l.Verbatim)
			flag(l.WholeArchive)
			flag(l.NoBundle)
			flag(l.NoAsNeeded)
			f.str(l.Path)
		}
	case middle.CrateTableIncoherentImpls:
		m := tcx.CrateInherentImpls(key.Crate).IncoherentImpls
		type kv struct {
			k   ty.SimplifiedType
			enc [4]uint64
		}
		enc := make([]kv, 0, len(m))
		for st := range m {
			d := uint64(0)
			if st.Def.IsValid() {
				d = tcx.DefPathHash(st.Def)
			}
			enc = append(enc, kv{st, [4]uint64{uint64(st.Kind), uint64(st.Sub), uint64(st.N), d}})
		}
		// Map order is random: order by the stable encoding of the key.
		slices.SortFunc(enc, func(a, b kv) int {
			for i := range a.enc {
				if a.enc[i] != b.enc[i] {
					if a.enc[i] < b.enc[i] {
						return -1
					}
					return 1
				}
			}
			return 0
		})
		f.u64(uint64(len(enc)))
		for _, e := range enc {
			f.simplified(e.k)
			impls := m[e.k]
			f.u64(uint64(len(impls)))
			for _, impl := range impls {
				f.def(impl)
			}
		}
	case middle.CrateTableLangItems, middle.CrateTableDiagnosticItems:
		rows := tcx.CrateLangItemDefs(key.Crate)
		if key.Table == middle.CrateTableDiagnosticItems {
			rows = tcx.CrateDiagnosticItemDefs(key.Crate)
		}
		f.u64(uint64(len(rows)))
		for _, r := range rows {
			f.str(r.Name)
			f.def(r.Def)
		}
	case middle.CrateTableFeatures:
		names := tcx.CrateFeatures(key.Crate).Names()
		f.u64(uint64(len(names)))
		for _, n := range names {
			f.str(n)
		}
	case middle.CrateTableDeps:
		ex := tcx.Crate(key.Crate).Externs
		f.u64(uint64(len(ex)))
		for _, e := range ex {
			f.str(e.Name)
			f.u64(tcx.Crate(e.Crate).StableID)
		}
	case middle.CrateTableDefs:
		return tcx.DefTableFingerprint(key.Crate)
	default:
		base.Bugf("collect: crate_table_fingerprint of unknown table %d", key.Table)
	}
	return f.sum()
}
