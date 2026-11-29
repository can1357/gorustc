package builtinmac

import (
	"slices"
	"strconv"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/syntax"
)

// This file ports rustc_builtin_macros/src/deriving/generic/mod.rs: the
// machinery shared by the derives that produce trait impls with methods
// (TraitDef, MethodDef, Substructure) and the field/variant matching
// strategies.

// traitDef describes the impl a derive produces (rustc's TraitDef).
type traitDef struct {
	// span is the span of the `#[derive(Foo)]` path, in the def-site
	// context of the derive's expansion.
	span base.Span
	// path is the trait, including any type arguments.
	path syntax.Path
	// skipPathAsBound skips adding the trait itself as a bound on the type
	// parameters of the type.
	skipPathAsBound bool
	// needsCopyAsBoundIfPacked adds `Copy` as a bound on type parameters
	// of a packed struct.
	needsCopyAsBoundIfPacked bool
	// additionalBounds are bounds required of the type parameters other
	// than the trait itself.
	additionalBounds []syntax.Path
	// supportsUnions reports whether the trait can be derived for unions.
	supportsUnions bool
	methods        []*methodDef
	isConst        bool
	// safety is the safety of the impl.
	safety syntax.Safety
	// undocumented is the negation of rustc's `document`: the impl gets
	// `#[doc(hidden)]`.
	undocumented bool
}

// methodDef describes one method of a derived impl (rustc's MethodDef).
type methodDef struct {
	name     string
	generics syntax.Generics
	// explicitSelf reports whether there is a `&self` argument; otherwise
	// the method is static.
	explicitSelf bool
	// nonselfArgs are the arguments other than self.
	nonselfArgs []nonselfArg
	// hasOtherSelflikeArg reports whether the first non-self argument is
	// another `&Self`.
	hasOtherSelflikeArg       bool
	retTy                     *syntax.Ty
	attributes                []*syntax.Attribute
	fieldlessVariantsStrategy fieldlessVariantsStrategy
	combineSubstructure       combineSubstructureFunc
}

// nonselfArg is a method argument other than self.
type nonselfArg struct {
	ty   *syntax.Ty
	name string
}

// fieldlessVariantsStrategy is how a method handles fieldless enum
// variants (rustc's FieldlessVariantsStrategy).
type fieldlessVariantsStrategy uint8

const (
	// unifyFieldless combines fieldless variants into a single match arm,
	// relying on the discriminant having been looked at.
	unifyFieldless fieldlessVariantsStrategy = iota
	// defaultFieldless handles fieldless variants like any other variant.
	defaultFieldless
)

// fieldInfo summarizes one field for a method body (rustc's FieldInfo).
type fieldInfo struct {
	span base.Span
	// name is the field's identifier; Name is "" for tuple fields.
	name base.Ident
	// selfExpr is a reference to the field of self.
	selfExpr *syntax.Expr
	// otherSelflikeExpr is a reference to the field of the other self-like
	// argument, or nil.
	otherSelflikeExpr *syntax.Expr
	maybeScalar       bool
}

// substructureKind is the tag of a substructure.
type substructureKind uint8

const (
	// subStruct: a non-static method where Self is a struct (vdata,
	// fields).
	subStruct substructureKind = iota
	// subEnumMatching: all self-like arguments are the same variant
	// (variant, fields).
	subEnumMatching
	// subEnumDiscr: the discriminant of an enum; matchExpr is the
	// expression to combine the discriminant expression with, or nil.
	subEnumDiscr
	// subStaticStruct: a static method where Self is a struct (vdata).
	subStaticStruct
	// subStaticEnum: a static method where Self is an enum (enumDef).
	subStaticEnum
)

// substructure is rustc's Substructure.
type substructure struct {
	kind      substructureKind
	vdata     *syntax.VariantData
	variant   *syntax.Variant
	fields    []fieldInfo
	matchExpr *syntax.Expr
	enumDef   *syntax.EnumDef
}

// combineSubstructureFunc builds a method body from the fields (rustc's
// CombineSubstructureFunc).
type combineSubstructureFunc func(cx *ExtCtxt, span base.Span, substr substructure) (blockOrExpr, error)

// typeParameter is a type found in a field type that mentions a type
// parameter, with the binder parameters in scope.
type typeParameter struct {
	boundGenericParams []*syntax.GenericParam
	ty                 *syntax.Ty
}

// blockOrExpr is rustc's BlockOrExpr: statements followed by an optional
// expression, used as a block or as an expression as needed.
type blockOrExpr struct {
	stmts []*syntax.Stmt
	expr  *syntax.Expr
}

func newStmts(stmts []*syntax.Stmt) blockOrExpr { return blockOrExpr{stmts: stmts} }
func newExpr(e *syntax.Expr) blockOrExpr        { return blockOrExpr{expr: e} }
func newMixed(stmts []*syntax.Stmt, e *syntax.Expr) blockOrExpr {
	return blockOrExpr{stmts: stmts, expr: e}
}

// intoBlock converts b into a block.
func (b blockOrExpr) intoBlock(cx *ExtCtxt, span base.Span) *syntax.Block {
	stmts := b.stmts
	if b.expr != nil {
		stmts = append(stmts, cx.StmtExpr(b.expr))
	}
	return cx.Block(span, stmts)
}

// intoExpr converts b into an expression.
func (b blockOrExpr) intoExpr(cx *ExtCtxt, span base.Span) *syntax.Expr {
	if len(b.stmts) == 0 {
		if b.expr == nil {
			return cx.ExprBlock(cx.Block(span, nil))
		}
		return b.expr
	}
	if len(b.stmts) == 1 && b.expr == nil {
		if se, ok := b.stmts[0].Kind.(*syntax.StmtExpr); ok {
			return se.Expr
		}
	}
	return cx.ExprBlock(b.intoBlock(cx, span))
}

// typeParamFinder is the visitor of rustc's `find_type_parameters`.
type typeParamFinder struct {
	syntax.DefaultVisitor
	tyParamNames []string
	stack        []*syntax.GenericParam
	typeParams   []typeParameter
	err          error
}

func cloneGenericParams(ps []*syntax.GenericParam) []*syntax.GenericParam {
	if len(ps) == 0 {
		return nil
	}
	out := make([]*syntax.GenericParam, len(ps))
	for i, p := range ps {
		out[i] = CloneGenericParam(p)
	}
	return out
}

func (f *typeParamFinder) VisitTy(v syntax.Visitor, ty *syntax.Ty) {
	n := len(f.stack)
	if fp, ok := ty.Kind.(*syntax.FnPtrTy); ok && len(fp.GenericParams) > 0 {
		// For a field `x: for<'a> fn(T::SomeType<'a>)` the bound must be
		// `for<'a> T::SomeType<'a>: Trait`.
		f.stack = append(f.stack, fp.GenericParams...)
	}
	if tp, ok := ty.Kind.(*syntax.TyPath); ok && len(tp.Path.Segments) > 0 &&
		slices.Contains(f.tyParamNames, tp.Path.Segments[0].Ident.Name) {
		f.typeParams = append(f.typeParams, typeParameter{
			boundGenericParams: cloneGenericParams(f.stack),
			ty:                 CloneTy(ty),
		})
	}
	syntax.WalkTy(v, ty)
	f.stack = f.stack[:n]
}

func (f *typeParamFinder) VisitPolyTraitRef(v syntax.Visitor, p *syntax.PolyTraitRef) {
	n := len(f.stack)
	f.stack = append(f.stack, p.BoundGenericParams...)
	syntax.WalkPolyTraitRef(v, p)
	f.stack = f.stack[:n]
}

func (f *typeParamFinder) VisitMacCall(v syntax.Visitor, m *syntax.MacCall) {
	if f.err == nil {
		f.err = errorf(m.Span(), "`derive` cannot be used on items with type macros")
	}
}

// findTypeParameters is rustc's `find_type_parameters`: the types inside ty
// that are paths starting with one of the type parameters, together with
// the binder parameters in scope at each.
func findTypeParameters(ty *syntax.Ty, tyParamNames []string) ([]typeParameter, error) {
	f := &typeParamFinder{tyParamNames: tyParamNames}
	f.VisitTy(f, ty)
	return f.typeParams, f.err
}

// expand is rustc's `TraitDef::expand`.
func (td *traitDef) expand(cx *ExtCtxt, item *syntax.Item, push func(*syntax.Item)) error {
	return td.expandExt(cx, item, push, false)
}

// expandExt is rustc's `TraitDef::expand_ext`. With fromScratch, methods
// are built from the static substructures as for static methods.
func (td *traitDef) expandExt(cx *ExtCtxt, item *syntax.Item, push func(*syntax.Item), fromScratch bool) error {
	span := td.span
	isPacked := isReprPacked(item.Attrs)

	var newitem *syntax.Item
	var err error
	structLike := func(id base.Ident, generics *syntax.Generics, structDef *syntax.VariantData) {
		methods := func() ([]*syntax.AssocItem, error) {
			var out []*syntax.AssocItem
			for _, md := range td.methods {
				var body blockOrExpr
				var err error
				if fromScratch || md.isStatic() {
					body, err = md.combineSubstructure(cx, span, substructure{kind: subStaticStruct, vdata: structDef})
				} else {
					body, err = md.expandStructMethodBody(cx, span, structDef, isPacked)
				}
				if err != nil {
					return nil, err
				}
				if m := md.createMethod(cx, span, body); m != nil {
					out = append(out, m)
				}
			}
			return out, nil
		}
		newitem, err = td.createDerivedImpl(cx, id, generics, structDef.Fields, methods, isPacked)
	}
	switch k := item.Kind.(type) {
	case *syntax.ItemUnion:
		if !td.supportsUnions {
			return errorf(span, "this trait cannot be derived for unions")
		}
		structLike(k.Ident, &k.Generics, &k.Data)
	case *syntax.ItemStruct:
		structLike(k.Ident, &k.Generics, &k.Data)
	case *syntax.ItemEnum:
		// `repr(packed)` enums are an error later on; no impl is generated.
		if isPacked {
			return nil
		}
		enumDef := &k.Def
		var fields []*syntax.FieldDef
		for _, v := range enumDef.Variants {
			fields = append(fields, v.Data.Fields...)
		}
		methods := func() ([]*syntax.AssocItem, error) {
			var out []*syntax.AssocItem
			for _, md := range td.methods {
				var body blockOrExpr
				var err error
				if fromScratch || md.isStatic() {
					body, err = md.combineSubstructure(cx, span, substructure{kind: subStaticEnum, enumDef: enumDef})
				} else {
					body, err = md.expandEnumMethodBody(cx, span, enumDef)
				}
				if err != nil {
					return nil, err
				}
				if m := md.createMethod(cx, span, body); m != nil {
					out = append(out, m)
				}
			}
			return out, nil
		}
		newitem, err = td.createDerivedImpl(cx, k.Ident, &k.Generics, fields, methods, isPacked)
	default:
		base.Bugf("derive applied to %s", syntax.ItemDescr(item.Kind))
	}
	if err != nil {
		return err
	}
	// Keep the lint and stability attributes of the item to control how
	// the generated implementation is linted.
	for _, a := range item.Attrs {
		if a.HasAnyName("allow", "warn", "deny", "forbid", "stable", "unstable") {
			newitem.Attrs = append(newitem.Attrs, CloneAttrs([]*syntax.Attribute{a})...)
		}
	}
	push(newitem)
	return nil
}

// isReprPacked reports whether attrs contain `#[repr(packed)]` or
// `#[repr(packed(N))]`.
func isReprPacked(attrs []*syntax.Attribute) bool {
	for _, a := range attrs {
		if !a.HasName("repr") {
			continue
		}
		list, ok := a.MetaItemList()
		if !ok {
			continue
		}
		for i := range list {
			if list[i].HasName("packed") {
				return true
			}
		}
	}
	return false
}

// traitBounds returns the bounds every type parameter gets: the
// additional bounds (with span when spanned), the trait itself unless
// skipped, and `Copy` for packed structs if needed.
func (td *traitDef) traitBounds(cx *ExtCtxt, span base.Span, spanned, isPacked bool) []syntax.GenericBound {
	var bounds []syntax.GenericBound
	for i := range td.additionalBounds {
		p := ClonePath(&td.additionalBounds[i])
		if spanned {
			p.Span = span
		}
		bounds = append(bounds, cx.TraitBound(p, td.isConst))
	}
	if !td.skipPathAsBound {
		p := ClonePath(&td.path)
		if spanned {
			p.Span = span
		}
		bounds = append(bounds, cx.TraitBound(p, td.isConst))
	}
	if isPacked && td.needsCopyAsBoundIfPacked {
		bounds = append(bounds, cx.TraitBound(cx.StdPath(span, "marker", "Copy"), td.isConst))
	}
	return bounds
}

// createDerivedImpl is rustc's `TraitDef::create_derived_impl`: the impl of
// the trait for the type, with the type's generics bounded by the trait
// (and the additional bounds), the type's where clause, and a where
// predicate for every field type that mentions a type parameter.
func (td *traitDef) createDerivedImpl(cx *ExtCtxt, typeIdent base.Ident, generics *syntax.Generics,
	fields []*syntax.FieldDef, methods func() ([]*syntax.AssocItem, error), isPacked bool) (*syntax.Item, error) {
	whereClause := syntax.WhereClause{Span: generics.WhereClause.Span}
	ctxt := td.span.Ctxt

	params := make([]*syntax.GenericParam, 0, len(generics.Params))
	for _, param := range generics.Params {
		var np *syntax.GenericParam
		switch k := param.Kind.(type) {
		case *syntax.GenericParamLifetime:
			np = CloneGenericParam(param)
		case *syntax.GenericParamType:
			span := param.Ident.Span.WithCtxt(ctxt)
			bounds := td.traitBounds(cx, span, true, isPacked)
			for _, b := range param.Bounds {
				bounds = append(bounds, CloneGenericBound(b))
			}
			np = cx.TyParam(param.Ident, bounds, nil)
		case *syntax.GenericParamConst:
			np = CloneGenericParam(param)
			np.Kind = &syntax.GenericParamConst{Ty: CloneTy(k.Ty), Span: k.Span.WithCtxt(ctxt)}
		}
		// Helper attributes of other macros are not valid in the impl.
		np.Attrs = nil
		params = append(params, np)
	}

	for _, clause := range generics.WhereClause.Predicates {
		c := CloneWherePredicate(clause)
		whereClause.Predicates = append(whereClause.Predicates, &syntax.WherePredicate{
			Attrs: c.Attrs,
			Kind:  c.Kind,
			Span:  clause.Span.WithCtxt(ctxt),
		})
	}

	var tyParamNames []string
	for _, p := range params {
		if _, ok := p.Kind.(*syntax.GenericParamType); ok {
			tyParamNames = append(tyParamNames, p.Ident.Name)
		}
	}

	if len(tyParamNames) > 0 {
		for _, field := range fields {
			fieldTyParams, err := findTypeParameters(field.Ty, tyParamNames)
			if err != nil {
				return nil, err
			}
			for _, ftp := range fieldTyParams {
				// A bare type parameter is already bounded.
				if tp, ok := ftp.ty.Kind.(*syntax.TyPath); ok && len(tp.Path.Segments) == 1 &&
					slices.Contains(tyParamNames, tp.Path.Segments[0].Ident.Name) {
					continue
				}
				bounds := td.traitBounds(cx, td.span, false, isPacked)
				if len(bounds) > 0 {
					whereClause.Predicates = append(whereClause.Predicates, &syntax.WherePredicate{
						Kind: &syntax.WhereBoundPredicate{
							BoundGenericParams: ftp.boundGenericParams,
							BoundedTy:          ftp.ty,
							Bounds:             bounds,
						},
						Span: td.span,
					})
				}
			}
		}
	}

	traitGenerics := syntax.Generics{Params: params, WhereClause: whereClause, Span: generics.Span.WithCtxt(ctxt)}

	traitRef := cx.TraitRef(ClonePath(&td.path))

	selfParams := make([]syntax.GenericArg, len(generics.Params))
	for i, param := range generics.Params {
		selfParams[i] = genericParamToArg(cx, param, param.Ident.Span.WithCtxt(ctxt))
	}

	path := cx.PathAll(typeIdent.Span.WithCtxt(ctxt), []base.Ident{typeIdent}, selfParams)
	selfType := cx.TyPath(path)

	attrs := []*syntax.Attribute{cx.GeneratedAttr(td.span, syntax.GeneratedAttr{Kind: syntax.GenAutomaticallyDerived})}
	// `rustc_const_unstable` is only needed by const trait impls in crates
	// with stability attributes (libcore).
	if td.isConst && cx.Host.FeatureEnabled("staged_api") {
		attrs = append(attrs, cx.GeneratedAttr(td.span, syntax.GeneratedAttr{Kind: syntax.GenRustcConstUnstableDerived}))
	}
	if td.undocumented {
		attrs = append(attrs, cx.GeneratedAttr(td.span, syntax.GeneratedAttr{Kind: syntax.GenDocHidden}))
	}

	items, err := methods()
	if err != nil {
		return nil, err
	}
	return cx.ItemTraitImpl(td.span, attrs, traitGenerics, td.safety, td.isConst, traitRef, selfType, items), nil
}

func (md *methodDef) isStatic() bool { return !md.explicitSelf }

// createMethod is rustc's `MethodDef::create_method`; it returns nil for an
// empty `assert_fields_are_eq`, which has a default implementation.
func (md *methodDef) createMethod(cx *ExtCtxt, span base.Span, body blockOrExpr) *syntax.AssocItem {
	if len(body.stmts) == 0 && body.expr == nil && md.name == "assert_fields_are_eq" {
		return nil
	}

	var args []*syntax.Param
	if md.explicitSelf {
		ty := cx.TyRef(span, cx.Ty(span, &syntax.TyImplicitSelf{}), nil, syntax.MutNot)
		args = append(args, cx.Param(span, syntax.KwSelfLower, ty))
	}
	for _, a := range md.nonselfArgs {
		args = append(args, cx.Param(span, a.name, CloneTy(a.ty)))
	}

	retType := syntax.FnRetTy{Span: span}
	if !md.retTy.IsUnit() {
		retType = syntax.FnRetTy{Ty: CloneTy(md.retTy)}
	}

	methodIdent := ident(md.name, span)
	fnDecl := cx.FnDecl(args, retType)
	bodyBlock := body.intoBlock(cx, span)
	sig := syntax.FnSig{Decl: fnDecl, Span: span}
	return &syntax.AssocItem{
		Attrs: CloneAttrs(md.attributes),
		Span:  span,
		Vis:   syntax.Visibility{Span: shrinkToLo(span), Kind: syntax.VisInherited},
		Kind:  cx.ItemFn(sig, methodIdent, CloneGenerics(&md.generics), bodyBlock),
	}
}

// expandStructMethodBody is rustc's `MethodDef::expand_struct_method_body`:
// the fields are accessed as `&self.x` (`&{ self.x }` copies for packed
// structs).
func (md *methodDef) expandStructMethodBody(cx *ExtCtxt, span base.Span, structDef *syntax.VariantData, isPacked bool) (blockOrExpr, error) {
	selflikeArgs := []*syntax.Expr{cx.ExprSelf(span)}
	if md.hasOtherSelflikeArg {
		selflikeArgs = append(selflikeArgs, cx.ExprName(span, md.nonselfArgs[0].name))
	}
	fields := createStructFieldAccessFields(span, cx, selflikeArgs, structDef, isPacked)
	return md.combineSubstructure(cx, span, substructure{kind: subStruct, vdata: structDef, fields: fields})
}

// expandEnumMethodBody is rustc's `MethodDef::expand_enum_method_body`: a
// match on the tuple of self-like arguments with an arm per variant with
// fields (and per fieldless variant unless they are unified), possibly a
// default arm, combined with a discriminant check when fieldless variants
// are unified.
func (md *methodDef) expandEnumMethodBody(cx *ExtCtxt, span base.Span, enumDef *syntax.EnumDef) (blockOrExpr, error) {
	variants := enumDef.Variants

	// The body of a method of a zero-variant enum is unreachable:
	// `match *self {}`.
	if len(variants) == 0 {
		matchArg := cx.ExprDeref(span, cx.ExprSelf(span))
		return newExpr(cx.ExprMatch(span, matchArg, nil)), nil
	}

	allFieldless := true
	for _, v := range variants {
		if len(v.Data.Fields) != 0 {
			allFieldless = false
			break
		}
	}
	if allFieldless {
		if len(variants) > 1 {
			if md.fieldlessVariantsStrategy == unifyFieldless {
				return md.combineSubstructure(cx, span, substructure{kind: subEnumDiscr})
			}
		} else {
			return md.combineSubstructure(cx, span, substructure{kind: subEnumMatching, variant: variants[0]})
		}
	}

	unifyFieldlessVariants := md.fieldlessVariantsStrategy == unifyFieldless

	prefixes := []string{"__self"}
	if md.hasOtherSelflikeArg {
		prefixes = append(prefixes, "__arg1")
	}

	var matchArms []*syntax.Arm
	for _, variant := range variants {
		if unifyFieldlessVariants && len(variant.Data.Fields) == 0 {
			continue
		}
		fields := createStructPatternFields(span, cx, &variant.Data, prefixes)

		sp := variant.Span.WithCtxt(span.Ctxt)
		variantPath := cx.Path(sp, ident(syntax.KwSelfUpper, span), variant.Ident)
		subpats := createStructPatterns(span, cx, variantPath, &variant.Data, prefixes)

		var singlePat *syntax.Pat
		if len(subpats) == 1 {
			singlePat = subpats[0]
		} else {
			singlePat = cx.PatTuple(span, subpats)
		}

		body, err := md.combineSubstructure(cx, span, substructure{kind: subEnumMatching, variant: variant, fields: fields})
		if err != nil {
			return blockOrExpr{}, err
		}
		matchArms = append(matchArms, cx.Arm(span, singlePat, body.intoExpr(cx, span)))
	}

	var firstFieldless *syntax.Variant
	for _, v := range variants {
		if len(v.Data.Fields) == 0 {
			firstFieldless = v
			break
		}
	}
	var def *syntax.Expr
	switch {
	case firstFieldless != nil && unifyFieldlessVariants:
		// A default arm handles all the fieldless variants.
		body, err := md.combineSubstructure(cx, span, substructure{kind: subEnumMatching, variant: firstFieldless})
		if err != nil {
			return blockOrExpr{}, err
		}
		def = body.intoExpr(cx, span)
	case len(variants) > 1 && md.hasOtherSelflikeArg:
		// The discriminants are known to be equal here.
		def = callUnreachable(cx, span)
	}
	if def != nil {
		matchArms = append(matchArms, cx.Arm(span, cx.PatWild(span), def))
	}

	selfExpr := cx.ExprSelf(span)
	matchArg := selfExpr
	if md.hasOtherSelflikeArg {
		matchArg = cx.ExprTuple(span, []*syntax.Expr{selfExpr, cx.ExprName(span, md.nonselfArgs[0].name)})
	}
	matchExpr := cx.ExprMatch(span, matchArg, matchArms)

	if unifyFieldlessVariants && len(variants) > 1 {
		return md.combineSubstructure(cx, span, substructure{kind: subEnumDiscr, matchExpr: matchExpr})
	}
	return newExpr(matchExpr), nil
}

// createStructPatterns is rustc's `create_struct_patterns`: one pattern per
// prefix binding every field as `{prefix}_{i}`.
func createStructPatterns(span base.Span, cx *ExtCtxt, structPath syntax.Path, structDef *syntax.VariantData, prefixes []string) []*syntax.Pat {
	pats := make([]*syntax.Pat, 0, len(prefixes))
	for _, prefix := range prefixes {
		path := ClonePath(&structPath)
		pieces := make([]*syntax.Pat, len(structDef.Fields))
		for i, f := range structDef.Fields {
			pieces[i] = cx.PatName(f.Span.WithCtxt(span.Ctxt), prefix+"_"+strconv.Itoa(i))
		}
		switch structDef.Kind {
		case syntax.VariantStruct:
			fieldPats := make([]*syntax.PatField, len(pieces))
			for i, pat := range pieces {
				fieldPats[i] = &syntax.PatField{
					Ident: structDef.Fields[i].Ident,
					Pat:   pat,
					Span:  pat.Span.WithCtxt(span.Ctxt),
				}
			}
			pats = append(pats, cx.PatStruct(span, path, fieldPats))
		case syntax.VariantTuple:
			pats = append(pats, cx.PatTupleStruct(span, path, pieces))
		default:
			pats = append(pats, cx.PatPath(span, path))
		}
	}
	return pats
}

// createFields is rustc's `create_fields`: a fieldInfo per field, with the
// expressions mkExprs builds for each self-like argument.
func createFields(span base.Span, structDef *syntax.VariantData, mkExprs func(i int, f *syntax.FieldDef, sp base.Span) []*syntax.Expr) []fieldInfo {
	out := make([]fieldInfo, len(structDef.Fields))
	for i, f := range structDef.Fields {
		sp := f.Span.WithCtxt(span.Ctxt)
		exprs := mkExprs(i, f, sp)
		fi := fieldInfo{span: sp, name: f.Ident, selfExpr: exprs[0], maybeScalar: tyMaybeScalar(astPeelRefs(f.Ty))}
		if len(exprs) > 1 {
			fi.otherSelflikeExpr = exprs[1]
		}
		out[i] = fi
	}
	return out
}

// createStructPatternFields is rustc's `create_struct_pattern_fields`.
func createStructPatternFields(span base.Span, cx *ExtCtxt, structDef *syntax.VariantData, prefixes []string) []fieldInfo {
	return createFields(span, structDef, func(i int, _ *syntax.FieldDef, sp base.Span) []*syntax.Expr {
		out := make([]*syntax.Expr, len(prefixes))
		for j, prefix := range prefixes {
			out[j] = cx.ExprName(sp, prefix+"_"+strconv.Itoa(i))
		}
		return out
	})
}

// createStructFieldAccessFields is rustc's
// `create_struct_field_access_fields`.
func createStructFieldAccessFields(span base.Span, cx *ExtCtxt, selflikeArgs []*syntax.Expr, structDef *syntax.VariantData, isPacked bool) []fieldInfo {
	return createFields(span, structDef, func(i int, f *syntax.FieldDef, sp base.Span) []*syntax.Expr {
		out := make([]*syntax.Expr, len(selflikeArgs))
		for j, arg := range selflikeArgs {
			// The field span (not sp) gives tuple field names the right
			// hygiene.
			name := f.Ident
			if name.Name == "" {
				name = ident(strconv.Itoa(i), f.Span)
			}
			fieldExpr := cx.Expr(sp, &syntax.ExprFieldAccess{Expr: CloneExpr(arg), Ident: name})
			if isPacked {
				// `&{ self.0 }` copies instead of taking a possibly
				// misaligned reference.
				fieldExpr = cx.ExprBlock(cx.Block(f.Span, []*syntax.Stmt{cx.StmtExpr(fieldExpr)}))
			}
			out[j] = cx.ExprAddrOf(sp, fieldExpr)
		}
		return out
	})
}

// genericParamToArg is rustc's `generic_param_to_arg`.
func genericParamToArg(cx *ExtCtxt, p *syntax.GenericParam, span base.Span) syntax.GenericArg {
	switch p.Kind.(type) {
	case *syntax.GenericParamLifetime:
		lt := cx.Lifetime(span, p.Ident)
		return &lt
	case *syntax.GenericParamType:
		return cx.TyIdent(span, p.Ident)
	}
	return cx.ConstIdent(span, p.Ident)
}

// genericsWithoutDefaults is rustc's `generics_without_defaults`: a copy
// of g without parameter defaults and parameter attributes.
func genericsWithoutDefaults(g *syntax.Generics) syntax.Generics {
	out := CloneGenerics(g)
	for _, p := range out.Params {
		switch k := p.Kind.(type) {
		case *syntax.GenericParamConst:
			k.Default = nil
		case *syntax.GenericParamType:
			k.Default = nil
		}
		p.Attrs = nil
	}
	return out
}

// tySimplePath is rustc's `TyKind::is_simple_path`: the name of an
// unqualified one-segment path type without generic arguments.
func tySimplePath(t *syntax.Ty) (string, bool) {
	if tp, ok := t.Kind.(*syntax.TyPath); ok && tp.QSelf == nil && len(tp.Path.Segments) == 1 && tp.Path.Segments[0].Args == nil {
		return tp.Path.Segments[0].Ident.Name, true
	}
	return "", false
}

// tyMaybeScalar is rustc's `TyKind::maybe_scalar`: whether t names a
// primitive scalar type (by name only) or is `()`.
func tyMaybeScalar(t *syntax.Ty) bool {
	name, ok := tySimplePath(t)
	if !ok {
		return t.IsUnit()
	}
	switch name {
	case "i8", "i16", "i32", "i64", "i128", "u8", "u16", "u32", "u64", "u128",
		"f16", "f32", "f64", "f128", "char", "bool":
		return true
	}
	return false
}

// astPeelRefs is rustc's `Ty::peel_refs`: strips reference and raw
// pointer types.
func astPeelRefs(t *syntax.Ty) *syntax.Ty {
	for {
		switch k := t.Kind.(type) {
		case *syntax.TyRef:
			t = k.Elem
		case *syntax.TyPtr:
			t = k.Elem
		default:
			return t
		}
	}
}

// itemIdent returns the identifier of a struct, enum or union item.
func itemIdent(item *syntax.Item) base.Ident {
	id, ok := syntax.ItemIdent(item.Kind)
	if !ok {
		base.Bugf("derive applied to an item without identifier")
	}
	return id
}
