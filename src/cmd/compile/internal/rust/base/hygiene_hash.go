package base

import (
	"crypto/sha256"
	"encoding/binary"
	"sync"
)

// StableHashEnv supplies the edit-stable identities the stable hashes of
// expansions and contexts are built from.
type StableHashEnv interface {
	// DefPathHash returns the def-path hash of d.
	DefPathHash(d DefId) uint64
	// SpanAnchor returns the def-path hash and start position of the owner
	// (item) whose span contains p, or ok=false if there is none. Positions
	// are hashed relative to it, so edits outside the owner do not change
	// the hash.
	SpanAnchor(p Pos) (anchor uint64, start Pos, ok bool)
}

// StableHasher computes stable hashes of expansions and syntax contexts:
// hashes that depend only on what the expansions are (kind, macro, edition,
// call site relative to its owner, parent chain), never on expansion or
// context numbering, so they are equal across sessions that expand crates in
// different orders and unchanged by edits outside the call site's owner.
// Imported expansions reuse the hash stored in their metadata. It memoizes
// and is safe for concurrent use.
type StableHasher struct {
	sm  *SourceMap
	env StableHashEnv

	mu    sync.Mutex
	expns map[ExpnId][16]byte
	ctxts map[SyntaxCtxt][16]byte
}

// NewStableHasher returns a hasher resolving positions in sm and
// identities through env.
func NewStableHasher(sm *SourceMap, env StableHashEnv) *StableHasher {
	return &StableHasher{sm: sm, env: env, expns: map[ExpnId][16]byte{}, ctxts: map[SyntaxCtxt][16]byte{}}
}

func sum16(b []byte) (h [16]byte) {
	s := sha256.Sum256(b)
	copy(h[:], s[:16])
	return h
}

// CtxtStableHash returns the stable hash of c: H(parent's hash, outer
// expansion's hash, transparency). The root context hashes to zero.
func (h *StableHasher) CtxtStableHash(c SyntaxCtxt) [16]byte {
	if c == RootCtxt {
		return [16]byte{}
	}
	h.mu.Lock()
	v, ok := h.ctxts[c]
	h.mu.Unlock()
	if ok {
		return v
	}
	d := c.data()
	var buf [1 + 16 + 16 + 1]byte
	buf[0] = 'c'
	p := h.CtxtStableHash(d.parent)
	copy(buf[1:], p[:])
	x := h.ExpnStableHash(d.outerExpn)
	copy(buf[17:], x[:])
	buf[33] = byte(d.outerTransparency)
	v = sum16(buf[:])
	h.mu.Lock()
	h.ctxts[c] = v
	h.mu.Unlock()
	return v
}

// ExpnStableHash returns the stable hash of x: H(parent's hash, kind,
// macro and parent-module def-path hashes, edition, flags, call-site
// context's hash, call-site position relative to its owner). The root
// expansion hashes to zero.
func (h *StableHasher) ExpnStableHash(x ExpnId) [16]byte {
	if x == RootExpn {
		return [16]byte{}
	}
	h.mu.Lock()
	v, ok := h.expns[x]
	h.mu.Unlock()
	if ok {
		return v
	}
	encodeMu.Lock()
	m := metaOf(x)
	stored, hash := m.hasHash, m.hash
	encodeMu.Unlock()
	if stored {
		v = hash
	} else {
		v = h.computeExpn(x)
	}
	h.mu.Lock()
	h.expns[x] = v
	h.mu.Unlock()
	return v
}

func (h *StableHasher) computeExpn(x ExpnId) [16]byte {
	d := x.ExpnData()
	b := make([]byte, 0, 128)
	b = append(b, 'x')
	ph := h.ExpnStableHash(d.Parent)
	b = append(b, ph[:]...)
	b = append(b, byte(d.Kind.Tag), byte(d.Kind.Macro), byte(d.Kind.AstPass), byte(d.Kind.Desugaring))
	b = binary.AppendUvarint(b, uint64(len(d.Kind.Name)))
	b = append(b, d.Kind.Name...)
	var flags byte
	if d.LocalInnerMacros {
		flags |= expnFlagLocalInnerMacros
	}
	if d.MacroDefId.IsValid() {
		flags |= expnFlagMacroDef
	}
	if d.ParentModule.IsValid() {
		flags |= expnFlagParentModule
	}
	b = append(b, byte(d.Edition), flags)
	if d.MacroDefId.IsValid() {
		b = binary.LittleEndian.AppendUint64(b, h.env.DefPathHash(d.MacroDefId))
	}
	if d.ParentModule.IsValid() {
		b = binary.LittleEndian.AppendUint64(b, h.env.DefPathHash(d.ParentModule))
	}
	ch := h.CtxtStableHash(d.CallSite.Ctxt)
	b = append(b, ch[:]...)
	b = h.appendPos(b, d.CallSite)
	return sum16(b)
}

// appendPos appends the edit-stable form of the position of s: relative to
// its owner when it has one, else relative to its file (identified by name
// and content hash).
func (h *StableHasher) appendPos(b []byte, s Span) []byte {
	if s.IsDummy() {
		return append(b, 0)
	}
	length := uint64(0)
	if s.Hi > s.Lo {
		length = uint64(s.Hi - s.Lo)
	}
	if anchor, start, ok := h.env.SpanAnchor(s.Lo); ok {
		b = append(b, 1)
		b = binary.LittleEndian.AppendUint64(b, anchor)
		b = binary.AppendVarint(b, int64(s.Lo)-int64(start))
		return binary.AppendUvarint(b, length)
	}
	if f := h.sm.File(s.Lo); f != nil {
		b = append(b, 2)
		b = binary.AppendUvarint(b, uint64(len(f.Name)))
		b = append(b, f.Name...)
		ch := f.ContentHash()
		b = append(b, ch[:]...)
		b = binary.AppendUvarint(b, uint64(s.Lo-f.Start))
		return binary.AppendUvarint(b, length)
	}
	b = append(b, 3)
	b = binary.AppendUvarint(b, uint64(s.Lo))
	return binary.AppendUvarint(b, length)
}
