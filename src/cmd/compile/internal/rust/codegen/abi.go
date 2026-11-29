package codegen

import (
	"cmd/compile/internal/rust/backend"
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/layout"
)

// This file applies FnAbi pass modes (rustc_codegen_llvm/src/abi.rs and the
// argument/return halves of rustc_codegen_ssa/src/mir/block.rs) to the
// backend's two calling conventions.
//
// Rust ABI functions (CanonRust and friends) use backend.RustCall: every
// immediate is a Scalar parameter (128-bit integers are two I64
// parameters), Pair arguments become two (or up to four) scalars, Cast
// arguments become their registers, indirect arguments a pointer, unsized
// arguments a pointer and an I64 metadata word, and an indirect return a
// leading pointer parameter with no results.
//
// C ABI functions use backend.CCall with the SysV pieces of the FnAbi:
// Direct scalars (narrow integers extended to 32 bits when the FnAbi asks
// for an extension, __int128 as a 16-byte aligned register pair), Cast
// targets as one register or a register pair, byval arguments as Memory
// blobs, and an indirect return as a leading pointer parameter whose value
// the callee also returns in RAX.

// isRustConv reports whether a canonical ABI is lowered to backend.RustCall.
func isRustConv(c layout.CanonAbi) bool {
	switch c {
	case layout.CanonRust, layout.CanonRustCold, layout.CanonRustPreserveNone, layout.CanonRustTail:
		return true
	}
	return false
}

// castReg is one register of a cast target with its offset in the value.
type castReg struct {
	t   backend.Type
	off int64
}

// castRegs lays out the registers of a cast target C-style (rustc
// CastTarget::llvm_type).
func castRegs(c *layout.CastTarget, span base.Span) []castReg {
	var out []castReg
	var off layout.Size
	for _, r := range c.Prefix {
		off = off.AlignTo(r.Align())
		out = append(out, castReg{regType(r, span), int64(off)})
		off += r.Size
	}
	if c.HasRestOffset {
		off = c.RestOffset
	}
	u := c.Rest.Unit
	if u.Size == 0 {
		return out
	}
	off = off.AlignTo(u.Align())
	n := (c.Rest.Total.Bytes() + u.Size.Bytes() - 1) / u.Size.Bytes()
	rem := c.Rest.Total
	for range n {
		r := u
		if r.Kind == layout.RegInteger && rem < r.Size {
			r.Size = rem
		}
		out = append(out, castReg{regType(r, span), int64(off)})
		off += u.Size
		rem -= min(rem, u.Size)
	}
	return out
}

// castLoadSize is the number of bytes the cast registers read.
func castLoadSize(regs []castReg) int64 {
	var n int64
	for _, r := range regs {
		n = max(n, r.off+r.t.Size())
	}
	return n
}

// scalarParams appends the backend parameters of one immediate scalar.
func scalarParams(ps []backend.Param, s layout.Scalar, ext layout.ArgExtension, c bool, align layout.Align, span base.Span) []backend.Param {
	t, wide := scalarType(s, span)
	switch {
	case wide && c:
		return append(ps, backend.Pair(backend.I64, backend.I64, 16))
	case wide:
		return append(ps, backend.Scalar(backend.I64), backend.Scalar(backend.I64))
	case c && ext != layout.ExtNone && t.Size() < 4:
		t = backend.I32
	}
	return append(ps, backend.Scalar(t))
}

// argParams appends the parameters of one argument.
func argParams(ps []backend.Param, a *layout.ArgAbi, c bool, span base.Span) []backend.Param {
	r := a.Layout.BackendRepr
	switch a.Mode.Kind {
	case layout.PassIgnore:
	case layout.PassDirect:
		if r.Kind != layout.ReprScalar {
			base.Unsupportedf(span, "codegen: passing %v (%v) directly", a.Layout.Ty, r)
		}
		ps = scalarParams(ps, r.A, a.Mode.Attrs.ArgExt, c, a.Layout.Align, span)
	case layout.PassPair:
		if c {
			ta, wa := scalarType(r.A, span)
			tb, wb := scalarType(r.B, span)
			if wa || wb {
				base.Unsupportedf(span, "codegen: C-ABI pair argument with 128-bit half (%v)", a.Layout.Ty)
			}
			ps = append(ps, backend.Pair(ta, tb, 0))
		} else {
			ps = scalarParams(ps, r.A, layout.ExtNone, false, 0, span)
			ps = scalarParams(ps, r.B, layout.ExtNone, false, 0, span)
		}
	case layout.PassCast:
		if a.Mode.PadI32Count != 0 {
			base.Unsupportedf(span, "codegen: cast argument with i32 padding")
		}
		regs := castRegs(a.Mode.Cast, span)
		switch {
		case !c:
			for _, cr := range regs {
				ps = append(ps, backend.Scalar(cr.t))
			}
		case len(regs) == 1:
			ps = append(ps, backend.Scalar(regs[0].t))
		case len(regs) == 2:
			var al int64
			if a.Layout.Align >= layout.Align16 {
				al = 16
			}
			ps = append(ps, backend.Pair(regs[0].t, regs[1].t, al))
		default:
			base.Unsupportedf(span, "codegen: C-ABI cast to %v", a.Mode.Cast)
		}
	case layout.PassIndirect:
		if c && a.Mode.OnStack {
			al := a.Layout.Align
			if a.Mode.Attrs.HasPointeeAlign {
				al = a.Mode.Attrs.PointeeAlign
			}
			ps = append(ps, backend.Memory(max(int64(a.Layout.Size), 1), int64(max(al, layout.Align8).Bytes())))
		} else {
			ps = append(ps, backend.Scalar(backend.Ptr))
		}
	case layout.PassIndirectUnsized:
		ps = append(ps, backend.Scalar(backend.Ptr), backend.Scalar(backend.I64))
	}
	return ps
}

// retTypes returns the results of a return ABI that is not indirect.
func retTypes(a *layout.ArgAbi, c bool, span base.Span) []backend.Type {
	var ps []backend.Param
	switch a.Mode.Kind {
	case layout.PassIgnore, layout.PassIndirect:
		return nil
	case layout.PassPair:
		r := a.Layout.BackendRepr
		ps = scalarParams(ps, r.A, layout.ExtNone, false, 0, span)
		ps = scalarParams(ps, r.B, layout.ExtNone, false, 0, span)
	case layout.PassDirect:
		r := a.Layout.BackendRepr
		if r.Kind != layout.ReprScalar {
			base.Unsupportedf(span, "codegen: returning %v (%v) directly", a.Layout.Ty, r)
		}
		ps = scalarParams(ps, r.A, a.Mode.Attrs.ArgExt, false, 0, span)
		if c && a.Mode.Attrs.ArgExt != layout.ExtNone && ps[0].T.Size() < 4 {
			ps[0].T = backend.I32
		}
	case layout.PassCast:
		for _, cr := range castRegs(a.Mode.Cast, span) {
			ps = append(ps, backend.Scalar(cr.t))
		}
	default:
		base.Unsupportedf(span, "codegen: return mode %v", a.Mode)
	}
	out := make([]backend.Type, len(ps))
	for i, p := range ps {
		out[i] = p.T
	}
	return out
}

// newSignature computes the backend signature of a FnAbi.
func newSignature(fa *layout.FnAbi, span base.Span) *backend.Signature {
	c := !isRustConv(fa.Conv)
	var ps []backend.Param
	var results []backend.Type
	if fa.Ret.Mode.Kind == layout.PassIndirect {
		ps = append(ps, backend.Scalar(backend.Ptr))
		if c {
			results = []backend.Type{backend.Ptr}
		}
	} else {
		results = retTypes(&fa.Ret, c, span)
	}
	n := len(fa.Args)
	if fa.CVariadic {
		n = int(fa.FixedCount)
	}
	for i := range n {
		ps = argParams(ps, &fa.Args[i], c, span)
	}
	conv := backend.RustCall
	if c {
		conv = backend.CCall
		if len(results) > 2 {
			base.Unsupportedf(span, "codegen: C-ABI return in %d registers", len(results))
		}
	}
	return backend.NewSignature(conv, ps, results, fa.CVariadic)
}

// cconv reports whether fa uses the C convention.
func cconv(fa *layout.FnAbi) bool { return !isRustConv(fa.Conv) }
