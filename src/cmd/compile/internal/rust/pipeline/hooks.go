package pipeline

import (
	"fmt"
	"os"
	"sort"
	"strings"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
)

// dumpHirHashes appends, for GORUSTC_DUMP_HIR_HASHES=<file>
// (Opts.DumpHirHashes), one line per local owner of the root crate:
// `<def path hash hex> <content hash hex> <def path>`, sorted. The content
// hash is the owner's HIR stable hash as metadata computes it
// (hir.EncodeHash). Edit-sequence tests compare it across compiles.
func dumpHirHashes(tcx *middle.Ctxt) error {
	sess := tcx.Sess()
	path := sess.Opts.DumpHirHashes
	if path == "" {
		return nil
	}
	hasher := base.NewStableHasher(sess.Sources, hashEnv{tcx})
	owners := tcx.HirCrateItems(sess.Graph.Root).Owners()
	lines := make([]string, 0, len(owners))
	for _, o := range owners {
		info := tcx.HirOwnerInfo(o)
		h := hir.HashOwner(info, &hir.StableHashHooks{Sources: sess.Sources, Base: hir.OwnerSpan(info.OwnerNode()),
			DefPathHash: tcx.DefPathHash, CtxtHash: hasher.CtxtStableHash}, hir.EncodeHash)
		lines = append(lines, fmt.Sprintf("%016x %x %s\n", tcx.DefPathHash(o), h, tcx.DefPathStr(o)))
	}
	sort.Strings(lines)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o666)
	if err != nil {
		return fmt.Errorf("GORUSTC_DUMP_HIR_HASHES: %v", err)
	}
	if _, err := f.WriteString(strings.Join(lines, "")); err != nil {
		f.Close()
		return fmt.Errorf("GORUSTC_DUMP_HIR_HASHES: %v", err)
	}
	return f.Close()
}

// dumpCrateTables appends, for GORUSTC_DUMP_CRATE_TABLES=<file>
// (Opts.DumpCrateTables), the root crate's item-level tables as sorted,
// id-free text (def paths, no DefIds), one section per table, so that two
// builds of the crate (e.g. lazy and eager bodies) can be diffed byte for
// byte: trait impls by trait, inherent impls by self type, codegen roots,
// lang and diagnostic items defined in the crate, and module children
// with their namespace and kind.
func dumpCrateTables(tcx *middle.Ctxt) error {
	sess := tcx.Sess()
	path := sess.Opts.DumpCrateTables
	if path == "" {
		return nil
	}
	root := sess.Graph.Root
	var w strings.Builder
	section := func(name string, lines []string) {
		sort.Strings(lines)
		fmt.Fprintf(&w, "== %s %s (%d)\n", sess.Graph.Crates[root].Name, name, len(lines))
		for _, l := range lines {
			w.WriteString(l)
			w.WriteByte('\n')
		}
	}
	paths := func(defs []base.DefId) string {
		ps := make([]string, len(defs))
		for i, d := range defs {
			ps[i] = tcx.DefPathStr(d)
		}
		sort.Strings(ps)
		return strings.Join(ps, ", ")
	}

	var lines []string
	for trait, impls := range tcx.TraitImplsByTraitInCrate(root) {
		lines = append(lines, tcx.DefPathStr(trait)+" => "+paths(impls))
	}
	section("trait impls", lines)

	lines = nil
	if ci := tcx.CrateInherentImpls(root); ci != nil {
		for self, impls := range ci.InherentImpls {
			lines = append(lines, tcx.DefPathStr(self)+" => "+paths(impls))
		}
		for st, impls := range ci.IncoherentImpls {
			lines = append(lines, fmt.Sprintf("incoherent %v => %s", st, paths(impls)))
		}
	}
	section("inherent impls", lines)

	lines = nil
	for _, r := range tcx.CrateCodegenRoots(root) {
		lines = append(lines, fmt.Sprintf("%s generic=%v linkage=%v symbol=%q role=%d", tcx.DefPathStr(r.Def), r.Generic, r.Linkage, r.Symbol, r.Role))
	}
	section("codegen roots", lines)

	lines = nil
	li := tcx.LangItems()
	for i := middle.LangItem(0); i < middle.NumLangItems; i++ {
		if d, ok := li.Get(i); ok && d.Krate == root {
			name, _ := tcx.LangItemName(d)
			lines = append(lines, name+" => "+tcx.DefPathStr(d))
		}
	}
	section("lang items", lines)

	lines = nil
	owners := tcx.HirCrateItems(root).Owners()
	di := tcx.DiagnosticItems()
	for _, o := range owners {
		if name, ok := di.Name(o); ok {
			lines = append(lines, name+" => "+tcx.DefPathStr(o))
		}
	}
	section("diagnostic items", lines)

	lines = nil
	store := tcx.SourceStore(root)
	for _, o := range owners {
		if tcx.DefKind(o) != base.DefMod {
			continue
		}
		var kids []string
		for _, ch := range store.ModuleChildren(o) {
			ns := "-"
			if n, ok := ch.Res.Ns(); ok {
				ns = n.String()
			}
			kind := ch.Res.NameStr()
			if ch.Res.Kind == hir.ResDef {
				kind = ch.Res.Def.Tag.String()
			}
			kids = append(kids, fmt.Sprintf("%s:%s:%s", ch.Ident.Name, ns, kind))
		}
		sort.Strings(kids)
		lines = append(lines, tcx.DefPathStr(o)+" { "+strings.Join(kids, " ")+" }")
	}
	section("module children", lines)

	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o666)
	if err != nil {
		return fmt.Errorf("GORUSTC_DUMP_CRATE_TABLES: %v", err)
	}
	if _, err := f.WriteString(w.String()); err != nil {
		f.Close()
		return fmt.Errorf("GORUSTC_DUMP_CRATE_TABLES: %v", err)
	}
	return f.Close()
}

// hashEnv is the stable hash environment of metadata's owner hashes:
// def-path hashes, spans not anchored.
type hashEnv struct{ tcx *middle.Ctxt }

func (e hashEnv) DefPathHash(d base.DefId) uint64 { return e.tcx.DefPathHash(d) }

func (hashEnv) SpanAnchor(base.Pos) (uint64, base.Pos, bool) { return 0, 0, false }
