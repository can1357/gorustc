package middle

import (
	"cmd/compile/internal/rust/codec"
)

// DepTable is the on-disk form of the dependency sets of one store: the
// DAG nodes of every set added, each written once with its own inputs
// (expanded, with fingerprints) and the ids of its children, so that
// entries sharing sub-results share their nodes. Node ids start at 1; 0
// is the empty set.
//
// Encoding: per node, in id order: Uvarint(#inputs), the inputs (see
// encodeDepInput), Uvarint(#children), the children's ids as Uvarint
// (always smaller than the node's own id).
type DepTable struct {
	ids map[*depSetData]uint32
	w   codec.Writer
	n   uint32
}

// NewDepTable returns an empty table.
func NewDepTable() *DepTable { return &DepTable{ids: map[*depSetData]uint32{}} }

// Add writes the nodes of s not yet in the table and returns s's id.
func (t *DepTable) Add(s DepSet) uint32 {
	if s.p == nil {
		return 0
	}
	return t.add(s.p)
}

func (t *DepTable) add(d *depSetData) uint32 {
	if id, ok := t.ids[d]; ok {
		return id
	}
	kids := make([]uint32, len(d.children))
	for i, c := range d.children {
		kids[i] = t.add(c)
	}
	ins := d.ownInputs()
	t.w.Uvarint(uint64(len(ins)))
	for i := range ins {
		encodeDepInput(&t.w, &ins[i])
	}
	t.w.Uvarint(uint64(len(kids)))
	for _, k := range kids {
		t.w.Uvarint(uint64(k))
	}
	t.n++
	t.ids[d] = t.n
	return t.n
}

// Len returns the number of nodes written.
func (t *DepTable) Len() int { return int(t.n) }

// Bytes returns the encoded node table.
func (t *DepTable) Bytes() []byte { return t.w.Bytes() }

func encodeDepInput(w *codec.Writer, in *DepInput) {
	w.Uvarint(uint64(in.Kind))
	w.Uvarint(uint64(in.Sub))
	w.U64(in.Crate)
	w.U64(in.Crate2)
	w.U64(in.Key)
	w.U64(in.FP[0])
	w.U64(in.FP[1])
}

func decodeDepInput(r *codec.Reader) DepInput {
	var in DepInput
	in.Kind = DepKind(r.Uvarint())
	in.Sub = uint32(r.Uvarint())
	in.Crate = r.U64()
	in.Crate2 = r.U64()
	in.Key = r.U64()
	in.FP[0] = r.U64()
	in.FP[1] = r.U64()
	return in
}

// DepTableReader validates sets stored in an encoded DepTable against the
// current compilation. Each node is validated at most once per reader.
type DepTableReader struct {
	tcx   *Ctxt
	data  []byte
	offs  []int  // node id-1 → offset
	state []int8 // 0 unknown, 1 valid, -1 invalid
	buf   []DepInput
	sets  []DepSet // id-1 → re-interned set (Set)
	done  []bool
}

// OpenDepTable indexes an encoded node table for validation in the
// compilation of tcx.
func (tcx *Ctxt) OpenDepTable(data []byte) (rd *DepTableReader, err error) {
	defer func() {
		if r := recover(); r != nil {
			if e, ok := r.(*codec.Error); ok {
				rd, err = nil, e
				return
			}
			panic(r)
		}
	}()
	rd = &DepTableReader{tcx: tcx, data: data}
	r := codec.NewReader(data)
	for !r.Done() {
		rd.offs = append(rd.offs, r.Pos())
		n := int(r.Uvarint())
		for range n {
			decodeDepInput(r)
		}
		k := int(r.Uvarint())
		for range k {
			if id := r.Uvarint(); id == 0 || int(id) > len(rd.offs)-1 {
				panic(&codec.Error{Msg: "dep table: child id out of order"})
			}
		}
	}
	rd.state = make([]int8, len(rd.offs))
	return rd, nil
}

// Set returns the set with id re-interned in the compilation of the
// reader (nodes shared by several ids are interned once per reader), for
// recording the dependencies of a cache hit.
func (rd *DepTableReader) Set(id uint32) DepSet {
	if id == 0 || int(id) > len(rd.offs) {
		return DepSet{}
	}
	if rd.sets == nil {
		rd.sets = make([]DepSet, len(rd.offs))
		rd.done = make([]bool, len(rd.offs))
	}
	if rd.done[id-1] {
		return rd.sets[id-1]
	}
	r := codec.NewReader(rd.data).At(rd.offs[id-1])
	var b depBuilder
	n := int(r.Uvarint())
	for range n {
		b.inputs = append(b.inputs, decodeDepInput(r))
	}
	k := int(r.Uvarint())
	for range k {
		if c := rd.Set(uint32(r.Uvarint())); c.p != nil {
			b.addSet(c.p)
		}
	}
	var s DepSet
	switch {
	case b.empty() && len(b.sets) == 0:
	case b.empty() && len(b.sets) == 1:
		s = DepSet{b.sets[0]}
	default:
		b.canon()
		s = rd.tcx.g.intern(&b)
	}
	rd.sets[id-1], rd.done[id-1] = s, true
	return s
}

// Visit calls f with the inputs of every node of the set with id, each
// node once, without interning.
func (rd *DepTableReader) Visit(id uint32, f func(DepInput)) {
	seen := map[uint32]bool{}
	var walk func(id uint32)
	walk = func(id uint32) {
		if id == 0 || int(id) > len(rd.offs) || seen[id] {
			return
		}
		seen[id] = true
		r := codec.NewReader(rd.data).At(rd.offs[id-1])
		n := int(r.Uvarint())
		for range n {
			f(decodeDepInput(r))
		}
		k := int(r.Uvarint())
		kids := make([]uint32, k)
		for i := range kids {
			kids[i] = uint32(r.Uvarint())
		}
		for _, c := range kids {
			walk(c)
		}
	}
	walk(id)
}

// Valid reports whether every input of the set with id (as returned by
// DepTable.Add) still has its recorded fingerprint (see Ctxt.DepsValid).
// Id 0, the empty set, is valid.
func (rd *DepTableReader) Valid(id uint32) bool {
	if id == 0 {
		return true
	}
	if int(id) > len(rd.offs) {
		return false
	}
	switch rd.state[id-1] {
	case 1:
		return true
	case -1:
		return false
	}
	r := codec.NewReader(rd.data).At(rd.offs[id-1])
	n := int(r.Uvarint())
	rd.buf = rd.buf[:0]
	for range n {
		rd.buf = append(rd.buf, decodeDepInput(r))
	}
	ok := rd.tcx.DepsValid(rd.buf)
	if ok {
		k := int(r.Uvarint())
		for range k {
			if !rd.Valid(uint32(r.Uvarint())) {
				ok = false
				break
			}
		}
	}
	if ok {
		rd.state[id-1] = 1
	} else {
		rd.state[id-1] = -1
	}
	return ok
}
