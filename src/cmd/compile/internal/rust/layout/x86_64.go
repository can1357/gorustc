package layout

import "cmd/compile/internal/rust/base"

// Eightbyte classes of the SysV x86-64 classifier, ordered from general to
// specific so that unify(a, b) is the smaller one (rustc x86_64::Class).
type x86Class uint8

const (
	clsNone x86Class = iota // no class yet
	clsInt
	clsSse
	clsSseUp
)

const maxEightbytes = 512 / 64

// classifyX86Arg classifies the eightbytes of a value; ok is false for
// MEMORY.
func classifyX86Arg(cx Cx, l TyAndLayout) (cls [maxEightbytes]x86Class, ok bool) {
	n := int((l.Size.Bytes() + 7) / 8)
	if n > maxEightbytes {
		return cls, false
	}
	if !classifyX86(cx, l, cls[:], 0) {
		return cls, false
	}
	if n > 2 {
		if cls[0] != clsSse {
			return cls, false
		}
		for _, c := range cls[1:n] {
			if c != clsSseUp {
				return cls, false
			}
		}
	} else {
		for i := 0; i < n; {
			switch cls[i] {
			case clsSseUp:
				cls[i] = clsSse
			case clsSse:
				i++
				for i != n && cls[i] == clsSseUp {
					i++
				}
				continue
			}
			i++
		}
	}
	return cls, true
}

func classifyX86(cx Cx, l TyAndLayout, cls []x86Class, off Size) bool {
	if !off.IsAligned(l.Align) {
		return l.IsZST()
	}
	var c x86Class
	switch l.BackendRepr.Kind {
	case ReprScalar:
		if l.BackendRepr.A.Value.Kind == PrimFloat {
			c = clsSse
		} else {
			c = clsInt
		}
	case ReprSimdVector:
		c = clsSse
	default:
		for i := range l.Fields.FieldCount() {
			if !classifyX86(cx, l.Field(cx, i), cls, off+l.Fields.Offset(i)) {
				return false
			}
		}
		if l.Variants.Kind == VariantsMultiple {
			for v := range l.Variants.List {
				if !classifyX86(cx, l.ForVariant(cx, v), cls, off) {
					return false
				}
			}
		}
		return true
	}
	first := int(off.Bytes() / 8)
	last := int((off.Bytes() + l.Size.Bytes() - 1) / 8)
	for i := first; i <= last; i++ {
		if cls[i] == clsNone || c < cls[i] {
			cls[i] = c
		}
		if c == clsSse {
			c = clsSseUp
		}
	}
	return true
}

func x86RegComponent(cls []x86Class, i *int, size Size) (Reg, bool) {
	if *i >= len(cls) || cls[*i] == clsNone {
		return Reg{}, false
	}
	switch cls[*i] {
	case clsInt:
		*i++
		if size.Bytes() < 8 {
			return Reg{RegInteger, size}, true
		}
		return RegI64, true
	case clsSse:
		vl := 1
		for j := *i + 1; j < len(cls) && cls[j] == clsSseUp; j++ {
			vl++
		}
		*i += vl
		if vl == 1 {
			if size.Bytes() == 4 {
				return RegF32, true
			}
			return RegF64, true
		}
		return OpaqueVector(Size(8 * vl)), true
	}
	base.Bugf("layout: x86_64 reg_component: unhandled class %d", cls[*i])
	return Reg{}, false
}

func x86CastTarget(cls []x86Class, size Size) *CastTarget {
	i := 0
	lo, _ := x86RegComponent(cls, &i, size)
	off := Size(8 * i)
	t := CastFromReg(lo)
	if size > off {
		if hi, ok := x86RegComponent(cls, &i, size-off); ok {
			t = CastPair(lo, hi)
		}
	}
	if _, ok := x86RegComponent(cls, &i, 0); ok {
		base.Bugf("layout: x86_64 cast target left over registers")
	}
	return t
}

// ComputeX86_64AbiInfo applies the SysV x86-64 C calling convention to
// fnAbi (rustc callconv::x86_64::compute_abi_info).
func ComputeX86_64AbiInfo(cx Cx, fnAbi *FnAbi) {
	intRegs, sseRegs := 6, 8
	argOrRet := func(arg *ArgAbi, isArg bool) {
		if !arg.Layout.IsSized() {
			return
		}
		if isArg && arg.Layout.PassIndirectlyInNonRusticAbis(cx) {
			intRegs = max(intRegs-1, 0)
			arg.MakeIndirect()
			return
		}
		cls, ok := classifyX86Arg(cx, arg.Layout)
		if isArg && ok {
			ni, ns := 0, 0
			for _, c := range cls {
				switch c {
				case clsInt:
					ni++
				case clsSse:
					ns++
				}
			}
			if intRegs >= ni && sseRegs >= ns {
				intRegs -= ni
				sseRegs -= ns
			} else if arg.Layout.IsAggregate() {
				ok = false
			}
		}
		if !ok {
			if isArg {
				arg.PassByStackOffset(0, false)
			} else {
				arg.MakeIndirect()
				if intRegs != 6 {
					base.Bugf("layout: x86_64 sret after registers were used")
				}
				intRegs--
			}
			return
		}
		if arg.Layout.IsAggregate() {
			arg.CastTo(x86CastTarget(cls[:], arg.Layout.Size))
		} else if isArg {
			arg.ExtendIntegerWidthTo(32)
		}
		if !isArg && arg.Layout.BackendRepr.IsBool() {
			arg.ExtendIntegerWidthTo(8)
		}
	}
	if !fnAbi.Ret.IsIgnore() {
		argOrRet(&fnAbi.Ret, false)
	}
	for i := range fnAbi.Args {
		if fnAbi.Args[i].IsIgnore() {
			continue
		}
		argOrRet(&fnAbi.Args[i], true)
	}
}

// AdjustForRustAbi applies the Rust ABI adjustments for x86_64 (rustc
// FnAbi::adjust_for_rust_abi): bools zero-extended, return values larger
// than two pointers returned through memory, small aggregates cast to an
// integer register, SIMD vectors always passed and returned indirectly
// (rustc's can_pass_simd_directly is false for gorustc: the backend has no
// vector registers).
func AdjustForRustAbi(fnAbi *FnAbi) {
	adjust := func(arg *ArgAbi, isRet bool) {
		if arg.Mode.Kind == PassIgnore || arg.Mode.Kind == PassCast {
			return
		}
		r := arg.Layout.BackendRepr
		if arg.Mode.Kind == PassDirect && r.Kind == ReprScalar {
			if r.A.IsBool() {
				arg.Mode.Attrs.SetExt(ExtZext)
			}
		} else if arg.Mode.Kind == PassPair && r.Kind == ReprScalarPair {
			if r.A.IsBool() {
				arg.Mode.Attrs.SetExt(ExtZext)
			}
			if r.B.IsBool() {
				arg.Mode.Attrs2.SetExt(ExtZext)
			}
		}
		if isRet && arg.Layout.Size > DL.PointerSize*2 && r.Kind != ReprSimdVector {
			arg.MakeIndirect()
			return
		}
		switch r.Kind {
		case ReprMemory:
			if !(arg.Mode.Kind == PassIndirect && !arg.Mode.OnStack || arg.Mode.Kind == PassIndirectUnsized) {
				base.Bugf("layout: aggregate argument not passed indirectly: %v", arg.Mode)
			}
			size := arg.Layout.Size
			if arg.Layout.IsSized() && size <= DL.PointerSize {
				arg.CastTo(CastFromReg(Reg{RegInteger, size}))
			} else if fnAbi.Conv == CanonRustTail && !isRet {
				arg.PassByStackOffset(0, false)
			}
		case ReprSimdVector:
			arg.MakeIndirect()
		}
	}
	for i := range fnAbi.Args {
		adjust(&fnAbi.Args[i], false)
	}
	adjust(&fnAbi.Ret, true)
}
