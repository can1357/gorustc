package builtinmac

import (
	"slices"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/syntax"
)

// This file ports rustc_builtin_macros/src/deriving/reborrow.rs.

// expandDerivingReborrow derives the marker trait Reborrow for a struct.
func expandDerivingReborrow(cx *ExtCtxt, span base.Span, item *syntax.Item, push func(*syntax.Item), _ bool) error {
	id, generics, err := reborrowStructDef(span, item, "Reborrow")
	if err != nil {
		return err
	}
	selfArgs := make([]syntax.GenericArg, len(generics.Params))
	for i, p := range generics.Params {
		selfArgs[i] = genericParamToArg(cx, p, p.Span())
	}
	pushMarkerImpl(cx, span, id, generics, "Reborrow", nil, selfArgs, push)
	return nil
}

// expandDerivingCoerceShared derives `CoerceShared<Target>` for a struct
// marked `#[coerce_shared(Target<'a, ..>)]`.
func expandDerivingCoerceShared(cx *ExtCtxt, span base.Span, item *syntax.Item, push func(*syntax.Item), _ bool) error {
	id, generics, err := reborrowStructDef(span, item, "CoerceShared")
	if err != nil {
		return err
	}
	selfArgs := make([]syntax.GenericArg, len(generics.Params))
	for i, p := range generics.Params {
		selfArgs[i] = genericParamToArg(cx, p, p.Span())
	}
	target, traitGenerics, err := coerceSharedTarget(cx, span, item, generics)
	if err != nil {
		return err
	}
	pushMarkerImpl(cx, span, id, &traitGenerics, "CoerceShared", []syntax.GenericArg{target}, selfArgs, push)
	return nil
}

// reborrowStructDef is rustc's `struct_def`: these derives only apply to
// structs.
func reborrowStructDef(span base.Span, item *syntax.Item, traitName string) (base.Ident, *syntax.Generics, error) {
	kind := "item"
	switch k := item.Kind.(type) {
	case *syntax.ItemStruct:
		return k.Ident, &k.Generics, nil
	case *syntax.ItemEnum:
		kind = "enum"
	case *syntax.ItemUnion:
		kind = "union"
	}
	return base.Ident{}, nil, errorf(span, "`derive(%s)` is only supported for structs, not %ss", traitName, kind)
}

const malformedCoerceShared = "malformed `#[coerce_shared(Target)]` attribute for `derive(CoerceShared)`"

// coerceSharedTarget is rustc's `coerce_shared_target`: the target type of
// `#[coerce_shared(Target<'a>)]` with each lifetime argument `'a` replaced
// by a fresh `'a_`, and the impl generics: the struct's lifetimes, the
// fresh lifetimes, the struct's other parameters, and `'a: 'a_` added to
// the struct's where clause.
func coerceSharedTarget(cx *ExtCtxt, span base.Span, item *syntax.Item, source *syntax.Generics) (*syntax.Ty, syntax.Generics, error) {
	var attr *syntax.Attribute
	for _, a := range item.Attrs {
		if !a.HasName("coerce_shared") {
			continue
		}
		if attr != nil {
			return nil, syntax.Generics{}, errorf(a.Span, "duplicate `#[coerce_shared(Target)]` attribute for `derive(CoerceShared)`")
		}
		attr = a
	}
	if attr == nil {
		return nil, syntax.Generics{}, errorf(span, "`derive(CoerceShared)` requires exactly one `#[coerce_shared(Target)]` attribute")
	}
	if attr.Kind != syntax.AttrNormal {
		base.Bugf("unexpected non-normal `coerce_shared` attribute")
	}
	args := &attr.Normal.Item.Args
	if args.Kind != syntax.AttrArgsDelimited || args.Delim.Delim.Kind != syntax.DelimParen || args.Delim.Tokens.IsEmpty() {
		return nil, syntax.Generics{}, errorf(attr.Span, malformedCoerceShared)
	}

	p := cx.NewParser(args.Delim.Tokens)
	target, err := p.ParseTy()
	if err != nil || !p.AtEOF() {
		return nil, syntax.Generics{}, errorf(attr.Span, malformedCoerceShared)
	}
	tp, ok := target.Kind.(*syntax.TyPath)
	if !ok {
		return nil, syntax.Generics{}, errorf(target.Span, malformedCoerceShared)
	}
	if len(tp.Path.Segments) == 0 {
		return nil, syntax.Generics{}, errorf(tp.Path.Span, malformedCoerceShared)
	}
	last := &tp.Path.Segments[len(tp.Path.Segments)-1]
	targetArgs, ok := last.Args.(*syntax.AngleBracketedArgs)
	if !ok {
		return nil, syntax.Generics{}, errorf(last.Span(), malformedCoerceShared)
	}

	// The lifetime names generated names must not collide with.
	var ltNames []string
	for _, a := range targetArgs.Args {
		if lt, ok := a.(*syntax.Lifetime); ok && !slices.Contains(ltNames, lt.Ident.Name) {
			ltNames = append(ltNames, lt.Ident.Name)
		}
	}

	traitParams := make([]*syntax.GenericParam, 0, len(source.Params)+len(ltNames))
	traitWhereClause := syntax.WhereClause{
		HasWhereToken: source.WhereClause.HasWhereToken,
		Span:          source.WhereClause.Span,
	}
	for _, wp := range source.WhereClause.Predicates {
		traitWhereClause.Predicates = append(traitWhereClause.Predicates, CloneWherePredicate(wp))
	}

	// The struct's lifetimes come first.
	ltCount := 0
	for _, sp := range source.Params {
		if _, ok := sp.Kind.(*syntax.GenericParamLifetime); !ok {
			break
		}
		traitParams = append(traitParams, CloneGenericParam(sp))
		ltCount++
	}

	// Replace each lifetime argument 'a of the target by a new 'a_ with
	// 'a: 'a_.
	for i, a := range targetArgs.Args {
		arg, ok := a.(*syntax.Lifetime)
		if !ok {
			continue
		}
		name := arg.Ident.Name + "_"
		for slices.Contains(ltNames, name) {
			name += "_"
		}
		ltNames = append(ltNames, name)

		lt := syntax.Lifetime{Ident: base.Ident{Name: name}}
		traitParams = append(traitParams, cx.LifetimeParam(lt.Ident, nil))
		traitWhereClause.Predicates = append(traitWhereClause.Predicates, cx.WhereOutlives(*arg, lt))
		newLt := lt
		targetArgs.Args[i] = &newLt
	}

	// The struct's other parameters follow the lifetimes.
	for _, sp := range source.Params[ltCount:] {
		traitParams = append(traitParams, CloneGenericParam(sp))
	}

	return target, syntax.Generics{Params: traitParams, WhereClause: traitWhereClause, Span: span}, nil
}

// pushMarkerImpl is rustc's `push_marker_impl`: `impl $crate::marker::Trait
// <traitArgs> for Ident<selfArgs> {}` with generics without defaults.
func pushMarkerImpl(cx *ExtCtxt, span base.Span, id base.Ident, generics *syntax.Generics, traitName string,
	traitArgs, selfArgs []syntax.GenericArg, push func(*syntax.Item)) {
	traitPath := cx.StdPathAll(span, []string{"marker", traitName}, traitArgs)
	traitRef := cx.TraitRef(traitPath)
	selfTy := cx.TyPath(cx.PathAll(span, []base.Ident{id}, selfArgs))
	push(cx.ItemTraitImpl(span,
		[]*syntax.Attribute{cx.GeneratedAttr(span, syntax.GeneratedAttr{Kind: syntax.GenAutomaticallyDerived})},
		genericsWithoutDefaults(generics), syntax.Safety{}, false, traitRef, selfTy, nil))
}
