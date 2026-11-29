package infer

import "cmd/compile/internal/rust/base"

// Snapshot marks a point in the inference state that can be rolled back to
// (rustc CombinedSnapshot). It must be consumed by exactly one of
// [InferCtxt.RollbackTo] or [InferCtxt.CommitFrom], innermost first.
type Snapshot struct {
	tyEq, tySub, ints, floats, consts int
	proj, opaque                      int
	depth                             int
}

// variableLengths records the number of variables of each kind (rustc
// VariableLengths), for "variables created since" queries.
type variableLengths struct {
	tys, ints, floats, consts int
}

func (infcx *InferCtxt) variableLengths() variableLengths {
	return variableLengths{infcx.tyEq.len(), infcx.ints.len(), infcx.floats.len(), infcx.consts.len()}
}

// InSnapshot reports whether a snapshot is open (rustc in_snapshot).
func (infcx *InferCtxt) InSnapshot() bool { return infcx.openSnapshots > 0 }

// NumOpenSnapshots returns the number of open snapshots.
func (infcx *InferCtxt) NumOpenSnapshots() int { return infcx.openSnapshots }

// StartSnapshot opens a snapshot (rustc start_snapshot).
func (infcx *InferCtxt) StartSnapshot() Snapshot {
	if infcx.dead != nil {
		infcx.dead.check()
	}
	infcx.openSnapshots++
	if infcx.openSnapshots == 1 {
		infcx.setLogging(true)
	}
	return Snapshot{
		tyEq:   len(infcx.tyEq.log),
		tySub:  len(infcx.tySub.log),
		ints:   len(infcx.ints.log),
		floats: len(infcx.floats.log),
		consts: len(infcx.consts.log),
		proj:   len(infcx.projCache.log),
		opaque: len(infcx.opaques.log),
		depth:  infcx.openSnapshots,
	}
}

func (infcx *InferCtxt) checkSnapshot(s Snapshot) {
	if s.depth != infcx.openSnapshots {
		base.Bugf("infer: snapshot consumed out of order (depth %d, open %d)", s.depth, infcx.openSnapshots)
	}
}

// RollbackTo undoes every change made since s was started, including the
// creation of variables, and closes s (rustc rollback_to).
func (infcx *InferCtxt) RollbackTo(s Snapshot) {
	infcx.checkSnapshot(s)
	infcx.tyEq.rollbackTo(s.tyEq)
	infcx.tySub.rollbackTo(s.tySub)
	infcx.ints.rollbackTo(s.ints)
	infcx.floats.rollbackTo(s.floats)
	infcx.consts.rollbackTo(s.consts)
	infcx.projCache.rollbackTo(s.proj)
	infcx.opaques.rollbackTo(s.opaque)
	// finalize_rollback: drop the origins of variables that no longer exist.
	infcx.tyOrigins = infcx.tyOrigins[:infcx.tyEq.len()]
	infcx.floatSpan = infcx.floatSpan[:infcx.floats.len()]
	infcx.openSnapshots--
	if infcx.openSnapshots == 0 {
		infcx.setLogging(false)
	}
}

// CommitFrom keeps the changes made since s and closes s (rustc
// commit_from). Committing the outermost snapshot discards the undo logs.
func (infcx *InferCtxt) CommitFrom(s Snapshot) {
	infcx.checkSnapshot(s)
	infcx.openSnapshots--
	if infcx.openSnapshots == 0 {
		infcx.setLogging(false)
		if s.tyEq != 0 || s.tySub != 0 || s.ints != 0 || s.floats != 0 || s.consts != 0 || s.proj != 0 || s.opaque != 0 {
			base.Bugf("infer: outermost snapshot does not start at an empty undo log")
		}
		infcx.tyEq.log = infcx.tyEq.log[:0]
		infcx.tySub.log = infcx.tySub.log[:0]
		infcx.ints.log = infcx.ints.log[:0]
		infcx.floats.log = infcx.floats.log[:0]
		infcx.consts.log = infcx.consts.log[:0]
		clear(infcx.projCache.log)
		infcx.projCache.log = infcx.projCache.log[:0]
		clear(infcx.opaques.log)
		infcx.opaques.log = infcx.opaques.log[:0]
	}
}

// Probe runs f inside a snapshot and rolls everything back afterwards
// (rustc probe).
func (infcx *InferCtxt) Probe(f func(s Snapshot)) {
	s := infcx.StartSnapshot()
	f(s)
	infcx.RollbackTo(s)
}

// CommitIfOk runs f inside a snapshot, keeping its changes if it returns
// nil and rolling them back otherwise (rustc commit_if_ok).
func (infcx *InferCtxt) CommitIfOk(f func(s Snapshot) error) error {
	s := infcx.StartSnapshot()
	err := f(s)
	if err == nil {
		infcx.CommitFrom(s)
	} else {
		infcx.RollbackTo(s)
	}
	return err
}

// ProbeValue is [InferCtxt.Probe] returning f's result.
func ProbeValue[R any](infcx *InferCtxt, f func(s Snapshot) R) R {
	s := infcx.StartSnapshot()
	r := f(s)
	infcx.RollbackTo(s)
	return r
}

// CommitIfOkValue is [InferCtxt.CommitIfOk] returning f's result.
func CommitIfOkValue[R any](infcx *InferCtxt, f func(s Snapshot) (R, error)) (R, error) {
	s := infcx.StartSnapshot()
	r, err := f(s)
	if err == nil {
		infcx.CommitFrom(s)
	} else {
		infcx.RollbackTo(s)
	}
	return r, err
}

// OpaqueTypesAddedInSnapshot reports whether the opaque type storage was
// changed since s (rustc opaque_types_added_in_snapshot).
func (infcx *InferCtxt) OpaqueTypesAddedInSnapshot(s Snapshot) bool {
	return len(infcx.opaques.log) > s.opaque
}

// TyVarsSinceSnapshot returns the range [start, end) of type variables
// created since s (rustc vars_since_snapshot).
func (infcx *InferCtxt) TyVarsSinceSnapshot(s Snapshot) (start, end TyVid) {
	n := infcx.tyEq.len()
	start = TyVid(n)
	for _, u := range infcx.tyEq.log[s.tyEq:] {
		if u.isNew {
			start = min(start, TyVid(u.idx))
		}
	}
	return start, TyVid(n)
}
