package collect

import (
	"testing"
	"time"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/ty"
)

// implsSynthetic is a fake program with n impls spread over five crates,
// each depending on all earlier ones, with four traits and n/40 structs per
// crate. Per ten impls of a crate: six trait impls for local structs, one
// blanket trait impl, one trait impl for an integer type and two inherent
// impls (on primitives in the `#![rustc_coherence_is_core]` crate 0, on
// local structs elsewhere).
type implsSynthetic struct {
	p      *implsProg
	traits []base.DefId
	nImpls int
}

func newImplsSynthetic(n int) *implsSynthetic {
	const nCrates, traitsPerCrate = 5, 4
	var crates []implsCrate
	for c := range nCrates {
		ic := implsCrate{name: string(rune('a' + c))}
		for d := range c {
			ic.deps = append(ic.deps, d)
		}
		crates = append(crates, ic)
	}
	p := newImplsProg(crates...)
	p.setAttrs(middle.CrateRoot(0), "rustc_coherence_is_core")
	s := &implsSynthetic{p: p, nImpls: n}
	ints := implsSyntheticPrims
	param := ty.NewParam(0, "T")
	perCrate := n / nCrates
	nAdts := max(perCrate/(10*traitsPerCrate)*10, 1)
	for c := range nCrates {
		for range traitsPerCrate {
			s.traits = append(s.traits, p.trait(c, "Tr"))
		}
		visible := s.traits
		adts := make([]*ty.Ty, nAdts)
		for i := range adts {
			_, adts[i] = p.adt(c, "S")
		}
		for j := range perCrate {
			tr := visible[(j/10)%len(visible)]
			switch r := j % 10; {
			case r < 6:
				p.traitImpl(c, tr, adts[(j/10)%nAdts])
			case r == 6:
				p.traitImpl(c, tr, param)
			case r == 7:
				p.traitImpl(c, tr, ints[(j/10)%len(ints)])
			case c == 0:
				p.inherentImpl(c, ints[j%len(ints)], "")
			default:
				p.inherentImpl(c, adts[j%nAdts], "")
			}
		}
	}
	return s
}

// implsSyntheticPrims are the self types of the synthetic integer trait
// impls and primitive inherent impls.
var implsSyntheticPrims = []*ty.Ty{ty.Types.I8, ty.Types.I16, ty.Types.I32, ty.Types.I64, ty.Types.U8,
	ty.Types.U16, ty.Types.U32, ty.Types.U64, ty.Types.Isize, ty.Types.Usize, ty.Types.Bool, ty.Types.Char}

// index builds every impl index of the program and returns the number of
// impls indexed.
func (s *implsSynthetic) index() (total int) {
	tcx := s.p.tcx
	for _, tr := range s.traits {
		ti := tcx.TraitImplsOf(tr)
		total += len(ti.BlanketImpls)
		for _, g := range ti.NonBlanket {
			total += len(g.Impls)
		}
	}
	for _, c := range tcx.Crates() {
		for _, impls := range tcx.CrateInherentImpls(c).InherentImpls {
			total += len(impls)
		}
	}
	for _, t := range implsSyntheticPrims {
		st, _ := ty.SimplifyType(t, ty.TreatParamsAsRigid)
		total += len(tcx.IncoherentImpls(st))
	}
	return total
}

func BenchmarkIndex50kImpls(b *testing.B) {
	for b.Loop() {
		b.StopTimer()
		s := newImplsSynthetic(50000)
		b.StartTimer()
		if got := s.index(); got != s.nImpls {
			b.Fatalf("indexed %d impls, want %d", got, s.nImpls)
		}
	}
}

func TestIndexScalesLinearly(t *testing.T) {
	if testing.Short() {
		t.Skip("timing test")
	}
	measure := func(n int) time.Duration {
		best := time.Duration(1 << 62)
		for range 3 {
			s := newImplsSynthetic(n)
			start := time.Now()
			if got := s.index(); got != n {
				t.Fatalf("indexed %d impls, want %d", got, n)
			}
			best = min(best, time.Since(start))
		}
		return best
	}
	small, large := measure(10000), measure(50000)
	t.Logf("10k impls: %v, 50k impls: %v", small, large)
	// Linear work gives a ratio near 5, quadratic near 25.
	if ratio := float64(large) / float64(small); ratio > 12 {
		t.Errorf("indexing 50k impls took %v, 10k took %v: ratio %.1f is not linear", large, small, ratio)
	}
}
