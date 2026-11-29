package backend

import (
	"math/bits"
	"testing"
)

func intCases() []opCase {
	var cs []opCase
	for _, t := range []Type{I8, I16, I32, I64} {
		t := t
		W := uint(t.Bits())
		m := mask(t)
		bin := func(name string, f func(fb *FunctionBuilder, a, b Value) Value, ev func(a, b uint64) uint64) {
			cs = append(cs, opCase{name: name + t.String(), args: []Type{t, t}, results: []Type{t},
				build: func(fb *FunctionBuilder, a []Value) []Value { return []Value{f(fb, a[0], a[1])} },
				eval:  func(a []uint64) []uint64 { return []uint64{ev(a[0], a[1]) & m} }})
		}
		un := func(name string, f func(fb *FunctionBuilder, a Value) Value, ev func(a uint64) uint64) {
			cs = append(cs, opCase{name: name + t.String(), args: []Type{t}, results: []Type{t},
				build: func(fb *FunctionBuilder, a []Value) []Value { return []Value{f(fb, a[0])} },
				eval:  func(a []uint64) []uint64 { return []uint64{ev(a[0]) & m} }})
		}
		s := func(x uint64) int64 { return sx(t, x) }
		bin("add", (*FunctionBuilder).Iadd, func(a, b uint64) uint64 { return a + b })
		bin("sub", (*FunctionBuilder).Isub, func(a, b uint64) uint64 { return a - b })
		bin("mul", (*FunctionBuilder).Imul, func(a, b uint64) uint64 { return a * b })
		bin("and", (*FunctionBuilder).Band, func(a, b uint64) uint64 { return a & b })
		bin("or", (*FunctionBuilder).Bor, func(a, b uint64) uint64 { return a | b })
		bin("xor", (*FunctionBuilder).Bxor, func(a, b uint64) uint64 { return a ^ b })
		// Division by zero returns 0 here (the case guards with a branch).
		guarded := func(op func(fb *FunctionBuilder, a, b Value) Value) func(fb *FunctionBuilder, a, b Value) Value {
			return func(fb *FunctionBuilder, a, b Value) Value {
				r := fb.DeclareVar(t)
				fb.Def(r, fb.Iconst(t, 0))
				do, join := fb.CreateBlock(), fb.CreateBlock()
				fb.Brif(fb.Icmp(IntNe, b, fb.Iconst(t, 0)), do, join)
				fb.SwitchToBlock(do)
				fb.Def(r, op(fb, a, b))
				fb.Jump(join)
				fb.SwitchToBlock(join)
				return fb.Use(r)
			}
		}
		bin("udiv", guarded((*FunctionBuilder).Udiv), func(a, b uint64) uint64 {
			if b == 0 {
				return 0
			}
			return a / b
		})
		bin("urem", guarded((*FunctionBuilder).Urem), func(a, b uint64) uint64 {
			if b == 0 {
				return 0
			}
			return a % b
		})
		bin("sdiv", guarded((*FunctionBuilder).Sdiv), func(a, b uint64) uint64 {
			if b == 0 {
				return 0
			}
			if s(b) == -1 {
				return uint64(-s(a)) // MIN / -1 wraps
			}
			return uint64(s(a) / s(b))
		})
		bin("srem", guarded((*FunctionBuilder).Srem), func(a, b uint64) uint64 {
			if b == 0 || s(b) == -1 {
				return 0
			}
			return uint64(s(a) % s(b))
		})
		// Shifts: the amount (an i8) is masked to the width first, as Rust does.
		shift := func(name string, op func(fb *FunctionBuilder, a, b Value) Value, ev func(a uint64, n uint) uint64) {
			cs = append(cs, opCase{name: name + t.String(), args: []Type{t, I8}, results: []Type{t},
				build: func(fb *FunctionBuilder, a []Value) []Value {
					return []Value{op(fb, a[0], fb.Band(a[1], fb.Iconst(I8, int64(W-1))))}
				},
				eval: func(a []uint64) []uint64 { return []uint64{ev(a[0], uint(a[1])&(W-1)) & m} }})
		}
		shift("shl", (*FunctionBuilder).Ishl, func(a uint64, n uint) uint64 { return a << n })
		shift("ushr", (*FunctionBuilder).Ushr, func(a uint64, n uint) uint64 { return a >> n })
		shift("sshr", (*FunctionBuilder).Sshr, func(a uint64, n uint) uint64 { return uint64(s(a) >> n) })
		shift("rotl", (*FunctionBuilder).Rotl, func(a uint64, n uint) uint64 { return a<<n | a>>((W-n)%W) })
		shift("rotr", (*FunctionBuilder).Rotr, func(a uint64, n uint) uint64 { return a>>n | a<<((W-n)%W) })
		// Rotations by unmasked 64-bit amounts.
		cs = append(cs, opCase{name: "rotl64amt" + t.String(), args: []Type{t, I64}, results: []Type{t},
			build: func(fb *FunctionBuilder, a []Value) []Value { return []Value{fb.Rotl(a[0], a[1])} },
			eval: func(a []uint64) []uint64 {
				n := uint(a[1] % uint64(W))
				return []uint64{(a[0]<<n | a[0]>>((W-n)%W)) & m}
			}})
		un("neg", (*FunctionBuilder).Ineg, func(a uint64) uint64 { return -a })
		un("not", (*FunctionBuilder).Bnot, func(a uint64) uint64 { return ^a })
		un("bswap", (*FunctionBuilder).Bswap, func(a uint64) uint64 { return bits.ReverseBytes64(a) >> (64 - W) })
		un("clz", (*FunctionBuilder).Clz, func(a uint64) uint64 { return uint64(bits.LeadingZeros64(a) - int(64-W)) })
		un("ctz", (*FunctionBuilder).Ctz, func(a uint64) uint64 {
			if a == 0 {
				return uint64(W)
			}
			return uint64(bits.TrailingZeros64(a))
		})
		un("popcnt", (*FunctionBuilder).Popcnt, func(a uint64) uint64 { return uint64(bits.OnesCount64(a)) })
		un("bitrev", (*FunctionBuilder).Bitrev, func(a uint64) uint64 { return bits.Reverse64(a) >> (64 - W) })
		for cc, ev := range map[IntCC]func(a, b uint64) bool{
			IntEq: func(a, b uint64) bool { return a == b }, IntNe: func(a, b uint64) bool { return a != b },
			IntSLt: func(a, b uint64) bool { return s(a) < s(b) }, IntSLe: func(a, b uint64) bool { return s(a) <= s(b) },
			IntSGt: func(a, b uint64) bool { return s(a) > s(b) }, IntSGe: func(a, b uint64) bool { return s(a) >= s(b) },
			IntULt: func(a, b uint64) bool { return a < b }, IntULe: func(a, b uint64) bool { return a <= b },
			IntUGt: func(a, b uint64) bool { return a > b }, IntUGe: func(a, b uint64) bool { return a >= b },
		} {
			cc, ev := cc, ev
			cs = append(cs, opCase{name: "icmp" + t.String(), args: []Type{t, t}, results: []Type{I8},
				build: func(fb *FunctionBuilder, a []Value) []Value { return []Value{fb.Icmp(cc, a[0], a[1])} },
				eval:  func(a []uint64) []uint64 { return []uint64{b2u(ev(a[0], a[1]))} }})
			// The comparison result used as a branch condition and in arithmetic.
			cs = append(cs, opCase{name: "icmpsel" + t.String(), args: []Type{t, t}, results: []Type{t, I32},
				build: func(fb *FunctionBuilder, a []Value) []Value {
					c := fb.Icmp(cc, a[0], a[1])
					yes, no, join := fb.CreateBlock(), fb.CreateBlock(), fb.CreateBlock()
					r := fb.DeclareVar(I32)
					fb.Brif(c, yes, no)
					fb.SwitchToBlock(yes)
					fb.Def(r, fb.Iconst(I32, 11))
					fb.Jump(join)
					fb.SwitchToBlock(no)
					fb.Def(r, fb.Iadd(fb.Uextend(I32, c), fb.Iconst(I32, 22)))
					fb.Jump(join)
					fb.SwitchToBlock(join)
					return []Value{fb.Select(c, a[0], a[1]), fb.Use(r)}
				},
				eval: func(a []uint64) []uint64 {
					if ev(a[0], a[1]) {
						return []uint64{a[0], 11}
					}
					return []uint64{a[1], 22}
				}})
		}
		for _, u := range []Type{I8, I16, I32, I64} {
			u := u
			if u.Bits() >= t.Bits() {
				cs = append(cs, opCase{name: "ext" + t.String() + u.String(), args: []Type{t}, results: []Type{u, u},
					build: func(fb *FunctionBuilder, a []Value) []Value { return []Value{fb.Uextend(u, a[0]), fb.Sextend(u, a[0])} },
					eval:  func(a []uint64) []uint64 { return []uint64{a[0], uint64(s(a[0]))} }})
			}
			if u.Bits() <= t.Bits() {
				cs = append(cs, opCase{name: "trunc" + t.String() + u.String(), args: []Type{t}, results: []Type{u},
					build: func(fb *FunctionBuilder, a []Value) []Value { return []Value{fb.Ireduce(u, a[0])} },
					eval:  func(a []uint64) []uint64 { return []uint64{a[0]} }})
			}
		}
		bin("umulhi", (*FunctionBuilder).Umulhi, func(a, b uint64) uint64 {
			hi, lo := bits.Mul64(a, b)
			return hi<<(64-W) | lo>>W
		})
		bin("smulhi", (*FunctionBuilder).Smulhi, func(a, b uint64) uint64 {
			if W == 64 {
				hi, _ := bits.Mul64(a, b)
				if s(a) < 0 {
					hi -= b
				}
				if s(b) < 0 {
					hi -= a
				}
				return hi
			}
			return uint64(s(a)*s(b)) >> W
		})
		two := func(name string, f func(fb *FunctionBuilder, a, b Value) (Value, Value), rt Type, ev func(a, b uint64) (uint64, uint64)) {
			cs = append(cs, opCase{name: name + t.String(), args: []Type{t, t}, results: []Type{t, rt},
				build: func(fb *FunctionBuilder, a []Value) []Value { x, y := f(fb, a[0], a[1]); return []Value{x, y} },
				eval:  func(a []uint64) []uint64 { x, y := ev(a[0], a[1]); return []uint64{x & m, y} }})
		}
		two("umulwide", (*FunctionBuilder).UmulWide, t, func(a, b uint64) (uint64, uint64) {
			hi, lo := bits.Mul64(a, b)
			return hi<<(64-W) | lo>>W, lo & m
		})
		two("smulwide", (*FunctionBuilder).SmulWide, t, func(a, b uint64) (uint64, uint64) {
			if W == 64 {
				hi, lo := bits.Mul64(a, b)
				if s(a) < 0 {
					hi -= b
				}
				if s(b) < 0 {
					hi -= a
				}
				return hi, lo
			}
			p := uint64(s(a) * s(b))
			return p >> W, p & m
		})
		two("uaddo", (*FunctionBuilder).UaddOverflow, I8, func(a, b uint64) (uint64, uint64) { return a + b, b2u((a+b)&m < a) })
		two("usubo", (*FunctionBuilder).UsubOverflow, I8, func(a, b uint64) (uint64, uint64) { return a - b, b2u(a < b) })
		two("saddo", (*FunctionBuilder).SaddOverflow, I8, func(a, b uint64) (uint64, uint64) {
			r := s(a) + s(b)
			return uint64(r), b2u(r != sx(t, uint64(r)) || W == 64 && (s(a) >= 0) == (s(b) >= 0) && (r >= 0) != (s(a) >= 0))
		})
		two("ssubo", (*FunctionBuilder).SsubOverflow, I8, func(a, b uint64) (uint64, uint64) {
			r := s(a) - s(b)
			return uint64(r), b2u(r != sx(t, uint64(r)) || W == 64 && (s(a) >= 0) != (s(b) >= 0) && (r >= 0) != (s(a) >= 0))
		})
		two("umulo", (*FunctionBuilder).UmulOverflow, I8, func(a, b uint64) (uint64, uint64) {
			hi, lo := bits.Mul64(a, b)
			return lo, b2u(hi != 0 || lo&^m != 0)
		})
		two("smulo", (*FunctionBuilder).SmulOverflow, I8, func(a, b uint64) (uint64, uint64) {
			if W < 64 {
				p := s(a) * s(b)
				return uint64(p), b2u(p != sx(t, uint64(p)))
			}
			hi, lo := bits.Mul64(a, b)
			if s(a) < 0 {
				hi -= b
			}
			if s(b) < 0 {
				hi -= a
			}
			return lo, b2u(hi != uint64(int64(lo)>>63))
		})
		cs = append(cs, opCase{name: "addcarry" + t.String(), args: []Type{t, t, I8}, results: []Type{t, I8},
			inputs: [][]uint64{nil, nil, {0, 1}},
			build: func(fb *FunctionBuilder, a []Value) []Value {
				x, c := fb.AddCarry(a[0], a[1], a[2])
				return []Value{x, c}
			},
			eval: func(a []uint64) []uint64 {
				if W == 64 {
					s, c := bits.Add64(a[0], a[1], a[2])
					return []uint64{s, c}
				}
				r := a[0] + a[1] + a[2]
				return []uint64{r & m, r >> W}
			}})
		cs = append(cs, opCase{name: "subborrow" + t.String(), args: []Type{t, t, I8}, results: []Type{t, I8},
			inputs: [][]uint64{nil, nil, {0, 1}},
			build: func(fb *FunctionBuilder, a []Value) []Value {
				x, c := fb.SubBorrow(a[0], a[1], a[2])
				return []Value{x, c}
			},
			eval: func(a []uint64) []uint64 {
				d, b := bits.Sub64(a[0], a[1], a[2])
				if W < 64 {
					b = b2u(a[0] < a[1]+a[2])
				}
				return []uint64{d & m, b}
			}})
	}
	return cs
}

func TestIntOps(t *testing.T) {
	runOpSuite(t, intCases())
}

// TestWideArithmetic composes 128-bit addition and multiplication from
// AddCarry and UmulWide.
func TestWideArithmetic(t *testing.T) {
	vals := []uint64{0, 1, 0xffffffffffffffff, 0x8000000000000000, 0x123456789abcdef0, 0xfedcba9876543210}
	in := [][]uint64{vals, vals, vals, vals}
	cs := []opCase{{name: "add128", args: []Type{I64, I64, I64, I64}, results: []Type{I64, I64, I8}, inputs: in,
		build: func(fb *FunctionBuilder, a []Value) []Value {
			lo, c := fb.AddCarry(a[0], a[2], fb.Iconst(I8, 0))
			hi, c2 := fb.AddCarry(a[1], a[3], c)
			return []Value{lo, hi, c2}
		},
		eval: func(a []uint64) []uint64 {
			lo, c := bits.Add64(a[0], a[2], 0)
			hi, c2 := bits.Add64(a[1], a[3], c)
			return []uint64{lo, hi, c2}
		}}, {name: "sub128", args: []Type{I64, I64, I64, I64}, results: []Type{I64, I64, I8}, inputs: in,
		build: func(fb *FunctionBuilder, a []Value) []Value {
			lo, b := fb.SubBorrow(a[0], a[2], fb.Iconst(I8, 0))
			hi, b2 := fb.SubBorrow(a[1], a[3], b)
			return []Value{lo, hi, b2}
		},
		eval: func(a []uint64) []uint64 {
			lo, b := bits.Sub64(a[0], a[2], 0)
			hi, b2 := bits.Sub64(a[1], a[3], b)
			return []uint64{lo, hi, b2}
		}}, {name: "mul128", args: []Type{I64, I64, I64, I64}, results: []Type{I64, I64}, inputs: in,
		build: func(fb *FunctionBuilder, a []Value) []Value {
			// (ahi:alo) * (bhi:blo) mod 2^128
			hi, lo := fb.UmulWide(a[0], a[2])
			hi = fb.Iadd(hi, fb.Imul(a[0], a[3]))
			hi = fb.Iadd(hi, fb.Imul(a[1], a[2]))
			return []Value{lo, hi}
		},
		eval: func(a []uint64) []uint64 {
			hi, lo := bits.Mul64(a[0], a[2])
			hi += a[0]*a[3] + a[1]*a[2]
			return []uint64{lo, hi}
		}}}
	runOpSuite(t, cs)
}
