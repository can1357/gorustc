package ty

import (
	"hash/maphash"

	"cmd/compile/internal/rust/base"
)

// ConstKind is the variant of a [Const] (rustc ConstKind minus Bound and
// Placeholder; rustc's Alias const is called Unevaluated here).
type ConstKind uint8

const (
	// ConstParam is a const parameter; see [Const.ParamConst].
	ConstParam ConstKind = iota
	// ConstInfer is a const inference variable; see [Const.InferConst].
	ConstInfer
	// ConstValue is a fully evaluated constant: a value tree and its type.
	ConstValue
	// ConstUnevaluated is a constant item, associated constant or anonymous
	// constant applied to arguments, not evaluated yet; see
	// [Const.Unevaluated].
	ConstUnevaluated
	// ConstError stands for a constant that could not be computed.
	ConstError
)

// ParamConst is a const parameter: its index in the item's [GenericArgs] and
// its name.
type ParamConst struct {
	Index uint32
	Name  string
}

// InferConstKind distinguishes const inference variables.
type InferConstKind uint8

const (
	// ConstVar is an inference variable.
	ConstVar InferConstKind = iota
	// FreshConst replaces an unresolved ConstVar for caching.
	FreshConst
)

// InferConst is a const inference variable.
type InferConst struct {
	Kind  InferConstKind
	Index uint32
}

// UnevaluatedConst is a reference to a constant to evaluate: the def of a
// const item, associated const, anonymous const or inline const, and its
// generic arguments.
type UnevaluatedConst struct {
	Def  base.DefId
	Args GenericArgs
}

// ScalarInt is a scalar of 0 to 16 bytes (rustc ScalarInt). Data holds the
// raw bits zero-extended; Size is in bytes.
type ScalarInt struct {
	data base.Uint128
	size uint8
}

// NewScalarInt returns the scalar of size bytes holding the low bits of v.
func NewScalarInt(v base.Uint128, size uint8) ScalarInt {
	if size > 16 {
		base.Bugf("ty: ScalarInt size %d", size)
	}
	return ScalarInt{data: v.Truncate(uint(size) * 8), size: size}
}

// ScalarIntFromBool returns the 1-byte scalar for b.
func ScalarIntFromBool(b bool) ScalarInt {
	if b {
		return ScalarInt{data: base.U128From64(1), size: 1}
	}
	return ScalarInt{size: 1}
}

// ScalarIntFromChar returns the 4-byte scalar for c.
func ScalarIntFromChar(c rune) ScalarInt {
	return ScalarInt{data: base.U128From64(uint64(uint32(c))), size: 4}
}

// ZSTScalar is the zero-sized scalar.
var ZSTScalar = ScalarInt{}

// Data returns the raw bits, zero-extended to 128 bits.
func (s ScalarInt) Data() base.Uint128 { return s.data }

// Size returns the size in bytes.
func (s ScalarInt) Size() uint8 { return s.size }

// Signed returns the value sign-extended from Size bytes.
func (s ScalarInt) Signed() base.Uint128 { return s.data.SignExtend(uint(s.size) * 8) }

// ValTree is the type-system representation of a constant value: either a
// scalar leaf or a branch of field/element constants (rustc ValTree). It is
// a comparable value; equal value trees are ==.
type ValTree struct {
	isBranch bool
	leaf     ScalarInt
	branch   *listData[*Const]
}

// LeafValTree returns a leaf value tree.
func LeafValTree(s ScalarInt) ValTree { return ValTree{leaf: s} }

// BranchValTree returns a branch value tree with the given children. For an
// ADT the children are the fields of the variant; for an enum the first
// child is the variant index (u32 leaf). For references the branch holds
// the pointee's children, for &str/&[u8] the bytes.
func BranchValTree(children ...*Const) ValTree {
	return ValTree{isBranch: true, branch: constsTable.intern(children)}
}

// ZSTValTree is the value tree of zero-sized values (an empty branch).
var ZSTValTree = ValTree{isBranch: true}

// IsLeaf reports whether v is a leaf.
func (v ValTree) IsLeaf() bool { return !v.isBranch }

// Leaf returns the scalar of a leaf.
func (v ValTree) Leaf() ScalarInt {
	if v.isBranch {
		base.Bugf("ty: Leaf of a branch valtree")
	}
	return v.leaf
}

// Branch returns the children of a branch.
func (v ValTree) Branch() []*Const {
	if !v.isBranch {
		base.Bugf("ty: Branch of a leaf valtree")
	}
	if v.branch == nil {
		return nil
	}
	return v.branch.elems
}

// IsZST reports whether v is an empty branch.
func (v ValTree) IsZST() bool { return v.isBranch && v.branch == nil }

func (v ValTree) flags() TypeFlags {
	if v.branch == nil {
		return 0
	}
	return v.branch.flags
}

// Const is an interned constant used in the type system (array lengths,
// const generic arguments, pattern bounds). Pointer equality is equality.
type Const struct {
	kind  ConstKind
	sub   uint8
	flags TypeFlags
	id    uint32
	idx   uint32
	name  string
	ty    *Ty
	val   ValTree
	def   base.DefId
	args  GenericArgs
}

type constKey struct {
	kind ConstKind
	sub  uint8
	idx  uint32
	name string
	ty   *Ty
	val  ValTree
	def  base.DefId
	args GenericArgs
}

var constTable nodeTable[constKey, *Const]

func mkConst(k constKey, id uint32) *Const {
	c := &Const{kind: k.kind, sub: k.sub, id: id, idx: k.idx, name: k.name, ty: k.ty, val: k.val, def: k.def, args: k.args}
	switch k.kind {
	case ConstParam:
		c.flags = HasCtParam
	case ConstInfer:
		if InferConstKind(k.sub) == FreshConst {
			c.flags = HasCtFresh
		} else {
			c.flags = HasCtInfer
		}
	case ConstValue:
		c.flags = k.ty.flags | k.val.flags()
	case ConstUnevaluated:
		c.flags = HasCtProjection | k.args.Flags()
	case ConstError:
		c.flags = HasError
	}
	return c
}

func internConst(k constKey) *Const {
	h := mix(uint64(k.kind)<<8|uint64(k.sub), uint64(k.idx))
	if k.name != "" {
		h = mix(h, maphash.String(strSeed, k.name))
	}
	if k.ty != nil {
		h = mix(h, uint64(k.ty.id))
	}
	h = mix(h, uint64(k.val.leaf.data.Lo))
	h = mix(h, uint64(k.val.leaf.data.Hi)^uint64(k.val.leaf.size))
	if k.val.branch != nil {
		h = mix(h, uint64(k.val.branch.id))
	}
	h = hashDefId(h, k.def)
	h = mix(h, uint64(k.args.ID()))
	return constTable.intern(finish(h), k, mkConst)
}

// NewParamConst returns the const parameter with the given index and name.
func NewParamConst(index uint32, name string) *Const {
	return internConst(constKey{kind: ConstParam, idx: index, name: name})
}

// NewInferConst returns a const inference variable.
func NewInferConst(v InferConst) *Const {
	return internConst(constKey{kind: ConstInfer, sub: uint8(v.Kind), idx: v.Index})
}

// NewValueConst returns the evaluated constant of type t with value v.
func NewValueConst(t *Ty, v ValTree) *Const {
	return internConst(constKey{kind: ConstValue, ty: t, val: v})
}

// NewUnevaluatedConst returns an unevaluated constant.
func NewUnevaluatedConst(u UnevaluatedConst) *Const {
	return internConst(constKey{kind: ConstUnevaluated, def: u.Def, args: u.Args})
}

// ErrorConst is the error constant.
var ErrorConst = internConst(constKey{kind: ConstError})

// NewUsizeConst returns the usize constant v.
func NewUsizeConst(v uint64) *Const {
	return NewValueConst(Types.Usize, LeafValTree(NewScalarInt(base.U128From64(v), 8)))
}

// NewBoolConst returns the bool constant b.
func NewBoolConst(b bool) *Const {
	return NewValueConst(Types.Bool, LeafValTree(ScalarIntFromBool(b)))
}

// NewIntConst returns the constant of integer type t (Int or Uint) whose
// value is v (signed values sign-extended), truncated to t's width.
func NewIntConst(t *Ty, v base.Uint128) *Const {
	var w uint
	switch t.kind {
	case Int:
		w = t.IntTy().BitWidth()
	case Uint:
		w = t.UintTy().BitWidth()
	default:
		base.Bugf("ty: NewIntConst of non-integer type %v", t)
	}
	return NewValueConst(t, LeafValTree(NewScalarInt(v, uint8(w/8))))
}

// Kind returns the variant of c.
func (c *Const) Kind() ConstKind { return c.kind }

// Flags returns the precomputed flags of c.
func (c *Const) Flags() TypeFlags { return c.flags }

// ID returns the unique interner id of c (see [Ty.ID]).
func (c *Const) ID() uint32 { return c.id }

// HasParam reports whether c contains a parameter.
func (c *Const) HasParam() bool { return c.flags&HasParam != 0 }

// ParamConst returns the parameter of a ConstParam.
func (c *Const) ParamConst() ParamConst {
	if c.kind != ConstParam {
		base.Bugf("ty: ParamConst of %v", c)
	}
	return ParamConst{Index: c.idx, Name: c.name}
}

// InferConst returns the variable of a ConstInfer.
func (c *Const) InferConst() InferConst {
	if c.kind != ConstInfer {
		base.Bugf("ty: InferConst of %v", c)
	}
	return InferConst{Kind: InferConstKind(c.sub), Index: c.idx}
}

// Ty returns the type of a ConstValue.
func (c *Const) Ty() *Ty {
	if c.kind != ConstValue {
		base.Bugf("ty: Ty of non-value const %v", c)
	}
	return c.ty
}

// ValTree returns the value of a ConstValue.
func (c *Const) ValTree() ValTree {
	if c.kind != ConstValue {
		base.Bugf("ty: ValTree of non-value const %v", c)
	}
	return c.val
}

// Unevaluated returns the referenced constant of a ConstUnevaluated.
func (c *Const) Unevaluated() UnevaluatedConst {
	if c.kind != ConstUnevaluated {
		base.Bugf("ty: Unevaluated of %v", c)
	}
	return UnevaluatedConst{Def: c.def, Args: c.args}
}

// TryToScalar returns the scalar of a leaf value constant.
func (c *Const) TryToScalar() (ScalarInt, bool) {
	if c.kind != ConstValue || c.val.isBranch {
		return ScalarInt{}, false
	}
	return c.val.leaf, true
}

// TryToTargetUsize returns the value of a usize value constant.
func (c *Const) TryToTargetUsize() (uint64, bool) {
	s, ok := c.TryToScalar()
	if !ok || s.size != 8 || !s.data.FitsU64() {
		return 0, false
	}
	return s.data.Lo, true
}

// TryToBool returns the value of a bool value constant.
func (c *Const) TryToBool() (bool, bool) {
	s, ok := c.TryToScalar()
	if !ok || s.size != 1 || s.data.Hi != 0 || s.data.Lo > 1 {
		return false, false
	}
	return s.data.Lo == 1, true
}

func (c *Const) String() string { return PrintConst(nil, c) }

// PatternKind is the variant of a [Pattern].
type PatternKind uint8

const (
	// PatRange is `start..=end` (inclusive).
	PatRange PatternKind = iota
	// PatOr is `(p | q | ...)`.
	PatOr
	// PatNotNull is `!null` (for raw pointers).
	PatNotNull
)

// Pattern is the interned pattern of a pattern type.
type Pattern struct {
	kind       PatternKind
	flags      TypeFlags
	id         uint32
	start, end *Const
	or         *listData[*Pattern]
}

type patKey struct {
	kind       PatternKind
	start, end *Const
	or         *listData[*Pattern]
}

var patTable nodeTable[patKey, *Pattern]

func mkPat(k patKey, id uint32) *Pattern {
	p := &Pattern{kind: k.kind, id: id, start: k.start, end: k.end, or: k.or}
	switch k.kind {
	case PatRange:
		p.flags = k.start.flags | k.end.flags
	case PatOr:
		if k.or != nil {
			p.flags = k.or.flags
		}
	}
	return p
}

func internPat(k patKey) *Pattern {
	h := uint64(k.kind)
	if k.start != nil {
		h = mix(h, uint64(k.start.id))
	}
	if k.end != nil {
		h = mix(h, uint64(k.end.id))
	}
	if k.or != nil {
		h = mix(h, uint64(k.or.id))
	}
	return patTable.intern(finish(h), k, mkPat)
}

// NewRangePattern returns the pattern `start..=end`.
func NewRangePattern(start, end *Const) *Pattern {
	return internPat(patKey{kind: PatRange, start: start, end: end})
}

// NewOrPattern returns the pattern `(ps[0] | ps[1] | ...)`.
func NewOrPattern(ps ...*Pattern) *Pattern {
	return internPat(patKey{kind: PatOr, or: patsTable.intern(ps)})
}

// NotNullPattern is the pattern `!null`.
var NotNullPattern = internPat(patKey{kind: PatNotNull})

// Kind returns the variant of p.
func (p *Pattern) Kind() PatternKind { return p.kind }

// Flags returns the flags of p.
func (p *Pattern) Flags() TypeFlags { return p.flags }

// Range returns the bounds of a PatRange.
func (p *Pattern) Range() (start, end *Const) {
	if p.kind != PatRange {
		base.Bugf("ty: Range of non-range pattern")
	}
	return p.start, p.end
}

// Or returns the alternatives of a PatOr.
func (p *Pattern) Or() []*Pattern {
	if p.kind != PatOr {
		base.Bugf("ty: Or of non-or pattern")
	}
	if p.or == nil {
		return nil
	}
	return p.or.elems
}
