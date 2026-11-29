package backend

import (
	"fmt"
	"io"
	"testing"

	"cmd/compile/internal/ssa"
)

// BenchmarkBuildFunction measures building and compiling one function of
// a typical shape for MIR codegen: a dozen variables, a loop, a switch,
// calls and stack slots.
func BenchmarkBuildFunction(b *testing.B) {
	ssa.PhaseOption("check", "off", 1, "") // as in production
	defer ssa.PhaseOption("check", "on", 1, "")
	for _, opt := range []bool{false, true} {
		b.Run(fmt.Sprintf("opt=%v", opt), func(b *testing.B) {
			m := NewModule(Options{OptimizeSSA: opt})
			sigCallee := NewSignature(RustCall, []Param{Scalar(I64), Scalar(Ptr)}, []Type{I64}, false)
			callee := m.DeclareFunc("callee", sigCallee, Global, Default)
			sig := NewSignature(RustCall, []Param{Scalar(I64), Scalar(I64), Scalar(Ptr)}, []Type{I64}, false)
			b.ReportAllocs()
			for i := 0; b.Loop(); i++ {
				sym := m.DeclareFunc(fmt.Sprintf("f%d", i), sig, Local, Default)
				fb := m.NewFunction(sym)
				p := fb.Params()
				slot := fb.CreateStackSlot(32, 8)
				vars := make([]Variable, 12)
				for j := range vars {
					vars[j] = fb.DeclareVar(I64)
					fb.Def(vars[j], fb.Iconst(I64, int64(j)))
				}
				head, body, exit := fb.CreateBlock(), fb.CreateBlock(), fb.CreateBlock()
				fb.Jump(head)
				fb.SwitchToBlock(head)
				fb.Brif(fb.Icmp(IntULt, fb.Use(vars[0]), p[0]), body, exit)
				fb.SwitchToBlock(body)
				var cases []SwitchCase
				join := fb.CreateBlock()
				for c := range 6 {
					cb := fb.CreateBlock()
					cases = append(cases, SwitchCase{Value: uint64(c), Target: cb})
					fb.SwitchToBlock(cb)
					v := vars[1+c]
					x := fb.Call(callee, fb.Iadd(fb.Use(v), p[1]), fb.StackAddr(slot, 0))[0]
					fb.Store(x, fb.StackAddr(slot, 8), 0)
					fb.Def(v, fb.Iadd(x, fb.Load(I64, fb.StackAddr(slot, 0), 0)))
					fb.Jump(join)
				}
				fb.SwitchToBlock(body)
				fb.Switch(fb.Band(fb.Use(vars[0]), fb.Iconst(I64, 7)), cases, join)
				fb.SwitchToBlock(join)
				fb.Def(vars[0], fb.Iadd(fb.Use(vars[0]), fb.Iconst(I64, 1)))
				fb.Jump(head)
				fb.SwitchToBlock(exit)
				sum := fb.Use(vars[0])
				for _, v := range vars[1:] {
					sum = fb.Iadd(sum, fb.Use(v))
				}
				fb.Return(sum)
				if err := fb.Finish(); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// BenchmarkWriteObject measures writing the object of a module of 2000
// small functions (one section, relocations and unwind entry each).
func BenchmarkWriteObject(b *testing.B) {
	ssa.PhaseOption("check", "off", 1, "")
	defer ssa.PhaseOption("check", "on", 1, "")
	m := NewModule(Options{})
	sig := NewSignature(RustCall, []Param{Scalar(I64)}, []Type{I64}, false)
	ext := m.DeclareFunc("ext", sig, Global, Default)
	data := m.DeclareData("table", Global, Default)
	m.DefineData(data, DataDef{Size: 8, Align: 8})
	for i := range 2000 {
		fb := m.NewFunction(m.DeclareFunc(fmt.Sprintf("_ZN4test4func%d17h0123456789abcdefE", i), sig, Global, Hidden))
		x := fb.Call(ext, fb.Iadd(fb.Params()[0], fb.Load(I64, fb.SymbolAddr(data, 0), 0)))[0]
		fb.Return(x)
		if err := fb.Finish(); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportAllocs()
	for b.Loop() {
		if err := m.WriteObject(io.Discard); err != nil {
			b.Fatal(err)
		}
	}
}
