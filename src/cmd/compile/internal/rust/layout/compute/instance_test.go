package compute

import (
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/layout"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/ty"
)

// fnDef declares a fn item with the signature.
func (e *testEnv) fnDef(name string, sig *ty.FnSig, flags middle.CodegenFnAttrFlags) base.DefId {
	d := e.tcx.CreateDef(e.root, ty.DefPathData{Kind: ty.DPValueNs, Name: name}, middle.DefData{Kind: base.DefFn})
	e.sigs[d] = sig
	e.attrs[d] = &middle.CodegenFnAttrs{Flags: flags}
	e.fieldC[d] = ty.NewFnDef(d, ty.GenericArgs{})
	return d
}

func (e *testEnv) instAbi(t *testing.T, inst ty.Instance) string {
	fa, err := e.tcx.FnAbiOfInstance(ty.FullyMonomorphized, inst)
	if err != nil {
		t.Fatalf("%v: %v", inst, err)
	}
	return renderFnAbi(fa)
}

// TestInstanceAbis checks fn_abi_of_instance for #[track_caller], ZST
// arguments, unsized arguments, virtual calls, extern "rust-call" and
// closures of each kind against the LLVM signatures rustc emits for the
// same Rust source (recorded below from `rustc --emit=llvm-ir -C
// opt-level=0`).
func TestInstanceAbis(t *testing.T) {
	e := newTestEnv(t, mustRead(t, "testdata/prelude.rs"), `
pub struct Z;
trait Tr {}
`)
	T := func(s string) *ty.Ty { return e.conv(rsParseType(s), nil) }
	sig := func(abi ty.Abi, out string, in ...string) *ty.FnSig {
		var is []*ty.Ty
		for _, s := range in {
			is = append(is, T(s))
		}
		return ty.NewFnSig(is, T(out), false, ty.Safe, abi)
	}
	check := func(name string, inst ty.Instance, want string) {
		t.Helper()
		if got := e.instAbi(t, inst); got != want {
			t.Errorf("%s:\nwant %s\n got %s", name, want, got)
		}
	}
	// #[track_caller] pub fn tc(x: u32) -> u32
	tc := e.fnDef("tc", sig(ty.AbiRust, "u32", "u32"), middle.AttrTrackCaller)
	check("tc", ty.NewInstance(tc, ty.GenericArgs{}), "i32 (i32, ptr)")
	// pub fn zst(a: Z, b: u8, c: ()) -> Z
	z := e.fnDef("zst", sig(ty.AbiRust, "Z", "Z", "u8", "()"), 0)
	check("zst", ty.NewInstance(z, ty.GenericArgs{}), "void (i8)")
	// pub fn uns(x: [u8]) -> usize
	u := e.fnDef("uns", sig(ty.AbiRust, "usize", "[u8]"), 0)
	check("uns", ty.NewInstance(u, ty.GenericArgs{}), "i64 (ptr, i64)")
	// extern "rust-call" fn rc(t: (u16, bool, [u64; 3], u8)) -> bool
	rc := e.fnDef("rc", sig(ty.AbiRustCall, "bool", "(u16, bool, [u64; 3], u8)"), 0)
	check("rc", ty.NewInstance(rc, ty.GenericArgs{}), "zeroext i1 (i16, i1 zeroext, ptr, i8)")
	// trait method fn m(&self, x: u8) -> u32 called through &dyn Tr.
	self := ty.NewParam(0, "Self?")
	m := e.fnDef("m", ty.NewFnSig([]*ty.Ty{ty.NewRef(self, ty.Immut), ty.Types.U8}, ty.Types.U32, false, ty.Safe, ty.AbiRust), 0)
	e.fieldC[m] = ty.NewFnDef(m, ty.NewArgsFromTys(self))
	virt := ty.Instance{Def: ty.InstanceKind{Tag: ty.InstVirtual, Def: m, Index: 3}, Args: ty.NewArgsFromTys(T("dyn Tr"))}
	check("virtual m", virt, "i32 (ptr, i8)")
	// Closures from `mk(a: u8, b: &u32, c: u32)` in the Rust source:
	// move |x: u64| a + *b as u8 + x as u8          (Fn)
	// move |y: bool| { v += y as u32; }              (FnMut)
	// move |z: u16| c + v + z as u32                 (FnOnce)
	closure := func(name string, kind ty.ClosureKind, upvars, inputs, out string) ty.Instance {
		d := e.tcx.CreateDef(e.root, ty.DefPathData{Kind: ty.DPClosure}, middle.DefData{Kind: base.DefClosure})
		kt := []*ty.Ty{ty.Types.I8, ty.Types.I16, ty.Types.I32}[kind]
		cs := ty.NewFnPtr(ty.NewFnSig([]*ty.Ty{T(inputs)}, T(out), false, ty.Safe, ty.AbiRustCall))
		args := ty.NewClosureArgs(ty.GenericArgs{}, kt, cs, T(upvars)).Args
		e.fieldC[d] = ty.NewClosure(d, args)
		return ty.NewInstance(d, args)
	}
	check("Fn closure", closure("f", ty.ClosureFn, "(u8, &u32)", "(u64,)", "u8"), "i8 (ptr, i64)")
	check("FnMut closure", closure("g", ty.ClosureFnMut, "(u32,)", "(bool,)", "()"), "void (ptr, i1 zeroext)")
	check("FnOnce closure", closure("h", ty.ClosureFnOnce, "(u32, u32)", "(u16,)", "u32"), "i32 (i32, i32, i16)")
	// The closure layout itself is the tuple of its upvars.
	l, err, _ := e.layoutOf(e.fieldC[closure("h2", ty.ClosureFnOnce, "(u32, u8)", "(u16,)", "u32").DefId()])
	if err != nil || l.BackendRepr.Kind != layout.ReprScalarPair || l.Size != 8 {
		t.Errorf("closure layout: %v %v", l, err)
	}
}

func rsParseType(s string) *rsType {
	p := &rsParser{toks: rsLex(s)}
	return p.parseType()
}
