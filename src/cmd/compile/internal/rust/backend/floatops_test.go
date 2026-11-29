package backend

import (
	"math"
	"testing"
)

// fval decodes raw input bits of float type t as a float64 (exact).
func fval(t Type, b uint64) float64 {
	if t == F32 {
		return float64(math.Float32frombits(uint32(b)))
	}
	return math.Float64frombits(b)
}

// fbits encodes x as raw bits of float type t (rounding to t).
func fbits(t Type, x float64) uint64 {
	if t == F32 {
		return uint64(math.Float32bits(float32(x)))
	}
	return math.Float64bits(x)
}

func satS(x float64, bits int64) uint64 {
	lo, hi := -math.Ldexp(1, int(bits-1)), math.Ldexp(1, int(bits-1))
	switch {
	case math.IsNaN(x):
		return 0
	case x >= hi:
		return uint64(int64(1)<<(bits-1) - 1)
	case x < lo:
		return uint64(int64(-1) << (bits - 1))
	}
	return uint64(int64(x))
}

func satU(x float64, bits int64) uint64 {
	hi := math.Ldexp(1, int(bits))
	switch {
	case math.IsNaN(x) || x <= -1:
		return 0
	case x >= hi:
		if bits == 64 {
			return math.MaxUint64
		}
		return 1<<bits - 1
	case x < 0:
		return 0
	}
	if x >= math.Ldexp(1, 63) {
		return uint64(x-math.Ldexp(1, 63)) | 1<<63
	}
	return uint64(int64(x))
}

// inRange returns the inputs of t that convert to an integer of the given
// width without overflow (for unchecked conversions).
func inRange(t Type, bits int64, signed bool) []uint64 {
	var out []uint64
	for _, b := range inputsFor(t) {
		x := math.Trunc(fval(t, b))
		lo, hi := 0.0, math.Ldexp(1, int(bits))
		if signed {
			lo, hi = -math.Ldexp(1, int(bits-1)), math.Ldexp(1, int(bits-1))
		}
		if x >= lo && x < hi {
			out = append(out, b)
		}
	}
	return out
}

func floatCases() []opCase {
	var cs []opCase
	for _, t := range []Type{F32, F64} {
		t := t
		round := func(x float64) uint64 { return fbits(t, x) }
		bin := func(name string, f func(fb *FunctionBuilder, a, b Value) Value, ev func(a, b float64) float64) {
			cs = append(cs, opCase{name: name + t.String(), args: []Type{t, t}, results: []Type{t},
				build: func(fb *FunctionBuilder, a []Value) []Value { return []Value{f(fb, a[0], a[1])} },
				eval: func(a []uint64) []uint64 {
					x, y := fval(t, a[0]), fval(t, a[1])
					if t == F32 {
						return []uint64{uint64(math.Float32bits(float32(ev(x, y))))}
					}
					return []uint64{math.Float64bits(ev(x, y))}
				}})
		}
		if t == F32 {
			// Go evaluates float32 arithmetic in float32.
			bin32 := func(name string, f func(fb *FunctionBuilder, a, b Value) Value, ev func(a, b float32) float32) {
				cs = append(cs, opCase{name: name + "f32", args: []Type{t, t}, results: []Type{t},
					build: func(fb *FunctionBuilder, a []Value) []Value { return []Value{f(fb, a[0], a[1])} },
					eval: func(a []uint64) []uint64 {
						return []uint64{uint64(math.Float32bits(ev(math.Float32frombits(uint32(a[0])), math.Float32frombits(uint32(a[1])))))}
					}})
			}
			bin32("fadd", (*FunctionBuilder).Fadd, func(a, b float32) float32 { return a + b })
			bin32("fsub", (*FunctionBuilder).Fsub, func(a, b float32) float32 { return a - b })
			bin32("fmul", (*FunctionBuilder).Fmul, func(a, b float32) float32 { return a * b })
			bin32("fdiv", (*FunctionBuilder).Fdiv, func(a, b float32) float32 { return a / b })
		} else {
			bin("fadd", (*FunctionBuilder).Fadd, func(a, b float64) float64 { return a + b })
			bin("fsub", (*FunctionBuilder).Fsub, func(a, b float64) float64 { return a - b })
			bin("fmul", (*FunctionBuilder).Fmul, func(a, b float64) float64 { return a * b })
			bin("fdiv", (*FunctionBuilder).Fdiv, func(a, b float64) float64 { return a / b })
		}
		// Sign manipulation works on bits (including NaN signs).
		signBit := uint64(1) << 63
		if t == F32 {
			signBit = 1 << 31
		}
		bits := func(name string, args int, f func(fb *FunctionBuilder, a []Value) Value, ev func(a []uint64) uint64) {
			ts := []Type{t, t}[:args]
			cs = append(cs, opCase{name: name + t.String(), args: ts, results: []Type{I64},
				build: func(fb *FunctionBuilder, a []Value) []Value {
					r := f(fb, a)
					if t == F32 {
						return []Value{fb.Uextend(I64, fb.Bitcast(I32, r))}
					}
					return []Value{fb.Bitcast(I64, r)}
				},
				eval: func(a []uint64) []uint64 { return []uint64{ev(a)} }})
		}
		bits("fneg", 1, func(fb *FunctionBuilder, a []Value) Value { return fb.Fneg(a[0]) }, func(a []uint64) uint64 { return a[0] ^ signBit })
		bits("fabs", 1, func(fb *FunctionBuilder, a []Value) Value { return fb.Fabs(a[0]) }, func(a []uint64) uint64 { return a[0] &^ signBit })
		bits("copysign", 2, func(fb *FunctionBuilder, a []Value) Value { return fb.Copysign(a[0], a[1]) },
			func(a []uint64) uint64 { return a[0]&^signBit | a[1]&signBit })
		bits("fselect", 2, func(fb *FunctionBuilder, a []Value) Value {
			return fb.Select(fb.Fcmp(FloatLt, a[0], a[1]), a[0], a[1])
		}, func(a []uint64) uint64 {
			if fval(t, a[0]) < fval(t, a[1]) {
				return a[0]
			}
			return a[1]
		})
		cs = append(cs, opCase{name: "sqrt" + t.String(), args: []Type{t}, results: []Type{t},
			build: func(fb *FunctionBuilder, a []Value) []Value { return []Value{fb.Sqrt(a[0])} },
			eval:  func(a []uint64) []uint64 { return []uint64{round(math.Sqrt(fval(t, a[0])))} }})
		for cc, ev := range map[FloatCC]func(a, b float64) bool{
			FloatEq: func(a, b float64) bool { return a == b },
			FloatNe: func(a, b float64) bool { return a != b && !math.IsNaN(a) && !math.IsNaN(b) },
			FloatLt: func(a, b float64) bool { return a < b }, FloatLe: func(a, b float64) bool { return a <= b },
			FloatGt: func(a, b float64) bool { return a > b }, FloatGe: func(a, b float64) bool { return a >= b },
			FloatOrd: func(a, b float64) bool { return !math.IsNaN(a) && !math.IsNaN(b) },
			FloatUno: func(a, b float64) bool { return math.IsNaN(a) || math.IsNaN(b) },
			FloatUeq: func(a, b float64) bool { return !(a < b || a > b) },
			FloatUne: func(a, b float64) bool { return a != b },
			FloatUlt: func(a, b float64) bool { return !(a >= b) }, FloatUle: func(a, b float64) bool { return !(a > b) },
			FloatUgt: func(a, b float64) bool { return !(a <= b) }, FloatUge: func(a, b float64) bool { return !(a < b) },
		} {
			cc, ev := cc, ev
			cs = append(cs, opCase{name: "fcmp" + t.String(), args: []Type{t, t}, results: []Type{I8, I32},
				build: func(fb *FunctionBuilder, a []Value) []Value {
					c := fb.Fcmp(cc, a[0], a[1])
					yes, no, join := fb.CreateBlock(), fb.CreateBlock(), fb.CreateBlock()
					r := fb.DeclareVar(I32)
					fb.Brif(c, yes, no)
					fb.SwitchToBlock(yes)
					fb.Def(r, fb.Iconst(I32, 5))
					fb.Jump(join)
					fb.SwitchToBlock(no)
					fb.Def(r, fb.Iconst(I32, 6))
					fb.Jump(join)
					fb.SwitchToBlock(join)
					return []Value{c, fb.Use(r)}
				},
				eval: func(a []uint64) []uint64 {
					if ev(fval(t, a[0]), fval(t, a[1])) {
						return []uint64{1, 5}
					}
					return []uint64{0, 6}
				}})
		}
		for _, it := range []Type{I8, I16, I32, I64} {
			it := it
			n := it.Bits()
			cs = append(cs, opCase{name: "fsat" + t.String() + it.String(), args: []Type{t}, results: []Type{it, it},
				build: func(fb *FunctionBuilder, a []Value) []Value {
					return []Value{fb.FcvtToSintSat(it, a[0]), fb.FcvtToUintSat(it, a[0])}
				},
				eval: func(a []uint64) []uint64 { x := fval(t, a[0]); return []uint64{satS(x, n), satU(x, n)} }})
			cs = append(cs, opCase{name: "ftosi" + t.String() + it.String(), args: []Type{t}, results: []Type{it},
				inputs: [][]uint64{inRange(t, n, true)},
				build:  func(fb *FunctionBuilder, a []Value) []Value { return []Value{fb.FcvtToSint(it, a[0])} },
				eval:   func(a []uint64) []uint64 { return []uint64{uint64(int64(fval(t, a[0])))} }})
			cs = append(cs, opCase{name: "ftoui" + t.String() + it.String(), args: []Type{t}, results: []Type{it},
				inputs: [][]uint64{inRange(t, n, false)},
				build:  func(fb *FunctionBuilder, a []Value) []Value { return []Value{fb.FcvtToUint(it, a[0])} },
				eval:   func(a []uint64) []uint64 { return []uint64{satU(fval(t, a[0]), n)} }})
			cs = append(cs, opCase{name: "itof" + it.String() + t.String(), args: []Type{it}, results: []Type{t, t},
				build: func(fb *FunctionBuilder, a []Value) []Value {
					return []Value{fb.FcvtFromSint(t, a[0]), fb.FcvtFromUint(t, a[0])}
				},
				eval: func(a []uint64) []uint64 {
					s := sx(it, a[0])
					if t == F32 {
						return []uint64{uint64(math.Float32bits(float32(s))), uint64(math.Float32bits(float32(a[0])))}
					}
					return []uint64{math.Float64bits(float64(s)), math.Float64bits(float64(a[0]))}
				}})
		}
	}
	cs = append(cs, opCase{name: "fpromote", args: []Type{F32}, results: []Type{F64},
		build: func(fb *FunctionBuilder, a []Value) []Value { return []Value{fb.Fpromote(a[0])} },
		eval: func(a []uint64) []uint64 {
			return []uint64{math.Float64bits(float64(math.Float32frombits(uint32(a[0]))))}
		}})
	cs = append(cs, opCase{name: "fdemote", args: []Type{F64}, results: []Type{F32},
		build: func(fb *FunctionBuilder, a []Value) []Value { return []Value{fb.Fdemote(a[0])} },
		eval: func(a []uint64) []uint64 {
			return []uint64{uint64(math.Float32bits(float32(math.Float64frombits(a[0]))))}
		}})
	cs = append(cs, opCase{name: "bitcast64", args: []Type{I64}, results: []Type{F64, I64},
		build: func(fb *FunctionBuilder, a []Value) []Value {
			f := fb.Bitcast(F64, a[0])
			return []Value{f, fb.Bitcast(I64, fb.Fadd(f, fb.Fconst64(0)))}
		},
		eval: func(a []uint64) []uint64 {
			return []uint64{a[0], math.Float64bits(math.Float64frombits(a[0]) + 0)}
		}})
	cs = append(cs, opCase{name: "bitcast32", args: []Type{I32}, results: []Type{F32, I32},
		build: func(fb *FunctionBuilder, a []Value) []Value {
			f := fb.Bitcast(F32, a[0])
			return []Value{f, fb.Bitcast(I32, fb.Fmul(f, fb.Fconst32(1)))}
		},
		eval: func(a []uint64) []uint64 {
			f := math.Float32frombits(uint32(a[0]))
			return []uint64{a[0], uint64(math.Float32bits(f * 1))}
		}})
	return cs
}

func TestFloatOps(t *testing.T) {
	runOpSuite(t, floatCases())
}

func TestLibmFloatOps(t *testing.T) {
	var cs []opCase
	for _, ft := range []Type{F32, F64} {
		ft := ft
		un := func(name string, f func(fb *FunctionBuilder, a Value) Value, ev func(float64) float64) {
			cs = append(cs, opCase{name: name + ft.String(), args: []Type{ft}, results: []Type{ft},
				build: func(fb *FunctionBuilder, a []Value) []Value { return []Value{f(fb, a[0])} },
				eval:  func(a []uint64) []uint64 { return []uint64{fbits(ft, ev(fval(ft, a[0])))} }})
		}
		un("floor", (*FunctionBuilder).Floor, math.Floor)
		un("ceil", (*FunctionBuilder).Ceil, math.Ceil)
		un("trunc", (*FunctionBuilder).Trunc, math.Trunc)
		un("round", (*FunctionBuilder).Round, math.Round)
		un("nearest", (*FunctionBuilder).Nearest, math.RoundToEven)
		cs = append(cs, opCase{name: "fmin" + ft.String(), args: []Type{ft, ft}, results: []Type{ft},
			build: func(fb *FunctionBuilder, a []Value) []Value { return []Value{fb.Fmin(a[0], a[1])} },
			eval: func(a []uint64) []uint64 {
				x, y := fval(ft, a[0]), fval(ft, a[1])
				switch {
				case math.IsNaN(x):
					return []uint64{a[1]}
				case math.IsNaN(y):
					return []uint64{a[0]}
				case x == y: // ±0: IEEE allows either; glibc returns the second
					return []uint64{a[1]}
				}
				return []uint64{fbits(ft, math.Min(x, y))}
			}})
	}
	runOpSuite(t, cs)
}
