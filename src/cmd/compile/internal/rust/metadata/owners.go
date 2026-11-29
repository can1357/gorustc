package metadata

import (
	"crypto/sha256"
	"runtime"
	"slices"
	"sort"
	"sync"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
)

// OWNERS: one 108-byte record per HIR owner sorted by DefIndex: {def u32,
// off u32, len u32 (into OWNERBLOBS), flags u32 (reserved, 0), base
// SpanRecord, content hash [16], signature, body and position fingerprints
// [16] (middle's owner_sig/owner_body/owner_pos_fingerprint)}.
// OWNERBLOBS: the hir.EncodeOwner store encodings.

const (
	ownerRecSize  = 108
	ownerOffBlob  = 4
	ownerOffLen   = 8
	ownerOffFlags = 12
	ownerOffBase  = 16
	ownerOffHash  = 32
	ownerOffSig   = 48
	ownerOffBody  = 64
	ownerOffPos   = 80
	ownerOffEnd   = 96
)

// ownerHashes are the per-owner hashes the crate hashes are built from.
type ownerHashes struct {
	def            base.DefId
	content        [16]byte
	sig, body, pos middle.Fingerprint
	exportsBody    bool
}

// hashOwners computes the edit-stable hashes of every owner in parallel.
func (e *encoder) hashOwners(owners []base.DefId, infos []*hir.OwnerInfo) []ownerHashes {
	out := make([]ownerHashes, len(owners))
	var next sync.Mutex
	i := 0
	var wg sync.WaitGroup
	var panicked any
	var pmu sync.Mutex
	for range runtime.GOMAXPROCS(0) {
		wg.Add(1)
		tcx := e.tcx.Fork()
		go func() {
			defer wg.Done()
			defer func() {
				if p := recover(); p != nil {
					pmu.Lock()
					if panicked == nil {
						panicked = p
					}
					pmu.Unlock()
				}
			}()
			for {
				next.Lock()
				k := i
				i++
				next.Unlock()
				if k >= len(owners) {
					return
				}
				out[k] = e.hashOwner(tcx, owners[k], infos[k])
			}
		}()
	}
	wg.Wait()
	if panicked != nil {
		panic(panicked)
	}
	return out
}

func (e *encoder) hashOwner(tcx *middle.Ctxt, def base.DefId, info *hir.OwnerInfo) ownerHashes {
	hooks := func() *hir.StableHashHooks {
		return &hir.StableHashHooks{Sources: tcx.Sess().Sources, Base: hir.OwnerSpan(info.OwnerNode()),
			DefPathHash: tcx.DefPathHash, CtxtHash: e.hasher.CtxtStableHash}
	}
	h := ownerHashes{def: def}
	h.content = hir.HashOwner(info, hooks(), hir.EncodeHash)
	h.sig = middle.OwnerSigFingerprintQuery.Get(tcx, def)
	h.body = middle.OwnerBodyFingerprintQuery.Get(tcx, def)
	h.pos = middle.OwnerPosFingerprintQuery.Get(tcx, def)
	h.exportsBody = exportsBody(tcx, def)
	return h
}

// exportsBody reports whether downstream crates may evaluate or
// instantiate the body of owner def, so that it is part of the interface:
// generic items, consts and statics, const fns and #[inline] fns.
func exportsBody(tcx *middle.Ctxt, def base.DefId) bool {
	switch tcx.DefKind(def) {
	case base.DefConst, base.DefAssocConst, base.DefStatic:
		return true
	case base.DefFn, base.DefAssocFn:
		if tcx.DefHasTypeOrConstParams(def) || tcx.Constness(def) != 0 {
			return true
		}
		for _, a := range tcx.Attrs(def) {
			if a.HasName("inline") {
				return true
			}
		}
	}
	return false
}

// encodeOwners writes OWNERS and OWNERBLOBS for every HIR owner of the
// crate and returns their hashes in DefIndex order.
func (e *encoder) encodeOwners() (owners, blobs []byte, hashes []ownerHashes) {
	// Every HIR owner, synthetic ones (RPITIT associated types) included.
	var defs []base.DefId
	for i := range e.tcx.NumDefs(e.c) {
		if d := (base.DefId{Krate: e.c, Index: base.DefIndex(i)}); e.tcx.IsHirOwner(d) {
			defs = append(defs, d)
		}
	}
	infos := make([]*hir.OwnerInfo, len(defs))
	for i, d := range defs {
		infos[i] = e.tcx.HirOwnerInfo(d)
	}
	hashes = e.hashOwners(defs, infos)
	owners = make([]byte, len(defs)*ownerRecSize)
	var bw []byte
	for i, d := range defs {
		blob := hir.EncodeOwner(infos[i], e, hir.EncodeStore)
		rec := owners[i*ownerRecSize:]
		le.PutUint32(rec, e.localIndex(d, "owner"))
		le.PutUint32(rec[ownerOffBlob:], uint32(len(bw)))
		le.PutUint32(rec[ownerOffLen:], uint32(len(blob)))
		putSpanRecord(rec[ownerOffBase:], e.spans.Record(hir.OwnerSpan(infos[i].OwnerNode())))
		copy(rec[ownerOffHash:], hashes[i].content[:])
		putFingerprint(rec[ownerOffSig:], hashes[i].sig)
		putFingerprint(rec[ownerOffBody:], hashes[i].body)
		putFingerprint(rec[ownerOffPos:], hashes[i].pos)
		bw = append(bw, blob...)
	}
	return owners, bw, hashes
}

func (cr *Crate) ownerRec(def base.DefIndex) []byte {
	b := cr.secs[secOwners]
	n := len(b) / ownerRecSize
	i := sort.Search(n, func(i int) bool { return le.Uint32(b[i*ownerRecSize:]) >= uint32(def) })
	if i == n || le.Uint32(b[i*ownerRecSize:]) != uint32(def) {
		return nil
	}
	return b[i*ownerRecSize : (i+1)*ownerRecSize]
}

// Owner decodes HIR owner def (hir_owner); nil if def is not an owner of
// the crate. The hir_owner query memoizes it.
func (cr *Crate) Owner(def base.DefId) *hir.OwnerInfo {
	rec := cr.ownerRec(def.Index)
	if rec == nil {
		return nil
	}
	defer cr.recoverCorrupt()
	off, n := uint64(le.Uint32(rec[ownerOffBlob:])), uint64(le.Uint32(rec[ownerOffLen:]))
	blobs := cr.secs[secOwnerBlobs]
	if off+n > uint64(len(blobs)) {
		cr.corrupt("owner %d out of bounds", def.Index)
	}
	return hir.DecodeOwner(blobs[off:off+n:off+n], cr)
}

// OwnerHash returns the content hash and the base span of owner def.
func (cr *Crate) OwnerHash(def base.DefId) (hash [16]byte, baseSpan base.Span, ok bool) {
	rec := cr.ownerRec(def.Index)
	if rec == nil {
		return hash, baseSpan, false
	}
	copy(hash[:], rec[ownerOffHash:])
	return hash, cr.spans().FromRecord(getSpanRecord(rec[ownerOffBase:])), true
}

// NumOwners returns the number of HIR owners of the crate.
func (cr *Crate) NumOwners() int { return len(cr.secs[secOwners]) / ownerRecSize }

// OwnerDefs returns the HIR owners of the crate in DefIndex order.
func (cr *Crate) OwnerDefs() []base.DefId {
	out := make([]base.DefId, cr.NumOwners())
	for i := range out {
		out[i] = cr.localDef(le.Uint32(cr.secs[secOwners][i*ownerRecSize:]))
	}
	return out
}

// crateHashes computes the content hash (every owner hash in def-path
// hash order plus every non-HIR table) and the interface hash (what
// downstream analysis can observe: definitions without spans, owner
// signatures and exported bodies, span-free module children, attributes,
// macros, item and impl tables, lang/diagnostic items and features).
func (e *encoder) crateHashes(hashes []ownerHashes, secs *[maxSections][]byte, iface []byte) (ifaceHash, content [32]byte) {
	slices.SortFunc(hashes, func(a, b ownerHashes) int {
		return compareBytes(e.defKey(a.def), e.defKey(b.def))
	})
	ch, ih := sha256.New(), sha256.New()
	var b [16]byte
	for _, h := range hashes {
		ch.Write(h.content[:])
		putFingerprint(b[:], h.sig)
		ih.Write(b[:])
		if h.exportsBody {
			putFingerprint(b[:], h.body)
			ih.Write(b[:])
		}
	}
	for id, s := range secs {
		switch sectionID(id) {
		case secOwners, secOwnerBlobs, secHeader:
			continue
		}
		var n [8]byte
		le.PutUint64(n[:], uint64(len(s)))
		ch.Write(n[:])
		ch.Write(s)
	}
	ih.Write(iface)
	copy(content[:], ch.Sum(nil))
	copy(ifaceHash[:], ih.Sum(nil))
	return ifaceHash, content
}

func putFingerprint(b []byte, fp middle.Fingerprint) {
	le.PutUint64(b, fp[0])
	le.PutUint64(b[8:], fp[1])
}

func getFingerprint(b []byte) middle.Fingerprint {
	return middle.Fingerprint{le.Uint64(b), le.Uint64(b[8:])}
}

// ownerFP returns the fingerprint at offset off of the OWNERS record of
// the owner containing def (owner_sig/body/pos_fingerprint).
func (cr *Crate) ownerFP(tcx *middle.Ctxt, def base.DefId, off int) middle.Fingerprint {
	owner := def
	if !tcx.IsHirOwner(def) {
		owner = tcx.LocalDefIdToHirId(def).Owner
	}
	rec := cr.ownerRec(owner.Index)
	if rec == nil {
		base.Bugf("metadata: %v is not a HIR owner of crate %s", owner, cr.name())
	}
	return getFingerprint(rec[off:])
}

// OwnerFingerprint is the change-detection record of one owner of a
// crate: its def-path hash and its signature, body and position
// fingerprints.
type OwnerFingerprint struct {
	DPH            uint64
	Sig, Body, Pos middle.Fingerprint
}

// OwnerFingerprints returns the fingerprints of every owner of the crate,
// sorted by def-path hash.
func (cr *Crate) OwnerFingerprints() []OwnerFingerprint {
	b := cr.secs[secOwners]
	out := make([]OwnerFingerprint, len(b)/ownerRecSize)
	for i := range out {
		rec := b[i*ownerRecSize:]
		out[i] = OwnerFingerprint{DPH: cr.DefPathHash(base.DefIndex(le.Uint32(rec))), Sig: getFingerprint(rec[ownerOffSig:]),
			Body: getFingerprint(rec[ownerOffBody:]), Pos: getFingerprint(rec[ownerOffPos:])}
	}
	slices.SortFunc(out, func(a, b OwnerFingerprint) int {
		switch {
		case a.DPH < b.DPH:
			return -1
		case a.DPH > b.DPH:
			return 1
		}
		return 0
	})
	return out
}
