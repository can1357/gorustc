package tyutil

import (
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/ty"
)

const instanceSrc = `
#![feature(min_specialization)]
trait Tr { fn m(&self); fn d(&self) {} }
struct S;
struct G<T> { t: T }
impl Tr for S { fn m(&self) {} }
impl<T> Tr for G<T> { fn m(&self) {} fn d(&self) {} }

trait Spec { fn f(&self); fn g(&self); }
impl<T> Spec for T { default fn f(&self) {} default fn g(&self) {} }
impl Spec for u8 { fn f(&self) {} }
impl<T> Spec for G<T> { default fn f(&self) {} default fn g(&self) {} }
impl Spec for G<u8> { fn g(&self) {} }

trait Conv { fn conv<U>(&self, u: U); }
impl Conv for S { fn conv<U>(&self, u: U) {} }

trait Dy { fn a(&self); fn b(&self); fn s(&self) where Self: Sized {} }
impl Dy for S { fn a(&self) {} fn b(&self) {} }

fn free<T>(t: T) {}
fn host() {}
#[rustc_intrinsic] fn size_of<T>() -> usize;
#[track_caller] fn tc() {}
trait Tc { fn t(&self); }
impl Tc for S { #[track_caller] fn t(&self) {} }
`

// closure creates a closure of kind k under host with the given upvars
// and tupled inputs, returning its def and args.
func (w *world) closure(host base.DefId, k ty.ClosureKind, inputs []*ty.Ty, out *ty.Ty, upvars ...*ty.Ty) (base.DefId, ty.GenericArgs) {
	d := w.create(host, base.DefClosure, ty.DPClosure, "", middle.DefData{})
	sig := ty.NewFnPtr(ty.NewFnSig([]*ty.Ty{ty.NewTup(inputs...)}, out, false, ty.Safe, ty.AbiRustCall))
	args := ty.NewClosureArgs(ty.GenericArgs{}, ty.FromClosureKind(k), sig, ty.NewTup(upvars...)).Args
	w.info[d].generics = ty.NewGenerics(host, 0, nil, false)
	w.info[d].typeOf = ty.NewClosure(d, args)
	return d, args
}

// coroutine creates an async or gen block coroutine under host.
func (w *world) coroutine(host base.DefId, d ty.CoroutineDesugaring) (base.DefId, ty.GenericArgs) {
	def := w.create(host, base.DefClosure, ty.DPClosure, "", middle.DefData{})
	args := ty.NewCoroutineArgs(ty.GenericArgs{}, ty.Types.Unit, ty.Types.Unit, ty.Types.Unit, ty.Types.U8, ty.Types.Unit).Args
	w.info[def].generics = ty.NewGenerics(host, 0, nil, false)
	w.info[def].typeOf = ty.NewCoroutine(def, args)
	w.info[def].coroutine = ty.CoroutineKind{Tag: ty.DesugaredCoroutine, Desugaring: d, Source: ty.SourceBlock}
	return def, args
}

func TestResolveInstance(t *testing.T) {
	w := newWorld(t, crateSrc{"app", instanceSrc})
	tcx := w.tcx
	mono := ty.FullyMonomorphized
	S, u8 := w.ty("S"), ty.Types.U8
	args := func(ts ...*ty.Ty) ty.GenericArgs { return ty.NewArgsFromTys(ts...) }
	impl := func(selfTy *ty.Ty, trait string) base.DefId {
		for _, i := range w.impls {
			h := tcx.ImplTraitHeader(i)
			if h.TraitRef.SelfTy() == selfTy && tcx.ItemName(h.TraitRef.Def) == trait {
				return i
			}
		}
		t.Fatalf("no impl %s for %v", trait, selfTy)
		return base.NoDef
	}
	Tr, Spec, Dy := w.def("Tr"), w.def("Spec"), w.def("Dy")
	gT := w.ty("G<u8>")
	blanket := func(trait string) base.DefId {
		g := tcx.GenericsOf(w.def(trait))
		_ = g
		for _, i := range w.impls {
			h := tcx.ImplTraitHeader(i)
			if h.TraitRef.SelfTy().Kind() == ty.Param && tcx.ItemName(h.TraitRef.Def) == trait {
				return i
			}
		}
		t.Fatal("no blanket impl")
		return base.NoDef
	}
	gImpl := func() base.DefId {
		for _, i := range w.impls {
			h := tcx.ImplTraitHeader(i)
			if st := h.TraitRef.SelfTy(); st.Kind() == ty.Adt && st.Args().Len() > 0 && st.Args().TypeAt(0).Kind() == ty.Param && h.TraitRef.Def == Spec {
				return i
			}
		}
		return base.NoDef
	}()

	host := w.def("host")
	fnClo, fnArgs := w.closure(host, ty.ClosureFn, []*ty.Ty{u8}, u8)
	mutClo, mutArgs := w.closure(host, ty.ClosureFnMut, []*ty.Ty{u8}, u8)
	onceClo, onceArgs := w.closure(host, ty.ClosureFnOnce, nil, ty.Types.Unit, w.ty("String"))
	cor, corArgs := w.coroutine(host, ty.DesugarAsync)
	genCor, genArgs := w.coroutine(host, ty.DesugarGen)

	fnTrait, fnMut, fnOnce := w.req("fn"), w.req("fn_mut"), w.req("fn_once")
	call, callMut, callOnce := w.item(fnTrait, "call"), w.item(fnMut, "call_mut"), w.item(fnOnce, "call_once")
	clone := w.req("clone")
	fnPtr := ty.NewFnPtr(ty.NewFnSig([]*ty.Ty{u8}, u8, false, ty.Safe, ty.AbiRust))
	tup := w.ty("(u8, String)")
	dyn := w.ty("dyn Dy")
	futPoll := w.req("poll")
	iterCount := w.item(w.req("iterator"), "count")

	inst := func(def base.DefId, a ty.GenericArgs) ty.Instance { return ty.NewInstance(def, a) }
	kind := func(k ty.InstanceKind, a ty.GenericArgs) ty.Instance { return ty.Instance{Def: k, Args: a} }

	cases := []struct {
		name string
		def  base.DefId
		args ty.GenericArgs
		want ty.Instance
	}{
		{"impl method", w.item(Tr, "m"), args(S), inst(w.item(impl(S, "Tr"), "m"), ty.GenericArgs{})},
		{"trait default", w.item(Tr, "d"), args(S), inst(w.item(Tr, "d"), args(S))},
		{"generic impl", w.item(Tr, "m"), args(gT), inst(w.item(impl(ty.NewAdt(tcx.AdtDef(w.def("G")), args(ty.NewParam(0, "T"))), "Tr"), "m"), args(u8))},
		{"specialized", w.item(Spec, "f"), args(u8), inst(w.item(impl(u8, "Spec"), "f"), ty.GenericArgs{})},
		{"inherited from parent", w.item(Spec, "g"), args(u8), inst(w.item(blanket("Spec"), "g"), args(u8))},
		{"blanket default", w.item(Spec, "f"), args(ty.Types.U16), inst(w.item(blanket("Spec"), "f"), args(ty.Types.U16))},
		{"two-level: g from leaf", w.item(Spec, "g"), args(gT), inst(w.item(impl(gT, "Spec"), "g"), ty.GenericArgs{})},
		{"two-level: f from middle", w.item(Spec, "f"), args(gT), inst(w.item(gImpl, "f"), args(u8))},
		{"method generics", w.item(w.def("Conv"), "conv"), args(S, ty.Types.U32), inst(w.item(impl(S, "Conv"), "conv"), args(ty.Types.U32))},
		{"free fn", w.def("free"), args(u8), inst(w.def("free"), args(u8))},
		{"intrinsic", w.def("size_of"), args(u8), kind(ty.InstanceKind{Tag: ty.InstIntrinsic, Def: w.def("size_of")}, args(u8))},
		{"drop glue", w.req("drop_glue"), args(w.ty("String")), kind(ty.InstanceKind{Tag: ty.InstDropGlue, Def: w.req("drop_glue"), Ty: w.ty("String")}, args(w.ty("String")))},
		{"empty drop glue", w.req("drop_glue"), args(u8), kind(ty.InstanceKind{Tag: ty.InstDropGlue, Def: w.req("drop_glue")}, args(u8))},
		{"virtual a", w.item(Dy, "a"), args(dyn), kind(ty.InstanceKind{Tag: ty.InstVirtual, Def: w.item(Dy, "a"), Index: 3}, args(dyn))},
		{"virtual b", w.item(Dy, "b"), args(dyn), kind(ty.InstanceKind{Tag: ty.InstVirtual, Def: w.item(Dy, "b"), Index: 4}, args(dyn))},
		{"Fn closure via Fn", call, args(ty.NewClosure(fnClo, fnArgs), ty.NewTup(u8)), inst(fnClo, fnArgs)},
		{"Fn closure via FnMut", callMut, args(ty.NewClosure(fnClo, fnArgs), ty.NewTup(u8)), inst(fnClo, fnArgs)},
		{"Fn closure via FnOnce", callOnce, args(ty.NewClosure(fnClo, fnArgs), ty.NewTup(u8)),
			kind(ty.InstanceKind{Tag: ty.InstClosureOnceShim, Def: callOnce, Def2: fnClo}, args(ty.NewClosure(fnClo, fnArgs), ty.NewTup(u8)))},
		{"FnMut closure via FnOnce", callOnce, args(ty.NewClosure(mutClo, mutArgs), ty.NewTup(u8)),
			kind(ty.InstanceKind{Tag: ty.InstClosureOnceShim, Def: callOnce, Def2: mutClo}, args(ty.NewClosure(mutClo, mutArgs), ty.NewTup(u8)))},
		{"FnOnce closure via FnOnce", callOnce, args(ty.NewClosure(onceClo, onceArgs), ty.Types.Unit), inst(onceClo, onceArgs)},
		{"fn ptr call", call, args(fnPtr, ty.NewTup(u8)), kind(ty.InstanceKind{Tag: ty.InstFnPtrShim, Def: call, Ty: fnPtr}, args(fnPtr, ty.NewTup(u8)))},
		{"fn def call_once", callOnce, args(ty.NewFnDef(w.def("host"), ty.GenericArgs{}), ty.Types.Unit),
			kind(ty.InstanceKind{Tag: ty.InstFnPtrShim, Def: callOnce, Ty: ty.NewFnDef(w.def("host"), ty.GenericArgs{})}, args(ty.NewFnDef(w.def("host"), ty.GenericArgs{}), ty.Types.Unit))},
		{"tuple clone shim", w.item(clone, "clone"), args(tup), kind(ty.InstanceKind{Tag: ty.InstCloneShim, Def: w.item(clone, "clone"), Ty: tup}, args(tup))},
		{"closure clone shim", w.item(clone, "clone"), args(ty.NewClosure(fnClo, fnArgs)),
			kind(ty.InstanceKind{Tag: ty.InstCloneShim, Def: w.item(clone, "clone"), Ty: ty.NewClosure(fnClo, fnArgs)}, args(ty.NewClosure(fnClo, fnArgs)))},
		{"builtin clone_from", w.item(clone, "clone_from"), args(tup), inst(w.item(clone, "clone_from"), args(tup))},
		{"future poll", futPoll, args(ty.NewCoroutine(cor, corArgs)), inst(cor, corArgs)},
		{"gen next", w.req("next"), args(ty.NewCoroutine(genCor, genArgs)), inst(genCor, genArgs)},
		{"coroutine default method", iterCount, args(ty.NewCoroutine(genCor, genArgs)), inst(iterCount, args(ty.NewCoroutine(genCor, genArgs)))},
	}
	for _, c := range cases {
		got, ok := tcx.TryResolveInstance(mono, c.def, c.args)
		if !ok || got != c.want {
			t.Errorf("%s: resolve %s%v = %v (ok %v), want %v", c.name, tcx.DefPathDebugStr(c.def), c.args, got, ok, c.want)
		}
	}

	// Specializable items cannot be resolved before analysis, nor for
	// parameters.
	typeck := ty.TypingEnv{Mode: ty.TypeckFor(host), ParamEnv: ty.EmptyParamEnv}
	if i, ok := tcx.TryResolveInstance(typeck, w.item(Spec, "f"), args(ty.Types.U16)); ok {
		t.Errorf("default fn resolved during typeck: %v", i)
	}
	if i, ok := tcx.TryResolveInstance(typeck, w.item(Spec, "f"), args(u8)); !ok || i.DefId() != w.item(impl(u8, "Spec"), "f") {
		t.Errorf("final specializing fn not resolved during typeck: %v %v", i, ok)
	}
	freeG := tcx.GenericsOf(w.def("free"))
	tp := ty.NewParam(freeG.OwnParams[0].Index, "T")
	penv := ty.TypingEnv{Mode: ty.PostAnalysis, ParamEnv: ty.NewParamEnv(ty.NewTraitRef(Tr, ty.TypeArg(tp)).ToPredicate())}
	if i, ok := tcx.TryResolveInstance(penv, w.item(Tr, "m"), args(tp)); ok {
		t.Errorf("Tr::m resolved for a parameter: %v", i)
	}

	// Fn pointers to #[track_caller] fns and virtual methods are reified.
	if i, ok := tcx.ResolveInstanceForFnPtr(mono, w.def("tc"), ty.GenericArgs{}); !ok || i.Def.Tag != ty.InstReifyShim {
		t.Errorf("fn ptr to #[track_caller] fn: %v", i)
	}
	if i, ok := tcx.ResolveInstanceForFnPtr(mono, w.item(Dy, "a"), args(dyn)); !ok || i.Def.Tag != ty.InstReifyShim || i.Def.Def != w.item(Dy, "a") {
		t.Errorf("fn ptr to virtual method: %v", i)
	}
	if i, ok := tcx.ResolveInstanceForFnPtr(mono, w.item(Tr, "m"), args(S)); !ok || i.Def.Tag != ty.InstItem {
		t.Errorf("fn ptr to ordinary method: %v", i)
	}
	// Vtable entries of an impl method with #[track_caller] (not on the
	// trait method) go through a reify shim.
	if i := tcx.ExpectResolveInstanceForVtable(mono, w.item(w.def("Tc"), "t"), args(S), base.Span{}); i.Def.Tag != ty.InstReifyShim {
		t.Errorf("vtable entry of #[track_caller] impl method: %v", i)
	}
	if !tcx.RequiresCallerLocation(ty.Item(w.def("tc"))) || tcx.RequiresCallerLocation(ty.Item(host)) {
		t.Error("RequiresCallerLocation")
	}
	// Drop glue helper.
	if i := tcx.ResolveDropGlue(w.ty("Vec<u8>")); i.Def.Tag != ty.InstDropGlue || i.Def.Ty == nil {
		t.Errorf("ResolveDropGlue(Vec<u8>) = %v", i)
	}
	if !tcx.RequiresInline(ty.Item(fnClo)) || tcx.RequiresInline(ty.Item(host)) {
		t.Error("RequiresInline")
	}
}
