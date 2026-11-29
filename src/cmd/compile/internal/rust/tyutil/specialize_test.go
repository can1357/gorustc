package tyutil

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
	"time"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/ty"
)

func (w *world) implNamed(trait string, self string) base.DefId {
	st := w.ty(self)
	for _, i := range w.impls {
		h := w.tcx.ImplTraitHeader(i)
		if w.tcx.ItemName(h.TraitRef.Def) == trait && h.TraitRef.SelfTy() == st {
			return i
		}
	}
	w.t.Fatalf("no impl %s for %s", trait, self)
	return base.NoDef
}

func (w *world) parentOf(impl base.DefId) base.DefId {
	p, ok := w.tcx.ImplParent(impl)
	if !ok {
		return base.NoDef
	}
	return p
}

func TestSpecializationGraph(t *testing.T) {
	w := newWorld(t,
		crateSrc{"lib", `
trait Ext { fn e(&self); }
impl<T> Ext for T { fn e(&self) {} }
struct L;
`},
		crateSrc{"app", instanceSrc})
	tcx := w.tcx
	spec := w.def("Spec")
	var blanket, gT, gU8, u8i base.DefId
	for _, i := range tcx.AllImpls(spec) {
		st := tcx.ImplTraitHeader(i).TraitRef.SelfTy()
		switch {
		case st.Kind() == ty.Param:
			blanket = i
		case st == ty.Types.U8:
			u8i = i
		case st.Kind() == ty.Adt && st.Args().TypeAt(0).Kind() == ty.Param:
			gT = i
		default:
			gU8 = i
		}
	}
	for _, c := range []struct {
		impl, parent base.DefId
	}{
		{blanket, base.NoDef}, {u8i, blanket}, {gT, blanket}, {gU8, gT},
	} {
		if got := w.parentOf(c.impl); got != c.parent {
			t.Errorf("parent(%s) = %v, want %v", tcx.DefPathDebugStr(c.impl), got, c.parent)
		}
	}
	g := tcx.SpecializationGraphOf(spec)
	if g.Parent(blanket) != spec || g.Parent(gU8) != gT {
		t.Error("graph parents")
	}
	if ch := g.Children(spec); len(ch.BlanketImpls) != 1 || !ch.IsEmpty() && len(ch.NonBlanket) != 0 {
		t.Errorf("children of trait: %+v", ch)
	}
	if ch := g.Children(blanket); len(ch.NonBlanket) != 2 {
		t.Errorf("children of blanket: %+v", ch)
	}
	// Ancestors and leaf definitions.
	ld := tcx.AssocDef(gU8, w.item(spec, "f"))
	if ld.DefiningNode.Def != gT || ld.IsFinal() == false {
		t.Errorf("AssocDef(G<u8>, f) = %+v", ld)
	}
	ld = tcx.AssocDef(gT, w.item(spec, "g"))
	if ld.DefiningNode.Def != gT || ld.IsFinal() {
		t.Errorf("AssocDef(G<T>, g) = %+v", ld)
	}
	// u8's impl does not mention g: the blanket's default is inherited and
	// finalized by the u8 impl.
	ld = tcx.AssocDef(u8i, w.item(spec, "g"))
	if ld.DefiningNode.Def != blanket || !ld.IsFinal() || ld.FinalizingNode.Def != u8i {
		t.Errorf("AssocDef(u8, g) = %+v", ld)
	}
	ld = tcx.AssocDef(gU8, w.item(spec, "g"))
	if ld.DefiningNode.Def != gU8 || !ld.IsFinal() {
		t.Errorf("AssocDef(G<u8>, g) = %+v", ld)
	}
	// Impls in crates without the feature never specialize.
	ext := w.def("Ext")
	for _, i := range tcx.AllImpls(ext) {
		if p, ok := tcx.ImplParent(i); ok {
			t.Errorf("impl %v of Ext has parent %v", i, p)
		}
	}
	if tcx.Specializes(u8i, gT) || !tcx.Specializes(gU8, blanket) {
		t.Error("Specializes")
	}
}

// randPattern generates a random self type pattern over params P0..Pn.
func randPattern(r *rand.Rand, depth int, params *[]string) string {
	k := r.IntN(8)
	if depth == 0 && k >= 5 {
		k = r.IntN(5)
	}
	switch k {
	case 0, 1:
		if len(*params) > 0 && r.IntN(3) == 0 {
			return (*params)[r.IntN(len(*params))]
		}
		p := fmt.Sprintf("P%d", len(*params))
		*params = append(*params, p)
		return p
	case 2:
		return "u8"
	case 3:
		return "u16"
	case 4:
		return "A"
	case 5:
		return "W<" + randPattern(r, depth-1, params) + ">"
	case 6:
		return "(" + randPattern(r, depth-1, params) + ", " + randPattern(r, depth-1, params) + ")"
	}
	return "&" + randPattern(r, depth-1, params)
}

// canonical renames parameters in order of first occurrence.
func canonical(s string, params []string) string {
	for i := len(params) - 1; i >= 0; i-- {
		s = strings.ReplaceAll(s, params[i], fmt.Sprintf("Q%d", i))
	}
	return s
}

// TestSpecializationGraphMatchesReference compares impl_parent with a
// naive quadratic reference on random impl sets: the parent must be the
// most specific impl among all impls the impl specializes.
func TestSpecializationGraphMatchesReference(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	for round := range 40 {
		var b strings.Builder
		b.WriteString("#![feature(specialization)]\nstruct A;\nstruct W<T> { t: T }\ntrait Tr<X> { fn f(&self); }\n")
		seen := map[string]bool{}
		for range 4 + r.IntN(10) {
			var ps []string
			pat := randPattern(r, 2, &ps)
			arg := []string{"u8", "u16"}[r.IntN(2)]
			if len(ps) > 0 && r.IntN(4) == 0 {
				arg = ps[0]
			}
			key := canonical(pat+"|"+arg, ps)
			if seen[key] {
				continue
			}
			seen[key] = true
			fmt.Fprintf(&b, "impl<%s> Tr<%s> for %s { default fn f(&self) {} }\n", strings.Join(ps, ", "), arg, pat)
		}
		src := b.String()
		w := newWorld(t, crateSrc{"app", src})
		tcx := w.tcx
		impls := tcx.AllImpls(w.def("Tr"))
		for _, x := range impls {
			var s []base.DefId
			for _, y := range impls {
				if y != x && tcx.Specializes(x, y) {
					s = append(s, y)
				}
			}
			var minimal []base.DefId
			for _, y := range s {
				min := true
				for _, z := range s {
					if z != y && tcx.Specializes(z, y) && !tcx.Specializes(y, z) {
						min = false
					}
				}
				if min {
					minimal = append(minimal, y)
				}
			}
			got := w.parentOf(x)
			switch {
			case len(s) == 0:
				if got.IsValid() {
					t.Errorf("round %d: %s has parent %v but specializes nothing\n%s", round, tcx.DefPathDebugStr(x), got, src)
				}
			case len(minimal) == 1:
				if got != minimal[0] {
					t.Errorf("round %d: parent(%s) = %v, reference %v\n%s", round, tcx.DefPathDebugStr(x), got, minimal[0], src)
				}
			default:
				ok := false
				for _, m := range minimal {
					ok = ok || got == m
				}
				if !ok {
					t.Errorf("round %d: parent(%s) = %v, not among minimal %v\n%s", round, tcx.DefPathDebugStr(x), got, minimal, src)
				}
			}
		}
	}
}

// scaleSrc returns a library crate with specialization (structs, blanket
// impls and specializations) and an application crate with many plain
// impls of the same trait, n impls in total.
func scaleSrc(n int) (lib, app string) {
	var l, a strings.Builder
	l.WriteString("#![feature(min_specialization)]\ntrait Tr<X> { fn f(&self); }\nstruct W<T> { t: T }\n")
	nlib := n / 5
	for i := range nlib / 4 {
		fmt.Fprintf(&l, "struct L%d;\nimpl Tr<u8> for L%d { fn f(&self) {} }\nimpl Tr<u16> for L%d { fn f(&self) {} }\nimpl Tr<u8> for W<L%d> { fn f(&self) {} }\nimpl Tr<u16> for &L%d { fn f(&self) {} }\n", i, i, i, i, i)
	}
	l.WriteString("impl<T> Tr<u32> for T { default fn f(&self) {} }\nimpl<T> Tr<u8> for W<T> { default fn f(&self) {} }\nimpl Tr<u32> for u8 { fn f(&self) {} }\n")
	for i := range n - nlib {
		fmt.Fprintf(&a, "struct A%d;\nimpl Tr<u8> for A%d { fn f(&self) {} }\n", i, i)
	}
	return l.String(), a.String()
}

// TestSpecializationGraphScale builds the graph of a trait with 5000
// impls and checks it takes well under a second.
func TestSpecializationGraphScale(t *testing.T) {
	lib, app := scaleSrc(5000)
	w := newWorld(t, crateSrc{"lib", lib}, crateSrc{"app", app})
	tr := w.def("Tr")
	start := time.Now()
	g := w.tcx.SpecializationGraphOf(tr)
	d := time.Since(start)
	n := len(w.tcx.AllImpls(tr))
	if n < 5000 {
		t.Fatalf("only %d impls", n)
	}
	limit := 500 * time.Millisecond
	if raceEnabled {
		limit *= 10
	}
	t.Logf("specialization graph of %d impls built in %v", n, d)
	if d > limit {
		t.Errorf("graph of %d impls took %v", n, d)
	}
	var wT base.DefId
	for _, i := range w.tcx.AllImpls(tr) {
		if st := w.tcx.ImplTraitHeader(i).TraitRef.SelfTy(); st.Kind() == ty.Adt && st.Args().Len() == 1 && st.Args().TypeAt(0).Kind() == ty.Param {
			wT = i
		}
	}
	if g.Parent(w.implNamed("Tr", "W<L0>")) != wT || g.Parent(w.implNamed("Tr", "u8")) == tr {
		t.Error("W<L0> should specialize W<T>, u8 the blanket impl")
	}
}

func BenchmarkSpecializationGraph(b *testing.B) {
	lib, app := scaleSrc(5000)
	for b.Loop() {
		b.StopTimer()
		w := newWorld(b, crateSrc{"lib", lib}, crateSrc{"app", app})
		b.StartTimer()
		w.tcx.SpecializationGraphOf(w.def("Tr"))
	}
}
