package infer

import (
	"slices"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/ty"
)

// OpaqueTypeKey names a use of an opaque type: its def and arguments (rustc
// OpaqueTypeKey).
type OpaqueTypeKey struct {
	Def  base.DefId
	Args ty.GenericArgs
}

// ProvisionalHiddenType is the hidden type inferred for an opaque type use
// and where it was inferred (rustc ProvisionalHiddenType).
type ProvisionalHiddenType struct {
	Span base.Span
	Ty   *ty.Ty
}

// OpaqueTypeEntry is one entry of the opaque type storage.
type OpaqueTypeEntry struct {
	Key    OpaqueTypeKey
	Hidden ProvisionalHiddenType
}

// OpaqueTypeStorageEntries counts the entries of the opaque type storage at
// some point (rustc OpaqueTypeStorageEntries).
type OpaqueTypeStorageEntries struct {
	OpaqueTypes, DuplicateEntries int
}

type opaqueUndoKind uint8

const (
	opaqueUndoRegister opaqueUndoKind = iota
	opaqueUndoDuplicate
)

type opaqueUndo struct {
	kind    opaqueUndoKind
	key     OpaqueTypeKey
	prev    ProvisionalHiddenType
	hadPrev bool
}

// opaqueTypeStorage is an insertion-ordered map from opaque keys to hidden
// types plus duplicate entries (rustc OpaqueTypeStorage).
type opaqueTypeStorage struct {
	entries    []OpaqueTypeEntry
	index      map[OpaqueTypeKey]int
	duplicates []OpaqueTypeEntry
	log        []opaqueUndo
	shared     bool // entries, index and duplicates are shared with a fork
	changes    uint64
}

// own copies the storage if it is shared with a fork.
func (s *opaqueTypeStorage) own() {
	if !s.shared {
		return
	}
	s.entries = slices.Clone(s.entries)
	s.duplicates = slices.Clone(s.duplicates)
	if len(s.index) > 0 {
		m := make(map[OpaqueTypeKey]int, len(s.index))
		for k, v := range s.index {
			m[k] = v
		}
		s.index = m
	} else {
		s.index = nil
	}
	s.shared = false
}

func (s *opaqueTypeStorage) shareFrom(src *opaqueTypeStorage) {
	s.entries, s.index, s.duplicates, s.log = src.entries, src.index, src.duplicates, nil
	s.shared, src.shared = true, true
}

func (s *opaqueTypeStorage) reset(keep func(int) bool) {
	if s.shared || !keep(cap(s.entries)) {
		s.entries, s.index, s.duplicates = nil, nil, nil
	} else {
		clear(s.entries)
		s.entries = s.entries[:0]
		clear(s.index)
		clear(s.duplicates)
		s.duplicates = s.duplicates[:0]
	}
	clear(s.log)
	s.log = s.log[:0]
	s.shared = false
}

// swapRemove removes key, moving the last entry into its slot (rustc
// IndexMap::swap_remove).
func (s *opaqueTypeStorage) swapRemove(key OpaqueTypeKey) {
	i, ok := s.index[key]
	if !ok {
		base.Bugf("infer: reverted opaque type inference that was never registered: %v", key.Def)
	}
	last := len(s.entries) - 1
	if i != last {
		s.entries[i] = s.entries[last]
		s.index[s.entries[i].Key] = i
	}
	s.entries = s.entries[:last]
	delete(s.index, key)
}

func (s *opaqueTypeStorage) rollbackTo(n int) {
	for i := len(s.log) - 1; i >= n; i-- {
		u := s.log[i]
		switch u.kind {
		case opaqueUndoRegister:
			if u.hadPrev {
				s.entries[s.index[u.key]].Hidden = u.prev
			} else {
				s.swapRemove(u.key)
			}
		case opaqueUndoDuplicate:
			if len(s.duplicates) == 0 {
				base.Bugf("infer: popping a missing duplicate opaque entry")
			}
			s.duplicates = s.duplicates[:len(s.duplicates)-1]
		}
	}
	clear(s.log[n:])
	s.log = s.log[:n]
}

// register stores hidden for key and returns the previous hidden type, if
// any (rustc OpaqueTypeTable::register).
func (infcx *InferCtxt) registerOpaque(key OpaqueTypeKey, hidden ProvisionalHiddenType) (*ty.Ty, bool) {
	s := &infcx.opaques
	s.own()
	s.changes++
	if i, ok := s.index[key]; ok {
		prev := s.entries[i].Hidden
		s.entries[i].Hidden = hidden
		if infcx.openSnapshots > 0 {
			s.log = append(s.log, opaqueUndo{kind: opaqueUndoRegister, key: key, prev: prev, hadPrev: true})
		}
		return prev.Ty, true
	}
	if s.index == nil {
		s.index = make(map[OpaqueTypeKey]int)
	}
	s.index[key] = len(s.entries)
	s.entries = append(s.entries, OpaqueTypeEntry{Key: key, Hidden: hidden})
	if infcx.openSnapshots > 0 {
		s.log = append(s.log, opaqueUndo{kind: opaqueUndoRegister, key: key})
	}
	return nil, false
}

// AddDuplicateOpaqueType records an additional hidden type for key without
// touching the lookup table (rustc OpaqueTypeTable::add_duplicate).
func (infcx *InferCtxt) AddDuplicateOpaqueType(key OpaqueTypeKey, hidden ProvisionalHiddenType) {
	s := &infcx.opaques
	s.own()
	s.changes++
	s.duplicates = append(s.duplicates, OpaqueTypeEntry{Key: key, Hidden: hidden})
	if infcx.openSnapshots > 0 {
		s.log = append(s.log, opaqueUndo{kind: opaqueUndoDuplicate})
	}
}

// HasOpaqueTypesInStorage reports whether any hidden type is stored.
func (infcx *InferCtxt) HasOpaqueTypesInStorage() bool {
	return len(infcx.opaques.entries) > 0 || len(infcx.opaques.duplicates) > 0
}

// TakeOpaqueTypes removes and returns every stored hidden type, lookup
// entries first, then duplicates (rustc take_opaque_types).
func (infcx *InferCtxt) TakeOpaqueTypes() []OpaqueTypeEntry {
	s := &infcx.opaques
	s.changes++
	out := make([]OpaqueTypeEntry, 0, len(s.entries)+len(s.duplicates))
	out = append(append(out, s.entries...), s.duplicates...)
	if s.shared {
		s.entries, s.index, s.duplicates, s.shared = nil, nil, nil, false
	} else {
		clear(s.entries)
		s.entries = s.entries[:0]
		clear(s.duplicates)
		s.duplicates = s.duplicates[:0]
		clear(s.index)
	}
	return out
}

// CloneOpaqueTypes returns every stored hidden type (rustc
// clone_opaque_types).
func (infcx *InferCtxt) CloneOpaqueTypes() []OpaqueTypeEntry {
	s := &infcx.opaques
	s.changes++
	out := make([]OpaqueTypeEntry, 0, len(s.entries)+len(s.duplicates))
	return append(append(out, s.entries...), s.duplicates...)
}

// OpaqueTypeStorageNumEntries returns the current entry counts (rustc
// num_entries).
func (infcx *InferCtxt) OpaqueTypeStorageNumEntries() OpaqueTypeStorageEntries {
	return OpaqueTypeStorageEntries{len(infcx.opaques.entries), len(infcx.opaques.duplicates)}
}

// OpaqueTypesAddedSince returns the entries added after prev was taken
// (rustc opaque_types_added_since).
func (infcx *InferCtxt) OpaqueTypesAddedSince(prev OpaqueTypeStorageEntries) []OpaqueTypeEntry {
	s := &infcx.opaques
	var out []OpaqueTypeEntry
	if prev.OpaqueTypes < len(s.entries) {
		out = append(out, s.entries[prev.OpaqueTypes:]...)
	}
	if prev.DuplicateEntries < len(s.duplicates) {
		out = append(out, s.duplicates[prev.DuplicateEntries:]...)
	}
	return out
}

// LookupOpaqueHiddenType returns the hidden type stored for key in the
// lookup table.
func (infcx *InferCtxt) LookupOpaqueHiddenType(key OpaqueTypeKey) (ProvisionalHiddenType, bool) {
	if i, ok := infcx.opaques.index[key]; ok {
		return infcx.opaques.entries[i].Hidden, true
	}
	return ProvisionalHiddenType{}, false
}

// RegisterHiddenTypeInStorage stores a hidden type without relating it to a
// previous one or adding item bounds; it returns the previous hidden type
// (rustc register_hidden_type_in_storage). Also known as
// inject_new_hidden_type_unchecked in older rustc.
func (infcx *InferCtxt) RegisterHiddenTypeInStorage(key OpaqueTypeKey, hidden ProvisionalHiddenType) (*ty.Ty, bool) {
	return infcx.registerOpaque(key, hidden)
}

// InjectNewHiddenTypeUnchecked stores a hidden type for a key that has
// none yet (rustc inject_new_hidden_type_unchecked).
func (infcx *InferCtxt) InjectNewHiddenTypeUnchecked(key OpaqueTypeKey, hidden ProvisionalHiddenType) {
	if prev, ok := infcx.registerOpaque(key, hidden); ok {
		base.Bugf("infer: injected hidden type for %v which already had %v", key.Def, prev)
	}
}

// CanDefineOpaqueTy reports whether this context may infer the hidden type
// of opaque def (rustc can_define_opaque_ty): only in the Typeck mode, for
// the opaques the body defines.
func (infcx *InferCtxt) CanDefineOpaqueTy(def base.DefId) bool {
	if infcx.typingMode.Kind != ty.TypingTypeck {
		return false
	}
	return slices.Contains(infcx.definingOpaques, def)
}

// ReplaceOpaqueTypesWithInferenceVars replaces every definable opaque type
// in v by a fresh variable registered as its hidden type (rustc
// replace_opaque_types_with_inference_vars).
func ReplaceOpaqueTypesWithInferenceVars[T ty.Foldable[T]](infcx *InferCtxt, v T, body base.DefId, span base.Span, env ty.ParamEnv) InferOk[T] {
	if v.Flags()&ty.HasTyOpaque == 0 {
		return InferOk[T]{Value: v}
	}
	var obls PredicateObligations
	f := &ty.BottomUpFolder{TyOp: func(t *ty.Ty) *ty.Ty {
		if t.Kind() != ty.Alias || t.AliasKind() != ty.Opaque || !infcx.CanDefineOpaqueTy(t.DefId()) {
			return t
		}
		sp := span
		if ds := infcx.tcx.DefSpan(t.DefId()); span.Lo <= ds.Lo && ds.Hi <= span.Hi && span.Ctxt == ds.Ctxt {
			sp = ds
		}
		tv := infcx.NextTyVar(sp)
		goals, err := infcx.HandleOpaqueType(t, tv, sp, env)
		if err != nil {
			base.Bugf("infer: registering a hidden type variable failed: %v", err)
		}
		cause := NewCause(sp, body, &ObligationCauseCode{Kind: CauseOpaqueReturnType})
		for _, g := range goals {
			obls = append(obls, NewObligation(cause, g.ParamEnv, g.Predicate))
		}
		return tv
	}}
	return InferOk[T]{Value: v.FoldWith(f), Obligations: obls}
}

// Goal is a predicate in a param env (rustc solve::Goal).
type Goal struct {
	ParamEnv  ty.ParamEnv
	Predicate *ty.Predicate
}

// HandleOpaqueType relates an opaque type a or b to the other side by
// registering it as the opaque's hidden type, if the opaque can be defined
// here (rustc handle_opaque_type). It returns the goals that must hold.
func (infcx *InferCtxt) HandleOpaqueType(a, b *ty.Ty, span base.Span, env ty.ParamEnv) ([]Goal, error) {
	process := func(a, b *ty.Ty) ([]Goal, error, bool) {
		if a.Kind() != ty.Alias || a.AliasKind() != ty.Opaque {
			return nil, nil, false
		}
		key := OpaqueTypeKey{Def: a.DefId(), Args: a.Args()}
		if infcx.Intercrate() {
			g, err := infcx.registerHiddenType(key, span, env, b)
			return g, err, true
		}
		if !infcx.CanDefineOpaqueTy(key.Def) {
			return nil, nil, false
		}
		g, err := infcx.registerHiddenType(key, span, env, b)
		return g, err, true
	}
	if g, err, ok := process(a, b); ok {
		return g, err
	}
	if g, err, ok := process(b, a); ok {
		return g, err
	}
	return nil, errSorts(ResolveVarsIfPossible(infcx, a), ResolveVarsIfPossible(infcx, b))
}

func (infcx *InferCtxt) registerHiddenType(key OpaqueTypeKey, span base.Span, env ty.ParamEnv, hidden *ty.Ty) ([]Goal, error) {
	var goals []Goal
	if err := infcx.InsertHiddenType(key, span, env, hidden, &goals); err != nil {
		return nil, err
	}
	infcx.AddItemBoundsForHiddenType(key.Def, key.Args, env, hidden, &goals)
	return goals, nil
}

// InsertHiddenType stores hidden as the hidden type of key, equating it
// with a previous hidden type (rustc insert_hidden_type). In coherence it
// only forces ambiguity. Item bounds are not added.
func (infcx *InferCtxt) InsertHiddenType(key OpaqueTypeKey, span base.Span, env ty.ParamEnv, hidden *ty.Ty, goals *[]Goal) error {
	switch infcx.typingMode.Kind {
	case ty.TypingCoherence:
		*goals = append(*goals, Goal{env, ty.AmbiguousPredicate})
	case ty.TypingTypeck:
		prev, ok := infcx.registerOpaque(key, ProvisionalHiddenType{Span: span, Ty: hidden})
		if ok {
			obls, err := infcx.At(DummyCauseWithSpan(span), env).Eq(DefineOpaqueTypesYes, prev, hidden)
			if err != nil {
				return err
			}
			for _, o := range obls {
				*goals = append(*goals, Goal{o.ParamEnv, o.Predicate})
			}
		}
	default:
		base.Bugf("infer: insert hidden type in typing mode %v", infcx.typingMode.Kind)
	}
	return nil
}

// AddItemBoundsForHiddenType adds the goals that the hidden type is
// well-formed and satisfies the opaque's item bounds, with projections in
// the bounds replaced by fresh variables constrained by projection goals
// (rustc add_item_bounds_for_hidden_type).
func (infcx *InferCtxt) AddItemBoundsForHiddenType(def base.DefId, args ty.GenericArgs, env ty.ParamEnv, hidden *ty.Ty, goals *[]Goal) {
	tcx := infcx.tcx
	*goals = append(*goals, Goal{env, ty.NewWellFormed(ty.TypeTerm(hidden))})
	f := &ty.BottomUpFolder{TyOp: func(t *ty.Ty) *ty.Ty {
		if t.Kind() != ty.Alias {
			return t
		}
		switch t.AliasKind() {
		case ty.Projection:
			if tcx.AssociatedItem(t.DefId()).IsImplTraitInTrait() {
				return t
			}
			tv := infcx.NextTyVar(tcx.DefSpan(t.DefId()))
			p := ty.NewProjectionPredicate(ty.ProjectionPredicate{Alias: t.Alias().ToTerm(), Term: ty.TypeTerm(tv)})
			*goals = append(*goals, Goal{env, p})
			return tv
		case ty.Opaque:
			if t.DefId() == def && t.Args() == args {
				return hidden
			}
		}
		return t
	}}
	for _, sp := range tcx.ExplicitItemBounds(def) {
		p := ty.Instantiate(sp.Pred, args).FoldWith(f)
		*goals = append(*goals, Goal{env, p})
	}
}

// CloneOpaqueTypesLookupTable returns the lookup-table entries only (rustc
// clone_opaque_types_lookup_table).
func (infcx *InferCtxt) CloneOpaqueTypesLookupTable() []OpaqueTypeEntry {
	return slices.Clone(infcx.opaques.entries)
}

// CloneDuplicateOpaqueTypes returns the duplicate entries only (rustc
// clone_duplicate_opaque_types).
func (infcx *InferCtxt) CloneDuplicateOpaqueTypes() []OpaqueTypeEntry {
	return slices.Clone(infcx.opaques.duplicates)
}
