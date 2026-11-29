package infer

import (
	"os"
	"runtime/debug"

	"cmd/compile/internal/rust/base"
)

// poisonMode is set by GORUSTC_INFER_POISON=1 (read once at start-up). In
// poison mode [InferCtxt.Release] does not recycle the context: it marks
// the context and its unification tables dead and records where it was
// released, and any later use of the context, its tables, its fresheners or
// relations reports an internal compiler error naming both the release site
// and the use site. It finds holders that outlive a released context:
// relations, snapshots, the context's scratch folders and the fresheners of
// its slab (NewTypeFreshener) included. Because poisoned contexts are never
// recycled, a slab freshener is never handed out twice, so a holder that
// kept one past Release (or re-initializes it for another context with
// Init) is reported at its first use.
var poisonMode = os.Getenv("GORUSTC_INFER_POISON") == "1"

// poisonInfo records where a context was released.
type poisonInfo struct {
	site string
}

// check reports a use of a released context.
func (p *poisonInfo) check() {
	if p != nil {
		base.Bugf("infer: use of a released inference context\n--- released at:\n%s--- used at:\n%s", p.site, debug.Stack())
	}
}

// poison marks infcx and its tables dead (poison mode).
func (infcx *InferCtxt) poison() {
	p := &poisonInfo{site: string(debug.Stack())}
	infcx.dead = p
	infcx.tyEq.dead = p
	infcx.tySub.dead = p
	infcx.ints.dead = p
	infcx.floats.dead = p
	infcx.consts.dead = p
}
