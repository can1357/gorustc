package mirxform

import (
	"strings"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/session"
	"cmd/compile/internal/rust/ty"
)

// traitMethod declares method name of trait with inputs ins and output out
// (types in terms of the trait's parameters).
func (w *world) traitMethod(trait base.DefId, tname, name string, out string, ins ...string) base.DefId {
	md := w.def(trait, ty.DPValueNs, name, base.DefAssocFn)
	w.names[tname+"::"+name] = md
	w.setGenerics(md, trait)
	var in []*ty.Ty
	for _, s := range ins {
		in = append(in, w.ty(s))
	}
	abi := ty.AbiRust
	if strings.HasPrefix(tname, "Fn") && tname != "FnPtr" {
		abi = ty.AbiRustCall
	}
	w.sigs[md] = ty.NewFnSig(in, w.ty(out), false, ty.Safe, abi)
	w.typeOf[md] = ty.NewFnDef(md, w.tcx.IdentityArgs(md))
	hasSelf := len(ins) > 0 && strings.Contains(ins[0], "Self")
	w.assoc[md] = &ty.AssocItem{Def: md, Kind: ty.AssocFn, Name: name, HasSelf: hasSelf, Container: ty.ContainerTrait, TraitItem: base.NoDef}
	w.assocIDs[trait] = append(w.assocIDs[trait], md)
	return md
}

// shimTrait declares an empty trait with Self and params.
func (w *world) shimTrait(name string, params ...string) base.DefId {
	d := w.def(w.root, ty.DPTypeNs, name, base.DefTrait)
	w.setGenerics(d, base.NoDef, append([]string{"Self"}, params...)...)
	w.generics[d].HasSelf = true
	return d
}

// shimWorld returns a world with the items the shim tests use: the Fn
// traits (with FnOnce::Output), Clone, FnPtr/Code, String and S (both with
// Drop impls).
func shimWorld(t *testing.T) *world {
	w := newWorld(t, session.PanicUnwind)
	middle.AssociatedItemsQuery.ProvideFor(w.tcx, func(_ *middle.Ctxt, d base.DefId) *ty.AssocItems {
		var items []*ty.AssocItem
		for _, id := range w.assocIDs[d] {
			items = append(items, w.assoc[id])
		}
		return ty.NewAssocItems(items)
	})
	middle.CoroutineKindQuery.ProvideFor(w.tcx, func(*middle.Ctxt, base.DefId) ty.CoroutineKind { return ty.CoroutineKind{} })
	once := w.shimTrait("FnOnce", "Args")
	out := w.def(once, ty.DPTypeNs, "Output", base.DefAssocTy)
	w.names["FnOnce::Output"] = out
	w.setGenerics(out, once)
	w.assoc[out] = &ty.AssocItem{Def: out, Kind: ty.AssocType, Name: "Output", Container: ty.ContainerTrait, TraitItem: base.NoDef}
	w.assocIDs[once] = append(w.assocIDs[once], out)
	w.traitMethod(once, "FnOnce", "call_once", "<Self as FnOnce<Args>>::Output", "Self", "Args")
	w.setLang("fn_once", once)
	fnMut := w.shimTrait("FnMut", "Args")
	w.traitMethod(fnMut, "FnMut", "call_mut", "<Self as FnOnce<Args>>::Output", "&mut Self", "Args")
	w.setLang("fn_mut", fnMut)
	fn := w.shimTrait("Fn", "Args")
	w.traitMethod(fn, "Fn", "call", "<Self as FnOnce<Args>>::Output", "&Self", "Args")
	w.setLang("fn", fn)

	w.trait("Clone", nil, "clone(&Self) -> Self")
	w.setLang("code", w.structDef("Code", nil).Did)
	fnPtr := w.shimTrait("FnPtr")
	w.traitMethod(fnPtr, "FnPtr", "as_ptr", "NonNull<Code>", "Self")
	w.traitMethod(fnPtr, "FnPtr", "from_ptr", "Self", "NonNull<Code>")
	w.params = map[string]*ty.Ty{}

	w.structDef("String", nil, field{"v", "*mut u8"})
	w.dropImpl("String")
	w.tupleStruct("S", nil, "u32")
	w.dropImpl("S")
	return w
}

// checkShim compares shim body b with the rustc dump in testdata/shims/file.
func checkShim(t *testing.T, w *world, b *mir.Body, file string) {
	t.Helper()
	c := *b
	c.Source = mir.ItemSource(b.Source.DefId())
	checkBody(t, w, &c, readTestdata(t, "shims/"+file))
}

func TestShimFnPtr(t *testing.T) {
	for _, tc := range []struct{ file, method, fnTy string }{
		{"fnptr_call_once.mir", "FnOnce::call_once", "fn(i32) -> i32"},
		{"fnptr_call_mut.mir", "FnMut::call_mut", "fn(i32) -> i32"},
		{"fnptr_call.mir", "Fn::call", "fn(i32, u8) -> i32"},
	} {
		t.Run(tc.file, func(t *testing.T) {
			w := shimWorld(t)
			fp := w.ty(tc.fnTy)
			b := makeShim(w.tcx, ty.InstanceKind{Tag: ty.InstFnPtrShim, Def: w.lookup(tc.method), Ty: fp})
			if b.SpreadArg != mir.Local(2) {
				t.Errorf("spread arg = %v, want _2", b.SpreadArg)
			}
			checkShim(t, w, b, tc.file)
		})
	}
}

// TestShimFnItem is the FnPtrShim of a fn item type (rustc resolves
// `<fn item as FnOnce>::call_once` to it); its signature comes from the
// item's fn_sig.
func TestShimFnItem(t *testing.T) {
	w := shimWorld(t)
	w.fn("foo", nil, "i32", "i32")
	fd := w.ty("fn(i32) -> i32 {foo}")
	b := makeShim(w.tcx, ty.InstanceKind{Tag: ty.InstFnPtrShim, Def: w.lookup("FnOnce::call_once"), Ty: fd})
	checkShim(t, w, b, "fnitem_call_once.mir")
}

// closureTy declares a closure with upvars (types) and registers it for
// `{closure@...}` in MIR text.
func (w *world) closureTy(kind ty.ClosureKind, sig string, upvars ...string) *ty.Ty {
	d := w.def(w.root, ty.DPClosure, "", base.DefClosure)
	var ups []*ty.Ty
	for _, u := range upvars {
		ups = append(ups, w.ty(u))
	}
	c := ty.NewClosure(d, ty.NewClosureArgs(ty.NewArgs(), ty.FromClosureKind(kind), w.ty(sig), ty.NewTup(ups...)).Args)
	w.closureTys["*"] = c
	return c
}

func TestShimClosureOnce(t *testing.T) {
	w := shimWorld(t)
	c := w.closureTy(ty.ClosureFnMut, "fn(i32) -> i32", "&mut i32")
	k := ty.InstanceKind{Tag: ty.InstClosureOnceShim, Def: w.lookup("FnOnce::call_once"), Def2: c.DefId()}
	checkShim(t, w, makeShim(w.tcx, k), "closure_once.mir")
}

func TestShimVTable(t *testing.T) {
	w := shimWorld(t)
	k := ty.InstanceKind{Tag: ty.InstVTableShim, Def: w.lookup("FnOnce::call_once")}
	checkShim(t, w, makeShim(w.tcx, k), "vtable.mir")
}

func TestShimReify(t *testing.T) {
	w := shimWorld(t)
	tc := w.fn("tc", nil, "u32", "u32")
	b := makeShim(w.tcx, ty.InstanceKind{Tag: ty.InstReifyShim, Def: tc, Reify: ty.ReifyFnPtr})
	if b.SpreadArg != mir.NoLocal {
		t.Errorf("spread arg = %v", b.SpreadArg)
	}
	checkShim(t, w, b, "reify.mir")
}

func TestShimClone(t *testing.T) {
	for _, tc := range []struct{ file, self string }{
		{"clone_tuple.mir", "(u8, String)"},
		{"clone_fnptr.mir", "fn(i32) -> i32"},
		{"clone_unit.mir", "()"},
		{"clone_closure.mir", ""},
	} {
		t.Run(tc.file, func(t *testing.T) {
			w := shimWorld(t)
			var self *ty.Ty
			if tc.self == "" {
				self = w.closureTy(ty.ClosureFn, "fn() -> usize", "String", "u32")
			} else {
				self = w.ty(tc.self)
			}
			k := ty.InstanceKind{Tag: ty.InstCloneShim, Def: w.lookup("Clone::clone"), Ty: self}
			checkShim(t, w, makeShim(w.tcx, k), tc.file)
		})
	}
}

func TestShimFnPtrAsFromPtr(t *testing.T) {
	w := shimWorld(t)
	fp := w.ty("fn(i32) -> i32")
	checkShim(t, w, makeShim(w.tcx, ty.InstanceKind{Tag: ty.InstFnPtrAsPtrShim, Def: w.lookup("FnPtr::as_ptr"), Ty: fp}), "fnptr_as_ptr.mir")
	checkShim(t, w, makeShim(w.tcx, ty.InstanceKind{Tag: ty.InstFnPtrFromPtrShim, Def: w.lookup("FnPtr::from_ptr"), Ty: fp}), "fnptr_from_ptr.mir")
}

func TestShimThreadLocal(t *testing.T) {
	w := shimWorld(t)
	x := w.def(w.root, ty.DPValueNs, "X", base.DefStatic)
	w.typeOf[x] = ty.Types.U32
	b := makeShim(w.tcx, ty.InstanceKind{Tag: ty.InstThreadLocalShim, Def: x})
	if b.ArgCount != 0 || len(b.LocalDecls) != 1 || b.LocalDecls[0].Ty != ty.NewImmRef(ty.Types.U32) {
		t.Fatalf("bad thread-local shim locals: %+v", b.LocalDecls)
	}
	bb := b.Block(mir.StartBlock)
	if len(bb.Statements) != 1 {
		t.Fatalf("statements: %v", bb.Statements)
	}
	place, rv, ok := bb.Statements[0].AsAssign()
	tl, isTL := rv.(*mir.ThreadLocalRef)
	if !ok || place.Local != mir.ReturnPlace || !isTL || tl.Def != x {
		t.Fatalf("bad statement %+v", bb.Statements[0])
	}
	if _, ok := bb.Terminator.Kind.(*mir.Return); !ok {
		t.Fatalf("terminator %v", bb.Terminator.Kind.Name())
	}
}

func TestShimAdtCtor(t *testing.T) {
	w := shimWorld(t)
	tAdt := w.tupleStruct("T", nil, "i32", "u8")
	vAdt := w.enumDef("V", nil, tupleVariant("X", "i32", "u64"), tupleVariant("Y"))
	w.names["V::X"] = vAdt.Variants[0].CtorDef
	for _, tc := range []struct {
		ctor base.DefId
		file string
	}{{tAdt.Variants[0].CtorDef, "ctor_struct.mir"}, {vAdt.Variants[0].CtorDef, "ctor_variant.mir"}} {
		b := buildAdtCtor(w.tcx, tc.ctor)
		// The validator rejects an active field on non-union aggregates.
		validateBody(w.tcx, b, "test")
		if b.Phase != mir.PhaseRuntimeOptimized || b.MentionedItems == nil {
			t.Errorf("%s: phase %v, mentioned items %v", tc.file, b.Phase, b.MentionedItems)
		}
		// The dump header names the ctor like its ADT; print the expected
		// body as the ctor's.
		want := w.parseMirBody(readTestdata(t, "shims/"+tc.file))
		want.Source = mir.ItemSource(tc.ctor)
		if got, exp := w.printMir(b), w.printMir(want); got != exp {
			t.Errorf("%s: MIR mismatch\n%s", tc.file, lineDiff(exp, got))
		}
	}
}

// dropWorld adds the types of testdata/shims/drop_glue.rs.
func dropWorld(t *testing.T) *world {
	w := shimWorld(t)
	w.structDef("P", nil, field{"a", "S"}, field{"b", "String"})
	w.enumDef("E", nil, tupleVariant("A", "S"), tupleVariant("B", "u8"), tupleVariant("C"))
	w.enumDef("V", nil, tupleVariant("X", "i32", "S"), tupleVariant("Y"))
	w.dropImpl("Box")
	return w
}

func TestShimDropGlue(t *testing.T) {
	for _, tc := range []struct{ file, t string }{
		{"drop_struct_dtor.mir", "S"},
		{"drop_struct_fields.mir", "P"},
		{"drop_enum.mir", "E"},
		{"drop_enum_fields.mir", "V"},
		{"drop_tuple.mir", "(S, u8, S)"},
		{"drop_array.mir", "[S; 3]"},
		{"drop_slice.mir", "[S]"},
		{"drop_box.mir", "Box<S>"},
	} {
		t.Run(tc.file, func(t *testing.T) {
			w := dropWorld(t)
			k := ty.InstanceKind{Tag: ty.InstDropGlue, Def: w.lookup("drop_glue"), Ty: w.ty(tc.t)}
			checkShim(t, w, makeShim(w.tcx, k), tc.file)
		})
	}
}

func TestShimEmptyDropGlue(t *testing.T) {
	w := shimWorld(t)
	b := makeShim(w.tcx, ty.InstanceKind{Tag: ty.InstDropGlue, Def: w.lookup("drop_glue")})
	checkShim(t, w, b, "drop_empty.mir")
	if !b.IsPolymorphic {
		t.Errorf("empty drop glue should be polymorphic")
	}
}
