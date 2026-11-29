package backend

import "testing"

// TestOptimizeSSA runs representative tests through Go's optimizing SSA
// pipeline (Options.OptimizeSSA, off by default), which must keep
// producing correct code.
func TestOptimizeSSA(t *testing.T) {
	testOptimizeSSA = true
	defer func() { testOptimizeSSA = false }()
	for name, test := range map[string]func(*testing.T){
		"CABI":               TestCABI,
		"RustCallManyArgs":   TestRustCallManyArgs,
		"RecursionLoops":     TestRecursionLoopsSwitch,
		"CFGShapes":          TestCFGShapes,
		"RandomCFGs":         TestRandomCFGs,
		"IntOps":             TestIntOps,
		"WideArithmetic":     TestWideArithmetic,
		"FloatOps":           TestFloatOps,
		"Memory":             TestMemory,
		"RegisterPressure":   TestRegisterPressure,
		"Atomics":            TestAtomics,
		"InlineAsm":          TestInlineAsm,
		"Unwinding":          TestUnwinding,
		"UnwindDeadInvoke":   TestUnwindDeadInvoke,
		"TailCall":           TestTailCall,
		"VariadicDefinition": TestVariadicDefinition,
	} {
		t.Run(name, test)
	}
}
