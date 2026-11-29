package consteval

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/layout"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/ty"
)

// Query providers (rustc const_eval/eval_queries.rs and the providers in
// const_eval/mod.rs).

// Provide registers every provider of package consteval with middle.
func Provide() {
	middle.EvalToAllocationRawQuery.Provide(evalToAllocationRaw)
	middle.EvalToConstValueRawQuery.Provide(evalToConstValueRaw)
	middle.EvalStaticInitializerQuery.Provide(evalStaticInitializer)
	middle.EvalToValTreeQuery.Provide(evalToValTree)
	middle.ValTreeToConstValQuery.Provide(valTreeToConstVal)
	middle.TagForVariantQuery.Provide(tagForVariantProvider)
	middle.ConstCallerLocationQuery.Provide(constCallerLocation)
	middle.VtableAllocationQuery.Provide(vtableAllocation)
	middle.CheckValidityRequirementQuery.Provide(checkValidityRequirement)
}

// retryCodegenModeWithPostAnalysis reuses a PostAnalysis evaluation for a
// Codegen-mode key unless it was too generic (rustc
// retry_codegen_mode_with_postanalysis).
func retryInPostAnalysis(env ty.TypingEnv) (ty.TypingEnv, bool) {
	if env.Mode.Kind != ty.TypingCodegen {
		return env, false
	}
	return ty.TypingEnv{Mode: ty.PostAnalysis, ParamEnv: env.ParamEnv}, true
}

func evalToAllocationRaw(tcx *middle.Ctxt, key mir.GlobalIdInEnv) mir.EvalToAllocationResult {
	if pa, ok := retryInPostAnalysis(key.Env); ok {
		r := middle.EvalToAllocationRawQuery.Get(tcx, mir.GlobalIdInEnv{Env: pa, Id: key.Id})
		if r.Err == nil || r.Err.Kind != mir.TooGeneric {
			return r
		}
	}
	if !key.Id.Promoted.IsSome() && tcx.IsStatic(key.Id.Instance.DefId()) {
		base.Bugf("consteval: eval_to_allocation_raw on static %v; use eval_static_initializer", key.Id.Instance.DefId())
	}
	var res mir.ConstAlloc
	err := catch(func() {
		ecx, mp, lay := evalGlobal(tcx, key.Id, key.Env)
		_ = ecx
		res = mir.ConstAlloc{AllocId: mp.ptr.Prov.AllocId(), Ty: lay.Ty}
	})
	return mir.EvalToAllocationResult{Alloc: res, Err: err}
}

func evalToConstValueRaw(tcx *middle.Ctxt, key mir.GlobalIdInEnv) mir.EvalToConstValueResult {
	if pa, ok := retryInPostAnalysis(key.Env); ok {
		r := middle.EvalToConstValueRawQuery.Get(tcx, mir.GlobalIdInEnv{Env: pa, Id: key.Id})
		if r.Err == nil || r.Err.Kind != mir.TooGeneric {
			return r
		}
	}
	a := middle.EvalToAllocationRawQuery.Get(tcx, key)
	if a.Err != nil {
		return mir.EvalToConstValueResult{Err: a.Err}
	}
	var v mir.ConstValue
	err := catch(func() {
		ecx := newInterp(tcx, key.Env, tcx.DefSpan(key.Id.Instance.DefId()), false)
		lay := ecx.layoutOf(a.Alloc.Ty)
		v = ecx.opToConst(memOp(mplace{ptr: mir.Pointer{Prov: mir.ProvenanceOf(a.Alloc.AllocId)}}, lay))
	})
	return mir.EvalToConstValueResult{Value: v, Err: err}
}

func evalStaticInitializer(tcx *middle.Ctxt, def base.DefId) mir.EvalStaticInitializerResult {
	var alloc *mir.Allocation
	err := catch(func() {
		ecx := newInterp(tcx, ty.FullyMonomorphized, tcx.DefSpan(def), true)
		ecx.staticDef = def
		alloc = ecx.evalStatic(mir.GlobalId{Instance: ty.Instance{Def: ty.Item(def)}})
	})
	return mir.EvalStaticInitializerResult{Alloc: alloc, Err: err}
}

// evalGlobal evaluates a const, anon/inline const or promoted and interns
// the result (rustc eval_in_interpreter for ConstAlloc).
func evalGlobal(tcx *middle.Ctxt, cid mir.GlobalId, env ty.TypingEnv) (*interp, mplace, layout.TyAndLayout) {
	def := cid.Instance.DefId()
	isStatic := tcx.IsStatic(def)
	ecx := newInterp(tcx, env, tcx.DefSpan(def), isStatic)
	body, bi := ecx.globalBody(cid)
	lay := ecx.globalLayout(bi, body)
	kind := internConst
	if cid.Promoted.IsSome() {
		kind = internPromoted
	}
	mp := mplace{ptr: ecx.allocate(uint64(lay.Size), lay.Align.Bytes(), memStack)}
	ecx.runGlobal(bi, mp, lay)
	ecx.internRecursive(kind, mp.ptr.Prov.AllocId(), lay.Ty)
	return ecx, mp, lay
}

// evalStatic evaluates the initializer of ecx.staticDef into the static's
// own allocation and returns its interned memory.
func (ecx *interp) evalStatic(cid mir.GlobalId) *mir.Allocation {
	def := cid.Instance.DefId()
	body, bi := ecx.globalBody(cid)
	lay := ecx.globalLayout(bi, body)
	id := ecx.tcx.AllocMap().ReserveAndSetStaticAlloc(def)
	ecx.mem.allocs[id] = newAllocation(uint64(lay.Size), lay.Align.Bytes(), memStack)
	mp := mplace{ptr: mir.Pointer{Prov: mir.ProvenanceOf(id)}}
	ecx.runGlobal(bi, mp, lay)
	kind := internStatic
	if ecx.tcx.IsMutableStatic(def) {
		kind = internStaticMut
	}
	return ecx.internRecursive(kind, id, lay.Ty)
}

func (ecx *interp) globalBody(cid mir.GlobalId) (*mir.Body, *bodyInfo) {
	def := cid.Instance.DefId()
	var body *mir.Body
	if p, ok := cid.Promoted.Get(); ok {
		ps := ecx.tcx.PromotedMir(def)
		if int(p) >= len(ps) {
			base.Bugf("consteval: promoted %d of %v out of range", p, def)
		}
		body = ps[p]
	} else {
		body = ecx.loadMir(cid.Instance)
	}
	if body.ArgCount != 0 {
		base.Bugf("consteval: evaluating body with arguments as a constant (%v)", def)
	}
	return body, ecx.bodyInfoFor(cid.Instance, cid.Promoted, body)
}

func (ecx *interp) globalLayout(bi *bodyInfo, body *mir.Body) layout.TyAndLayout {
	t := body.ReturnTy()
	if bi.inst.Def.HasPolymorphicMirBody() {
		t = ty.Instantiate(t, bi.inst.Args)
	}
	if t.HasParam() {
		ecx.throwTooGeneric()
	}
	t = ecx.monoTy(bi, t)
	lay := ecx.layoutOf(t)
	if lay.IsUnsized() {
		base.Bugf("consteval: unsized constant of type %v", t)
	}
	return lay
}

// runGlobal executes a global's body with its return place at mp.
func (ecx *interp) runGlobal(bi *bodyInfo, mp mplace, lay layout.TyAndLayout) {
	ecx.pushFrame(bi, memPlace(mp, lay), mir.NoBlock, true)
	ecx.run(0)
}

// opToConst turns an interned value into a ConstValue (rustc op_to_const):
// ZSTs are ZeroSized, values of initialized Scalar layout are Scalar, and
// everything else stays Indirect in its allocation.
func (ecx *interp) opToConst(op opTy) mir.ConstValue {
	if op.lay.IsZST() || (op.lay.IsSized() && op.lay.Size == 0) {
		return mir.ZeroSizedValue
	}
	if op.lay.BackendRepr.Kind == layout.ReprScalar && !op.lay.BackendRepr.A.Union {
		imm := ecx.readImmediate(op)
		return mir.ScalarValue(imm.a)
	}
	if op.isImm {
		imm := op.imm
		if imm.kind == immPair {
			p := imm.a.ToPointer()
			if p.Prov == 0 || p.Offset != 0 {
				base.Bugf("consteval: op_to_const on a scalar pair not pointing to the start of an allocation")
			}
			return mir.SliceValue(p.Prov.AllocId(), ecx.scalarInt(imm.b).Data().Lo)
		}
		base.Bugf("consteval: op_to_const on %v immediate", op.lay.Ty)
	}
	return mir.IndirectValue(op.mp.ptr.Prov.AllocId(), op.mp.ptr.Offset)
}

func tagForVariantProvider(tcx *middle.Ctxt, key middle.TagForVariantKey) middle.OptScalarInt {
	var r middle.OptScalarInt
	err := catch(func() {
		ecx := newInterp(tcx, key.Env, base.Span{}, false)
		l := ecx.layoutOf(key.Ty)
		tag, _, ok := ecx.tagForVariant(l, key.Variant)
		r = middle.OptScalarInt{Value: tag, OK: ok}
	})
	if err != nil {
		base.Bugf("consteval: tag_for_variant(%v, %d): %v", key.Ty, key.Variant, err)
	}
	return r
}

// constCallerLocation builds a `&'static core::panic::Location<'static>`
// (rustc const_caller_location_provider / alloc_caller_location).
func constCallerLocation(tcx *middle.Ctxt, key middle.CallerLocationKey) mir.ConstValue {
	var v mir.ConstValue
	err := catch(func() {
		ecx := newInterp(tcx, ty.FullyMonomorphized, base.Span{}, false)
		v = ecx.allocCallerLocation(key.File, key.Line, key.Col)
	})
	if err != nil {
		base.Bugf("consteval: const_caller_location: %v", err)
	}
	return v
}

func (ecx *interp) allocCallerLocation(file string, line, col uint32) mir.ConstValue {
	fileID := ecx.allocateBytesGlobal(append([]byte(file), 0))
	locTy := ecx.tcx.TypeOf(ecx.tcx.RequireLangItem(middle.LangItemPanicLocation, base.Span{}))
	lay := ecx.layoutOf(locTy)
	p := ecx.allocate(uint64(lay.Size), lay.Align.Bytes(), memCallerLocation)
	mp := mplace{ptr: p}
	fileImm := immFromPair(ptrScalar(mir.Pointer{Prov: mir.ProvenanceOf(fileID)}), scalarFromUsize(uint64(len(file))))
	f0, l0 := ecx.projectFieldMem(mp, lay, 0)
	ecx.writeImmToMem(fileImm, f0, l0)
	f1, l1 := ecx.projectFieldMem(mp, lay, 1)
	ecx.writeImmToMem(immFromScalar(scalarFromUint(base.U128From64(uint64(line)), 4)), f1, l1)
	f2, l2 := ecx.projectFieldMem(mp, lay, 2)
	ecx.writeImmToMem(immFromScalar(scalarFromUint(base.U128From64(uint64(col)), 4)), f2, l2)
	ecx.internRecursive(internConst, p.Prov.AllocId(), locTy)
	return mir.ScalarValue(ptrScalar(p))
}
