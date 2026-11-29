package metadata

import (
	"encoding/binary"
	"fmt"
	"slices"
	"sort"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/ty"
)

// DEFS record layout (see the package doc).
const (
	defRecSize   = 44
	defOffDPH    = 0
	defOffParent = 8
	defOffName   = 12
	defOffDisamb = 16
	defOffVisMod = 20
	defOffKind   = 24
	defOffPath   = 25
	defOffFlags  = 26
	defOffSpan   = 28
)

// DEFS flags.
const (
	defFlagCtorOfVariant uint16 = 1 << iota
	defFlagCtorConst
	defFlagMacroKind0
	defFlagMacroKind1
	defFlagStaticMut
	defFlagStaticNested
	defFlagImplOfTrait
	defFlagVisPublic
	// defFlagGeneric: def_has_type_or_const_params.
	defFlagGeneric
)

const numDefKinds = base.DefSyntheticCoroutineBody + 1

const numPathKinds = ty.DPNestedStatic + 1

// encodeDefs writes the DEFS section: one record per definition of the
// crate, in DefIndex order.
func (e *encoder) encodeDefs() []byte {
	tcx, n := e.tcx, e.tcx.NumDefs(e.c)
	out := make([]byte, n*defRecSize)
	le := binary.LittleEndian
	for i := range n {
		def := base.DefId{Krate: e.c, Index: base.DefIndex(i)}
		d := tcx.DefData(def)
		rec := out[i*defRecSize : (i+1)*defRecSize]
		le.PutUint64(rec[defOffDPH:], tcx.DefPathHash(def))
		le.PutUint32(rec[defOffParent:], uint32(d.Parent))
		le.PutUint32(rec[defOffName:], e.str.ref(d.Path.Data.Name))
		le.PutUint32(rec[defOffDisamb:], d.Path.Disambiguator)
		rec[defOffKind] = byte(d.Kind)
		rec[defOffPath] = byte(d.Path.Data.Kind)
		fl := uint16(d.MacroKind) * defFlagMacroKind0
		if d.CtorOf == base.CtorOfVariant {
			fl |= defFlagCtorOfVariant
		}
		if d.CtorKind == base.CtorConst {
			fl |= defFlagCtorConst
		}
		if d.StaticMut {
			fl |= defFlagStaticMut
		}
		if d.StaticNested {
			fl |= defFlagStaticNested
		}
		if d.ImplOfTrait {
			fl |= defFlagImplOfTrait
		}
		if tcx.DefHasTypeOrConstParams(def) {
			fl |= defFlagGeneric
		}
		vis := tcx.Visibility(def)
		if vis.Public {
			fl |= defFlagVisPublic
			le.PutUint32(rec[defOffVisMod:], uint32(base.InvalidDefIndex))
		} else {
			le.PutUint32(rec[defOffVisMod:], uint32(e.localIndex(vis.Module, "visibility module")))
		}
		le.PutUint16(rec[defOffFlags:], fl)
		putSpanRecord(rec[defOffSpan:], e.spans.Record(d.Span))
	}
	return out
}

var _ middle.ExternDefTable = (*Crate)(nil)

// NumDefs returns the number of definitions of the crate.
func (cr *Crate) NumDefs() int { return len(cr.secs[secDefs]) / defRecSize }

func (cr *Crate) defRec(i base.DefIndex) []byte {
	off := int(i) * defRecSize
	if int(i) >= cr.NumDefs() {
		base.Bugf("metadata: crate %s has no definition %d", cr.name(), i)
	}
	return cr.secs[secDefs][off : off+defRecSize]
}

// Def returns the definition table entry of DefIndex i (with a nil Node),
// read in place from the DEFS record.
func (cr *Crate) Def(i base.DefIndex) middle.DefData {
	rec := cr.defRec(i)
	le := binary.LittleEndian
	name, ok := strAt(cr.secs[secStr], le.Uint32(rec[defOffName:]))
	if !ok {
		cr.corrupt("bad name of definition %d", i)
	}
	fl := le.Uint16(rec[defOffFlags:])
	d := middle.DefData{
		Kind:   base.DefKind(rec[defOffKind]),
		Parent: base.DefIndex(le.Uint32(rec[defOffParent:])),
		Path: ty.DisambiguatedDefPathData{
			Data:          ty.DefPathData{Kind: ty.DefPathDataKind(rec[defOffPath]), Name: name},
			Disambiguator: le.Uint32(rec[defOffDisamb:]),
		},
		MacroKind:    base.MacroKind(fl / defFlagMacroKind0 & 3),
		StaticMut:    fl&defFlagStaticMut != 0,
		StaticNested: fl&defFlagStaticNested != 0,
		ImplOfTrait:  fl&defFlagImplOfTrait != 0,
	}
	if fl&defFlagCtorOfVariant != 0 {
		d.CtorOf = base.CtorOfVariant
	}
	if fl&defFlagCtorConst != 0 {
		d.CtorKind = base.CtorConst
	}
	if sr := getSpanRecord(rec[defOffSpan:]); sr != (base.SpanRecord{}) {
		d.Span = cr.spans().FromRecord(sr)
	}
	return d
}

// DefPathHash returns the def-path hash of DefIndex i.
func (cr *Crate) DefPathHash(i base.DefIndex) uint64 {
	return binary.LittleEndian.Uint64(cr.defRec(i)[defOffDPH:])
}

// Visibility returns the visibility of def, a definition of the crate
// (rustc visibility).
func (cr *Crate) Visibility(def base.DefId) ty.Visibility {
	rec := cr.defRec(def.Index)
	if binary.LittleEndian.Uint16(rec[defOffFlags:])&defFlagVisPublic != 0 {
		return ty.VisPublic
	}
	return ty.VisRestricted(base.DefId{Krate: cr.num, Index: base.DefIndex(binary.LittleEndian.Uint32(rec[defOffVisMod:]))})
}

// HasTypeOrConstParams returns def_has_type_or_const_params of def.
func (cr *Crate) HasTypeOrConstParams(def base.DefId) bool {
	return le.Uint16(cr.defRec(def.Index)[defOffFlags:])&defFlagGeneric != 0
}

// verifyDefs checks every DEFS record: kinds in range, parents preceding
// children (the root has none), names and visibility modules valid.
func (cr *Crate) verifyDefs() error {
	defs := cr.secs[secDefs]
	if len(defs)%defRecSize != 0 {
		return fmt.Errorf("DEFS size %d is not a multiple of %d", len(defs), defRecSize)
	}
	n := len(defs) / defRecSize
	le := binary.LittleEndian
	for i := range n {
		rec := defs[i*defRecSize:]
		parent := le.Uint32(rec[defOffParent:])
		if (i == 0) != (parent == uint32(base.InvalidDefIndex)) || (i > 0 && parent >= uint32(i)) {
			return fmt.Errorf("definition %d: bad parent %d", i, parent)
		}
		if base.DefKind(rec[defOffKind]) >= numDefKinds || ty.DefPathDataKind(rec[defOffPath]) >= numPathKinds {
			return fmt.Errorf("definition %d: bad kind", i)
		}
		if _, ok := strAt(cr.secs[secStr], le.Uint32(rec[defOffName:])); !ok {
			return fmt.Errorf("definition %d: bad name", i)
		}
		if le.Uint16(rec[defOffFlags:])&defFlagVisPublic == 0 && le.Uint32(rec[defOffVisMod:]) >= uint32(n) {
			return fmt.Errorf("definition %d: bad visibility module", i)
		}
	}
	return nil
}

// DPHINDEX record layout.
const dphRecSize = 12

// encodeDefPathIndex writes the def-path-hash index of the DEFS table.
func encodeDefPathIndex(defs []byte) []byte {
	n := len(defs) / defRecSize
	out := make([]byte, n*dphRecSize)
	for i := range n {
		le.PutUint64(out[i*dphRecSize:], le.Uint64(defs[i*defRecSize+defOffDPH:]))
		le.PutUint32(out[i*dphRecSize+8:], uint32(i))
	}
	idx := make([]int, n)
	for i := range idx {
		idx[i] = i
	}
	sorted := make([]byte, len(out))
	slices.SortFunc(idx, func(a, b int) int {
		ha, hb := le.Uint64(out[a*dphRecSize:]), le.Uint64(out[b*dphRecSize:])
		switch {
		case ha < hb:
			return -1
		case ha > hb:
			return 1
		}
		return a - b
	})
	for k, i := range idx {
		copy(sorted[k*dphRecSize:], out[i*dphRecSize:(i+1)*dphRecSize])
	}
	return sorted
}

var _ middle.DefPathHashIndex = (*Crate)(nil)

// DefIndexOfHash implements middle.DefPathHashIndex: the definition of the
// crate with def-path hash dph.
func (cr *Crate) DefIndexOfHash(dph uint64) (base.DefIndex, bool) {
	b := cr.secs[secDefPathIndex]
	n := len(b) / dphRecSize
	i := sort.Search(n, func(i int) bool { return le.Uint64(b[i*dphRecSize:]) >= dph })
	if i == n || le.Uint64(b[i*dphRecSize:]) != dph {
		return 0, false
	}
	return base.DefIndex(le.Uint32(b[i*dphRecSize+8:])), true
}
