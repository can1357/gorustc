package ty

// Item-level values of the ty codec: the signature-level query results
// that crate metadata stores per library item (perf-design §3.3) and mono
// item instances (§3.5). Flags are packed into bytes; optional DefIds are
// announced by a presence bit and written only when present.

import (
	"cmd/compile/internal/rust/base"
)

func bit(b bool, n uint) byte {
	if b {
		return 1 << n
	}
	return 0
}

// Instance writes an instance: its kind, then its arguments.
func (e *Enc) Instance(i Instance) {
	e.InstanceKind(i.Def)
	e.Args(i.Args)
}

// InstanceKind writes an instance kind: the tag, a presence byte, then
// the present fields in declaration order.
func (e *Enc) InstanceKind(k InstanceKind) {
	e.w.Byte(byte(k.Tag))
	e.w.Byte(bit(k.Def.IsValid(), 0) | bit(k.Def2.IsValid(), 1) | bit(k.Ty != nil, 2) | bit(k.Ty2 != nil, 3) |
		bit(k.Index != 0, 4) | bit(k.Flag, 5) | bit(k.Reify != ReifyUnspecified, 6))
	e.optDef(k.Def)
	e.optDef(k.Def2)
	if k.Ty != nil {
		e.Ty(k.Ty)
	}
	if k.Ty2 != nil {
		e.Ty(k.Ty2)
	}
	if k.Index != 0 {
		e.w.Varint(int64(k.Index))
	}
	if k.Reify != ReifyUnspecified {
		e.w.Byte(byte(k.Reify))
	}
}

// Instance reads an instance.
func (d *Dec) Instance() (Instance, error) { return decode(d, (*Dec).instance) }

func (d *Dec) instance() Instance {
	k := d.instanceKind()
	return Instance{Def: k, Args: d.argsRef()}
}

// InstanceKind reads an instance kind.
func (d *Dec) InstanceKind() (InstanceKind, error) { return decode(d, (*Dec).instanceKind) }

func (d *Dec) instanceKind() InstanceKind {
	k := InstanceKind{Tag: InstanceKindTag(d.small(byte(InstAsyncDropGlue)))}
	b := d.small(127)
	k.Def = d.optDef(b&1 != 0)
	k.Def2 = d.optDef(b&2 != 0)
	if b&4 != 0 {
		k.Ty = d.ty()
	}
	if b&8 != 0 {
		k.Ty2 = d.ty()
	}
	if b&16 != 0 {
		k.Index = int(d.r.Varint())
		if k.Index == 0 {
			d.fail("bad instance index")
		}
	}
	k.Flag = b&32 != 0
	if b&64 != 0 {
		k.Reify = ReifyReason(d.small(byte(ReifyVtable)))
		if k.Reify == ReifyUnspecified {
			d.fail("bad reify reason")
		}
	}
	return k
}

// TraitRef writes a trait ref.
func (e *Enc) TraitRef(t TraitRef) {
	e.def(t.Def)
	e.Args(t.Args)
}

// TraitRef reads a trait ref.
func (d *Dec) TraitRef() (TraitRef, error) { return decode(d, (*Dec).traitRef) }

func (d *Dec) traitRef() TraitRef { return TraitRef{Def: d.def(), Args: d.argsRef()} }

// Clauses writes a clause list (item_bounds, a param env's bounds).
func (e *Enc) Clauses(c Clauses) {
	e.w.Int(c.Len())
	for _, p := range c.Slice() {
		e.Predicate(p)
	}
}

// Clauses reads a clause list.
func (d *Dec) Clauses() (Clauses, error) { return decode(d, (*Dec).clauses) }

func (d *Dec) clauses() Clauses {
	n := d.r.Uvarint()
	var buf [8]*Predicate
	ps := buf[:0]
	for range n {
		p := d.pred()
		if !p.IsClause() {
			d.fail("predicate in a clause list is not a clause")
		}
		ps = append(ps, p)
	}
	return Clauses{predsTable.intern(ps)}
}

// ParamEnv writes a param env.
func (e *Enc) ParamEnv(p ParamEnv) { e.Clauses(p.CallerBounds) }

// ParamEnv reads a param env.
func (d *Dec) ParamEnv() (ParamEnv, error) {
	c, err := d.Clauses()
	return ParamEnv{CallerBounds: c}, err
}

// SpannedPredicates writes predicates with their spans (explicit item
// bounds, super predicates).
func (e *Enc) SpannedPredicates(ps []SpannedPredicate) {
	e.w.Int(len(ps))
	for _, sp := range ps {
		e.Predicate(sp.Pred)
		e.h.EncodeSpan(e.w, sp.Span)
	}
}

// SpannedPredicates reads predicates with their spans; an empty list
// decodes as nil.
func (d *Dec) SpannedPredicates() ([]SpannedPredicate, error) {
	return decode(d, (*Dec).spannedPredicates)
}

func (d *Dec) spannedPredicates() []SpannedPredicate {
	n := d.r.Uvarint()
	var out []SpannedPredicate
	for range n {
		p := d.pred()
		out = append(out, SpannedPredicate{Pred: p, Span: d.h.DecodeSpan(d.r)})
	}
	return out
}

// GenericPredicates writes the predicates of an item (predicates_of and
// the explicit variants).
func (e *Enc) GenericPredicates(g *GenericPredicates) {
	e.w.Byte(bit(g.Parent.IsValid(), 0))
	e.optDef(g.Parent)
	e.SpannedPredicates(g.Predicates)
}

// GenericPredicates reads what [Enc.GenericPredicates] wrote.
func (d *Dec) GenericPredicates() (*GenericPredicates, error) {
	return decode(d, (*Dec).genericPredicates)
}

func (d *Dec) genericPredicates() *GenericPredicates {
	g := &GenericPredicates{Parent: d.optDef(d.small(1) != 0)}
	g.Predicates = d.spannedPredicates()
	return g
}

// Generic parameter kind tags; lifetimeParam is reserved for regions.
const lifetimeParam = 2

// Generics writes the generics of an item (generics_of). Parameter
// indices are not written: they follow from ParentCount.
func (e *Enc) Generics(g *Generics) {
	e.w.Byte(bit(g.Parent.IsValid(), 0) | bit(g.HasSelf, 1))
	e.optDef(g.Parent)
	e.w.Int(g.ParentCount)
	e.w.Int(g.OwnLifetimes)
	e.w.Int(len(g.OwnParams))
	for i := range g.OwnParams {
		p := &g.OwnParams[i]
		e.w.Byte(byte(p.Kind) | bit(p.HasDefault, 2) | bit(p.Synthetic, 3) | bit(p.PureWrtDrop, 4) | bit(p.Def.IsValid(), 5))
		e.h.EncodeSymbol(e.w, p.Name)
		e.optDef(p.Def)
	}
}

// Generics reads what [Enc.Generics] wrote.
func (d *Dec) Generics() (*Generics, error) { return decode(d, (*Dec).generics) }

func (d *Dec) generics() *Generics {
	b := d.small(3)
	parent := d.optDef(b&1 != 0)
	parentCount := d.count()
	ownLifetimes := d.count()
	n := d.r.Uvarint()
	var own []GenericParamDef
	for i := range n {
		pb := d.small(63)
		k := GenericParamKind(pb & 3)
		if k == lifetimeParam {
			d.fail("unsupported: lifetime parameter")
		}
		if k > ConstParamKind {
			d.fail("bad generic parameter kind")
		}
		name := d.h.DecodeSymbol(d.r)
		own = append(own, GenericParamDef{
			Name: name, Def: d.optDef(pb&32 != 0), Index: uint32(parentCount) + uint32(i), Kind: k,
			HasDefault: pb&4 != 0, Synthetic: pb&8 != 0, PureWrtDrop: pb&16 != 0,
		})
	}
	g := NewGenerics(parent, parentCount, own, b&2 != 0)
	g.OwnLifetimes = ownLifetimes
	return g
}

// count reads a small non-negative count (bounded so that derived indices
// cannot overflow).
func (d *Dec) count() int {
	v := d.r.Uvarint()
	if v > 1<<24 {
		d.fail("count out of range")
	}
	return int(v)
}

// Visibility writes a visibility.
func (e *Enc) Visibility(v Visibility) {
	e.w.Byte(bit(v.Public, 0) | bit(v.Module.IsValid(), 1))
	e.optDef(v.Module)
}

// Visibility reads a visibility.
func (d *Dec) Visibility() (Visibility, error) { return decode(d, (*Dec).visibility) }

func (d *Dec) visibility() Visibility {
	b := d.small(3)
	return Visibility{Public: b&1 != 0, Module: d.optDef(b&2 != 0)}
}

// AdtDef writes an ADT definition (adt_def).
func (e *Enc) AdtDef(a *AdtDef) {
	e.def(a.Did)
	e.w.Byte(byte(a.Kind()))
	e.w.Uvarint(uint64(a.Flags &^ (AdtIsEnum | AdtIsUnion | AdtIsStruct | AdtHasCtor)))
	r := &a.Repr
	e.w.Byte(bit(r.HasInt, 0) | bit(r.Int.Pointer, 1) | bit(r.Int.Signed, 2) | byte(r.Int.Fixed)<<3)
	e.w.Uvarint(r.Align)
	e.w.Uvarint(r.Pack)
	e.w.Byte(byte(r.Flags))
	e.w.Uvarint(r.FieldShuffleSeed)
	e.w.Int(len(a.Variants))
	for i := range a.Variants {
		v := &a.Variants[i]
		e.def(v.Def)
		e.w.Byte(bit(v.HasCtor, 0) | bit(v.FieldListNonExhaustive, 1) | bit(v.Discr.Kind == DiscrExplicit, 2) |
			byte(v.CtorKind)<<3)
		if v.HasCtor {
			e.def(v.CtorDef)
		}
		e.h.EncodeSymbol(e.w, v.Name)
		if v.Discr.Kind == DiscrExplicit {
			e.def(v.Discr.Def)
		} else {
			e.w.Uvarint(uint64(v.Discr.Offset))
		}
		e.w.Int(len(v.Fields))
		for j := range v.Fields {
			f := &v.Fields[j]
			e.def(f.Did)
			e.h.EncodeSymbol(e.w, f.Name)
			e.Visibility(f.Vis)
			e.w.Byte(byte(f.Safety) | bit(f.Value.IsValid(), 1))
			e.optDef(f.Value)
		}
	}
}

// AdtDef reads what [Enc.AdtDef] wrote.
func (d *Dec) AdtDef() (*AdtDef, error) { return decode(d, (*Dec).adtDef) }

func (d *Dec) adtDef() *AdtDef {
	did := d.def()
	kind := AdtKind(d.small(byte(AdtEnum)))
	flags := d.r.Uvarint()
	if flags >= uint64(AdtIsMaybeDangling)<<1 {
		d.fail("bad ADT flags")
	}
	var repr ReprOptions
	rb := d.r.Byte()
	repr.HasInt, repr.Int.Pointer, repr.Int.Signed = rb&1 != 0, rb&2 != 0, rb&4 != 0
	repr.Int.Fixed = Integer(rb >> 3)
	if repr.Int.Fixed > IntegerI128 {
		d.fail("bad repr integer")
	}
	repr.Align = d.r.Uvarint()
	repr.Pack = d.r.Uvarint()
	repr.Flags = ReprFlags(d.r.Byte())
	repr.FieldShuffleSeed = d.r.Uvarint()
	n := d.r.Uvarint()
	var variants []VariantDef
	for range n {
		var v VariantDef
		v.Def = d.def()
		b := d.small(15)
		v.HasCtor, v.FieldListNonExhaustive = b&1 != 0, b&2 != 0
		v.CtorKind = base.CtorKind(b >> 3)
		if v.HasCtor {
			v.CtorDef = d.def()
		} else {
			v.CtorDef = base.NoDef
		}
		v.Name = d.h.DecodeSymbol(d.r)
		if b&4 != 0 {
			v.Discr = VariantDiscr{Kind: DiscrExplicit, Def: d.def()}
		} else {
			v.Discr = VariantDiscr{Kind: DiscrRelative, Offset: d.u32()}
		}
		nf := d.r.Uvarint()
		for range nf {
			var f FieldDef
			f.Did = d.def()
			f.Name = d.h.DecodeSymbol(d.r)
			f.Vis = d.visibility()
			fb := d.small(3)
			f.Safety = Safety(fb & 1)
			f.Value = d.optDef(fb&2 != 0)
			v.Fields = append(v.Fields, f)
		}
		variants = append(variants, v)
	}
	if kind == AdtStruct && len(variants) != 1 {
		d.fail("struct without exactly one variant")
	}
	return NewAdtDef(did, kind, variants, repr, AdtFlags(flags))
}

// TraitDef writes a trait definition (trait_def).
func (e *Enc) TraitDef(t *TraitDef) {
	e.def(t.Def)
	e.w.Uvarint(uint64(bit(t.Safety == Unsafe, 0) | bit(t.Constness == ConstnessConst, 1) | bit(t.ParenSugar, 2) |
		bit(t.HasAutoImpl, 3) | bit(t.IsMarker, 4) | bit(t.IsCoinductive, 5) | bit(t.IsFundamental, 6) |
		bit(t.SkipArrayDuringMethodDispatch, 7)))
	e.w.Byte(bit(t.SkipBoxedSliceDuringMethodDispatch, 0) | bit(t.ForceDynIncompatible, 1) |
		bit(t.DenyExplicitImpl, 2) | byte(t.SpecializationKind)<<3)
	e.w.Int(len(t.MustImplementOneOf))
	for _, s := range t.MustImplementOneOf {
		e.h.EncodeSymbol(e.w, s)
	}
}

// TraitDef reads what [Enc.TraitDef] wrote.
func (d *Dec) TraitDef() (*TraitDef, error) { return decode(d, (*Dec).traitDef) }

func (d *Dec) traitDef() *TraitDef {
	t := &TraitDef{Def: d.def()}
	b := d.r.Uvarint()
	if b > 255 {
		d.fail("bad trait flags")
	}
	t.Safety, t.Constness = Safety(b&1), Constness(b>>1&1)
	t.ParenSugar, t.HasAutoImpl, t.IsMarker = b&4 != 0, b&8 != 0, b&16 != 0
	t.IsCoinductive, t.IsFundamental, t.SkipArrayDuringMethodDispatch = b&32 != 0, b&64 != 0, b&128 != 0
	b2 := d.r.Byte()
	t.SkipBoxedSliceDuringMethodDispatch, t.ForceDynIncompatible, t.DenyExplicitImpl = b2&1 != 0, b2&2 != 0, b2&4 != 0
	t.SpecializationKind = TraitSpecializationKind(b2 >> 3)
	if t.SpecializationKind > SpecializationAlwaysApplicable {
		d.fail("bad specialization kind")
	}
	n := d.r.Uvarint()
	for range n {
		t.MustImplementOneOf = append(t.MustImplementOneOf, d.h.DecodeSymbol(d.r))
	}
	return t
}

// ImplTraitHeader writes the header of a trait impl (impl_trait_header).
func (e *Enc) ImplTraitHeader(h *ImplTraitHeader) {
	e.TraitRef(h.TraitRef)
	e.w.Byte(byte(h.Polarity) | byte(h.Safety)<<1 | byte(h.Constness)<<2)
}

// ImplTraitHeader reads what [Enc.ImplTraitHeader] wrote.
func (d *Dec) ImplTraitHeader() (*ImplTraitHeader, error) { return decode(d, (*Dec).implTraitHeader) }

func (d *Dec) implTraitHeader() *ImplTraitHeader {
	h := &ImplTraitHeader{TraitRef: d.traitRef()}
	b := d.small(7)
	h.Polarity, h.Safety, h.Constness = ImplPolarity(b&1), Safety(b>>1&1), Constness(b>>2&1)
	return h
}

// AssocItem writes an associated item (associated_item).
func (e *Enc) AssocItem(a *AssocItem) {
	e.def(a.Def)
	e.w.Byte(byte(a.Kind) | byte(a.Container)<<2 | byte(a.Rpitit)<<4)
	e.w.Byte(bit(a.HasSelf, 0) | bit(a.TraitItem.IsValid(), 1) | bit(a.RpititFn.IsValid(), 2) |
		bit(a.RpititOpaque.IsValid(), 3))
	e.h.EncodeSymbol(e.w, a.Name)
	e.optDef(a.TraitItem)
	e.optDef(a.RpititFn)
	e.optDef(a.RpititOpaque)
}

// AssocItem reads what [Enc.AssocItem] wrote.
func (d *Dec) AssocItem() (*AssocItem, error) { return decode(d, (*Dec).assocItem) }

func (d *Dec) assocItem() *AssocItem {
	a := &AssocItem{Def: d.def()}
	b := d.r.Byte()
	a.Kind, a.Container, a.Rpitit = AssocKind(b&3), AssocContainerKind(b>>2&3), RpititKind(b>>4&3)
	if a.Kind > AssocType || a.Container > ContainerTraitImpl || a.Rpitit > RpititImpl || b>>6 != 0 {
		d.fail("bad associated item tag")
	}
	p := d.small(15)
	a.HasSelf = p&1 != 0
	a.Name = d.h.DecodeSymbol(d.r)
	a.TraitItem = d.optDef(p&2 != 0)
	a.RpititFn = d.optDef(p&4 != 0)
	a.RpititOpaque = d.optDef(p&8 != 0)
	return a
}

// AssocItems writes the associated items of a trait or impl in definition
// order (associated_items).
func (e *Enc) AssocItems(s *AssocItems) {
	e.w.Int(s.Len())
	for _, a := range s.items {
		e.AssocItem(a)
	}
}

// AssocItems reads what [Enc.AssocItems] wrote.
func (d *Dec) AssocItems() (*AssocItems, error) { return decode(d, (*Dec).assocItems) }

func (d *Dec) assocItems() *AssocItems {
	n := d.r.Uvarint()
	var items []*AssocItem
	for range n {
		items = append(items, d.assocItem())
	}
	return NewAssocItems(items)
}

// Defaultness writes a defaultness.
func (e *Enc) Defaultness(x Defaultness) { e.w.Byte(bit(x.Default, 0) | bit(x.HasValue, 1)) }

// Defaultness reads a defaultness.
func (d *Dec) Defaultness() (Defaultness, error) {
	return decode(d, func(d *Dec) Defaultness {
		b := d.small(3)
		return Defaultness{Default: b&1 != 0, HasValue: b&2 != 0}
	})
}

// IntrinsicDef writes an intrinsic description (intrinsic_raw).
func (e *Enc) IntrinsicDef(x *IntrinsicDef) {
	e.h.EncodeSymbol(e.w, x.Name)
	e.w.Byte(bit(x.MustBeOverridden, 0) | bit(x.ConstStableIndirect, 1))
}

// IntrinsicDef reads what [Enc.IntrinsicDef] wrote.
func (d *Dec) IntrinsicDef() (*IntrinsicDef, error) {
	return decode(d, func(d *Dec) *IntrinsicDef {
		x := &IntrinsicDef{Name: d.h.DecodeSymbol(d.r)}
		b := d.small(3)
		x.MustBeOverridden, x.ConstStableIndirect = b&1 != 0, b&2 != 0
		return x
	})
}

// CoroutineKind writes a coroutine kind (coroutine_kind).
func (e *Enc) CoroutineKind(k CoroutineKind) {
	e.w.Byte(byte(k.Tag) | byte(k.Desugaring)<<2 | byte(k.Source)<<4 | byte(k.Movability)<<6)
}

// CoroutineKind reads what [Enc.CoroutineKind] wrote.
func (d *Dec) CoroutineKind() (CoroutineKind, error) {
	return decode(d, func(d *Dec) CoroutineKind {
		b := d.r.Byte()
		k := CoroutineKind{Tag: CoroutineKindTag(b & 3), Desugaring: CoroutineDesugaring(b >> 2 & 3),
			Source: CoroutineSource(b >> 4 & 3), Movability: Movability(b >> 6)}
		if k.Tag > PlainCoroutine || k.Desugaring > DesugarAsyncGen || k.Source > SourceFn || k.Movability > Movable {
			d.fail("bad coroutine kind")
		}
		return k
	})
}
