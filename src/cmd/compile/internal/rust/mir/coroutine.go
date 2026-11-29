package mir

import (
	"math/bits"

	"cmd/compile/internal/rust/ty"
)

// CoroutineReservedVariants is the number of coroutine state variants that
// precede the suspension points: Unresumed, Returned, Poisoned (rustc
// CoroutineArgs::RESERVED_VARIANTS).
const CoroutineReservedVariants = 3

// Reserved coroutine state variants.
const (
	CoroutineUnresumed VariantIdx = 0
	CoroutineReturned  VariantIdx = 1
	CoroutinePoisoned  VariantIdx = 2
)

// CoroutineVariantName returns the debug name of coroutine state v (rustc
// CoroutineArgs::variant_name).
func CoroutineVariantName(v VariantIdx) string {
	switch v {
	case CoroutineUnresumed:
		return "Unresumed"
	case CoroutineReturned:
		return "Returned"
	case CoroutinePoisoned:
		return "Panicked"
	}
	return "Suspend" + itoa(int(v)-CoroutineReservedVariants)
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	var b [20]byte
	n := len(b)
	neg := i < 0
	if neg {
		i = -i
	}
	for i > 0 {
		n--
		b[n] = byte('0' + i%10)
		i /= 10
	}
	if neg {
		n--
		b[n] = '-'
	}
	return string(b[n:])
}

// CoroutineSavedLocal indexes [CoroutineLayout.FieldTys].
type CoroutineSavedLocal uint32

// CoroutineSavedTy is a local saved across suspension points.
type CoroutineSavedTy struct {
	Ty         *ty.Ty
	SourceInfo SourceInfo
	// IgnoreForTraits: the local does not contribute to auto-trait
	// impls of the coroutine witness.
	IgnoreForTraits bool
	// DebuginfoName is the user variable name, or "".
	DebuginfoName string
}

// CoroutineLayout describes the state of a coroutine (rustc
// CoroutineLayout). FieldTys are in terms of the coroutine def's identity
// generic args: instantiate them with the coroutine type's args.
type CoroutineLayout struct {
	FieldTys []CoroutineSavedTy
	// VariantFields lists, per state variant, the saved locals stored in
	// it (by field index).
	VariantFields [][]CoroutineSavedLocal
	// VariantSourceInfo is the yield/await that created each variant.
	VariantSourceInfo []SourceInfo
	// StorageConflicts says which saved locals are live at the same time
	// (and so cannot overlap in the layout).
	StorageConflicts *BitMatrix
}

// BitMatrix is a dense rows×cols bit matrix (rustc BitMatrix).
type BitMatrix struct {
	rows, cols int
	words      []uint64
}

// NewBitMatrix returns an all-zero matrix.
func NewBitMatrix(rows, cols int) *BitMatrix {
	return &BitMatrix{rows: rows, cols: cols, words: make([]uint64, rows*wordsPerRow(cols))}
}

func wordsPerRow(cols int) int { return (cols + 63) / 64 }

// Rows returns the number of rows.
func (m *BitMatrix) Rows() int { return m.rows }

// Cols returns the number of columns.
func (m *BitMatrix) Cols() int { return m.cols }

// Contains reports whether bit (row, col) is set.
func (m *BitMatrix) Contains(row, col int) bool {
	w := row*wordsPerRow(m.cols) + col/64
	return m.words[w]&(1<<(col%64)) != 0
}

// Insert sets bit (row, col) and reports whether it changed.
func (m *BitMatrix) Insert(row, col int) bool {
	w := row*wordsPerRow(m.cols) + col/64
	old := m.words[w]
	m.words[w] |= 1 << (col % 64)
	return old != m.words[w]
}

// UnionRows ors row read into row write and reports whether write changed.
func (m *BitMatrix) UnionRows(read, write int) bool {
	n := wordsPerRow(m.cols)
	changed := false
	for i := range n {
		r, w := m.words[read*n+i], m.words[write*n+i]
		if r|w != w {
			m.words[write*n+i] = r | w
			changed = true
		}
	}
	return changed
}

// Row returns the set columns of row in increasing order.
func (m *BitMatrix) Row(row int) []int {
	n := wordsPerRow(m.cols)
	var out []int
	for i := range n {
		w := m.words[row*n+i]
		for w != 0 {
			b := bits.TrailingZeros64(w)
			out = append(out, i*64+b)
			w &= w - 1
		}
	}
	return out
}
