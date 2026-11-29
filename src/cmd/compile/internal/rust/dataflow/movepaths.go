package dataflow

import (
	"iter"
	"math"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/mir"
)

// MovePathIndex identifies a MovePath.
type MovePathIndex uint32

// NoMovePath is the absent move path (rustc Option<MovePathIndex>::None).
const NoMovePath MovePathIndex = math.MaxUint32

// MoveOutIndex identifies a MoveOut.
type MoveOutIndex uint32

// InitIndex identifies an Init.
type InitIndex uint32

// MovePath is a place tracked by drop elaboration (rustc MovePath). Move
// paths form a tree rooted at locals: x.m and x.n are siblings under x.
// Absent links are NoMovePath.
type MovePath struct {
	NextSibling MovePathIndex
	FirstChild  MovePathIndex
	Parent      MovePathIndex
	Place       mir.Place
}

// Parents iterates over the ancestors of mp, nearest first.
func (mp *MovePath) Parents(paths []MovePath) iter.Seq2[MovePathIndex, *MovePath] {
	return func(yield func(MovePathIndex, *MovePath) bool) {
		for p := mp.Parent; p != NoMovePath; p = paths[p].Parent {
			if !yield(p, &paths[p]) {
				return
			}
		}
	}
}

// Children iterates over the immediate children of mp.
func (mp *MovePath) Children(paths []MovePath) iter.Seq2[MovePathIndex, *MovePath] {
	return func(yield func(MovePathIndex, *MovePath) bool) {
		for c := mp.FirstChild; c != NoMovePath; c = paths[c].NextSibling {
			if !yield(c, &paths[c]) {
				return
			}
		}
	}
}

// FindDescendant returns the first descendant of mp (not mp itself) for
// which f returns true, searching depth-first through children and their
// siblings (rustc find_descendant).
func (mp *MovePath) FindDescendant(paths []MovePath, f func(MovePathIndex) bool) (MovePathIndex, bool) {
	if mp.FirstChild == NoMovePath {
		return NoMovePath, false
	}
	todo := []MovePathIndex{mp.FirstChild}
	for len(todo) > 0 {
		mpi := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		if f(mpi) {
			return mpi, true
		}
		p := &paths[mpi]
		if p.FirstChild != NoMovePath {
			todo = append(todo, p.FirstChild)
		}
		if p.NextSibling != NoMovePath {
			todo = append(todo, p.NextSibling)
		}
	}
	return NoMovePath, false
}

// MoveOut is a point where a place is moved out of, making it
// uninitialized (rustc MoveOut).
type MoveOut struct {
	Path   MovePathIndex
	Source mir.Location
}

// InitKind says how an Init initializes its place (rustc InitKind).
type InitKind uint8

const (
	// InitDeep initializes the place and all its children, even on panic.
	InitDeep InitKind = iota
	// InitShallow initializes only the place itself.
	InitShallow
	// InitNonPanicPathOnly initializes the place only on the non-panic
	// path (call destinations).
	InitNonPanicPathOnly
)

// InitLocation is where an Init happens: an argument (IsArgument, Local)
// or a statement/terminator (Location) (rustc InitLocation).
type InitLocation struct {
	IsArgument bool
	Local      mir.Local
	Location   mir.Location
}

// Init is a point where a place is initialized (rustc Init).
type Init struct {
	Path     MovePathIndex
	Location InitLocation
	Kind     InitKind
}

// Span returns the source span of the init.
func (in *Init) Span(body *mir.Body) base.Span {
	if in.Location.IsArgument {
		return body.LocalDecls[in.Location.Local].SourceInfo.Span
	}
	return body.SourceInfoAt(in.Location.Location).Span
}

// LocationMap maps every location of a body (statements and terminators)
// to a T, stored densely (rustc LocationMap).
type LocationMap[T any] struct {
	data        []T
	blockStarts []int
}

// NewLocationMap returns a map of zero values for body.
func NewLocationMap[T any](body *mir.Body) LocationMap[T] {
	blocks := body.BasicBlocks.All()
	starts := make([]int, len(blocks))
	total := 0
	for i := range blocks {
		starts[i] = total
		total += len(blocks[i].Statements) + 1
	}
	return LocationMap[T]{data: make([]T, total), blockStarts: starts}
}

func (m *LocationMap[T]) offset(loc mir.Location) int {
	off := m.blockStarts[loc.Block] + loc.StatementIndex
	end := len(m.data)
	if int(loc.Block)+1 < len(m.blockStarts) {
		end = m.blockStarts[loc.Block+1]
	}
	if loc.StatementIndex < 0 || off >= end {
		base.Bugf("dataflow: %v is out of range for its block", loc)
	}
	return off
}

// Get returns the value at loc.
func (m *LocationMap[T]) Get(loc mir.Location) T { return m.data[m.offset(loc)] }

// At returns a pointer to the value at loc.
func (m *LocationMap[T]) At(loc mir.Location) *T { return &m.data[m.offset(loc)] }

// moveSubPathKind is the variant of a moveSubPath.
type moveSubPathKind uint8

const (
	subDeref moveSubPathKind = iota
	subField
	subConstantIndex
	subDowncast
	subUnwrapUnsafeBinder
)

// moveSubPath is a projection from a move path to a child path (rustc
// MoveSubPath).
type moveSubPath struct {
	kind moveSubPathKind
	idx  uint64
}

type moveSubPathResultKind uint8

const (
	subResultOne moveSubPathResultKind = iota
	subResultSubslice
	subResultSkip
	subResultStop
)

// moveSubPathOf classifies a projection for move paths (rustc
// MoveSubPath::of): One child path, a Subslice to split into
// ConstantIndex paths (from, to), Skip (same path as the base), or Stop
// (cannot be moved through).
func moveSubPathOf(e mir.PlaceElem) (moveSubPathResultKind, moveSubPath, uint64, uint64) {
	switch e.Kind {
	case mir.ProjDeref:
		return subResultOne, moveSubPath{kind: subDeref}, 0, 0
	case mir.ProjPhantomDeref:
		base.Bugf("dataflow: unexpected PhantomDeref in move path")
	case mir.ProjField:
		return subResultOne, moveSubPath{subField, uint64(e.Index)}, 0, 0
	case mir.ProjConstantIndex:
		if !e.FromEnd {
			return subResultOne, moveSubPath{subConstantIndex, e.Offset}, 0, 0
		}
		return subResultStop, moveSubPath{}, 0, 0
	case mir.ProjDowncast:
		return subResultOne, moveSubPath{subDowncast, uint64(e.Index)}, 0, 0
	case mir.ProjUnwrapUnsafeBinder:
		return subResultOne, moveSubPath{kind: subUnwrapUnsafeBinder}, 0, 0
	case mir.ProjOpaqueCast:
		return subResultSkip, moveSubPath{}, 0, 0
	case mir.ProjIndex:
		return subResultStop, moveSubPath{}, 0, 0
	case mir.ProjSubslice:
		if e.FromEnd {
			return subResultStop, moveSubPath{}, 0, 0
		}
		return subResultSubslice, moveSubPath{}, e.Offset, e.MinLength
	}
	base.Bugf("dataflow: unknown projection kind %d", e.Kind)
	return 0, moveSubPath{}, 0, 0
}

type projKey struct {
	base MovePathIndex
	sub  moveSubPath
}

// LookupResult is the result of MovePathLookup.Find (rustc LookupResult):
// Exact path, or the nearest ancestor path (Parent; NoMovePath if
// neither the place nor any ancestor has a path).
type LookupResult struct {
	Exact bool
	Path  MovePathIndex
}

// MovePathLookup maps places to move paths (rustc MovePathLookup).
type MovePathLookup struct {
	locals      []MovePathIndex
	projections map[projKey]MovePathIndex
	unDerefer   unDerefer
}

// Find returns the move path of place, or its nearest ancestor with one
// (rustc find). It never creates paths.
func (l *MovePathLookup) Find(place mir.PlaceRef) LookupResult {
	result := l.locals[place.Local]
	if result == NoMovePath {
		return LookupResult{Path: NoMovePath}
	}
	it := l.unDerefer.iterProjections(place)
	for {
		_, elem, ok := it.next()
		if !ok {
			break
		}
		kind, sub, _, _ := moveSubPathOf(elem)
		var next MovePathIndex
		found := false
		switch kind {
		case subResultOne:
			next, found = l.projections[projKey{result, sub}]
		case subResultSkip:
			continue
		}
		if !found {
			return LookupResult{Path: result}
		}
		result = next
	}
	return LookupResult{Exact: true, Path: result}
}

// FindLocal returns the move path of local, or NoMovePath.
func (l *MovePathLookup) FindLocal(local mir.Local) MovePathIndex { return l.locals[local] }

// Locals iterates over the locals that have move paths.
func (l *MovePathLookup) Locals() iter.Seq2[mir.Local, MovePathIndex] {
	return func(yield func(mir.Local, MovePathIndex) bool) {
		for i, mpi := range l.locals {
			if mpi != NoMovePath && !yield(mir.Local(i), mpi) {
				return
			}
		}
	}
}

// MoveData is the result of GatherMoves: the move paths of a body and
// where they are moved out of and initialized (rustc MoveData).
type MoveData struct {
	MovePaths []MovePath
	MoveOuts  []MoveOut
	// LocMap maps each location to the moves it performs (rustc
	// move_out_loc_map).
	LocMap LocationMap[[]MoveOutIndex]
	// PathMap maps each path to its moves (rustc move_out_path_map).
	PathMap   [][]MoveOutIndex
	RevLookup MovePathLookup
	Inits     []Init
	// InitLocMap maps each location to the inits it performs.
	InitLocMap LocationMap[[]InitIndex]
	// InitPathMap maps each path to its inits.
	InitPathMap [][]InitIndex
}

// MovePathIndexOf returns the path a move moves out of.
func (md *MoveData) MovePathIndexOf(mo MoveOutIndex) MovePathIndex { return md.MoveOuts[mo].Path }

// BaseLocal returns the local at the root of path mpi.
func (md *MoveData) BaseLocal(mpi MovePathIndex) mir.Local {
	for {
		p := &md.MovePaths[mpi]
		if l, ok := p.Place.AsLocal(); ok {
			return l
		}
		if p.Parent == NoMovePath {
			base.Bugf("dataflow: root move path is not a local")
		}
		mpi = p.Parent
	}
}

// FindInMovePathOrItsDescendants returns root if pred holds for it, else
// the first descendant for which it holds.
func (md *MoveData) FindInMovePathOrItsDescendants(root MovePathIndex, pred func(MovePathIndex) bool) (MovePathIndex, bool) {
	if pred(root) {
		return root, true
	}
	return md.MovePaths[root].FindDescendant(md.MovePaths, pred)
}
