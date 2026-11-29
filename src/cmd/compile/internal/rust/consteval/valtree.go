package consteval

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/layout"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/ty"
)

// Value trees (rustc const_eval/valtrees.rs): the type-level form of
// constants used by const generics and patterns.

// valtreeMaxNodes is rustc's VALTREE_MAX_NODES.
const valtreeMaxNodes = 100000

// valtreeNonSupported aborts valtree creation for a type without a value
// tree form (rustc ValTreeCreationError::NonSupportedType).
type valtreeNonSupported struct{ t *ty.Ty }

func evalToValTree(tcx *middle.Ctxt, key mir.GlobalIdInEnv) mir.EvalToValTreeResult {
	a := middle.EvalToAllocationRawQuery.Get(tcx, key)
	if a.Err != nil {
		return mir.EvalToValTreeResult{Err: a.Err}
	}
	var res mir.EvalToValTreeResult
	err := catch(func() {
		defer func() {
			if r := recover(); r != nil {
				ns, ok := r.(valtreeNonSupported)
				if !ok {
					panic(r)
				}
				res.NonSupportedTy = ns.t
			}
		}()
		ecx := newInterp(tcx, key.Env, tcx.DefSpan(key.Id.Instance.DefId()), false)
		lay := ecx.layoutOf(a.Alloc.Ty)
		b := &valtreeBuilder{ecx: ecx, visited: make(map[vtKey]bool)}
		res.ValTree = b.build(mplace{ptr: mir.Pointer{Prov: mir.ProvenanceOf(a.Alloc.AllocId)}}, lay)
	})
	if err != nil {
		return mir.EvalToValTreeResult{Err: err}
	}
	return res
}

// vtKey identifies a typed place for cycle detection (rustc's visited
// set of MPlaceTy).
type vtKey struct {
	mp mplace
	t  *ty.Ty
}

type valtreeBuilder struct {
	ecx     *interp
	nodes   int
	visited map[vtKey]bool
}

// build converts the value at mp to a value tree (rustc
// const_to_valtree_inner).
func (b *valtreeBuilder) build(mp mplace, l layout.TyAndLayout) ty.ValTree {
	ecx := b.ecx
	key := vtKey{mp, l.Ty}
	if b.visited[key] {
		ecx.throwf("constant contains a cycle and cannot be used as a const generic")
	}
	if b.nodes >= valtreeMaxNodes {
		ecx.throwf("maximum number of nodes exceeded in constant")
	}
	t := l.Ty
	switch t.Kind() {
	case ty.FnDef:
		b.nodes++
		return ty.ZSTValTree
	case ty.Bool, ty.Int, ty.Uint, ty.Float, ty.Char:
		b.nodes++
		return ty.LeafValTree(ecx.readIntOp(memOp(mp, l)))
	case ty.Pat:
		return b.build(mp, ecx.layoutOf(t.Elem()))
	case ty.RawPtr:
		imm := ecx.readImmediate(memOp(mp, l))
		if imm.kind == immPair || imm.a.IsPtr {
			panic(valtreeNonSupported{t})
		}
		b.nodes++
		return ty.LeafValTree(imm.a.Int)
	case ty.Ref:
		dmp, dl := ecx.deref(memOp(mp, l))
		b.visited[key] = true
		v := b.build(dmp, dl)
		delete(b.visited, key)
		return v
	case ty.Str, ty.Slice, ty.Array:
		n := ecx.lenOf(mp, l)
		el := ecx.elemLayout(l)
		elems := make([]*ty.Const, n)
		b.visited[key] = true
		for i := uint64(0); i < n; i++ {
			emp := mplace{ptr: wrappingOffset(mp.ptr, uint64(el.Size)*i)}
			elems[i] = ty.NewValueConst(el.Ty, b.build(emp, el))
		}
		delete(b.visited, key)
		if n == 0 {
			b.nodes++
		}
		return ty.BranchValTree(elems...)
	case ty.Tuple:
		return b.branches(mp, l, t.TupleFields().Len(), -1)
	case ty.Adt:
		a := t.AdtDef()
		if a.IsUnion() {
			panic(valtreeNonSupported{t})
		}
		v := ecx.readDiscriminant(memOp(mp, l))
		variant := -1
		if a.IsEnum() {
			variant = int(v)
		}
		return b.branches(mp, l, len(a.Variants[v].Fields), variant)
	}
	panic(valtreeNonSupported{t})
}

func (b *valtreeBuilder) branches(mp mplace, l layout.TyAndLayout, n, variant int) ty.ValTree {
	ecx := b.ecx
	vl := l
	var out []*ty.Const
	if variant >= 0 {
		vl = ecx.variantLayout(l, variant)
		out = append(out, ty.NewValueConst(ty.Types.U32, ty.LeafValTree(ty.NewScalarInt(base.U128From64(uint64(variant)), 4))))
	}
	key := vtKey{mp, l.Ty}
	b.visited[key] = true
	for i := range n {
		fmp, fl := ecx.projectFieldMem(mp, vl, i)
		out = append(out, ty.NewValueConst(fl.Ty, b.build(fmp, fl)))
	}
	delete(b.visited, key)
	if len(out) == 0 {
		b.nodes++
	}
	return ty.BranchValTree(out...)
}

func valTreeToConstVal(tcx *middle.Ctxt, c *ty.Const) mir.ConstValue {
	var v mir.ConstValue
	err := catch(func() {
		ecx := newInterp(tcx, ty.FullyMonomorphized, base.Span{}, false)
		v = ecx.valtreeToConstValue(c.Ty(), c.ValTree())
	})
	if err != nil {
		base.Bugf("consteval: valtree_to_const_val(%v): %v", c, err)
	}
	return v
}

// valtreeToConstValue converts a value tree of type t to a MIR value
// (rustc valtree_to_const_value).
func (ecx *interp) valtreeToConstValue(t *ty.Ty, vt ty.ValTree) mir.ConstValue {
	switch t.Kind() {
	case ty.FnDef:
		return mir.ZeroSizedValue
	case ty.Bool, ty.Int, ty.Uint, ty.Float, ty.Char, ty.RawPtr:
		return mir.ScalarValue(scalarFromInt(vt.Leaf()))
	case ty.Pat:
		return ecx.valtreeToConstValue(t.Elem(), vt)
	case ty.Ref:
		imm := ecx.valtreeToRef(vt, t.Elem())
		return ecx.opToConst(immOp(imm, ecx.layoutOf(t)))
	case ty.Tuple, ty.Array, ty.Adt:
		l := ecx.layoutOf(t)
		if l.IsZST() || (l.IsSized() && l.Size == 0) {
			return mir.ZeroSizedValue
		}
		if l.BackendRepr.Kind == layout.ReprScalar && (t.Kind() == ty.Tuple || t.AdtDef().IsStruct()) {
			for i, f := range vt.Branch() {
				fl := ecx.fieldLayout(l, i)
				if !(fl.IsSized() && fl.Size == 0) {
					return ecx.valtreeToConstValue(fl.Ty, f.ValTree())
				}
			}
			base.Bugf("consteval: no non-ZST field in scalar valtree of %v", t)
		}
		mp := ecx.createValtreePlace(l, vt)
		ecx.valtreeIntoMplace(mp, l, vt)
		ecx.internRecursive(internConst, mp.ptr.Prov.AllocId(), t)
		return ecx.opToConst(memOp(mp, l))
	}
	base.Bugf("consteval: no value tree for type %v", t)
	return mir.ConstValue{}
}

// createValtreePlace allocates memory for a value tree of layout l,
// reconstructing the length of an unsized slice/str tail.
func (ecx *interp) createValtreePlace(l layout.TyAndLayout, vt ty.ValTree) mplace {
	if l.IsSized() {
		return mplace{ptr: ecx.allocate(uint64(l.Size), l.Align.Bytes(), memStack)}
	}
	last := vt
	tail := ecx.tcx.StructTailRaw(l.Ty, func(t *ty.Ty) *ty.Ty { return t }, func() {
		br := last.Branch()
		last = br[len(br)-1].ValTree()
	})
	if k := tail.Kind(); k != ty.Slice && k != ty.Str {
		base.Bugf("consteval: unsized tail of a valtree must be a slice or str, got %v", tail)
	}
	meta := scalarFromUsize(uint64(len(last.Branch())))
	size, align, _ := ecx.sizeAndAlignFromMeta(meta, l)
	return mplace{ptr: ecx.allocate(size, align, memStack), meta: meta, hasMeta: true}
}

func (ecx *interp) valtreeToRef(vt ty.ValTree, pointee *ty.Ty) immediate {
	l := ecx.layoutOf(pointee)
	mp := ecx.createValtreePlace(l, vt)
	ecx.valtreeIntoMplace(mp, l, vt)
	ecx.internRecursive(internConst, mp.ptr.Prov.AllocId(), pointee)
	return mp.toRef()
}

// valtreeIntoMplace writes the value of a value tree to mp (rustc
// valtree_into_mplace).
func (ecx *interp) valtreeIntoMplace(mp mplace, l layout.TyAndLayout, vt ty.ValTree) {
	t := l.Ty
	switch t.Kind() {
	case ty.FnDef:
	case ty.Bool, ty.Int, ty.Uint, ty.Float, ty.Char, ty.RawPtr:
		ecx.writeImmToMem(immFromScalar(scalarFromInt(vt.Leaf())), mp, l)
	case ty.Pat:
		ecx.valtreeIntoMplace(mp, ecx.layoutOf(t.Elem()), vt)
	case ty.Ref:
		ecx.writeImmToMem(ecx.valtreeToRef(vt, t.Elem()), mp, l)
	case ty.Adt, ty.Tuple, ty.Array, ty.Str, ty.Slice:
		br := vt.Branch()
		vl := l
		variant := -1
		if t.Kind() == ty.Adt && t.AdtDef().IsEnum() {
			variant = int(br[0].ValTree().Leaf().Data().Lo)
			vl = ecx.variantLayout(l, variant)
			br = br[1:]
		}
		for i, f := range br {
			var fmp mplace
			var fl layout.TyAndLayout
			switch t.Kind() {
			case ty.Str, ty.Slice, ty.Array:
				fmp, fl = ecx.projectIndexMem(mp, l, uint64(i))
			default:
				fmp, fl = ecx.projectFieldMem(mp, vl, i)
			}
			ecx.valtreeIntoMplace(fmp, fl, f.ValTree())
		}
		if variant >= 0 {
			ecx.writeDiscriminant(mir.VariantIdx(variant), memPlace(mp, l))
		}
	default:
		base.Bugf("consteval: no value tree for type %v", t)
	}
}
