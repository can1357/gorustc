package codegen

import (
	"cmd/compile/internal/rust/backend"
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/layout"
	"cmd/compile/internal/rust/mangle"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/ty"
)

// This file emits the synthesized functions of the final artifact: the C
// `main` entry wrapper (rustc_codegen_ssa/src/base.rs
// maybe_create_entry_wrapper), the allocator shim
// (rustc_codegen_llvm/src/allocator.rs with rustc_ast's ALLOCATOR_METHODS)
// and the function-body overrides of this target configuration.

// emitEntryWrapper defines `int main(int argc, char **argv)` calling
// `lang_start::<T>(main, argc, argv, sigpipe)` and returning its result.
func (cx *crateCx) emitEntryWrapper(tcx *middle.Ctxt, entry base.DefId, start ty.Instance) error {
	span := tcx.DefSpan(entry)
	sig := backend.NewSignature(backend.CCall, []backend.Param{backend.Scalar(backend.I32), backend.Scalar(backend.Ptr)}, []backend.Type{backend.I32}, false)
	sym := cx.m.DeclareFunc("main", sig, backend.Global, backend.Default)
	fb := cx.m.NewFunction(sym)
	argc, argv := fb.Params()[0], fb.Params()[1]
	fa := fnAbiOfInstance(tcx, start, span)
	mainAddr := fb.SymbolAddr(cx.fnSym(tcx, ty.Instance{Def: ty.Item(entry)}, span), 0)
	in := []backend.Value{mainAddr, fb.Sextend(backend.I64, argc), argv, fb.Iconst(backend.I8, 0)}
	if len(fa.Args) != len(in) {
		base.Unsupportedf(span, "codegen: start lang item %v takes %d arguments, want 4", start, len(fa.Args))
	}
	var vals []backend.Value
	for i := range fa.Args {
		a := &fa.Args[i]
		if a.Mode.Kind != layout.PassDirect {
			base.Unsupportedf(span, "codegen: start lang item argument %d passed as %v", i, a.Mode)
		}
		v := in[i]
		t, _ := scalarType(a.Layout.BackendRepr.A, span)
		switch {
		case !isRustConv(fa.Conv):
			base.Unsupportedf(span, "codegen: start lang item with the %v convention", fa.Conv)
		case t == backend.I8 && v.Type() != backend.I8:
			v = fb.Ireduce(backend.I8, v)
		}
		vals = append(vals, v)
	}
	res := fb.Call(cx.fnSym(tcx, start, span), vals...)
	var ret backend.Value
	switch len(res) {
	case 0:
		ret = fb.Iconst(backend.I32, 0)
	default:
		r := res[0]
		if r.Type().Size() > 4 {
			r = fb.Ireduce(backend.I32, r)
		} else if r.Type().Size() < 4 {
			r = fb.Sextend(backend.I32, r)
		}
		ret = r
	}
	fb.Return(ret)
	return fb.Finish()
}

// allocShimFn is one function of the allocator shim: from forwards to
// to (nil: an empty function).
type allocShimFn struct {
	from, to *backend.Symbol
	never    bool
}

// declareAllocatorShim declares `__rust_no_alloc_shim_is_unstable_v2` and
// the `__rust_<method>` functions forwarding to std's `__rdl_<method>` for
// methods implemented by the default allocator (methods of a
// `#[global_allocator]` or `#[alloc_error_handler]` are defined by the
// user crate's expansion itself). It runs before any function body is
// generated, so that callers of the `__rust_*` imports find these
// definitions. The `__rust_*` functions are called with the Rust ABI;
// std's `__rdl_*` allocation functions are `extern "C"`, alloc's
// `__rdl_alloc_error_handler` uses the Rust ABI.
func (cx *crateCx) declareAllocatorShim(tcx *middle.Ctxt, shim middle.AllocatorShim) []allocShimFn {
	if shim.Kind == middle.AllocatorNone {
		return nil
	}
	// A linked library image imports the shim from the artifact: export
	// it then.
	vis := backend.Hidden
	if middle.LinkedImageExportsQuery.HasProvider(tcx) && tcx.LinkedImageExports() != nil {
		vis = backend.Default
	}
	declare := func(name string, sig *backend.Signature) *backend.Symbol {
		if s := cx.m.Lookup(name); s != nil {
			return s
		}
		return cx.m.DeclareFunc(name, sig, backend.Global, vis)
	}
	out := []allocShimFn{{from: declare(mangle.MangleInternalSymbol("__rust_no_alloc_shim_is_unstable_v2"),
		backend.NewSignature(backend.RustCall, nil, nil, false))}}
	for _, m := range shim.Methods {
		kind := shim.Kind
		if m.Name == "alloc_error_handler" {
			kind = shim.ErrorHandlerKind
		}
		if kind != middle.AllocatorDefault {
			continue
		}
		var params []backend.Param
		for _, in := range m.Inputs {
			switch in {
			case middle.AllocTyLayout:
				params = append(params, backend.Scalar(backend.I64), backend.Scalar(backend.I64))
			case middle.AllocTyPtr:
				params = append(params, backend.Scalar(backend.Ptr))
			case middle.AllocTyUsize:
				params = append(params, backend.Scalar(backend.I64))
			default:
				base.Bugf("codegen: allocator method input %d", in)
			}
		}
		var results []backend.Type
		switch m.Output {
		case middle.AllocTyPtr, middle.AllocTyResultPtr:
			results = []backend.Type{backend.Ptr}
		case middle.AllocTyUsize:
			results = []backend.Type{backend.I64}
		}
		toConv := backend.CCall
		if m.Name == "alloc_error_handler" {
			toConv = backend.RustCall
		}
		from := declare(mangle.MangleInternalSymbol("__rust_"+m.Name), backend.NewSignature(backend.RustCall, params, results, false))
		to := declare(mangle.MangleInternalSymbol("__rdl_"+m.Name), backend.NewSignature(toConv, params, results, false))
		out = append(out, allocShimFn{from: from, to: to, never: m.Output == middle.AllocTyNever})
	}
	return out
}

// defineAllocatorShim defines the functions declared by
// declareAllocatorShim.
func (cx *crateCx) defineAllocatorShim(fns []allocShimFn) error {
	for _, f := range fns {
		fb := cx.m.NewFunction(f.from)
		switch {
		case f.to == nil:
			fb.Return()
		case f.never:
			fb.Call(f.to, fb.Params()...)
			fb.Trap()
		default:
			fb.Return(fb.Call(f.to, fb.Params()...)...)
		}
		if err := fb.Finish(); err != nil {
			return err
		}
	}
	return nil
}

// baselineFeatures are the target features of the x86-64 baseline: a
// function enabling only these is callable and compiled normally (its
// SIMD code is lowered lane by lane, see simd.go).
var baselineFeatures = map[string]bool{"sse": true, "sse2": true, "fxsr": true, "x87": true}

// needsTrapStub reports whether a function must be compiled as a trap:
// it enables target features beyond the x86-64 baseline, which this
// target configuration never has, so it is unreachable once feature
// detection reports nothing.
func needsTrapStub(attrs *middle.CodegenFnAttrs) bool {
	for _, f := range attrs.TargetFeatures {
		if f.Kind == middle.TargetFeatureEnabled && !baselineFeatures[f.Name] {
			return true
		}
	}
	return false
}
