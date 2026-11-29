package backend

import (
	"encoding/binary"
	"fmt"
	"math"
	"testing"
)

// The op suite checks instructions against Go reference implementations.
// Each case is compiled into a RustCall function; a generated driver loops
// over every combination of inputs (loaded at run time from writable data,
// so nothing is constant folded), calls the case and stores its results
// into a buffer that main writes to stdout.

type opCase struct {
	name    string
	args    []Type
	results []Type
	build   func(fb *FunctionBuilder, a []Value) []Value
	eval    func(a []uint64) []uint64 // inputs and results as raw bits (zero-extended)
	inputs  [][]uint64                // optional per-argument input override
}

var intInputs = []uint64{
	0, 1, 2, 3, 5, 7, 8, 15, 16, 31, 32, 63, 64, 100,
	0x7f, 0x80, 0xff, 0x100, 0x7fff, 0x8000, 0xffff, 0x10000,
	0x7fffffff, 0x80000000, 0xffffffff, 0x100000000,
	0x7fffffffffffffff, 0x8000000000000000, 0xfffffffffffffffe, 0xffffffffffffffff,
	0x123456789abcdef0, 0xdeadbeefcafebabe, 0x5555555555555555, 0xfffffffffffff000,
}

var f64Inputs = func() []uint64 {
	vals := []float64{0, math.Copysign(0, -1), 1, -1, 0.5, -0.5, 1.5, -1.5, 2.5, 3.75, -7.25, 100.9, -100.9,
		127.5, 128, 255.9, 256, -128.5, -129, 32767.9, 32768, 65535.5, 65536, -32769,
		2147483647.5, 2147483648, 4294967295.5, 4294967296, -2147483648.9, -2147483649,
		9.2233720368547748e18, 9.223372036854775807e18, 1.8446744073709550e19, 1.8446744073709552e19, -9.223372036854775808e18, -9.3e18,
		1e300, -1e300, 1e-300, math.SmallestNonzeroFloat64, math.MaxFloat64,
		math.Inf(1), math.Inf(-1), math.NaN(), -math.NaN(), 3.4028234663852886e38, 1e39}
	out := make([]uint64, len(vals))
	for i, v := range vals {
		out[i] = math.Float64bits(v)
	}
	return out
}()

var f32Inputs = func() []uint64 {
	var out []uint64
	seen := map[uint32]bool{}
	for _, b := range f64Inputs {
		f := float32(math.Float64frombits(b))
		if math.IsNaN(math.Float64frombits(b)) {
			f = float32(math.Float64frombits(b)) // keep sign of NaN
		}
		bits := math.Float32bits(f)
		if !seen[bits] {
			seen[bits] = true
			out = append(out, uint64(bits))
		}
	}
	out = append(out, uint64(math.Float32bits(16777216)), uint64(math.Float32bits(16777217.0)), uint64(math.Float32bits(math.MaxFloat32)))
	return out
}()

func inputsFor(t Type) []uint64 {
	switch t {
	case F64:
		return f64Inputs
	case F32:
		return f32Inputs
	}
	return intInputs
}

// runOpSuite compiles and runs the cases, comparing against eval.
func runOpSuite(t *testing.T, cases []opCase) {
	t.Helper()
	m := NewModule(Options{})
	tables := map[Type]*Symbol{}
	tableFor := func(ty Type) *Symbol {
		if s := tables[ty]; s != nil {
			return s
		}
		vals := inputsFor(ty)
		buf := make([]byte, len(vals)*int(ty.Size()))
		for i, v := range vals {
			switch ty.Size() {
			case 1:
				buf[i] = byte(v)
			case 2:
				binary.LittleEndian.PutUint16(buf[2*i:], uint16(v))
			case 4:
				binary.LittleEndian.PutUint32(buf[4*i:], uint32(v))
			case 8:
				binary.LittleEndian.PutUint64(buf[8*i:], v)
			}
		}
		s := m.DeclareData(fmt.Sprintf("inputs_%v", ty), Local, Default)
		if err := m.DefineData(s, DataDef{Bytes: buf, Align: 8, Writable: true}); err != nil {
			t.Fatal(err)
		}
		tables[ty] = s
		return s
	}
	type layout struct {
		inputs [][]uint64
		start  int // first result slot
		n      int // number of result slots
	}
	var lays []layout
	total := 0
	for _, c := range cases {
		ins := make([][]uint64, len(c.args))
		count := 1
		for i, a := range c.args {
			ins[i] = inputsFor(a)
			if c.inputs != nil && c.inputs[i] != nil {
				ins[i] = c.inputs[i]
			}
			count *= len(ins[i])
		}
		lays = append(lays, layout{inputs: ins, start: total, n: count * len(c.results)})
		total += count * len(c.results)
	}
	out := m.DeclareData("results", Local, Default)
	if err := m.DefineData(out, DataDef{Size: int64(total * 8), Align: 16, Writable: true, ZeroInit: true}); err != nil {
		t.Fatal(err)
	}
	sigDriver := NewSignature(RustCall, nil, nil, false)
	var drivers []*Symbol
	for ci, c := range cases {
		lay := lays[ci]
		params := make([]Param, len(c.args))
		for i, a := range c.args {
			params[i] = Scalar(a)
		}
		sym := m.DeclareFunc(fmt.Sprintf("case%d_%s", ci, c.name), NewSignature(RustCall, params, c.results, false), Local, Default)
		fb := m.NewFunction(sym)
		res := c.build(fb, fb.Params())
		fb.Return(res...)
		finish(t, fb)

		// Override tables for custom inputs.
		argTables := make([]*Symbol, len(c.args))
		for i, a := range c.args {
			if c.inputs != nil && c.inputs[i] != nil {
				vals := c.inputs[i]
				buf := make([]byte, len(vals)*8)
				for k, v := range vals {
					binary.LittleEndian.PutUint64(buf[8*k:], v)
				}
				s := m.DeclareData(fmt.Sprintf("inputs_c%d_%d", ci, i), Local, Default)
				if err := m.DefineData(s, DataDef{Bytes: buf, Align: 8, Writable: true}); err != nil {
					t.Fatal(err)
				}
				argTables[i] = s
			} else {
				argTables[i] = tableFor(a)
			}
		}
		drv := m.DeclareFunc(fmt.Sprintf("drive%d", ci), sigDriver, Local, Default)
		db := m.NewFunction(drv)
		idxVars := make([]Variable, len(c.args))
		slot := db.DeclareVar(I64)
		db.Def(slot, db.Iconst(I64, int64(lay.start)))
		heads := make([]*Block, len(c.args))
		exits := make([]*Block, len(c.args))
		var argVals []Value
		for i, a := range c.args {
			idxVars[i] = db.DeclareVar(I64)
			db.Def(idxVars[i], db.Iconst(I64, 0))
			heads[i], exits[i] = db.CreateBlock(), db.CreateBlock()
			body := db.CreateBlock()
			db.Jump(heads[i])
			db.SwitchToBlock(heads[i])
			db.Brif(db.Icmp(IntULt, db.Use(idxVars[i]), db.Iconst(I64, int64(len(lay.inputs[i])))), body, exits[i])
			db.SwitchToBlock(body)
			stride := a.Size()
			if c.inputs != nil && c.inputs[i] != nil {
				stride = 8
			}
			addr := db.Iadd(db.PtrToInt(db.SymbolAddr(argTables[i], 0)), db.Imul(db.Use(idxVars[i]), db.Iconst(I64, stride)))
			var v Value
			if stride == 8 && a.Size() < 8 && !a.IsFloat() {
				v = db.Ireduce(a, db.Load(I64, db.IntToPtr(addr), 0))
			} else {
				v = db.Load(a, db.IntToPtr(addr), 0)
			}
			argVals = append(argVals, v)
		}
		rs := db.Call(sym, argVals...)
		base := db.SymbolAddr(out, 0)
		for _, r := range rs {
			var x Value
			switch r.Type() {
			case F64:
				x = db.Bitcast(I64, r)
			case F32:
				x = db.Uextend(I64, db.Bitcast(I32, r))
			default:
				x = db.Uextend(I64, r)
			}
			addr := db.Iadd(db.PtrToInt(base), db.Imul(db.Use(slot), db.Iconst(I64, 8)))
			db.Store(x, db.IntToPtr(addr), 0)
			db.Def(slot, db.Iadd(db.Use(slot), db.Iconst(I64, 1)))
		}
		for i := len(c.args) - 1; i >= 0; i-- {
			db.Def(idxVars[i], db.Iadd(db.Use(idxVars[i]), db.Iconst(I64, 1)))
			db.Jump(heads[i])
			db.SwitchToBlock(exits[i])
		}
		db.Return()
		finish(t, db)
		drivers = append(drivers, drv)
	}
	write := m.DeclareFunc("write", NewSignature(CCall, []Param{Scalar(I32), Scalar(Ptr), Scalar(I64)}, []Type{I64}, false), Global, Default)
	mainSym := m.DeclareFunc("main", sigMain, Global, Default)
	fb := m.NewFunction(mainSym)
	for _, d := range drivers {
		fb.Call(d)
	}
	fb.Call(write, fb.Iconst(I32, 1), fb.SymbolAddr(out, 0), fb.Iconst(I64, int64(total*8)))
	fb.Return(fb.Iconst(I32, 0))
	finish(t, fb)

	p := newProgram(t)
	p.addModule(m)
	got, code := p.run()
	if code != 0 || len(got) != total*8 {
		t.Fatalf("exit %d, %d bytes of output, want %d", code, len(got), total*8)
	}
	failures := 0
	for ci, c := range cases {
		lay := lays[ci]
		k := lay.start
		idx := make([]int, len(c.args))
		for {
			in := make([]uint64, len(c.args))
			for i := range c.args {
				in[i] = lay.inputs[i][idx[i]]
				if !c.args[i].IsFloat() {
					in[i] &= mask(c.args[i])
				}
			}
			want := c.eval(in)
			for ri, rt := range c.results {
				g := binary.LittleEndian.Uint64([]byte(got[8*k:]))
				w := want[ri]
				if !rt.IsFloat() {
					w &= mask(rt)
				}
				if g != w && !(isNaNBits(rt, g) && isNaNBits(rt, w)) {
					failures++
					if failures <= 40 {
						t.Errorf("%s(%v) result %d: got %#x, want %#x", c.name, fmtIn(c.args, in), ri, g, w)
					}
				}
				k++
			}
			// next input combination (last argument varies fastest)
			i := len(idx) - 1
			for i >= 0 {
				idx[i]++
				if idx[i] < len(lay.inputs[i]) {
					break
				}
				idx[i] = 0
				i--
			}
			if i < 0 {
				break
			}
		}
	}
	if failures > 0 {
		t.Fatalf("%d mismatches", failures)
	}
}

func fmtIn(ts []Type, in []uint64) string {
	s := ""
	for i, v := range in {
		if i > 0 {
			s += ", "
		}
		switch ts[i] {
		case F64:
			s += fmt.Sprint(math.Float64frombits(v))
		case F32:
			s += fmt.Sprint(math.Float32frombits(uint32(v)))
		default:
			s += fmt.Sprintf("%#x", v)
		}
	}
	return s
}

func isNaNBits(t Type, b uint64) bool {
	switch t {
	case F64:
		return math.IsNaN(math.Float64frombits(b))
	case F32:
		return math.IsNaN(float64(math.Float32frombits(uint32(b))))
	}
	return false
}

func mask(t Type) uint64 {
	if t.Size() >= 8 {
		return ^uint64(0)
	}
	return 1<<t.Bits() - 1
}

// sx sign-extends the low bits of x of type t.
func sx(t Type, x uint64) int64 {
	s := 64 - t.Bits()
	return int64(x<<s) >> s
}

func b2u(b bool) uint64 {
	if b {
		return 1
	}
	return 0
}
