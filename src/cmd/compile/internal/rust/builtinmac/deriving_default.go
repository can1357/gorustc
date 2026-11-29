package builtinmac

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/syntax"
)

// This file ports rustc_builtin_macros/src/deriving/default.rs.

// expandDerivingDefault derives Default: `Default::default()` for every
// field (or the field's default value), and the `#[default]` variant of an
// enum.
func expandDerivingDefault(cx *ExtCtxt, span base.Span, item *syntax.Item, push func(*syntax.Item), isConst bool) error {
	d := &nonVariantDefaultAttrDetector{cx: cx}
	d.VisitItem(d, item)
	if d.err != nil {
		return d.err
	}

	typeIdent := itemIdent(item)
	td := &traitDef{
		span:            span,
		path:            cx.StdPath(span, "default", "Default"),
		skipPathAsBound: hasADefaultVariant(item),
		methods: []*methodDef{{
			name:                      "default",
			generics:                  cx.EmptyGenerics(span),
			retTy:                     cx.TySelf(span),
			attributes:                []*syntax.Attribute{cx.GeneratedAttr(span, syntax.GeneratedAttr{Kind: syntax.GenInline})},
			fieldlessVariantsStrategy: defaultFieldless,
			combineSubstructure: func(cx *ExtCtxt, traitSpan base.Span, substr substructure) (blockOrExpr, error) {
				switch substr.kind {
				case subStaticStruct:
					// `Self` cannot be used here (rust-lang/rust#163800).
					return defaultStructSubstructure(cx, traitSpan, substr.vdata, typeIdent), nil
				case subStaticEnum:
					return defaultEnumSubstructure(cx, traitSpan, substr.enumDef)
				}
				base.Bugf("unexpected substructure in `derive(Default)`")
				return blockOrExpr{}, nil
			},
		}},
		isConst: isConst,
	}
	return td.expand(cx, item, push)
}

// defaultCall is rustc's `default_call`: `$crate::default::Default::default()`.
func defaultCall(cx *ExtCtxt, span base.Span) *syntax.Expr {
	return cx.ExprCallGlobal(span, cx.StdPath(span, "default", "Default", "default"), nil)
}

// fieldDefaultValue is the value of a field: its default value as an
// inline const, or `Default::default()` at span.
func fieldDefaultValue(cx *ExtCtxt, field *syntax.FieldDef, span base.Span) *syntax.Expr {
	if dv := field.DefaultValue(); dv != nil {
		return cx.Expr(dv.Value.Span, &syntax.ExprConstBlock{AnonConst: CloneAnonConst(dv)})
	}
	return defaultCall(cx, span)
}

// defaultStructSubstructure is rustc's `default_struct_substructure`.
func defaultStructSubstructure(cx *ExtCtxt, traitSpan base.Span, vdata *syntax.VariantData, typeIdent base.Ident) blockOrExpr {
	// Structs without fields use `Type {}` rather than `Type`, which
	// attribute macros after derives rely on (rust-lang/rust#164078).
	if len(vdata.Fields) == 0 {
		return newExpr(cx.ExprStructIdent(traitSpan, typeIdent, nil))
	}
	var expr *syntax.Expr
	switch vdata.Kind {
	case syntax.VariantTuple:
		exprs := make([]*syntax.Expr, len(vdata.Fields))
		for i, f := range vdata.Fields {
			exprs[i] = defaultCall(cx, f.Span.WithCtxt(traitSpan.Ctxt))
		}
		expr = cx.ExprCallIdent(traitSpan, typeIdent, exprs)
	case syntax.VariantStruct:
		fields := make([]*syntax.ExprField, len(vdata.Fields))
		for i, f := range vdata.Fields {
			span := f.Span.WithCtxt(traitSpan.Ctxt)
			fields[i] = cx.FieldImm(span, f.Ident, fieldDefaultValue(cx, f, span))
		}
		expr = cx.ExprStructIdent(traitSpan, typeIdent, fields)
	default:
		expr = cx.ExprIdent(traitSpan, typeIdent)
	}
	return newExpr(expr)
}

// defaultEnumSubstructure is rustc's `default_enum_substructure`.
func defaultEnumSubstructure(cx *ExtCtxt, traitSpan base.Span, enumDef *syntax.EnumDef) (blockOrExpr, error) {
	v, err := extractDefaultVariant(cx, enumDef, traitSpan)
	if err != nil {
		return blockOrExpr{}, err
	}
	if err := validateDefaultAttribute(v); err != nil {
		return blockOrExpr{}, err
	}
	path := cx.Path(v.Span, ident(syntax.KwSelfUpper, v.Span), v.Ident)
	switch v.Data.Kind {
	case syntax.VariantUnit:
		return newExpr(cx.ExprPath(path)), nil
	case syntax.VariantStruct:
		// Only with `default_field_values`, every field having a default.
		fields := make([]*syntax.ExprField, len(v.Data.Fields))
		for i, f := range v.Data.Fields {
			fields[i] = cx.FieldImm(f.Span, f.Ident, fieldDefaultValue(cx, f, f.Span))
		}
		return newExpr(cx.ExprStruct(v.Span, path, fields)), nil
	}
	base.Bugf("encountered tuple variant annotated with `#[default]`")
	return blockOrExpr{}, nil
}

// containsAttrName is rustc's `attr::contains_name`.
func containsAttrName(attrs []*syntax.Attribute, name string) bool {
	for _, a := range attrs {
		if a.HasName(name) {
			return true
		}
	}
	return false
}

// extractDefaultVariant is rustc's `extract_default_variant`: the one
// variant marked `#[default]`, which must be a unit variant (or, with
// `default_field_values`, a struct variant whose fields all have defaults)
// and not `#[non_exhaustive]`.
func extractDefaultVariant(cx *ExtCtxt, enumDef *syntax.EnumDef, traitSpan base.Span) (*syntax.Variant, error) {
	var defaults []*syntax.Variant
	for _, v := range enumDef.Variants {
		if containsAttrName(v.Attrs, "default") {
			defaults = append(defaults, v)
		}
	}
	switch len(defaults) {
	case 0:
		return nil, errorf(traitSpan, "`#[derive(Default)]` on enum with no `#[default]`")
	case 1:
	default:
		return nil, errorf(traitSpan, "multiple declared defaults")
	}
	v := defaults[0]

	dfv := cx.Host.FeatureEnabled("default_field_values")
	allDefaults := v.Data.Kind == syntax.VariantStruct && len(v.Data.Fields) != 0
	for _, f := range v.Data.Fields {
		if f.DefaultValue() == nil {
			allDefaults = false
		}
	}
	if !(dfv && allDefaults) && v.Data.Kind != syntax.VariantUnit {
		return nil, errorf(v.Ident.Span, "the `#[default]` attribute may only be used on unit enum variants%s", nonUnitDefaultPost(dfv))
	}
	if containsAttrName(v.Attrs, "non_exhaustive") {
		return nil, errorf(v.Ident.Span, "default variant must be exhaustive")
	}
	return v, nil
}

// nonUnitDefaultPost is the end of rustc's NonUnitDefault message.
func nonUnitDefaultPost(defaultFieldValues bool) string {
	if defaultFieldValues {
		return " or variants where every field has a default value"
	}
	return ""
}

// validateDefaultAttribute is rustc's `validate_default_attribute`.
func validateDefaultAttribute(v *syntax.Variant) error {
	var attrs []*syntax.Attribute
	for _, a := range v.Attrs {
		if a.HasName("default") {
			attrs = append(attrs, a)
		}
	}
	switch len(attrs) {
	case 0:
		base.Bugf("this method must only be called with a variant that has a `#[default]` attribute")
	case 1:
	default:
		return errorf(v.Ident.Span, "multiple `#[default]` attributes")
	}
	if !attrs[0].IsWord() {
		return errorf(attrs[0].Span, "`#[default]` attribute does not accept a value")
	}
	return nil
}

// nonVariantDefaultAttrDetector is rustc's DetectNonVariantDefaultAttr:
// `#[default]` anywhere but on a variant is an error.
type nonVariantDefaultAttrDetector struct {
	syntax.DefaultVisitor
	cx  *ExtCtxt
	err error
}

func (d *nonVariantDefaultAttrDetector) VisitAttribute(v syntax.Visitor, a *syntax.Attribute) {
	if a.HasName("default") && d.err == nil {
		d.err = errorf(a.Span, "the `#[default]` attribute may only be used on unit enum variants%s",
			nonUnitDefaultPost(d.cx.Host.FeatureEnabled("default_field_values")))
	}
	syntax.WalkAttribute(v, a)
}

func (d *nonVariantDefaultAttrDetector) VisitVariant(v syntax.Visitor, vr *syntax.Variant) {
	v.VisitIdent(v, vr.Ident)
	v.VisitVis(v, &vr.Vis)
	v.VisitVariantData(v, &vr.Data)
	if vr.DisrExpr != nil {
		v.VisitAnonConst(v, vr.DisrExpr)
	}
	for _, a := range vr.Attrs {
		syntax.WalkAttribute(v, a)
	}
}

// hasADefaultVariant is rustc's `has_a_default_variant`: whether a
// top-level variant of the enum is marked `#[default]`.
func hasADefaultVariant(item *syntax.Item) bool {
	f := &defaultVariantFinder{}
	f.VisitItem(f, item)
	return f.found
}

// defaultVariantFinder is the visitor of rustc's `has_a_default_variant`;
// it does not walk into variants.
type defaultVariantFinder struct {
	syntax.DefaultVisitor
	found bool
}

func (f *defaultVariantFinder) VisitVariant(_ syntax.Visitor, vr *syntax.Variant) {
	if containsAttrName(vr.Attrs, "default") {
		f.found = true
	}
}
