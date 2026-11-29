package mir

import (
	"math"
	"strconv"
)

// Local is the index of a local variable or temporary in [Body.LocalDecls]
// (rustc Local). Local 0 is the return place, locals 1..=ArgCount are the
// arguments.
type Local uint32

// ReturnPlace is the local holding the return value (rustc RETURN_PLACE).
const ReturnPlace Local = 0

// NoLocal is the sentinel for an absent local (rustc Option<Local>::None).
const NoLocal Local = math.MaxUint32

// String formats the local as rustc's Debug does: `_N`.
func (l Local) String() string { return "_" + strconv.FormatUint(uint64(l), 10) }

// BasicBlock is the index of a block in [Body.BasicBlocks] (rustc
// BasicBlock).
type BasicBlock uint32

// StartBlock is the entry block (rustc START_BLOCK).
const StartBlock BasicBlock = 0

// NoBlock is the sentinel for an absent block (rustc Option<BasicBlock>::None),
// used for optional successors such as a diverging call's target.
const NoBlock BasicBlock = math.MaxUint32

// String formats the block as rustc's Debug does: `bbN`.
func (b BasicBlock) String() string { return "bb" + strconv.FormatUint(uint64(b), 10) }

// SourceScope is the index of a scope in [Body.SourceScopes].
type SourceScope uint32

// OutermostSourceScope is the root scope of a body.
const OutermostSourceScope SourceScope = 0

// NoSourceScope is the sentinel for an absent scope.
const NoSourceScope SourceScope = math.MaxUint32

// String formats the scope as rustc's Debug does: `scopeN`.
func (s SourceScope) String() string { return "scope" + strconv.FormatUint(uint64(s), 10) }

// Promoted is the index of a promoted constant of a body (rustc Promoted).
type Promoted uint32

// String formats the promoted index as rustc does: `promoted[N]`.
func (p Promoted) String() string { return "promoted[" + strconv.FormatUint(uint64(p), 10) + "]" }

// OptPromoted is an optional [Promoted] (rustc Option<Promoted>). The zero
// value is "none", so zero-valued keys such as GlobalId{Instance: i} name the
// item itself.
type OptPromoted uint32

// NoPromoted is the absent promoted index.
const NoPromoted OptPromoted = 0

// SomePromoted returns the optional holding p.
func SomePromoted(p Promoted) OptPromoted { return OptPromoted(p + 1) }

// Get returns the promoted index, if any.
func (o OptPromoted) Get() (Promoted, bool) {
	if o == 0 {
		return 0, false
	}
	return Promoted(o - 1), true
}

// IsSome reports whether o holds a promoted index.
func (o OptPromoted) IsSome() bool { return o != 0 }

// FieldIdx is the index of a field in a struct/variant/tuple/closure (rustc
// rustc_abi::FieldIdx).
type FieldIdx uint32

// NoField is the sentinel for an absent field index (rustc Option<FieldIdx>).
const NoField FieldIdx = math.MaxUint32

// VariantIdx is the index of an enum or coroutine variant (rustc
// rustc_abi::VariantIdx).
type VariantIdx uint32

// Location is a statement position: the statement StatementIndex of Block,
// or its terminator when StatementIndex equals the number of statements
// (rustc Location).
type Location struct {
	Block          BasicBlock
	StatementIndex int
}

// StartLocation is the first statement of the start block.
var StartLocation = Location{Block: StartBlock}

// Successor returns the next statement location in the same block.
func (l Location) Successor() Location { return Location{l.Block, l.StatementIndex + 1} }

// String formats the location as rustc's Debug does: `bbN[i]`.
func (l Location) String() string {
	return l.Block.String() + "[" + strconv.Itoa(l.StatementIndex) + "]"
}
