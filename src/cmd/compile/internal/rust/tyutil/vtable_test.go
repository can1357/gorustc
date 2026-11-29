package tyutil

import (
	"strings"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/ty"
)

// tyStr prints t the way rustc's diagnostics print local types.
func (w *world) tyStr(t *ty.Ty) string {
	args := func(as []ty.GenericArg) string {
		if len(as) == 0 {
			return ""
		}
		var ss []string
		for _, a := range as {
			if a.Ty() != nil {
				ss = append(ss, w.tyStr(a.Ty()))
			} else {
				ss = append(ss, a.Const().String())
			}
		}
		return "<" + strings.Join(ss, ", ") + ">"
	}
	switch t.Kind() {
	case ty.Adt:
		return w.tcx.ItemName(t.DefId()) + args(t.Args().Slice())
	case ty.Ref:
		return "&" + t.Mutbl().PrefixStr() + w.tyStr(t.Elem())
	case ty.Dynamic:
		p, _ := t.Preds().Principal()
		return "dyn " + w.tcx.ItemName(p.Def) + args(p.Args.Slice())
	case ty.Tuple:
		var ss []string
		for _, f := range t.TupleFields().Slice() {
			ss = append(ss, w.tyStr(f))
		}
		return "(" + strings.Join(ss, ", ") + ")"
	}
	return t.String()
}

func (w *world) traitRefStr(tr ty.TraitRef) string {
	s := "<" + w.tyStr(tr.SelfTy()) + " as " + w.tcx.ItemName(tr.Def)
	if tr.Args.Len() > 1 {
		var ss []string
		for _, a := range tr.Args.Slice()[1:] {
			ss = append(ss, w.tyStr(a.ExpectTy()))
		}
		s += "<" + strings.Join(ss, ", ") + ">"
	}
	return s + ">"
}

// instanceStr prints a trait method instance as rustc does in vtable dumps.
func (w *world) instanceStr(i ty.Instance) string {
	tcx := w.tcx
	def := i.DefId()
	p := tcx.Parent(def)
	var tr ty.TraitRef
	if tcx.DefKind(p) == base.DefTrait {
		tr = ty.TraitRefFromAssoc(tcx, p, i.Args)
	} else {
		h, _ := tcx.ImplTraitRef(p)
		tr = ty.Instantiate(h, i.Args.Prefix(tcx.GenericsOf(p).Count()))
	}
	s := w.traitRefStr(tr) + "::" + tcx.ItemName(def)
	switch i.Def.Tag {
	case ty.InstReifyShim:
		s += " - shim(reify)"
	case ty.InstVTableShim:
		s += " - shim(vtable)"
	case ty.InstVirtual:
		s += " - virtual#" + string(rune('0'+i.Def.Index))
	}
	return s
}

func (w *world) entryStr(e middle.VtblEntry) string {
	switch e.Kind {
	case middle.VtblMethod:
		return "Method(" + w.instanceStr(e.Instance) + ")"
	case middle.VtblTraitVPtr:
		return "TraitVPtr(" + w.traitRefStr(e.TraitRef) + ")"
	}
	return w.tcx.VtblEntryString(e)
}

// dumpedVtables returns the trait refs of the items marked
// `#[rustc_dump_vtable]` in the app crate, in source order.
func (w *world) dumpedVtables() []ty.TraitRef {
	var out []ty.TraitRef
	for _, it := range w.files[len(w.files)-1].items {
		if !hasRAttr(it.attrs, "rustc_dump_vtable") {
			continue
		}
		if it.kind == "alias" {
			obj := w.ty(it.name)
			p, _ := obj.Preds().Principal()
			out = append(out, p.WithSelfTy(obj))
			continue
		}
		for _, in := range w.info {
			if in.item == it && in.header != nil {
				out = append(out, in.header.TraitRef)
			}
		}
	}
	return out
}

// TestVtableEntriesAgainstRustc compares vtable layouts with the
// `#[rustc_dump_vtable]` output of the real rustc (testdata/vtables.out).
func TestVtableEntriesAgainstRustc(t *testing.T) {
	w := newWorld(t, crateSrc{"app", readTestdata(t, "vtables.rs")})
	blocks := strings.Split(strings.TrimSpace(readTestdata(t, "vtables.out")), "---")
	trs := w.dumpedVtables()
	if len(trs) != len(blocks)-1 || len(trs) < 15 {
		t.Fatalf("%d dumped items, %d expected blocks", len(trs), len(blocks)-1)
	}
	for i, tr := range trs {
		want := strings.Fields(strings.ReplaceAll(strings.TrimSpace(blocks[i]), " ", "\x00"))
		for j := range want {
			want[j] = strings.ReplaceAll(want[j], "\x00", " ")
		}
		var got []string
		for _, e := range w.tcx.VtableEntries(tr) {
			got = append(got, w.entryStr(e))
		}
		if strings.Join(got, "\n") != strings.Join(want, "\n") {
			t.Errorf("vtable of %s:\ngot:\n\t%s\nrustc:\n\t%s", w.traitRefStr(tr), strings.Join(got, "\n\t"), strings.Join(want, "\n\t"))
		}
	}
}

// TestVtableSlots checks first_method_vtable_slot and
// supertrait_vtable_slot against the dumped layouts, and that virtual
// calls resolve to the slots of vtable_entries.
func TestVtableSlots(t *testing.T) {
	w := newWorld(t, crateSrc{"app", readTestdata(t, "vtables.rs")})
	tcx := w.tcx
	for _, name := range []string{"D3", "O5", "H7", "B15", "D9", "D18"} {
		obj := w.ty("dyn " + name)
		p, _ := obj.Preds().Principal()
		entries := tcx.VtableEntries(p.WithSelfTy(obj))
		for _, s := range tcx.Supertraits(p.WithSelfTy(obj)) {
			// Every own method of s resolves to Virtual(slot) with the
			// entry at slot naming that method.
			first := tcx.FirstMethodVtableSlot(s)
			for off, m := range tcx.OwnExistentialVtableEntries(s.Def) {
				inst, ok := tcx.TryResolveInstance(ty.FullyMonomorphized, m, s.Args)
				if !ok || inst.Def.Tag != ty.InstVirtual || inst.Def.Index != first+off {
					t.Errorf("%s: resolve %s = %v (ok %v), want Virtual(%d)", name, tcx.ItemName(m), inst, ok, first+off)
					continue
				}
				e := entries[first+off]
				if e.Kind != middle.VtblMethod || e.Instance.DefId() != m {
					t.Errorf("%s: slot %d is %s, want method %s", name, first+off, w.entryStr(e), tcx.ItemName(m))
				}
			}
			// Upcasting slot: the TraitVPtr entry for s, if any.
			target := ty.NewDynamic(ty.NewExistentialPredicates(ty.ExTraitPred(ty.ErasingSelf(s))))
			slot, ok := tcx.SupertraitVtableSlot(obj, target)
			want := -1
			for k, e := range entries {
				if e.Kind == middle.VtblTraitVPtr && e.TraitRef == s {
					want = k
				}
			}
			if (want >= 0) != ok || ok && slot != want {
				t.Errorf("%s -> %s: supertrait slot %d %v, want %d", name, w.traitRefStr(s), slot, ok, want)
			}
		}
		if n := tcx.VtableMinEntries(p, true); n > len(entries) {
			t.Errorf("%s: min entries %d > %d", name, n, len(entries))
		}
	}
}
