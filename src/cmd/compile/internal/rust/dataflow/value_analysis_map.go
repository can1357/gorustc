package dataflow

import (
	"math"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/mirutil"
	"cmd/compile/internal/rust/ty"
)

// PlaceIndex identifies a place of a Map (rustc value_analysis::PlaceIndex).
// Every tracked place and every place along its projection has one; not
// every PlaceIndex is tracked.
type PlaceIndex uint32

// NoPlaceIndex is the sentinel for an absent PlaceIndex (rustc
// Option<PlaceIndex>::None).
const NoPlaceIndex PlaceIndex = math.MaxUint32

// ValueIndex identifies a tracked place and therefore a slot of a State
// (rustc value_analysis::ValueIndex).
type ValueIndex uint32

// NoValueIndex is the sentinel for an untracked place (rustc
// Option<ValueIndex>::None).
const NoValueIndex ValueIndex = math.MaxUint32

// TrackElemKind is the variant of a TrackElem.
type TrackElemKind uint8

const (
	// TrackNone is the absent element (rustc Option<TrackElem>::None).
	TrackNone TrackElemKind = iota
	// TrackField is the field Index.
	TrackField
	// TrackVariant is the enum variant Index.
	TrackVariant
	// TrackDiscriminant is the discriminant of an enum.
	TrackDiscriminant
	// TrackDerefLen is the length of the slice behind a pointer.
	TrackDerefLen
)

// TrackElem is a projection a tracked place may use (rustc TrackElem).
type TrackElem struct {
	Kind  TrackElemKind
	Index uint32
}

// TrackFieldElem returns TrackElem::Field(f).
func TrackFieldElem(f mir.FieldIdx) TrackElem { return TrackElem{Kind: TrackField, Index: uint32(f)} }

// TrackVariantElem returns TrackElem::Variant(v).
func TrackVariantElem(v mir.VariantIdx) TrackElem {
	return TrackElem{Kind: TrackVariant, Index: uint32(v)}
}

// TrackDiscriminantElem is TrackElem::Discriminant.
var TrackDiscriminantElem = TrackElem{Kind: TrackDiscriminant}

// TrackDerefLenElem is TrackElem::DerefLen.
var TrackDerefLenElem = TrackElem{Kind: TrackDerefLen}

// TrackElemOf converts a MIR projection: fields and downcasts are
// trackable, nothing else is (rustc TryFrom<ProjectionElem>).
func TrackElemOf(e mir.PlaceElem) (TrackElem, bool) {
	switch e.Kind {
	case mir.ProjField:
		return TrackElem{Kind: TrackField, Index: e.Index}, true
	case mir.ProjDowncast:
		return TrackElem{Kind: TrackVariant, Index: e.Index}, true
	}
	return TrackElem{}, false
}

// StateValue is the constraint of the per-place lattice of a State. The
// zero value of V must be ⊥ (rustc HasBottom); Top returns ⊤ (HasTop).
type StateValue[V any] interface {
	comparable
	Join(other V) (V, bool)
	IsBottom() bool
	Top() V
}

// State is the dataflow state of a value analysis (rustc
// value_analysis::State): either unreachable, or a value for every tracked
// place, indexed by ValueIndex. Unreachable is the bottom element; all
// operations on an unreachable state are ignored. Flooding assigns a
// value (by default ⊤) to all tracked projections of a place.
type State[V StateValue[V]] struct {
	reachable bool
	// values holds the value of every ValueIndex below its length; the
	// others are ⊥.
	values []V
}

// NewUnreachableState returns the unreachable state.
func NewUnreachableState[V StateValue[V]]() *State[V] { return &State[V]{} }

// NewReachableState returns a reachable state mapping every place to ⊥
// (rustc State::new_reachable).
func NewReachableState[V StateValue[V]]() *State[V] { return &State[V]{reachable: true} }

// MakeReachable turns s into a reachable state mapping every place to ⊥.
func (s *State[V]) MakeReachable() {
	s.reachable = true
	clear(s.values)
	s.values = s.values[:0]
}

// IsReachable reports whether s is reachable.
func (s *State[V]) IsReachable() bool { return s.reachable }

func (s *State[V]) getValue(i ValueIndex) V {
	if int(i) < len(s.values) {
		return s.values[i]
	}
	var bottom V
	return bottom
}

func (s *State[V]) setValue(i ValueIndex, v V) {
	if int(i) >= len(s.values) {
		if v.IsBottom() {
			return
		}
		if int(i) < cap(s.values) {
			s.values = s.values[:i+1]
		} else {
			s.values = append(s.values, make([]V, int(i)+1-len(s.values))...)
		}
	}
	s.values[i] = v
}

// FloodWith assigns v to all places contained in place or that may alias
// it.
func (s *State[V]) FloodWith(place mir.Place, m *Map, v V) {
	s.floodWithTailElem(place, TrackElem{}, m, v)
}

// Flood assigns ⊤ to all places contained in place or that may alias it.
func (s *State[V]) Flood(place mir.Place, m *Map) {
	var v V
	s.FloodWith(place, m, v.Top())
}

// FloodDiscrWith assigns v to the discriminant of place and all places
// that may alias it.
func (s *State[V]) FloodDiscrWith(place mir.Place, m *Map, v V) {
	s.floodWithTailElem(place, TrackDiscriminantElem, m, v)
}

// FloodDiscr assigns ⊤ to the discriminant of place and all places that
// may alias it.
func (s *State[V]) FloodDiscr(place mir.Place, m *Map) {
	var v V
	s.FloodDiscrWith(place, m, v.Top())
}

// floodWithTailElem assigns v to place (extended by tail, which is not a
// MIR projection) and all places that may alias it, in particular all
// other variants when place has a variant downcast.
func (s *State[V]) floodWithTailElem(place mir.Place, tail TrackElem, m *Map, v V) {
	if !s.reachable {
		return
	}
	m.ForEachAliasingPlace(place, tail, func(vi ValueIndex) { s.setValue(vi, v) })
}

// InsertIdx assigns result to target; nothing happens if target is not
// tracked. target must have been flooded.
func (s *State[V]) InsertIdx(target PlaceIndex, result ValueOrPlace[V], m *Map) {
	if result.IsPlace {
		s.InsertPlaceIdx(target, result.Place, m)
	} else {
		s.InsertValueIdx(target, result.Value, m)
	}
}

// InsertValueIdx assigns v to target; nothing happens if target is not
// tracked. target must have been flooded.
func (s *State[V]) InsertValueIdx(target PlaceIndex, v V, m *Map) {
	if !s.reachable {
		return
	}
	if vi := m.places[target].valueIndex; vi != NoValueIndex {
		s.setValue(vi, v)
	}
}

// InsertPlaceIdx copies source to target, including all tracked places
// beneath. Places of target not contained in source keep their (flooded)
// value; the places must not overlap unless identical. target must have
// been flooded.
func (s *State[V]) InsertPlaceIdx(target, source PlaceIndex, m *Map) {
	if !s.reachable {
		return
	}
	m.forEachValuePair(target, source, func(t, src ValueIndex) { s.setValue(t, s.getValue(src)) })
}

// Assign interprets `target = result`.
func (s *State[V]) Assign(target mir.Place, result ValueOrPlace[V], m *Map) {
	s.Flood(target, m)
	if t := m.Find(target); t != NoPlaceIndex {
		s.InsertIdx(t, result, m)
	}
}

// tryGetIdx returns the value of place, false if it is not tracked or s is
// unreachable.
func (s *State[V]) tryGetIdx(place PlaceIndex, m *Map) (V, bool) {
	if s.reachable {
		if vi := m.places[place].valueIndex; vi != NoValueIndex {
			return s.getValue(vi), true
		}
	}
	var zero V
	return zero, false
}

// Get returns the value of place, ⊤ if it is not tracked, ⊥ if s is
// unreachable.
func (s *State[V]) Get(place mir.Place, m *Map) V {
	var v V
	if !s.reachable {
		return v
	}
	if p := m.Find(place); p != NoPlaceIndex {
		if r, ok := s.tryGetIdx(p, m); ok {
			return r
		}
	}
	return v.Top()
}

// GetDiscr returns the discriminant of place, ⊤ if it is not tracked, ⊥
// if s is unreachable.
func (s *State[V]) GetDiscr(place mir.Place, m *Map) V {
	var v V
	if !s.reachable {
		return v
	}
	if p := m.FindDiscr(place); p != NoPlaceIndex {
		if r, ok := s.tryGetIdx(p, m); ok {
			return r
		}
	}
	return v.Top()
}

// GetIdx returns the value of place, ⊤ if it is not tracked, ⊥ if s is
// unreachable.
func (s *State[V]) GetIdx(place PlaceIndex, m *Map) V {
	var v V
	if !s.reachable {
		return v
	}
	if vi := m.places[place].valueIndex; vi != NoValueIndex {
		return s.getValue(vi)
	}
	return v.Top()
}

// Join joins o into s; Unreachable is the bottom element.
func (s *State[V]) Join(o *State[V]) bool {
	switch {
	case !o.reachable:
		return false
	case !s.reachable:
		s.CloneFrom(o)
		return true
	}
	changed := false
	for i, v := range o.values {
		if v.IsBottom() {
			continue
		}
		if j, ch := s.getValue(ValueIndex(i)).Join(v); ch {
			s.setValue(ValueIndex(i), j)
			changed = true
		}
	}
	return changed
}

// Clone returns an independent copy of s.
func (s *State[V]) Clone() *State[V] {
	c := &State[V]{reachable: s.reachable}
	if s.reachable {
		c.values = append([]V(nil), s.values...)
	}
	return c
}

// CloneFrom overwrites s with o.
func (s *State[V]) CloneFrom(o *State[V]) {
	s.reachable = o.reachable
	s.values = append(s.values[:0], o.values...)
}

// Equal reports whether s and o are the same state.
func (s *State[V]) Equal(o *State[V]) bool {
	if s.reachable != o.reachable {
		return false
	}
	n := max(len(s.values), len(o.values))
	for i := range n {
		if s.getValue(ValueIndex(i)) != o.getValue(ValueIndex(i)) {
			return false
		}
	}
	return true
}

// ValueOrPlace is the result of an operand or rvalue: a value, or a copy
// of a place (rustc ValueOrPlace).
type ValueOrPlace[V any] struct {
	IsPlace bool
	Value   V
	Place   PlaceIndex
}

// ValueOf returns ValueOrPlace::Value(v).
func ValueOf[V any](v V) ValueOrPlace[V] { return ValueOrPlace[V]{Value: v} }

// PlaceOf returns ValueOrPlace::Place(p).
func PlaceOf[V any](p PlaceIndex) ValueOrPlace[V] { return ValueOrPlace[V]{IsPlace: true, Place: p} }

// TopOf returns ValueOrPlace::TOP.
func TopOf[V StateValue[V]]() ValueOrPlace[V] {
	var v V
	return ValueOrPlace[V]{Value: v.Top()}
}

// PlaceCollectionMode selects how a Map chooses its places (rustc
// PlaceCollectionMode): Full collects the places of the body up front
// (and creates at most ValueLimit values when HasValueLimit), OnDemand
// leaves registration to the client.
type PlaceCollectionMode struct {
	OnDemand      bool
	HasValueLimit bool
	ValueLimit    int
}

// placeInfo is the information of one PlaceIndex (rustc PlaceInfo);
// firstChild and nextSibling form an intrusive list of children.
type placeInfo struct {
	ty          *ty.Ty
	valueIndex  ValueIndex
	projElem    TrackElem // TrackNone for a root
	firstChild  PlaceIndex
	nextSibling PlaceIndex
}

func newPlaceInfo(t *ty.Ty, elem TrackElem) placeInfo {
	return placeInfo{ty: t, valueIndex: NoValueIndex, projElem: elem, firstChild: NoPlaceIndex, nextSibling: NoPlaceIndex}
}

type placeProjKey struct {
	place PlaceIndex
	elem  TrackElem
}

// valueRange is a range of Map.innerValuesBuffer.
type valueRange struct{ start, end int32 }

// Map is a partial mapping from places to PlaceIndexes, some of which have
// a ValueIndex (rustc value_analysis::Map): a tree of places and their
// projections.
type Map struct {
	locals      []PlaceIndex
	projections map[placeProjKey]PlaceIndex
	places      []placeInfo
	valueCount  int
	mode        PlaceCollectionMode
	// innerValues[place] is the range of innerValuesBuffer holding the
	// values reachable by projecting place (Full mode only; empty slice
	// in OnDemand mode).
	innerValues       []valueRange
	innerValuesBuffer []ValueIndex
}

// NewMap builds the map of body (rustc Map::new). In Full mode it tracks
// the places of scalar layout that appear in the body, in env.
func NewMap(tcx *middle.Ctxt, env ty.TypingEnv, body *mir.Body, mode PlaceCollectionMode) *Map {
	m := &Map{
		locals:      make([]PlaceIndex, len(body.LocalDecls)),
		projections: map[placeProjKey]PlaceIndex{},
		places:      make([]placeInfo, 0, 4*len(body.LocalDecls)),
		mode:        mode,
	}
	for i := range m.locals {
		m.locals[i] = NoPlaceIndex
	}
	m.registerLocals(tcx, body)
	if !mode.OnDemand {
		m.collectPlaces(tcx, body)
		m.propagateAssignments(tcx, body)
		m.createValues(tcx, env, body)
		m.trimUselessPlaces()
	}
	return m
}

// ValueCount returns the number of values (tracked places).
func (m *Map) ValueCount() int { return m.valueCount }

// registerLocals creates a root place for every local that is not
// excluded.
func (m *Map) registerLocals(tcx *middle.Ctxt, body *mir.Body) {
	exclude := ExcludedLocals(body)
	for i := range body.LocalDecls {
		local := mir.Local(i)
		if exclude.Contains(local) {
			continue
		}
		t := body.LocalDecls[i].Ty
		if t.Kind() == ty.Coroutine && tcx.IsAsyncDropInPlaceCoroutine(t.DefId()) {
			continue
		}
		m.locals[local] = PlaceIndex(len(m.places))
		m.places = append(m.places, newPlaceInfo(t, TrackElem{}))
	}
}

// collectPlaces registers the syntactic places used by body.
func (m *Map) collectPlaces(tcx *middle.Ctxt, body *mir.Body) {
	mir.WalkBody(&placeCollector{tcx: tcx, body: body, m: m}, body)
}

type placeCollector struct {
	mir.VisitorBase
	tcx  *middle.Ctxt
	body *mir.Body
	m    *Map
}

func (c *placeCollector) VisitPlace(place *mir.Place, ctx mir.PlaceContext, _ mir.Location) {
	if !ctx.IsUse() {
		return
	}
	c.m.registerPlaceAndDiscr(c.tcx, c.body, *place)
}

// propagateAssignments gives both sides of every copy between places (and
// every field of an aggregate and its operand) the same sub-places, so
// that `_1 = (5, 13); _2 = _1; _3 = _2.0` tracks `_1.0`.
func (m *Map) propagateAssignments(tcx *middle.Ctxt, body *mir.Body) {
	type pair struct{ lhs, rhs PlaceIndex }
	var assignments []pair
	seen := map[pair]bool{}
	insert := func(lhs, rhs PlaceIndex) {
		p := pair{lhs, rhs}
		if !seen[p] {
			seen[p] = true
			assignments = append(assignments, p)
		}
	}

	for _, bd := range body.BasicBlocks.All() {
		for si := range bd.Statements {
			stmt := &bd.Statements[si]
			if stmt.Kind != mir.StmtAssign {
				continue
			}
			var rhsPlace mir.Place
			switch rv := stmt.Rvalue.(type) {
			case *mir.Use:
				if !rv.Operand.IsPlace() {
					continue
				}
				rhsPlace = rv.Operand.Place
			case *mir.CopyForDeref:
				rhsPlace = rv.Place
			case *mir.Aggregate:
				lhs := m.registerPlaceAndDiscr(tcx, body, stmt.Place)
				if lhs == NoPlaceIndex {
					continue
				}
				if rv.Kind.Kind == mir.AggAdt {
					if rv.Kind.ActiveField != mir.NoField {
						// Do not propagate unions.
						continue
					}
					if t := m.places[lhs].ty; t.IsEnum() {
						lhs = m.RegisterPlaceIndex(t, lhs, TrackVariantElem(rv.Kind.Variant))
					}
				}
				for fi := range rv.Operands {
					op := &rv.Operands[fi]
					if !op.IsPlace() {
						continue
					}
					rhs := m.registerPlaceAndDiscr(tcx, body, op.Place)
					if rhs == NoPlaceIndex {
						continue
					}
					l := m.RegisterPlaceIndex(m.places[rhs].ty, lhs, TrackFieldElem(mir.FieldIdx(fi)))
					insert(l, rhs)
				}
				continue
			default:
				continue
			}
			lhs := m.registerPlaceAndDiscr(tcx, body, stmt.Place)
			if lhs == NoPlaceIndex {
				continue
			}
			rhs := m.registerPlaceAndDiscr(tcx, body, rhsPlace)
			if rhs == NoPlaceIndex {
				continue
			}
			insert(lhs, rhs)
		}
	}

	// Fixpoint: while places are still being created, mirror the children
	// of each side of every assignment in the other side.
	numPlaces := 0
	for numPlaces < len(m.places) {
		numPlaces = len(m.places)
		// The loop re-reads len: mirroring appends new assignments.
		for i := 0; i < len(assignments); i++ {
			lhs, rhs := assignments[i].lhs, assignments[i].rhs
			for child := m.places[lhs].firstChild; child != NoPlaceIndex; {
				info := m.places[child]
				if info.projElem.Kind == TrackNone {
					base.Bugf("dataflow: value_analysis: child is not a projection")
				}
				rc := m.RegisterPlaceIndex(info.ty, rhs, info.projElem)
				insert(child, rc)
				child = info.nextSibling
			}
			for child := m.places[rhs].firstChild; child != NoPlaceIndex; {
				info := m.places[child]
				if info.projElem.Kind == TrackNone {
					base.Bugf("dataflow: value_analysis: child is not a projection")
				}
				lc := m.RegisterPlaceIndex(info.ty, lhs, info.projElem)
				insert(lc, child)
				child = info.nextSibling
			}
		}
	}
}

// createValues gives a value to every place of scalar layout, up to the
// value limit, and caches the values inside every root place.
func (m *Map) createValues(tcx *middle.Ctxt, env ty.TypingEnv, body *mir.Body) {
	cx := middle.LayoutCx{Tcx: tcx, Env: env}
	for i := range m.places {
		if m.mode.HasValueLimit && m.valueCount >= m.mode.ValueLimit {
			break
		}
		info := &m.places[i]
		if t, ok := tcx.TryNormalizeErasingRegions(env, info.ty); ok {
			info.ty = t
		}
		if info.valueIndex != NoValueIndex {
			base.Bugf("dataflow: value_analysis: place already has a value")
		}
		if l, err := cx.LayoutOf(info.ty); err == nil && l.BackendRepr.IsScalar() {
			info.valueIndex = ValueIndex(m.valueCount)
			m.valueCount++
		}
	}

	m.innerValuesBuffer = make([]ValueIndex, 0, m.valueCount)
	m.innerValues = make([]valueRange, len(m.places))
	for local := range body.LocalDecls {
		if p := m.locals[local]; p != NoPlaceIndex {
			m.cachePreorderInvoke(p)
		}
	}
}

// trimUselessPlaces forgets the locals and projections without values.
func (m *Map) trimUselessPlaces() {
	for i, p := range m.locals {
		if p != NoPlaceIndex && m.innerValues[p].start == m.innerValues[p].end {
			m.locals[i] = NoPlaceIndex
		}
	}
	for k, child := range m.projections {
		if r := m.innerValues[child]; r.start == r.end {
			delete(m.projections, k)
		}
	}
}

// RegisterPlaceIndex returns the child elem of base, creating it with type
// t if needed.
func (m *Map) RegisterPlaceIndex(t *ty.Ty, base PlaceIndex, elem TrackElem) PlaceIndex {
	k := placeProjKey{base, elem}
	if p, ok := m.projections[k]; ok {
		return p
	}
	next := PlaceIndex(len(m.places))
	info := newPlaceInfo(t, elem)
	info.nextSibling = m.places[base].firstChild
	m.places = append(m.places, info)
	m.places[base].firstChild = next
	m.projections[k] = next
	return next
}

// RegisterPlace creates the places of place and its trackable
// projections, then of tail if it is not TrackNone; it returns
// NoPlaceIndex if the local is not tracked or a projection is not
// trackable.
func (m *Map) RegisterPlace(tcx *middle.Ctxt, body *mir.Body, place mir.Place, tail TrackElem) PlaceIndex {
	idx := m.locals[place.Local]
	if idx == NoPlaceIndex {
		return NoPlaceIndex
	}
	pt := mirutil.PlaceTyFromTy(body.LocalDecls[place.Local].Ty)
	for _, proj := range place.Projection.Slice() {
		te, ok := TrackElemOf(proj)
		if !ok {
			return NoPlaceIndex
		}
		pt = pt.ProjectionTy(tcx, proj)
		idx = m.RegisterPlaceIndex(pt.Ty, idx, te)
	}
	switch tail.Kind {
	case TrackNone:
	case TrackDiscriminant:
		idx = m.RegisterPlaceIndex(tcx.DiscriminantTy(pt.Ty), idx, tail)
	case TrackDerefLen:
		idx = m.RegisterPlaceIndex(ty.Types.Usize, idx, tail)
	default:
		base.Bugf("dataflow: value_analysis: unsupported tail element %v", tail)
	}
	return idx
}

// registerPlaceAndDiscr registers place and, for a pointer to a slice, its
// length, or for an enum, its discriminant.
func (m *Map) registerPlaceAndDiscr(tcx *middle.Ctxt, body *mir.Body, place mir.Place) PlaceIndex {
	p := m.RegisterPlace(tcx, body, place, TrackElem{})
	if p == NoPlaceIndex {
		return p
	}
	t := m.places[p].ty
	if (t.Kind() == ty.Ref || t.Kind() == ty.RawPtr) && t.Elem().Kind() == ty.Slice {
		m.RegisterPlaceIndex(ty.Types.Usize, p, TrackDerefLenElem)
	} else if t.IsEnum() {
		m.RegisterPlaceIndex(tcx.DiscriminantTy(t), p, TrackDiscriminantElem)
	}
	return p
}

// RegisterValue returns the value of place, creating one if its type has
// scalar layout in env; NoValueIndex otherwise.
func (m *Map) RegisterValue(tcx *middle.Ctxt, env ty.TypingEnv, place PlaceIndex) ValueIndex {
	info := &m.places[place]
	if info.valueIndex != NoValueIndex {
		return info.valueIndex
	}
	if t, ok := tcx.TryNormalizeErasingRegions(env, info.ty); ok {
		info.ty = t
	}
	cx := middle.LayoutCx{Tcx: tcx, Env: env}
	if l, err := cx.LayoutOf(info.ty); err == nil && l.BackendRepr.IsScalar() {
		info.valueIndex = ValueIndex(m.valueCount)
		m.valueCount++
	}
	return info.valueIndex
}

// RegisterCopyTree mirrors the tree of source into target, creating the
// missing places and values of target, and calls f with every pair of
// (source, target) values.
func (m *Map) RegisterCopyTree(source, target PlaceIndex, f func(source, target ValueIndex)) {
	if sv := m.places[source].valueIndex; sv != NoValueIndex {
		tv := m.places[target].valueIndex
		if tv == NoValueIndex {
			tv = ValueIndex(m.valueCount)
			m.valueCount++
			m.places[target].valueIndex = tv
		}
		f(sv, tv)
	}
	for child := m.places[source].firstChild; child != NoPlaceIndex; {
		next := m.places[child].nextSibling
		info := m.places[child]
		tc := m.RegisterPlaceIndex(info.ty, target, info.projElem)
		m.RegisterCopyTree(child, tc, f)
		child = next
	}
}

// cachePreorderInvoke records the values inside root in
// innerValuesBuffer.
func (m *Map) cachePreorderInvoke(root PlaceIndex) {
	start := len(m.innerValuesBuffer)
	if vi := m.places[root].valueIndex; vi != NoValueIndex {
		m.innerValuesBuffer = append(m.innerValuesBuffer, vi)
	}
	for child := m.places[root].firstChild; child != NoPlaceIndex; child = m.places[child].nextSibling {
		m.cachePreorderInvoke(child)
	}
	m.innerValues[root] = valueRange{int32(start), int32(len(m.innerValuesBuffer))}
}

// Apply returns the child elem of place, or NoPlaceIndex.
func (m *Map) Apply(place PlaceIndex, elem TrackElem) PlaceIndex {
	if p, ok := m.projections[placeProjKey{place, elem}]; ok {
		return p
	}
	return NoPlaceIndex
}

// findExtra locates place extended by extra (if not TrackNone).
func (m *Map) findExtra(place mir.Place, extra TrackElem) PlaceIndex {
	idx := m.locals[place.Local]
	if idx == NoPlaceIndex {
		return idx
	}
	for _, e := range place.Projection.Slice() {
		te, ok := TrackElemOf(e)
		if !ok {
			return NoPlaceIndex
		}
		if idx = m.Apply(idx, te); idx == NoPlaceIndex {
			return idx
		}
	}
	if extra.Kind != TrackNone {
		idx = m.Apply(idx, extra)
	}
	return idx
}

// Find locates place in the tree, or returns NoPlaceIndex.
func (m *Map) Find(place mir.Place) PlaceIndex { return m.findExtra(place, TrackElem{}) }

// FindDiscr locates the discriminant of place.
func (m *Map) FindDiscr(place mir.Place) PlaceIndex {
	return m.findExtra(place, TrackDiscriminantElem)
}

// FindLen locates the slice length behind place.
func (m *Map) FindLen(place mir.Place) PlaceIndex { return m.findExtra(place, TrackDerefLenElem) }

// Value returns the value of place, or NoValueIndex.
func (m *Map) Value(place PlaceIndex) ValueIndex { return m.places[place].valueIndex }

// PlaceTy returns the type recorded for place.
func (m *Map) PlaceTy(place PlaceIndex) *ty.Ty { return m.places[place].ty }

// ForEachAliasingPlace calls f on the values of place (extended by tail
// unless TrackNone) and all places that may alias it: the places
// containing it, everything inside it, all fields of an enclosing union,
// and the other variants and the discriminant of an enclosing enum
// downcast.
func (m *Map) ForEachAliasingPlace(place mir.Place, tail TrackElem, f func(ValueIndex)) {
	if place.IsIndirectFirstProjection() {
		// Indirect places are not tracked.
		return
	}
	idx := m.locals[place.Local]
	if idx == NoPlaceIndex {
		return
	}
	proj := place.Projection.Slice()
	n := len(proj)
	if tail.Kind != TrackNone {
		n++
	}
	for i := range n {
		// All fields of a union alias each other.
		if m.places[idx].ty.IsUnion() {
			m.forEachValueInside(idx, f)
			return
		}
		// A field aliases its parent place.
		if vi := m.places[idx].valueIndex; vi != NoValueIndex {
			f(vi)
		}
		var elem TrackElem
		if i < len(proj) {
			e, ok := TrackElemOf(proj[i])
			if !ok {
				return
			}
			elem = e
		} else {
			elem = tail
		}
		sub := m.Apply(idx, elem)
		if elem.Kind == TrackVariant || elem.Kind == TrackDiscriminant {
			// Enum variant fields and enum discriminants alias each
			// other.
			m.forEachVariantSibling(idx, sub, f)
		}
		if sub == NoPlaceIndex {
			return
		}
		idx = sub
	}
	m.forEachValueInside(idx, f)
}

// forEachVariantSibling calls f on all values inside the variant and
// discriminant children of parent except preserved.
func (m *Map) forEachVariantSibling(parent, preserved PlaceIndex, f func(ValueIndex)) {
	for sib := m.places[parent].firstChild; sib != NoPlaceIndex; sib = m.places[sib].nextSibling {
		k := m.places[sib].projElem.Kind
		if (k == TrackVariant || k == TrackDiscriminant) && sib != preserved {
			m.forEachValueInside(sib, f)
		}
	}
}

// forEachValueInside calls f on each value of root and its descendants.
func (m *Map) forEachValueInside(root PlaceIndex, f func(ValueIndex)) {
	if int(root) < len(m.innerValues) {
		r := m.innerValues[root]
		for _, v := range m.innerValuesBuffer[r.start:r.end] {
			f(v)
		}
		return
	}
	if vi := m.places[root].valueIndex; vi != NoValueIndex {
		f(vi)
	}
	for child := m.places[root].firstChild; child != NoPlaceIndex; child = m.places[child].nextSibling {
		m.forEachValueInside(child, f)
	}
}

// ForEachProjectionValue calls f on every tracked place inside root with
// value projected along the way by project; a projection that fails
// (ok = false) prunes its subtree (rustc Map::for_each_projection_value).
func ForEachProjectionValue[O any](m *Map, root PlaceIndex, value O, project func(TrackElem, O) (O, bool), f func(PlaceIndex, O)) {
	if int(root) < len(m.innerValues) {
		if r := m.innerValues[root]; r.start == r.end {
			return
		}
	}
	if m.places[root].valueIndex != NoValueIndex {
		f(root, value)
	}
	for child := m.places[root].firstChild; child != NoPlaceIndex; child = m.places[child].nextSibling {
		if v, ok := project(m.places[child].projElem, value); ok {
			ForEachProjectionValue(m, child, v, project, f)
		}
	}
}

// forEachValuePair calls f on each value of target paired with the value
// of the matching projection of source, when both are tracked.
func (m *Map) forEachValuePair(target, source PlaceIndex, f func(target, source ValueIndex)) {
	tv, sv := m.places[target].valueIndex, m.places[source].valueIndex
	if tv != NoValueIndex && sv != NoValueIndex {
		f(tv, sv)
	}
	for tc := m.places[target].firstChild; tc != NoPlaceIndex; tc = m.places[tc].nextSibling {
		if sc, ok := m.projections[placeProjKey{source, m.places[tc].projElem}]; ok {
			m.forEachValuePair(tc, sc, f)
		}
	}
}
