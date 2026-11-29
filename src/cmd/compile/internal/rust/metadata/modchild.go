package metadata

import (
	"encoding/binary"
	"fmt"
	"slices"
	"sort"
	"strings"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/codec"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/ty"
)

// MODCHILD: {nmods u32}, nmods × {mod u32, n u32, entries u32, index u32}
// sorted by mod, then a body holding, per module, its entries in
// module_children order and its index (n × {name StrRef u32, ns<<30 |
// entry u32} sorted by (ns, name, original position)). Offsets are relative
// to the body. An entry is: name StrRef uvarint, ident span, Res,
// visibility, re-export chain.

const (
	modChildDirRec = 16
	modChildIdxRec = 8
	// modChildNsShift places the namespace above the entry offset in an
	// index record.
	modChildNsShift = 30
)

// isModuleLike reports whether module_children applies to kind (modules,
// enums and traits: rustc DefKind::Mod | Enum | Trait).
func isModuleLike(k base.DefKind) bool {
	return k == base.DefMod || k == base.DefEnum || k == base.DefTrait
}

func (e *encoder) encodeModChildren(mods []base.DefIndex) []byte {
	type ent struct {
		ns   base.Namespace
		name string
		pos  int
		off  uint32
	}
	var body codec.Writer
	var dir []byte
	nmods := 0
	var ents []ent
	for _, m := range mods {
		children := e.store.ModuleChildren(base.DefId{Krate: e.c, Index: m})
		if len(children) == 0 {
			continue
		}
		nmods++
		ents = ents[:0]
		entOff := body.Len()
		for i, ch := range children {
			ns, ok := resNamespace(ch.Res)
			if !ok {
				e.failf("module child %s of %v resolves to %v, which has no namespace", ch.Ident.Name, m, ch.Res.Kind)
			}
			off := uint32(body.Len())
			body.Uvarint(uint64(e.str.ref(ch.Ident.Name)))
			e.spans.Span(&body, ch.Ident.Span)
			e.writeRes(&body, ch.Res)
			e.writeVis(&body, ch.Vis)
			body.Int(len(ch.Reexport))
			for _, d := range ch.Reexport {
				e.writeDefRef(&body, d)
			}
			ents = append(ents, ent{ns: ns, name: ch.Ident.Name, pos: i, off: off})
		}
		slices.SortFunc(ents, func(a, b ent) int {
			if a.ns != b.ns {
				return int(a.ns) - int(b.ns)
			}
			if c := strings.Compare(a.name, b.name); c != 0 {
				return c
			}
			return a.pos - b.pos
		})
		idxOff := body.Len()
		if body.Len() >= 1<<modChildNsShift {
			e.failf("module children table exceeds %d bytes", 1<<modChildNsShift)
		}
		for _, x := range ents {
			body.U32(e.str.ref(x.name))
			body.U32(uint32(x.ns)<<modChildNsShift | x.off)
		}
		dir = binary.LittleEndian.AppendUint32(dir, uint32(m))
		dir = binary.LittleEndian.AppendUint32(dir, uint32(len(children)))
		dir = binary.LittleEndian.AppendUint32(dir, uint32(entOff))
		dir = binary.LittleEndian.AppendUint32(dir, uint32(idxOff))
	}
	out := binary.LittleEndian.AppendUint32(make([]byte, 0, 4+len(dir)+body.Len()), uint32(nmods))
	out = append(out, dir...)
	return append(out, body.Bytes()...)
}

// resNamespace is rustc's Res::ns: the namespace a binding of res lives
// in; false for resolutions no binding can have.
func resNamespace(res hir.Res) (base.Namespace, bool) {
	switch res.Kind {
	case hir.ResDef:
		return res.Def.Tag.Namespace()
	case hir.ResPrimTy, hir.ResSelfTyParam, hir.ResSelfTyAlias, hir.ResToolMod, hir.ResOpenMod:
		return base.TypeNS, true
	case hir.ResSelfCtor, hir.ResLocal:
		return base.ValueNS, true
	case hir.ResNonMacroAttr:
		return base.MacroNS, true
	}
	return 0, false
}

// writeRes encodes a module child's resolution.
func (e *encoder) writeRes(w *codec.Writer, res hir.Res) {
	w.Byte(byte(res.Kind))
	switch res.Kind {
	case hir.ResDef:
		k := res.Def
		w.Byte(byte(k.Tag))
		var p uint64
		if k.CtorOf == base.CtorOfVariant {
			p |= 1
		}
		if k.CtorKind == base.CtorConst {
			p |= 2
		}
		if k.Safety == hir.Unsafe {
			p |= 4
		}
		if k.Mutability == hir.Mut {
			p |= 8
		}
		if k.Nested {
			p |= 16
		}
		if k.OfTrait {
			p |= 32
		}
		p |= uint64(k.MacroKinds) << 6
		w.Uvarint(p)
		e.writeDefRef(w, res.DefId)
	case hir.ResPrimTy:
		w.Byte(byte(res.Prim))
	case hir.ResSelfTyParam, hir.ResSelfCtor:
		e.writeDefRef(w, res.DefId)
	case hir.ResSelfTyAlias:
		e.writeDefRef(w, res.DefId)
		w.Bool(res.IsTraitImpl)
	case hir.ResToolMod:
	case hir.ResOpenMod:
		w.Uvarint(uint64(e.str.ref(res.NameStr())))
	case hir.ResNonMacroAttr:
		w.Byte(byte(res.Attr))
		w.Uvarint(uint64(e.str.ref(res.NameStr())))
	default:
		e.failf("cannot encode resolution %v", res.Kind)
	}
}

func (cr *Crate) readRes(r *codec.Reader) hir.Res {
	kind := hir.ResKind(r.Byte())
	switch kind {
	case hir.ResDef:
		tag := base.DefKind(r.Byte())
		if tag >= numDefKinds {
			cr.corrupt("bad definition kind %d", tag)
		}
		p := r.Uvarint()
		k := hir.DefKind{Tag: tag, Nested: p&16 != 0, OfTrait: p&32 != 0, MacroKinds: hir.MacroKinds(p >> 6)}
		if p&1 != 0 {
			k.CtorOf = base.CtorOfVariant
		}
		if p&2 != 0 {
			k.CtorKind = base.CtorConst
		}
		if p&4 != 0 {
			k.Safety = hir.Unsafe
		}
		if p&8 != 0 {
			k.Mutability = hir.Mut
		}
		return hir.DefRes(k, cr.readDefRef(r))
	case hir.ResPrimTy:
		return hir.PrimRes(hir.PrimTy(r.Byte()))
	case hir.ResSelfTyParam, hir.ResSelfCtor:
		return hir.Res{Kind: kind, DefId: cr.readDefRef(r)}
	case hir.ResSelfTyAlias:
		d := cr.readDefRef(r)
		return hir.SelfTyAliasRes(d, r.Bool())
	case hir.ResToolMod:
		return hir.ToolModRes
	case hir.ResOpenMod:
		return hir.OpenModRes(cr.str(r.Uvarint()))
	case hir.ResNonMacroAttr:
		attr := hir.NonMacroAttrKind(r.Byte())
		return hir.NonMacroAttrRes(attr, cr.str(r.Uvarint()))
	}
	cr.corrupt("bad resolution kind %d", kind)
	return hir.Res{}
}

func (e *encoder) writeVis(w *codec.Writer, v ty.Visibility) {
	if v.Public {
		w.Bool(true)
		return
	}
	w.Bool(false)
	e.writeDefRef(w, v.Module)
}

func (cr *Crate) readVis(r *codec.Reader) ty.Visibility {
	if r.Bool() {
		return ty.VisPublic
	}
	return ty.VisRestricted(cr.readDefRef(r))
}

func (cr *Crate) readModChild(r *codec.Reader) middle.ModChild {
	c := middle.ModChild{Ident: base.Ident{Name: cr.str(r.Uvarint())}}
	c.Ident.Span = cr.readSpan(r)
	c.Res = cr.readRes(r)
	c.Vis = cr.readVis(r)
	if n := r.Int(); n > 0 {
		c.Reexport = make([]base.DefId, n)
		for i := range c.Reexport {
			c.Reexport[i] = cr.readDefRef(r)
		}
	}
	return c
}

// modChildDir returns the directory record of module mod, or nil.
func (cr *Crate) modChildDir(mod base.DefIndex) (n int, body []byte, entOff, idxOff uint32, ok bool) {
	b := cr.secs[secModChild]
	nm := int(binary.LittleEndian.Uint32(b))
	dir := b[4 : 4+nm*modChildDirRec]
	i := sort.Search(nm, func(i int) bool {
		return binary.LittleEndian.Uint32(dir[i*modChildDirRec:]) >= uint32(mod)
	})
	if i == nm || binary.LittleEndian.Uint32(dir[i*modChildDirRec:]) != uint32(mod) {
		return 0, nil, 0, 0, false
	}
	rec := dir[i*modChildDirRec:]
	le := binary.LittleEndian
	return int(le.Uint32(rec[4:])), b[4+nm*modChildDirRec:], le.Uint32(rec[8:]), le.Uint32(rec[12:]), true
}

// ModuleChildren returns the children of mod (a module, enum or trait of
// the crate) in module_children order; nil if it has none. The result is
// cached and shared.
func (cr *Crate) ModuleChildren(mod base.DefId) []middle.ModChild {
	if v, ok := cr.children.Load(mod.Index); ok {
		return v.([]middle.ModChild)
	}
	defer cr.recoverCorrupt()
	n, body, entOff, _, ok := cr.modChildDir(mod.Index)
	if !ok {
		return nil
	}
	out := make([]middle.ModChild, n)
	r := codec.NewReader(body)
	r.Seek(int(entOff))
	for i := range out {
		out[i] = cr.readModChild(r)
	}
	v, _ := cr.children.LoadOrStore(mod.Index, out)
	return v.([]middle.ModChild)
}

// ModuleChild returns the child of mod named key in namespace ns, key's
// context being normalized to macros 2.0 (rustc BindingKey).
func (cr *Crate) ModuleChild(mod base.DefId, ns base.Namespace, key base.IdentKey) (middle.ModChild, bool) {
	defer cr.recoverCorrupt()
	n, body, _, idxOff, ok := cr.modChildDir(mod.Index)
	if !ok {
		return middle.ModChild{}, false
	}
	if uint64(idxOff)+uint64(n)*modChildIdxRec > uint64(len(body)) {
		cr.corrupt("module child index out of bounds")
	}
	idx := body[idxOff : int(idxOff)+n*modChildIdxRec]
	le := binary.LittleEndian
	str := cr.secs[secStr]
	cmp := func(i int) int {
		rec := idx[i*modChildIdxRec:]
		if rns := base.Namespace(le.Uint32(rec[4:]) >> modChildNsShift); rns != ns {
			return int(rns) - int(ns)
		}
		name, ok := strAt(str, le.Uint32(rec))
		if !ok {
			cr.corrupt("bad module child name")
		}
		return strings.Compare(name, key.Name)
	}
	i := sort.Search(n, func(i int) bool { return cmp(i) >= 0 })
	for ; i < n && cmp(i) == 0; i++ {
		r := codec.NewReader(body)
		r.Seek(int(le.Uint32(idx[i*modChildIdxRec+4:]) & (1<<modChildNsShift - 1)))
		c := cr.readModChild(r)
		if c.Ident.Macros20Key() == key {
			return c, true
		}
	}
	return middle.ModChild{}, false
}

func (cr *Crate) verifyModChildren() error {
	b := cr.secs[secModChild]
	if len(b) < 4 {
		return fmt.Errorf("MODCHILD too short")
	}
	nm := uint64(binary.LittleEndian.Uint32(b))
	if 4+nm*modChildDirRec > uint64(len(b)) {
		return fmt.Errorf("MODCHILD directory out of bounds")
	}
	body := b[4+nm*modChildDirRec:]
	le := binary.LittleEndian
	for i := range int(nm) {
		rec := b[4+i*modChildDirRec:]
		n, idxOff := uint64(le.Uint32(rec[4:])), uint64(le.Uint32(rec[12:]))
		if idxOff+n*modChildIdxRec > uint64(len(body)) {
			return fmt.Errorf("MODCHILD index out of bounds")
		}
		for j := range n {
			if _, ok := strAt(cr.secs[secStr], le.Uint32(body[idxOff+j*modChildIdxRec:])); !ok {
				return fmt.Errorf("MODCHILD index: bad name")
			}
		}
		r := codec.NewReader(body)
		r.Seek(int(le.Uint32(rec[8:])))
		for range n {
			cr.readModChild(r)
		}
	}
	return nil
}
