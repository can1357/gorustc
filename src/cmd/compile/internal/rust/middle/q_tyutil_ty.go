package middle

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/ty"
)

// Ty-level helpers of rustc_middle/src/ty/util.rs and sty.rs built on the
// tyutil queries: drop glue, struct tails, pointer metadata, discriminant
// types, free alias expansion, structural equality.

// NeedsDropComponents returns types such that t needs drop iff one of them
// does, or always=true if t always needs drop (rustc
// needs_drop_components).
func NeedsDropComponents(t *ty.Ty) (comps []*ty.Ty, always bool) {
	return NeedsDropComponentsWithAsync(t, false)
}

// NeedsDropComponentsWithAsync is [NeedsDropComponents] for sync or async
// drop (rustc needs_drop_components_with_async).
func NeedsDropComponentsWithAsync(t *ty.Ty, async bool) (comps []*ty.Ty, always bool) {
	comps, ok := AppendNeedsDropComponents(nil, t, async)
	if !ok {
		return nil, true
	}
	return comps, false
}

// AppendNeedsDropComponents appends the drop components of t to out
// (see [NeedsDropComponentsWithAsync]); ok is false if t always requires
// drop. It lets callers reuse a buffer.
func AppendNeedsDropComponents(out []*ty.Ty, t *ty.Ty, async bool) (_ []*ty.Ty, ok bool) {
	switch t.Kind() {
	case ty.Bool, ty.Int, ty.Uint, ty.Float, ty.Never, ty.FnDef, ty.FnPtr, ty.Char, ty.RawPtr,
		ty.Ref, ty.Str, ty.Foreign:
		return out, true
	case ty.Infer:
		switch t.InferTy().Kind {
		case ty.FreshIntTy, ty.FreshFloatTy:
			return out, true
		}
		return append(out, t), true
	case ty.Dynamic, ty.Error:
		return out, async
	case ty.Pat, ty.Slice:
		return AppendNeedsDropComponents(out, t.Elem(), async)
	case ty.Array:
		start := len(out)
		out, ok = AppendNeedsDropComponents(out, t.Elem(), async)
		if ok && len(out) == start {
			return out, true
		}
		n, known := t.ArrayLen().TryToTargetUsize()
		switch {
		case known && n == 0:
			// Arrays of length zero never need drop.
			return out[:start], true
		case known:
			return out, ok
		}
		return append(out[:start], t), true
	case ty.Tuple:
		for _, f := range t.TupleFields().Slice() {
			if out, ok = AppendNeedsDropComponents(out, f, async); !ok {
				return out, false
			}
		}
		return out, true
	}
	// Adt, Alias, Param, Closure, CoroutineClosure, Coroutine,
	// CoroutineWitness: need Copy bounds or destructors checked.
	return append(out, t), true
}

// DropComponentsSummary is the part of the drop components the Ty-level
// fast paths need, computed without materializing the list: always (t
// always requires drop), n (number of components) and first (the first
// component, if n > 0).
func DropComponentsSummary(t *ty.Ty, async bool) (first *ty.Ty, n int, always bool) {
	switch t.Kind() {
	case ty.Bool, ty.Int, ty.Uint, ty.Float, ty.Never, ty.FnDef, ty.FnPtr, ty.Char, ty.RawPtr,
		ty.Ref, ty.Str, ty.Foreign:
		return nil, 0, false
	case ty.Infer:
		switch t.InferTy().Kind {
		case ty.FreshIntTy, ty.FreshFloatTy:
			return nil, 0, false
		}
		return t, 1, false
	case ty.Dynamic, ty.Error:
		return nil, 0, !async
	case ty.Pat, ty.Slice:
		return DropComponentsSummary(t.Elem(), async)
	case ty.Array:
		first, n, always = DropComponentsSummary(t.Elem(), async)
		if !always && n == 0 {
			return nil, 0, false
		}
		switch l, known := t.ArrayLen().TryToTargetUsize(); {
		case known && l == 0:
			return nil, 0, false
		case known:
			return first, n, always
		}
		return t, 1, false
	case ty.Tuple:
		for _, f := range t.TupleFields().Slice() {
			f1, k, alw := DropComponentsSummary(f, async)
			if first == nil {
				first = f1
			}
			n += k
			if alw {
				return first, n, true
			}
		}
		return first, n, false
	}
	return t, 1, false
}

// dropQueryTy reduces t to the key of a drop query: false if t trivially
// needs no drop, (nil, true) if it always does.
func (tcx *Ctxt) dropQueryTy(env ty.TypingEnv, t *ty.Ty, async bool) (q *ty.Ty, needed bool) {
	first, n, always := DropComponentsSummary(t, async)
	switch {
	case always:
		return nil, true
	case n == 0:
		return nil, false
	case n == 1:
		// Use the single component to share query cache entries.
		t = first
	}
	if n, ok := tcx.TryNormalizeErasingRegions(env, t); ok {
		t = n
	}
	return t, true
}

// NeedsDrop reports whether t may have drop glue in env (rustc
// Ty::needs_drop): false guarantees no drop glue.
func (tcx *Ctxt) NeedsDrop(env ty.TypingEnv, t *ty.Ty) bool {
	q, needed := tcx.dropQueryTy(env, t, false)
	if q == nil {
		return needed
	}
	return NeedsDropRawQuery.Get(tcx, TyInput{env, q})
}

// NeedsAsyncDrop reports whether t may have async drop glue (rustc
// Ty::needs_async_drop).
func (tcx *Ctxt) NeedsAsyncDrop(env ty.TypingEnv, t *ty.Ty) bool {
	q, needed := tcx.dropQueryTy(env, t, true)
	if q == nil {
		return needed
	}
	return NeedsAsyncDropRawQuery.Get(tcx, TyInput{env, q})
}

// HasSignificantDrop reports whether t has a drop not marked
// `#[rustc_insignificant_dtor]` (rustc Ty::has_significant_drop; used by
// the edition 2021 closure capture analysis). Types with inference
// variables conservatively have one.
func (tcx *Ctxt) HasSignificantDrop(env ty.TypingEnv, t *ty.Ty) bool {
	first, n, always := DropComponentsSummary(t, false)
	switch {
	case always:
		return true
	case n == 0:
		return false
	case n == 1:
		t = first
	}
	if t.HasInfer() {
		return true
	}
	norm, ok := tcx.TryNormalizeErasingRegions(env, t)
	if !ok {
		return true
	}
	return HasSignificantDropRawQuery.Get(tcx, TyInput{env, norm})
}

// AdtDropTys returns the drop components of ADT def in terms of its
// generics; always reports that the ADT always needs drop.
func (tcx *Ctxt) AdtDropTys(def base.DefId) (tys []*ty.Ty, always bool) {
	r := AdtDropTysQuery.Get(tcx, def)
	return r.Tys, r.AlwaysRequiresDrop
}

// AdtAsyncDestructor returns the AsyncDrop impl of ADT def, or nil.
func (tcx *Ctxt) AdtAsyncDestructor(def base.DefId) *AsyncDestructor {
	return AdtAsyncDestructorQuery.Get(tcx, def)
}

// IsStructuralEqShallow reports whether equality of t is reflexive and
// structural at the outermost level (rustc Ty::is_structural_eq_shallow).
func (tcx *Ctxt) IsStructuralEqShallow(t *ty.Ty) bool {
	switch t.Kind() {
	case ty.Adt:
		return tcx.HasStructuralEqImpl(t)
	case ty.Bool, ty.Char, ty.Int, ty.Uint, ty.Str, ty.Never, ty.Pat, ty.Ref, ty.Array, ty.Slice,
		ty.Tuple, ty.RawPtr, ty.FnPtr:
		return true
	}
	return false
}

// HasStructuralEqImpl reports whether ADT type t implements
// `StructuralPartialEq` (rustc has_structural_eq_impl). The impl is
// derived next to the ADT, so the question is asked in the ADT's crate.
func (tcx *Ctxt) HasStructuralEqImpl(t *ty.Ty) bool {
	peq := tcx.RequireLangItem(LangItemStructuralPeq, base.Span{})
	env := ty.NonBodyAnalysisEnv(t.AdtDef().Did, ty.EmptyParamEnv)
	return tcx.TypeImplementsTrait(env, peq, ty.TypeArg(t)).MustApplyModuloRegions()
}

// StructTailRaw returns the deeply last field type of nested structs and
// tuples, normalizing each step with normalize (rustc struct_tail_raw).
// step, if not nil, is called before each step into a field.
func (tcx *Ctxt) StructTailRaw(t *ty.Ty, normalize func(*ty.Ty) *ty.Ty, step func()) *ty.Ty {
	for {
		switch t.Kind() {
		case ty.Adt:
			a := t.AdtDef()
			if !a.IsStruct() {
				return t
			}
			fs := a.NonEnumVariant().Fields
			if len(fs) == 0 {
				return t
			}
			if step != nil {
				step()
			}
			t = normalize(tcx.TypeOfInstantiated(fs[len(fs)-1].Did, t.Args()))
		case ty.Tuple:
			fs := t.TupleFields()
			if fs.Len() == 0 {
				return t
			}
			if step != nil {
				step()
			}
			t = fs.At(fs.Len() - 1)
		case ty.Pat:
			if step != nil {
				step()
			}
			t = t.Elem()
		default:
			return t
		}
	}
}

// StructTailForCodegen is [Ctxt.StructTailRaw] normalizing in env (rustc
// struct_tail_for_codegen).
func (tcx *Ctxt) StructTailForCodegen(t *ty.Ty, env ty.TypingEnv) *ty.Ty {
	return tcx.StructTailRaw(t, func(t *ty.Ty) *ty.Ty { return tcx.NormalizeErasingRegions(env, t) }, nil)
}

// TypeHasMetadata reports whether pointers to t are wide (rustc
// type_has_metadata).
func (tcx *Ctxt) TypeHasMetadata(t *ty.Ty, env ty.TypingEnv) bool {
	if tcx.IsSized(env, t) {
		return false
	}
	tail := tcx.StructTailForCodegen(t, env)
	switch tail.Kind() {
	case ty.Foreign:
		return false
	case ty.Str, ty.Slice, ty.Dynamic:
		return true
	}
	base.Bugf("middle: unexpected unsized tail %v", tail)
	return false
}

// StructLockstepTailsRaw walks source and target in lockstep as long as
// they are the same struct or tuples of equal length, returning the
// tails reached (rustc struct_lockstep_tails_raw).
func (tcx *Ctxt) StructLockstepTailsRaw(source, target *ty.Ty, normalize func(*ty.Ty) *ty.Ty) (*ty.Ty, *ty.Ty) {
	a, b := source, target
	for {
		switch {
		case a.Kind() == ty.Adt && b.Kind() == ty.Adt && a.AdtDef() == b.AdtDef() && a.AdtDef().IsStruct():
			fs := a.AdtDef().NonEnumVariant().Fields
			if len(fs) == 0 {
				return a, b
			}
			f := fs[len(fs)-1].Did
			a = normalize(tcx.TypeOfInstantiated(f, a.Args()))
			b = normalize(tcx.TypeOfInstantiated(f, b.Args()))
		case a.Kind() == ty.Tuple && b.Kind() == ty.Tuple && a.TupleFields().Len() == b.TupleFields().Len():
			n := a.TupleFields().Len()
			if n == 0 {
				return a, b
			}
			a, b = a.TupleFields().At(n-1), b.TupleFields().At(n-1)
		default:
			return a, b
		}
	}
}

// StructLockstepTailsForCodegen is [Ctxt.StructLockstepTailsRaw]
// normalizing in env (rustc struct_lockstep_tails_for_codegen).
func (tcx *Ctxt) StructLockstepTailsForCodegen(source, target *ty.Ty, env ty.TypingEnv) (*ty.Ty, *ty.Ty) {
	return tcx.StructLockstepTailsRaw(source, target, func(t *ty.Ty) *ty.Ty { return tcx.NormalizeErasingRegions(env, t) })
}

// PtrMetadataTyOrTail returns the pointer metadata type of t (unit,
// usize or `DynMetadata<dyn ..>`), or ok=false with the struct tail when
// the tail is a parameter or alias (rustc Ty::ptr_metadata_ty_or_tail).
func (tcx *Ctxt) PtrMetadataTyOrTail(t *ty.Ty, normalize func(*ty.Ty) *ty.Ty) (meta *ty.Ty, ok bool) {
	tail := tcx.StructTailRaw(t, normalize, nil)
	switch tail.Kind() {
	case ty.Uint, ty.Int, ty.Bool, ty.Float, ty.FnDef, ty.FnPtr, ty.RawPtr, ty.Char, ty.Ref,
		ty.Coroutine, ty.CoroutineWitness, ty.Array, ty.Closure, ty.CoroutineClosure, ty.Never,
		ty.Error, ty.Foreign, ty.Adt, ty.Tuple:
		return ty.Types.Unit, true
	case ty.Infer:
		if k := tail.InferTy().Kind; k == ty.IntVar || k == ty.FloatVar {
			return ty.Types.Unit, true
		}
	case ty.Str, ty.Slice:
		return ty.Types.Usize, true
	case ty.Dynamic:
		dm := tcx.RequireLangItem(LangItemDynMetadata, base.Span{})
		return tcx.TypeOfInstantiated(dm, ty.NewArgsFromTys(tail)), true
	case ty.Param, ty.Alias:
		return tail, false
	}
	base.Bugf("middle: PtrMetadataTyOrTail applied to unexpected type %v (tail %v)", t, tail)
	return nil, false
}

// PtrMetadataTy is [Ctxt.PtrMetadataTyOrTail] for types whose metadata
// must be known (rustc Ty::ptr_metadata_ty).
func (tcx *Ctxt) PtrMetadataTy(t *ty.Ty, normalize func(*ty.Ty) *ty.Ty) *ty.Ty {
	m, ok := tcx.PtrMetadataTyOrTail(t, normalize)
	if !ok {
		base.Bugf("middle: PtrMetadataTy failed to get metadata for %v (tail %v)", t, m)
	}
	return m
}

// PointeeMetadataTyOrProjection returns the metadata type of the pointee
// of pointer type t, or `<tail as Pointee>::Metadata` if it is not known
// (rustc Ty::pointee_metadata_ty_or_projection).
func (tcx *Ctxt) PointeeMetadataTyOrProjection(t *ty.Ty) *ty.Ty {
	pointee, ok := t.BuiltinDeref(true)
	if !ok {
		base.Bugf("middle: %v is not a pointer or reference type", t)
	}
	if tcx.HasTrivialSizedness(pointee, SizedTrait) {
		return ty.Types.Unit
	}
	m, ok := tcx.PtrMetadataTyOrTail(pointee, func(t *ty.Ty) *ty.Ty { return t })
	if ok {
		return m
	}
	md := tcx.RequireLangItem(LangItemMetadata, base.Span{})
	return ty.NewProjection(md, ty.NewArgsFromTys(m))
}

// DiscriminantTy returns the type of the discriminant of t: the repr
// integer of enums, the coroutine discriminant, `<T as
// DiscriminantKind>::Discriminant` for parameters and aliases, and u8
// otherwise (rustc Ty::discriminant_ty).
func (tcx *Ctxt) DiscriminantTy(t *ty.Ty) *ty.Ty {
	switch t.Kind() {
	case ty.Pat:
		return tcx.DiscriminantTy(t.Elem())
	case ty.Param, ty.Alias:
		return tcx.discriminantProjection(t)
	case ty.Infer:
		switch t.InferTy().Kind {
		case ty.TyVar:
			return tcx.discriminantProjection(t)
		case ty.IntVar, ty.FloatVar:
			return ty.Types.U8
		}
		base.Bugf("middle: DiscriminantTy applied to unexpected type %v", t)
	}
	d, _ := t.DiscriminantTyShallow()
	return d
}

func (tcx *Ctxt) discriminantProjection(t *ty.Ty) *ty.Ty {
	dk := tcx.RequireLangItem(LangItemDiscriminantKind, base.Span{})
	return ty.NewProjection(tcx.AssociatedItemDefIds(dk)[0], ty.NewArgsFromTys(t))
}

// PeelOffFreeAliasTys expands free alias types in head position until
// none is left (rustc peel_off_free_alias_tys).
func (tcx *Ctxt) PeelOffFreeAliasTys(t *ty.Ty) *ty.Ty {
	for depth := 0; t.Kind() == ty.Alias && t.AliasKind() == ty.Free; depth++ {
		if depth > recursionLimit {
			base.Bugf("middle: overflow expanding free alias type %v", t)
		}
		a := t.Alias()
		t = tcx.TypeOfInstantiated(a.Def, a.Args)
	}
	return t
}

// recursionLimit is rustc's default `#![recursion_limit]`.
const recursionLimit = 128

// freeAliasExpander expands every free alias type (rustc
// FreeAliasTypeExpander).
type freeAliasExpander struct {
	tcx   *Ctxt
	depth int
}

func (f *freeAliasExpander) FoldTy(t *ty.Ty) *ty.Ty {
	if !t.HasAliases() {
		return t
	}
	if t.Kind() != ty.Alias || t.AliasKind() != ty.Free {
		return ty.SuperFoldTy(f, t)
	}
	if f.depth > recursionLimit {
		base.Bugf("middle: overflow expanding free alias type %v", t)
	}
	f.depth++
	a := t.Alias()
	r := f.tcx.TypeOfInstantiated(a.Def, a.Args).FoldWith(f)
	f.depth--
	return r
}

func (f *freeAliasExpander) FoldConst(c *ty.Const) *ty.Const {
	if c.Flags()&ty.HasAlias == 0 {
		return c
	}
	return ty.SuperFoldConst(f, c)
}

// ExpandFreeAliasTys expands every free alias type in v (rustc
// expand_free_alias_tys).
func ExpandFreeAliasTys[T ty.Foldable[T]](tcx *Ctxt, v T) T {
	if v.Flags()&ty.HasAlias == 0 {
		return v
	}
	return v.FoldWith(&freeAliasExpander{tcx: tcx})
}

// CoroutineMovability returns the movability of coroutine def (rustc
// coroutine_movability).
func (tcx *Ctxt) CoroutineMovability(def base.DefId) ty.Movability {
	k := tcx.CoroutineKind(def)
	if !k.IsCoroutine() {
		base.Bugf("middle: CoroutineMovability of non-coroutine %s", tcx.DefPathStr(def))
	}
	return k.GetMovability()
}

// IsThreadLocalStatic reports whether def is a `#[thread_local]` static
// (rustc is_thread_local_static).
func (tcx *Ctxt) IsThreadLocalStatic(def base.DefId) bool {
	return tcx.CodegenFnAttrs(def).Has(AttrThreadLocal)
}

// NumericMinAndMaxAsBits returns the bit patterns of the minimum and
// maximum values of a numeric or char type (infinities for floats), false
// for other types (rustc Ty::numeric_min_and_max_as_bits).
func NumericMinAndMaxAsBits(t *ty.Ty) (min, max base.Uint128, ok bool) {
	ones := base.Uint128{}.Not()
	switch t.Kind() {
	case ty.Int:
		bits := t.IntTy().BitWidth()
		max = ones.Shr(129 - bits)
		min = max.Not().Truncate(bits)
		return min, max, true
	case ty.Uint:
		return base.Uint128{}, ones.Shr(128 - t.UintTy().BitWidth()), true
	case ty.Char:
		return base.Uint128{}, base.U128From64(0x10FFFF), true
	case ty.Float:
		var negInf, inf uint64
		switch t.FloatTy() {
		case ty.F16:
			negInf, inf = 0xFC00, 0x7C00
		case ty.F32:
			negInf, inf = 0xFF800000, 0x7F800000
		case ty.F64:
			negInf, inf = 0xFFF0000000000000, 0x7FF0000000000000
		case ty.F128:
			return base.Uint128{Hi: 0xFFFF000000000000}, base.Uint128{Hi: 0x7FFF000000000000}, true
		}
		return base.U128From64(negInf), base.U128From64(inf), true
	}
	return base.Uint128{}, base.Uint128{}, false
}
