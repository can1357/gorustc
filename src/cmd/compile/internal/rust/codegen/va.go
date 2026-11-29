package codegen

import (
	"cmd/compile/internal/rust/backend"
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/layout"
)

// This file implements C-variadic argument access: the `va_arg`
// intrinsic on a SysV x86-64 `va_list` (a port of rustc_codegen_llvm's
// emit_x86_64_sysv64_va_arg, which follows clang).
//
// typedef struct __va_list_tag {
//     unsigned int gp_offset;   // 0
//     unsigned int fp_offset;   // 4
//     void *overflow_arg_area;  // 8
//     void *reg_save_area;      // 16
// } va_list[1];

// vaArg reads the next variadic argument of layout l from the va_list at
// list and advances the list.
func (fx *fnCx) vaArg(list backend.Value, l layout.TyAndLayout) operandRef {
	l = l.PeelTransparentWrappersFromNon1ZST(fx.lcx)
	if l.BackendRepr.Kind != layout.ReprScalar {
		base.Unsupportedf(fx.span, "codegen: va_arg of %v (%v)", l.Ty, l.BackendRepr)
	}
	fb := fx.fb
	list = fx.toPtr(list)
	s := l.BackendRepr.A
	var numGP, numFP int64
	switch s.Value.Kind {
	case layout.PrimFloat:
		numFP = (int64(s.Size()) + 15) / 16
	default:
		numGP = (int64(s.Size()) + 7) / 8
	}
	gpOff := fb.Load(backend.I32, list, 0)
	fpOff := fb.Load(backend.I32, list, 4)
	var useRegs backend.Value
	if numGP > 0 {
		useRegs = fb.Icmp(backend.IntULe, gpOff, fb.Iconst(backend.I32, 48-numGP*8))
	} else {
		useRegs = fb.Icmp(backend.IntULe, fpOff, fb.Iconst(backend.I32, 176-numFP*16))
	}
	addr := fb.DeclareVar(backend.Ptr)
	inReg, inMem, end := fb.CreateBlock(), fb.CreateBlock(), fb.CreateBlock()
	fb.Brif(useRegs, inReg, inMem)

	// Step 4: fetch from reg_save_area at gp_offset / fp_offset, then
	// step 5: advance the offset.
	fb.SwitchToBlock(inReg)
	rsa := fb.Load(backend.Ptr, list, 16)
	if numGP > 0 {
		a := fb.IntToPtr(fb.Iadd(fb.PtrToInt(rsa), fb.Uextend(backend.I64, gpOff)))
		if l.Align > layout.Align8 {
			// More aligned than the register save area (i128): copy.
			tmp := fx.newSlot(l)
			fb.Memcpy(tmp.ptr, a, int64(l.Size))
			a = tmp.ptr
		}
		fb.Def(addr, a)
		fb.Store(fb.Iadd(gpOff, fb.Iconst(backend.I32, numGP*8)), list, 0)
	} else {
		fb.Def(addr, fb.IntToPtr(fb.Iadd(fb.PtrToInt(rsa), fb.Uextend(backend.I64, fpOff))))
		fb.Store(fb.Iadd(fpOff, fb.Iconst(backend.I32, numFP*16)), list, 4)
	}
	fb.Jump(end)

	// Steps 7-10: fetch from overflow_arg_area (aligned to 16 for types
	// aligned above 8) and advance it by the size rounded up to 8.
	fb.SwitchToBlock(inMem)
	area := fb.PtrToInt(fb.Load(backend.Ptr, list, 8))
	if al := int64(l.Align.Bytes()); al > 8 {
		area = fb.Band(fb.Iadd(area, fb.Iconst(backend.I64, al-1)), fb.Iconst(backend.I64, -al))
	}
	fb.Def(addr, fb.IntToPtr(area))
	next := fb.Iadd(area, fb.Iconst(backend.I64, (int64(l.Size)+7)&^7))
	fb.Store(fb.IntToPtr(next), list, 8)
	fb.Jump(end)

	fb.SwitchToBlock(end)
	return fx.loadOperand(placeRef{placeValue{ptr: fb.Use(addr), align: layout.Align8}, l})
}
