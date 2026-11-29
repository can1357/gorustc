package tyutil

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/ty"
)

// Vtable layout (rustc_trait_selection/src/traits/vtable.rs).

func init() {
	providers = append(providers, func() {
		middle.OwnExistentialVtableEntriesQuery.Provide(ownExistentialVtableEntries)
		middle.VtableEntriesQuery.Provide(vtableEntries)
		middle.FirstMethodVtableSlotQuery.Provide(firstMethodVtableSlot)
		middle.SupertraitVtableSlotQuery.Provide(supertraitVtableSlot)
	})
}

// vtblSegment is a part of a vtable: the metadata header (dsa) or the own
// entries of one trait, followed by a pointer to that trait's vtable when
// emitVptr (rustc VtblSegment).
type vtblSegment struct {
	dsa      bool
	traitRef ty.TraitRef
	emitVptr bool
}

// prepareVtableSegments visits the segments of the vtable of trait ref tr
// in order until visit returns true; it reports whether visit stopped the
// walk (rustc prepare_vtable_segments).
//
// The layout: the vtable of the first direct supertrait (recursively) is a
// prefix, so upcasting to it is free; then, for every other supertrait not
// already included, its own entries and a pointer to its own vtable; then
// the trait's own entries. The traversal cuts the supertrait DAG into
// slices of nodes, each emitted after all its unvisited supertraits.
func prepareVtableSegments(tcx *middle.Ctxt, tr ty.TraitRef, visit func(vtblSegment) bool) bool {
	if visit(vtblSegment{dsa: true}) {
		return true
	}
	type frame struct {
		tr       ty.TraitRef
		emitVptr bool
		siblings []ty.TraitRef
		next     int
	}
	visited := map[*ty.Predicate]struct{}{tr.ToPredicate(): {}}
	insert := func(t ty.TraitRef) bool {
		p := t.ToPredicate()
		if _, ok := visited[p]; ok {
			return false
		}
		visited[p] = struct{}{}
		return true
	}
	emitVptrOnNewEntry := false
	stack := []frame{{tr: tr}}
outer:
	for {
		// Dive in: push unvisited first supertraits.
		for {
			top := stack[len(stack)-1].tr
			supers := directSupertraits(tcx, top)
			found := false
			for i, s := range supers {
				if insert(s) {
					stack = append(stack, frame{tr: s, emitVptr: emitVptrOnNewEntry, siblings: supers, next: i + 1})
					found = true
					break
				}
			}
			if !found {
				break
			}
		}
		// Emit the innermost entry, move to its next sibling if any.
		for len(stack) > 0 {
			f := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			// Supertraits without methods need no vptr unless their own
			// supertraits have methods.
			hasEntries := false
			for _, d := range tcx.SupertraitDefIds(f.tr.Def) {
				if tcx.CountOwnVtableEntries(d) > 0 {
					hasEntries = true
					break
				}
			}
			if visit(vtblSegment{traitRef: f.tr, emitVptr: f.emitVptr && hasEntries}) {
				return true
			}
			emitVptrOnNewEntry = emitVptrOnNewEntry || hasEntries
			for f.next < len(f.siblings) {
				s := f.siblings[f.next]
				f.next++
				if insert(s) {
					stack = append(stack, frame{tr: s, emitVptr: emitVptrOnNewEntry, siblings: f.siblings, next: f.next})
					continue outer
				}
			}
		}
		return false
	}
}

// directSupertraits returns the direct `Self: Trait` supertraits of tr,
// instantiated and normalized.
func directSupertraits(tcx *middle.Ctxt, tr ty.TraitRef) []ty.TraitRef {
	var out []ty.TraitRef
	for _, sp := range tcx.ExplicitSuperPredicatesOf(tr.Def) {
		p := ty.Instantiate(sp.Pred, tr.Args)
		if t, ok := p.AsTrait(); ok {
			out = append(out, middle.NormalizeErasingRegionsOf(tcx, ty.FullyMonomorphized, t.TraitRef))
		}
	}
	return out
}

// ownExistentialVtableEntries lists the methods of trait that get a
// vtable slot: non-final, vtable-safe methods in definition order (rustc
// own_existential_vtable_entries).
func ownExistentialVtableEntries(tcx *middle.Ctxt, trait base.DefId) []base.DefId {
	var out []base.DefId
	for _, it := range tcx.AssociatedItems(trait).InDefinitionOrder() {
		if !it.IsFn() || tcx.Defaultness(it.Def).IsFinal() || !tcx.IsVtableSafeMethod(it.Def) {
			continue
		}
		out = append(out, it.Def)
	}
	return out
}

// vtableEntries computes the vtable of monomorphic trait ref tr (rustc
// vtable_entries).
func vtableEntries(tcx *middle.Ctxt, tr ty.TraitRef) []middle.VtblEntry {
	if tr.Flags()&(ty.HasInfer|ty.HasParam) != 0 {
		base.Bugf("tyutil: vtable_entries of non-monomorphic %s", ty.PrintTraitRef(tcx, tr))
	}
	var entries []middle.VtblEntry
	prepareVtableSegments(tcx, tr, func(seg vtblSegment) bool {
		if seg.dsa {
			entries = append(entries, middle.CommonVtableEntries()...)
			return false
		}
		for _, def := range tcx.OwnExistentialVtableEntries(seg.traitRef.Def) {
			args := ty.ArgsForItem(tcx, def, func(p *ty.GenericParamDef, _ []ty.GenericArg) ty.GenericArg {
				return seg.traitRef.Args.At(int(p.Index))
			})
			args = middle.NormalizeErasingRegionsOf(tcx, ty.FullyMonomorphized, args)
			// The method may rely on where clauses that do not hold for
			// these arguments; it can then never be called.
			if tcx.InstantiateAndCheckImpossibleClauses(def, args) {
				entries = append(entries, middle.VtblEntry{Kind: middle.VtblVacant})
				continue
			}
			inst := tcx.ExpectResolveInstanceForVtable(ty.FullyMonomorphized, def, args, base.Span{})
			entries = append(entries, middle.VtblEntry{Kind: middle.VtblMethod, Instance: inst})
		}
		if seg.emitVptr {
			entries = append(entries, middle.VtblEntry{Kind: middle.VtblTraitVPtr, TraitRef: seg.traitRef})
		}
		return false
	})
	return entries
}

// sourcePrincipal returns the principal of trait object type obj with obj
// as self type.
func sourcePrincipal(obj *ty.Ty) (ty.TraitRef, bool) {
	if obj.Kind() != ty.Dynamic {
		base.Bugf("tyutil: expected a trait object, found %v", obj)
	}
	p, ok := obj.Preds().Principal()
	if !ok {
		return ty.TraitRef{}, false
	}
	return p.WithSelfTy(obj), true
}

// firstMethodVtableSlot returns, for `dyn Sub: Super`, the slot of
// Super's first method in Sub's vtable (rustc first_method_vtable_slot).
func firstMethodVtableSlot(tcx *middle.Ctxt, key ty.TraitRef) int {
	src, ok := sourcePrincipal(key.SelfTy())
	if !ok {
		base.Bugf("tyutil: first_method_vtable_slot of trait object without principal: %v", key.SelfTy())
	}
	// A trait object that can never be constructed.
	if tcx.InstantiateAndCheckImpossibleClauses(src.Def, src.Args) {
		return 0
	}
	target := ty.ErasingSelf(key)
	off, found := 0, false
	prepareVtableSegments(tcx, src, func(seg vtblSegment) bool {
		if seg.dsa {
			off += middle.NumCommonVtableEntries
			return false
		}
		if ty.ErasingSelf(seg.traitRef) == target {
			found = true
			return true
		}
		off += tcx.CountOwnVtableEntries(seg.traitRef.Def)
		if seg.emitVptr {
			off++
		}
		return false
	})
	if !found {
		base.Bugf("tyutil: could not find the supertrait vtable slot for `%v` -> `%s`", key.SelfTy(), ty.PrintTraitRef(tcx, key))
	}
	return off
}

// supertraitVtableSlot returns the slot of the target trait object's
// vtable pointer in the source trait object's vtable (rustc
// supertrait_vtable_slot).
func supertraitVtableSlot(tcx *middle.Ctxt, key [2]*ty.Ty) middle.VtableSlot {
	source, target := key[0], key[1]
	if target.Kind() != ty.Dynamic {
		base.Bugf("tyutil: expected a trait object, found %v", target)
	}
	tp, ok := target.Preds().Principal()
	if !ok {
		return middle.VtableSlot{}
	}
	src, ok := sourcePrincipal(source)
	if !ok {
		base.Bugf("tyutil: upcast from trait object without principal %v", source)
	}
	if tcx.InstantiateAndCheckImpossibleClauses(src.Def, src.Args) {
		return middle.VtableSlot{}
	}
	var res middle.VtableSlot
	off, found := 0, false
	prepareVtableSegments(tcx, src, func(seg vtblSegment) bool {
		if seg.dsa {
			off += middle.NumCommonVtableEntries
			return false
		}
		off += tcx.CountOwnVtableEntries(seg.traitRef.Def)
		if ty.ErasingSelf(seg.traitRef) == tp {
			found = true
			if seg.emitVptr {
				res = middle.VtableSlot{Slot: off, OK: true}
			}
			return true
		}
		if seg.emitVptr {
			off++
		}
		return false
	})
	if !found {
		base.Bugf("tyutil: could not find the supertrait vtable slot for `%v` -> `%v`", source, target)
	}
	return res
}
