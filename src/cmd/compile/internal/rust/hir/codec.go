package hir

//go:generate go run ./internal/codecgen

import (
	"cmp"
	"crypto/sha256"
	"fmt"
	"slices"
	"sort"
	"sync"
	"sync/atomic"
	"unsafe"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/codec"
	"cmd/compile/internal/rust/syntax"
)

// This file is the hand-written part of the HIR owner codec; the
// per-type encoders and decoders are generated into codec_gen.go by
// internal/codecgen from the type declarations of this package.
//
// Store encoding of an owner:
//
//	owner         DefId
//	numNodes      uvarint: the number of ItemLocalIds of the owner
//	owner node    OwnerNode (the tree; each body is encoded inline right
//	              after the BodyId that references it)
//	attrs         uvarint n, then n × (local, length-prefixed
//	              syntax.EncodeAttrs), decoded per node on first access
//	defineOpaque  []DefinedOpaque
//	traitMap      uvarint n, then n × (local, []TraitCandidate)
//
// Leaves that need context go through [CodecHooks]: spans and strings
// (syntax.SpanEncoder, shared with the token and attribute codec of
// package syntax), DefIds, and the macro definition of a macro item.
// A HirId of the owner itself is its local id; any other HirId carries its
// owner's DefId.

// CodecHooks encode the context-dependent leaves of HIR: spans and
// strings (the same hooks package syntax uses for tokens and attributes)
// and DefIds.
type CodecHooks interface {
	syntax.SpanEncoder
	EncodeDefId(w *codec.Writer, d base.DefId)
}

// DecodeHooks decode what [CodecHooks] wrote.
type DecodeHooks interface {
	syntax.SpanDecoder
	DecodeDefId(r *codec.Reader) base.DefId
}

// EncodeMode selects what [EncodeOwner] produces.
type EncodeMode uint8

const (
	// EncodeStore produces the decodable form ([DecodeOwner]).
	EncodeStore EncodeMode = iota
	// EncodeHash produces the input of the owner's content hash: the whole
	// owner, with the owner's own HirIds replaced by their order of first
	// appearance so that local id numbering never leaks into the hash. It
	// is not decodable.
	EncodeHash
	// EncodeSignatureHash is EncodeHash without the owner's main body (the
	// body of a fn, method, const or static; nested bodies inside the
	// signature, such as array lengths and const parameter defaults, are
	// kept), and without the attributes and trait-map entries of nodes in
	// that body. It is the HIR part of a crate's interface hash.
	EncodeSignatureHash
	// EncodeBodyHash encodes only the owner's main body (with the
	// attributes and trait-map entries of its nodes); empty owner encoding
	// if there is none.
	EncodeBodyHash
)

// EncodeOwner encodes an owner. In the hash modes, h should write
// edit-stable forms of spans and DefIds (see [StableHashHooks]).
func EncodeOwner(info *OwnerInfo, h CodecHooks, mode EncodeMode) []byte {
	e := newOwnerEnc(info, h, mode)
	defer e.release()
	return e.encode()
}

// HashOwner returns the 128-bit content hash of an owner in one of the
// hash modes: the truncated SHA-256 of [EncodeOwner]'s output.
func HashOwner(info *OwnerInfo, h CodecHooks, mode EncodeMode) [16]byte {
	if mode == EncodeStore {
		base.Bugf("HashOwner: EncodeStore is not a hash mode")
	}
	e := newOwnerEnc(info, h, mode)
	defer e.release()
	sum := sha256.Sum256(e.encode())
	var out [16]byte
	copy(out[:], sum[:16])
	return out
}

// DecodeOwner decodes an owner encoded with [EncodeStore], rebuilding its
// node table and the parenting of nested owners with [IndexOwner] as
// lowering does. b and h are retained: attributes are decoded from b on
// first access, so b must stay unmodified while the owner is in use (a
// view of a mapped metadata file). A malformed encoding panics with a
// *codec.Error.
func DecodeOwner(b []byte, h DecodeHooks) *OwnerInfo {
	d := decPool.Get().(*ownerDec)
	defer func() {
		off := d.r.Pos()
		// Keep the arena: the next owner decoded by this decoder takes
		// its objects from the rest of the same chunks.
		d.r, d.buf, d.h, d.owner, d.bodies = nil, nil, nil, base.DefId{}, nil
		decPool.Put(d)
		if r := recover(); r != nil {
			if _, ok := r.(*codec.Error); ok {
				panic(r)
			}
			// Input that decodes into a malformed tree fails in
			// indexOwner's checks or on the missing parts.
			panic(&codec.Error{Off: off, Msg: fmt.Sprintf("hir owner: malformed tree: %v", r)})
		}
	}()
	d.r = codec.NewReader(b)
	d.buf = b
	d.h = h
	return d.decode()
}

type ownerEnc struct {
	w    *codec.Writer
	h    CodecHooks
	mode EncodeMode
	info *OwnerInfo

	owner    base.DefId
	nodes    *OwnerNodes
	emitted  []bool // by local id: body already encoded
	mainBody ItemLocalId
	hasMain  bool
	// ord maps the owner's local ids to 1 + their order of first
	// appearance (hash modes).
	ord     []uint32
	nextOrd uint32
}

var encWriters = sync.Pool{New: func() any { return new(codec.Writer) }}

func newOwnerEnc(info *OwnerInfo, h CodecHooks, mode EncodeMode) *ownerEnc {
	n := info.Nodes.NumNodes()
	e := &ownerEnc{
		w:       encWriters.Get().(*codec.Writer),
		h:       h,
		mode:    mode,
		info:    info,
		owner:   info.Nodes.Owner,
		nodes:   info.Nodes,
		emitted: make([]bool, n),
	}
	e.w.Reset()
	if mode != EncodeStore {
		e.ord = make([]uint32, n)
		e.ord[0] = 1
		e.nextOrd = 1
		if b, ok := OwnerBodyId(info.OwnerNode()); ok && b.HirId.Owner == e.owner {
			e.mainBody, e.hasMain = b.HirId.Local, true
		}
	}
	return e
}

func (e *ownerEnc) release() {
	e.w.Reset()
	encWriters.Put(e.w)
	e.w = nil
}

func (e *ownerEnc) encode() []byte {
	if e.mode == EncodeBodyHash {
		e.defId(e.owner)
		if e.hasMain {
			e.bodyId(BodyId{HirId: HirId{Owner: e.owner, Local: e.mainBody}})
		}
		e.sideTables()
		return append([]byte(nil), e.w.Bytes()...)
	}
	e.defId(e.owner)
	e.w.Int(e.info.Nodes.NumNodes())
	e.enc_OwnerNode(e.info.OwnerNode())
	if e.mode == EncodeStore {
		for _, b := range e.nodes.bodies {
			if l := b.Value.HirId.Local; !e.emitted[l] {
				base.Bugf("hir codec: body %d of owner %v is not referenced from its tree", l, e.owner)
			}
		}
	}
	e.sideTables()
	return append([]byte(nil), e.w.Bytes()...)
}

// sideTables encodes the attributes, define_opaque and trait map. In the
// hash modes, entries are keyed by order of appearance and entries of
// nodes not encoded (outside the selected part of the owner) are left out.
func (e *ownerEnc) sideTables() {
	akeys, avals := e.info.Attrs.All()
	order := e.selectOrder(akeys)
	e.w.Int(len(order))
	var scratch *codec.Writer
	if e.mode == EncodeStore {
		scratch = encWriters.Get().(*codec.Writer)
		defer encWriters.Put(scratch)
	}
	for _, i := range order {
		e.localKey(akeys[i])
		if scratch != nil {
			// Length-prefixed, so the decoder can skip it and decode the
			// attributes of a node on first access.
			scratch.Reset()
			syntax.EncodeAttrs(scratch, avals[i], e.h)
			e.w.Blob(scratch.Bytes())
		} else {
			syntax.EncodeAttrs(e.w, avals[i], e.h)
		}
	}
	if e.mode != EncodeBodyHash {
		e.encDefinedOpaques(e.info.Attrs.DefineOpaque)
	}
	traits := e.info.traits
	tkeys := make([]ItemLocalId, len(traits))
	for i := range traits {
		tkeys[i] = traits[i].Local
	}
	order = e.selectOrder(tkeys)
	e.w.Int(len(order))
	for _, i := range order {
		e.localKey(tkeys[i])
		e.encTraitCandidates(traits[i].Traits)
	}
}

func (e *ownerEnc) encDefinedOpaques(s []DefinedOpaque) {
	if s == nil {
		e.w.Byte(0)
		return
	}
	e.w.Int(len(s) + 1)
	for i := range s {
		e.enc_DefinedOpaque(&s[i])
	}
}

func (e *ownerEnc) encTraitCandidates(s []TraitCandidate) {
	if s == nil {
		e.w.Byte(0)
		return
	}
	e.w.Int(len(s) + 1)
	for i := range s {
		e.enc_TraitCandidate(&s[i])
	}
}

// selectOrder returns the indexes of the (increasing) keys of a side
// table in encoding order: all of them in the Store mode; in the hash
// modes, only the keys of nodes that were encoded, by order of
// appearance.
func (e *ownerEnc) selectOrder(keys []ItemLocalId) []int {
	out := make([]int, 0, len(keys))
	for i, l := range keys {
		if e.mode == EncodeStore || (int(l) < len(e.ord) && e.ord[l] != 0) {
			out = append(out, i)
		}
	}
	if e.mode != EncodeStore {
		sort.Slice(out, func(i, j int) bool { return e.ord[keys[out[i]]] < e.ord[keys[out[j]]] })
	}
	return out
}

func (e *ownerEnc) localKey(l ItemLocalId) {
	if e.mode == EncodeStore {
		e.w.Uvarint(uint64(l))
	} else {
		e.w.Uvarint(uint64(e.ord[l]))
	}
}

// ident writes an identifier: its name, then its span.
func (e *ownerEnc) ident(id *base.Ident) {
	e.h.EncodeSymbol(e.w, id.Name)
	e.h.EncodeSpan(e.w, id.Span)
}

func (e *ownerEnc) defId(d base.DefId) {
	if !d.IsValid() {
		e.w.Byte(0)
		return
	}
	e.w.Byte(1)
	e.h.EncodeDefId(e.w, d)
}

// hirId writes 0 for an invalid id, 1 + DefId + local for an id of another
// owner, and 2 + local (Store) or 2 + order of appearance (hash modes) for
// an id of this owner.
func (e *ownerEnc) hirId(id HirId) {
	switch {
	case id.Local == InvalidLocalId && !id.Owner.IsValid():
		e.w.Byte(0)
	case id.Owner != e.owner || int(id.Local) >= len(e.emitted):
		e.w.Byte(1)
		e.defId(id.Owner)
		e.w.Uvarint(uint64(id.Local))
	case e.mode == EncodeStore:
		e.w.Uvarint(uint64(id.Local) + 2)
	default:
		if e.ord[id.Local] == 0 {
			e.nextOrd++
			e.ord[id.Local] = e.nextOrd
		}
		e.w.Uvarint(uint64(e.ord[id.Local]) + 1)
	}
}

// bodyId writes the id and then, the first time a body of this owner is
// referenced, the body itself (flag 1); flag 0 means no body follows.
func (e *ownerEnc) bodyId(id BodyId) {
	e.hirId(id.HirId)
	l := id.HirId.Local
	if id.HirId.Owner != e.owner || int(l) >= len(e.emitted) || e.emitted[l] {
		e.w.Byte(0)
		return
	}
	b := e.nodes.body(l)
	if b == nil || (e.mode == EncodeSignatureHash && e.hasMain && l == e.mainBody) {
		e.w.Byte(0)
		return
	}
	e.emitted[l] = true
	e.w.Byte(1)
	e.enc_Body(b)
}

func (e *ownerEnc) macroDef(m *syntax.MacroDef) {
	if m == nil {
		e.w.Byte(0)
		return
	}
	e.w.Byte(1)
	syntax.EncodeMacroDef(e.w, m, e.h)
}

type ownerDec struct {
	// The decoder's arena persists across the owners it decodes (see
	// decPool), so consecutive owners share chunks.
	Arena
	r      *codec.Reader
	buf    []byte
	h      DecodeHooks
	owner  base.DefId
	bodies []*Body
}

var decPool = sync.Pool{New: func() any { return new(ownerDec) }}

func (d *ownerDec) corrupt(msg string) {
	panic(&codec.Error{Off: d.r.Pos(), Msg: "hir owner: " + msg})
}

func (d *ownerDec) decode() *OwnerInfo {
	d.owner = d.defId()
	numNodes := d.length(d.r.Int())
	if numNodes < 1 {
		d.corrupt("no nodes")
	}
	d.bodies = nil
	node, ok := d.dec_OwnerNode().(OwnerNode)
	if !ok {
		d.corrupt("missing owner node")
	}
	info := &OwnerInfo{}
	if s, isSynth := node.(*Synthetic); isSynth {
		if numNodes != 1 || s.OwnerId != d.owner || len(d.bodies) != 0 {
			d.corrupt("malformed synthetic owner")
		}
		info.Nodes = NewSyntheticOwner(s.OwnerId)
	} else {
		// Nested bodies are decoded (and appended) before the bodies
		// containing them.
		bodies := d.bodies
		slices.SortFunc(bodies, func(a, b *Body) int { return cmp.Compare(a.Value.HirId.Local, b.Value.HirId.Local) })
		if it, isItem := node.(*Item); isItem {
			// The fake body of a global_asm! shares the item's InlineAsm.
			if ga, isAsm := it.Kind.(*ItemGlobalAsm); isAsm {
				if b := findBody(bodies, ga.FakeBody.HirId.Local); b != nil {
					if a, ok := b.Value.Kind.(*InlineAsm); ok {
						ga.Asm = a
					}
				}
			}
		}
		info.Nodes, info.parenting = indexOwner(node, bodies, numNodes)
	}
	// Attributes: recorded here, decoded per node on first access.
	if na := d.r.Int(); na != 0 {
		la := &lazyAttrs{keys: make([]ItemLocalId, na), offs: make([]uint32, na), data: d.buf, h: d.h,
			vals: make([]atomic.Pointer[[]*syntax.Attribute], na)}
		for i := range na {
			la.keys[i] = ItemLocalId(d.r.Uvarint())
			n := d.r.Int()
			la.offs[i] = uint32(d.r.Pos())
			d.r.Skip(n)
		}
		info.Attrs.lazy = la
	}
	if m := d.r.Int(); m != 0 {
		s := make([]DefinedOpaque, m-1)
		for i := range s {
			d.dec_DefinedOpaque(&s[i])
		}
		info.Attrs.DefineOpaque = s
	}
	if nt := d.r.Int(); nt != 0 {
		info.traits = make([]TraitMapEntry, d.length(nt))
	}
	for i := range info.traits {
		l := ItemLocalId(d.r.Uvarint())
		if i > 0 && l <= info.traits[i-1].Local {
			d.corrupt("trait map out of order")
		}
		var tc []TraitCandidate
		if m := d.r.Int(); m != 0 {
			tc = arenaSlice(&d.s_TraitCandidate, d.length(m-1))
			for i := range tc {
				d.dec_TraitCandidate(&tc[i])
			}
		}
		info.traits[i] = TraitMapEntry{Local: l, Traits: tc}
	}
	if !d.r.Done() {
		d.corrupt("trailing bytes")
	}
	return info
}

// arenaChunkBytes is the size of the chunks an [Arena] allocates.
const arenaChunkBytes = 4096

func chunkLen[T any]() int {
	var zero T
	return max(arenaChunkBytes/max(int(unsafe.Sizeof(zero)), 1), 4)
}

// arenaNew takes one zeroed object from a chunk list.
func arenaNew[T any](s *[]T) *T {
	if len(*s) == 0 {
		*s = make([]T, chunkLen[T]())
	}
	p := &(*s)[0]
	*s = (*s)[1:]
	return p
}

// arenaSlice takes n zeroed objects from a chunk list; n == 0 gives a
// non-nil empty slice.
func arenaSlice[T any](s *[]T, n int) []T {
	if n == 0 {
		return make([]T, 0)
	}
	c := chunkLen[T]()
	if n > c/2 {
		return make([]T, n)
	}
	if n > len(*s) {
		*s = make([]T, c)
	}
	r := (*s)[:n:n]
	*s = (*s)[n:]
	return r
}

// length checks a decoded element count against the bytes left (every
// element takes at least one byte).
func (d *ownerDec) length(n int) int {
	if n > len(d.buf)-d.r.Pos() {
		d.corrupt("implausible length")
	}
	return n
}

func (d *ownerDec) ident(id *base.Ident) {
	id.Name = d.h.DecodeSymbol(d.r)
	id.Span = d.h.DecodeSpan(d.r)
}

func (d *ownerDec) defId() base.DefId {
	if d.r.Byte() == 0 {
		return base.NoDef
	}
	return d.h.DecodeDefId(d.r)
}

func (d *ownerDec) hirId() HirId {
	switch x := d.r.Uvarint(); x {
	case 0:
		return InvalidHirId
	case 1:
		o := d.defId()
		return HirId{Owner: o, Local: ItemLocalId(d.r.Uvarint())}
	default:
		return HirId{Owner: d.owner, Local: ItemLocalId(x - 2)}
	}
}

func (d *ownerDec) bodyId() BodyId {
	id := BodyId{HirId: d.hirId()}
	if d.r.Byte() != 0 {
		b := arenaNew(&d.s_Body)
		d.dec_Body(b)
		if b.Value == nil || b.Value.HirId != id.HirId {
			d.corrupt("body value does not match its BodyId")
		}
		d.bodies = append(d.bodies, b)
	}
	return id
}

func (d *ownerDec) macroDef() *syntax.MacroDef {
	if d.r.Byte() == 0 {
		return nil
	}
	return syntax.DecodeMacroDef(d.r, d.h)
}

// res encodes a Res: Kind, then the fields that kind uses.
func (e *ownerEnc) res(r *Res) {
	e.w.Byte(byte(r.Kind))
	switch r.Kind {
	case ResDef:
		e.enc_DefKind(&r.Def)
		e.defId(r.DefId)
	case ResPrimTy:
		e.w.Byte(byte(r.Prim))
	case ResSelfTyParam, ResSelfCtor:
		e.defId(r.DefId)
	case ResSelfTyAlias:
		e.defId(r.DefId)
		e.w.Bool(r.IsTraitImpl)
	case ResLocal:
		e.hirId(r.LocalHirId())
	case ResNonMacroAttr:
		e.w.Byte(byte(r.Attr))
		e.h.EncodeSymbol(e.w, r.NameStr())
	case ResOpenMod:
		e.h.EncodeSymbol(e.w, r.NameStr())
	}
}

func (d *ownerDec) res(r *Res) {
	switch k := ResKind(d.r.Byte()); k {
	case ResDef:
		r.Kind = k
		d.dec_DefKind(&r.Def)
		r.DefId = d.defId()
	case ResPrimTy:
		*r = PrimRes(PrimTy(d.r.Byte()))
	case ResSelfTyParam, ResSelfCtor:
		r.Kind, r.DefId = k, d.defId()
	case ResSelfTyAlias:
		r.Kind, r.DefId = k, d.defId()
		r.IsTraitImpl = d.r.Bool()
	case ResLocal:
		*r = LocalRes(d.hirId())
	case ResNonMacroAttr:
		attr := NonMacroAttrKind(d.r.Byte())
		*r = NonMacroAttrRes(attr, d.h.DecodeSymbol(d.r))
	case ResOpenMod:
		*r = OpenModRes(d.h.DecodeSymbol(d.r))
	case ResNone, ResToolMod, ResErr:
		r.Kind = k
	default:
		d.corrupt("bad Res kind")
	}
}
