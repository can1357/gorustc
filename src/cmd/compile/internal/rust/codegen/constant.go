package codegen

import (
	"encoding/binary"
	"math"

	"cmd/compile/internal/rust/backend"
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/layout"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/mirutil"
	"cmd/compile/internal/rust/session"
	"cmd/compile/internal/rust/ty"
)

// This file is a port of rustc_codegen_ssa/src/mir/constant.rs and the
// constant halves of rustc_codegen_llvm/src/common.rs (scalar_to_backend,
// from_const_alloc).

// evalConstOperand evaluates a MIR constant to an operand.
func (fx *fnCx) evalConstOperand(c *mir.ConstOperand) operandRef {
	mc := fx.monoConst(c.Const)
	v, err := mirutil.ConstEval(fx.tcx, mc, codegenEnv, c.Span)
	if err != nil {
		base.Bugf("codegen: constant of type %v failed to evaluate after monomorphization: %v", mc.Type(), err)
	}
	return fx.constValueOperand(v, fx.layoutOf(mc.Type()))
}

// constValueOperand converts an evaluated constant to an operand (rustc
// OperandRef::from_const).
func (fx *fnCx) constValueOperand(v mir.ConstValue, l layout.TyAndLayout) operandRef {
	switch v.Kind {
	case mir.ConstValZeroSized:
		return zstOperand(l)
	case mir.ConstValScalar:
		if l.IsZST() {
			return zstOperand(l)
		}
		if l.BackendRepr.Kind != layout.ReprScalar {
			base.Bugf("codegen: scalar constant of non-scalar type %v", l.Ty)
		}
		return immOperand(fx.scalarValue(v.Scalar, l.BackendRepr.A), l)
	case mir.ConstValSlice:
		a := fx.tcx.GlobalAlloc(v.AllocId)
		if a.Kind != mir.GlobalMemory {
			base.Bugf("codegen: slice constant into %d", a.Kind)
		}
		var ptr backend.Value
		if a.Memory.Size() == 0 {
			ptr = fx.fb.IntToPtr(fx.usizeConst(int64(a.Memory.Align)))
		} else {
			ptr = fx.fb.SymbolAddr(fx.cx.allocSymbol(fx.tcx, a.Memory), 0)
		}
		return pairOperand(single(ptr), single(fx.usizeConst(int64(v.Meta))), l)
	}
	// Indirect: in memory.
	a := fx.tcx.GlobalAlloc(v.AllocId)
	if a.Kind != mir.GlobalMemory {
		base.Bugf("codegen: indirect constant in %d", a.Kind)
	}
	if op, ok := fx.immediateFromAlloc(a.Memory, v.Offset, l); ok {
		return op
	}
	var ptr backend.Value
	if a.Memory.Size() == 0 {
		ptr = fx.fb.IntToPtr(fx.usizeConst(int64(a.Memory.Align + v.Offset)))
	} else {
		ptr = fx.fb.SymbolAddr(fx.cx.allocSymbol(fx.tcx, a.Memory), int64(v.Offset))
	}
	return operandRef{kind: opRef, ref: placeValue{ptr: ptr, align: l.Align}, layout: l}
}

// immediateFromAlloc reads a Scalar or ScalarPair value out of constant
// memory at compile time (rustc from_const_alloc's read_scalar path).
func (fx *fnCx) immediateFromAlloc(a *mir.Allocation, off uint64, l layout.TyAndLayout) (operandRef, bool) {
	read := func(s layout.Scalar, at uint64) (val, bool) {
		size := s.Size().Bytes()
		if at+size > a.Size() {
			return val{}, false
		}
		if ok, _, _ := a.Init.IsRangeInit(at, at+size); !ok {
			return val{}, false
		}
		if ps := a.Provenance.RangePtrs(at, at+size); len(ps) != 0 {
			if len(ps) != 1 || ps[0].Offset != at || size != 8 {
				return val{}, false
			}
			addend := binary.LittleEndian.Uint64(a.Bytes[at:])
			return fx.scalarValue(mir.ScalarFromPointer(mir.Pointer{Prov: ps[0].Prov, Offset: addend}), s), true
		}
		var u base.Uint128
		b := a.Bytes[at : at+size]
		if size > 8 {
			u = base.Uint128{Lo: binary.LittleEndian.Uint64(b), Hi: binary.LittleEndian.Uint64(b[8:])}
		} else {
			var buf [8]byte
			copy(buf[:], b)
			u = base.U128From64(binary.LittleEndian.Uint64(buf[:]))
		}
		return fx.scalarConst(s, u), true
	}
	switch l.BackendRepr.Kind {
	case layout.ReprScalar:
		v, ok := read(l.BackendRepr.A, off)
		return immOperand(v, l), ok
	case layout.ReprScalarPair:
		x, ok1 := read(l.BackendRepr.A, off)
		y, ok2 := read(l.BackendRepr.B, off+l.BackendRepr.BOffset.Bytes())
		return pairOperand(x, y, l), ok1 && ok2
	}
	if l.IsZST() {
		return zstOperand(l), true
	}
	return operandRef{}, false
}

// scalarConst materializes integer or float bits as an immediate of the
// scalar s; bits beyond the scalar's size are ignored.
func (fx *fnCx) scalarConst(s layout.Scalar, bits base.Uint128) val {
	t, wide := scalarType(s, fx.span)
	if wide {
		return val{fx.fb.Iconst(backend.I64, int64(bits.Lo)), fx.fb.Iconst(backend.I64, int64(bits.Hi))}
	}
	switch t {
	case backend.F32:
		return single(fx.fb.Fconst32(math.Float32frombits(uint32(bits.Lo))))
	case backend.F64:
		return single(fx.fb.Fconst64(math.Float64frombits(bits.Lo)))
	case backend.Ptr:
		return single(fx.fb.IntToPtr(fx.fb.Iconst(backend.I64, int64(bits.Lo))))
	}
	return single(fx.fb.Iconst(t, int64(bits.Lo)))
}

// scalarValue materializes an interpreter scalar (rustc scalar_to_backend):
// integers directly, pointers as the address of their allocation's symbol
// plus offset.
func (fx *fnCx) scalarValue(sc mir.Scalar, s layout.Scalar) val {
	if !sc.IsPtr {
		return fx.scalarConst(s, sc.Int.Data())
	}
	if b, ok := zstAllocBase(fx.tcx, sc.Ptr.Prov.AllocId()); ok {
		return fx.scalarConst(s, base.U128From64(b+sc.Ptr.Offset))
	}
	sym, ok := fx.cx.globalAllocTarget(fx.tcx, sc.Ptr.Prov.AllocId(), nil, func() string { return fx.tcx.SymbolName(fx.inst) + ".const" })
	if !ok {
		// TypeId pseudo-pointer: the offset is the value.
		return fx.scalarConst(s, base.U128From64(sc.Ptr.Offset))
	}
	addr := fx.fb.SymbolAddr(sym, int64(sc.Ptr.Offset))
	if t, _ := scalarType(s, fx.span); t != backend.Ptr {
		return single(fx.fb.PtrToInt(addr))
	}
	return single(addr)
}

// constCallerLocation returns the `&'static Location` of span (rustc
// get_caller_location for a span outside #[track_caller] scopes).
func (fx *fnCx) constCallerLocation(span base.Span) backend.Value {
	file, line, col := fx.spanLoc(span)
	v := fx.tcx.ConstCallerLocation(file, line, col)
	locTy := callerLocationTy(fx.tcx)
	op := fx.constValueOperand(v, fx.layoutOf(locTy))
	return op.immediate().lo
}

// callerLocationTy returns `&'static core::panic::Location<'static>`.
func callerLocationTy(tcx *middle.Ctxt) *ty.Ty {
	loc := tcx.AdtDef(tcx.RequireLangItem(middle.LangItemPanicLocation, base.Span{}))
	return ty.NewRef(ty.NewAdt(loc, ty.GenericArgs{}), ty.Immut)
}

// spanLoc returns the file name, line and 1-based display column of a
// caller location, as rustc's const_caller_location reports them
// (location_triple_for_span): the span is walked out of macro expansions
// to the outermost call site (span.ctxt().outer_expn().expansion_cause()),
// the file is named as diagnostics name it, and the column counts display
// width (char_width: a tab is 4 columns, wide characters 2).
//
// rustc computes a location in the crate that generates the code: there
// the file is local, while a file of another crate (generic code
// instantiated downstream) is an imported file whose text rustc does not
// load, so it falls back to the character column. fx.crate is that
// crate (middle.CodegenCrateOf).
func (fx *fnCx) spanLoc(span base.Span) (string, uint32, uint32) {
	if span.Ctxt != base.RootCtxt {
		if c, ok := span.Ctxt.OuterExpn().ExpansionCause(); ok {
			span = c
		}
	}
	sm := fx.tcx.Sess().Sources
	if sm == nil || span.IsDummy() {
		return "<unknown>", 0, 0
	}
	f := sm.File(span.Lo)
	if f == nil {
		return "<unknown>", 0, 0
	}
	local := f.Krate == fx.crate
	if fx.tcx.DepsEnabled() {
		// The location's line and column are part of the code: the
		// position of the body's owner is an input (perf-design §3.4.2).
		if d := fx.inst.DefId(); d.IsValid() {
			fx.tcx.RecordOwnerPos(fx.tcx.LocalDefIdToHirId(d).Owner)
		}
	}
	var line, col int
	if local {
		line, col = f.DisplayCol(span.Lo)
	} else {
		line, col = f.CharLineCol(span.Lo)
	}
	return fx.cx.locationFileName(fx.tcx, f, local), uint32(line), uint32(col)
}

// locationFileName returns the name caller locations give f: rustc names
// it as diagnostics do (FileName::display(DIAGNOSTICS)), in the crate that
// generates the code. A local file is its crate's display path with the
// crate's `--remap-path-prefix` applied; an imported file is named through
// its crate's metadata, where the standard library's virtual
// `/rustc/<commit>/library` prefix maps back to the local rust-src
// checkout (session.Crate.ImportedFileName). Cached per file and kind.
func (cx *crateCx) locationFileName(tcx *middle.Ctxt, f *base.SourceFile, local bool) string {
	key := fileNameKey{f, local}
	if n, ok := cx.fileNames.Load(key); ok {
		return n.(string)
	}
	name := f.Path
	if g := tcx.Sess().Graph; g != nil && int(f.Krate) < len(g.Crates) && g.Crates[f.Krate] != nil {
		c := g.Crates[f.Krate]
		if local {
			name = c.FileNameAt(f.Path, session.RemapDiagnostics)
		} else {
			name = c.ImportedFileName(f.Path, c.DisplayPath(f.Path), session.RemapDiagnostics)
		}
	}
	cx.fileNames.Store(key, name)
	return name
}

// fileNameKey keys crateCx.fileNames.
type fileNameKey struct {
	f     *base.SourceFile
	local bool
}
