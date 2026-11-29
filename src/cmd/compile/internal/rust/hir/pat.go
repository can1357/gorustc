package hir

import "cmd/compile/internal/rust/base"

// Pat is a pattern.
type Pat struct {
	HirId HirId
	Kind  PatKind
	Span  base.Span
	// DefaultBindingModes says whether match ergonomics apply; false only
	// for destructuring assignment.
	DefaultBindingModes bool
}

// PatKind is one of the Pat* variant types, or *PatExpr (PatKind::Expr).
type PatKind interface{ isPatKind() }

// PatMissing is a missing pattern (an unnamed parameter of a bodiless fn).
type PatMissing struct{}

// PatWild is `_`.
type PatWild struct{}

// PatBinding is `mode ident @ sub`. VarHirId is the canonical id of the
// variable (the first occurrence in or-patterns); Mode is as written,
// before match ergonomics.
type PatBinding struct {
	Mode     BindingMode
	VarHirId HirId
	Ident    base.Ident
	Sub      *Pat
}

// PatStruct is `Path { fields, .. }`; RestSpan is the span of `..` if
// HasRest.
type PatStruct struct {
	QPath    QPath
	Fields   []*PatField
	HasRest  bool
	RestSpan base.Span
}

// PatTupleStruct is `Path(a, .., z)`.
type PatTupleStruct struct {
	QPath  QPath
	Pats   []*Pat
	DotDot DotDotPos
}

// PatOr is `a | b | c` (at least two alternatives).
type PatOr struct{ Pats []*Pat }

// PatNever is `!`.
type PatNever struct{}

// PatTuple is `(a, .., z)`.
type PatTuple struct {
	Pats   []*Pat
	DotDot DotDotPos
}

// PatDeref is a `deref!(p)` pattern.
type PatDeref struct{ Sub *Pat }

// PatRef is `&p` / `&mut p` / `&pin mut p`.
type PatRef struct {
	Sub    *Pat
	Pinned Pinnedness
	Mutbl  Mutability
}

// PatGuard is `p if cond`.
type PatGuard struct {
	Sub  *Pat
	Cond *Expr
}

// PatRange is `lo..=hi`, `lo..`, `..hi` (Lo/Hi nil when absent).
type PatRange struct {
	Lo, Hi *PatExpr
	End    RangeEnd
}

// PatSlice is `[before.., slice, after..]`; Slice is the pattern for the
// `..` part (PatWild for a bare `..`), nil if there is none.
type PatSlice struct {
	Before []*Pat
	Slice  *Pat
	After  []*Pat
}

// PatErr is a pattern that failed to lower.
type PatErr struct{}

func (*PatMissing) isPatKind()     {}
func (*PatWild) isPatKind()        {}
func (*PatBinding) isPatKind()     {}
func (*PatStruct) isPatKind()      {}
func (*PatTupleStruct) isPatKind() {}
func (*PatOr) isPatKind()          {}
func (*PatNever) isPatKind()       {}
func (*PatTuple) isPatKind()       {}
func (*PatDeref) isPatKind()       {}
func (*PatRef) isPatKind()         {}
func (*PatExpr) isPatKind()        {}
func (*PatGuard) isPatKind()       {}
func (*PatRange) isPatKind()       {}
func (*PatSlice) isPatKind()       {}
func (*PatErr) isPatKind()         {}

// PatField is `ident: pat` in a struct pattern (`x` alone is shorthand).
type PatField struct {
	HirId       HirId
	Ident       base.Ident
	Pat         *Pat
	IsShorthand bool
	Span        base.Span
}

// RangeEnd is `..=` or `..`.
type RangeEnd uint8

const (
	RangeIncluded RangeEnd = iota
	RangeExcluded
)

func (e RangeEnd) String() string {
	if e == RangeIncluded {
		return "..="
	}
	return ".."
}

// DotDotPos is the position of `..` in a tuple(-struct) pattern, or none.
type DotDotPos struct {
	pos int32 // -1 for none
}

// NoDotDot is the DotDotPos of a pattern without `..`.
var NoDotDot = DotDotPos{pos: -1}

// DotDotAt returns the DotDotPos for a `..` before element n.
func DotDotAt(n int) DotDotPos { return DotDotPos{pos: int32(n)} }

// Pos returns the position and whether there is a `..`.
func (d DotDotPos) Pos() (int, bool) { return int(d.pos), d.pos >= 0 }

// PatExpr is a literal or path used as a pattern (PatKind::Expr) or as a
// range bound; it has its own HirId to record the literal's unadjusted
// type.
type PatExpr struct {
	HirId HirId
	Span  base.Span
	Kind  PatExprKind
}

// PatExprKind is *PatExprLit or *PatExprPath.
type PatExprKind interface{ isPatExprKind() }

// PatExprLit is a (possibly negated) literal.
type PatExprLit struct {
	Lit     Lit
	Negated bool
}

// PatExprPath is a path to a unit struct/variant or a constant.
type PatExprPath struct{ QPath QPath }

func (*PatExprLit) isPatExprKind()  {}
func (*PatExprPath) isPatExprKind() {}

// subpatterns calls f on each direct subpattern in left-to-right order
// until f returns false; it returns false if f did.
func (p *Pat) subpatterns(f func(*Pat) bool) bool {
	switch k := p.Kind.(type) {
	case *PatMissing, *PatWild, *PatNever, *PatExpr, *PatRange, *PatErr:
	case *PatBinding:
		if k.Sub != nil {
			return f(k.Sub)
		}
	case *PatDeref:
		return f(k.Sub)
	case *PatRef:
		return f(k.Sub)
	case *PatGuard:
		return f(k.Sub)
	case *PatStruct:
		for _, fld := range k.Fields {
			if !f(fld.Pat) {
				return false
			}
		}
	case *PatTupleStruct:
		return allPats(k.Pats, f)
	case *PatTuple:
		return allPats(k.Pats, f)
	case *PatOr:
		return allPats(k.Pats, f)
	case *PatSlice:
		if !allPats(k.Before, f) {
			return false
		}
		if k.Slice != nil && !f(k.Slice) {
			return false
		}
		return allPats(k.After, f)
	default:
		base.Bugf("unknown pattern kind %T", p.Kind)
	}
	return true
}

func allPats(ps []*Pat, f func(*Pat) bool) bool {
	for _, p := range ps {
		if !f(p) {
			return false
		}
	}
	return true
}

// WalkShort walks the pattern left to right, stopping everything as soon
// as it returns false; it returns false if it was stopped.
func (p *Pat) WalkShort(it func(*Pat) bool) bool {
	if !it(p) {
		return false
	}
	if _, ok := p.Kind.(*PatMissing); ok {
		base.Bugf("WalkShort on a missing pattern")
	}
	return p.subpatterns(func(s *Pat) bool { return s.WalkShort(it) })
}

// Walk walks the pattern left to right; when it returns false the
// children of that pattern are skipped.
func (p *Pat) Walk(it func(*Pat) bool) {
	if !it(p) {
		return
	}
	p.subpatterns(func(s *Pat) bool { s.Walk(it); return true })
}

// WalkAlways walks every subpattern left to right.
func (p *Pat) WalkAlways(it func(*Pat)) {
	p.Walk(func(q *Pat) bool { it(q); return true })
}

// IsNeverPattern reports whether p is a never pattern (`!`, or an
// or-pattern of never patterns).
func (p *Pat) IsNeverPattern() bool {
	result := false
	p.Walk(func(q *Pat) bool {
		switch k := q.Kind.(type) {
		case *PatNever:
			result = true
			return false
		case *PatOr:
			result = true
			for _, alt := range k.Pats {
				if !alt.IsNeverPattern() {
					result = false
					break
				}
			}
			return false
		}
		return true
	})
	return result
}

// IsGuaranteedToConstituteReadForNever reports whether matching p reads
// the scrutinee, which decides NeverToAny coercions.
func (p *Pat) IsGuaranteedToConstituteReadForNever() bool {
	switch k := p.Kind.(type) {
	case *PatWild:
		return false
	case *PatGuard:
		return k.Sub.IsGuaranteedToConstituteReadForNever()
	case *PatOr:
		for _, alt := range k.Pats {
			if !alt.IsGuaranteedToConstituteReadForNever() {
				return false
			}
		}
		return true
	}
	return true
}

// EachBinding calls f on every binding in the pattern.
func (p *Pat) EachBinding(f func(mode BindingMode, id HirId, sp base.Span, ident base.Ident)) {
	p.WalkAlways(func(q *Pat) {
		if b, ok := q.Kind.(*PatBinding); ok {
			f(b.Mode, q.HirId, q.Span, b.Ident)
		}
	})
}

// EachBindingOrFirst is EachBinding, but in an or-pattern only the first
// non-never alternative is visited.
func (p *Pat) EachBindingOrFirst(f func(mode BindingMode, id HirId, sp base.Span, ident base.Ident)) {
	p.Walk(func(q *Pat) bool {
		switch k := q.Kind.(type) {
		case *PatOr:
			for _, alt := range k.Pats {
				if !alt.IsNeverPattern() {
					alt.EachBindingOrFirst(f)
					break
				}
			}
			return false
		case *PatBinding:
			f(k.Mode, q.HirId, q.Span, k.Ident)
		}
		return true
	})
}

// SimpleIdent returns the identifier of a plain by-value binding without
// subpattern.
func (p *Pat) SimpleIdent() (base.Ident, bool) {
	if b, ok := p.Kind.(*PatBinding); ok && !b.Mode.ByRef.Yes && b.Sub == nil {
		return b.Ident, true
	}
	return base.Ident{}, false
}

// NecessaryVariants returns the enum variants that must exist for the
// pattern to match (not looking inside or-patterns), without duplicates in
// first-occurrence order.
func (p *Pat) NecessaryVariants() []base.DefId {
	var variants []base.DefId
	p.Walk(func(q *Pat) bool {
		var qp QPath
		switch k := q.Kind.(type) {
		case *PatOr:
			return false
		case *PatExpr:
			if path, ok := k.Kind.(*PatExprPath); ok {
				qp = path.QPath
			}
		case *PatTupleStruct:
			qp = k.QPath
		case *PatStruct:
			qp = k.QPath
		}
		if r, ok := qp.(*QPathResolved); ok {
			res := r.Path.Res
			if res.IsDef(base.DefVariant) || (res.IsDef(base.DefCtor) && res.Def.CtorOf == base.CtorOfVariant) {
				variants = append(variants, res.DefId)
			}
		}
		return true
	})
	out := variants[:0]
	seen := make(map[base.DefId]bool, len(variants))
	for _, v := range variants {
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	return out
}

// ContainsExplicitRefBinding reports whether the pattern has `ref` or
// `ref mut` bindings, and the strongest mutability among them (Mut wins).
func (p *Pat) ContainsExplicitRefBinding() (Mutability, bool) {
	found := false
	result := Not
	p.EachBinding(func(mode BindingMode, _ HirId, _ base.Span, _ base.Ident) {
		switch mode {
		case BindingRef:
			if !found {
				found, result = true, Not
			}
		case BindingRefMut:
			found, result = true, Mut
		}
	})
	return result, found
}

// EnumerateAndAdjust maps the indices of the n subpatterns of a tuple(-struct)
// pattern with `..` at gap to field indices of a tuple with expectedLen
// fields (rustc's enumerate_and_adjust): it calls f(fieldIndex, i) for each
// subpattern index i.
func EnumerateAndAdjust(n, expectedLen int, gap DotDotPos, f func(fieldIndex, i int)) {
	gapPos, ok := gap.Pos()
	if !ok {
		gapPos = expectedLen
	}
	gapLen := expectedLen - n
	for i := range n {
		if i < gapPos {
			f(i, i)
		} else {
			f(i+gapLen, i)
		}
	}
}
