package backend

import (
	"encoding/binary"
	"sync"

	"cmd/compile/internal/abi"
	"cmd/compile/internal/ir"
	"cmd/compile/internal/types"
	"cmd/internal/obj"
)

// SSA-backend register numbers of the amd64 registers used by the calling
// conventions (ssa/_gen/AMD64Ops.go order).
const (
	regAX  = 0
	regCX  = 1
	regDX  = 2
	regBX  = 3
	regSI  = 6
	regDI  = 7
	regR8  = 8
	regR9  = 9
	regR12 = 12
	regR13 = 13
	regX0  = 16
)

// Registers the Go register allocator may use that SysV requires a callee
// to preserve. RBP is the frame pointer (saved by the prologue), R14 (the Go
// g register) and R15 (reserved for GOT rewrites under -dynlink, which the
// backend never triggers) are never allocated.
var calleeSavedAllocatable = []int8{regBX, regR12, regR13}

func initABIs() {
	rustABI = ssaConf.ABI1
	xmm := []int8{regX0, regX0 + 1, regX0 + 2, regX0 + 3, regX0 + 4, regX0 + 5, regX0 + 6, regX0 + 7}
	cArgs := []int8{regDI, regSI, regDX, regCX, regR8, regR9}
	// Calls to C: the 7th integer "parameter register" is RAX, used only for
	// the hidden AL argument (vector register count) of variadic calls.
	cCallerABI = abi.NewForeignABIConfig(&abi.RegMap{
		IntParams:    append(cArgs[:6:6], regAX),
		FloatParams:  xmm,
		IntResults:   []int8{regAX, regDX},
		FloatResults: xmm[:2],
	}, 0, obj.ABI0)
	// Functions defined with the C convention receive the callee-saved
	// registers as hidden parameters and hand them back as hidden results,
	// so the register allocator preserves them like any other value.
	cCalleeABI = abi.NewForeignABIConfig(&abi.RegMap{
		IntParams:    append(cArgs[:6:6], calleeSavedAllocatable...),
		FloatParams:  xmm,
		IntResults:   append([]int8{regAX, regDX}, calleeSavedAllocatable...),
		FloatResults: xmm[:2],
	}, 0, obj.ABI0)
}

const (
	cNumIntArgRegs   = 6
	cNumFloatArgRegs = 8
	cALRegIndex      = 6 // index of RAX in cCallerABI.IntParams
)

// callABIInfo is the lowering of a call (or of a function's own incoming
// parameters) under its calling convention.
type callABIInfo struct {
	info *abi.ABIParamResultInfo
	// pieces maps each Value of the flat parameter list (pairs count
	// twice) to its ABIParamAssignment index, or -1 for memory blobs.
	pieces []int
	// blobs describes ParamMemory parameters: flat value index and
	// stack offset.
	blobs []blobArg
	// vecRegs is the number of vector registers used (AL of variadic calls).
	vecRegs int
	// hiddenAL reports whether the last in-assignment is the AL count.
	hiddenAL bool

	// For the definition of a variadic function: the number of integer
	// and SSE argument registers and the stack bytes used by the named
	// parameters, and the in-assignment index of every argument register
	// (rdi..r9, then xmm0..xmm7), named or not.
	namedInt, namedFloat int
	namedStack           int64
	argRegParams         []int
}

type blobArg struct {
	value       int
	off         int64
	size, align int64
}

// classifyC lays out a C-convention parameter and result list. extra are
// the types of variadic arguments (passed as scalars). For callee, the
// layout includes the hidden callee-saved register parameters and results
// (see cCalleeABI); otherwise variadic calls get the hidden AL argument.
func classifyC(sig *Signature, extra []Type, callee bool) *callABIInfo {
	conf := cCallerABI
	if callee {
		conf = cCalleeABI
	}
	nInt := len(conf.RegMap().IntParams)
	ci := &callABIInfo{}
	var in []abi.ABIParamAssignment
	usedInt, usedFloat := 0, 0
	var off int64
	alloc := func(t Type) (abi.RegIndex, bool) {
		if t.IsFloat() {
			if usedFloat < cNumFloatArgRegs {
				usedFloat++
				return abi.RegIndex(nInt + usedFloat - 1), true
			}
			return 0, false
		}
		if usedInt < cNumIntArgRegs {
			usedInt++
			return abi.RegIndex(usedInt - 1), true
		}
		return 0, false
	}
	stackSlot := func(t Type) {
		off = types.RoundUp(off, 8)
		in = append(in, abi.NewABIParamAssignment(goTypes[t], nil, nil, int32(off)))
		off += 8
	}
	scalar := func(t Type) {
		ci.pieces = append(ci.pieces, len(in))
		if r, ok := alloc(t); ok {
			in = append(in, abi.NewABIParamAssignment(goTypes[t], nil, []abi.RegIndex{r}, 0))
			return
		}
		stackSlot(t)
	}
	params := sig.Params
	for _, p := range params {
		switch p.Kind {
		case ParamScalar:
			scalar(p.T)
		case ParamPair:
			needInt, needFloat := 0, 0
			for _, t := range []Type{p.T, p.T2} {
				if t.IsFloat() {
					needFloat++
				} else {
					needInt++
				}
			}
			ci.pieces = append(ci.pieces, len(in), len(in)+1)
			if usedInt+needInt <= cNumIntArgRegs && usedFloat+needFloat <= cNumFloatArgRegs {
				for _, t := range []Type{p.T, p.T2} {
					r, _ := alloc(t)
					in = append(in, abi.NewABIParamAssignment(goTypes[t], nil, []abi.RegIndex{r}, 0))
				}
			} else {
				align := p.Align
				if align < 8 {
					align = 8
				}
				off = types.RoundUp(off, align)
				stackSlot(p.T)
				stackSlot(p.T2)
			}
		case ParamMemory:
			align := max(p.Align, 8)
			off = types.RoundUp(off, align)
			ci.blobs = append(ci.blobs, blobArg{value: len(ci.pieces), off: off, size: p.Size, align: p.Align})
			ci.pieces = append(ci.pieces, -1)
			off += types.RoundUp(p.Size, 8)
		}
	}
	for _, t := range extra {
		scalar(t)
	}
	ci.vecRegs = usedFloat
	if callee && sig.Variadic {
		// The register save area needs every argument register: the
		// unnamed ones become hidden parameters.
		ci.namedInt, ci.namedFloat, ci.namedStack = usedInt, usedFloat, types.RoundUp(off, 8)
		ci.argRegParams = make([]int, cNumIntArgRegs+cNumFloatArgRegs)
		for i := range ci.argRegParams {
			ci.argRegParams[i] = -1
		}
		for k, a := range in {
			if len(a.Registers) == 1 {
				r := int(a.Registers[0])
				if r >= nInt {
					r = cNumIntArgRegs + r - nInt
				}
				ci.argRegParams[r] = k
			}
		}
		for i, k := range ci.argRegParams {
			if k >= 0 {
				continue
			}
			t, r := I64, abi.RegIndex(i)
			if i >= cNumIntArgRegs {
				t, r = F64, abi.RegIndex(nInt+i-cNumIntArgRegs)
			}
			ci.argRegParams[i] = len(in)
			in = append(in, abi.NewABIParamAssignment(goTypes[t], nil, []abi.RegIndex{r}, 0))
		}
	}
	if callee {
		for i := range calleeSavedAllocatable {
			in = append(in, abi.NewABIParamAssignment(goTypes[I64], nil, []abi.RegIndex{abi.RegIndex(cNumIntArgRegs + i)}, 0))
		}
	} else if sig.Variadic {
		ci.hiddenAL = true
		in = append(in, abi.NewABIParamAssignment(goTypes[I64], nil, []abi.RegIndex{cALRegIndex}, 0))
	}

	var out []abi.ABIParamAssignment
	ri, rf := 0, 0
	for _, t := range sig.Results {
		var r abi.RegIndex
		if t.IsFloat() {
			r = abi.RegIndex(nInt + rf)
			rf++
		} else {
			r = abi.RegIndex(ri)
			ri++
		}
		out = append(out, abi.NewABIParamAssignment(goTypes[t], nil, []abi.RegIndex{r}, 0))
	}
	if callee {
		for i := range calleeSavedAllocatable {
			out = append(out, abi.NewABIParamAssignment(goTypes[I64], nil, []abi.RegIndex{abi.RegIndex(2 + i)}, 0))
		}
	}
	ci.info = abi.NewABIParamResultInfo(conf, in, out, types.RoundUp(off, 8))
	return ci
}

// classifyRust lays out a RustCall signature with Go's ABIInternal rules.
func classifyRust(sig *Signature) *callABIInfo {
	params := make([]*types.Type, len(sig.Params))
	ci := &callABIInfo{pieces: make([]int, len(sig.Params))}
	for i, p := range sig.Params {
		params[i] = goTypes[p.T]
		ci.pieces[i] = i
	}
	results := make([]*types.Type, len(sig.Results))
	for i, t := range sig.Results {
		results[i] = goTypes[t]
	}
	ci.info = rustABI.ABIAnalyzeTypes(params, results)
	return ci
}

// callInfo returns the call lowering of sig for a call with the given
// variadic argument types. Non-variadic results are cached on sig and
// shared by equal signatures; they must not be modified.
func (sig *Signature) callInfo(extra []Type) *callABIInfo {
	if sig.Conv == CCall && (sig.Variadic || len(extra) > 0) {
		return classifyC(sig, extra, false)
	}
	sig.abiOnce.Do(func() { sig.callABI = classified(sig, false) })
	return sig.callABI
}

// ownInfo returns a fresh lowering of sig for the incoming side of a
// function definition; its assignments get the function's parameter names.
func (sig *Signature) ownInfo() *callABIInfo {
	ci := *classified(sig, true)
	ci.info = ci.info.Clone()
	return &ci
}

// classifications interns the lowerings of signatures, by signature
// contents and side (caller or callee): codegen creates equal signatures
// for every call site and definition.
var classifications struct {
	mu sync.RWMutex
	m  map[string]*callABIInfo
}

// classified returns the interned lowering of the non-variadic call side
// (callee false) or definition side (callee true) of sig.
func classified(sig *Signature, callee bool) *callABIInfo {
	var buf [128]byte
	key := sig.appendKey(buf[:0], callee)
	classifications.mu.RLock()
	ci := classifications.m[string(key)]
	classifications.mu.RUnlock()
	if ci != nil {
		return ci
	}
	if sig.Conv == CCall {
		ci = classifyC(sig, nil, callee)
	} else {
		ci = classifyRust(sig)
	}
	classifications.mu.Lock()
	defer classifications.mu.Unlock()
	if c := classifications.m[string(key)]; c != nil {
		return c
	}
	if classifications.m == nil {
		classifications.m = make(map[string]*callABIInfo)
	}
	classifications.m[string(key)] = ci
	return ci
}

// appendKey appends an encoding of everything the lowering of sig depends
// on.
func (sig *Signature) appendKey(b []byte, callee bool) []byte {
	b = append(b, byte(sig.Conv), boolByte(sig.Variadic), boolByte(callee), byte(len(sig.Results)))
	for _, t := range sig.Results {
		b = append(b, byte(t))
	}
	for _, p := range sig.Params {
		b = append(b, byte(p.Kind), byte(p.T), byte(p.T2))
		if p.Kind != ParamScalar {
			b = binary.AppendUvarint(b, uint64(p.Size))
			b = binary.AppendUvarint(b, uint64(p.Align))
		}
	}
	return b
}

func boolByte(b bool) byte {
	if b {
		return 1
	}
	return 0
}

// objABI is the obj.ABI recorded on function symbols of the convention:
// the amd64 code generator re-establishes X15 = 0 around ABI0 <->
// ABIInternal transitions.
func (c CallConv) objABI() obj.ABI {
	if c == CCall {
		return obj.ABI0
	}
	return obj.ABIInternal
}

// paramName creates the ir.Name of an incoming parameter or result.
func paramName(fn *ir.Func, class ir.Class, idx int, t *types.Type) *ir.Name {
	prefix := "~p"
	if class == ir.PPARAMOUT {
		prefix = "~r"
	}
	n := ir.NewNameAt(fn.Pos(), localSym(prefix, idx), t)
	n.Class = class
	n.Curfn = fn
	fn.Dcl = append(fn.Dcl, n)
	return n
}
