package mirbuild

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/ty"
)

// Port of rustc_mir_build/src/builder/matches/util.rs.

// falseEdges ends from with a real edge to realTarget; rustc's FalseEdge
// to imaginaryTarget is borrowck-only, so both forms are a Goto here.
func (b *Builder) falseEdges(from, realTarget, imaginaryTarget mir.BasicBlock, si mir.SourceInfo) {
	if imaginaryTarget != realTarget {
		b.cfg.falseEdge(from, si, realTarget, imaginaryTarget)
	} else {
		b.cfg.goTo(from, si, realTarget)
	}
}

// fakeBorrowKind is rustc FakeBorrowKind, ordered Shallow < Deep.
type fakeBorrowKind uint8

const (
	fakeBorrowShallow fakeBorrowKind = iota
	fakeBorrowDeep
)

// fakeBorrowCollector computes the places rustc fake-borrows across match
// guards (rustc FakeBorrowCollector). Only their temporaries' locals are
// allocated; the borrows themselves are borrowck-only.
type fakeBorrowCollector struct {
	b             *Builder
	scrutineeBase placeBase
	places        []mir.Place
	kinds         []fakeBorrowKind
	index         map[mir.Place]int
}

// collectFakeBorrows allocates, in rustc's order, the fake-borrow
// temporaries of a match with guards so local numbering matches rustc.
func (b *Builder) collectFakeBorrows(candidates []*candidate, tempSpan base.Span, scrutineeBase placeBase) {
	anyGuard := false
	for _, c := range candidates {
		if c.hasGuard {
			anyGuard = true
			break
		}
	}
	if !anyGuard {
		return
	}
	col := fakeBorrowCollector{b: b, scrutineeBase: scrutineeBase, index: make(map[mir.Place]int)}
	for _, c := range candidates {
		col.visitBindingsAndPairs(c.extraData.bindings, c.matchPairs)
	}
	for _, p := range col.places {
		d := mir.NewLocalDecl(ty.NewImmRef(b.placeTy(p)), tempSpan)
		b.localDecls = append(b.localDecls, d)
	}
}

func (c *fakeBorrowCollector) lookup(p mir.Place) (fakeBorrowKind, bool) {
	i, ok := c.index[p]
	if !ok {
		return 0, false
	}
	return c.kinds[i], true
}

func (c *fakeBorrowCollector) insert(p mir.Place, k fakeBorrowKind) {
	if i, ok := c.index[p]; ok {
		c.kinds[i] = k
		return
	}
	c.index[p] = len(c.places)
	c.places = append(c.places, p)
	c.kinds = append(c.kinds, k)
}

func (c *fakeBorrowCollector) fakeBorrow(p mir.Place, k fakeBorrowKind) {
	if old, ok := c.lookup(p); ok && old >= k {
		return
	}
	c.insert(p, k)
	c.fakeBorrowDerefPrefixes(p, k)
}

// fakeBorrowDerefPrefixes borrows the prefixes of p that end in a deref,
// innermost first.
func (c *fakeBorrowCollector) fakeBorrowDerefPrefixes(p mir.Place, k fakeBorrowKind) {
	proj := p.Projection
	for i := proj.Len() - 1; i >= 0; i-- {
		if proj.At(i).Kind != mir.ProjDeref {
			continue
		}
		prefix := mir.Place{Local: p.Local, Projection: proj.Prefix(i)}
		if old, ok := c.lookup(prefix); ok && old >= k {
			return
		}
		c.insert(prefix, k)
	}
}

func (c *fakeBorrowCollector) visitBindingsAndPairs(bindings []subpatternBindings, mps []matchPairTree) {
	for i := range bindings {
		if !bindings[i].fromOrPattern {
			c.visitBinding(&bindings[i].one)
		}
	}
	for i := range mps {
		c.visitMatchPair(&mps[i])
	}
}

func (c *fakeBorrowCollector) visitMatchPair(mp *matchPairTree) {
	if mp.isOr {
		for i := range mp.orSubpats {
			c.visitBindingsAndPairs(mp.orSubpats[i].extraData.bindings, mp.orSubpats[i].matchPairs)
		}
		return
	}
	if mp.testableCase.kind == caseDeref {
		c.fakeBorrow(mp.place, fakeBorrowDeep)
		return
	}
	c.fakeBorrow(mp.place, fakeBorrowShallow)
	for i := range mp.subpairs {
		c.visitMatchPair(&mp.subpairs[i])
	}
}

func (c *fakeBorrowCollector) visitBinding(bnd *binding) {
	if !c.scrutineeBase.upvar && c.scrutineeBase.local != bnd.source.Local {
		// A deref-pattern temporary: not fake-borrowed.
		return
	}
	c.fakeBorrowDerefPrefixes(bnd.source, fakeBorrowShallow)
}

// refPatBorrowKind is the borrow kind of a `ref`/`ref mut` binding.
func refPatBorrowKind(m ty.Mutability) mir.BorrowKind {
	if m == ty.Mut {
		return mir.BorrowMut
	}
	return mir.BorrowShared
}
