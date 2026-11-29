package ty

import (
	"cmd/compile/internal/rust/base"
)

// Abi is an `extern "..."` calling convention (rustc_abi::ExternAbi). The
// values follow rustc's ALL_VARIANTS order, including the "-unwind" forms
// as distinct values.
type Abi uint8

const (
	AbiC Abi = iota
	AbiCUnwind
	AbiRust
	AbiSwift
	AbiAapcs
	AbiAapcsUnwind
	AbiAvrInterrupt
	AbiAvrNonBlockingInterrupt
	AbiCdecl
	AbiCdeclUnwind
	AbiCmseNonSecureCall
	AbiCmseNonSecureEntry
	AbiCustom
	AbiEfiApi
	AbiFastcall
	AbiFastcallUnwind
	AbiGpuKernel
	AbiLlvmIntrinsic
	AbiMsp430Interrupt
	AbiPtxKernel
	AbiRiscvInterruptM
	AbiRiscvInterruptS
	AbiRustCall
	AbiRustCold
	AbiRustInvalid
	AbiRustPreserveNone
	AbiStdcall
	AbiStdcallUnwind
	AbiSystem
	AbiSystemUnwind
	AbiSysV64
	AbiSysV64Unwind
	AbiRustTail
	AbiThiscall
	AbiThiscallUnwind
	AbiVectorcall
	AbiVectorcallUnwind
	AbiWin64
	AbiWin64Unwind
	AbiX86Interrupt
	numAbis
)

var abiNames = [numAbis]string{
	"C", "C-unwind", "Rust", "Swift", "aapcs", "aapcs-unwind", "avr-interrupt",
	"avr-non-blocking-interrupt", "cdecl", "cdecl-unwind", "cmse-nonsecure-call",
	"cmse-nonsecure-entry", "custom", "efiapi", "fastcall", "fastcall-unwind",
	"gpu-kernel", "llvm-intrinsic", "msp430-interrupt", "ptx-kernel",
	"riscv-interrupt-m", "riscv-interrupt-s", "rust-call", "rust-cold",
	"rust-invalid", "rust-preserve-none", "stdcall", "stdcall-unwind", "system",
	"system-unwind", "sysv64", "sysv64-unwind", "tail", "thiscall",
	"thiscall-unwind", "vectorcall", "vectorcall-unwind", "win64", "win64-unwind",
	"x86-interrupt",
}

// AbiFallback is the ABI of `extern fn` without an explicit ABI string.
const AbiFallback = AbiC

// ParseAbi parses an ABI string as written in `extern "..."`.
func ParseAbi(s string) (Abi, bool) {
	for i, n := range abiNames {
		if n == s {
			return Abi(i), true
		}
	}
	return 0, false
}

// Name returns the ABI string, e.g. "C-unwind".
func (a Abi) Name() string { return abiNames[a] }

func (a Abi) String() string { return `"` + abiNames[a] + `"` }

// Unwind reports whether the ABI is an "-unwind" variant.
func (a Abi) Unwind() bool {
	switch a {
	case AbiCUnwind, AbiAapcsUnwind, AbiCdeclUnwind, AbiFastcallUnwind, AbiStdcallUnwind,
		AbiSystemUnwind, AbiSysV64Unwind, AbiThiscallUnwind, AbiVectorcallUnwind, AbiWin64Unwind:
		return true
	}
	return false
}

// IsRustic reports whether the ABI is fully controlled by the compiler
// (rustc is_rustic_abi).
func (a Abi) IsRustic() bool {
	switch a {
	case AbiRust, AbiRustCall, AbiRustCold, AbiRustPreserveNone, AbiRustTail:
		return true
	}
	return false
}

// IsFnTraitCompatible reports whether safe functions with this ABI implement
// the Fn traits.
func (a Abi) IsFnTraitCompatible() bool {
	switch a {
	case AbiRustCall, AbiRustInvalid, AbiLlvmIntrinsic, AbiCustom, AbiGpuKernel, AbiPtxKernel,
		AbiAvrInterrupt, AbiAvrNonBlockingInterrupt, AbiMsp430Interrupt, AbiRiscvInterruptM,
		AbiRiscvInterruptS, AbiX86Interrupt:
		return false
	}
	return true
}

// SupportsCVariadic reports whether the ABI supports C variadics.
func (a Abi) SupportsCVariadic() bool {
	switch a {
	case AbiC, AbiCUnwind, AbiCdecl, AbiCdeclUnwind, AbiAapcs, AbiAapcsUnwind, AbiWin64,
		AbiWin64Unwind, AbiSysV64, AbiSysV64Unwind, AbiEfiApi, AbiSystem, AbiSystemUnwind:
		return true
	}
	return false
}

// Safety is the safety of a function or trait.
type Safety uint8

const (
	Safe Safety = iota
	Unsafe
)

// PrefixStr returns "" or "unsafe ".
func (s Safety) PrefixStr() string {
	if s == Unsafe {
		return "unsafe "
	}
	return ""
}

// FnSig is an interned function signature (rustc FnSig with FnSigKind):
// inputs and output, ABI, safety, C-variadic and the `#[rustc_splat]`
// argument index. Pointer equality is equality.
type FnSig struct {
	id        uint32
	io        TyList // inputs then output
	abi       Abi
	safety    Safety
	cvariadic bool
	splat     uint8 // splatted argument index + 1, 0 if none
}

type fnSigKey struct {
	io        TyList
	abi       Abi
	safety    Safety
	cvariadic bool
	splat     uint8
}

var fnSigTable nodeTable[fnSigKey, *FnSig]

func mkFnSig(k fnSigKey, id uint32) *FnSig {
	return &FnSig{id: id, io: k.io, abi: k.abi, safety: k.safety, cvariadic: k.cvariadic, splat: k.splat}
}

func internFnSig(k fnSigKey) *FnSig {
	h := mix(uint64(k.io.ID()), uint64(k.abi)|uint64(k.safety)<<8|uint64(k.splat)<<16)
	if k.cvariadic {
		h = mix(h, 1)
	}
	return fnSigTable.intern(finish(h), k, mkFnSig)
}

// NewFnSig interns a signature. inputs is copied.
func NewFnSig(inputs []*Ty, output *Ty, cvariadic bool, safety Safety, abi Abi) *FnSig {
	var buf [8]*Ty
	io := buf[:0]
	io = append(append(io, inputs...), output)
	return internFnSig(fnSigKey{io: NewTyList(io...), abi: abi, safety: safety, cvariadic: cvariadic})
}

// NewFnSigFromIO interns a signature whose inputs-and-output list (output
// last) is already interned.
func NewFnSigFromIO(io TyList, cvariadic bool, safety Safety, abi Abi) *FnSig {
	if io.Len() == 0 {
		base.Bugf("ty: NewFnSigFromIO: empty inputs_and_output")
	}
	return internFnSig(fnSigKey{io: io, abi: abi, safety: safety, cvariadic: cvariadic})
}

// ID returns the unique interner id of s.
func (s *FnSig) ID() uint32 { return s.id }

// InputsAndOutput returns the input types followed by the output type.
func (s *FnSig) InputsAndOutput() TyList { return s.io }

// Inputs returns the input types. The slice is shared and must not be
// modified.
func (s *FnSig) Inputs() []*Ty { e := s.io.Slice(); return e[:len(e)-1] }

// Input returns input type i.
func (s *FnSig) Input(i int) *Ty { return s.Inputs()[i] }

// Output returns the return type.
func (s *FnSig) Output() *Ty { e := s.io.Slice(); return e[len(e)-1] }

// Abi returns the ABI.
func (s *FnSig) Abi() Abi { return s.abi }

// Safety returns the safety.
func (s *FnSig) Safety() Safety { return s.safety }

// CVariadic reports whether the inputs end with C `...`.
func (s *FnSig) CVariadic() bool { return s.cvariadic }

// Splatted returns the index of the `#[rustc_splat]` argument, if any.
func (s *FnSig) Splatted() (int, bool) {
	if s.splat == 0 {
		return 0, false
	}
	return int(s.splat) - 1, true
}

// Flags returns the flags of the input and output types.
func (s *FnSig) Flags() TypeFlags { return s.io.Flags() }

// IsFnTraitCompatible reports whether a function with this signature
// implements the Fn traits.
func (s *FnSig) IsFnTraitCompatible() bool {
	return !s.cvariadic && s.safety == Safe && s.abi.IsFnTraitCompatible()
}

// WithSafety returns s with the safety replaced.
func (s *FnSig) WithSafety(safety Safety) *FnSig {
	return internFnSig(fnSigKey{io: s.io, abi: s.abi, safety: safety, cvariadic: s.cvariadic, splat: s.splat})
}

// WithAbi returns s with the ABI replaced.
func (s *FnSig) WithAbi(abi Abi) *FnSig {
	return internFnSig(fnSigKey{io: s.io, abi: abi, safety: s.safety, cvariadic: s.cvariadic, splat: s.splat})
}

// WithIO returns s with the inputs-and-output list replaced.
func (s *FnSig) WithIO(io TyList) *FnSig {
	return internFnSig(fnSigKey{io: io, abi: s.abi, safety: s.safety, cvariadic: s.cvariadic, splat: s.splat})
}

// WithSplatted returns s with the splatted argument index set (idx < 0
// clears it). The index must name an input.
func (s *FnSig) WithSplatted(idx int) *FnSig {
	var sp uint8
	if idx >= 0 {
		if idx >= len(s.Inputs()) || idx >= 254 {
			base.Bugf("ty: splatted argument index %d out of range", idx)
		}
		sp = uint8(idx + 1)
	}
	return internFnSig(fnSigKey{io: s.io, abi: s.abi, safety: s.safety, cvariadic: s.cvariadic, splat: sp})
}

func (s *FnSig) String() string { return PrintFnSig(nil, s) }
