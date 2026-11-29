package dataflow

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/mir"
)

// PointIndex is a single integer naming a Location of a body (rustc
// points::PointIndex): statements and terminators numbered block by block.
type PointIndex uint32

// DenseLocationMap maps between Locations and PointIndexes in O(1) both
// ways (rustc points::DenseLocationMap).
type DenseLocationMap struct {
	// statementsBeforeBlock is, per block, the number of points in all
	// earlier blocks.
	statementsBeforeBlock []int
	// basicBlocks maps every point back to its block.
	basicBlocks []mir.BasicBlock
	numPoints   int
}

// NewDenseLocationMap numbers the locations of body.
func NewDenseLocationMap(body *mir.Body) *DenseLocationMap {
	blocks := body.BasicBlocks.All()
	before := make([]int, len(blocks))
	numPoints := 0
	for i := range blocks {
		before[i] = numPoints
		numPoints += len(blocks[i].Statements) + 1
	}
	bbs := make([]mir.BasicBlock, 0, numPoints)
	for i := range blocks {
		for range len(blocks[i].Statements) + 1 {
			bbs = append(bbs, mir.BasicBlock(i))
		}
	}
	return &DenseLocationMap{statementsBeforeBlock: before, basicBlocks: bbs, numPoints: numPoints}
}

// NumPoints returns the total number of points.
func (m *DenseLocationMap) NumPoints() int { return m.numPoints }

// PointFromLocation converts a Location into a PointIndex.
func (m *DenseLocationMap) PointFromLocation(loc mir.Location) PointIndex {
	return PointIndex(m.statementsBeforeBlock[loc.Block] + loc.StatementIndex)
}

// EntryPoint returns the point of the first statement of block (its
// terminator if it has no statements).
func (m *DenseLocationMap) EntryPoint(block mir.BasicBlock) PointIndex {
	return PointIndex(m.statementsBeforeBlock[block])
}

// Terminator returns the point of the terminator of block.
func (m *DenseLocationMap) Terminator(block mir.BasicBlock) PointIndex {
	next := m.numPoints
	if int(block)+1 < len(m.statementsBeforeBlock) {
		next = m.statementsBeforeBlock[block+1]
	}
	return PointIndex(next - 1)
}

// ToBlockStart returns the entry point of the block containing index.
func (m *DenseLocationMap) ToBlockStart(index PointIndex) PointIndex {
	return PointIndex(m.statementsBeforeBlock[m.basicBlocks[index]])
}

// ToLocation converts a PointIndex back to a Location.
func (m *DenseLocationMap) ToLocation(index PointIndex) mir.Location {
	if int(index) >= m.numPoints {
		base.Bugf("dataflow: point %d out of range (%d points)", index, m.numPoints)
	}
	block := m.basicBlocks[index]
	return mir.Location{Block: block, StatementIndex: int(index) - m.statementsBeforeBlock[block]}
}

// PointInRange reports whether index names a point of the body (bit sets
// over points may round their domain up).
func (m *DenseLocationMap) PointInRange(index PointIndex) bool { return int(index) < m.numPoints }
