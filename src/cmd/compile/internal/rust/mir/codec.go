package mir

//go:generate go run ./internal/codecgen

import (
	"sync"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/codec"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/ty"
)

// This file is the hand-written part of the MIR body codec (perf-design
// §3.6, C9); the per-type encoders and decoders are generated into
// codec_gen.go by internal/codecgen from the type declarations of this
// package. It is what crate metadata stores for the sysroot's polymorphic
// MIR and what the MIR cache stores.
//
// Encoding of a body:
//
//	slab table offset  U32: offset of the slab table from the start of
//	                   the record
//	body               Body, field by field (codec_gen.go)
//	slab table         uvarint n, then n × (kind delta, count): the number
//	                   of objects of each pointer-target, interface-variant
//	                   and slice-element type, so the decoder allocates one
//	                   slab per type
//
// Leaves that need context: types, consts, generic arguments and
// instances go through the caller's *ty.Enc (so repeated types are
// back-references, or indices into a crate's shared ty table); DefIds,
// symbols and spans through the [EncodeHooks]. Places are written as their
// local and projection elements and re-interned on decode. Allocations
// referenced by constants (ConstValue and pointer provenance) are written
// by value at their first use in the body and referred to by a body-local
// index afterwards; the decoder installs them in its compilation's
// [AllocMap] (statics by DefId, memory deduplicated by content).

// EncodeHooks encode the context-dependent leaves of a body: DefIds,
// symbols and spans (the same hooks the ty codec uses) and the allocation
// map the body's AllocIds refer to.
type EncodeHooks interface {
	ty.Encoder
	AllocMap() *AllocMap
}

// DecodeHooks decode what [EncodeHooks] wrote; AllocMap is the decoding
// compilation's map, which receives the body's allocations.
type DecodeHooks interface {
	ty.Decoder
	AllocMap() *AllocMap
}

// EncodeBody appends the encoding of b to te's writer. Types are written
// through te, so several bodies (and other values) written through one
// local-mode Enc share back-references and must be decoded by one Dec in
// the same order.
func EncodeBody(te *ty.Enc, b *Body, h EncodeHooks) {
	e := encPool.Get().(*bodyEnc)
	defer e.release()
	e.w, e.te, e.h, e.am = te.Writer(), te, h, h.AllocMap()
	start := e.w.Len()
	e.w.U32(0)
	e.enc_Body(b)
	e.w.PatchU32(start, uint32(e.w.Len()-start))
	npairs := 0
	for _, c := range e.cnt {
		if c != 0 {
			npairs++
		}
	}
	e.w.Int(npairs)
	prev := 0
	for k, c := range e.cnt {
		if c != 0 {
			e.w.Int(k - prev)
			e.w.Int(c)
			prev = k
		}
	}
}

// DecodeBody decodes a body written by [EncodeBody], reading types through
// td. The body's allocations are added to h.AllocMap(). Malformed input
// gives a *codec.Error.
func DecodeBody(td *ty.Dec, h DecodeHooks) (b *Body, err error) {
	d := decPool.Get().(*bodyDec)
	defer d.release()
	d.r, d.td, d.h, d.am = td.Reader(), td, h, h.AllocMap()
	defer func() {
		if r := recover(); r != nil {
			ce, ok := r.(*codec.Error)
			if !ok {
				panic(r)
			}
			b, err = nil, ce
		}
	}()
	start := d.r.Pos()
	tab := start + int(d.r.U32())
	bodyStart := d.r.Pos()
	if tab < bodyStart {
		d.corrupt("bad slab table offset")
	}
	d.r.Seek(tab)
	k := 0
	for range d.r.Int() {
		k += d.r.Int()
		c := d.r.Int()
		if c > 1<<26 {
			d.corrupt("implausible slab size")
		}
		d.allocSlab(k, c)
	}
	end := d.r.Pos()
	d.r.Seek(bodyStart)
	b = new(Body)
	d.dec_Body(b)
	if d.r.Pos() != tab {
		d.corrupt("body does not end at the slab table")
	}
	d.r.Seek(end)
	return b, nil
}

type bodyEnc struct {
	w   *codec.Writer
	te  *ty.Enc
	h   EncodeHooks
	am  *AllocMap
	cnt [numSlabKinds]int
	// allocs maps the allocations written so far to their body-local
	// index; inProgress marks those being written (a cycle of memory
	// allocations is a bug).
	allocs     map[AllocId]uint64
	inProgress map[AllocId]bool
}

var encPool = sync.Pool{New: func() any {
	return &bodyEnc{allocs: map[AllocId]uint64{}, inProgress: map[AllocId]bool{}}
}}

func (e *bodyEnc) release() {
	e.w, e.te, e.h, e.am = nil, nil, nil, nil
	e.cnt = [numSlabKinds]int{}
	clear(e.allocs)
	clear(e.inProgress)
	encPool.Put(e)
}

type bodyDec struct {
	r  *codec.Reader
	td *ty.Dec
	h  DecodeHooks
	am *AllocMap
	bodySlabs
	allocs []AllocId
	elems  []PlaceElem
}

var decPool = sync.Pool{New: func() any { return new(bodyDec) }}

func (d *bodyDec) release() {
	elems := d.elems[:0]
	allocs := d.allocs[:0]
	*d = bodyDec{elems: elems, allocs: allocs}
	decPool.Put(d)
}

func (d *bodyDec) corrupt(msg string) {
	panic(&codec.Error{Off: d.r.Pos(), Msg: "mir codec: " + msg})
}

// check re-raises a ty decoding error inside the body decoder.
func (d *bodyDec) check(err error) {
	if err != nil {
		if ce, ok := err.(*codec.Error); ok {
			panic(ce)
		}
		panic(&codec.Error{Off: d.r.Pos(), Msg: err.Error()})
	}
}

// slabNew takes one object from a slab.
func slabNew[T any](d *bodyDec, s *[]T) *T {
	if len(*s) == 0 {
		d.corrupt("slab exhausted")
	}
	p := &(*s)[0]
	*s = (*s)[1:]
	return p
}

// slabSlice takes a slice of n objects from a slab, with capacity n so
// that appending to it never overwrites its neighbours; n == 0 gives a
// non-nil empty slice.
func slabSlice[T any](d *bodyDec, s *[]T, n int) []T {
	if n == 0 {
		return make([]T, 0)
	}
	if n > len(*s) {
		d.corrupt("slab exhausted")
	}
	r := (*s)[:n:n]
	*s = (*s)[n:]
	return r
}

// ---- leaves ----

func (e *bodyEnc) enc_span(sp base.Span) { e.h.EncodeSpan(e.w, sp) }
func (d *bodyDec) dec_span() base.Span   { return d.h.DecodeSpan(d.r) }

// DefIds: 0 the zero DefId (unset optional fields), 1 NoDef, 2 a
// definition.
func (e *bodyEnc) enc_defId(def base.DefId) {
	switch def {
	case base.DefId{}:
		e.w.Byte(0)
	case base.NoDef:
		e.w.Byte(1)
	default:
		e.w.Byte(2)
		e.h.EncodeDefId(e.w, def)
	}
}

func (d *bodyDec) dec_defId() base.DefId {
	switch d.r.Byte() {
	case 0:
		return base.DefId{}
	case 1:
		return base.NoDef
	case 2:
		return d.h.DecodeDefId(d.r)
	}
	d.corrupt("bad DefId tag")
	return base.DefId{}
}

func (e *bodyEnc) enc_u128(v base.Uint128) {
	e.w.Uvarint(v.Lo)
	e.w.Uvarint(v.Hi)
}

func (d *bodyDec) dec_u128() base.Uint128 {
	lo := d.r.Uvarint()
	return base.Uint128{Lo: lo, Hi: d.r.Uvarint()}
}

func (e *bodyEnc) enc_ty(t *ty.Ty) { e.te.OptTy(t) }

func (d *bodyDec) dec_ty() *ty.Ty {
	t, err := d.td.OptTy()
	d.check(err)
	return t
}

func (e *bodyEnc) enc_tyConst(c *ty.Const) { e.te.OptConst(c) }

func (d *bodyDec) dec_tyConst() *ty.Const {
	c, err := d.td.OptConst()
	d.check(err)
	return c
}

func (e *bodyEnc) enc_args(a ty.GenericArgs) { e.te.Args(a) }

func (d *bodyDec) dec_args() ty.GenericArgs {
	a, err := d.td.Args()
	d.check(err)
	return a
}

func (e *bodyEnc) enc_instance(i ty.Instance) { e.te.Instance(i) }

func (d *bodyDec) dec_instance() ty.Instance {
	i, err := d.td.Instance()
	d.check(err)
	return i
}

func (e *bodyEnc) enc_instanceKind(k ty.InstanceKind) { e.te.InstanceKind(k) }

func (d *bodyDec) dec_instanceKind() ty.InstanceKind {
	k, err := d.td.InstanceKind()
	d.check(err)
	return k
}

func (e *bodyEnc) enc_coroutineKind(k ty.CoroutineKind) { e.te.CoroutineKind(k) }

func (d *bodyDec) dec_coroutineKind() ty.CoroutineKind {
	k, err := d.td.CoroutineKind()
	d.check(err)
	return k
}

func (e *bodyEnc) enc_scalarInt(s ty.ScalarInt) {
	e.w.Byte(s.Size())
	e.enc_u128(s.Data())
}

func (d *bodyDec) dec_scalarInt() ty.ScalarInt {
	size := d.r.Byte()
	if size > 16 {
		d.corrupt("bad scalar size")
	}
	return ty.NewScalarInt(d.dec_u128(), size)
}

func (e *bodyEnc) enc_pointerCoercion(c ty.PointerCoercion) {
	e.w.Byte(byte(c.Kind))
	e.w.Byte(byte(c.Safety))
}

func (d *bodyDec) dec_pointerCoercion() ty.PointerCoercion {
	k := ty.PointerCoercionKind(d.r.Byte())
	return ty.PointerCoercion{Kind: k, Safety: ty.Safety(d.r.Byte())}
}

func (e *bodyEnc) enc_asmTemplatePiece(p hir.InlineAsmTemplatePiece) {
	e.w.Bool(p.IsPlaceholder)
	e.h.EncodeSymbol(e.w, p.String)
	e.w.Varint(int64(p.OperandIdx))
	e.w.Varint(int64(p.Modifier))
	e.h.EncodeSpan(e.w, p.Span)
}

func (d *bodyDec) dec_asmTemplatePiece() hir.InlineAsmTemplatePiece {
	var p hir.InlineAsmTemplatePiece
	p.IsPlaceholder = d.r.Bool()
	p.String = d.h.DecodeSymbol(d.r)
	p.OperandIdx = int(d.r.Varint())
	p.Modifier = rune(d.r.Varint())
	p.Span = d.h.DecodeSpan(d.r)
	return p
}

func (e *bodyEnc) enc_asmReg(r hir.InlineAsmRegOrRegClass) {
	e.w.Bool(r.IsClass)
	e.h.EncodeSymbol(e.w, r.Name)
}

func (d *bodyDec) dec_asmReg() hir.InlineAsmRegOrRegClass {
	c := d.r.Bool()
	return hir.InlineAsmRegOrRegClass{IsClass: c, Name: d.h.DecodeSymbol(d.r)}
}

func (e *bodyEnc) enc_place(p Place) {
	e.w.Uvarint(uint64(p.Local))
	elems := p.Projection.Slice()
	e.w.Int(len(elems))
	for i := range elems {
		e.enc_PlaceElem(&elems[i])
	}
}

func (d *bodyDec) dec_place() Place {
	l := Local(d.r.Uvarint())
	n := d.r.Int()
	if n == 0 {
		return Place{Local: l}
	}
	if n > 1<<16 {
		d.corrupt("implausible projection length")
	}
	elems := d.elems[:0]
	for range n {
		elems = append(elems, PlaceElem{})
		d.dec_PlaceElem(&elems[len(elems)-1])
	}
	d.elems = elems
	return NewPlace(l, elems...)
}

func (e *bodyEnc) enc_basicBlocks(b BasicBlocks) {
	e.w.Int(len(b.blocks))
	e.cnt[slabBasicBlockData] += len(b.blocks)
	for i := range b.blocks {
		e.enc_BasicBlockData(&b.blocks[i])
	}
}

func (d *bodyDec) dec_basicBlocks() BasicBlocks {
	s := slabSlice(d, &d.s_BasicBlockData, d.r.Int())
	for i := range s {
		d.dec_BasicBlockData(&s[i])
	}
	return NewBasicBlocks(s)
}

func (e *bodyEnc) enc_bitMatrix(m *BitMatrix) {
	if m == nil {
		e.w.Byte(0)
		return
	}
	e.w.Byte(1)
	e.w.Int(m.rows)
	e.w.Int(m.cols)
	e.w.Int(len(m.words))
	for _, x := range m.words {
		e.w.Uvarint(x)
	}
}

func (d *bodyDec) dec_bitMatrix() *BitMatrix {
	if d.r.Byte() == 0 {
		return nil
	}
	rows, cols := d.r.Int(), d.r.Int()
	m := NewBitMatrix(rows, cols)
	if d.r.Int() != len(m.words) {
		d.corrupt("bad bit matrix size")
	}
	for i := range m.words {
		m.words[i] = d.r.Uvarint()
	}
	return m
}

// ---- allocations ----

// AllocIds: 0 no allocation, 1 a new allocation (its content follows and
// it takes the next body-local index), v ≥ 2 the allocation with
// body-local index v-2. An allocation's index is assigned after its
// content, which may define the allocations it points to.
func (e *bodyEnc) enc_allocId(id AllocId) {
	if id == 0 {
		e.w.Byte(0)
		return
	}
	if i, ok := e.allocs[id]; ok {
		e.w.Uvarint(i + 2)
		return
	}
	if e.inProgress[id] {
		base.Bugf("mir codec: cyclic allocation %v", id)
	}
	e.inProgress[id] = true
	e.w.Byte(1)
	ga := e.am.Get(id)
	e.w.Byte(byte(ga.Kind))
	switch ga.Kind {
	case GlobalFunction:
		e.te.Instance(ga.Instance)
	case GlobalVTable:
		e.te.Ty(ga.Ty)
		if ga.Preds.IsEmpty() {
			e.w.Byte(0)
		} else {
			e.w.Byte(1)
			e.te.Ty(ty.NewDynamic(ga.Preds))
		}
	case GlobalStatic:
		e.enc_defId(ga.Def)
	case GlobalMemory:
		e.allocation(ga.Memory)
	case GlobalTypeId:
		e.te.Ty(ga.Ty)
	default:
		base.Bugf("mir codec: allocation kind %d", ga.Kind)
	}
	delete(e.inProgress, id)
	e.allocs[id] = uint64(len(e.allocs))
}

func (d *bodyDec) dec_allocId() AllocId {
	v := d.r.Uvarint()
	switch {
	case v == 0:
		return 0
	case v >= 2:
		if v-2 >= uint64(len(d.allocs)) {
			d.corrupt("bad allocation reference")
		}
		return d.allocs[v-2]
	}
	// The salt keeps allocations that were distinct in the encoded body
	// distinct after decoding (equal function pointers or memory can have
	// several ids), while decoding the same body twice gives the same ids.
	salt := len(d.allocs) + 1
	var id AllocId
	switch GlobalAllocKind(d.r.Byte()) {
	case GlobalFunction:
		i, err := d.td.Instance()
		d.check(err)
		id = d.am.ReserveAndSetFnAlloc(i, salt)
	case GlobalVTable:
		t, err := d.td.Ty()
		d.check(err)
		var preds ty.ExistentialPredicates
		if d.r.Byte() != 0 {
			dyn, err := d.td.Ty()
			d.check(err)
			if dyn.Kind() != ty.Dynamic {
				d.corrupt("vtable predicates are not a trait object type")
			}
			preds = dyn.Preds()
		}
		id = d.am.ReserveAndSetVTableAlloc(t, preds, salt)
	case GlobalStatic:
		id = d.am.ReserveAndSetStaticAlloc(d.dec_defId())
	case GlobalMemory:
		mem := d.allocation()
		if mem.Mutability == ty.Mut {
			id = d.am.ReserveAndSetMemoryAlloc(mem)
		} else {
			id = d.am.ReserveAndSetMemoryDedup(mem, salt)
		}
	case GlobalTypeId:
		t, err := d.td.Ty()
		d.check(err)
		id = d.am.ReserveAndSetTypeIdAlloc(t)
	default:
		d.corrupt("bad allocation kind")
	}
	d.allocs = append(d.allocs, id)
	return id
}

// Provenance: the allocation, then a flags byte (bit 0 immutable, bit 1
// shared reference).
func (e *bodyEnc) enc_prov(p CtfeProvenance) {
	e.enc_allocId(p.AllocId())
	if p == 0 {
		return
	}
	e.w.Byte(bit(p.Immutable(), 0) | bit(p.SharedRef(), 1))
}

func (d *bodyDec) dec_prov() CtfeProvenance {
	id := d.dec_allocId()
	if id == 0 {
		return 0
	}
	p := ProvenanceOf(id)
	f := d.r.Byte()
	if f&1 != 0 {
		p = p.AsImmutable()
	} else if f&2 != 0 {
		p = p.AsSharedRef()
	}
	return p
}

func bit(b bool, i uint) byte {
	if b {
		return 1 << i
	}
	return 0
}

// allocation writes memory by value: bytes, alignment, mutability, the
// uninitialized ranges and the provenance.
func (e *bodyEnc) allocation(a *Allocation) {
	e.w.Blob(a.Bytes)
	e.w.Uvarint(a.Align)
	e.w.Byte(byte(a.Mutability))
	// Lengths of the runs of initialization state, alternating and
	// starting with initialized (a leading empty run if the memory starts
	// uninitialized).
	var runs []uint64
	cur, n := true, uint64(0)
	a.Init.Runs(0, a.Size(), func(s, end uint64, in bool) bool {
		if in != cur {
			runs = append(runs, n)
			cur, n = in, 0
		}
		n += end - s
		return true
	})
	runs = append(runs, n)
	e.w.Int(len(runs))
	for _, r := range runs {
		e.w.Uvarint(r)
	}
	e.w.Int(len(a.Provenance.Ptrs))
	for _, p := range a.Provenance.Ptrs {
		e.w.Uvarint(p.Offset)
		e.enc_prov(p.Prov)
	}
	e.w.Int(len(a.Provenance.Bytes))
	for _, f := range a.Provenance.Bytes {
		e.w.Uvarint(f.Offset)
		e.w.Byte(f.Idx)
		e.enc_prov(f.Prov)
		e.w.Raw(f.Bytes[:])
	}
}

func (d *bodyDec) allocation() *Allocation {
	b := d.r.Blob()
	align := d.r.Uvarint()
	a := AllocationFromBytes(b, align, ty.Mutability(d.r.Byte()))
	init, pos := true, uint64(0)
	for range d.r.Int() {
		n := d.r.Uvarint()
		if n > a.Size()-pos {
			d.corrupt("bad initialization runs")
		}
		if !init {
			a.Init.SetRange(pos, pos+n, false)
		}
		pos += n
		init = !init
	}
	if n := d.r.Int(); n > 0 {
		a.Provenance.Ptrs = make([]ProvEntry, n)
		for i := range a.Provenance.Ptrs {
			off := d.r.Uvarint()
			a.Provenance.Ptrs[i] = ProvEntry{Offset: off, Prov: d.dec_prov()}
		}
	}
	if n := d.r.Int(); n > 0 {
		a.Provenance.Bytes = make([]PointerFrag, n)
		for i := range a.Provenance.Bytes {
			f := &a.Provenance.Bytes[i]
			f.Offset = d.r.Uvarint()
			f.Idx = d.r.Byte()
			f.Prov = d.dec_prov()
			copy(f.Bytes[:], d.r.Raw(len(f.Bytes)))
		}
	}
	return a
}
