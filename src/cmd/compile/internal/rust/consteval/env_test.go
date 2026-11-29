package consteval

import (
	"fmt"
	"sync/atomic"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/layout/compute"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/session"
	"cmd/compile/internal/rust/ty"
)

// A hand-built compilation for the interpreter tests: definitions are
// created directly in the definition table, MIR bodies are built with a
// small DSL, layouts come from the real layout providers, and every other
// query the interpreter needs is answered from the env's maps.

func init() {
	compute.Register()
	Provide()
}

var envCount atomic.Int32

type testEnv struct {
	t        *testing.T
	tcx      *middle.Ctxt
	root     base.DefId
	typeOf   map[base.DefId]*ty.Ty
	adts     map[base.DefId]*ty.AdtDef
	generics map[base.DefId]*ty.Generics
	sigs     map[base.DefId]*ty.FnSig
	bodies   map[base.DefId]*mir.Body
	promoted map[base.DefId][]*mir.Body
	shims    map[ty.InstanceKind]*mir.Body
	intr     map[base.DefId]*ty.IntrinsicDef
	attrs    map[base.DefId]*middle.CodegenFnAttrs
	vtables  map[ty.TraitRef][]middle.VtblEntry
	// resolve overrides instance resolution for a def.
	resolve   map[base.DefId]func(args ty.GenericArgs) (ty.Instance, bool)
	needsDrop map[*ty.Ty]bool
	notFreeze map[*ty.Ty]bool
	langs     *middle.LangItems
	dropGlue  base.DefId
}

func newTestEnv(t *testing.T) *testEnv {
	n := int(envCount.Add(1))
	g := &session.Graph{}
	for i := 0; i <= n; i++ {
		g.Crates = append(g.Crates, &session.Crate{Num: base.CrateNum(i), Name: fmt.Sprintf("test%d", i)})
	}
	sm := base.NewSourceMap()
	tcx := middle.New(&session.Session{Graph: g, Sources: sm})
	e := &testEnv{
		t: t, tcx: tcx, root: tcx.CreateCrateRoot(base.CrateNum(n), base.Span{}),
		typeOf: map[base.DefId]*ty.Ty{}, adts: map[base.DefId]*ty.AdtDef{}, generics: map[base.DefId]*ty.Generics{},
		sigs: map[base.DefId]*ty.FnSig{}, bodies: map[base.DefId]*mir.Body{}, promoted: map[base.DefId][]*mir.Body{},
		shims: map[ty.InstanceKind]*mir.Body{}, intr: map[base.DefId]*ty.IntrinsicDef{}, attrs: map[base.DefId]*middle.CodegenFnAttrs{},
		vtables: map[ty.TraitRef][]middle.VtblEntry{}, resolve: map[base.DefId]func(ty.GenericArgs) (ty.Instance, bool){},
		needsDrop: map[*ty.Ty]bool{}, notFreeze: map[*ty.Ty]bool{}, langs: middle.NewLangItems(),
	}
	e.dropGlue = e.def(e.root, "drop_glue", base.DefFn)
	e.langs.Set(middle.LangItemDropGlue, e.dropGlue)

	empty := ty.NewGenerics(base.NoDef, 0, nil, false)
	middle.TypeOfQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) *ty.Ty {
		if t := e.typeOf[d]; t != nil {
			return t
		}
		base.Bugf("test: no type_of(%v)", d)
		return nil
	})
	middle.AdtDefQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) *ty.AdtDef { return e.adts[d] })
	middle.GenericsOfQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) *ty.Generics {
		if g := e.generics[d]; g != nil {
			return g
		}
		return empty
	})
	middle.FnSigQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) *ty.FnSig {
		if s := e.sigs[d]; s != nil {
			return s
		}
		return ty.NewFnSig(nil, ty.Types.Unit, false, ty.Safe, ty.AbiRust)
	})
	middle.MirForCtfeQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) *mir.Body {
		if b := e.bodies[d]; b != nil {
			return b
		}
		base.Bugf("test: no MIR for %v", d)
		return nil
	})
	middle.OptimizedMirQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) *mir.Body { return e.bodies[d] })
	middle.IsCtfeMirAvailableQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) bool { return e.bodies[d] != nil })
	middle.PromotedMirQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) []*mir.Body { return e.promoted[d] })
	middle.MirShimsQuery.ProvideFor(tcx, func(_ *middle.Ctxt, k ty.InstanceKind) *mir.Body {
		if b := e.shims[k]; b != nil {
			return b
		}
		base.Bugf("test: no shim for %+v", k)
		return nil
	})
	middle.IntrinsicQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) *ty.IntrinsicDef { return e.intr[d] })
	middle.CodegenFnAttrsQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) *middle.CodegenFnAttrs {
		if a := e.attrs[d]; a != nil {
			return a
		}
		return &middle.CodegenFnAttrs{}
	})
	middle.LangItemsQuery.ProvideFor(tcx, func(*middle.Ctxt, struct{}) *middle.LangItems { return e.langs })
	middle.VtableEntriesQuery.ProvideFor(tcx, func(_ *middle.Ctxt, tr ty.TraitRef) []middle.VtblEntry {
		if v, ok := e.vtables[tr]; ok {
			return v
		}
		base.Bugf("test: no vtable entries for %v", tr)
		return nil
	})
	middle.TypeIdHashQuery.ProvideFor(tcx, func(_ *middle.Ctxt, t *ty.Ty) base.Uint128 {
		return base.Uint128{Hi: uint64(t.ID()) * 0x9e3779b97f4a7c15, Lo: uint64(t.ID())*0xc2b2ae3d27d4eb4f + 1}
	})
	middle.ResolveInstanceRawQuery.ProvideFor(tcx, func(_ *middle.Ctxt, in middle.InstanceInput) middle.ResolveInstanceResult {
		if f := e.resolve[in.Def]; f != nil {
			i, ok := f(in.Args)
			return middle.ResolveInstanceResult{Instance: i, OK: ok}
		}
		if in.Def == e.dropGlue {
			t := in.Args.TypeAt(0)
			if !e.needsDrop[t] {
				return middle.ResolveInstanceResult{Instance: ty.Instance{Def: ty.InstanceKind{Tag: ty.InstDropGlue, Def: in.Def}, Args: in.Args}, OK: true}
			}
			return middle.ResolveInstanceResult{Instance: ty.Instance{Def: ty.InstanceKind{Tag: ty.InstDropGlue, Def: in.Def, Ty: t}, Args: in.Args}, OK: true}
		}
		if in.Args.HasParam() {
			return middle.ResolveInstanceResult{}
		}
		if e.intr[in.Def] != nil {
			return middle.ResolveInstanceResult{Instance: ty.Instance{Def: ty.InstanceKind{Tag: ty.InstIntrinsic, Def: in.Def}, Args: in.Args}, OK: true}
		}
		return middle.ResolveInstanceResult{Instance: ty.NewInstance(in.Def, in.Args), OK: true}
	})
	middle.NeedsDropRawQuery.ProvideFor(tcx, func(_ *middle.Ctxt, in middle.TyInput) bool { return e.needsDrop[in.Ty] })
	middle.IsFreezeRawQuery.ProvideFor(tcx, func(_ *middle.Ctxt, in middle.TyInput) bool { return !e.notFreeze[in.Ty] })
	middle.IsSizedRawQuery.ProvideFor(tcx, func(tcx *middle.Ctxt, in middle.TyInput) bool {
		switch tcx.StructTailForCodegen(in.Ty, in.Env).Kind() {
		case ty.Str, ty.Slice, ty.Dynamic, ty.Foreign:
			return false
		}
		return true
	})
	middle.AdtSizednessConstraintQuery.ProvideFor(tcx, func(tcx *middle.Ctxt, k middle.SizednessKey) *ty.Ty {
		a := e.adts[k.Adt]
		if !a.IsStruct() {
			return nil
		}
		fs := a.Variants[0].Fields
		if len(fs) == 0 {
			return nil
		}
		return tcx.TypeOf(fs[len(fs)-1].Did)
	})
	middle.ParamEnvNormalizedForPostAnalysisQuery.ProvideFor(tcx, func(*middle.Ctxt, base.DefId) ty.ParamEnv { return ty.EmptyParamEnv })
	middle.ParamEnvQuery.ProvideFor(tcx, func(*middle.Ctxt, base.DefId) ty.ParamEnv { return ty.EmptyParamEnv })
	return e
}

var nameSeq atomic.Int64

// def creates a definition under parent.
func (e *testEnv) def(parent base.DefId, name string, k base.DefKind) base.DefId {
	kind := ty.DPValueNs
	switch k {
	case base.DefStruct, base.DefEnum, base.DefUnion, base.DefTrait, base.DefVariant:
		kind = ty.DPTypeNs
	case base.DefAnonConst:
		return e.tcx.CreateDef(parent, ty.DefPathData{Kind: ty.DPAnonConst}, middle.DefData{Kind: k})
	}
	return e.tcx.CreateDef(parent, ty.DefPathData{Kind: kind, Name: name}, middle.DefData{Kind: k})
}

// --- ADTs ---

type fieldSpec struct {
	name string
	t    *ty.Ty
}

type variantSpec struct {
	name   string
	fields []fieldSpec
	discr  *base.Uint128
}

func fs(ts ...*ty.Ty) []fieldSpec {
	out := make([]fieldSpec, len(ts))
	for i, t := range ts {
		out[i] = fieldSpec{fmt.Sprintf("f%d", i), t}
	}
	return out
}

// adt defines an ADT with the given number of type parameters (named T0,
// T1...); field types may refer to ty.NewParam(i, "Ti").
func (e *testEnv) adt(name string, kind ty.AdtKind, nparams int, repr ty.ReprOptions, flags ty.AdtFlags, vs ...variantSpec) *ty.AdtDef {
	dk := map[ty.AdtKind]base.DefKind{ty.AdtStruct: base.DefStruct, ty.AdtEnum: base.DefEnum, ty.AdtUnion: base.DefUnion}[kind]
	did := e.def(e.root, name, dk)
	if nparams > 0 {
		var own []ty.GenericParamDef
		for i := range nparams {
			n := fmt.Sprintf("T%d", i)
			p := e.tcx.CreateDef(did, ty.DefPathData{Kind: ty.DPTypeNs, Name: n}, middle.DefData{Kind: base.DefTyParam})
			own = append(own, ty.GenericParamDef{Name: n, Def: p, Index: uint32(i), Kind: ty.TypeParamKind})
		}
		e.generics[did] = ty.NewGenerics(base.NoDef, 0, own, false)
	}
	var defs []ty.VariantDef
	var off uint32
	for _, v := range vs {
		vd := ty.VariantDef{Def: did, Name: v.name, Discr: ty.VariantDiscr{Kind: ty.DiscrRelative, Offset: off}}
		if kind == ty.AdtEnum {
			vd.Def = e.def(did, v.name, base.DefVariant)
		}
		if v.discr != nil {
			c := e.def(vd.Def, "", base.DefAnonConst)
			val := *v.discr
			e.typeOf[c] = (&repr).DiscrType().ToTy()
			b := e.newBody(c, e.typeOf[c])
			b.block(ret(), asg(pl(0), use(cbits(val, e.typeOf[c]))))
			b.done()
			vd.Discr = ty.VariantDiscr{Kind: ty.DiscrExplicit, Def: c}
			off = 0
		}
		off++
		for _, f := range v.fields {
			fd := e.def(vd.Def, f.name, base.DefField)
			e.typeOf[fd] = f.t
			vd.Fields = append(vd.Fields, ty.FieldDef{Did: fd, Name: f.name})
		}
		defs = append(defs, vd)
	}
	a := ty.NewAdtDef(did, kind, defs, repr, flags)
	e.adts[did] = a
	e.typeOf[did] = ty.NewAdt(a, e.identity(did))
	return a
}

func (e *testEnv) identity(def base.DefId) ty.GenericArgs {
	g := e.generics[def]
	if g == nil {
		return ty.GenericArgs{}
	}
	var as []*ty.Ty
	for _, p := range g.OwnParams {
		as = append(as, ty.NewParam(p.Index, p.Name))
	}
	return ty.NewArgsFromTys(as...)
}

func adtTy(a *ty.AdtDef, args ...*ty.Ty) *ty.Ty { return ty.NewAdt(a, ty.NewArgsFromTys(args...)) }

// --- items ---

// newConst creates a const item of type t and starts its body.
func (e *testEnv) newConst(t *ty.Ty) (base.DefId, *fb) {
	d := e.def(e.root, fmt.Sprintf("C%d", nameSeq.Add(1)), base.DefConst)
	e.typeOf[d] = t
	return d, e.newBody(d, t)
}

// newStatic creates a static item of type t and starts its body.
func (e *testEnv) newStatic(t *ty.Ty, mut bool) (base.DefId, *fb) {
	d := e.tcx.CreateDef(e.root, ty.DefPathData{Kind: ty.DPValueNs, Name: fmt.Sprintf("S%d", nameSeq.Add(1))}, middle.DefData{Kind: base.DefStatic, StaticMut: mut})
	e.typeOf[d] = t
	return d, e.newBody(d, t)
}

// newFn creates a fn item with signature (args) -> ret and starts its body.
func (e *testEnv) newFn(name string, ret *ty.Ty, args ...*ty.Ty) (base.DefId, *fb) {
	d := e.def(e.root, name, base.DefFn)
	e.sigs[d] = ty.NewFnSig(args, ret, false, ty.Safe, ty.AbiRust)
	e.typeOf[d] = ty.NewFnDef(d, ty.GenericArgs{})
	return d, e.newBody(d, ret, args...)
}

// newIntrinsic declares the intrinsic name with the given signature.
func (e *testEnv) newIntrinsic(name string, nparams int, ret *ty.Ty, args ...*ty.Ty) base.DefId {
	d := e.def(e.root, name, base.DefFn)
	e.intr[d] = &ty.IntrinsicDef{Name: name, MustBeOverridden: true}
	e.sigs[d] = ty.NewFnSig(args, ret, false, ty.Safe, ty.AbiRust)
	if nparams > 0 {
		var own []ty.GenericParamDef
		for i := range nparams {
			n := fmt.Sprintf("T%d", i)
			p := e.tcx.CreateDef(d, ty.DefPathData{Kind: ty.DPTypeNs, Name: n}, middle.DefData{Kind: base.DefTyParam})
			own = append(own, ty.GenericParamDef{Name: n, Def: p, Index: uint32(i), Kind: ty.TypeParamKind})
		}
		e.generics[d] = ty.NewGenerics(base.NoDef, 0, own, false)
	}
	return d
}

// fnOperand returns the constant operand naming fn def with args.
func fnOperand(def base.DefId, args ...ty.GenericArg) mir.Operand {
	return mir.ZeroSizedConstant(ty.NewFnDef(def, ty.NewArgs(args...)), base.Span{})
}

// --- evaluation ---

func gid(def base.DefId) mir.GlobalIdInEnv {
	return mir.GlobalIdInEnv{Env: ty.FullyMonomorphized, Id: mir.GlobalId{Instance: ty.NewInstance(def, ty.GenericArgs{})}}
}

// eval evaluates const def to a ConstValue, failing the test on error.
func (e *testEnv) eval(def base.DefId) mir.ConstValue {
	e.t.Helper()
	r := middle.EvalToConstValueRawQuery.Get(e.tcx, gid(def))
	if r.Err != nil {
		e.t.Fatalf("evaluating %v: %v (%s)", def, r.Err, r.Err.Msg)
	}
	return r.Value
}

// evalErr evaluates const def and returns its error.
func (e *testEnv) evalErr(def base.DefId) *mir.ErrorHandled {
	e.t.Helper()
	return middle.EvalToConstValueRawQuery.Get(e.tcx, gid(def)).Err
}

// evalBytes evaluates const def to memory and returns its bytes.
func (e *testEnv) evalAlloc(def base.DefId) (mir.AllocId, *mir.Allocation) {
	e.t.Helper()
	r := middle.EvalToAllocationRawQuery.Get(e.tcx, gid(def))
	if r.Err != nil {
		e.t.Fatalf("evaluating %v: %v (%s)", def, r.Err, r.Err.Msg)
	}
	return r.Alloc.AllocId, e.tcx.GlobalAlloc(r.Alloc.AllocId).Memory
}

// --- MIR builder ---

type fb struct {
	e    *testEnv
	def  base.DefId
	body *mir.Body
}

func (e *testEnv) newBody(def base.DefId, ret *ty.Ty, args ...*ty.Ty) *fb {
	locals := []mir.LocalDecl{mir.NewLocalDecl(ret, base.Span{})}
	for _, a := range args {
		locals = append(locals, mir.NewLocalDecl(a, base.Span{}))
	}
	b := mir.NewBody(mir.ItemSource(def), nil, []mir.SourceScopeData{{ParentScope: mir.NoSourceScope, InlinedParentScope: mir.NoSourceScope}}, locals, len(args), nil, base.Span{}, nil)
	return &fb{e: e, def: def, body: b}
}

func (f *fb) tmp(t *ty.Ty) mir.Local {
	f.body.LocalDecls = append(f.body.LocalDecls, mir.NewLocalDecl(t, base.Span{}))
	return mir.Local(len(f.body.LocalDecls) - 1)
}

// block appends a block; blocks are numbered in creation order.
func (f *fb) block(k mir.TerminatorKind, stmts ...mir.Statement) mir.BasicBlock {
	return f.body.BasicBlocks.Push(mir.BasicBlockData{Statements: stmts, Terminator: &mir.Terminator{Kind: k}})
}

// next returns the index the next block will get.
func (f *fb) next() mir.BasicBlock { return mir.BasicBlock(f.body.BasicBlocks.Len()) }

// done registers the body as def's MIR.
func (f *fb) done() *mir.Body {
	f.body.IsPolymorphic = f.body.HasParam()
	f.e.bodies[f.def] = f.body
	return f.body
}

var srcInfo mir.SourceInfo

func asg(p mir.Place, rv mir.Rvalue) mir.Statement { return mir.NewAssign(srcInfo, p, rv) }
func live(l mir.Local) mir.Statement               { return mir.NewStorageLive(srcInfo, l) }
func dead(l mir.Local) mir.Statement               { return mir.NewStorageDead(srcInfo, l) }
func pl(l mir.Local) mir.Place                     { return mir.PlaceFromLocal(l) }
func fld(p mir.Place, i int, t *ty.Ty) mir.Place {
	return p.ProjectDeeper(mir.FieldElem(mir.FieldIdx(i), t))
}
func deref(p mir.Place) mir.Place                   { return p.Deref() }
func idx(p mir.Place, l mir.Local) mir.Place        { return p.ProjectDeeper(mir.IndexElem(l)) }
func cp(p mir.Place) mir.Operand                    { return mir.CopyOf(p) }
func mv(p mir.Place) mir.Operand                    { return mir.MoveOf(p) }
func use(op mir.Operand) mir.Rvalue                 { return &mir.Use{Operand: op} }
func bin(op mir.BinOp, a, b mir.Operand) mir.Rvalue { return &mir.BinaryOp{Op: op, Lhs: a, Rhs: b} }
func un(op mir.UnOp, a mir.Operand) mir.Rvalue      { return &mir.UnaryOp{Op: op, Operand: a} }
func ref(p mir.Place) mir.Rvalue                    { return &mir.Ref{Kind: mir.BorrowShared, Place: p} }
func refMut(p mir.Place) mir.Rvalue                 { return &mir.Ref{Kind: mir.BorrowMut, Place: p} }
func rawPtr(p mir.Place) mir.Rvalue                 { return &mir.RawPtr{Kind: mir.RawPtrConst, Place: p} }
func cast(k mir.CastKindTag, op mir.Operand, t *ty.Ty) mir.Rvalue {
	return &mir.Cast{Kind: mir.SimpleCast(k), Operand: op, Ty: t}
}
func coerce(c ty.PointerCoercionKind, op mir.Operand, t *ty.Ty) mir.Rvalue {
	return &mir.Cast{Kind: mir.PointerCoercionCast(ty.PointerCoercion{Kind: c}, mir.CoercionImplicit), Operand: op, Ty: t}
}
func tuple(ops ...mir.Operand) mir.Rvalue {
	return &mir.Aggregate{Kind: &mir.AggregateKind{Kind: mir.AggTuple, ActiveField: mir.NoField}, Operands: ops}
}
func array(elem *ty.Ty, ops ...mir.Operand) mir.Rvalue {
	return &mir.Aggregate{Kind: &mir.AggregateKind{Kind: mir.AggArray, Ty: elem, ActiveField: mir.NoField}, Operands: ops}
}
func adtAgg(a *ty.AdtDef, v int, args []*ty.Ty, ops ...mir.Operand) mir.Rvalue {
	return &mir.Aggregate{Kind: &mir.AggregateKind{Kind: mir.AggAdt, Def: a.Did, Variant: mir.VariantIdx(v), Args: ty.NewArgsFromTys(args...), ActiveField: mir.NoField}, Operands: ops}
}
func ret() mir.TerminatorKind                   { return &mir.Return{} }
func gotoB(b mir.BasicBlock) mir.TerminatorKind { return &mir.Goto{Target: b} }
func call(fn mir.Operand, dest mir.Place, target mir.BasicBlock, args ...mir.Operand) mir.TerminatorKind {
	c := &mir.Call{Func: fn, Destination: dest, Target: target, Unwind: mir.UnwindActionContinue, CallSource: mir.CallNormal}
	for _, a := range args {
		c.Args = append(c.Args, mir.Spanned[mir.Operand]{Node: a})
	}
	return c
}
func switchInt(d mir.Operand, values []uint64, targets []mir.BasicBlock, otherwise mir.BasicBlock) mir.TerminatorKind {
	vs := make([]base.Uint128, len(values))
	for i, v := range values {
		vs[i] = base.U128From64(v)
	}
	return &mir.SwitchInt{Discr: d, Targets: mir.NewSwitchTargets(vs, targets, otherwise)}
}
func assertK(cond mir.Operand, msg mir.AssertKind, target mir.BasicBlock) mir.TerminatorKind {
	return &mir.Assert{Cond: cond, Expected: false, Msg: &msg, Target: target, Unwind: mir.UnwindActionContinue}
}

// sizeOf returns the byte size of a primitive scalar type.
func sizeOf(t *ty.Ty) uint8 {
	switch t.Kind() {
	case ty.Bool:
		return 1
	case ty.Char:
		return 4
	case ty.Int:
		return uint8(t.IntTy().BitWidth() / 8)
	case ty.Uint:
		return uint8(t.UintTy().BitWidth() / 8)
	case ty.Float:
		return uint8(t.FloatTy().BitWidth() / 8)
	case ty.Pat:
		return sizeOf(t.Elem())
	}
	return 8
}

func cbits(v base.Uint128, t *ty.Ty) mir.Operand {
	return mir.ConstFromScalar(t, mir.Scalar{Int: ty.NewScalarInt(v, sizeOf(t))}, base.Span{})
}

func cint(v int64, t *ty.Ty) mir.Operand { return cbits(base.U128FromI64(v), t) }

func cbool(b bool) mir.Operand { return mir.ConstantOf(&mir.ConstOperand{Const: mir.BoolConst(b)}) }

func cunit() mir.Operand { return mir.ZeroSizedConstant(ty.Types.Unit, base.Span{}) }

// scalarOf returns the scalar of a Scalar const value.
func scalarOf(t *testing.T, v mir.ConstValue) mir.Scalar {
	t.Helper()
	s, ok := v.TryToScalar()
	if !ok {
		t.Fatalf("value %+v is not a scalar", v)
	}
	return s
}

func intOf(t *testing.T, v mir.ConstValue) base.Uint128 {
	t.Helper()
	s := scalarOf(t, v)
	if s.IsPtr {
		t.Fatalf("value %+v is a pointer", v)
	}
	return s.Int.Data()
}
