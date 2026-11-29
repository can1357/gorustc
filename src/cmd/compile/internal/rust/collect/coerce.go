package collect

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/ty"
)

func init() {
	providers = append(providers, func() {
		middle.CoerceUnsizedInfoQuery.Provide(coerceUnsizedInfo)
	})
}

// coerceUnsizedInfo finds the field of a struct `CoerceUnsized` impl
// whose type changes between the impl's self type and the trait's target
// (rustc coerce_unsized_info; the well-formedness checks are dropped).
func coerceUnsizedInfo(tcx *middle.Ctxt, impl base.DefId) ty.CustomCoerceUnsized {
	source := tcx.TypeOf(impl)
	tr, ok := tcx.ImplTraitRef(impl)
	if !ok {
		base.Bugf("coerce_unsized_info: %v is not a trait impl", tcx.DefPathDebugStr(impl))
	}
	target := tr.Args.TypeAt(1)
	if source.Kind() != ty.Adt || target.Kind() != ty.Adt || !source.AdtDef().IsStruct() || source.AdtDef() != target.AdtDef() {
		base.Bugf("coerce_unsized_info: %v is not a struct CoerceUnsized impl (%v -> %v)", tcx.DefPathDebugStr(impl), source, target)
	}
	adt := source.AdtDef()
	field := -1
	for i, f := range adt.NonEnumVariant().Fields {
		fty := tcx.TypeOf(f.Did)
		if fty.HasAliases() {
			if n, ok := middle.TryNormalizeErasingRegionsOf(tcx, tcx.TypingEnvNonBodyAnalysis(adt.Did), fty); ok {
				fty = n
			}
		}
		if fty.IsPhantomData() {
			continue
		}
		if ty.Instantiate(tcx.TypeOf(f.Did), source.Args()) == ty.Instantiate(tcx.TypeOf(f.Did), target.Args()) {
			continue
		}
		if field >= 0 {
			base.Bugf("coerce_unsized_info: %v changes more than one field", tcx.DefPathDebugStr(impl))
		}
		field = i
	}
	if field < 0 {
		base.Bugf("coerce_unsized_info: %v changes no field", tcx.DefPathDebugStr(impl))
	}
	return ty.CustomCoerceUnsized{Field: field}
}
