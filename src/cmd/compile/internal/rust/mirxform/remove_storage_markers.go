package mirxform

// Port of rustc_mir_transform/src/remove_storage_markers.rs.

import (
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
)

// passRemoveStorageMarkers removes storage markers (and nops); rustc runs
// it when optimizing and not emitting lifetime markers.
var passRemoveStorageMarkers = &pass{name: "RemoveStorageMarkers", run: removeStorageMarkers, policy: func(c *passCtx) bool { return c.mirOptLevel >= 1 && !c.emitLifetimeMarkers() }}

func removeStorageMarkers(_ *middle.Ctxt, body *mir.Body) {
	blocks := body.BasicBlocks.All()
	for i := range blocks {
		d := &blocks[i]
		out := d.Statements[:0]
		for _, s := range d.Statements {
			switch s.Kind {
			case mir.StmtStorageLive, mir.StmtStorageDead, mir.StmtNop:
			default:
				out = append(out, s)
			}
		}
		clear(d.Statements[len(out):])
		d.Statements = out
	}
}
