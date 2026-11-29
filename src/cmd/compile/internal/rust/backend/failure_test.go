package backend

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	rbase "cmd/compile/internal/rust/base"
	"cmd/compile/internal/ssa"
)

// TestFunctionFailure checks that the failure of one function (a panic in
// the SSA pipeline, an Unsupported ICE, or a frontend failure before
// Finish) is returned as that function's error and leaves the module
// usable: the other functions, built before, after and concurrently,
// compile, export and run.
func TestFunctionFailure(t *testing.T) {
	m := NewModule(Options{})
	printf := m.DeclareFunc("printf", sigPrintf, Global, Default)
	fmtD := cstring(t, m, "fmt_d", "%lld\n")
	sig := NewSignature(RustCall, []Param{Scalar(I64)}, []Type{I64}, false)

	good := func(name string, k int64) *Symbol {
		s := m.DeclareFunc(name, sig, Local, Default)
		fb := m.NewFunction(s)
		fb.Return(fb.Imul(fb.Params()[0], fb.Iconst(I64, k)))
		finish(t, fb)
		return s
	}
	// bad builds a function whose SSA makes the pipeline panic: an
	// invalid op, which no lowering rule handles. It also owns assembly
	// and data, which must disappear with it.
	bad := func(name string) error {
		s := m.DeclareFunc(name, sig, Local, Default)
		owned := m.DeclareData(name+".owned", Local, Default)
		m.SetOwner(owned, s)
		if err := m.DefineData(owned, DataDef{Bytes: []byte{1}}); err != nil {
			t.Fatal(err)
		}
		m.AppendAsm(name, "\t.globl "+name+"_stub\n"+name+"_stub:\n\tret\n", false)
		fb := m.NewFunction(s)
		v := fb.blk().NewValue1(fb.pos, ssa.OpInvalid, goTypes[I64], fb.Params()[0].v)
		fb.Return(Value{v, I64})
		return fb.Finish()
	}

	a := good("f_before", 2)
	err := bad("f_bad")
	var ice *rbase.ICE
	if !errors.As(err, &ice) || ice.Unsupported || len(ice.Stack) == 0 || !strings.Contains(err.Error(), "f_bad") {
		t.Fatalf("Finish of the failing function: %v", err)
	}
	// An Unsupported ICE raised during compilation is returned as is.
	{
		s := m.DeclareFunc("f_unsupported", sig, Local, Default)
		fb := m.NewFunction(s)
		fb.Return(fb.Params()[0])
		testFinishHook = func(name string) {
			if name == "f_unsupported" {
				rbase.Unsupportedf(rbase.Span{}, "injected")
			}
		}
		err := fb.Finish()
		testFinishHook = nil
		if !errors.As(err, &ice) || !ice.Unsupported {
			t.Fatalf("Finish with an Unsupported ICE: %v", err)
		}
	}
	// A frontend failure while building: Abandon.
	{
		s := m.DeclareFunc("f_abandoned", sig, Local, Default)
		fb := m.NewFunction(s)
		fb.Iadd(fb.Params()[0], fb.Iconst(I64, 1))
		fb.Abandon()
		if s.defined.Load() {
			t.Fatal("abandoned function still defined")
		}
	}
	b := good("f_after", 3)

	// Concurrent builders, every fifth failing.
	var wg sync.WaitGroup
	var mu sync.Mutex
	var goods []*Symbol
	for w := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 25 {
				name := fmt.Sprintf("f_par_%d_%d", w, i)
				if i%5 == 0 {
					if err := bad(name); err == nil {
						t.Errorf("%s: no error", name)
					}
					continue
				}
				s := m.DeclareFunc(name, sig, Local, Default)
				fb := m.NewFunction(s)
				fb.Return(fb.Iadd(fb.Params()[0], fb.Iconst(I64, int64(i))))
				if err := fb.Finish(); err != nil {
					t.Errorf("%s: %v", name, err)
					return
				}
				mu.Lock()
				goods = append(goods, s)
				mu.Unlock()
			}
		}()
	}
	wg.Wait()

	units, err := m.Units()
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range units {
		if strings.Contains(u.Name, "bad") || strings.HasPrefix(u.Name, "f_unsupported") || strings.HasPrefix(u.Name, "f_abandoned") ||
			strings.Contains(u.Name, ".owned") || strings.HasSuffix(u.Name, "_0") || strings.HasSuffix(u.Name, "_5") {
			t.Errorf("unit of a failed function: %s", u.Name)
		}
	}
	if len(goods) != 8*20 {
		t.Errorf("%d concurrent functions compiled, want %d", len(goods), 8*20)
	}
	if _, err := m.ExportItem(m.Lookup("f_bad")); err == nil {
		t.Error("ExportItem of a failed function succeeded")
	}
	if strings.Contains(m.AsmSource(), "f_bad_stub") {
		t.Error("assembly of a failed function kept")
	}
	mainSym := m.DeclareFunc("main", sigMain, Global, Default)
	fb := m.NewFunction(mainSym)
	printI64(t, fb, printf, fmtD, fb.Call(a, fb.Iconst(I64, 21))[0])
	printI64(t, fb, printf, fmtD, fb.Call(b, fb.Iconst(I64, 5))[0])
	printI64(t, fb, printf, fmtD, fb.Call(m.Lookup("f_par_3_7"), fb.Iconst(I64, 100))[0])
	fb.Return(fb.Iconst(I32, 0))
	finish(t, fb)
	p := newProgram(t)
	p.addModule(m)
	p.expect("42\n15\n107\n", 0)
}
