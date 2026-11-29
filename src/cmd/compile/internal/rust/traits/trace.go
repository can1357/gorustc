package traits

import (
	"fmt"
	"os"
	"strings"
	"sync"

	"cmd/compile/internal/rust/ty"
)

// Debug tracing of trait selection: GORUSTC_TRAITS_TRACE=<substring> prints,
// for every trait goal whose printed predicate contains the substring
// (empty substring = no tracing; "*" = every goal), the assembled
// candidates, their evaluation during winnowing and the selection result,
// to stderr.
var traceFilter = os.Getenv("GORUSTC_TRAITS_TRACE")

// traceMu keeps the lines of one trace event together when many goroutines
// trace concurrently.
var traceMu sync.Mutex

var candidateKindNames = [...]string{
	candSized: "Sized", candBuiltin: "Builtin", candTransmutability: "Transmutability", candParam: "Param",
	candImpl: "Impl", candAutoImpl: "AutoImpl", candProjection: "Projection", candObject: "Object",
	candClosure: "Closure", candAsyncClosure: "AsyncClosure", candAsyncFnKindHelper: "AsyncFnKindHelper",
	candCoroutine: "Coroutine", candFuture: "Future", candIterator: "Iterator", candAsyncIterator: "AsyncIterator",
	candFnPointer: "FnPointer", candTraitAlias: "TraitAlias", candBuiltinObject: "BuiltinObject",
	candBuiltinUnsize: "BuiltinUnsize", candTraitUpcastingUnsize: "TraitUpcastingUnsize",
	candBikeshedGuaranteedNoDrop: "BikeshedGuaranteedNoDrop", candTryAsDyn: "TryAsDyn",
}

// traceGoal returns the printed goal if it is traced, else "".
func (s *SelectionContext) traceGoal(o *Obligation) string {
	if traceFilter == "" {
		return ""
	}
	p := ty.PrintPredicate(s.tcx, resolve(s.infcx, o.Predicate))
	if traceFilter != "*" && !strings.Contains(p, traceFilter) {
		return ""
	}
	return p
}

func (s *SelectionContext) describeCandidate(c SelectionCandidate) string {
	name := "?"
	if int(c.kind) < len(candidateKindNames) {
		name = candidateKindNames[c.kind]
	}
	switch c.kind {
	case candImpl:
		h := s.tcx.ImplTraitHeader(c.impl)
		return fmt.Sprintf("Impl(%v: impl %s)", c.impl, ty.PrintTraitRef(s.tcx, h.TraitRef))
	case candParam:
		return "Param(" + ty.PrintPredicate(s.tcx, ty.NewTraitPredicate(c.param)) + ")"
	case candProjection, candObject, candTraitUpcastingUnsize:
		return fmt.Sprintf("%s(%d)", name, c.idx)
	}
	return name
}

// tracef prints one trace line for goal (indented by obligation depth).
func tracef(goal string, depth int, format string, args ...any) {
	traceMu.Lock()
	defer traceMu.Unlock()
	fmt.Fprintf(os.Stderr, "traits: %s[%d] %s: %s\n", strings.Repeat("  ", min(depth, 32)), depth, goal, fmt.Sprintf(format, args...))
}

func (s *SelectionContext) describeResult(r selectionResult) string {
	switch {
	case r.err != nil:
		return "error: " + r.err.Error()
	case !r.ok:
		return "ambiguous"
	}
	return "selected " + s.describeCandidate(r.cand)
}

func evalResultName(r EvaluationResult) string {
	names := [...]string{"Ok", "OkModuloRegions", "OkModuloOpaqueTypes", "Ambig", "AmbigStackDependent", "Err"}
	if int(r) < len(names) {
		return names[r]
	}
	return fmt.Sprintf("EvaluationResult(%d)", r)
}
