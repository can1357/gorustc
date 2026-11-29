package layout

import (
	"fmt"
	"strings"
)

// dnode is a value in Rust's Debug data model, for printing layouts in the
// exact `{:#?}` format of rustc's `#[rustc_dump_layout(debug)]`.
type dnode struct {
	name string   // struct / tuple name, or atom text
	keys []string // struct field names (nil for tuples and lists)
	kids []dnode
	kind byte // 'a' atom, 's' struct, 't' tuple, 'l' list
}

func datom(s string) dnode { return dnode{kind: 'a', name: s} }

func dstruct(name string, kv ...any) dnode {
	n := dnode{kind: 's', name: name}
	for i := 0; i < len(kv); i += 2 {
		n.keys = append(n.keys, kv[i].(string))
		n.kids = append(n.kids, kv[i+1].(dnode))
	}
	return n
}

func dtuple(name string, kids ...dnode) dnode { return dnode{kind: 't', name: name, kids: kids} }
func dlist(kids ...dnode) dnode               { return dnode{kind: 'l', kids: kids} }

func (n dnode) write(b *strings.Builder, indent int) {
	pad := strings.Repeat("    ", indent+1)
	end := strings.Repeat("    ", indent)
	switch n.kind {
	case 'a':
		b.WriteString(n.name)
	case 's':
		b.WriteString(n.name + " {\n")
		for i, k := range n.keys {
			b.WriteString(pad + k + ": ")
			n.kids[i].write(b, indent+1)
			b.WriteString(",\n")
		}
		b.WriteString(end + "}")
	case 't', 'l':
		if n.kind == 'l' && len(n.kids) == 0 {
			b.WriteString("[]")
			return
		}
		open, close := "(", ")"
		if n.kind == 'l' {
			open, close = "[", "]"
		}
		b.WriteString(n.name + open + "\n")
		for _, k := range n.kids {
			b.WriteString(pad)
			k.write(b, indent+1)
			b.WriteString(",\n")
		}
		b.WriteString(end + close)
	}
}

func dsize(s Size) dnode   { return datom(fmt.Sprintf("Size(%d bytes)", uint64(s))) }
func dalign(a Align) dnode { return datom(fmt.Sprintf("Align(%d bytes)", a.Bytes())) }

// scalarDebug prints a scalar as rustc's Scalar Debug impl: pointers use a
// 128-bit width for the full-range test.
func scalarDebug(s Scalar) string {
	if s.Union {
		return "union " + s.Value.String()
	}
	size, signed := s.Value.Size(), false
	switch s.Value.Kind {
	case PrimInt:
		signed = s.Value.Signed
	case PrimPointer:
		size = 16
	}
	r := s.ValidRange
	var rs string
	switch {
	case r == FullRange(size):
		rs = ".."
	case signed:
		st, en := size.SignExtend(r.Start), size.SignExtend(r.End)
		if st.CmpSigned(en) > 0 {
			rs = fmt.Sprintf("(..=%s) | (%s..)", signedStr(en), signedStr(st))
		} else {
			rs = fmt.Sprintf("%s..=%s", signedStr(st), signedStr(en))
		}
	default:
		rs = r.String()
	}
	return s.Value.String() + " is " + rs
}

func dscalar(s Scalar) dnode { return datom(scalarDebug(s)) }

func dniche(n *Niche) dnode {
	if n == nil {
		return datom("None")
	}
	return dtuple("Some", dstruct("Niche", "offset", dsize(n.Offset), "value", datom(n.Value.String()),
		"valid_range", datom(n.ValidRange.String())))
}

func drepr(r BackendRepr) dnode {
	switch r.Kind {
	case ReprScalar:
		return dtuple("Scalar", dscalar(r.A))
	case ReprScalarPair:
		return dstruct("ScalarPair", "a", dscalar(r.A), "b", dscalar(r.B), "b_offset", dsize(r.BOffset))
	case ReprSimdVector:
		return dstruct("SimdVector", "element", dscalar(r.A), "count", dtuple("BackendLaneCount", datom(fmt.Sprint(r.Count))))
	}
	return dstruct("Memory", "sized", datom(fmt.Sprint(r.Sized)))
}

func dsizes(s []Size) dnode {
	l := dlist()
	for _, x := range s {
		l.kids = append(l.kids, dsize(x))
	}
	return l
}

func dints(s []uint32) dnode {
	l := dlist()
	for _, x := range s {
		l.kids = append(l.kids, datom(fmt.Sprint(x)))
	}
	return l
}

func dfields(f *FieldsShape) dnode {
	switch f.Kind {
	case FieldsPrimitive:
		return datom("Primitive")
	case FieldsUnion:
		return dtuple("Union", datom(fmt.Sprint(f.Count)))
	case FieldsArray:
		return dstruct("Array", "stride", dsize(f.Stride), "count", datom(fmt.Sprint(f.Count)))
	}
	return dstruct("Arbitrary", "offsets", dsizes(f.Offsets), "in_memory_order", dints(f.InMemoryOrder))
}

func dvariants(v *Variants) dnode {
	switch v.Kind {
	case VariantsEmpty:
		return datom("Empty")
	case VariantsSingle:
		return dstruct("Single", "index", datom(fmt.Sprint(v.Index)))
	}
	var te dnode
	if v.TagEncoding.Kind == TagDirect {
		te = datom("Direct")
	} else {
		t := v.TagEncoding
		te = dstruct("Niche", "untagged_variant", datom(fmt.Sprint(t.UntaggedVariant)),
			"niche_variants", datom(fmt.Sprintf("%d..=%d", t.NicheVariantsStart, t.NicheVariantsEnd)),
			"niche_start", datom(t.NicheStart.String()))
	}
	vs := dlist()
	for i := range v.List {
		x := &v.List[i]
		vs.kids = append(vs.kids, dstruct("VariantLayout", "size", dsize(x.Size), "backend_repr", drepr(x.BackendRepr),
			"field_offsets", dsizes(x.FieldOffsets), "fields_in_memory_order", dints(x.InMemoryOrder),
			"largest_niche", dniche(x.LargestNiche), "uninhabited", datom(fmt.Sprint(x.Uninhabited))))
	}
	return dstruct("Multiple", "tag", dscalar(v.Tag), "tag_encoding", te, "tag_field", datom(fmt.Sprint(v.TagField)), "variants", vs)
}

// DebugString prints l in the `{:#?}` format of rustc's LayoutData Debug
// impl (as shown by `#[rustc_dump_layout(debug)]`), without the
// randomization_seed field, which gorustc does not compute.
func DebugString(l *LayoutData) string {
	mra := datom("None")
	if l.HasMaxReprAlign {
		mra = dtuple("Some", dalign(l.MaxReprAlign))
	}
	n := dstruct("Layout",
		"size", dsize(l.Size),
		"align", dalign(l.Align),
		"backend_repr", drepr(l.BackendRepr),
		"fields", dfields(&l.Fields),
		"largest_niche", dniche(l.LargestNiche),
		"uninhabited", datom(fmt.Sprint(l.Uninhabited)),
		"variants", dvariants(&l.Variants),
		"max_repr_align", mra,
		"unadjusted_abi_align", dalign(l.UnadjustedAbiAlign),
		"repr_c", datom(fmt.Sprint(l.ReprC)),
	)
	var b strings.Builder
	n.write(&b, 0)
	return b.String()
}
