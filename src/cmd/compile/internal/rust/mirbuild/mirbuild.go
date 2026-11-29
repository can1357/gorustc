// Package mirbuild builds MIR from THIR (port of
// rustc_mir_build/src/builder: expressions, scopes and drops, match
// lowering) and provides the mir_built query.
//
// The built MIR has the same basic blocks, locals and temporaries, in the
// same order, as rustc's `-Zdump-mir=built` output, minus borrowck-only
// artifacts: no FakeRead, fake borrows, AscribeUserType, PlaceMention,
// Retag or coverage statements, and where rustc emits a FalseEdge or
// FalseUnwind terminator a plain Goto to its real target is emitted (the
// imaginary targets and unwind blocks are still allocated, so numbering
// matches). See NormalizeRustcBuilt for comparing against rustc dumps.
package mirbuild

import (
	"runtime"
	"slices"
	"strings"
	"sync"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/mirutil"
	"cmd/compile/internal/rust/ty"
)

// Provide registers the provider of mir_built.
func Provide() {
	middle.MirBuiltQuery.Provide(func(tcx *middle.Ctxt, def base.DefId) *mir.Steal[mir.Body] {
		return mir.NewSteal(BuildMir(tcx, def))
	})
}

// BuildMir builds the MIR of body owner def (rustc build_mir_inner_impl).
// The provider of mir_built wraps its result for stealing.
func BuildMir(tcx *middle.Ctxt, def base.DefId) *mir.Body {
	return buildMir(tcx, def)
}

// PrintBuilt returns def's built MIR formatted like rustc's
// `*.built.after.mir` dump (for `-Zunpretty=mir-built`-style debugging).
func PrintBuilt(tcx *middle.Ctxt, def base.DefId) string {
	return mirutil.PrintBody(tcx, tcx.MirBuilt(def).Borrow())
}

// needsCoroutineByMoveBody reports whether def is the coroutine of an
// async closure that is not FnOnce, which gets a synthetic by-move body
// whose built MIR rustc dumps too (rustc
// needs_coroutine_by_move_body_def_id).
func needsCoroutineByMoveBody(tcx *middle.Ctxt, def base.DefId) bool {
	if tcx.DefKind(def) != base.DefClosure {
		return false
	}
	k := tcx.CoroutineKind(def)
	if k.Tag != ty.DesugaredCoroutine || k.Source != ty.SourceClosure {
		return false
	}
	t := tcx.TypeOf(def)
	if t.Kind() != ty.Coroutine {
		return false
	}
	ck, ok := t.CoroutineArgs().KindTy().ToOptClosureKind()
	return !ok || ck != ty.ClosureFnOnce
}

// UnprettyBuilt prints the built MIR of every body of the root crate (and
// the by-move bodies of async closures' coroutines) in
// the order of rustc's `-Zdump-mir=built` files sorted by name (the
// `<crate>.<def-path>.1-1-000.built.after.mir` names), separated by blank
// lines. Bodies are built in parallel.
func UnprettyBuilt(tcx *middle.Ctxt) string {
	root := tcx.Sess().Graph.Root
	owners := tcx.HirCrateItems(root).BodyOwners
	crateName := tcx.CrateName(root)
	type entry struct {
		key    string
		def    base.DefId
		byMove bool
		out    string
		err    any
	}
	es := make([]entry, 0, len(owners))
	add := func(def base.DefId, byMove bool) {
		es = append(es, entry{key: crateName + "." + tcx.DefPath(def).FilenameFriendlyNoCrate() + ".1-1-000.built.after.mir", def: def, byMove: byMove})
	}
	for _, def := range owners {
		add(def, false)
	}
	for _, def := range owners {
		if needsCoroutineByMoveBody(tcx, def) {
			add(tcx.CoroutineByMoveBodyDefId(def), true)
		}
	}
	slices.SortFunc(es, func(a, b entry) int { return strings.Compare(a.key, b.key) })
	var wg sync.WaitGroup
	sem := make(chan struct{}, runtime.GOMAXPROCS(0))
	for i := range es {
		wg.Add(1)
		sem <- struct{}{}
		go func(e *entry, tcx *middle.Ctxt) {
			defer func() {
				e.err = recover()
				<-sem
				wg.Done()
			}()
			if e.byMove {
				// By-move bodies are synthesized from the coroutine's MIR
				// and fed into mir_built; they have no THIR.
				e.out = mirutil.PrintBody(tcx, tcx.MirBuilt(e.def).Borrow())
			} else {
				e.out = PrintBuilt(tcx, e.def)
			}
		}(&es[i], tcx.Fork())
	}
	wg.Wait()
	var sb strings.Builder
	for i := range es {
		if es[i].err != nil {
			// Report the first failure in dump order from the calling
			// goroutine, where the driver's recovery runs.
			panic(es[i].err)
		}
		if i > 0 {
			sb.WriteString("\n")
		}
		sb.WriteString(es[i].out)
	}
	return sb.String()
}
