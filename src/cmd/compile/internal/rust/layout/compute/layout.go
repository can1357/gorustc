// Package compute provides the layout_of, fn_abi_of_instance and
// fn_abi_of_fn_ptr queries: it computes the layout of a ty.Ty (a port of
// rustc_ty_utils::layout) and the call ABI of instances and fn pointers
// (rustc_ty_utils::abi) on top of the data model and algorithms of package
// layout.
package compute

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/layout"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/ty"
)

// Register installs the providers of the layout and ABI queries.
func Register() {
	middle.LayoutOfQuery.Provide(layoutOf)
	middle.FnAbiOfInstanceQuery.Provide(fnAbiOfInstance)
	middle.FnAbiOfFnPtrQuery.Provide(fnAbiOfFnPtr)
}

func lerr(k layout.LayoutErrorKind, t *ty.Ty) middle.LayoutResult {
	return middle.LayoutResult{Err: &layout.LayoutError{Kind: k, Ty: t}}
}

func layoutOf(tcx *middle.Ctxt, key middle.LayoutKey) middle.LayoutResult {
	orig := key.Ty
	env := tcx.WithPostAnalysisNormalized(key.Env)
	norm, ok := tcx.TryNormalizeErasingRegions(env, orig)
	if !ok {
		return lerr(layout.LayoutNormalizationFailure, orig)
	}
	if norm != orig {
		return middle.LayoutOfQuery.Get(tcx, middle.LayoutKey{Env: env, Ty: norm})
	}
	if env.Mode.Kind == ty.TypingCodegen {
		pa := ty.TypingEnv{Mode: ty.PostAnalysis, ParamEnv: env.ParamEnv}
		r := middle.LayoutOfQuery.Get(tcx, middle.LayoutKey{Env: pa, Ty: norm})
		if r.Err == nil || r.Err.Kind != layout.LayoutTooGeneric {
			return r
		}
	}
	cx := middle.LayoutCx{Tcx: tcx, Env: env}
	l, e := layoutOfUncached(cx, norm)
	if e != nil {
		return middle.LayoutResult{Err: e}
	}
	tl := layout.TyAndLayout{Ty: norm, LayoutData: l}
	layoutSanityCheck(cx, tl)
	return middle.LayoutResult{Layout: tl}
}

func mapCalcError(cx middle.LayoutCx, t *ty.Ty, err *layout.CalcError) *layout.LayoutError {
	switch err.Kind {
	case layout.CalcSizeOverflow:
		return &layout.LayoutError{Kind: layout.LayoutSizeOverflow, Ty: t}
	case layout.CalcUnexpectedUnsized:
		return &layout.LayoutError{Kind: layout.LayoutUnknown, Ty: t}
	case layout.CalcZeroLengthSimdType:
		return &layout.LayoutError{Kind: layout.LayoutInvalidSimd, Ty: t}
	case layout.CalcNonPrimitiveSimdType:
		base.Bugf("layout: monomorphising SIMD type `%v` with a non-primitive-scalar element type", t)
	}
	return &layout.LayoutError{Kind: layout.LayoutReferencesError, Ty: t}
}

// extractConstValue returns the value of an evaluated const, or the layout
// error for a generic or unevaluable one (rustc extract_const_value).
func extractConstValue(cx middle.LayoutCx, t *ty.Ty, c *ty.Const) (*ty.Const, *layout.LayoutError) {
	if c.Kind() == ty.ConstUnevaluated {
		c = cx.Tcx.NormalizeConstErasingRegions(cx.Env, c)
	}
	switch c.Kind() {
	case ty.ConstValue:
		return c, nil
	case ty.ConstParam:
		return nil, &layout.LayoutError{Kind: layout.LayoutTooGeneric, Ty: t}
	case ty.ConstUnevaluated:
		if c.HasParam() {
			return nil, &layout.LayoutError{Kind: layout.LayoutTooGeneric, Ty: t}
		}
		return nil, &layout.LayoutError{Kind: layout.LayoutUnknown, Ty: t}
	}
	base.Bugf("layout_of: unexpected const: %v", c)
	return nil, nil
}

func constBits(cx middle.LayoutCx, t *ty.Ty, c *ty.Const) (base.Uint128, *layout.LayoutError) {
	v, e := extractConstValue(cx, t, c)
	if e != nil {
		return base.Uint128{}, e
	}
	s, ok := v.TryToScalar()
	if !ok {
		return base.Uint128{}, &layout.LayoutError{Kind: layout.LayoutUnknown, Ty: t}
	}
	return s.Data(), nil
}

func scalarUnit(p layout.Primitive) layout.Scalar { return layout.UnitScalar(p) }

func integerOfInt(t ty.IntTy) layout.Integer {
	if t == ty.Isize {
		return layout.DL.PtrSizedInteger()
	}
	return layout.Integer(t - 1)
}

func integerOfUint(t ty.UintTy) layout.Integer {
	if t == ty.Usize {
		return layout.DL.PtrSizedInteger()
	}
	return layout.Integer(t - 1)
}

func (c *computer) layoutOfField(t *ty.Ty) (*layout.LayoutData, *layout.LayoutError) {
	l, e := c.cx.LayoutOf(t)
	if e != nil {
		return nil, e
	}
	return l.LayoutData, nil
}

type computer struct {
	cx middle.LayoutCx
	t  *ty.Ty
}

func (c *computer) univariant(tys []*ty.Ty, kind layout.StructKind) (*layout.LayoutData, *layout.LayoutError) {
	fields := make([]*layout.LayoutData, len(tys))
	for i, t := range tys {
		l, e := c.layoutOfField(t)
		if e != nil {
			return nil, e
		}
		fields[i] = l
	}
	var repr layout.Repr
	l, err := layout.Univariant(fields, &repr, kind)
	if err != nil {
		return nil, mapCalcError(c.cx, c.t, err)
	}
	return l, nil
}

func layoutOfUncached(cx middle.LayoutCx, t *ty.Ty) (*layout.LayoutData, *layout.LayoutError) {
	if t.Flags()&ty.HasError != 0 {
		return nil, &layout.LayoutError{Kind: layout.LayoutReferencesError, Ty: t}
	}
	tcx := cx.Tcx
	c := &computer{cx: cx, t: t}
	scalar := func(p layout.Primitive) *layout.LayoutData { return layout.ScalarLayout(scalarUnit(p)) }
	switch t.Kind() {
	case ty.Pat:
		return c.patternLayout(t)
	case ty.Bool:
		return layout.ScalarLayout(layout.InitScalar(layout.IntPrim(layout.I8, false), layout.WrappingRange{End: base.U128From64(1)})), nil
	case ty.Char:
		return layout.ScalarLayout(layout.InitScalar(layout.IntPrim(layout.I32, false), layout.WrappingRange{End: base.U128From64(0x10FFFF)})), nil
	case ty.Int:
		return scalar(layout.IntPrim(integerOfInt(t.IntTy()), true)), nil
	case ty.Uint:
		return scalar(layout.IntPrim(integerOfUint(t.UintTy()), false)), nil
	case ty.Float:
		return scalar(layout.FloatPrim(layout.Float(t.FloatTy()))), nil
	case ty.FnPtr:
		p := scalarUnit(layout.PointerPrim)
		p.ValidRange.Start = base.U128From64(1)
		return layout.ScalarLayout(p), nil
	case ty.Never:
		return layout.NeverLayout(), nil
	case ty.Ref, ty.RawPtr:
		return c.pointerLayout(t)
	case ty.Array:
		n, e := extractConstValue(cx, t, t.ArrayLen())
		if e != nil {
			return nil, e
		}
		count, ok := n.TryToTargetUsize()
		if !ok {
			return nil, &layout.LayoutError{Kind: layout.LayoutUnknown, Ty: t}
		}
		el, e := c.layoutOfField(t.Elem())
		if e != nil {
			return nil, e
		}
		l, err := layout.ArrayLikeLayout(el, count, true)
		if err != nil {
			return nil, mapCalcError(cx, t, err)
		}
		return l, nil
	case ty.Slice, ty.Str:
		var el *layout.LayoutData
		if t.Kind() == ty.Str {
			el = scalar(layout.IntPrim(layout.I8, false))
		} else {
			var e *layout.LayoutError
			if el, e = c.layoutOfField(t.Elem()); e != nil {
				return nil, e
			}
		}
		l, err := layout.ArrayLikeLayout(el, 0, false)
		if err != nil {
			return nil, mapCalcError(cx, t, err)
		}
		return l, nil
	case ty.FnDef, ty.Dynamic, ty.Foreign:
		return layout.UnitLayout(t.Kind() == ty.FnDef), nil
	case ty.Coroutine:
		return c.coroutineLayout(t)
	case ty.Closure:
		return c.univariant(t.ClosureArgs().UpvarTys(), layout.StructKind{Tag: layout.AlwaysSized})
	case ty.CoroutineClosure:
		return c.univariant(t.CoroutineClosureArgs().UpvarTys(), layout.StructKind{Tag: layout.AlwaysSized})
	case ty.Tuple:
		tys := t.TupleFields().Slice()
		kind := layout.StructKind{Tag: layout.MaybeUnsized}
		if len(tys) == 0 {
			kind.Tag = layout.AlwaysSized
		}
		return c.univariant(tys, kind)
	case ty.Adt:
		return c.adtLayout(t)
	case ty.Param:
		return nil, &layout.LayoutError{Kind: layout.LayoutTooGeneric, Ty: t}
	case ty.Alias:
		if t.Flags()&ty.HasParam != 0 || cx.Env.ParamEnv.CallerBounds.Len() != 0 {
			return nil, &layout.LayoutError{Kind: layout.LayoutTooGeneric, Ty: t}
		}
		return nil, &layout.LayoutError{Kind: layout.LayoutReferencesError, Ty: t}
	}
	base.Bugf("layout_of: unexpected type `%v`", t)
	_ = tcx
	return nil, nil
}

func (c *computer) patternLayout(t *ty.Ty) (*layout.LayoutData, *layout.LayoutError) {
	baseTy := t.Elem()
	bl, e := c.layoutOfField(baseTy)
	if e != nil {
		return nil, e
	}
	l := *bl
	pat := t.Pattern()
	refErr := &layout.LayoutError{Kind: layout.LayoutReferencesError, Ty: t}
	setNiche := func(s layout.Scalar) {
		n := layout.Niche{Offset: 0, Value: s.Value, ValidRange: s.Range()}
		l.LargestNiche = &n
	}
	switch pat.Kind() {
	case ty.PatRange:
		if l.BackendRepr.Kind != layout.ReprScalar {
			base.Bugf("layout: pattern type with range but not scalar layout: %v", t)
		}
		st, en := pat.Range()
		sb, e := constBits(c.cx, baseTy, st)
		if e != nil {
			return nil, e
		}
		eb, e := constBits(c.cx, baseTy, en)
		if e != nil {
			return nil, e
		}
		s := &l.BackendRepr.A
		s.ValidRange = layout.WrappingRange{Start: sb, End: eb}
		if s.IsSigned() {
			if l.Size.SignExtend(eb).CmpSigned(l.Size.SignExtend(sb)) < 0 {
				return nil, refErr
			}
		} else if eb.Cmp(sb) < 0 {
			return nil, refErr
		}
		setNiche(*s)
	case ty.PatNotNull:
		switch l.BackendRepr.Kind {
		case layout.ReprScalar, layout.ReprScalarPair:
			s := &l.BackendRepr.A
			s.ValidRange.Start = base.U128From64(1)
			setNiche(*s)
		default:
			base.Bugf("layout: pattern type with `!null` pattern but not scalar/pair layout: %v", t)
		}
	case ty.PatOr:
		ps := pat.Or()
		if len(ps) == 0 || ps[0].Kind() != ty.PatRange || l.BackendRepr.Kind != layout.ReprScalar {
			base.Bugf("layout: unsupported or-pattern type %v", t)
		}
		s := &l.BackendRepr.A
		type rng struct{ a, b base.Uint128 }
		var rs []rng
		for _, p := range ps {
			if p.Kind() != ty.PatRange {
				base.Bugf("layout: mixed or patterns are not allowed")
			}
			st, en := p.Range()
			sb, e := constBits(c.cx, baseTy, st)
			if e != nil {
				return nil, e
			}
			eb, e := constBits(c.cx, baseTy, en)
			if e != nil {
				return nil, e
			}
			rs = append(rs, rng{sb, eb})
		}
		if !s.IsSigned() || len(rs) != 2 {
			return nil, refErr
		}
		if rs[1].a.Cmp(rs[0].a) < 0 || (rs[1].a == rs[0].a && rs[1].b.Cmp(rs[0].b) < 0) {
			rs[0], rs[1] = rs[1], rs[0]
		}
		first, second := rs[0], rs[1]
		if second.a == l.Size.Truncate(l.Size.SignedIntMin()) {
			first, second = second, first
		}
		if l.Size.SignExtend(first.b).CmpSigned(l.Size.SignExtend(second.a)) >= 0 {
			return nil, refErr
		}
		if l.Size.SignedIntMax() != second.b {
			return nil, refErr
		}
		s.ValidRange = layout.WrappingRange{Start: second.a, End: first.b}
		setNiche(*s)
	}
	l.Fields = layout.FieldsShape{Kind: layout.FieldsArbitrary, Offsets: []layout.Size{0}, InMemoryOrder: []uint32{0}}
	return &l, nil
}

func (c *computer) pointerLayout(t *ty.Ty) (*layout.LayoutData, *layout.LayoutError) {
	tcx, env := c.cx.Tcx, c.cx.Env
	data := scalarUnit(layout.PointerPrim)
	if t.Kind() != ty.RawPtr {
		data.ValidRange.Start = base.U128From64(1)
	}
	pointee := t.Elem()
	if tcx.IsSized(env, pointee) {
		return layout.ScalarLayout(data), nil
	}
	tail := tcx.StructTailForCodegen(pointee, env)
	var meta layout.Scalar
	switch tail.Kind() {
	case ty.Foreign:
		return layout.ScalarLayout(data), nil
	case ty.Slice, ty.Str:
		meta = scalarUnit(layout.IntPrim(layout.DL.PtrSizedInteger(), false))
	case ty.Dynamic:
		meta = scalarUnit(layout.PointerPrim)
		meta.ValidRange.Start = base.U128From64(1)
	case ty.Param, ty.Alias:
		if tail.Flags()&ty.HasParam != 0 || env.ParamEnv.CallerBounds.Len() != 0 {
			return nil, &layout.LayoutError{Kind: layout.LayoutTooGeneric, Ty: t}
		}
		return nil, &layout.LayoutError{Kind: layout.LayoutNormalizationFailure, Ty: pointee}
	default:
		return nil, &layout.LayoutError{Kind: layout.LayoutUnknown, Ty: pointee}
	}
	return layout.ScalarPairLayout(data, meta), nil
}

func (c *computer) adtLayout(t *ty.Ty) (*layout.LayoutData, *layout.LayoutError) {
	tcx, env := c.cx.Tcx, c.cx.Env
	def := t.AdtDef()
	args := t.Args()
	repr := layout.ReprFromOptions(&def.Repr)
	if def.Repr.Flags&ty.ReprScalable != 0 {
		base.Unsupportedf(base.Span{}, "layout of #[rustc_scalable_vector] type %v", t)
	}
	if def.Repr.Simd() {
		if !def.IsStruct() || len(def.Variants[0].Fields) != 1 {
			return nil, &layout.LayoutError{Kind: layout.LayoutReferencesError, Ty: t}
		}
		ft := tcx.TypeOfInstantiated(def.Variants[0].Fields[0].Did, args)
		ft = tcx.NormalizeErasingRegions(env, ft)
		if ft.Kind() != ty.Array {
			return nil, &layout.LayoutError{Kind: layout.LayoutReferencesError, Ty: t}
		}
		n, e := extractConstValue(c.cx, t, ft.ArrayLen())
		if e != nil {
			return nil, e
		}
		count, ok := n.TryToTargetUsize()
		if !ok {
			return nil, &layout.LayoutError{Kind: layout.LayoutUnknown, Ty: t}
		}
		el, e := c.layoutOfField(ft.Elem())
		if e != nil {
			return nil, e
		}
		l, err := layout.SimdLayout(el, count, def.Repr.Packed())
		if err != nil {
			return nil, mapCalcError(c.cx, t, err)
		}
		return l, nil
	}
	variants := make([][]*layout.LayoutData, len(def.Variants))
	for vi := range def.Variants {
		fs := def.Variants[vi].Fields
		vl := make([]*layout.LayoutData, len(fs))
		for fi := range fs {
			l, e := c.layoutOfField(tcx.TypeOfInstantiated(fs[fi].Did, args))
			if e != nil {
				return nil, e
			}
			vl[fi] = l
		}
		variants[vi] = vl
	}
	if def.IsUnion() {
		if repr.HasPack && repr.HasAlign {
			return nil, &layout.LayoutError{Kind: layout.LayoutReferencesError, Ty: t}
		}
		l, err := layout.UnionLayout(&repr, variants[0])
		if err != nil {
			return nil, mapCalcError(c.cx, t, err)
		}
		return l, nil
	}
	nicheOpt := !(def.IsUnsafeCell() || def.IsUnsafePinned())
	var discrs []layout.Discriminant
	if def.IsEnum() {
		ds := def.Discriminants(func(d base.DefId) base.Uint128 { return evalExplicitDiscr(tcx, def, d) })
		discrs = make([]layout.Discriminant, len(ds))
		for i, d := range ds {
			discrs[i] = layout.Discriminant{Variant: i, Val: d.Val}
		}
	}
	maybeUnsized := false
	if def.IsStruct() {
		if fs := def.Variants[0].Fields; len(fs) > 0 {
			denv := ty.TypingEnv{Mode: env.Mode, ParamEnv: tcx.ParamEnvNormalizedForPostAnalysis(def.Did)}
			maybeUnsized = !tcx.IsSized(denv, tcx.TypeOf(fs[len(fs)-1].Did))
		}
	}
	l, err := layout.StructOrEnum(&repr, variants, def.IsEnum(), nicheOpt, discrs, !maybeUnsized)
	if err != nil {
		return nil, mapCalcError(c.cx, t, err)
	}
	if !maybeUnsized && l.IsUnsized() {
		base.Bugf("layout: got unsized layout for type that cannot be unsized %v", t)
	}
	return l, nil
}

// evalExplicitDiscr evaluates an explicit discriminant to bits of the
// enum's discriminant type (rustc AdtDef::eval_explicit_discr).
func evalExplicitDiscr(tcx *middle.Ctxt, def *ty.AdtDef, d base.DefId) base.Uint128 {
	v, err := tcx.ConstEvalPoly(d)
	if err != nil {
		base.Bugf("layout: explicit discriminant %v of %v failed to evaluate", d, def.Did)
	}
	it := def.Repr.DiscrType()
	size := layout.IntegerFromAttr(it).Size()
	b, ok := v.TryToBits(size.Bytes())
	if !ok {
		base.Bugf("layout: explicit discriminant %v of %v is not a scalar", d, def.Did)
	}
	return b
}

func (c *computer) coroutineLayout(t *ty.Ty) (*layout.LayoutData, *layout.LayoutError) {
	tcx := c.cx.Tcx
	if c.cx.Env.Mode.Kind != ty.TypingCodegen {
		return nil, &layout.LayoutError{Kind: layout.LayoutTooGeneric, Ty: t}
	}
	info := tcx.CoroutineLayout(t.DefId(), t.Args())
	if info == nil {
		return nil, &layout.LayoutError{Kind: layout.LayoutTooGeneric, Ty: t}
	}
	locals := make([]*layout.LayoutData, len(info.FieldTys))
	for i, ft := range info.FieldTys {
		u := tcx.NewGenericAdt(middle.LangItemMaybeUninit, ty.Instantiate(ft.Ty, t.Args()))
		l, e := c.layoutOfField(u)
		if e != nil {
			return nil, e
		}
		locals[i] = l
	}
	ups := t.CoroutineArgs().UpvarTys()
	prefix := make([]*layout.LayoutData, len(ups))
	for i, u := range ups {
		l, e := c.layoutOfField(u)
		if e != nil {
			return nil, e
		}
		prefix[i] = l
	}
	vf := make([][]uint32, len(info.VariantFields))
	for i, fs := range info.VariantFields {
		vf[i] = make([]uint32, len(fs))
		for j, l := range fs {
			vf[i][j] = uint32(l)
		}
	}
	l, err := layout.CoroutineLayout(locals, prefix, vf, info.StorageConflicts, layout.ScalarLayout)
	if err != nil {
		return nil, mapCalcError(c.cx, t, err)
	}
	return l, nil
}
