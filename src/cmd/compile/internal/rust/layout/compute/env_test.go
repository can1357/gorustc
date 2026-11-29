package compute

import (
	"fmt"
	"math/big"
	"os"
	"strings"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/layout"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/session"
	"cmd/compile/internal/rust/ty"
)

// testEnv builds ty types and ADT definitions from parsed Rust items and
// serves the queries layout computation needs through per-compilation
// fake providers.
type testEnv struct {
	t       *testing.T
	tcx     *middle.Ctxt
	root    base.DefId
	items   map[string]*rsItem
	adts    map[string]*ty.AdtDef
	adtItem map[base.DefId]*rsItem
	fieldTy map[base.DefId]func() *ty.Ty
	fieldC  map[base.DefId]*ty.Ty
	defs    map[string]base.DefId // traits, extern types
	discr   map[base.DefId]base.Uint128
	discrSz map[base.DefId]uint8
	attrs   map[base.DefId]*middle.CodegenFnAttrs
	sigs    map[base.DefId]*ty.FnSig
}

func init() { Register() }

var envCount int

func newTestEnv(t *testing.T, srcs ...string) *testEnv {
	// ty interns ADT types by DefId, so every environment uses its own
	// crate number.
	envCount++
	g := &session.Graph{}
	for i := 0; i <= envCount; i++ {
		g.Crates = append(g.Crates, &session.Crate{Num: base.CrateNum(i), Name: fmt.Sprintf("test%d", i)})
	}
	tcx := middle.New(&session.Session{Graph: g})
	e := &testEnv{
		t: t, tcx: tcx, root: tcx.CreateCrateRoot(base.CrateNum(envCount), base.Span{}),
		items: map[string]*rsItem{}, adts: map[string]*ty.AdtDef{}, adtItem: map[base.DefId]*rsItem{},
		fieldTy: map[base.DefId]func() *ty.Ty{}, fieldC: map[base.DefId]*ty.Ty{}, defs: map[string]base.DefId{},
		discr: map[base.DefId]base.Uint128{}, discrSz: map[base.DefId]uint8{},
		attrs: map[base.DefId]*middle.CodegenFnAttrs{}, sigs: map[base.DefId]*ty.FnSig{},
	}
	for _, s := range srcs {
		e.addItems(rsParse(s))
	}
	middle.TypeOfQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) *ty.Ty {
		if t, ok := e.fieldC[d]; ok {
			return t
		}
		f, ok := e.fieldTy[d]
		if !ok {
			base.Bugf("test: type_of(%v) unknown", d)
		}
		t := f()
		e.fieldC[d] = t
		return t
	})
	middle.AdtSizednessConstraintQuery.ProvideFor(tcx, func(tcx *middle.Ctxt, k middle.SizednessKey) *ty.Ty {
		it := e.adtItem[k.Adt]
		if it.kind != "struct" {
			return nil
		}
		fs := e.adts[it.name].Variants[0].Fields
		if len(fs) == 0 {
			return nil
		}
		return tcx.TypeOf(fs[len(fs)-1].Did)
	})
	middle.IsSizedRawQuery.ProvideFor(tcx, func(tcx *middle.Ctxt, in middle.TyInput) bool {
		switch t := tcx.StructTailForCodegen(in.Ty, in.Env); t.Kind() {
		case ty.Param:
			return !strings.HasSuffix(t.ParamTy().Name, "?")
		case ty.Str, ty.Slice, ty.Dynamic, ty.Foreign:
			return false
		default:
			return true
		}
	})
	middle.ParamEnvNormalizedForPostAnalysisQuery.ProvideFor(tcx, func(*middle.Ctxt, base.DefId) ty.ParamEnv { return ty.EmptyParamEnv })
	middle.GenericsOfQuery.ProvideFor(tcx, func(*middle.Ctxt, base.DefId) *ty.Generics {
		return ty.NewGenerics(base.NoDef, 0, nil, false)
	})
	middle.EvalToConstValueRawQuery.ProvideFor(tcx, func(_ *middle.Ctxt, k mir.GlobalIdInEnv) mir.EvalToConstValueResult {
		d := k.Id.Instance.DefId()
		return mir.EvalToConstValueResult{Value: mir.ScalarValue(mir.ScalarFromUint(e.discr[d], e.discrSz[d]))}
	})
	middle.CodegenFnAttrsQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) *middle.CodegenFnAttrs {
		if a, ok := e.attrs[d]; ok {
			return a
		}
		return &middle.CodegenFnAttrs{}
	})
	middle.LangItemsQuery.ProvideFor(tcx, func(*middle.Ctxt, struct{}) *middle.LangItems {
		li := middle.NewLangItems()
		for name, it := range e.items {
			if it.lang == "" {
				continue
			}
			if l, ok := middle.LangItemFromName(it.lang); ok {
				li.Set(l, e.adt(name).Did)
			}
		}
		return li
	})
	middle.AdtDefQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) *ty.AdtDef { return e.adts[e.adtItem[d].name] })
	middle.FnSigQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) *ty.FnSig { return e.sigs[d] })
	return e
}

func (e *testEnv) addItems(items []*rsItem) {
	for _, it := range items {
		e.items[it.name] = it
		switch it.kind {
		case "trait":
			e.defs[it.name] = e.tcx.CreateDef(e.root, ty.DefPathData{Kind: ty.DPTypeNs, Name: it.name}, middle.DefData{Kind: base.DefTrait})
		case "extern":
			e.defs[it.name] = e.tcx.CreateDef(e.root, ty.DefPathData{Kind: ty.DPTypeNs, Name: it.name}, middle.DefData{Kind: base.DefForeignTy})
		}
	}
}

var primTys = map[string]*ty.Ty{
	"bool": ty.Types.Bool, "char": ty.Types.Char, "str": ty.Types.Str,
	"i8": ty.Types.I8, "i16": ty.Types.I16, "i32": ty.Types.I32, "i64": ty.Types.I64, "i128": ty.Types.I128, "isize": ty.Types.Isize,
	"u8": ty.Types.U8, "u16": ty.Types.U16, "u32": ty.Types.U32, "u64": ty.Types.U64, "u128": ty.Types.U128, "usize": ty.Types.Usize,
	"f16": ty.Types.F16, "f32": ty.Types.F32, "f64": ty.Types.F64, "f128": ty.Types.F128,
}

func parseIntLit(s string) base.Uint128 {
	b, ok := new(big.Int).SetString(s, 0)
	if !ok {
		panic("bad int literal " + s)
	}
	if b.Sign() < 0 {
		b.Add(b, new(big.Int).Lsh(big.NewInt(1), 128))
	}
	return base.U128FromBig(b)
}

func intBounds(t *ty.Ty) (min, max base.Uint128) {
	var bits uint
	signed := t.Kind() == ty.Int
	if signed {
		bits = t.IntTy().BitWidth()
	} else {
		bits = t.UintTy().BitWidth()
	}
	all := base.Uint128{}.Not()
	if signed {
		return base.Uint128{Lo: 1}.Shl(bits - 1).SignExtend(bits), all.Shr(129 - bits)
	}
	return base.Uint128{}, all.Shr(128 - bits)
}

func (e *testEnv) adt(name string) *ty.AdtDef {
	if a, ok := e.adts[name]; ok {
		return a
	}
	it := e.items[name]
	tcx := e.tcx
	kinds := map[string]base.DefKind{"struct": base.DefStruct, "enum": base.DefEnum, "union": base.DefUnion}
	did := tcx.CreateDef(e.root, ty.DefPathData{Kind: ty.DPTypeNs, Name: name}, middle.DefData{Kind: kinds[it.kind]})
	var repr ty.ReprOptions
	for _, r := range it.repr {
		switch {
		case r == "C":
			repr.Flags |= ty.ReprC
		case r == "transparent":
			repr.Flags |= ty.ReprTransparent
		case r == "simd":
			repr.Flags |= ty.ReprSimd
		case r == "packed":
			repr.Pack = 1
		case strings.HasPrefix(r, "packed("):
			fmt.Sscanf(r, "packed(%d)", &repr.Pack)
		case strings.HasPrefix(r, "align("):
			fmt.Sscanf(r, "align(%d)", &repr.Align)
		default:
			repr.Int, repr.HasInt = ty.IntegerTypeOf(primTys[r]), true
		}
	}
	var flags ty.AdtFlags
	switch it.lang {
	case "unsafe_cell":
		flags |= ty.AdtIsUnsafeCell
	case "owned_box":
		flags |= ty.AdtIsBox
		repr.Flags |= ty.ReprLinear
	case "phantom_data":
		flags |= ty.AdtIsPhantomData
	case "manually_drop":
		flags |= ty.AdtIsManuallyDrop
	}
	params := map[string]*ty.Ty{}
	for i, p := range it.params {
		n := p.name
		if p.unsized {
			n += "?"
		}
		params[p.name] = ty.NewParam(uint32(i), n)
	}
	discrTy := (&repr).DiscrType()
	discrSize := uint8(layout.IntegerFromAttr(discrTy).Size())
	var vs []ty.VariantDef
	var off uint32
	for _, v := range it.variants {
		vd := ty.VariantDef{Name: v.name, Def: did, Discr: ty.VariantDiscr{Kind: ty.DiscrRelative, Offset: off}}
		if it.kind == "enum" {
			vd.Def = tcx.CreateDef(did, ty.DefPathData{Kind: ty.DPTypeNs, Name: v.name}, middle.DefData{Kind: base.DefVariant})
		}
		if v.discr != "" {
			c := tcx.CreateDef(vd.Def, ty.DefPathData{Kind: ty.DPAnonConst}, middle.DefData{Kind: base.DefAnonConst})
			vd.Discr = ty.VariantDiscr{Kind: ty.DiscrExplicit, Def: c}
			e.discr[c] = parseIntLit(v.discr).Truncate(uint(discrSize) * 8)
			e.discrSz[c] = discrSize
			off = 0
		}
		off++
		for _, f := range v.fields {
			fd := tcx.CreateDef(vd.Def, ty.DefPathData{Kind: ty.DPValueNs, Name: f.name}, middle.DefData{Kind: base.DefField})
			ft := f.ty
			e.fieldTy[fd] = func() *ty.Ty { return e.conv(ft, params) }
			vd.Fields = append(vd.Fields, ty.FieldDef{Did: fd, Name: f.name})
		}
		vs = append(vs, vd)
	}
	k := map[string]ty.AdtKind{"struct": ty.AdtStruct, "enum": ty.AdtEnum, "union": ty.AdtUnion}[it.kind]
	a := ty.NewAdtDef(did, k, vs, repr, flags)
	e.adts[name] = a
	e.adtItem[did] = it
	return a
}

func (e *testEnv) conv(rt *rsType, params map[string]*ty.Ty) *ty.Ty {
	args := func() []*ty.Ty {
		out := make([]*ty.Ty, len(rt.args))
		for i, a := range rt.args {
			out[i] = e.conv(a, params)
		}
		return out
	}
	switch rt.kind {
	case "never":
		return ty.Types.Never
	case "ref":
		m := ty.Immut
		if rt.mut {
			m = ty.Mut
		}
		return ty.NewRef(e.conv(rt.args[0], params), m)
	case "ptr":
		m := ty.Immut
		if rt.mut {
			m = ty.Mut
		}
		return ty.NewPtr(e.conv(rt.args[0], params), m)
	case "tuple":
		return ty.NewTup(args()...)
	case "array":
		return ty.NewArrayUsize(e.conv(rt.args[0], params), rt.len)
	case "slice":
		return ty.NewSlice(e.conv(rt.args[0], params))
	case "dyn":
		eps := []ty.ExistentialPredicate{{Kind: ty.ExTrait, Def: e.defs[rt.name]}}
		for _, x := range rt.extra {
			eps = append(eps, ty.ExistentialPredicate{Kind: ty.ExAutoTrait, Def: e.defs[x]})
		}
		return ty.NewDynamic(ty.NewExistentialPredicates(eps...))
	case "fn":
		as := args()
		abi, ok := ty.ParseAbi(rt.abi)
		if !ok {
			panic("bad abi " + rt.abi)
		}
		safety := ty.Safe
		if len(rt.extra) > 0 {
			safety = ty.Unsafe
		}
		return ty.NewFnPtr(ty.NewFnSig(as[:len(as)-1], as[len(as)-1], false, safety, abi))
	case "pat":
		b := e.conv(rt.args[0], params)
		if rt.notNull {
			return ty.NewPat(b, ty.NotNullPattern)
		}
		mn, mx := intBounds(b)
		var ps []*ty.Pattern
		for _, r := range rt.ranges {
			lo, hi := mn, mx
			if r[0] != "" {
				lo = parseIntLit(r[0])
			}
			if r[1] != "" {
				if strings.HasPrefix(r[1], "<") {
					hi = parseIntLit(r[1][1:]).Sub(base.Uint128{Lo: 1})
				} else {
					hi = parseIntLit(r[1])
				}
			}
			ps = append(ps, ty.NewRangePattern(ty.NewIntConst(b, lo), ty.NewIntConst(b, hi)))
		}
		if len(ps) == 1 {
			return ty.NewPat(b, ps[0])
		}
		return ty.NewPat(b, ty.NewOrPattern(ps...))
	}
	if p, ok := params[rt.name]; ok {
		return p
	}
	if p, ok := primTys[rt.name]; ok {
		return p
	}
	name := rt.name
	if name == "Cow" {
		name = "CowStr"
	}
	it, ok := e.items[name]
	if !ok {
		panic("unknown type " + name)
	}
	switch it.kind {
	case "type":
		return e.conv(it.alias, nil)
	case "extern":
		return ty.NewForeign(e.defs[name])
	}
	a := e.adt(name)
	var as []*ty.Ty
	if name != "CowStr" {
		as = args()
	}
	pm := map[string]*ty.Ty{}
	for i, p := range it.params {
		if i < len(as) {
			pm[p.name] = as[i]
			continue
		}
		d := e.conv(p.def, pm)
		as = append(as, d)
		pm[p.name] = d
	}
	return ty.NewAdt(a, ty.NewArgsFromTys(as...))
}

// itemTy returns the type a dump item lays out.
func (e *testEnv) itemTy(it *rsItem) *ty.Ty {
	if it.kind == "type" {
		return e.conv(it.alias, nil)
	}
	return ty.NewAdt(e.adt(it.name), ty.GenericArgs{})
}

func (e *testEnv) layoutOf(t *ty.Ty) (lay layout.TyAndLayout, err *layout.LayoutError, ice string) {
	defer func() {
		if r := recover(); r != nil {
			if x, ok := r.(*base.ICE); ok {
				ice = x.Msg
				return
			}
			ice = fmt.Sprint(r)
		}
	}()
	lay, err = e.tcx.LayoutOf(ty.FullyMonomorphized, t)
	return
}

func mustRead(t *testing.T, p string) string {
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
