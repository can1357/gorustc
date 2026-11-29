package mirutil

import (
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/layout"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/ty"
)

// TestAdtConstantPrinting checks aggregate constants against real rustc
// (-O output of `const S {{ a: 1_i32, b: 2_u8 }}`, `const PhantomData::<i32>`,
// `const U {{  }}`).
func TestAdtConstantPrinting(t *testing.T) {
	fe := newFidelityEnv(t)
	T := ty.Types
	core := fe.roots["core"]
	marker := fe.def(core, ty.DPTypeNs, "marker", base.DefMod)
	pd := fe.adt(marker, "PhantomData", ty.AdtStruct, variant{name: "PhantomData", hasCtor: true, ctor: base.CtorConst})
	fe.typeParams(pd.Did, "T")
	fe.reexport(pd.Did, marker, "PhantomData", true)
	u := fe.adt(fe.roots["a"], "U", ty.AdtStruct, variant{name: "U"})
	pdTy := ty.NewAdt(pd, ty.NewArgsFromTys(T.I32))
	uTy := ty.NewAdt(u, ty.GenericArgs{})

	scalar := layout.BackendRepr{Kind: layout.ReprScalar}
	middle.LayoutOfQuery.ProvideFor(fe.tcx, func(_ *middle.Ctxt, k middle.LayoutKey) middle.LayoutResult {
		d := &layout.LayoutData{BackendRepr: scalar, Variants: layout.Variants{Kind: layout.VariantsSingle}}
		switch k.Ty {
		case T.I32:
			d.Size = 4
		case T.U8:
			d.Size = 1
		case fe.sTy:
			d.Size = 8
			d.BackendRepr = layout.MemoryRepr(true)
			d.Fields = layout.FieldsShape{Kind: layout.FieldsArbitrary, Offsets: []layout.Size{0, 4}}
		default:
			t.Fatalf("unexpected layout_of(%v)", k.Ty)
		}
		return middle.LayoutResult{Layout: layout.TyAndLayout{Ty: k.Ty, LayoutData: d}}
	})
	alloc := mir.NewAllocation(8, 4, true, ty.Immut)
	alloc.Bytes[0], alloc.Bytes[4] = 1, 2
	id := fe.tcx.AllocMap().ReserveAndSetMemoryDedup(alloc, 0)

	env := PrintEnv(fe.tcx)
	cases := []struct {
		c    mir.Const
		want string
	}{
		{mir.ZeroSizedConst(pdTy), "const PhantomData::<i32>"},
		{mir.ZeroSizedConst(uTy), "const U {{  }}"},
		{mir.ValConst(mir.IndirectValue(id, 0), fe.sTy), "const S {{ a: 1_i32, b: 2_u8 }}"},
	}
	for _, c := range cases {
		got := mir.NormalizeForDiff(mir.FormatConstOperand(env, &mir.ConstOperand{Const: c.c}))
		if got != c.want+"\n" {
			t.Errorf("got %q, want %q", got, c.want)
		}
	}
}

// TestEnumConstantPrinting checks multi-variant enum constants (direct
// and niche tags) against real rustc (-O: `const Option::<u8>::Some(3_u8)`,
// `const Option::<bool>::None`; braced variants print like braced structs).
func TestEnumConstantPrinting(t *testing.T) {
	fe := newFidelityEnv(t)
	T := ty.Types
	optU8 := ty.NewAdt(fe.option, ty.NewArgsFromTys(T.U8))
	optBool := ty.NewAdt(fe.option, ty.NewArgsFromTys(T.Bool))
	u8Tag := layout.UnitScalar(layout.IntPrim(layout.I8, false))
	scalar := layout.BackendRepr{Kind: layout.ReprScalar}
	single := layout.Variants{Kind: layout.VariantsSingle}
	tagFields := layout.FieldsShape{Kind: layout.FieldsArbitrary, Offsets: []layout.Size{0}}
	middle.LayoutOfQuery.ProvideFor(fe.tcx, func(_ *middle.Ctxt, k middle.LayoutKey) middle.LayoutResult {
		var d *layout.LayoutData
		switch k.Ty {
		case T.U8, T.Bool:
			d = &layout.LayoutData{Size: 1, BackendRepr: scalar, Variants: single}
		case T.I64:
			d = &layout.LayoutData{Size: 8, BackendRepr: scalar, Variants: single}
		case optU8:
			d = &layout.LayoutData{Size: 2, BackendRepr: layout.MemoryRepr(true), Fields: tagFields, Variants: layout.Variants{
				Kind: layout.VariantsMultiple, Tag: u8Tag, TagEncoding: layout.TagEncoding{Kind: layout.TagDirect},
				List: []layout.VariantLayout{{Size: 1}, {Size: 2, FieldOffsets: []layout.Size{1}}},
			}}
		case optBool:
			d = &layout.LayoutData{Size: 1, BackendRepr: scalar, Fields: tagFields, Variants: layout.Variants{
				Kind: layout.VariantsMultiple, Tag: u8Tag,
				TagEncoding: layout.TagEncoding{Kind: layout.TagNiche, UntaggedVariant: 1, NicheStart: base.U128From64(2)},
				List:        []layout.VariantLayout{{Size: 1}, {Size: 1, FieldOffsets: []layout.Size{0}}},
			}}
		case fe.eTy:
			d = &layout.LayoutData{Size: 16, BackendRepr: layout.MemoryRepr(true), Fields: tagFields, Variants: layout.Variants{
				Kind: layout.VariantsMultiple, Tag: u8Tag, TagEncoding: layout.TagEncoding{Kind: layout.TagDirect},
				List: []layout.VariantLayout{{Size: 2, FieldOffsets: []layout.Size{1}}, {Size: 16, FieldOffsets: []layout.Size{8}}, {Size: 1}},
			}}
		default:
			t.Fatalf("unexpected layout_of(%v)", k.Ty)
		}
		return middle.LayoutResult{Layout: layout.TyAndLayout{Ty: k.Ty, LayoutData: d}}
	})
	mem := func(b ...byte) mir.AllocId {
		return fe.tcx.AllocMap().ReserveAndSetMemoryDedup(mir.AllocationFromBytes(b, 8, ty.Immut), 0)
	}
	cases := []struct {
		c    mir.Const
		want string
	}{
		{mir.ValConst(mir.IndirectValue(mem(1, 3), 0), optU8), "const Option::<u8>::Some(3_u8)"},
		{mir.ValConst(mir.IndirectValue(mem(0, 0xaa), 0), optU8), "const Option::<u8>::None"},
		{mir.ScalarConst(mir.ScalarFromUint(base.U128From64(2), 1), optBool), "const Option::<bool>::None"},
		{mir.ScalarConst(mir.ScalarFromUint(base.U128From64(1), 1), optBool), "const Option::<bool>::Some(true)"},
		{mir.ValConst(mir.IndirectValue(mem(1, 0, 0, 0, 0, 0, 0, 0, 7, 0, 0, 0, 0, 0, 0, 0), 0), fe.eTy), "const E::B {{ x: 7_i64 }}"},
		{mir.ValConst(mir.IndirectValue(mem(2, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0), 0), fe.eTy), "const E::C"},
	}
	env := PrintEnv(fe.tcx)
	for _, c := range cases {
		if got := mir.FormatConstOperand(env, &mir.ConstOperand{Const: c.c}); got != c.want {
			t.Errorf("got %q, want %q", got, c.want)
		}
	}
	// An uninitialized tag cannot be destructured: rustc's raw fallback.
	a := mir.NewAllocation(2, 1, false, ty.Immut)
	id := fe.tcx.AllocMap().ReserveAndSetMemoryDedup(a, 0)
	if _, _, _, ok := DestructureConst(fe.tcx, mir.IndirectValue(id, 0), optU8); ok {
		t.Errorf("uninitialized enum destructured")
	}
}

// TestCastPrintsUntrimmed checks that casts print under
// with_no_trimmed_paths like rustc (`outer::inner::map as fn(i32) -> i32`)
// while a plain fn item constant prints trimmed (`map`).
func TestCastPrintsUntrimmed(t *testing.T) {
	fe := newFidelityEnv(t)
	outer := fe.def(fe.roots["a"], ty.DPTypeNs, "outer", base.DefMod)
	inner := fe.def(outer, ty.DPTypeNs, "inner", base.DefMod)
	m := fe.fnDef(inner, "map")
	fe.trimmed[m] = "map"
	c := &mir.ConstOperand{Const: mir.ValConst(mir.ZeroSizedValue, ty.NewFnDef(m, ty.GenericArgs{}))}
	env := PrintEnv(fe.tcx)
	if got, want := mir.FormatConstOperand(env, c), "map"; got != want {
		t.Errorf("fn item constant: got %q, want %q", got, want)
	}
	cast := &mir.Cast{Kind: mir.CastKind{Kind: mir.CastTransmute}, Operand: mir.ConstantOf(c), Ty: ty.Types.Usize}
	if got, want := mir.FormatRvalue(env, cast), "outer::inner::map as usize (Transmute)"; got != want {
		t.Errorf("cast: got %q, want %q", got, want)
	}
}
