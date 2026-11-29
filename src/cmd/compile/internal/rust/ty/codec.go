package ty

// The ty codec: a compact, deterministic, session-independent encoding of
// the type-system values that crate metadata, the MIR codec and the
// per-item caches store (perf-design §3.10 C6), over package codec.
//
// # Format
//
// Values are written depth-first. Interned values that are shared heavily
// (types, generic argument lists, predicates) are written through
// references, whose meaning depends on the encoding's sharing mode:
//
//   - local (a self-contained blob, [NewEnc]/[NewDec]): the first use of a
//     value writes it inline, later uses write a back-reference to its
//     ordinal; ordinals are assigned per class in post-order (children
//     before parents), so the decoder assigns the same numbers;
//   - table (a crate-level shared table, [TableBuilder]/[Table]): every
//     reference is an index into the table, whose entries are decoded
//     lazily one at a time and cached per index.
//
// References (uvarints, W = number of well-known types):
//
//	type    v < W-1: well-known type v (bool, char, str, !, {type error},
//	        (), the integer and float types, Self); v == W-1: no type
//	        (only where optional: [Enc.OptTy])
//	        local: v == W inline node, v > W back-reference v-W-1
//	        table: index v-W
//	args    0 the empty list; local: 1 inline node, v ≥ 2 back-reference v-2;
//	        table: index v-1
//	pred    local: 0 inline node, v ≥ 1 back-reference v-1; table: index v
//
// Nodes:
//
//	type    byte kind | sub<<5 (sub: int/uint/float width, mutability, alias
//	        kind, infer kind), then per kind: DefId + args (ADT, fn def,
//	        closure-likes, alias), DefId (foreign), elem + const (array),
//	        elem + pattern (pattern type), elem (slice, raw pointer),
//	        region + elem (reference), fn sig (fn pointer), existential
//	        predicates + region (dyn), type list (tuple), index + symbol
//	        (param), index (infer)
//	args    uvarint n<<1|mixed, n arguments: when mixed, each argument is
//	        preceded by a kind byte (0 type, 1 const, 2 region: reserved);
//	        otherwise all are types
//	const   byte kind | sub<<3 (0xff: no const, only where optional),
//	        then index + symbol (param), index (infer),
//	        type + valtree (value), DefId + args (unevaluated)
//	valtree uvarint size<<1 then size little-endian bytes (leaf), or
//	        uvarint n<<1|1 then n consts (branch)
//	fn sig  binder, byte abi | safety<<6 | c-variadic<<7, byte splat, type
//	        list (inputs then output)
//	pred    byte kind, binder, payload per kind (kinds 16 and 17 are
//	        reserved for region and type outlives predicates)
//
// # Regions
//
// The model has no regions (package doc), but every position where rustc
// has one carries a region tag today, always 0 (erased): references and
// trait objects carry a region byte, generic argument kinds reserve kind 2,
// predicates reserve the outlives kinds, and every binder (fn signatures,
// existential predicates, predicates) writes its bound-variable count, 0
// today. Adding regions later extends the format without changing the
// encoding of values written today. Decoding a non-erased region, a bound
// variable or an outlives predicate fails as unsupported.
//
// Reserved encodings (borrowck-design §4.1), fixed now so that adding
// regions is a schema-hash bump, not a layout change:
//
//	region          byte kind: 0 erased (today), 1 'static, 2 early-bound
//	                param (index, symbol), 3 bound (debruijn, var, kind),
//	                4 late-bound param (scope DefId, kind), 5 error;
//	                inference variables and placeholders are never encoded
//	generic arg     kind 2 = region, followed by a region (a list holding
//	                regions uses the mixed form)
//	binder          uvarint n, then n bound-variable kinds (type, const,
//	                region with its name)
//	predicate tags  16 region outlives (region, region), 17 type outlives
//	                (type, region)
//	generic params  kind 2 = lifetime parameter
//
// # Hooks
//
// DefIds, symbols and spans go through [Encoder]/[Decoder] hooks: the
// metadata encoder writes DefRefs and STR references, the caches write
// (StableCrateId, def-path hash). Types carry no spans; only item-level
// values (predicates with spans) use the span hook.
//
// # Errors
//
// Decoding trusts its input only as far as memory safety: malformed input
// makes the Dec methods return a *codec.Error, never panic. Hooks report
// malformed input by panicking with a *codec.Error. After an error the
// Dec's state is undefined; release it.

import (
	"sync"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/codec"
)

// Encoder is the context of an encoding: how DefIds, symbols and spans are
// written. The metadata encoder writes DefRefs (perf-design §2.2.1), STR
// references and its span codec; the caches write (StableCrateId, def-path
// hash) pairs. Method names match the HIR and syntax codec hooks, so one
// context type can serve all of them.
type Encoder interface {
	// EncodeDefId writes a valid DefId.
	EncodeDefId(w *codec.Writer, d base.DefId)
	// EncodeSymbol writes a name.
	EncodeSymbol(w *codec.Writer, s string)
	// EncodeSpan writes a span (only item-level values have spans).
	EncodeSpan(w *codec.Writer, sp base.Span)
}

// Decoder is the context of a decoding, mirroring [Encoder]. Its methods
// report malformed input by panicking with a *codec.Error. A Decoder used
// by a [Table] must be safe for concurrent use.
type Decoder interface {
	// DecodeDefId reads what EncodeDefId wrote.
	DecodeDefId(r *codec.Reader) base.DefId
	// DecodeSymbol reads what EncodeSymbol wrote.
	DecodeSymbol(r *codec.Reader) string
	// DecodeSpan reads what EncodeSpan wrote.
	DecodeSpan(r *codec.Reader) base.Span
	// AdtDef returns the definition of ADT d (the adt_def query), or nil
	// if d is not an ADT. It is only called for ADT types that are not
	// interned yet.
	AdtDef(d base.DefId) *AdtDef
}

// numWellKnown is the number of reserved type reference numbers: the
// well-known types (see wellKnownIndex) and noTy.
const numWellKnown = 24

// noTy is the reference number of an absent optional type.
const noTy = numWellKnown - 1

// noConst is the tag byte of an absent optional const.
const noConst = 0xff

// wellKnownIndex returns the reference number of a well-known type: the
// primitive types, the unit type and the trait `Self` parameter.
func wellKnownIndex(t *Ty) (uint64, bool) {
	switch t.kind {
	case Bool:
		return 0, true
	case Char:
		return 1, true
	case Str:
		return 2, true
	case Never:
		return 3, true
	case Error:
		return 4, true
	case Tuple:
		return 5, t == Types.Unit
	case Int:
		return 6 + uint64(t.sub), true
	case Uint:
		return 12 + uint64(t.sub), true
	case Float:
		return 18 + uint64(t.sub), true
	case Param:
		return 22, t == Types.SelfParam
	}
	return 0, false
}

func wellKnownTy(v uint64) *Ty {
	switch {
	case v < 6:
		return [...]*Ty{Types.Bool, Types.Char, Types.Str, Types.Never, Types.Error, Types.Unit}[v]
	case v < 12:
		return NewInt(IntTy(v - 6))
	case v < 18:
		return NewUint(UintTy(v - 12))
	case v < 22:
		return NewFloat(FloatTy(v - 18))
	}
	return Types.SelfParam
}

// Format tags that are not values of the model's enums.
const (
	regionErased = 0

	argType   = 0
	argConst  = 1
	argRegion = 2 // reserved

	termType  = 0
	termConst = 1

	// tagRegionOutlives and tagTypeOutlives are reserved predicate tags.
	tagRegionOutlives = 16
	tagTypeOutlives   = 17

	// maxDepth bounds the nesting of decoded values (types nest far less
	// in practice); it turns cyclic or absurdly deep input into an error.
	maxDepth = 1 << 14
)

type encMode uint8

const (
	modeLocal encMode = iota
	modeTable
	modeHash
)

// Enc writes ty values to a codec.Writer. In local mode ([NewEnc]) the
// values written through one Enc share back-references, so they must be
// decoded by one [Dec] in the same order. An Enc is not safe for
// concurrent use.
type Enc struct {
	w    *codec.Writer
	h    Encoder
	mode encMode
	tab  *TableBuilder
	env  HashEnv

	tys   map[*Ty]uint32
	args  map[*listData[GenericArg]]uint32
	preds map[*Predicate]uint32

	hw  codec.Writer // hash mode: the hashed stream
	hh  hashHooks
	eps []ExistentialPredicate
}

var encPool = sync.Pool{New: func() any {
	return &Enc{
		tys:   map[*Ty]uint32{},
		args:  map[*listData[GenericArg]]uint32{},
		preds: map[*Predicate]uint32{},
	}
}}

// NewEnc returns an encoder writing self-contained (local mode) encodings
// to w through hooks h. Release it when done.
func NewEnc(w *codec.Writer, h Encoder) *Enc {
	e := encPool.Get().(*Enc)
	e.w, e.h, e.mode = w, h, modeLocal
	return e
}

// Release returns e to the pool; e must not be used afterwards.
func (e *Enc) Release() {
	if e.mode == modeTable {
		return
	}
	clear(e.tys)
	clear(e.args)
	clear(e.preds)
	e.w, e.h, e.env, e.tab, e.hh = nil, nil, nil, nil, hashHooks{}
	e.hw.Reset()
	e.eps = e.eps[:0]
	encPool.Put(e)
}

// Writer returns the writer e writes to.
func (e *Enc) Writer() *codec.Writer { return e.w }

func (e *Enc) def(d base.DefId) {
	if !d.IsValid() {
		base.Bugf("ty codec: invalid DefId where one is required")
	}
	e.h.EncodeDefId(e.w, d)
}

func (e *Enc) optDef(d base.DefId) {
	if d.IsValid() {
		e.h.EncodeDefId(e.w, d)
	}
}

func (e *Enc) binder() { e.w.Byte(0) }
func (e *Enc) region() { e.w.Byte(regionErased) }

// Ty writes a type.
func (e *Enc) Ty(t *Ty) {
	if v, ok := wellKnownIndex(t); ok {
		e.w.Uvarint(v)
		return
	}
	if e.mode == modeTable {
		e.w.Uvarint(numWellKnown + uint64(e.tab.tyIndex(e, t)))
		return
	}
	if i, ok := e.tys[t]; ok {
		e.w.Uvarint(numWellKnown + 1 + uint64(i))
		return
	}
	e.w.Uvarint(numWellKnown)
	e.tyNode(t)
	e.tys[t] = uint32(len(e.tys))
}

func (e *Enc) tyNode(t *Ty) {
	e.w.Byte(byte(t.kind) | t.sub<<5)
	switch t.kind {
	case Adt, FnDef, Closure, CoroutineClosure, Coroutine, CoroutineWitness, Alias:
		e.def(t.def)
		e.Args(t.args)
	case Foreign:
		e.def(t.def)
	case Array:
		e.Ty(t.elem)
		e.Const(t.ext.(*Const))
	case Pat:
		e.Ty(t.elem)
		e.pattern(t.ext.(*Pattern))
	case Slice, RawPtr:
		e.Ty(t.elem)
	case Ref:
		e.region()
		e.Ty(t.elem)
	case FnPtr:
		e.FnSig(t.ext.(*FnSig))
	case Dynamic:
		e.existentials(t.ext.(*listData[ExistentialPredicate]).elems)
		e.region()
	case Tuple:
		e.TyList(TyList{t.ext.(*listData[*Ty])})
	case Param:
		e.w.Uvarint(uint64(t.idx))
		e.h.EncodeSymbol(e.w, t.ext.(string))
	case Infer:
		e.w.Uvarint(uint64(t.idx))
	}
}

// OptTy writes a type or nil, at the cost of [Enc.Ty] (nil is one byte).
func (e *Enc) OptTy(t *Ty) {
	if t == nil {
		e.w.Uvarint(noTy)
		return
	}
	e.Ty(t)
}

// Args writes a generic argument list.
func (e *Enc) Args(a GenericArgs) {
	if a.p == nil {
		e.w.Uvarint(0)
		return
	}
	if e.mode == modeTable {
		e.w.Uvarint(1 + uint64(e.tab.argsIndex(e, a.p)))
		return
	}
	if i, ok := e.args[a.p]; ok {
		e.w.Uvarint(2 + uint64(i))
		return
	}
	e.w.Uvarint(1)
	e.argsNode(a.p.elems)
	e.args[a.p] = uint32(len(e.args))
}

func (e *Enc) argsNode(elems []GenericArg) {
	mixed := false
	for _, a := range elems {
		if a.ty == nil {
			mixed = true
			break
		}
	}
	h := uint64(len(elems)) << 1
	if mixed {
		h |= 1
	}
	e.w.Uvarint(h)
	for _, a := range elems {
		if !mixed {
			e.Ty(a.ty)
			continue
		}
		if a.ty != nil {
			e.w.Byte(argType)
			e.Ty(a.ty)
		} else {
			e.w.Byte(argConst)
			e.Const(a.ct)
		}
	}
}

// TyList writes a type list.
func (e *Enc) TyList(l TyList) {
	e.w.Int(l.Len())
	for _, t := range l.Slice() {
		e.Ty(t)
	}
}

// OptConst writes a constant or nil (one byte).
func (e *Enc) OptConst(c *Const) {
	if c == nil {
		e.w.Byte(noConst)
		return
	}
	e.Const(c)
}

// Const writes a constant.
func (e *Enc) Const(c *Const) {
	e.w.Byte(byte(c.kind) | c.sub<<3)
	switch c.kind {
	case ConstParam:
		e.w.Uvarint(uint64(c.idx))
		e.h.EncodeSymbol(e.w, c.name)
	case ConstInfer:
		e.w.Uvarint(uint64(c.idx))
	case ConstValue:
		e.Ty(c.ty)
		e.valTree(c.val)
	case ConstUnevaluated:
		e.def(c.def)
		e.Args(c.args)
	}
}

func (e *Enc) valTree(v ValTree) {
	if !v.isBranch {
		e.w.Uvarint(uint64(v.leaf.size) << 1)
		var b [16]byte
		for i := range b {
			if i < 8 {
				b[i] = byte(v.leaf.data.Lo >> (8 * i))
			} else {
				b[i] = byte(v.leaf.data.Hi >> (8 * (i - 8)))
			}
		}
		e.w.Raw(b[:v.leaf.size])
		return
	}
	cs := v.Branch()
	e.w.Uvarint(uint64(len(cs))<<1 | 1)
	for _, c := range cs {
		e.Const(c)
	}
}

func (e *Enc) pattern(p *Pattern) {
	e.w.Byte(byte(p.kind))
	switch p.kind {
	case PatRange:
		e.Const(p.start)
		e.Const(p.end)
	case PatOr:
		ps := p.Or()
		e.w.Int(len(ps))
		for _, q := range ps {
			e.pattern(q)
		}
	}
}

func (e *Enc) term(t Term) {
	if t.ty != nil {
		e.w.Byte(termType)
		e.Ty(t.ty)
		return
	}
	e.w.Byte(termConst)
	e.Const(t.ct)
}

// FnSig writes a function signature.
func (e *Enc) FnSig(s *FnSig) {
	e.binder()
	b := byte(s.abi) | byte(s.safety)<<6
	if s.cvariadic {
		b |= 1 << 7
	}
	e.w.Byte(b)
	e.w.Byte(s.splat)
	e.TyList(s.io)
}

func (e *Enc) existentials(eps []ExistentialPredicate) {
	if e.mode == modeHash {
		eps = e.canonicalExistentials(eps)
	}
	e.w.Int(len(eps))
	for _, p := range eps {
		e.w.Byte(byte(p.Kind))
		e.binder()
		e.def(p.Def)
		if p.Kind == ExAutoTrait {
			continue
		}
		e.Args(p.Args)
		if p.Kind == ExProjection {
			e.term(p.Term)
		}
	}
}

// Predicate writes a predicate.
func (e *Enc) Predicate(p *Predicate) {
	if e.mode == modeTable {
		e.w.Uvarint(uint64(e.tab.predIndex(e, p)))
		return
	}
	if i, ok := e.preds[p]; ok {
		e.w.Uvarint(1 + uint64(i))
		return
	}
	e.w.Uvarint(0)
	e.predNode(p)
	e.preds[p] = uint32(len(e.preds))
}

func (e *Enc) predNode(p *Predicate) {
	e.w.Byte(byte(p.kind))
	e.binder()
	switch p.kind {
	case PredTrait:
		e.w.Byte(p.pol)
		e.def(p.def)
		e.Args(p.args)
	case PredProjection:
		e.w.Byte(p.alias)
		e.def(p.def)
		e.Args(p.args)
		e.term(p.term)
	case PredConstArgHasType:
		e.Const(p.ct)
		e.Ty(p.ty)
	case PredWellFormed:
		e.term(p.term)
	case PredConstEvaluatable:
		e.Const(p.ct)
	case PredDynCompatible:
		e.def(p.def)
	case PredSubtype:
		e.w.Byte(p.pol)
		e.Ty(p.ty)
		e.Ty(p.ty2)
	case PredCoerce:
		e.Ty(p.ty)
		e.Ty(p.ty2)
	case PredConstEquate:
		e.Const(p.ct)
		e.Const(p.ct2)
	}
}

// Dec reads ty values written by an [Enc] and interns them. Decoding a
// value that is already interned allocates nothing. A Dec is not safe for
// concurrent use; decode concurrently with one Dec per goroutine.
type Dec struct {
	r     *codec.Reader
	h     Decoder
	tab   *Table
	tabR  *codec.Reader
	depth int

	tys   []*Ty
	args  []GenericArgs
	preds []*Predicate

	argStack   []GenericArg
	tyStack    []*Ty
	epStack    []ExistentialPredicate
	constStack []*Const
	patStack   []*Pattern
}

var decPool = sync.Pool{New: func() any { return new(Dec) }}

// NewDec returns a decoder of local-mode encodings reading from r through
// hooks h. Release it when done.
func NewDec(r *codec.Reader, h Decoder) *Dec {
	d := decPool.Get().(*Dec)
	d.r, d.h = r, h
	return d
}

// Release returns d to its pool; d must not be used afterwards.
func (d *Dec) Release() {
	d.r, d.depth = nil, 0
	d.tys = d.tys[:0]
	d.args = d.args[:0]
	d.preds = d.preds[:0]
	d.argStack = d.argStack[:0]
	d.tyStack = d.tyStack[:0]
	d.epStack = d.epStack[:0]
	d.constStack = d.constStack[:0]
	d.patStack = d.patStack[:0]
	if d.tab != nil {
		d.tab.pool.Put(d)
		return
	}
	d.h = nil
	decPool.Put(d)
}

// Reader returns the reader d reads from.
func (d *Dec) Reader() *codec.Reader { return d.r }

func (d *Dec) fail(msg string) {
	panic(&codec.Error{Off: d.r.Pos(), Msg: "ty: " + msg})
}

func (d *Dec) catch(err *error) {
	if x := recover(); x != nil {
		if ce, ok := x.(*codec.Error); ok {
			*err = ce
			return
		}
		panic(x)
	}
}

func decode[T any](d *Dec, f func(*Dec) T) (v T, err error) {
	defer d.catch(&err)
	return f(d), nil
}

func (d *Dec) enter() {
	d.depth++
	if d.depth > maxDepth {
		d.fail("nesting too deep")
	}
}

func (d *Dec) u32() uint32 {
	v := d.r.Uvarint()
	if v > 1<<32-1 {
		d.fail("value out of range")
	}
	return uint32(v)
}

func (d *Dec) small(max byte) byte {
	b := d.r.Byte()
	if b > max {
		d.fail("bad tag")
	}
	return b
}

func (d *Dec) def() base.DefId {
	x := d.h.DecodeDefId(d.r)
	if !x.IsValid() {
		d.fail("invalid DefId")
	}
	return x
}

func (d *Dec) optDef(present bool) base.DefId {
	if !present {
		return base.NoDef
	}
	return d.def()
}

func (d *Dec) binder() {
	if d.r.Uvarint() != 0 {
		d.fail("unsupported: bound variables")
	}
}

func (d *Dec) region() {
	if d.r.Byte() != regionErased {
		d.fail("unsupported: region")
	}
}

// Ty reads a type.
func (d *Dec) Ty() (*Ty, error) { return decode(d, (*Dec).ty) }

// OptTy reads what [Enc.OptTy] wrote.
func (d *Dec) OptTy() (*Ty, error) { return decode(d, (*Dec).optTy) }

func (d *Dec) optTy() *Ty {
	v := d.r.Uvarint()
	if v == noTy {
		return nil
	}
	return d.tyRef(v)
}

func (d *Dec) ty() *Ty {
	v := d.r.Uvarint()
	if v == noTy {
		d.fail("missing type")
	}
	return d.tyRef(v)
}

func (d *Dec) tyRef(v uint64) *Ty {
	if v < noTy {
		return wellKnownTy(v)
	}
	if d.tab != nil {
		return d.tab.ty(d, v-numWellKnown)
	}
	if v == numWellKnown {
		t := d.tyNode()
		d.tys = append(d.tys, t)
		return t
	}
	i := v - numWellKnown - 1
	if i >= uint64(len(d.tys)) {
		d.fail("type back-reference out of range")
	}
	return d.tys[i]
}

// lookupTy returns the interned type equal to k, or nil.
func lookupTy(k *Ty) *Ty {
	h := tyHash(k)
	for n := tyMap.get(h); n != nil; n = n.next {
		if n.h == h && tyEq(n.v, k) {
			return n.v
		}
	}
	return nil
}

func (d *Dec) tyNode() *Ty {
	d.enter()
	b := d.r.Byte()
	var c Ty
	c.kind, c.sub = Kind(b&31), b>>5
	maxSub := byte(0)
	switch c.kind {
	case Int, Uint:
		maxSub = byte(I128)
	case Float:
		maxSub = byte(F128)
	case RawPtr, Ref:
		maxSub = byte(Mut)
	case Alias:
		maxSub = byte(Free)
	case Infer:
		maxSub = byte(FreshFloatTy)
	}
	if c.kind > Error || c.sub > maxSub {
		d.fail("bad type tag")
	}
	switch c.kind {
	case Adt:
		c.def = d.def()
		c.args = d.argsRef()
		if t := lookupTy(&c); t != nil {
			d.depth--
			return t
		}
		adt := d.h.AdtDef(c.def)
		if adt == nil || adt.Did != c.def {
			d.fail("ADT type of a definition that is not an ADT")
		}
		c.ext = adt
	case FnDef, Closure, CoroutineClosure, Coroutine, CoroutineWitness, Alias:
		c.def = d.def()
		c.args = d.argsRef()
	case Foreign:
		c.def = d.def()
	case Array:
		c.elem = d.ty()
		c.ext = d.konst()
	case Pat:
		c.elem = d.ty()
		c.ext = d.pattern()
	case Slice, RawPtr:
		c.elem = d.ty()
	case Ref:
		d.region()
		c.elem = d.ty()
	case FnPtr:
		c.ext = d.fnSig()
	case Dynamic:
		c.ext = d.existentials().p
		d.region()
	case Tuple:
		c.ext = d.tyList().p
	case Param:
		c.idx = d.u32()
		name := d.h.DecodeSymbol(d.r)
		d.depth--
		if t := lookupParamTy(c.idx, name); t != nil {
			return t
		}
		return NewParam(c.idx, name)
	case Infer:
		c.idx = d.u32()
	}
	d.depth--
	return internTy(&c)
}

// Args reads a generic argument list.
func (d *Dec) Args() (GenericArgs, error) { return decode(d, (*Dec).argsRef) }

func (d *Dec) argsRef() GenericArgs {
	v := d.r.Uvarint()
	if v == 0 {
		return GenericArgs{}
	}
	if d.tab != nil {
		return d.tab.argsAt(d, v-1)
	}
	if v == 1 {
		a := d.argsNode()
		d.args = append(d.args, a)
		return a
	}
	i := v - 2
	if i >= uint64(len(d.args)) {
		d.fail("argument list back-reference out of range")
	}
	return d.args[i]
}

func (d *Dec) argsNode() GenericArgs {
	d.enter()
	h := d.r.Uvarint()
	n, mixed := h>>1, h&1 != 0
	if n == 0 {
		d.fail("empty argument list node")
	}
	start := len(d.argStack)
	for range n {
		var a GenericArg
		if !mixed {
			a.ty = d.ty()
		} else {
			switch d.r.Byte() {
			case argType:
				a.ty = d.ty()
			case argConst:
				a.ct = d.konst()
			case argRegion:
				d.fail("unsupported: region argument")
			default:
				d.fail("bad generic argument kind")
			}
		}
		d.argStack = append(d.argStack, a)
	}
	a := GenericArgs{argsTable.intern(d.argStack[start:])}
	d.argStack = d.argStack[:start]
	d.depth--
	return a
}

// TyList reads a type list.
func (d *Dec) TyList() (TyList, error) { return decode(d, (*Dec).tyList) }

func (d *Dec) tyList() TyList {
	n := d.r.Uvarint()
	start := len(d.tyStack)
	for range n {
		t := d.ty()
		d.tyStack = append(d.tyStack, t)
	}
	l := TyList{tysTable.intern(d.tyStack[start:])}
	d.tyStack = d.tyStack[:start]
	return l
}

// Const reads a constant.
func (d *Dec) Const() (*Const, error) { return decode(d, (*Dec).konst) }

// OptConst reads what [Enc.OptConst] wrote.
func (d *Dec) OptConst() (*Const, error) {
	return decode(d, func(d *Dec) *Const {
		b := d.r.Byte()
		if b == noConst {
			return nil
		}
		return d.konstTagged(b)
	})
}

func (d *Dec) konst() *Const { return d.konstTagged(d.r.Byte()) }

// konstTagged decodes a const whose tag byte b was read.
func (d *Dec) konstTagged(b byte) *Const {
	d.enter()
	k := constKey{kind: ConstKind(b & 7), sub: b >> 3}
	maxSub := byte(0)
	switch k.kind {
	case ConstParam:
		k.idx = d.u32()
		k.name = d.h.DecodeSymbol(d.r)
	case ConstInfer:
		maxSub = byte(FreshConst)
		k.idx = d.u32()
	case ConstValue:
		k.ty = d.ty()
		k.val = d.valTree()
	case ConstUnevaluated:
		k.def = d.def()
		k.args = d.argsRef()
	case ConstError:
	default:
		d.fail("bad const kind")
	}
	if k.sub > maxSub {
		d.fail("bad const tag")
	}
	d.depth--
	return internConst(k)
}

func (d *Dec) valTree() ValTree {
	h := d.r.Uvarint()
	if h&1 == 0 {
		size := h >> 1
		if size > 16 {
			d.fail("scalar too large")
		}
		raw := d.r.Raw(int(size))
		var v base.Uint128
		for i, x := range raw {
			if i < 8 {
				v.Lo |= uint64(x) << (8 * i)
			} else {
				v.Hi |= uint64(x) << (8 * (i - 8))
			}
		}
		return ValTree{leaf: ScalarInt{data: v, size: uint8(size)}}
	}
	n := h >> 1
	start := len(d.constStack)
	for range n {
		c := d.konst()
		d.constStack = append(d.constStack, c)
	}
	v := ValTree{isBranch: true, branch: constsTable.intern(d.constStack[start:])}
	d.constStack = d.constStack[:start]
	return v
}

func (d *Dec) pattern() *Pattern {
	d.enter()
	var k patKey
	switch k.kind = PatternKind(d.r.Byte()); k.kind {
	case PatRange:
		k.start = d.konst()
		k.end = d.konst()
	case PatOr:
		n := d.r.Uvarint()
		start := len(d.patStack)
		for range n {
			p := d.pattern()
			d.patStack = append(d.patStack, p)
		}
		k.or = patsTable.intern(d.patStack[start:])
		d.patStack = d.patStack[:start]
	case PatNotNull:
	default:
		d.fail("bad pattern kind")
	}
	d.depth--
	return internPat(k)
}

func (d *Dec) term() Term {
	switch d.r.Byte() {
	case termType:
		return Term{ty: d.ty()}
	case termConst:
		return Term{ct: d.konst()}
	}
	d.fail("bad term kind")
	return Term{}
}

// FnSig reads a function signature.
func (d *Dec) FnSig() (*FnSig, error) { return decode(d, (*Dec).fnSig) }

func (d *Dec) fnSig() *FnSig {
	d.binder()
	b := d.r.Byte()
	k := fnSigKey{abi: Abi(b & 63), safety: Safety(b >> 6 & 1), cvariadic: b&(1<<7) != 0}
	if k.abi >= numAbis {
		d.fail("bad ABI")
	}
	k.splat = d.r.Byte()
	k.io = d.tyList()
	if k.io.Len() == 0 || int(k.splat) > k.io.Len()-1 || k.splat == 255 {
		d.fail("bad fn signature")
	}
	return internFnSig(k)
}

func (d *Dec) existentials() ExistentialPredicates {
	d.enter()
	n := d.r.Uvarint()
	if n == 0 {
		d.fail("trait object without bounds")
	}
	start := len(d.epStack)
	principals := 0
	for range n {
		var p ExistentialPredicate
		p.Kind = ExistentialPredicateKind(d.small(byte(ExAutoTrait)))
		d.binder()
		p.Def = d.def()
		if p.Kind != ExAutoTrait {
			p.Args = d.argsRef()
		}
		switch p.Kind {
		case ExTrait:
			principals++
		case ExProjection:
			p.Term = d.term()
		}
		d.epStack = append(d.epStack, p)
	}
	if principals > 1 {
		d.fail("trait object with two principal traits")
	}
	eps := NewExistentialPredicates(d.epStack[start:]...)
	d.epStack = d.epStack[:start]
	d.depth--
	return eps
}

// Predicate reads a predicate.
func (d *Dec) Predicate() (*Predicate, error) { return decode(d, (*Dec).pred) }

func (d *Dec) pred() *Predicate {
	v := d.r.Uvarint()
	if d.tab != nil {
		return d.tab.predAt(d, v)
	}
	if v == 0 {
		p := d.predNode()
		d.preds = append(d.preds, p)
		return p
	}
	if v-1 >= uint64(len(d.preds)) {
		d.fail("predicate back-reference out of range")
	}
	return d.preds[v-1]
}

func (d *Dec) predNode() *Predicate {
	d.enter()
	b := d.r.Byte()
	if b == tagRegionOutlives || b == tagTypeOutlives {
		d.fail("unsupported: outlives predicate")
	}
	k := predKey{kind: PredicateKind(b)}
	d.binder()
	switch k.kind {
	case PredTrait:
		k.pol = d.small(byte(Negative))
		k.def = d.def()
		k.args = d.argsRef()
	case PredProjection:
		k.alias = d.small(byte(AnonConst))
		k.def = d.def()
		k.args = d.argsRef()
		k.term = d.term()
	case PredConstArgHasType:
		k.ct = d.konst()
		k.ty = d.ty()
	case PredWellFormed:
		k.term = d.term()
	case PredConstEvaluatable:
		k.ct = d.konst()
	case PredDynCompatible:
		k.def = d.def()
	case PredSubtype:
		k.pol = d.small(1)
		k.ty = d.ty()
		k.ty2 = d.ty()
	case PredCoerce:
		k.ty = d.ty()
		k.ty2 = d.ty()
	case PredConstEquate:
		k.ct = d.konst()
		k.ct2 = d.konst()
	case PredAmbiguous:
	default:
		d.fail("bad predicate kind")
	}
	d.depth--
	return internPred(k)
}

// EncodeTy writes t as a self-contained encoding.
func EncodeTy(w *codec.Writer, h Encoder, t *Ty) {
	e := NewEnc(w, h)
	e.Ty(t)
	e.Release()
}

// DecodeTy reads a type written by [EncodeTy].
func DecodeTy(r *codec.Reader, h Decoder) (*Ty, error) {
	d := NewDec(r, h)
	defer d.Release()
	return d.Ty()
}

// EncodeArgs writes a as a self-contained encoding.
func EncodeArgs(w *codec.Writer, h Encoder, a GenericArgs) {
	e := NewEnc(w, h)
	e.Args(a)
	e.Release()
}

// DecodeArgs reads an argument list written by [EncodeArgs].
func DecodeArgs(r *codec.Reader, h Decoder) (GenericArgs, error) {
	d := NewDec(r, h)
	defer d.Release()
	return d.Args()
}

// EncodeConst writes c as a self-contained encoding.
func EncodeConst(w *codec.Writer, h Encoder, c *Const) {
	e := NewEnc(w, h)
	e.Const(c)
	e.Release()
}

// DecodeConst reads a constant written by [EncodeConst].
func DecodeConst(r *codec.Reader, h Decoder) (*Const, error) {
	d := NewDec(r, h)
	defer d.Release()
	return d.Const()
}

// EncodeInstance writes i as a self-contained encoding.
func EncodeInstance(w *codec.Writer, h Encoder, i Instance) {
	e := NewEnc(w, h)
	e.Instance(i)
	e.Release()
}

// DecodeInstance reads an instance written by [EncodeInstance].
func DecodeInstance(r *codec.Reader, h Decoder) (Instance, error) {
	d := NewDec(r, h)
	defer d.Release()
	return d.Instance()
}
