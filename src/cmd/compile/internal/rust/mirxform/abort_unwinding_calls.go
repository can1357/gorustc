package mirxform

// Port of rustc_mir_transform/src/abort_unwinding_calls.rs and of
// fn_can_unwind (rustc_middle/src/ty/layout.rs).

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/mirutil"
	"cmd/compile/internal/rust/session"
	"cmd/compile/internal/rust/ty"
)

// passAbortUnwindingCalls upholds the codegen guarantees about unwinding:
// calls that cannot unwind lose their unwind edges (UnwindAction::
// Unreachable), unwinds out of a body that cannot unwind terminate the
// process, and cleanup blocks made unreachable are removed. With
// panic=abort every Rust call is nounwind, so all cleanup disappears.
// (rustc's wasm-without-exception-handling case does not apply to the one
// target.)
var passAbortUnwindingCalls = &pass{name: "AbortUnwindingCalls", run: abortUnwindingCalls}

func abortUnwindingCalls(tcx *middle.Ctxt, body *mir.Body) {
	def := body.Source.DefId()
	switch tcx.DefKind(def) {
	case base.DefFn, base.DefAssocFn, base.DefClosure, base.DefSyntheticCoroutineBody:
	default:
		// Constants are not simplified (rustc avoids a query cycle).
		return
	}

	bodyTy := tcx.TypeOf(def)
	var bodyAbi ty.Abi
	switch bodyTy.Kind() {
	case ty.FnDef:
		bodyAbi = tcx.FnSig(def).Abi()
	case ty.Closure, ty.CoroutineClosure:
		bodyAbi = ty.AbiRustCall
	case ty.Coroutine:
		bodyAbi = ty.AbiRust
	case ty.Error:
		return
	default:
		base.Bugf("AbortUnwindingCalls: unexpected body type %v", bodyTy)
	}
	bodyCanUnwind := fnCanUnwind(tcx, def, bodyAbi)

	blocks := body.BasicBlocks.Mut()
	for i := range blocks {
		d := &blocks[i]
		t := d.Terminator
		if t == nil {
			continue
		}
		// An UnwindResume in a body that cannot unwind terminates.
		if _, ok := t.Kind.(*mir.UnwindResume); ok && !bodyCanUnwind {
			t.Kind = &mir.UnwindTerminate{Reason: mir.TerminateAbi}
		}
		if d.IsCleanup {
			continue
		}

		var callCanUnwind bool
		switch k := t.Kind.(type) {
		case *mir.Call:
			fty := mirutil.OperandTy(tcx, body.LocalDecls, &k.Func)
			switch fty.Kind() {
			case ty.FnPtr:
				callCanUnwind = fnCanUnwind(tcx, base.NoDef, fty.FnSig().Abi())
			case ty.FnDef:
				callCanUnwind = fnCanUnwind(tcx, fty.DefId(), tcx.FnSig(fty.DefId()).Abi())
			default:
				base.Bugf("AbortUnwindingCalls: invalid callee of type %v", fty)
			}
		case *mir.Drop:
			// -Z panic-in-drop is always unwind.
			callCanUnwind = fnCanUnwind(tcx, base.NoDef, ty.AbiRust)
		case *mir.Assert:
			callCanUnwind = fnCanUnwind(tcx, base.NoDef, ty.AbiRust)
		case *mir.InlineAsm:
			callCanUnwind = k.Options&hir.AsmMayUnwind != 0
		default:
			if mir.Unwind(t) != nil {
				base.Bugf("AbortUnwindingCalls: unexpected terminator that may unwind: %s", t.Kind.Name())
			}
			continue
		}

		u := mir.Unwind(t)
		if !callCanUnwind {
			// No landing pad needed.
			*u = mir.UnwindActionUnreachable
		} else if !bodyCanUnwind && u.Kind == mir.UnwindContinue {
			// Cleanup actions still run and then terminate through the
			// UnwindResume replacement above.
			*u = mir.UnwindActionTerminate(mir.TerminateAbi)
		}
	}

	// Some cleanup blocks may have become unreachable.
	removeDeadBlocks(body)
}

// fnCanUnwind reports whether a function (fnDef, or base.NoDef for fn
// pointers and other calls without a known callee) with ABI abi may unwind
// (rustc fn_can_unwind). -Z panic-in-drop is always unwind here.
func fnCanUnwind(tcx *middle.Ctxt, fnDef base.DefId, abi ty.Abi) bool {
	unwinds := tcx.Sess().Opts.Panic == session.PanicUnwind
	if fnDef.IsValid() {
		if tcx.CodegenFnAttrs(fnDef).Flags&middle.AttrNeverUnwind != 0 {
			return false
		}
		// With panic=abort all non-FFI functions must not unwind, whatever
		// their ABI (an extern "C-unwind" fn defined in Rust aborts too).
		if !unwinds && !tcx.IsForeignItem(fnDef) {
			return false
		}
	}
	if abi.IsRustic() {
		return unwinds
	}
	// The C-like ABIs unwind exactly in their "-unwind" variants; the
	// remaining platform ABIs never unwind.
	return abi.Unwind()
}
