package metadata

import (
	"encoding/binary"
	"fmt"
	"slices"
	"sort"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/codec"
	"cmd/compile/internal/rust/middle"
)

// MODITEMS: {crateItems u32, nmods u32}, nmods × {mod u32, off u32} sorted
// by mod, then the item lists; offsets are relative to the lists. A list
// set is a bool (crate root present) and the nine ModuleItems lists, each a
// count and zig-zag deltas of DefIndexes.

const modItemsDirRec = 8

func moduleItemLists(m *middle.ModuleItems) [9]*[]base.DefId {
	return [9]*[]base.DefId{&m.Submodules, &m.FreeItems, &m.TraitItems, &m.ImplItems, &m.ForeignItems,
		&m.Opaques, &m.BodyOwners, &m.NestedBodies, &m.Eiis}
}

func (e *encoder) writeModuleItems(w *codec.Writer, m *middle.ModuleItems) {
	if m.CrateRoot.IsValid() {
		e.localIndex(m.CrateRoot, "crate root")
		w.Bool(true)
	} else {
		w.Bool(false)
	}
	for _, l := range moduleItemLists(m) {
		w.Int(len(*l))
		prev := int64(0)
		for _, d := range *l {
			x := int64(e.localIndex(d, "module item"))
			w.Varint(x - prev)
			prev = x
		}
	}
}

// encodeModItems writes the hir_crate_items list set and the
// hir_module_items list set of every module.
func (e *encoder) encodeModItems(mods []base.DefIndex) []byte {
	m := make(map[base.DefIndex]*middle.ModuleItems, len(mods))
	for _, d := range mods {
		m[d] = e.tcx.HirModuleItems(base.DefId{Krate: e.c, Index: d})
	}
	return e.encodeModItemsOf(e.tcx.HirCrateItems(e.c), m)
}

// encodeModItemsOf writes the crate's list set and those of mods.
func (e *encoder) encodeModItemsOf(crate *middle.ModuleItems, mods map[base.DefIndex]*middle.ModuleItems) []byte {
	var w codec.Writer
	e.writeModuleItems(&w, crate)
	keys := make([]base.DefIndex, 0, len(mods))
	for k := range mods {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	dir := make([]byte, 8, 8+len(keys)*modItemsDirRec)
	binary.LittleEndian.PutUint32(dir[4:], uint32(len(keys)))
	for _, k := range keys {
		dir = binary.LittleEndian.AppendUint32(dir, uint32(k))
		dir = binary.LittleEndian.AppendUint32(dir, uint32(w.Len()))
		e.writeModuleItems(&w, mods[k])
	}
	return append(dir, w.Bytes()...)
}

func (cr *Crate) modItemsAt(off uint32) *middle.ModuleItems {
	b := cr.secs[secModItems]
	n := binary.LittleEndian.Uint32(b[4:])
	r := codec.NewReader(b[8+int(n)*modItemsDirRec:])
	r.Seek(int(off))
	m := &middle.ModuleItems{CrateRoot: base.NoDef}
	if r.Bool() {
		m.CrateRoot = middle.CrateRoot(cr.num)
	}
	for _, l := range moduleItemLists(m) {
		k := r.Int()
		if k == 0 {
			continue
		}
		*l = make([]base.DefId, k)
		prev := int64(0)
		for i := range *l {
			prev += r.Varint()
			if prev < 0 || prev > int64(^uint32(0)) {
				cr.corrupt("bad module item")
			}
			(*l)[i] = cr.localDef(uint32(prev))
		}
	}
	return m
}

// CrateItems returns the crate's hir_crate_items.
func (cr *Crate) CrateItems() *middle.ModuleItems {
	defer cr.recoverCorrupt()
	return cr.modItemsAt(0)
}

// ModuleItems returns hir_module_items of mod, a module of the crate.
func (cr *Crate) ModuleItems(mod base.DefId) *middle.ModuleItems {
	defer cr.recoverCorrupt()
	b := cr.secs[secModItems]
	n := int(binary.LittleEndian.Uint32(b[4:]))
	dir := b[8 : 8+n*modItemsDirRec]
	i := sort.Search(n, func(i int) bool {
		return binary.LittleEndian.Uint32(dir[i*modItemsDirRec:]) >= uint32(mod.Index)
	})
	if i == n || binary.LittleEndian.Uint32(dir[i*modItemsDirRec:]) != uint32(mod.Index) {
		base.Bugf("metadata: hir_module_items of non-module %v of crate %s", mod, cr.name())
	}
	return cr.modItemsAt(binary.LittleEndian.Uint32(dir[i*modItemsDirRec+4:]))
}

func (cr *Crate) verifyModItems() error {
	b := cr.secs[secModItems]
	if len(b) < 8 {
		return fmt.Errorf("MODITEMS too short")
	}
	n := uint64(binary.LittleEndian.Uint32(b[4:]))
	if 8+n*modItemsDirRec > uint64(len(b)) {
		return fmt.Errorf("MODITEMS directory out of bounds")
	}
	cr.modItemsAt(0)
	for i := range int(n) {
		cr.modItemsAt(binary.LittleEndian.Uint32(b[8+i*modItemsDirRec+4:]))
	}
	return nil
}
