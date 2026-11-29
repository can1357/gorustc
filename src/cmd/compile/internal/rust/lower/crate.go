package lower

import (
	"os"
	"runtime"
	"runtime/debug"
	"sync"
	"sync/atomic"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
)

// LowerCrate lowers every HIR owner of crate krate, in parallel on up to
// workers goroutines (≤ 0: GOMAXPROCS), through the hir_owner query, and
// returns the owners in hir_crate_items order with their OwnerInfos.
//
// It first forces hir_crate_items, whose provider late-resolves (in a
// fixed order) every owner that has a position where late resolution
// synthesizes an anon const (generic arguments that resolve to a const,
// arguments of rustc_legacy_const_generics calls), so the crate's def
// table is closed before lowering starts; lowering itself creates no
// definition. Each
// owner's lowering then depends only on its own late resolution and the
// closed def table, so the OwnerInfos do not depend on scheduling — except
// for the numbering of the transparent desugaring expansions lowering
// creates (base.Span.MarkWithReason allocates ExpnIds and SyntaxCtxts in
// the global hygiene tables in creation order): consumers that serialize
// spans must identify those expansions by their data, not their number.
//
// A panic of a worker (an ICE or an unsupported construct) stops the other
// workers and is re-raised on the calling goroutine with its original
// value; with GORUSTC_LOWER_TRACE set, the worker's stack is printed first.
//
// Shared mutable state lowering touches: the query caches (synchronized by
// middle), the global hygiene tables (synchronized by base) and nothing
// else: the AST is only read (attributes and macro definitions are shared
// with HIR by pointer, never written), package-level tables are read-only,
// and each owner gets its own loweringContext.
func LowerCrate(tcx *middle.Ctxt, krate base.CrateNum, workers int) ([]base.DefId, []*hir.OwnerInfo) {
	owners := tcx.HirCrateItems(krate).Owners()
	infos := make([]*hir.OwnerInfo, len(owners))
	if workers <= 0 {
		workers = runtime.GOMAXPROCS(0)
	}
	workers = min(workers, len(owners))
	var next atomic.Int64
	var wg sync.WaitGroup
	var panicked atomic.Pointer[lowerPanic]
	for range workers {
		wg.Go(func() {
			tcx := tcx.Fork() // a query handle per goroutine
			defer func() {
				if x := recover(); x != nil {
					panicked.CompareAndSwap(nil, &lowerPanic{x, debug.Stack()})
				}
			}()
			for {
				i := int(next.Add(1) - 1)
				if i >= len(owners) || panicked.Load() != nil {
					return
				}
				infos[i] = tcx.HirOwnerInfo(owners[i])
			}
		})
	}
	wg.Wait()
	if p := panicked.Load(); p != nil {
		if os.Getenv("GORUSTC_LOWER_TRACE") != "" {
			os.Stderr.Write(p.stack)
		}
		panic(p.value)
	}
	return owners, infos
}

// lowerPanic is a panic of a lowering worker, re-raised by LowerCrate.
type lowerPanic struct {
	value any
	stack []byte
}
