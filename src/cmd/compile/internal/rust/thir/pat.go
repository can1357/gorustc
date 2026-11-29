package thir

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/ty"
)

// Pat is a THIR pattern (rustc thir::Pat). User type ascriptions and the
// diagnostics-only expanded-constant marker (rustc PatExtra) are omitted.
type Pat struct {
	Ty   *ty.Ty
	Span base.Span
	Kind PatKind
}

// PatKind is one of the Pat* variant types, or *PatRange.
type PatKind interface{ isPatKind() }

// PatMissing is a missing pattern (anonymous parameter of a bodiless fn).
type PatMissing struct{}

// PatWild is `_`.
type PatWild struct{}

// PatBinding is `x`, `ref x`, `x @ P`, etc.
type PatBinding struct {
	Name string
	// Mode is the binding mode after match ergonomics.
	Mode hir.BindingMode
	Var  LocalVarId
	Ty   *ty.Ty
	// Subpattern is nil if none.
	Subpattern *Pat
	// IsPrimary: Var is the HirId of this pattern (the leftmost
	// occurrence in or-patterns).
	IsPrimary bool
	// IsShorthand: a shorthand struct field `Foo { a }`.
	IsShorthand bool
}

// PatVariant is a variant pattern of an enum with several variants.
type PatVariant struct {
	AdtDef       *ty.AdtDef
	Args         ty.GenericArgs
	VariantIndex int
	Subpatterns  []FieldPat
}

// PatLeaf is a tuple, struct, or single-variant pattern.
type PatLeaf struct{ Subpatterns []FieldPat }

// PatDeref is an explicit or match-ergonomics `&P` / `&mut P` (or
// `&pin const|mut P`, Pin set).
type PatDeref struct {
	Pin        hir.Pinnedness
	Subpattern *Pat
}

// PatDerefPattern is an explicit or implicit `deref!(P)` (deref_patterns).
type PatDerefPattern struct {
	Subpattern *Pat
	// Borrow says whether the scrutinee is borrowed for Deref::deref /
	// DerefMut::deref_mut, or derefed builtin (Box).
	Borrow ty.DerefPatBorrowMode
}

// PatConstant matches one value: &str, integers, bool, char, floats, or
// raw pointers from integers. Value is a value const (ty.ConstValue).
type PatConstant struct{ Value *ty.Const }

// PatSlice matches a slice, checking the length.
type PatSlice struct {
	Prefix []Pat
	Slice  *Pat // nil if none
	Suffix []Pat
}

// PatArray matches an array (irrefutable on length).
type PatArray struct {
	Prefix []Pat
	Slice  *Pat // nil if none
	Suffix []Pat
}

// PatOr is `p | q` (at least two alternatives).
type PatOr struct{ Pats []Pat }

// PatGuard is a guard pattern `p if cond`.
type PatGuard struct {
	Subpattern *Pat
	Condition  ExprId
}

// PatNever is `!`.
type PatNever struct{}

// PatError is a pattern that failed to lower.
type PatError struct{}

func (*PatMissing) isPatKind()      {}
func (*PatWild) isPatKind()         {}
func (*PatBinding) isPatKind()      {}
func (*PatVariant) isPatKind()      {}
func (*PatLeaf) isPatKind()         {}
func (*PatDeref) isPatKind()        {}
func (*PatDerefPattern) isPatKind() {}
func (*PatConstant) isPatKind()     {}
func (*PatRange) isPatKind()        {}
func (*PatSlice) isPatKind()        {}
func (*PatArray) isPatKind()        {}
func (*PatOr) isPatKind()           {}
func (*PatGuard) isPatKind()        {}
func (*PatNever) isPatKind()        {}
func (*PatError) isPatKind()        {}

// FieldPat is a subpattern for field Field.
type FieldPat struct {
	Field   int
	Pattern Pat
}

// SimpleIdent returns the name of a by-value binding without subpattern.
func (p *Pat) SimpleIdent() (string, bool) {
	if b, ok := p.Kind.(*PatBinding); ok && !b.Mode.ByRef.Yes && b.Subpattern == nil {
		return b.Name, true
	}
	return "", false
}

// EachBinding calls f on every binding of the pattern, left to right.
func (p *Pat) EachBinding(f func(name string, mode hir.ByRef, t *ty.Ty, span base.Span)) {
	p.WalkAlways(func(q *Pat) {
		if b, ok := q.Kind.(*PatBinding); ok {
			f(b.Name, b.Mode.ByRef, b.Ty, q.Span)
		}
	})
}

// Walk walks the pattern left to right; children are skipped when it
// returns false.
func (p *Pat) Walk(it func(*Pat) bool) {
	if !it(p) {
		return
	}
	ForEachImmediateSubpat(p, func(q *Pat) { q.Walk(it) })
}

// WalkAlways walks the whole pattern left to right.
func (p *Pat) WalkAlways(it func(*Pat)) { p.Walk(func(q *Pat) bool { it(q); return true }) }

// HasError reports whether a PatError is nested within (rustc
// pat_error_reported).
func (p *Pat) HasError() bool {
	found := false
	p.Walk(func(q *Pat) bool {
		if _, ok := q.Kind.(*PatError); ok {
			found = true
		}
		return !found
	})
	return found
}

// PatRangeBoundaryKind is the variant of a [PatRangeBoundary].
type PatRangeBoundaryKind uint8

const (
	// BoundaryFinite is a value (Value), typed by the surrounding range.
	BoundaryFinite PatRangeBoundaryKind = iota
	BoundaryNegInfinity
	BoundaryPosInfinity
)

// PatRangeBoundary is a possibly open boundary of a range pattern.
type PatRangeBoundary struct {
	Kind  PatRangeBoundaryKind
	Value ty.ValTree
}

// FiniteBoundary returns PatRangeBoundary::Finite(v).
func FiniteBoundary(v ty.ValTree) PatRangeBoundary { return PatRangeBoundary{Value: v} }

// IsFinite reports whether b is finite.
func (b PatRangeBoundary) IsFinite() bool { return b.Kind == BoundaryFinite }

// PatRange is a range pattern `lo..hi` / `lo..=hi` over a numeric or char
// type (rustc PatRange; the PatKind::Range variant).
type PatRange struct {
	// Lo is never PosInfinity, Hi never NegInfinity.
	Lo, Hi PatRangeBoundary
	End    hir.RangeEnd
	Ty     *ty.Ty
}

// numericInfo returns the bit size and signedness of an integer or char
// type, ok false for other types.
func numericInfo(t *ty.Ty) (bits uint, signed, ok bool) {
	switch t.Kind() {
	case ty.Char:
		return 32, false, true
	case ty.Int:
		return t.IntTy().BitWidth(), true, true
	case ty.Uint:
		return t.UintTy().BitWidth(), false, true
	}
	return 0, false, false
}

func floatFormat(f ty.FloatTy) (expBits, mantBits uint) {
	switch f {
	case ty.F16:
		return 5, 10
	case ty.F32:
		return 8, 23
	case ty.F64:
		return 11, 52
	}
	return 15, 112
}

func lowMask(n uint) base.Uint128 {
	if n >= 128 {
		return base.Uint128{}.Not()
	}
	return base.U128From64(1).Shl(n).Sub(base.U128From64(1))
}

// NumericMinAndMaxAsBits returns the bit patterns of the smallest and
// largest values of a numeric or char type (-inf/+inf for floats), ok false
// for other types (rustc Ty::numeric_min_and_max_as_bits).
func NumericMinAndMaxAsBits(t *ty.Ty) (min, max base.Uint128, ok bool) {
	if t.Kind() == ty.Float {
		e, m := floatFormat(t.FloatTy())
		inf := lowMask(e).Shl(m)
		return inf.Or(base.U128From64(1).Shl(e + m)), inf, true
	}
	if t.Kind() == ty.Char {
		return base.Uint128{}, base.U128From64(0x10FFFF), true
	}
	bits, signed, ok := numericInfo(t)
	if !ok {
		return base.Uint128{}, base.Uint128{}, false
	}
	if signed {
		return base.U128From64(1).Shl(bits - 1), lowMask(bits - 1), true
	}
	return base.Uint128{}, lowMask(bits), true
}

// ToBits returns the bit pattern of the boundary for type t.
func (b PatRangeBoundary) ToBits(t *ty.Ty) base.Uint128 {
	switch b.Kind {
	case BoundaryFinite:
		return b.Value.Leaf().Data()
	case BoundaryNegInfinity:
		min, _, ok := NumericMinAndMaxAsBits(t)
		if !ok {
			base.Bugf("thir: non-numeric range type %v", t)
		}
		return min
	}
	_, max, ok := NumericMinAndMaxAsBits(t)
	if !ok {
		base.Bugf("thir: non-numeric range type %v", t)
	}
	return max
}

// CompareWith compares two boundaries of type t; ok is false when they are
// unordered (a NaN float).
func (b PatRangeBoundary) CompareWith(o PatRangeBoundary, t *ty.Ty) (cmp int, ok bool) {
	if b.Kind == o.Kind && b.Kind != BoundaryFinite {
		return 0, true
	}
	x, y := b.ToBits(t), o.ToBits(t)
	switch t.Kind() {
	case ty.Float:
		return compareIEEE(x, y, t.FloatTy())
	case ty.Int:
		w := t.IntTy().BitWidth()
		return x.SignExtend(w).CmpSigned(y.SignExtend(w)), true
	case ty.Uint, ty.Char:
		return x.Cmp(y), true
	}
	base.Bugf("thir: CompareWith on type %v", t)
	return 0, false
}

// compareIEEE compares two IEEE-754 bit patterns of format f like
// partial_cmp: NaNs are unordered and ±0 are equal.
func compareIEEE(x, y base.Uint128, f ty.FloatTy) (int, bool) {
	e, m := floatFormat(f)
	sign := base.U128From64(1).Shl(e + m)
	mag := lowMask(e + m)
	inf := lowMask(e).Shl(m)
	xm, ym := x.And(mag), y.And(mag)
	if xm.Cmp(inf) > 0 || ym.Cmp(inf) > 0 {
		return 0, false
	}
	if xm.IsZero() && ym.IsZero() {
		return 0, true
	}
	xneg, yneg := !x.And(sign).IsZero(), !y.And(sign).IsZero()
	switch {
	case xneg && !yneg:
		return -1, true
	case !xneg && yneg:
		return 1, true
	case xneg:
		return ym.Cmp(xm), true
	}
	return xm.Cmp(ym), true
}

// IsFullRange reports whether the range covers every value of an integer
// or char type; ok is false for floats.
func (r *PatRange) IsFullRange() (full, ok bool) {
	bits, signed, isInt := numericInfo(r.Ty)
	if !isInt {
		return false, false
	}
	min := base.Uint128{}
	max := lowMask(bits)
	if r.Ty.Kind() == ty.Char {
		max = base.U128From64(0x10FFFF)
	}
	bias := base.Uint128{}
	if signed {
		bias = base.U128From64(1).Shl(bits - 1)
	}
	loIsMin := false
	switch r.Lo.Kind {
	case BoundaryNegInfinity:
		loIsMin = true
	case BoundaryFinite:
		loIsMin = r.Lo.Value.Leaf().Data().Xor(bias).Cmp(min) <= 0
	}
	if loIsMin {
		hiIsMax := false
		switch r.Hi.Kind {
		case BoundaryPosInfinity:
			hiIsMax = true
		case BoundaryFinite:
			hi := r.Hi.Value.Leaf().Data().Xor(bias)
			c := hi.Cmp(max)
			hiIsMax = c > 0 || c == 0 && r.End == hir.RangeIncluded
		}
		if hiIsMax {
			return true, true
		}
	}
	return false, true
}

// Contains reports whether the value const v (of the range's type) is in
// the range; ok false when unordered.
func (r *PatRange) Contains(v *ty.Const) (in, ok bool) {
	val := FiniteBoundary(v.ValTree())
	c, ok := r.Lo.CompareWith(val, r.Ty)
	if !ok {
		return false, false
	}
	if c > 0 {
		return false, true
	}
	c, ok = val.CompareWith(r.Hi, r.Ty)
	if !ok {
		return false, false
	}
	return c < 0 || c == 0 && r.End == hir.RangeIncluded, true
}

// Overlaps reports whether two ranges of the same type overlap.
func (r *PatRange) Overlaps(o *PatRange) (overlap, ok bool) {
	c, ok := o.Lo.CompareWith(r.Hi, r.Ty)
	if !ok {
		return false, false
	}
	if !(c < 0 || c == 0 && r.End == hir.RangeIncluded) {
		return false, true
	}
	c, ok = r.Lo.CompareWith(o.Hi, r.Ty)
	if !ok {
		return false, false
	}
	return c < 0 || c == 0 && o.End == hir.RangeIncluded, true
}

// String renders the range like rustc's Display impl (`1..=5`, `0..`).
func (r *PatRange) String() string {
	s := ""
	if r.Lo.IsFinite() {
		s = ty.NewValueConst(r.Ty, r.Lo.Value).String()
	}
	if r.Hi.IsFinite() {
		s += r.End.String() + ty.NewValueConst(r.Ty, r.Hi.Value).String()
	} else {
		s += ".."
	}
	return s
}
