//go:build collect_stress

package collect_test

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/driver"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/pipeline"
	"cmd/compile/internal/rust/resolve"
	"cmd/compile/internal/rust/ty"
)

// TestImplTablesEquality checks, on every crate of a std hello-world
// session, that the impl indexes built from the per-crate impl tables
// (trait_impls_of, crate_inherent_impls) equal a recomputation from the
// lowered self types (type_of), as the indexes were built before the
// tables existed. Run on demand:
//
//	GORUSTC_COLLECT_STRESS=1 go test -tags collect_stress -run TestImplTablesEquality -v cmd/compile/internal/rust/collect
func TestImplTablesEquality(t *testing.T) {
	if os.Getenv("GORUSTC_COLLECT_STRESS") == "" {
		t.Skip("set GORUSTC_COLLECT_STRESS=1 to run")
	}
	pipeline.Install()
	dir := t.TempDir()
	src := filepath.Join(dir, "hello.rs")
	if err := os.WriteFile(src, []byte("fn main() { println!(\"hello\"); }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sess, err := driver.NewSession([]string{"--edition", "2024", "--crate-type", "bin", "--crate-name", "hello", src}, os.Environ(), dir)
	if err != nil {
		t.Fatal(err)
	}
	tcx := middle.New(sess)
	if _, err := resolve.RunEager(tcx); err != nil {
		t.Fatal(err)
	}

	mismatches := 0
	fail := func(format string, args ...any) {
		mismatches++
		if mismatches <= 50 {
			t.Errorf(format, args...)
		}
	}

	// The resolver's trait_impls_by_trait_in_crate tables are reported
	// against the lowered grouping as a set (order and completeness), but
	// do not count as mismatches of the impl tables.
	byTrait := make([]map[base.DefId][]base.DefId, len(tcx.Crates()))
	resolverDiffs := 0
	for _, c := range tcx.Crates() {
		byTrait[c] = loweredTraitImpls(tcx, c)
		if middle.TraitImplsByTraitInCrateQuery.HasProvider(tcx) {
			r := tcx.TraitImplsByTraitInCrate(c)
			for tr, impls := range byTrait[c] {
				if !equalDefs(r[tr], impls) {
					resolverDiffs++
					if resolverDiffs <= 10 {
						t.Logf("trait_impls_by_trait_in_crate(%d)[%s] = %v, lowered %v", c, tcx.DefPathDebugStr(tr), r[tr], impls)
					}
				}
			}
		}
	}

	// impl_headers (resolve's AST-level input of the tables) against the
	// lowered impls: same impls in the same order, same trait, and a known
	// self type equal to the simplified type_of.
	var hdrOrder, hdrMissing, hdrTrait, hdrSelf, hdrUnknown, nHeaders int
	for _, c := range tcx.Crates() {
		var lowered []base.DefId
		for _, id := range tcx.HirCrateItems(c).FreeItems {
			if tcx.DefKind(id) == base.DefImpl {
				lowered = append(lowered, id)
			}
		}
		hs := tcx.ImplHeaders(c)
		nHeaders += len(hs)
		got := make([]base.DefId, len(hs))
		for i, h := range hs {
			got[i] = h.Impl
		}
		if !equalDefs(got, lowered) {
			seen := map[base.DefId]bool{}
			for _, d := range got {
				seen[d] = true
			}
			missing := 0
			for _, d := range lowered {
				if !seen[d] {
					missing++
				}
			}
			hdrMissing += missing + max(0, len(got)-(len(lowered)-missing))
			if missing == 0 && len(got) == len(lowered) {
				hdrOrder++
				t.Logf("impl_headers(%d): order differs from hir_crate_items", c)
			}
		}
		for _, h := range hs {
			want := base.NoDef
			if tcx.DefData(h.Impl).ImplOfTrait {
				tr, _ := tcx.ImplTraitRef(h.Impl)
				want = tr.Def
			}
			if h.Trait != want {
				hdrTrait++
				if hdrTrait <= 10 {
					t.Logf("impl_headers: %s trait %v, lowered %v", tcx.DefPathDebugStr(h.Impl), h.Trait, want)
				}
			}
			if h.SelfTyKind == middle.ImplSelfTyUnknown {
				hdrUnknown++
				continue
			}
			st, ok := ty.SimplifyTypeEnv(tcx, tcx.TypeOf(h.Impl), ty.TreatParamsInstantiateWithInfer)
			if ok != (h.SelfTyKind == middle.ImplSelfTySimplified) || ok && st != h.SelfTy {
				hdrSelf++
				if hdrSelf <= 10 {
					t.Logf("impl_headers: %s self %v %+v, lowered %v %+v", tcx.DefPathDebugStr(h.Impl), h.SelfTyKind, h.SelfTy, ok, st)
				}
			}
		}
	}
	t.Logf("impl_headers: %d headers, %d unknown self types; %d crates out of order, %d missing/extra impls, %d wrong traits, %d wrong self types",
		nHeaders, hdrUnknown, hdrOrder, hdrMissing, hdrTrait, hdrSelf)
	hdrMismatches := hdrOrder + hdrMissing + hdrTrait + hdrSelf

	var nTraits, nTraitImpls int
	for _, c := range tcx.Crates() {
		for _, trait := range tcx.TraitsInCrate(c) {
			if tcx.DefKind(trait) != base.DefTrait {
				continue
			}
			nTraits++
			got := tcx.TraitImplsOf(trait)
			want := oldTraitImplsOf(tcx, byTrait, trait)
			nTraitImpls += len(want.BlanketImpls)
			for _, g := range want.NonBlanket {
				nTraitImpls += len(g.Impls)
			}
			if msg := diffTraitImpls(got, want); msg != "" {
				fail("trait_impls_of(%s): %s", tcx.DefPathDebugStr(trait), msg)
			}
		}
	}

	var nInherent int
	for _, c := range tcx.Crates() {
		got := tcx.CrateInherentImpls(c)
		want := oldCrateInherentImpls(tcx, c)
		for _, impls := range want.InherentImpls {
			nInherent += len(impls)
		}
		for _, impls := range want.IncoherentImpls {
			nInherent += len(impls)
		}
		if !equalDefLists(got.InherentImpls, want.InherentImpls) {
			fail("crate %d: inherent impls %v, want %v", c, got.InherentImpls, want.InherentImpls)
		}
		if !equalDefLists(got.IncoherentImpls, want.IncoherentImpls) {
			fail("crate %d: incoherent impls %v, want %v", c, got.IncoherentImpls, want.IncoherentImpls)
		}
	}
	t.Logf("trait_impls_by_trait_in_crate differs from the lowered grouping for %d (crate, trait) pairs", resolverDiffs)
	t.Logf("compared %d traits (%d trait impls) and %d inherent impls over %d crates: %d index mismatches, %d impl_headers mismatches",
		nTraits, nTraitImpls, nInherent, len(tcx.Crates()), mismatches, hdrMismatches)
	if mismatches+hdrMismatches > 0 {
		t.Errorf("%d index mismatches, %d impl_headers mismatches", mismatches, hdrMismatches)
	}
}

// oldTraitImplsOf indexes the impls of trait from the lowered impl
// headers, crate by crate in topological order over the crates that see
// the trait's crate: trait from impl_trait_header, self type simplified
// from type_of, impls in definition order (trait_impls_in_crate).
func oldTraitImplsOf(tcx *middle.Ctxt, byTrait []map[base.DefId][]base.DefId, trait base.DefId) *ty.TraitImpls {
	impls := new(ty.TraitImpls)
	for _, c := range tcx.Crates() {
		if !tcx.CrateSees(ty.ViewOfCrate(c), trait.Krate) {
			continue
		}
		for _, impl := range byTrait[c][trait] {
			st, ok := ty.SimplifyTypeEnv(tcx, tcx.TypeOf(impl), ty.TreatParamsInstantiateWithInfer)
			impls.Add(impl, st, ok)
		}
	}
	return impls
}

// loweredTraitImpls groups the trait impls of crate c by the trait of
// their lowered impl_trait_header, in definition order.
func loweredTraitImpls(tcx *middle.Ctxt, c base.CrateNum) map[base.DefId][]base.DefId {
	m := map[base.DefId][]base.DefId{}
	for _, impl := range tcx.TraitImplsInCrate(c) {
		tr, ok := tcx.ImplTraitRef(impl)
		if !ok {
			base.Bugf("test: trait impl %s has no impl_trait_header", tcx.DefPathDebugStr(impl))
		}
		m[tr.Def] = append(m[tr.Def], impl)
	}
	return m
}

func diffTraitImpls(got, want *ty.TraitImpls) string {
	if !equalDefs(got.BlanketImpls, want.BlanketImpls) {
		return fmt.Sprintf("blanket impls %v, want %v", got.BlanketImpls, want.BlanketImpls)
	}
	if len(got.NonBlanket) != len(want.NonBlanket) {
		return fmt.Sprintf("%d self type groups, want %d", len(got.NonBlanket), len(want.NonBlanket))
	}
	for i := range want.NonBlanket {
		g, w := got.NonBlanket[i], want.NonBlanket[i]
		if g.SelfTy != w.SelfTy || !equalDefs(g.Impls, w.Impls) {
			return fmt.Sprintf("group %d: %+v %v, want %+v %v", i, g.SelfTy, g.Impls, w.SelfTy, w.Impls)
		}
	}
	return ""
}

// oldCrateInherentImpls buckets the inherent impls of crate c from their
// lowered self types (rustc InherentCollect::check_item).
func oldCrateInherentImpls(tcx *middle.Ctxt, c base.CrateNum) *middle.CrateInherentImpls {
	m := &middle.CrateInherentImpls{
		InherentImpls:   map[base.DefId][]base.DefId{},
		IncoherentImpls: map[ty.SimplifiedType][]base.DefId{},
	}
	for _, id := range tcx.HirCrateItems(c).FreeItems {
		if d := tcx.DefData(id); d.Kind != base.DefImpl || d.ImplOfTrait {
			continue
		}
		selfTy := tcx.TypeOf(id)
		for selfTy.Kind() == ty.Alias && selfTy.AliasKind() == ty.Free {
			a := selfTy.Alias()
			selfTy = ty.Instantiate(tcx.TypeOf(a.Def), a.Args)
		}
		for selfTy.Kind() == ty.Pat {
			selfTy = selfTy.Elem()
		}
		var tyDef base.DefId
		nominal := true
		switch selfTy.Kind() {
		case ty.Adt, ty.Foreign:
			tyDef = selfTy.DefId()
		case ty.Dynamic:
			p, ok := selfTy.Preds().PrincipalDefId()
			if !ok {
				continue
			}
			tyDef = p
		case ty.Error:
			continue
		default:
			nominal = false
		}
		var st ty.SimplifiedType
		if selfTy.Kind() == ty.Dynamic {
			st = ty.SimplifiedType{Kind: ty.SimpTrait, Def: tyDef}
		} else {
			var ok bool
			if st, ok = ty.SimplifyType(selfTy, ty.TreatParamsInstantiateWithInfer); !ok {
				continue
			}
		}
		if nominal && tyDef.Krate == c {
			m.InherentImpls[tyDef] = append(m.InherentImpls[tyDef], id)
		} else {
			m.IncoherentImpls[st] = append(m.IncoherentImpls[st], id)
		}
	}
	return m
}

func equalDefLists[K comparable](got, want map[K][]base.DefId) bool {
	if len(got) != len(want) {
		return false
	}
	for k, w := range want {
		if !equalDefs(got[k], w) {
			return false
		}
	}
	return true
}

func equalDefs(a, b []base.DefId) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
