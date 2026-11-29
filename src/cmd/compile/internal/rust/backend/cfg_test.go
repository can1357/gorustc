package backend

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
)

// TestCFGShapes compiles unusual control flow shapes and runs those that
// terminate.
func TestCFGShapes(t *testing.T) {
	m := NewModule(Options{})
	printf := m.DeclareFunc("printf", sigPrintf, Global, Default)
	fmtD := cstring(t, m, "fmt_d", "%lld\n")
	sigV := NewSignature(RustCall, nil, nil, false)
	sigI := NewSignature(RustCall, []Param{Scalar(I64)}, []Type{I64}, false)
	define := func(name string, sig *Signature, body func(fb *FunctionBuilder)) *Symbol {
		s := m.DeclareFunc(name, sig, Local, Default)
		fb := m.NewFunction(s)
		body(fb)
		finish(t, fb)
		return s
	}
	// fn pa() -> ! { loop {} }: entry jumps to a block jumping to itself.
	spin := define("spin", sigV, func(fb *FunctionBuilder) {
		l := fb.CreateBlock()
		fb.Jump(l)
		fb.SwitchToBlock(l)
		fb.Jump(l)
	})
	// The entry block itself as the loop.
	define("spin_entry", sigV, func(fb *FunctionBuilder) { fb.Jump(fb.EntryBlock()) })
	// A self loop with a body, exited through a condition.
	selfLoop := define("self_loop", sigI, func(fb *FunctionBuilder) {
		i := fb.DeclareVar(I64)
		fb.Def(i, fb.Params()[0])
		l, done := fb.CreateBlock(), fb.CreateBlock()
		fb.Jump(l)
		fb.SwitchToBlock(l)
		fb.Def(i, fb.Iadd(fb.Use(i), fb.Iconst(I64, 3)))
		fb.Brif(fb.Icmp(IntSLt, fb.Use(i), fb.Iconst(I64, 100)), l, done)
		fb.SwitchToBlock(done)
		fb.Return(fb.Use(i))
	})
	// An unreachable block after a trap; a function that is only a trap.
	afterTrap := define("after_trap", sigI, func(fb *FunctionBuilder) {
		bad, ok, dead := fb.CreateBlock(), fb.CreateBlock(), fb.CreateBlock()
		fb.Brif(fb.Icmp(IntEq, fb.Params()[0], fb.Iconst(I64, -1)), bad, ok)
		fb.SwitchToBlock(bad)
		fb.Trap()
		fb.SwitchToBlock(dead) // never branched to
		fb.Return(fb.Iconst(I64, 5))
		fb.SwitchToBlock(ok)
		fb.Return(fb.Iadd(fb.Params()[0], fb.Iconst(I64, 1)))
	})
	define("only_unreachable", sigV, func(fb *FunctionBuilder) { fb.Unreachable() })
	// Brif whose two targets are the same block.
	sameTargets := define("same_targets", sigI, func(fb *FunctionBuilder) {
		b := fb.CreateBlock()
		v := fb.DeclareVar(I64)
		fb.Def(v, fb.Imul(fb.Params()[0], fb.Iconst(I64, 2)))
		fb.Brif(fb.Params()[0], b, b)
		fb.SwitchToBlock(b)
		fb.Return(fb.Use(v))
	})
	// Critical edges: both targets of a Brif have several predecessors,
	// with variables defined differently along each edge.
	critical := define("critical", sigI, func(fb *FunctionBuilder) {
		x := fb.Params()[0]
		v := fb.DeclareVar(I64)
		fb.Def(v, x)
		a, b, c, j1, j2 := fb.CreateBlock(), fb.CreateBlock(), fb.CreateBlock(), fb.CreateBlock(), fb.CreateBlock()
		fb.Brif(fb.Band(x, fb.Iconst(I64, 1)), a, b)
		fb.SwitchToBlock(a)
		fb.Def(v, fb.Iadd(fb.Use(v), fb.Iconst(I64, 10)))
		fb.Brif(fb.Band(x, fb.Iconst(I64, 2)), j1, j2)
		fb.SwitchToBlock(b)
		fb.Def(v, fb.Iadd(fb.Use(v), fb.Iconst(I64, 100)))
		fb.Brif(fb.Band(x, fb.Iconst(I64, 4)), j1, j2)
		fb.SwitchToBlock(j1)
		fb.Def(v, fb.Imul(fb.Use(v), fb.Iconst(I64, 3)))
		fb.Jump(c)
		fb.SwitchToBlock(j2)
		fb.Def(v, fb.Imul(fb.Use(v), fb.Iconst(I64, 5)))
		fb.Jump(c)
		fb.SwitchToBlock(c)
		fb.Return(fb.Use(v))
	})
	// A switch whose default is also a case target (dense and sparse).
	switchDef := define("switch_def", sigI, func(fb *FunctionBuilder) {
		x := fb.Params()[0]
		def, other := fb.CreateBlock(), fb.CreateBlock()
		var cases []SwitchCase
		for i := range 8 {
			tgt := other
			if i%3 == 0 {
				tgt = def
			}
			cases = append(cases, SwitchCase{Value: uint64(i), Target: tgt})
		}
		cases = append(cases, SwitchCase{Value: 1000, Target: def}, SwitchCase{Value: 5000, Target: other})
		fb.Switch(x, cases, def)
		fb.SwitchToBlock(def)
		fb.Return(fb.Iconst(I64, 1))
		fb.SwitchToBlock(other)
		fb.Return(fb.Iconst(I64, 2))
	})
	empty := define("empty", sigV, func(fb *FunctionBuilder) { fb.Return() })
	// Deeply nested loops with Jump back edges and no values: each level
	// runs exactly once through a flag stored in memory.
	nested := define("nested", sigV, func(fb *FunctionBuilder) {
		const depth = 12
		var heads []*Block
		for range depth {
			h := fb.CreateBlock()
			fb.Jump(h)
			fb.SwitchToBlock(h)
			heads = append(heads, h)
		}
		exit := fb.CreateBlock()
		fb.Jump(exit) // innermost body leaves immediately
		// Unreachable back edges from latch blocks to every head.
		for i := depth - 1; i >= 0; i-- {
			latch := fb.CreateBlock()
			fb.SwitchToBlock(latch)
			fb.Jump(heads[i])
		}
		fb.SwitchToBlock(exit)
		fb.Return()
	})
	sigI2 := NewSignature(RustCall, []Param{Scalar(I64)}, []Type{I64}, false)
	nestedCount := define("nested_count", sigI2, func(fb *FunctionBuilder) {
		// Three nested loops counting iterations, back edges are plain Jumps.
		n := fb.Params()[0]
		cnt := fb.DeclareVar(I64)
		fb.Def(cnt, fb.Iconst(I64, 0))
		vars := []Variable{fb.DeclareVar(I64), fb.DeclareVar(I64), fb.DeclareVar(I64)}
		var heads, bodies, exits []*Block
		for range vars {
			heads, bodies, exits = append(heads, fb.CreateBlock()), append(bodies, fb.CreateBlock()), append(exits, fb.CreateBlock())
		}
		for i, v := range vars {
			fb.Def(v, fb.Iconst(I64, 0))
			fb.Jump(heads[i])
			fb.SwitchToBlock(heads[i])
			fb.Brif(fb.Icmp(IntSLt, fb.Use(v), n), bodies[i], exits[i])
			fb.SwitchToBlock(bodies[i])
		}
		fb.Def(cnt, fb.Iadd(fb.Use(cnt), fb.Iconst(I64, 1)))
		for i := len(vars) - 1; i >= 0; i-- {
			fb.Def(vars[i], fb.Iadd(fb.Use(vars[i]), fb.Iconst(I64, 1)))
			fb.Jump(heads[i])
			fb.SwitchToBlock(exits[i])
		}
		fb.Return(fb.Use(cnt))
	})

	mainSym := m.DeclareFunc("main", sigMain, Global, Default)
	fb := m.NewFunction(mainSym)
	var want strings.Builder
	pr := func(v Value, w int64) {
		printI64(t, fb, printf, fmtD, v)
		fmt.Fprintf(&want, "%d\n", w)
	}
	pr(fb.Call(selfLoop, fb.Iconst(I64, 1))[0], 100)
	pr(fb.Call(selfLoop, fb.Iconst(I64, 500))[0], 503)
	pr(fb.Call(afterTrap, fb.Iconst(I64, 41))[0], 42)
	pr(fb.Call(sameTargets, fb.Iconst(I64, 21))[0], 42)
	pr(fb.Call(sameTargets, fb.Iconst(I64, 0))[0], 0)
	for x := int64(0); x < 8; x++ {
		v := x
		if x&1 != 0 {
			v += 10
			if x&2 != 0 {
				v *= 3
			} else {
				v *= 5
			}
		} else {
			v += 100
			if x&4 != 0 {
				v *= 3
			} else {
				v *= 5
			}
		}
		pr(fb.Call(critical, fb.Iconst(I64, x))[0], v)
	}
	for _, x := range []int64{0, 1, 3, 4, 7, 8, 1000, 5000, -1} {
		w := int64(1)
		if x >= 0 && x < 8 && x%3 != 0 || x == 5000 {
			w = 2
		}
		pr(fb.Call(switchDef, fb.Iconst(I64, x))[0], w)
	}
	fb.Call(empty)
	fb.Call(nested)
	pr(fb.Call(nestedCount, fb.Iconst(I64, 7))[0], 343)
	// The spinning functions are compiled and linked; call spin only when
	// asked to (argc > 1 never happens here) so the program terminates.
	_ = spin
	fb.Return(fb.Iconst(I32, 0))
	finish(t, fb)
	p := newProgram(t)
	p.addModule(m)
	p.expect(want.String(), 0)
}

// TestSrcLocNoCodegenChange checks that source locations are carried into
// dumps and do not change the generated machine code.
func TestSrcLocNoCodegenChange(t *testing.T) {
	build := func(locs bool) ([]byte, string) {
		var dump bytes.Buffer
		m := NewModule(Options{DumpSSA: "f", DumpWriter: &dump})
		sig := NewSignature(RustCall, []Param{Scalar(I64), Scalar(I64)}, []Type{I64}, false)
		syms := []*Symbol{m.DeclareFunc("g", sig, Global, Default), m.DeclareFunc("f", sig, Global, Default)}
		for i, s := range syms {
			fb := m.NewFunction(s)
			line := uint32(1)
			loc := func() {
				if locs {
					fb.SetSrcLoc(fmt.Sprintf("src/file%d.rs", line%3), line, line%7)
					line++
				}
			}
			loc()
			x, y := fb.Params()[0], fb.Params()[1]
			acc := fb.DeclareVar(I64)
			fb.Def(acc, x)
			loc()
			h, b, e := fb.CreateBlock(), fb.CreateBlock(), fb.CreateBlock()
			fb.Jump(h)
			fb.SwitchToBlock(h)
			loc()
			fb.Brif(fb.Icmp(IntSLt, fb.Use(acc), y), b, e)
			fb.SwitchToBlock(b)
			loc()
			fb.Def(acc, fb.Iadd(fb.Imul(fb.Use(acc), fb.Iconst(I64, 3)), fb.Iconst(I64, 1)))
			loc()
			if i == 1 {
				fb.Def(acc, fb.Iadd(fb.Use(acc), fb.Call(syms[0], fb.Use(acc), y)[0]))
			}
			loc()
			fb.Jump(h)
			fb.SwitchToBlock(e)
			loc()
			fb.Return(fb.Use(acc))
			finish(t, fb)
		}
		var obj bytes.Buffer
		if err := m.WriteObject(&obj); err != nil {
			t.Fatal(err)
		}
		return obj.Bytes(), dump.String()
	}
	o1, _ := build(false)
	o2, dump := build(true)
	if !bytes.Equal(o1, o2) {
		t.Errorf("source locations changed the object file")
	}
	if !strings.Contains(dump, "// src/file") {
		t.Errorf("assembly dump has no source locations:\n%s", dump)
	}
}

// TestRandomCFGs compiles random control flow graphs with variables and
// compares the terminating ones against a reference interpreter.
func TestRandomCFGs(t *testing.T) {
	const n = 2000
	rng := rand.New(rand.NewPCG(1, 2))
	m := NewModule(Options{})
	printf := m.DeclareFunc("printf", sigPrintf, Global, Default)
	fmtD := cstring(t, m, "fmt_d", "%lld\n")
	sig := NewSignature(RustCall, []Param{Scalar(I64)}, []Type{I64}, false)
	type result struct {
		sym  *Symbol
		arg  int64
		want int64
	}
	var runs []result
	for i := range n {
		g := randomCFG(rng)
		sym := m.DeclareFunc(fmt.Sprintf("rnd%d", i), sig, Local, Default)
		g.build(t, m.NewFunction(sym))
		arg := rng.Int64N(50) - 10
		if w, ok := g.interp(arg); ok {
			runs = append(runs, result{sym, arg, w})
		}
	}
	mainSym := m.DeclareFunc("main", sigMain, Global, Default)
	fb := m.NewFunction(mainSym)
	var want strings.Builder
	for _, r := range runs {
		printI64(t, fb, printf, fmtD, fb.Call(r.sym, fb.Iconst(I64, r.arg))[0])
		fmt.Fprintf(&want, "%d\n", r.want)
	}
	fb.Return(fb.Iconst(I32, 0))
	finish(t, fb)
	t.Logf("%d random functions compiled, %d terminate and are checked", n, len(runs))
	p := newProgram(t)
	p.addModule(m)
	p.expect(want.String(), 0)
}

// Random CFG model.

type rTerm uint8

const (
	rJump rTerm = iota
	rBrif
	rSwitch
	rReturn
	rTrap
)

type rStmt struct {
	dst, a, b int // variables (b < 0: constant c)
	op        int // 0 add, 1 sub, 2 mul, 3 xor, 4 select(a<b ? a : b)
	c         int64
}

type rBlock struct {
	stmts   []rStmt
	term    rTerm
	cond    int // variable
	targets []int
	cases   []uint64
	ret     int
}

type rCFG struct {
	nvars  int
	blocks []rBlock
}

func randomCFG(rng *rand.Rand) *rCFG {
	g := &rCFG{nvars: 1 + rng.IntN(4)}
	nb := 1 + rng.IntN(9)
	for range nb {
		var b rBlock
		for range rng.IntN(4) {
			s := rStmt{dst: rng.IntN(g.nvars), a: rng.IntN(g.nvars), b: rng.IntN(g.nvars+2) - 2, op: rng.IntN(5), c: rng.Int64N(19) - 9}
			b.stmts = append(b.stmts, s)
		}
		b.cond = rng.IntN(g.nvars)
		b.ret = rng.IntN(g.nvars)
		tgt := func() int { return rng.IntN(nb) }
		switch k := rng.IntN(10); {
		case k < 3:
			b.term, b.targets = rJump, []int{tgt()}
		case k < 6:
			b.term, b.targets = rBrif, []int{tgt(), tgt()}
		case k < 8:
			b.term = rSwitch
			b.targets = []int{tgt()} // default
			for range 1 + rng.IntN(6) {
				b.cases = append(b.cases, uint64(rng.IntN(12)))
				b.targets = append(b.targets, tgt())
			}
		case k < 9:
			b.term = rReturn
		default:
			b.term = rTrap
		}
		g.blocks = append(g.blocks, b)
	}
	return g
}

func (g *rCFG) eval(s rStmt, vars []int64) int64 {
	a := vars[s.a]
	b := s.c
	if s.b >= 0 {
		b = vars[s.b]
	}
	switch s.op {
	case 0:
		return a + b
	case 1:
		return a - b
	case 2:
		return a * b
	case 3:
		return a ^ b
	}
	if a < b {
		return a
	}
	return b
}

// interp runs the CFG on x; ok is false if it traps or runs too long.
func (g *rCFG) interp(x int64) (int64, bool) {
	vars := make([]int64, g.nvars)
	vars[0] = x
	bi := 0
	for range 2000 {
		b := &g.blocks[bi]
		for _, s := range b.stmts {
			vars[s.dst] = g.eval(s, vars)
		}
		switch b.term {
		case rJump:
			bi = b.targets[0]
		case rBrif:
			if vars[b.cond] != 0 {
				bi = b.targets[0]
			} else {
				bi = b.targets[1]
			}
		case rSwitch:
			bi = b.targets[0]
			for i, c := range b.cases {
				if uint64(vars[b.cond]) == c {
					bi = b.targets[i+1]
					break
				}
			}
		case rReturn:
			return vars[b.ret], true
		case rTrap:
			return 0, false
		}
	}
	return 0, false
}

func (g *rCFG) build(t *testing.T, fb *FunctionBuilder) {
	vars := make([]Variable, g.nvars)
	for i := range vars {
		vars[i] = fb.DeclareVar(I64)
	}
	fb.Def(vars[0], fb.Params()[0]) // others start undefined (zero)
	blocks := make([]*Block, len(g.blocks))
	for i := range blocks {
		blocks[i] = fb.CreateBlock()
	}
	fb.Jump(blocks[0])
	for i, b := range g.blocks {
		fb.SwitchToBlock(blocks[i])
		for _, s := range b.stmts {
			a := fb.Use(vars[s.a])
			var bv Value
			if s.b >= 0 {
				bv = fb.Use(vars[s.b])
			} else {
				bv = fb.Iconst(I64, s.c)
			}
			var r Value
			switch s.op {
			case 0:
				r = fb.Iadd(a, bv)
			case 1:
				r = fb.Isub(a, bv)
			case 2:
				r = fb.Imul(a, bv)
			case 3:
				r = fb.Bxor(a, bv)
			default:
				r = fb.Select(fb.Icmp(IntSLt, a, bv), a, bv)
			}
			fb.Def(vars[s.dst], r)
		}
		switch b.term {
		case rJump:
			fb.Jump(blocks[b.targets[0]])
		case rBrif:
			fb.Brif(fb.Use(vars[b.cond]), blocks[b.targets[0]], blocks[b.targets[1]])
		case rSwitch:
			var cs []SwitchCase
			for k, c := range b.cases {
				cs = append(cs, SwitchCase{Value: c, Target: blocks[b.targets[k+1]]})
			}
			fb.Switch(fb.Use(vars[b.cond]), cs, blocks[b.targets[0]])
		case rReturn:
			fb.Return(fb.Use(vars[b.ret]))
		case rTrap:
			fb.Trap()
		}
	}
	finish(t, fb)
}
