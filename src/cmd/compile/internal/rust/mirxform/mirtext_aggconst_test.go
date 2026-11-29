package mirxform

// Aggregate constants in MIR text (`const (7_i32, false)`,
// `const P {{ x: 1_i32, y: 7_i32 }}`, `const Option::<u32>::Some(5_u32)`,
// `const [1_u8, 2_u8]`), as const propagation passes print them: the
// value is laid out per layout_of into a fresh allocation (padding left
// uninitialized, enum tags written per tag_for_variant) and referenced
// with ConstValue::Indirect.

import (
	"encoding/binary"
	"math"
	"strconv"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/layout"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/ty"
)

// constVal is a parsed constant value: a scalar leaf, or fields of an
// aggregate (of variant `variant` for enums).
type constVal struct {
	t       *ty.Ty
	scalar  mir.Scalar
	isLeaf  bool
	variant int
	fields  []constVal
}

// isAggregateConstStart reports whether the tokens at the cursor (after
// `const`) start an aggregate constant.
func (p *mirParser) isAggregateConstStart() bool {
	switch {
	case p.is("(") && p.peekN(1).text != ")", p.is("["):
		return true
	case p.is("*") && p.peekN(1).text == "b" && p.peekN(2).kind == tStr:
		return true
	case p.peek().kind == tIdent:
		save := p.pos
		defer func() { p.pos = save }()
		segs, _ := p.parsePathSegs()
		if !(p.is("{") || p.is("(")) {
			return false
		}
		_, _, ok := p.adtVariantOf(segs)
		return ok
	}
	return false
}

// adtVariantOf resolves a path naming a struct, union or enum variant.
func (p *mirParser) adtVariantOf(segs []string) (*ty.AdtDef, int, bool) {
	name := segs[len(segs)-1]
	if d, ok := p.w.names[name]; ok && p.w.adts[d] != nil && !p.w.adts[d].IsEnum() {
		return p.w.adts[d], 0, true
	}
	if len(segs) >= 2 {
		if d, ok := p.w.names[segs[len(segs)-2]]; ok && p.w.adts[d] != nil && p.w.adts[d].IsEnum() {
			for i, v := range p.w.adts[d].Variants {
				if v.Name == name {
					return p.w.adts[d], i, true
				}
			}
		}
	}
	return nil, 0, false
}

// parseConstValue parses one (possibly nested) constant value.
func (p *mirParser) parseConstValue() constVal {
	switch {
	case p.eat("("):
		var fs []constVal
		var tys []*ty.Ty
		for !p.eat(")") {
			v := p.parseConstValue()
			fs = append(fs, v)
			tys = append(tys, v.t)
			if !p.eat(",") {
				p.expect(")")
				break
			}
		}
		return constVal{t: ty.NewTup(tys...), fields: fs}
	case p.eat("["):
		var fs []constVal
		for !p.eat("]") {
			fs = append(fs, p.parseConstValue())
			if !p.eat(",") {
				p.expect("]")
				break
			}
		}
		if len(fs) == 0 {
			p.fail("empty array constant")
		}
		return constVal{t: ty.NewArrayUsize(fs[0].t, uint64(len(fs))), fields: fs}
	case p.peek().kind == tIdent && !p.is("true") && !p.is("false"):
		segs, sargs := p.parsePathSegs()
		adt, vi, ok := p.adtVariantOf(segs)
		if !ok {
			p.fail("constant path %v does not name a struct or variant", segs)
		}
		t := ty.NewAdt(adt, p.fillArgs(adt.Did, sargs))
		v := adt.Variant(vi)
		fs := make([]constVal, len(v.Fields))
		switch {
		case p.eat("{"):
			p.expect("{")
			for !p.is("}") {
				fname := p.ident()
				p.expect(":")
				fi, ok := v.FieldIndex(fname)
				if !ok {
					p.fail("no field %q", fname)
				}
				fs[fi] = p.parseConstValue()
				if !p.eat(",") {
					break
				}
			}
			p.expect("}")
			p.expect("}")
		case p.eat("("):
			for i := 0; !p.eat(")"); i++ {
				fs[i] = p.parseConstValue()
				if !p.eat(",") {
					p.expect(")")
					break
				}
			}
		}
		return constVal{t: t, variant: vi, fields: fs}
	}
	c := p.parseConst()
	s, ok := c.Const.TryToScalar()
	if !ok {
		p.fail("unsupported constant leaf")
	}
	return constVal{t: c.Ty(), scalar: s, isLeaf: true}
}

// aggregateConst parses an aggregate constant and lays it out in memory.
func (p *mirParser) aggregateConst() *mir.ConstOperand {
	tcx := p.w.tcx
	if p.eat("*") {
		// `*b"..."`: a byte array.
		p.expect("b")
		str, err := strconv.Unquote(`"` + p.next().text + `"`)
		if err != nil {
			p.fail("bad byte string: %v", err)
		}
		a := mir.AllocationFromBytes([]byte(str), 1, ty.Immut)
		id := tcx.AllocMap().ReserveAndSetMemoryAlloc(tcx.AllocMap().Intern(a))
		return &mir.ConstOperand{Const: mir.ValConst(mir.IndirectValue(id, 0), ty.NewArrayUsize(ty.Types.U8, uint64(len(str))))}
	}
	v := p.parseConstValue()
	env := ty.FullyMonomorphized
	cx := middle.LayoutCx{Tcx: tcx, Env: env}
	l := cx.MustLayoutOf(v.t)
	if l.Size == 0 {
		return &mir.ConstOperand{Const: mir.ZeroSizedConst(v.t)}
	}
	a := mir.NewAllocation(l.Size.Bytes(), l.Align.Bytes(), false, ty.Immut)
	p.writeConst(cx, a, 0, l, v)
	id := tcx.AllocMap().ReserveAndSetMemoryAlloc(tcx.AllocMap().Intern(a))
	return &mir.ConstOperand{Const: mir.ValConst(mir.IndirectValue(id, 0), v.t)}
}

// writeConst stores v with layout l at offset off of a.
func (p *mirParser) writeConst(cx middle.LayoutCx, a *mir.Allocation, off uint64, l layout.TyAndLayout, v constVal) {
	if v.isLeaf {
		n := uint64(v.scalar.Size())
		var buf [16]byte
		d := v.scalar.Int.Data()
		binary.LittleEndian.PutUint64(buf[:8], d.Lo)
		binary.LittleEndian.PutUint64(buf[8:], d.Hi)
		copy(a.Bytes[off:off+n], buf[:n])
		a.Init.SetRange(off, off+n, true)
		return
	}
	if l.Variants.Kind == layout.VariantsMultiple {
		if tag, ok := p.tagForVariant(l, v.variant); ok {
			toff := off + l.Fields.Offset(l.Variants.TagField).Bytes()
			p.writeConst(cx, a, toff, layout.TyAndLayout{}, constVal{scalar: mir.ScalarFromInt(tag), isLeaf: true})
		}
		l = l.ForVariant(cx, v.variant)
	}
	for i, f := range v.fields {
		if f.t == nil {
			base.Bugf("mirtext: missing field %d of constant of type %v", i, l.Ty)
		}
		p.writeConst(cx, a, off+l.Fields.Offset(i).Bytes(), l.Field(cx, i), f)
	}
}

// tagForVariant is rustc's tag_for_variant on a multi-variant layout
// (the query's provider is not part of the test world).
func (p *mirParser) tagForVariant(l layout.TyAndLayout, v int) (ty.ScalarInt, bool) {
	tag := l.Variants.Tag
	size := tag.Size()
	enc := l.Variants.TagEncoding
	var val base.Uint128
	switch enc.Kind {
	case layout.TagDirect:
		val = adtDiscriminants(p.w.tcx, l.Ty.AdtDef())[v].Val
	case layout.TagNiche:
		if v == enc.UntaggedVariant {
			return ty.ScalarInt{}, false
		}
		val = base.U128From64(uint64(v - enc.NicheVariantsStart)).Add(enc.NicheStart)
	}
	return ty.NewScalarInt(val.Truncate(uint(size.Bits())), uint8(size.Bytes())), true
}

// floatConst parses the digits of a float constant (`3f64`, `-1.5f32`).
func (p *mirParser) floatConst(digits string, t *ty.Ty, neg bool) *mir.ConstOperand {
	var bits uint64
	var size uint8
	switch t {
	case ty.Types.F32:
		f, err := strconv.ParseFloat(digits, 32)
		if err != nil {
			p.fail("bad float %q", digits)
		}
		if neg {
			f = -f
		}
		bits, size = uint64(math.Float32bits(float32(f))), 4
	case ty.Types.F64:
		f, err := strconv.ParseFloat(digits, 64)
		if err != nil {
			p.fail("bad float %q", digits)
		}
		if neg {
			f = -f
		}
		bits, size = math.Float64bits(f), 8
	default:
		p.fail("unsupported float type %v", t)
	}
	return &mir.ConstOperand{Const: mir.ScalarConst(mir.ScalarFromUint(base.U128From64(bits), size), t)}
}

// parseDebugComposite parses the composite variable of a debuginfo line,
// `((t: (u32, u64)).0: u32)` (one opening parenthesis per field
// projection, then `(name: ty)`, then `.field: ty)` per projection).
func (p *mirParser) parseDebugComposite() (string, *mir.VarDebugInfoFragment) {
	opens := 0
	for p.eat("(") {
		opens++
	}
	name := p.ident()
	p.expect(":")
	frag := &mir.VarDebugInfoFragment{Ty: p.parseTy()}
	p.expect(")")
	for range opens - 1 {
		p.expect(".")
		f := int(p.number())
		p.expect(":")
		frag.Projection = append(frag.Projection, mir.FieldElem(mir.FieldIdx(f), p.parseTy()))
		p.expect(")")
	}
	return name, frag
}

// unquote decodes the body of a string literal as rustc's Debug escapes
// print it.
func (p *mirParser) unquote(text string) string {
	str, err := strconv.Unquote(`"` + text + `"`)
	if err != nil {
		p.fail("bad string literal %q: %v", text, err)
	}
	return str
}

// strConst parses `const "text"`: a &str into a fresh allocation.
func (p *mirParser) strConst(text string) *mir.ConstOperand {
	str := p.unquote(text)
	am := p.w.tcx.AllocMap()
	id := am.ReserveAndSetMemoryAlloc(am.Intern(mir.AllocationFromBytes([]byte(str), 1, ty.Immut)))
	return &mir.ConstOperand{Const: mir.ValConst(mir.SliceValue(id, uint64(len(str))), ty.NewRef(ty.Types.Str, ty.Immut))}
}

// byteStrConst parses `const b"text"`: a &[u8; N] to a fresh allocation.
func (p *mirParser) byteStrConst(text string) *mir.ConstOperand {
	str := p.unquote(text)
	am := p.w.tcx.AllocMap()
	id := am.ReserveAndSetMemoryAlloc(am.Intern(mir.AllocationFromBytes([]byte(str), 1, ty.Immut)))
	ptr := mir.ScalarFromPointer(mir.Pointer{Prov: mir.ProvenanceOf(id).AsImmutable()})
	return &mir.ConstOperand{Const: mir.ScalarConst(ptr, ty.NewRef(ty.NewArrayUsize(ty.Types.U8, uint64(len(str))), ty.Immut))}
}
