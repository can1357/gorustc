package collect

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/syntax"
	"cmd/compile/internal/rust/ty"
)

func init() { providers = append(providers, provideIntrinsic) }

func provideIntrinsic() { middle.IntrinsicQuery.Provide(intrinsicRaw) }

// intrinsicRaw recognises `#[rustc_intrinsic]` fns of crates with
// `#![feature(intrinsics)]` (rustc_middle/src/ty/util.rs intrinsic_raw). An
// intrinsic must be overridden by the backend unless it is a free fn with
// a fallback body.
func intrinsicRaw(tcx *middle.Ctxt, def base.DefId) *ty.IntrinsicDef {
	attrs := tcx.Attrs(def)
	if !tcx.FeatureEnabled(def.Krate, "intrinsics") || !syntax.ContainsAttrName(attrs, "rustc_intrinsic") {
		return nil
	}
	mustBeOverridden := true
	if it, ok := tcx.HirNodeByDefId(def).(*hir.Item); ok {
		if f, ok := it.Kind.(*hir.ItemFn); ok {
			mustBeOverridden = !f.HasBody
		}
	}
	return &ty.IntrinsicDef{
		Name:                tcx.ItemName(def),
		MustBeOverridden:    mustBeOverridden,
		ConstStableIndirect: syntax.ContainsAttrName(attrs, "rustc_intrinsic_const_stable_indirect"),
	}
}
