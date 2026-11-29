package ty

// The shared type table: one per crate's metadata (or any set of records
// that is decoded lazily and piecemeal). Every distinct type, argument
// list and predicate referenced by the records is stored once as an
// entry; records refer to entries by index. Layout:
//
//	u32 ntys, u32 nargs, u32 npreds
//	(ntys + nargs + npreds) × u32 entry offsets, relative to the entries
//	entries: nodes (see the package's codec format) whose references are
//	         table indices
//
// Entries are written in post-order, so an entry only refers to entries
// defined before it. A [Table] decodes an entry on first use and caches
// the interned value per index, so decoding a record touches only the
// entries it reaches, and a reference to an entry decoded before costs an
// atomic load.

import (
	"encoding/binary"
	"sync"
	"sync/atomic"

	"cmd/compile/internal/rust/codec"
)

const (
	classTy = iota
	classArgs
	classPred
	numClasses
)

// TableBuilder collects the entries of a shared type table while records
// are encoded with its [TableBuilder.Enc]s. It is not safe for concurrent
// use.
type TableBuilder struct {
	h       Encoder
	tys     map[*Ty]uint32
	args    map[*listData[GenericArg]]uint32
	preds   map[*Predicate]uint32
	offs    [numClasses][]uint32
	entries codec.Writer
	scratch []*codec.Writer
	depth   int
}

// NewTableBuilder returns an empty table whose entries write DefIds and
// symbols through h.
func NewTableBuilder(h Encoder) *TableBuilder {
	return &TableBuilder{
		h:     h,
		tys:   map[*Ty]uint32{},
		args:  map[*listData[GenericArg]]uint32{},
		preds: map[*Predicate]uint32{},
	}
}

// Enc returns an encoder writing records to w whose references are
// indices into b. The encoder needs no release.
func (b *TableBuilder) Enc(w *codec.Writer) *Enc {
	return &Enc{w: w, h: b.h, mode: modeTable, tab: b}
}

// Counts returns the number of type, argument list and predicate entries.
func (b *TableBuilder) Counts() (tys, args, preds int) {
	return len(b.offs[classTy]), len(b.offs[classArgs]), len(b.offs[classPred])
}

// Bytes returns the encoded table.
func (b *TableBuilder) Bytes() []byte {
	var w codec.Writer
	n := len(b.offs[classTy]) + len(b.offs[classArgs]) + len(b.offs[classPred])
	w.Grow(12 + 4*n + b.entries.Len())
	for c := range numClasses {
		w.U32(uint32(len(b.offs[c])))
	}
	for c := range numClasses {
		for _, o := range b.offs[c] {
			w.U32(o)
		}
	}
	w.Raw(b.entries.Bytes())
	return w.Bytes()
}

// define encodes a new entry of class c with node, which writes to e's
// writer, and returns its index. Children are defined (recursively) while
// node runs, so they precede the entry.
func (b *TableBuilder) define(e *Enc, c int, node func()) uint32 {
	if b.depth == len(b.scratch) {
		b.scratch = append(b.scratch, new(codec.Writer))
	}
	sw := b.scratch[b.depth]
	sw.Reset()
	b.depth++
	saved := e.w
	e.w = sw
	node()
	e.w = saved
	b.depth--
	i := uint32(len(b.offs[c]))
	b.offs[c] = append(b.offs[c], uint32(b.entries.Len()))
	b.entries.Raw(sw.Bytes())
	return i
}

func (b *TableBuilder) tyIndex(e *Enc, t *Ty) uint32 {
	if i, ok := b.tys[t]; ok {
		return i
	}
	i := b.define(e, classTy, func() { e.tyNode(t) })
	b.tys[t] = i
	return i
}

func (b *TableBuilder) argsIndex(e *Enc, l *listData[GenericArg]) uint32 {
	if i, ok := b.args[l]; ok {
		return i
	}
	i := b.define(e, classArgs, func() { e.argsNode(l.elems) })
	b.args[l] = i
	return i
}

func (b *TableBuilder) predIndex(e *Enc, p *Predicate) uint32 {
	if i, ok := b.preds[p]; ok {
		return i
	}
	i := b.define(e, classPred, func() { e.predNode(p) })
	b.preds[p] = i
	return i
}

// slotChunk is the number of cache slots allocated together, so a table
// costs memory in proportion to the entries a session touches.
const slotChunk = 256

type slots[T any] struct {
	chunks []atomic.Pointer[[slotChunk]atomic.Pointer[T]]
}

func (s *slots[T]) init(n uint32) {
	s.chunks = make([]atomic.Pointer[[slotChunk]atomic.Pointer[T]], (n+slotChunk-1)/slotChunk)
}

func (s *slots[T]) load(i uint32) *T {
	c := s.chunks[i/slotChunk].Load()
	if c == nil {
		return nil
	}
	return c[i%slotChunk].Load()
}

func (s *slots[T]) store(i uint32, v *T) {
	p := &s.chunks[i/slotChunk]
	c := p.Load()
	if c == nil {
		c = new([slotChunk]atomic.Pointer[T])
		if !p.CompareAndSwap(nil, c) {
			c = p.Load()
		}
	}
	c[i%slotChunk].Store(v)
}

// Table is a decoded view of a shared type table. It is safe for
// concurrent use; entries are decoded on first use and cached.
type Table struct {
	h       Decoder
	n       [numClasses]uint32
	offs    [numClasses][]byte // little-endian u32 offsets
	entries []byte
	tys     slots[Ty]
	args    slots[listData[GenericArg]]
	preds   slots[Predicate]
	pool    sync.Pool
}

// OpenTable returns a view of the table encoded in b (a view of a mapped
// file is fine: b is never copied or modified) whose entries are decoded
// through h, which must be safe for concurrent use.
//
// # Errors
//
// A header inconsistent with len(b) is a *codec.Error; malformed entries
// are reported when they are decoded.
func OpenTable(b []byte, h Decoder) (*Table, error) {
	if len(b) < 12 {
		return nil, &codec.Error{Off: 0, Msg: "ty: type table header truncated"}
	}
	t := &Table{h: h}
	total := uint64(0)
	for c := range numClasses {
		t.n[c] = binary.LittleEndian.Uint32(b[4*c:])
		total += uint64(t.n[c])
	}
	if 12+4*total > uint64(len(b)) {
		return nil, &codec.Error{Off: 0, Msg: "ty: type table offsets truncated"}
	}
	off := 12
	for c := range numClasses {
		t.offs[c] = b[off : off+4*int(t.n[c])]
		off += 4 * int(t.n[c])
	}
	t.entries = b[off:]
	t.tys.init(t.n[classTy])
	t.args.init(t.n[classArgs])
	t.preds.init(t.n[classPred])
	return t, nil
}

// Dec returns a decoder of records written by a [TableBuilder.Enc] of the
// table's builder, reading from r. Release it when done.
func (t *Table) Dec(r *codec.Reader) *Dec {
	d, _ := t.pool.Get().(*Dec)
	if d == nil {
		d = &Dec{tab: t, h: t.h, tabR: codec.NewReader(t.entries)}
	}
	d.r = r
	return d
}

// entry positions d's table reader at entry i of class c and makes it
// d's reader; it returns the previous reader and position for leave.
func (t *Table) entry(d *Dec, c int, i uint64) (*codec.Reader, int) {
	if i >= uint64(t.n[c]) {
		d.fail("type table index out of range")
	}
	prev, pos := d.r, d.tabR.Pos()
	d.tabR.Seek(int(binary.LittleEndian.Uint32(t.offs[c][4*i:])))
	d.r = d.tabR
	return prev, pos
}

func (d *Dec) leaveEntry(prev *codec.Reader, pos int) {
	d.tabR.Seek(pos)
	d.r = prev
}

func (t *Table) ty(d *Dec, i uint64) *Ty {
	if i < uint64(t.n[classTy]) {
		if v := t.tys.load(uint32(i)); v != nil {
			return v
		}
	}
	prev, pos := t.entry(d, classTy, i)
	v := d.tyNode()
	d.leaveEntry(prev, pos)
	t.tys.store(uint32(i), v)
	return v
}

func (t *Table) argsAt(d *Dec, i uint64) GenericArgs {
	if i < uint64(t.n[classArgs]) {
		if v := t.args.load(uint32(i)); v != nil {
			return GenericArgs{v}
		}
	}
	prev, pos := t.entry(d, classArgs, i)
	v := d.argsNode()
	d.leaveEntry(prev, pos)
	t.args.store(uint32(i), v.p)
	return v
}

func (t *Table) predAt(d *Dec, i uint64) *Predicate {
	if i < uint64(t.n[classPred]) {
		if v := t.preds.load(uint32(i)); v != nil {
			return v
		}
	}
	prev, pos := t.entry(d, classPred, i)
	v := d.predNode()
	d.leaveEntry(prev, pos)
	t.preds.store(uint32(i), v)
	return v
}
