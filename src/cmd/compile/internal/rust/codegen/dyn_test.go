package codegen

import (
	"sync"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/ty"
)

// End-to-end tests of trait objects (unsizing, vtables, virtual calls,
// virtual drops, upcasting), Box-like CoerceUnsized structs, closures and
// the "rust-call" ABI.
//
// The harness has no trait, impl or Drop-impl definitions, so dynEnv
// serves the queries that would consult them with per-world fakes:
// resolve_instance_raw (trait methods resolve to registered impls, or to
// virtual calls for `dyn` receivers; drop_in_place to drop glue),
// needs_drop_raw and adt_destructor (from registered Drop impls),
// own_existential_vtable_entries / explicit_super_predicates_of (for the
// layout of `&dyn Trait`), supertrait_vtable_slot and associated_items.

// dynEnv is the trait world of a test.
type dynEnv struct {
	w  *world
	mu sync.Mutex
	// methodTrait maps a trait method to its trait.
	methodTrait map[base.DefId]base.DefId
	// impls maps (trait method, self type) to the implementing instance.
	impls map[dynImplKey]ty.Instance
	// slots maps (trait method, principal trait of the receiver) to the
	// method's vtable index.
	slots  map[[2]base.DefId]int
	own    map[base.DefId][]base.DefId
	supers map[base.DefId][]base.DefId
	dtors  map[base.DefId]base.DefId
	upcast map[[2]*ty.Ty]middle.VtableSlot
	assoc  map[base.DefId][]*ty.AssocItem
	dip    base.DefId
}

type dynImplKey struct {
	method base.DefId
	self   *ty.Ty
}

// dynSelf is the `Self` parameter of trait methods.
var dynSelf = ty.NewParam(0, "Self")

// dynWorld returns a world (see aggWorld) with a trait environment.
func dynWorld(t testing.TB) (*world, *dynEnv) {
	w := aggWorld(t)
	d := &dynEnv{w: w, methodTrait: map[base.DefId]base.DefId{}, impls: map[dynImplKey]ty.Instance{},
		slots: map[[2]base.DefId]int{}, own: map[base.DefId][]base.DefId{}, supers: map[base.DefId][]base.DefId{},
		dtors: map[base.DefId]base.DefId{}, upcast: map[[2]*ty.Ty]middle.VtableSlot{}, assoc: map[base.DefId][]*ty.AssocItem{}, dip: base.NoDef}
	tcx := w.tcx
	middle.ResolveInstanceRawQuery.ProvideFor(tcx, d.resolve)
	middle.NeedsDropRawQuery.ProvideFor(tcx, func(tcx *middle.Ctxt, k middle.TyInput) bool { return d.needsDrop(tcx, k.Ty) })
	middle.AdtDestructorQuery.ProvideFor(tcx, func(_ *middle.Ctxt, a base.DefId) *ty.Destructor {
		d.mu.Lock()
		defer d.mu.Unlock()
		if f, ok := d.dtors[a]; ok {
			return &ty.Destructor{Did: f}
		}
		return nil
	})
	middle.OwnExistentialVtableEntriesQuery.ProvideFor(tcx, func(_ *middle.Ctxt, tr base.DefId) []base.DefId {
		d.mu.Lock()
		defer d.mu.Unlock()
		return d.own[tr]
	})
	middle.ExplicitSuperPredicatesOfQuery.ProvideFor(tcx, func(_ *middle.Ctxt, tr base.DefId) []ty.SpannedPredicate {
		d.mu.Lock()
		defer d.mu.Unlock()
		var out []ty.SpannedPredicate
		for _, s := range d.supers[tr] {
			out = append(out, ty.SpannedPredicate{Pred: ty.NewTraitRef(s, ty.TypeArg(dynSelf)).ToPredicate()})
		}
		return out
	})
	middle.SupertraitVtableSlotQuery.ProvideFor(tcx, func(_ *middle.Ctxt, k [2]*ty.Ty) middle.VtableSlot {
		d.mu.Lock()
		defer d.mu.Unlock()
		return d.upcast[k]
	})
	middle.CoroutineKindQuery.ProvideFor(tcx, func(*middle.Ctxt, base.DefId) ty.CoroutineKind { return ty.CoroutineKind{} })
	middle.AssociatedItemsQuery.ProvideFor(tcx, func(_ *middle.Ctxt, def base.DefId) *ty.AssocItems {
		d.mu.Lock()
		defer d.mu.Unlock()
		return ty.NewAssocItems(d.assoc[def])
	})
	return w, d
}

// resolve is the fake resolve_instance_raw.
func (d *dynEnv) resolve(tcx *middle.Ctxt, k middle.InstanceInput) middle.ResolveInstanceResult {
	def, args := k.Def, k.Args
	ok := func(i ty.Instance) middle.ResolveInstanceResult {
		return middle.ResolveInstanceResult{Instance: i, OK: true}
	}
	if tcx.IsLangItem(def, middle.LangItemDropGlue) {
		t := args.TypeAt(0)
		kind := ty.InstanceKind{Tag: ty.InstDropGlue, Def: def}
		if tcx.NeedsDrop(k.Env, t) {
			kind.Ty = t
		}
		return ok(ty.Instance{Def: kind, Args: args})
	}
	if tcx.Intrinsic(def) != nil {
		return ok(ty.Instance{Def: ty.InstanceKind{Tag: ty.InstIntrinsic, Def: def}, Args: args})
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if _, isMethod := d.methodTrait[def]; isMethod {
		self := args.TypeAt(0)
		if self.Kind() == ty.Dynamic {
			p, _ := self.Preds().PrincipalDefId()
			slot, found := d.slots[[2]base.DefId{def, p}]
			if !found {
				base.Bugf("test: no vtable slot for %v in %v", def, self)
			}
			return ok(ty.Instance{Def: ty.InstanceKind{Tag: ty.InstVirtual, Def: def, Index: slot}, Args: args})
		}
		inst, found := d.impls[dynImplKey{def, self}]
		if !found {
			base.Bugf("test: no impl of %v for %v", def, self)
		}
		return ok(inst)
	}
	return ok(ty.Instance{Def: ty.Item(def), Args: args})
}

// needsDrop is the fake needs_drop_raw: types with a registered Drop impl,
// trait objects, and aggregates containing them.
func (d *dynEnv) needsDrop(tcx *middle.Ctxt, t *ty.Ty) bool {
	switch t.Kind() {
	case ty.Dynamic:
		return true
	case ty.Adt:
		a := t.AdtDef()
		d.mu.Lock()
		_, has := d.dtors[a.Did]
		d.mu.Unlock()
		if has {
			return true
		}
		if a.IsUnion() {
			return false
		}
		for _, v := range a.Variants {
			for _, f := range v.Fields {
				if d.needsDrop(tcx, ty.Instantiate(tcx.TypeOf(f.Did), t.Args())) {
					return true
				}
			}
		}
	case ty.Tuple:
		for _, f := range t.TupleFields().Slice() {
			if d.needsDrop(tcx, f) {
				return true
			}
		}
	case ty.Array, ty.Slice:
		return d.needsDrop(tcx, t.Elem())
	case ty.Closure:
		for _, u := range t.ClosureArgs().UpvarTys() {
			if d.needsDrop(tcx, u) {
				return true
			}
		}
	}
	return false
}

// trait declares a trait with the given supertraits.
func (d *dynEnv) trait(name string, supers ...base.DefId) base.DefId {
	t := d.w.newDef(name, base.DefTrait)
	d.mu.Lock()
	d.supers[t] = supers
	d.mu.Unlock()
	return t
}

// method declares a trait method generic over Self (and extra params
// P1.. when the inputs mention them) with a vtable slot in its trait
// after the 3 header entries and the methods declared before it.
func (d *dynEnv) method(trait base.DefId, name string, abi ty.Abi, nparams int, out *ty.Ty, inputs ...*ty.Ty) base.DefId {
	w := d.w
	m := w.tcx.CreateDef(trait, ty.DefPathData{Kind: ty.DPValueNs, Name: name}, middle.DefData{Kind: base.DefAssocFn})
	params := []*ty.Ty{dynSelf}
	for i := 1; i < nparams; i++ {
		params = append(params, ty.NewParam(uint32(i), "P"))
	}
	w.mu.Lock()
	w.sigs[m] = ty.NewFnSig(inputs, out, false, ty.Safe, abi)
	w.typeOf[m] = ty.NewFnDef(m, ty.NewArgsFromTys(params...))
	w.names[m] = name
	w.mu.Unlock()
	d.mu.Lock()
	d.methodTrait[m] = trait
	d.slots[[2]base.DefId{m, trait}] = middle.NumCommonVtableEntries + len(d.own[trait])
	d.own[trait] = append(d.own[trait], m)
	d.assoc[trait] = append(d.assoc[trait], &ty.AssocItem{Def: m, Kind: ty.AssocFn, Name: name, HasSelf: true, Container: ty.ContainerTrait, TraitItem: base.NoDef})
	d.mu.Unlock()
	return m
}

// slot sets the vtable index of method in trait objects of principal p.
func (d *dynEnv) slot(method, p base.DefId, idx int) {
	d.mu.Lock()
	d.slots[[2]base.DefId{method, p}] = idx
	d.mu.Unlock()
}

// impl registers inst as the implementation of method for self.
func (d *dynEnv) impl(method base.DefId, self *ty.Ty, inst ty.Instance) {
	d.mu.Lock()
	d.impls[dynImplKey{method, self}] = inst
	d.mu.Unlock()
}

// dyn returns `dyn Trait`.
func (d *dynEnv) dyn(trait base.DefId) *ty.Ty {
	return ty.NewDynamic(ty.NewExistentialPredicates(ty.ExTraitPred(ty.ExistentialTraitRef{Def: trait})))
}

// methodOp returns the FnDef operand of method with the given args (Self
// first).
func (d *dynEnv) methodOp(method base.DefId, args ...*ty.Ty) mir.Operand {
	return mir.ZeroSizedConstant(ty.NewFnDef(method, ty.NewArgsFromTys(args...)), base.Span{})
}

// dynEntry is a vtable entry: a function or vtable address, or null.
type dynEntry struct {
	id   mir.AllocId
	null bool
}

var dynNull = dynEntry{null: true}

func dynAt(id mir.AllocId) dynEntry { return dynEntry{id: id} }

// fnEntry returns the vtable entry of plain function f.
func (d *dynEnv) fnEntry(f base.DefId) dynEntry { return dynAt(d.w.fnAlloc(f)) }

// instEntry returns the vtable entry of instance i.
func (d *dynEnv) instEntry(i ty.Instance) dynEntry {
	return dynAt(d.w.allocMap().ReserveAndSetFnAlloc(i, 0))
}

// vtableAlloc interns a vtable `[drop, size, align, entries...]`.
func (d *dynEnv) vtableAlloc(drop dynEntry, size, align uint64, entries ...dynEntry) mir.AllocId {
	all := append([]dynEntry{drop, {null: true}, {null: true}}, entries...)
	a := mir.NewAllocation(uint64(8*len(all)), 8, true, ty.Immut)
	putU64(a.Bytes[8:], size)
	putU64(a.Bytes[16:], align)
	for i, e := range all {
		if i != 1 && i != 2 && !e.null {
			a.Provenance.InsertPtr(uint64(8*i), mir.ProvenanceOf(e.id))
		}
	}
	return d.w.allocMap().ReserveAndSetMemoryDedup(a, 0)
}

// vtable registers the vtable of self as dyn and returns its allocation.
func (d *dynEnv) vtable(self, dyn *ty.Ty, drop dynEntry, size, align uint64, entries ...dynEntry) mir.AllocId {
	id := d.vtableAlloc(drop, size, align, entries...)
	p, has := dyn.Preds().Principal()
	d.w.mu.Lock()
	d.w.vtables[middle.VtableAllocationKey{Ty: self, Principal: p, HasPrincipal: has}] = id
	d.w.mu.Unlock()
	return id
}

// dropInPlace returns the `drop_in_place<T>(*mut T)` lang item, declaring
// it on first use.
func (d *dynEnv) dropInPlace() base.DefId {
	if d.dip != base.NoDef {
		return d.dip
	}
	w := d.w
	t := ty.NewParam(0, "T")
	dip := w.newDef("drop_in_place", base.DefFn)
	w.mu.Lock()
	w.sigs[dip] = ty.NewFnSig([]*ty.Ty{ty.NewMutPtr(t)}, ty.Types.Unit, false, ty.Unsafe, ty.AbiRust)
	w.typeOf[dip] = ty.NewFnDef(dip, ty.NewArgsFromTys(t))
	w.names[dip] = "drop_in_place"
	w.mu.Unlock()
	w.setLang(middle.LangItemDropGlue, dip)
	d.dip = dip
	return dip
}

// dropGlue returns the drop glue instance of t.
func (d *dynEnv) dropGlue(t *ty.Ty) ty.Instance {
	dip := d.dropInPlace()
	return ty.Instance{Def: ty.InstanceKind{Tag: ty.InstDropGlue, Def: dip, Ty: t}, Args: ty.NewArgsFromTys(t)}
}

// dropImpl registers `impl Drop for t` with drop method f.
func (d *dynEnv) dropImpl(t *ty.Ty, f base.DefId) {
	d.mu.Lock()
	d.dtors[t.AdtDef().Did] = f
	d.mu.Unlock()
}

// defineDropGlue defines the drop glue of t: build receives the body,
// its first block and the `*mut T` argument, and returns the block that
// returns.
func (d *dynEnv) defineDropGlue(t *ty.Ty, build func(b *bodyB, bb mir.BasicBlock, self mir.Local) mir.BasicBlock) ty.Instance {
	inst := d.dropGlue(t)
	b := d.w.body(ty.Types.Unit, ty.NewMutPtr(t))
	bb := b.bb()
	b.ret(build(b, bb, b.arg(0)))
	d.w.defineShim(inst, b.finish(d.dip))
	return inst
}

// dropTerm terminates bb with `drop(p)`, continuing in a new block.
func (b *bodyB) dropTerm(bb mir.BasicBlock, p mir.Place) mir.BasicBlock {
	next := b.bb()
	b.term(bb, &mir.Drop{Place: p, Target: next, Unwind: mir.UnwindActionContinue, Drop: mir.NoBlock})
	return next
}

// closure declares a closure of kind k with tupled inputs, output and
// upvars, defined by body (MIR arguments: env, then the inputs), and
// returns its type.
func (d *dynEnv) closure(name string, k ty.ClosureKind, inputs []*ty.Ty, out *ty.Ty, upvars []*ty.Ty, body func(b *bodyB)) *ty.Ty {
	w := d.w
	c := w.tcx.CreateDef(w.root, ty.DefPathData{Kind: ty.DPClosure, Name: name}, middle.DefData{Kind: base.DefClosure})
	sig := ty.NewFnPtr(ty.NewFnSig([]*ty.Ty{ty.NewTup(inputs...)}, out, false, ty.Safe, ty.AbiRustCall))
	args := ty.NewClosureArgs(ty.GenericArgs{}, ty.FromClosureKind(k), sig, ty.NewTup(upvars...)).Args
	ct := ty.NewClosure(c, args)
	w.mu.Lock()
	w.typeOf[c] = ct
	w.names[c] = name
	w.mu.Unlock()
	env := ct
	switch k {
	case ty.ClosureFn:
		env = ty.NewImmRef(ct)
	case ty.ClosureFnMut:
		env = ty.NewMutRef(ct)
	}
	b := w.body(out, append([]*ty.Ty{env}, inputs...)...)
	body(b)
	mb := b.finish(c)
	w.mu.Lock()
	w.bodies[c] = mb
	w.items = append(w.items, mir.MonoFnItem(ty.NewInstance(c, args)))
	w.mu.Unlock()
	return ct
}

// closureAgg builds closure value of type ct from its upvars.
func closureAgg(ct *ty.Ty, upvars ...mir.Operand) mir.Rvalue {
	return &mir.Aggregate{Kind: &mir.AggregateKind{Kind: mir.AggClosure, Def: ct.DefId(), Args: ct.Args(), ActiveField: mir.NoField}, Operands: upvars}
}

// shapeWorld declares `trait Shape { fn area(&self) -> i64; fn scale(&mut
// self, k: i64); }` with impls for `Sq(i64)` and `Rect(i32, i32)` and
// their vtables (no drop glue).
type shapeWorld struct {
	w                  *world
	d                  *dynEnv
	printf             base.DefId
	shape, area, scale base.DefId
	dynShape, sq, rect *ty.Ty
}

func newShapeWorld(t *testing.T) *shapeWorld {
	w, d := dynWorld(t)
	s := &shapeWorld{w: w, d: d, printf: w.printfDecl()}
	i32, i64 := ty.Types.I32, ty.Types.I64
	s.shape = d.trait("Shape")
	s.area = d.method(s.shape, "area", ty.AbiRust, 1, i64, ty.NewImmRef(dynSelf))
	s.scale = d.method(s.shape, "scale", ty.AbiRust, 1, ty.Types.Unit, ty.NewMutRef(dynSelf), i64)
	s.dynShape = d.dyn(s.shape)
	s.sq = w.structTy("Sq", ty.ReprOptions{}, i64)
	s.rect = w.structTy("Rect", ty.ReprOptions{}, i32, i32)

	sqArea := w.fnDecl("Sq_area", ty.AbiRust, i64, ty.NewImmRef(s.sq))
	{
		b := w.body(i64, ty.NewImmRef(s.sq))
		bb := b.bb()
		b.assign(bb, pl(0), binop(mir.BinMul, cp(b.arg(0), deref, fld(0, i64)), cp(b.arg(0), deref, fld(0, i64))))
		b.ret(bb)
		w.define(sqArea, b.finish(sqArea))
	}
	sqScale := w.fnDecl("Sq_scale", ty.AbiRust, ty.Types.Unit, ty.NewMutRef(s.sq), i64)
	{
		b := w.body(ty.Types.Unit, ty.NewMutRef(s.sq), i64)
		bb := b.bb()
		b.assign(bb, pl(b.arg(0), deref, fld(0, i64)), binop(mir.BinMul, cp(b.arg(0), deref, fld(0, i64)), cp(b.arg(1))))
		b.ret(bb)
		w.define(sqScale, b.finish(sqScale))
	}
	rectArea := w.fnDecl("Rect_area", ty.AbiRust, i64, ty.NewImmRef(s.rect))
	{
		b := w.body(i64, ty.NewImmRef(s.rect))
		bb := b.bb()
		x := b.aggTmp(bb, i64, aggCast(mir.CastIntToInt, cp(b.arg(0), deref, fld(0, i32)), i64))
		y := b.aggTmp(bb, i64, aggCast(mir.CastIntToInt, cp(b.arg(0), deref, fld(1, i32)), i64))
		b.assign(bb, pl(0), binop(mir.BinMul, cp(x), cp(y)))
		b.ret(bb)
		w.define(rectArea, b.finish(rectArea))
	}
	rectScale := w.fnDecl("Rect_scale", ty.AbiRust, ty.Types.Unit, ty.NewMutRef(s.rect), i64)
	{
		b := w.body(ty.Types.Unit, ty.NewMutRef(s.rect), i64)
		bb := b.bb()
		k := b.aggTmp(bb, i32, aggCast(mir.CastIntToInt, cp(b.arg(1)), i32))
		b.assign(bb, pl(b.arg(0), deref, fld(0, i32)), binop(mir.BinMul, cp(b.arg(0), deref, fld(0, i32)), cp(k)))
		b.assign(bb, pl(b.arg(0), deref, fld(1, i32)), binop(mir.BinMul, cp(b.arg(0), deref, fld(1, i32)), cp(k)))
		b.ret(bb)
		w.define(rectScale, b.finish(rectScale))
	}
	d.impl(s.area, s.sq, ty.Instance{Def: ty.Item(sqArea)})
	d.impl(s.scale, s.sq, ty.Instance{Def: ty.Item(sqScale)})
	d.impl(s.area, s.rect, ty.Instance{Def: ty.Item(rectArea)})
	d.impl(s.scale, s.rect, ty.Instance{Def: ty.Item(rectScale)})
	d.vtable(s.sq, s.dynShape, dynNull, 8, 8, d.fnEntry(sqArea), d.fnEntry(sqScale))
	d.vtable(s.rect, s.dynShape, dynNull, 8, 4, d.fnEntry(rectArea), d.fnEntry(rectScale))
	return s
}

// TestDynVirtualCall: `&Sq`/`&Rect` unsized to `&dyn Shape`, a slice of
// `&dyn Shape` summed with virtual calls of `area`, `&mut dyn Shape`
// virtual calls of `scale`, and the static call on the concrete type.
func TestDynVirtualCall(t *testing.T) {
	s := newShapeWorld(t)
	w, d := s.w, s.d
	i32, i64, u := ty.Types.I32, ty.Types.I64, ty.Types.Usize
	refDyn := ty.NewImmRef(s.dynShape)
	sl := ty.NewSlice(refDyn)
	// fn total(v: &[&dyn Shape]) -> i64
	total := w.fnDecl("total", ty.AbiRust, i64, ty.NewImmRef(sl))
	{
		b := w.body(i64, ty.NewImmRef(sl))
		bb0, head, body, done := b.bb(), b.bb(), b.bb(), b.bb()
		acc := b.aggTmp(bb0, i64, use_(ci(i64, 0)))
		i := b.aggTmp(bb0, u, use_(aggUsize(0)))
		n := b.aggTmp(bb0, u, &mir.UnaryOp{Op: mir.UnPtrMetadata, Operand: cp(b.arg(0))})
		b.gotoBB(bb0, head)
		c := b.aggTmp(head, ty.Types.Bool, binop(mir.BinLt, cp(i), cp(n)))
		b.term(head, mir.NewIf(mv(c), body, done))
		e := b.aggTmp(body, refDyn, use_(cp(b.arg(0), deref, mir.IndexElem(i))))
		a := b.tmp(i64)
		next := b.bb()
		b.call(body, d.methodOp(s.area, s.dynShape), pl(a), next, mv(e))
		b.assign(next, pl(acc), binop(mir.BinAdd, cp(acc), cp(a)))
		b.assign(next, pl(i), binop(mir.BinAdd, cp(i), aggUsize(1)))
		b.gotoBB(next, head)
		b.assign(done, pl(0), use_(cp(acc)))
		b.ret(done)
		w.define(total, b.finish(total))
	}
	main := w.cMain()
	{
		b := w.body(i32)
		bb := b.bb()
		sq := b.aggTmp(bb, s.sq, aggAdt(s.sq, 0, ci(i64, 3)))
		rc := b.aggTmp(bb, s.rect, aggAdt(s.rect, 0, ci(i32, 4), ci(i32, 5)))
		r1 := b.aggTmp(bb, ty.NewImmRef(s.sq), aggRef(pl(sq)))
		r2 := b.aggTmp(bb, ty.NewImmRef(s.rect), aggRef(pl(rc)))
		d1 := b.aggTmp(bb, refDyn, aggUnsize(mv(r1), refDyn))
		d2 := b.aggTmp(bb, refDyn, aggUnsize(mv(r2), refDyn))
		arr := ty.NewArrayUsize(refDyn, 3)
		a := b.aggTmp(bb, arr, aggArr(refDyn, cp(d1), cp(d2), cp(d1)))
		ra := b.aggTmp(bb, ty.NewImmRef(arr), aggRef(pl(a)))
		sv := b.aggTmp(bb, ty.NewImmRef(sl), aggUnsize(mv(ra), ty.NewImmRef(sl)))
		t1 := b.tmp(i64)
		bb1 := b.bb()
		b.call(bb, w.fnOp(total), pl(t1), bb1, mv(sv))
		// Scale both through &mut dyn Shape.
		cur := bb1
		for i, x := range []mir.Local{sq, rc} {
			var rm mir.Local
			if i == 0 {
				rm = b.aggTmp(cur, ty.NewMutRef(s.sq), aggRefMut(pl(x)))
			} else {
				rm = b.aggTmp(cur, ty.NewMutRef(s.rect), aggRefMut(pl(x)))
			}
			dm := b.aggTmp(cur, ty.NewMutRef(s.dynShape), aggUnsize(mv(rm), ty.NewMutRef(s.dynShape)))
			next := b.bb()
			b.call(cur, d.methodOp(s.scale, s.dynShape), pl(b.tmp(ty.Types.Unit)), next, mv(dm), ci(i64, int64(2+i)))
			cur = next
		}
		// Static call: <Sq as Shape>::area(&sq).
		r3 := b.aggTmp(cur, ty.NewImmRef(s.sq), aggRef(pl(sq)))
		st := b.tmp(i64)
		bb2 := b.bb()
		b.call(cur, d.methodOp(s.area, s.sq), pl(st), bb2, mv(r3))
		r4 := b.aggTmp(bb2, ty.NewImmRef(s.rect), aggRef(pl(rc)))
		d4 := b.aggTmp(bb2, refDyn, aggUnsize(mv(r4), refDyn))
		r5 := b.aggTmp(bb2, ty.NewImmRef(s.sq), aggRef(pl(sq)))
		d5 := b.aggTmp(bb2, refDyn, aggUnsize(mv(r5), refDyn))
		a2 := b.aggTmp(bb2, ty.NewArrayUsize(refDyn, 2), aggArr(refDyn, cp(d4), cp(d5)))
		ra2 := b.aggTmp(bb2, ty.NewImmRef(ty.NewArrayUsize(refDyn, 2)), aggRef(pl(a2)))
		sv2 := b.aggTmp(bb2, ty.NewImmRef(sl), aggUnsize(mv(ra2), ty.NewImmRef(sl)))
		t2 := b.tmp(i64)
		bb3 := b.bb()
		b.call(bb2, w.fnOp(total), pl(t2), bb3, mv(sv2))
		pr := b.printer(s.printf, bb3)
		pr.printf("%ld %ld %ld\n", cp(t1), cp(st), cp(t2))
		pr.printf("%ld %d %d\n", cp(sq, fld(0, i64)), cp(rc, fld(0, i32)), cp(rc, fld(1, i32)))
		b.aggRetI32(pr.cur, 0)
		w.define(main, b.finish(main))
	}
	// 9 + 20 + 9; sq side 6, rect 12x15: 36 + 180.
	w.expect("38 36 216\n6 12 15\n", 0)
}

// TestDynBoxLikeCoerce: CoerceUnsized newtypes: `MyBox(*mut Sq)` to
// `MyBox(*mut dyn Shape)` (a pointer-pair operand), a nested newtype, and
// `Tagged { p: *const Sq, tag: i64 }` to its dyn version (in memory),
// then virtual calls through the coerced pointers.
func TestDynBoxLikeCoerce(t *testing.T) {
	s := newShapeWorld(t)
	w, d := s.w, s.d
	i32, i64 := ty.Types.I32, ty.Types.I64
	boxSq := w.structTy("MyBoxSq", ty.ReprOptions{}, ty.NewMutPtr(s.sq))
	boxDyn := w.structTy("MyBoxDyn", ty.ReprOptions{}, ty.NewMutPtr(s.dynShape))
	outSq := w.structTy("OuterSq", ty.ReprOptions{}, boxSq)
	outDyn := w.structTy("OuterDyn", ty.ReprOptions{}, boxDyn)
	tagRect := w.structTy("TaggedRect", ty.ReprOptions{}, ty.NewImmPtr(s.rect), i64)
	tagDyn := w.structTy("TaggedDyn", ty.ReprOptions{}, ty.NewImmPtr(s.dynShape), i64)
	refDyn := ty.NewImmRef(s.dynShape)
	// fn area_of(b: MyBoxDyn) -> i64 { (*b.0).area() }
	areaOf := w.fnDecl("area_of", ty.AbiRust, i64, boxDyn)
	{
		b := w.body(i64, boxDyn)
		bb, bb1 := b.bb(), b.bb()
		r := b.aggTmp(bb, refDyn, aggRef(pl(b.arg(0), fld(0, ty.NewMutPtr(s.dynShape)), deref)))
		b.call(bb, d.methodOp(s.area, s.dynShape), pl(0), bb1, mv(r))
		b.ret(bb1)
		w.define(areaOf, b.finish(areaOf))
	}
	// fn tagged(t: TaggedDyn) -> i64 { (*t.0).area() * 1000 + t.1 }
	tagged := w.fnDecl("tagged", ty.AbiRust, i64, tagDyn)
	{
		b := w.body(i64, tagDyn)
		bb, bb1 := b.bb(), b.bb()
		r := b.aggTmp(bb, refDyn, aggRef(pl(b.arg(0), fld(0, ty.NewImmPtr(s.dynShape)), deref)))
		a := b.tmp(i64)
		b.call(bb, d.methodOp(s.area, s.dynShape), pl(a), bb1, mv(r))
		m := b.aggTmp(bb1, i64, binop(mir.BinMul, cp(a), ci(i64, 1000)))
		b.assign(bb1, pl(0), binop(mir.BinAdd, cp(m), cp(b.arg(0), fld(1, i64))))
		b.ret(bb1)
		w.define(tagged, b.finish(tagged))
	}
	main := w.cMain()
	{
		b := w.body(i32)
		bb := b.bb()
		sq := b.aggTmp(bb, s.sq, aggAdt(s.sq, 0, ci(i64, 7)))
		rc := b.aggTmp(bb, s.rect, aggAdt(s.rect, 0, ci(i32, 2), ci(i32, 9)))
		p := b.aggTmp(bb, ty.NewMutPtr(s.sq), aggRaw(pl(sq), ty.Mut))
		bs := b.aggTmp(bb, boxSq, aggAdt(boxSq, 0, cp(p)))
		bd := b.aggTmp(bb, boxDyn, aggUnsize(mv(bs), boxDyn))
		os := b.aggTmp(bb, outSq, aggAdt(outSq, 0, aggOp(b, bb, boxSq, cp(p))))
		od := b.aggTmp(bb, outDyn, aggUnsize(mv(os), outDyn))
		pr := b.aggTmp(bb, ty.NewImmPtr(s.rect), aggRaw(pl(rc), ty.Immut))
		tr := b.aggTmp(bb, tagRect, aggAdt(tagRect, 0, cp(pr), ci(i64, 42)))
		td := b.aggTmp(bb, tagDyn, aggUnsize(mv(tr), tagDyn))
		r1, r2, r3 := b.tmp(i64), b.tmp(i64), b.tmp(i64)
		bb1, bb2, bb3 := b.bb(), b.bb(), b.bb()
		b.call(bb, w.fnOp(areaOf), pl(r1), bb1, mv(bd))
		b.call(bb1, w.fnOp(areaOf), pl(r2), bb2, mv(od, fld(0, boxDyn)))
		b.call(bb2, w.fnOp(tagged), pl(r3), bb3, mv(td))
		prn := b.printer(s.printf, bb3)
		prn.printf("%ld %ld %ld\n", cp(r1), cp(r2), cp(r3))
		b.aggRetI32(prn.cur, 0)
		w.define(main, b.finish(main))
	}
	w.expect("49 49 18042\n", 0)
}

// aggOp builds an ADT value of type t from ops into a fresh temporary
// and returns it as a move operand.
func aggOp(b *bodyB, bb mir.BasicBlock, t *ty.Ty, ops ...mir.Operand) mir.Operand {
	return mv(b.aggTmp(bb, t, aggAdt(t, 0, ops...)))
}

// TestDynUpcast: `trait Sub: A + B`; `&dyn Sub` upcast to `&dyn A` (the
// same vtable) and to `&dyn B` (through Sub's vtable pointer slot), with
// virtual calls on each.
func TestDynUpcast(t *testing.T) {
	w, d := dynWorld(t)
	printf := w.printfDecl()
	i32, i64 := ty.Types.I32, ty.Types.I64
	ta, tb := d.trait("A"), d.trait("B")
	tsub := d.trait("Sub", ta, tb)
	ma := d.method(ta, "a", ty.AbiRust, 1, i64, ty.NewImmRef(dynSelf))
	mb := d.method(tb, "b", ty.AbiRust, 1, i64, ty.NewImmRef(dynSelf))
	ms := d.method(tsub, "s", ty.AbiRust, 1, i64, ty.NewImmRef(dynSelf))
	// Sub's vtable: [drop, size, align, a, b, vptr(B), s].
	d.slot(ma, tsub, 3)
	d.slot(mb, tsub, 4)
	d.slot(ms, tsub, 6)
	dynA, dynB, dynSub := d.dyn(ta), d.dyn(tb), d.dyn(tsub)
	d.upcast[[2]*ty.Ty{dynSub, dynB}] = middle.VtableSlot{Slot: 5, OK: true}
	d.upcast[[2]*ty.Ty{dynSub, dynA}] = middle.VtableSlot{}
	tt := w.structTy("T", ty.ReprOptions{}, i64)
	impl := func(name string, m base.DefId, op mir.BinOp, k int64) base.DefId {
		f := w.fnDecl(name, ty.AbiRust, i64, ty.NewImmRef(tt))
		b := w.body(i64, ty.NewImmRef(tt))
		bb := b.bb()
		b.assign(bb, pl(0), binop(op, cp(b.arg(0), deref, fld(0, i64)), ci(i64, k)))
		b.ret(bb)
		w.define(f, b.finish(f))
		d.impl(m, tt, ty.Instance{Def: ty.Item(f)})
		return f
	}
	fa := impl("T_a", ma, mir.BinAdd, 1)
	fb := impl("T_b", mb, mir.BinMul, 2)
	fs := impl("T_s", ms, mir.BinMul, 100)
	vtB := d.vtable(tt, dynB, dynNull, 8, 8, d.fnEntry(fb))
	d.vtable(tt, dynA, dynNull, 8, 8, d.fnEntry(fa))
	d.vtable(tt, dynSub, dynNull, 8, 8, d.fnEntry(fa), d.fnEntry(fb), dynAt(vtB), d.fnEntry(fs))
	main := w.cMain()
	{
		b := w.body(i32)
		bb := b.bb()
		x := b.aggTmp(bb, tt, aggAdt(tt, 0, ci(i64, 21)))
		r := b.aggTmp(bb, ty.NewImmRef(tt), aggRef(pl(x)))
		sub := b.aggTmp(bb, ty.NewImmRef(dynSub), aggUnsize(mv(r), ty.NewImmRef(dynSub)))
		ua := b.aggTmp(bb, ty.NewImmRef(dynA), aggUnsize(cp(sub), ty.NewImmRef(dynA)))
		ub := b.aggTmp(bb, ty.NewImmRef(dynB), aggUnsize(cp(sub), ty.NewImmRef(dynB)))
		vs := []mir.Local{b.tmp(i64), b.tmp(i64), b.tmp(i64), b.tmp(i64), b.tmp(i64)}
		calls := []struct {
			m    base.DefId
			dyn  *ty.Ty
			recv mir.Local
		}{{ma, dynSub, sub}, {mb, dynSub, sub}, {ms, dynSub, sub}, {ma, dynA, ua}, {mb, dynB, ub}}
		cur := bb
		for i, c := range calls {
			next := b.bb()
			b.call(cur, d.methodOp(c.m, c.dyn), pl(vs[i]), next, cp(c.recv))
			cur = next
		}
		pr := b.printer(printf, cur)
		pr.printf("%ld %ld %ld %ld %ld\n", cp(vs[0]), cp(vs[1]), cp(vs[2]), cp(vs[3]), cp(vs[4]))
		b.aggRetI32(pr.cur, 0)
		w.define(main, b.finish(main))
	}
	w.expect("22 42 2100 22 42\n", 0)
}

// TestDynClosureEnv: closures as environment structs: an Fn closure
// capturing an i32 by value and an i64 by reference, an FnMut closure
// capturing `&mut i64`, called through `Fn::call` / `FnMut::call_mut`
// with tupled arguments ("rust-call" untupling at the call site).
func TestDynClosureEnv(t *testing.T) {
	w, d := dynWorld(t)
	printf := w.printfDecl()
	i32, i64 := ty.Types.I32, ty.Types.I64
	fnTr, fnMutTr := d.trait("Fn"), d.trait("FnMut")
	call := d.method(fnTr, "call", ty.AbiRustCall, 2, i64, ty.NewImmRef(dynSelf), ty.NewParam(1, "Args"))
	callMut := d.method(fnMutTr, "call_mut", ty.AbiRustCall, 2, ty.Types.Unit, ty.NewMutRef(dynSelf), ty.NewParam(1, "Args"))
	refI64, mutI64 := ty.NewImmRef(i64), ty.NewMutRef(i64)
	// |x: i32| (x * k) as i64 + *r
	c1 := d.closure("c1", ty.ClosureFn, []*ty.Ty{i32}, i64, []*ty.Ty{i32, refI64}, func(b *bodyB) {
		bb := b.bb()
		m := b.aggTmp(bb, i32, binop(mir.BinMul, cp(b.arg(1)), cp(b.arg(0), deref, fld(0, i32))))
		m64 := b.aggTmp(bb, i64, aggCast(mir.CastIntToInt, cp(m), i64))
		b.assign(bb, pl(0), binop(mir.BinAdd, cp(m64), cp(b.arg(0), deref, fld(1, refI64), deref)))
		b.ret(bb)
	})
	// |a: i64, b: i64| *acc += a * b
	c2 := d.closure("c2", ty.ClosureFnMut, []*ty.Ty{i64, i64}, ty.Types.Unit, []*ty.Ty{mutI64}, func(b *bodyB) {
		bb := b.bb()
		m := b.aggTmp(bb, i64, binop(mir.BinMul, cp(b.arg(1)), cp(b.arg(2))))
		acc := pl(b.arg(0), deref, fld(0, mutI64), deref)
		b.assign(bb, acc, binop(mir.BinAdd, mir.CopyOf(acc), cp(m)))
		b.ret(bb)
	})
	t1, t2 := ty.NewTup(i32), ty.NewTup(i64, i64)
	d.impl(call, c1, ty.NewInstance(c1.DefId(), c1.Args()))
	d.impl(callMut, c2, ty.NewInstance(c2.DefId(), c2.Args()))
	main := w.cMain()
	{
		b := w.body(i32)
		bb := b.bb()
		v := b.aggTmp(bb, i64, use_(ci(i64, 100)))
		rv := b.aggTmp(bb, refI64, aggRef(pl(v)))
		k1 := b.aggTmp(bb, c1, closureAgg(c1, ci(i32, 3), cp(rv)))
		acc := b.aggTmp(bb, i64, use_(ci(i64, 1)))
		ra := b.aggTmp(bb, mutI64, aggRefMut(pl(acc)))
		k2 := b.aggTmp(bb, c2, closureAgg(c2, mv(ra)))
		r1 := b.tmp(i64)
		rk1 := b.aggTmp(bb, ty.NewImmRef(c1), aggRef(pl(k1)))
		a1 := b.aggTmp(bb, t1, aggTup(ci(i32, 5)))
		bb1, bb2, bb3 := b.bb(), b.bb(), b.bb()
		b.call(bb, d.methodOp(call, c1, t1), pl(r1), bb1, mv(rk1), mv(a1))
		for i, blk := range []mir.BasicBlock{bb1, bb2} {
			rk := b.aggTmp(blk, ty.NewMutRef(c2), aggRefMut(pl(k2)))
			args := b.aggTmp(blk, t2, aggTup(ci(i64, int64(6-4*i)), ci(i64, int64(7-4*i))))
			b.call(blk, d.methodOp(callMut, c2, t2), pl(b.tmp(ty.Types.Unit)), []mir.BasicBlock{bb2, bb3}[i], mv(rk), mv(args))
		}
		pr := b.printer(printf, bb3)
		pr.printf("%ld %ld %ld\n", cp(r1), cp(acc), cp(v))
		b.aggRetI32(pr.cur, 0)
		w.define(main, b.finish(main))
	}
	// 5*3 + 100; acc = 1 + 6*7 + 2*3.
	w.expect("115 49 100\n", 0)
}

// TestDynClosureFnPointer: a non-capturing closure coerced to `fn(i32) ->
// i32` (ClosureFnPointer: its FnOnce shim, whose "rust-call" body spreads
// the tuple argument and calls the closure through `Fn::call`), and a fn
// item reified to the same pointer type, both called indirectly.
func TestDynClosureFnPointer(t *testing.T) {
	w, d := dynWorld(t)
	printf := w.printfDecl()
	i32 := ty.Types.I32
	fnTr, fnOnceTr := d.trait("Fn"), d.trait("FnOnce")
	w.setLang(middle.LangItemFnOnce, fnOnceTr)
	call := d.method(fnTr, "call", ty.AbiRustCall, 2, i32, ty.NewImmRef(dynSelf), ty.NewParam(1, "Args"))
	callOnce := d.method(fnOnceTr, "call_once", ty.AbiRustCall, 2, i32, dynSelf, ty.NewParam(1, "Args"))
	// |x: i32| x * x + 1
	c := d.closure("sq1", ty.ClosureFn, []*ty.Ty{i32}, i32, nil, func(b *bodyB) {
		bb := b.bb()
		m := b.aggTmp(bb, i32, binop(mir.BinMul, cp(b.arg(1)), cp(b.arg(1))))
		b.assign(bb, pl(0), binop(mir.BinAdd, cp(m), ci(i32, 1)))
		b.ret(bb)
	})
	d.impl(call, c, ty.NewInstance(c.DefId(), c.Args()))
	tup := ty.NewTup(i32)
	// <closure as FnOnce<(i32,)>>::call_once(self, args): Fn::call(&self, args).
	shim := w.tcx.FnOnceAdapterInstance(c.DefId(), c.Args())
	{
		b := w.body(i32, c, tup)
		b.spread = b.arg(1)
		bb, bb1 := b.bb(), b.bb()
		r := b.aggTmp(bb, ty.NewImmRef(c), aggRef(pl(b.arg(0))))
		b.call(bb, d.methodOp(call, c, tup), pl(0), bb1, mv(r), mv(b.arg(1)))
		b.ret(bb1)
		w.defineShim(shim, b.finish(callOnce))
	}
	fp := ty.NewFnPtr(ty.NewFnSig([]*ty.Ty{i32}, i32, false, ty.Safe, ty.AbiRust))
	// fn apply(f: fn(i32) -> i32, x: i32) -> i32 { f(f(x)) }
	apply := w.fnDecl("apply", ty.AbiRust, i32, fp, i32)
	{
		b := w.body(i32, fp, i32)
		bb, bb1, bb2 := b.bb(), b.bb(), b.bb()
		y := b.tmp(i32)
		b.call(bb, cp(b.arg(0)), pl(y), bb1, cp(b.arg(1)))
		b.call(bb1, cp(b.arg(0)), pl(0), bb2, cp(y))
		b.ret(bb2)
		w.define(apply, b.finish(apply))
	}
	// fn double(x: i32) -> i32 { x * 2 }
	double := w.fnDecl("double", ty.AbiRust, i32, i32)
	{
		b := w.body(i32, i32)
		bb := b.bb()
		b.assign(bb, pl(0), binop(mir.BinMul, cp(b.arg(0)), ci(i32, 2)))
		b.ret(bb)
		w.define(double, b.finish(double))
	}
	main := w.cMain()
	{
		b := w.body(i32)
		bb := b.bb()
		k := b.aggTmp(bb, c, closureAgg(c))
		f := b.aggTmp(bb, fp, aggCoerce(ty.ClosureFnPointer, mv(k), fp))
		g := b.aggTmp(bb, fp, aggCoerce(ty.ReifyFnPointer, w.fnOp(double), fp))
		r1, r2, r3 := b.tmp(i32), b.tmp(i32), b.tmp(i32)
		bb1, bb2, bb3 := b.bb(), b.bb(), b.bb()
		b.call(bb, cp(f), pl(r1), bb1, ci(i32, 7))
		b.call(bb1, w.fnOp(apply), pl(r2), bb2, cp(f), ci(i32, 2))
		b.call(bb2, w.fnOp(apply), pl(r3), bb3, cp(g), ci(i32, 3))
		pr := b.printer(printf, bb3)
		pr.printf("%d %d %d\n", cp(r1), cp(r2), cp(r3))
		b.aggRetI32(pr.cur, 0)
		w.define(main, b.finish(main))
	}
	w.expect("50 26 12\n", 0)
}

// TestDynRustCallSpread: "rust-call" functions whose last argument is a
// tuple spread into separate ABI arguments (scalars, a ZST, a struct in
// memory), called with tuple operands.
func TestDynRustCallSpread(t *testing.T) {
	w := aggWorld(t)
	printf := w.printfDecl()
	i32, i64, f64, u8 := ty.Types.I32, ty.Types.I64, ty.Types.F64, ty.Types.U8
	big := w.structTy("Big", ty.ReprOptions{}, i64, i64, i64, i64)
	t1 := ty.NewTup(i32, i64, f64)
	t2 := ty.NewTup(big, u8)
	t3 := ty.NewTup(i32, ty.Types.Unit, i32)
	// extern "rust-call" fn f(a: i64, t: (i32, i64, f64)) -> f64 { (a + t.0 as i64 + t.1) as f64 * t.2 }
	f := w.fnDecl("f", ty.AbiRustCall, f64, i64, t1)
	{
		b := w.body(f64, i64, t1)
		b.spread = b.arg(1)
		bb := b.bb()
		x := b.aggTmp(bb, i64, aggCast(mir.CastIntToInt, cp(b.arg(1), fld(0, i32)), i64))
		s := b.aggTmp(bb, i64, binop(mir.BinAdd, cp(b.arg(0)), cp(x)))
		s2 := b.aggTmp(bb, i64, binop(mir.BinAdd, cp(s), cp(b.arg(1), fld(1, i64))))
		sf := b.aggTmp(bb, f64, aggCast(mir.CastIntToFloat, cp(s2), f64))
		b.assign(bb, pl(0), binop(mir.BinMul, cp(sf), cp(b.arg(1), fld(2, f64))))
		b.ret(bb)
		w.define(f, b.finish(f))
	}
	// extern "rust-call" fn g(t: (Big, u8)) -> i64 { sum(t.0) * t.1 }
	g := w.fnDecl("g", ty.AbiRustCall, i64, t2)
	{
		b := w.body(i64, t2)
		b.spread = b.arg(0)
		bb := b.bb()
		bf := func(i int) mir.Operand { return cp(b.arg(0), fld(0, big), fld(i, i64)) }
		s := b.aggTmp(bb, i64, binop(mir.BinAdd, bf(0), bf(1)))
		s = b.aggTmp(bb, i64, binop(mir.BinAdd, cp(s), bf(2)))
		s = b.aggTmp(bb, i64, binop(mir.BinAdd, cp(s), bf(3)))
		k := b.aggTmp(bb, i64, aggCast(mir.CastIntToInt, cp(b.arg(0), fld(1, u8)), i64))
		b.assign(bb, pl(0), binop(mir.BinMul, cp(s), cp(k)))
		b.ret(bb)
		w.define(g, b.finish(g))
	}
	// extern "rust-call" fn h(t: (i32, (), i32)) -> i32 { t.0 * t.2 }
	h := w.fnDecl("h", ty.AbiRustCall, i32, t3)
	{
		b := w.body(i32, t3)
		b.spread = b.arg(0)
		bb := b.bb()
		b.assign(bb, pl(0), binop(mir.BinMul, cp(b.arg(0), fld(0, i32)), cp(b.arg(0), fld(2, i32))))
		b.ret(bb)
		w.define(h, b.finish(h))
	}
	main := w.cMain()
	{
		b := w.body(i32)
		bb := b.bb()
		a1 := b.aggTmp(bb, t1, aggTup(ci(i32, 2), ci(i64, 3), cf64(1.5)))
		bg := b.aggTmp(bb, big, aggAdt(big, 0, ci(i64, 1), ci(i64, 2), ci(i64, 3), ci(i64, 4)))
		a2 := b.aggTmp(bb, t2, aggTup(mv(bg), ci(u8, 5)))
		a3 := b.aggTmp(bb, t3, aggTup(ci(i32, 7), mir.ZeroSizedConstant(ty.Types.Unit, base.Span{}), ci(i32, 8)))
		r1, r2, r3 := b.tmp(f64), b.tmp(i64), b.tmp(i32)
		bb1, bb2, bb3 := b.bb(), b.bb(), b.bb()
		b.call(bb, w.fnOp(f), pl(r1), bb1, ci(i64, 10), mv(a1))
		b.call(bb1, w.fnOp(g), pl(r2), bb2, cp(a2))
		b.call(bb2, w.fnOp(h), pl(r3), bb3, mv(a3))
		pr := b.printer(printf, bb3)
		pr.printf("%g %ld %d\n", cp(r1), cp(r2), cp(r3))
		pr.printf("%ld\n", cp(a2, fld(0, big), fld(3, i64)))
		b.aggRetI32(pr.cur, 0)
		w.define(main, b.finish(main))
	}
	w.expect("22.5 50 56\n4\n", 0)
}
