package codegen

import (
	"fmt"
	"io"
	"os"
	"strings"
	"sync"

	"cmd/compile/internal/rust/backend"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/mirutil"
	"cmd/compile/internal/rust/ty"
)

// This file implements the codegen trace: GORUSTC_CGTRACE (or
// Options.Trace) is a comma-separated list of symbol names or instance
// strings ("*" for all); for each selected function, codegen prints the
// backend signature, where each local lives (variables or stack slot) and
// every MIR statement and terminator in the order they are lowered. The
// backend's GORUSTC_SSADUMP shows the resulting SSA and assembly.

// traceSet is the set of traced function names.
type traceSet struct {
	all   bool
	names map[string]bool
	w     io.Writer
}

var traceMu sync.Mutex

func newTraceSet() traceSet { return parseTraceSet(os.Getenv("GORUSTC_CGTRACE"), os.Stderr) }

func parseTraceSet(spec string, w io.Writer) traceSet {
	ts := traceSet{names: map[string]bool{}, w: w}
	for _, n := range strings.Split(spec, ",") {
		switch n = strings.TrimSpace(n); n {
		case "":
		case "*":
			ts.all = true
		default:
			ts.names[n] = true
		}
	}
	return ts
}

// tracer accumulates the trace of one function; a nil tracer traces
// nothing.
type tracer struct {
	w    io.Writer
	b    strings.Builder
	env  mir.PrintEnv
	body *mir.Body
}

// tracerFor returns the tracer of a function, or nil if it is not traced.
func (ts traceSet) tracerFor(sig *backend.Signature, tcx *middle.Ctxt, inst ty.Instance, body *mir.Body) *tracer {
	if !ts.all && len(ts.names) == 0 {
		return nil
	}
	sym := tcx.SymbolName(inst)
	is := inst.String()
	if !ts.all && !ts.names[sym] && !ts.names[is] {
		return nil
	}
	t := &tracer{w: ts.w, env: mirutil.PrintEnv(tcx), body: body}
	fmt.Fprintf(&t.b, "=== codegen %s (%s): %v ===\n", sym, is, sig)
	return t
}

func (t *tracer) printf(format string, args ...any) {
	if t != nil {
		fmt.Fprintf(&t.b, format, args...)
	}
}

// locals records where each local lives.
func (t *tracer) locals(fx *fnCx) {
	if t == nil {
		return
	}
	for i, lr := range fx.locals {
		switch lr.kind {
		case localOperand:
			t.printf("  _%d: %v = operand %v\n", i, fx.localLayouts[i].Ty, fx.componentTypes(fx.localLayouts[i], new([4]backend.Type)))
		default:
			t.printf("  _%d: %v = memory (size %d, align %d)\n", i, fx.localLayouts[i].Ty, fx.localLayouts[i].Size, fx.localLayouts[i].Align.Bytes())
		}
	}
}

func (t *tracer) block(bb mir.BasicBlock) { t.printf(" %v:\n", bb) }

func (t *tracer) stmt(s *mir.Statement) {
	if t != nil {
		t.printf("    %s\n", mir.FormatStatement(t.env, t.body, s))
	}
}

func (t *tracer) term(x *mir.Terminator) {
	if t != nil {
		t.printf("    %s\n", mir.FormatTerminator(t.env, t.body, x))
	}
}

// finish writes the trace.
func (t *tracer) finish() {
	if t == nil {
		return
	}
	traceMu.Lock()
	io.WriteString(t.w, t.b.String())
	traceMu.Unlock()
}
