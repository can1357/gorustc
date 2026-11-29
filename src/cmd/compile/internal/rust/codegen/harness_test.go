package codegen

// Test harness: hand-built worlds (definitions, types, fn signatures, ADTs,
// MIR bodies) served through fake query providers, compiled by
// CodegenPartitions with the real layout providers, linked with cc and
// run. The builder DSL below is shared by every *_test.go file.

import (
	"bytes"
	"fmt"
	"math"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/layout/compute"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/session"
	"cmd/compile/internal/rust/traits"
	"cmd/compile/internal/rust/ty"
	"cmd/compile/internal/rust/tyutil"
)

var registerOnce sync.Once

var worldCount atomic.Int32

// world is a fake compilation.
type world struct {
	// cacheEntry, when set, supplies the instance-cache entry of each
	// item of a build (MonoItemPartitions.CacheEntries).
	cacheEntry func(mir.MonoItem) *middle.CachedItem

	t     testing.TB
	tcx   *middle.Ctxt
	krate base.CrateNum
	root  base.DefId

	mu         sync.Mutex
	typeOf     map[base.DefId]*ty.Ty
	sigs       map[base.DefId]*ty.FnSig
	adts       map[base.DefId]*ty.AdtDef
	bodies     map[base.DefId]*mir.Body
	shims      map[ty.InstanceKind]*mir.Body
	attrs      map[base.DefId]*middle.CodegenFnAttrs
	names      map[base.DefId]string
	intrinsics map[base.DefId]*ty.IntrinsicDef
	statics    map[base.DefId]*mir.Allocation
	vtables    map[middle.VtableAllocationKey]mir.AllocId
	lang       *middle.LangItems
	langDefs   map[middle.LangItem]base.DefId
	items      []mir.MonoItem
	extraObjs  []string
	allocShim  middle.AllocatorShim
	entry      base.DefId
	start      ty.Instance
	hasEntry   bool
}

// newWorld returns an empty world. Each world has its own crate number
// (ty interns ADTs by DefId).
func newWorld(t testing.TB) *world {
	registerOnce.Do(func() {
		compute.Register()
		traits.Register()
		tyutil.Provide()
		Register()
	})
	n := int(worldCount.Add(1))
	g := &session.Graph{}
	for i := 0; i <= n; i++ {
		g.Crates = append(g.Crates, &session.Crate{Num: base.CrateNum(i), Name: fmt.Sprintf("w%d", i), OverflowChecks: true, DebugAssertions: true})
	}
	g.Root = base.CrateNum(n)
	tcx := middle.New(&session.Session{Graph: g, Sources: base.NewSourceMap()})
	w := &world{
		t: t, tcx: tcx, krate: base.CrateNum(n), root: tcx.CreateCrateRoot(base.CrateNum(n), base.Span{}),
		typeOf: map[base.DefId]*ty.Ty{}, sigs: map[base.DefId]*ty.FnSig{}, adts: map[base.DefId]*ty.AdtDef{},
		bodies: map[base.DefId]*mir.Body{}, shims: map[ty.InstanceKind]*mir.Body{}, attrs: map[base.DefId]*middle.CodegenFnAttrs{},
		names: map[base.DefId]string{}, intrinsics: map[base.DefId]*ty.IntrinsicDef{}, statics: map[base.DefId]*mir.Allocation{},
		vtables: map[middle.VtableAllocationKey]mir.AllocId{}, lang: middle.NewLangItems(), langDefs: map[middle.LangItem]base.DefId{},
	}
	w.provide()
	return w
}

var noGenerics = ty.NewGenerics(base.NoDef, 0, nil, false)

func (w *world) provide() {
	tcx := w.tcx
	middle.TypeOfQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) *ty.Ty {
		w.mu.Lock()
		defer w.mu.Unlock()
		if t := w.typeOf[d]; t != nil {
			return t
		}
		base.Bugf("test: no type_of for %v", d)
		return nil
	})
	middle.FnSigQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) *ty.FnSig {
		w.mu.Lock()
		defer w.mu.Unlock()
		if s := w.sigs[d]; s != nil {
			return s
		}
		base.Bugf("test: no fn_sig for %v", d)
		return nil
	})
	middle.AdtDefQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) *ty.AdtDef {
		w.mu.Lock()
		defer w.mu.Unlock()
		if a := w.adts[d]; a != nil {
			return a
		}
		base.Bugf("test: no adt_def for %v", d)
		return nil
	})
	middle.GenericsOfQuery.ProvideFor(tcx, func(*middle.Ctxt, base.DefId) *ty.Generics { return noGenerics })
	middle.CodegenFnAttrsQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) *middle.CodegenFnAttrs {
		w.mu.Lock()
		defer w.mu.Unlock()
		if a := w.attrs[d]; a != nil {
			return a
		}
		return middle.EmptyCodegenFnAttrs
	})
	middle.LangItemsQuery.ProvideFor(tcx, func(*middle.Ctxt, struct{}) *middle.LangItems { return w.lang })
	middle.OptimizedMirQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) *mir.Body {
		w.mu.Lock()
		defer w.mu.Unlock()
		if b := w.bodies[d]; b != nil {
			return b
		}
		base.Bugf("test: no MIR for %v", d)
		return nil
	})
	middle.MirShimsQuery.ProvideFor(tcx, func(_ *middle.Ctxt, k ty.InstanceKind) *mir.Body {
		w.mu.Lock()
		defer w.mu.Unlock()
		if b := w.shims[k]; b != nil {
			return b
		}
		base.Bugf("test: no shim MIR for %+v", k)
		return nil
	})
	middle.SymbolNameQuery.ProvideFor(tcx, func(tcx *middle.Ctxt, i ty.Instance) string {
		w.mu.Lock()
		defer w.mu.Unlock()
		n, ok := w.names[i.DefId()]
		if !ok {
			n = fmt.Sprintf("def%d_%d", i.DefId().Krate, i.DefId().Index)
		}
		if i.Def.Tag != ty.InstItem {
			n = fmt.Sprintf("%s$shim%d", n, i.Def.Tag)
			if i.Def.Ty != nil {
				n = fmt.Sprintf("%s$t%d", n, i.Def.Ty.ID())
			}
		}
		if !i.Args.IsEmpty() {
			n = fmt.Sprintf("%s$a%x", n, argsHash(i.Args))
		}
		return n
	})
	middle.IntrinsicQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) *ty.IntrinsicDef {
		w.mu.Lock()
		defer w.mu.Unlock()
		return w.intrinsics[d]
	})
	middle.EvalStaticInitializerQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) mir.EvalStaticInitializerResult {
		w.mu.Lock()
		defer w.mu.Unlock()
		a := w.statics[d]
		if a == nil {
			base.Bugf("test: no initializer for static %v", d)
		}
		return mir.EvalStaticInitializerResult{Alloc: a}
	})
	middle.VtableAllocationQuery.ProvideFor(tcx, func(_ *middle.Ctxt, k middle.VtableAllocationKey) mir.AllocId {
		w.mu.Lock()
		defer w.mu.Unlock()
		if id, ok := w.vtables[k]; ok {
			return id
		}
		base.Bugf("test: no vtable for %v", k.Ty)
		return 0
	})
	middle.ConstCallerLocationQuery.ProvideFor(tcx, func(tcx *middle.Ctxt, k middle.CallerLocationKey) mir.ConstValue {
		return w.callerLocation(k)
	})
	middle.CrossCrateInlinableQuery.ProvideFor(tcx, func(*middle.Ctxt, base.DefId) bool { return false })
	middle.ParamEnvNormalizedForPostAnalysisQuery.ProvideFor(tcx, func(*middle.Ctxt, base.DefId) ty.ParamEnv { return ty.EmptyParamEnv })
}

// argsHash returns a stable hash of generic args for symbol names.
func argsHash(a ty.GenericArgs) uint64 {
	h := uint64(1469598103934665603)
	for _, s := range a.String() {
		h = (h ^ uint64(s)) * 1099511628211
	}
	return h
}

// newDef creates a definition under the crate root.
func (w *world) newDef(name string, kind base.DefKind) base.DefId {
	ns := ty.DPValueNs
	switch kind {
	case base.DefStruct, base.DefEnum, base.DefUnion, base.DefTrait, base.DefForeignTy:
		ns = ty.DPTypeNs
	}
	return w.tcx.CreateDef(w.root, ty.DefPathData{Kind: ns, Name: name}, middle.DefData{Kind: kind})
}

// fnDecl declares a function item with a signature; its symbol is name.
func (w *world) fnDecl(name string, abi ty.Abi, out *ty.Ty, inputs ...*ty.Ty) base.DefId {
	d := w.newDef(name, base.DefFn)
	w.mu.Lock()
	w.sigs[d] = ty.NewFnSig(inputs, out, false, ty.Safe, abi)
	w.typeOf[d] = ty.NewFnDef(d, ty.GenericArgs{})
	w.names[d] = name
	w.mu.Unlock()
	return d
}

// foreignFn declares a function of an `extern "C"` block.
func (w *world) foreignFn(name string, variadic bool, out *ty.Ty, inputs ...*ty.Ty) base.DefId {
	d := w.newDef(name, base.DefFn)
	w.mu.Lock()
	w.sigs[d] = ty.NewFnSig(inputs, out, variadic, ty.Unsafe, ty.AbiC)
	w.typeOf[d] = ty.NewFnDef(d, ty.GenericArgs{})
	w.names[d] = name
	w.attrs[d] = &middle.CodegenFnAttrs{Flags: middle.AttrForeignItem, SymbolName: name}
	w.mu.Unlock()
	return d
}

// setAttrs sets the codegen attributes of a def.
func (w *world) setAttrs(d base.DefId, a *middle.CodegenFnAttrs) {
	w.mu.Lock()
	w.attrs[d] = a
	w.mu.Unlock()
}

// define gives fn d a body and makes it a mono item.
func (w *world) define(d base.DefId, b *mir.Body) {
	w.mu.Lock()
	w.bodies[d] = b
	w.items = append(w.items, mir.MonoFnItem(ty.Instance{Def: ty.Item(d)}))
	w.mu.Unlock()
}

// defineShim gives a shim instance a body and makes it a mono item.
func (w *world) defineShim(inst ty.Instance, b *mir.Body) {
	w.mu.Lock()
	w.shims[inst.Def] = b
	w.items = append(w.items, mir.MonoFnItem(inst))
	w.mu.Unlock()
}

// setLang registers d as a lang item.
func (w *world) setLang(item middle.LangItem, d base.DefId) {
	w.lang.Set(item, d)
	w.langDefs[item] = d
}

// fieldDef declares a field of type t.
func (w *world) fieldDef(parent base.DefId, name string, t *ty.Ty) ty.FieldDef {
	fd := w.tcx.CreateDef(parent, ty.DefPathData{Kind: ty.DPValueNs, Name: name}, middle.DefData{Kind: base.DefField})
	w.mu.Lock()
	w.typeOf[fd] = t
	w.mu.Unlock()
	return ty.FieldDef{Did: fd, Name: name}
}

// structTy declares a struct with the given field types.
func (w *world) structTy(name string, repr ty.ReprOptions, fields ...*ty.Ty) *ty.Ty {
	d := w.newDef(name, base.DefStruct)
	v := ty.VariantDef{Name: name, Def: d}
	for i, f := range fields {
		v.Fields = append(v.Fields, w.fieldDef(d, fmt.Sprintf("f%d", i), f))
	}
	return w.adt(d, ty.AdtStruct, []ty.VariantDef{v}, repr, 0)
}

// adt registers an ADT definition and returns its type.
func (w *world) adt(d base.DefId, k ty.AdtKind, vs []ty.VariantDef, repr ty.ReprOptions, flags ty.AdtFlags) *ty.Ty {
	a := ty.NewAdtDef(d, k, vs, repr, flags)
	t := ty.NewAdt(a, ty.GenericArgs{})
	w.mu.Lock()
	w.adts[d] = a
	w.typeOf[d] = t
	w.mu.Unlock()
	return t
}

// enumTy declares an enum; each variant lists its field types.
func (w *world) enumTy(name string, repr ty.ReprOptions, variants ...[]*ty.Ty) *ty.Ty {
	d := w.newDef(name, base.DefEnum)
	var vs []ty.VariantDef
	for i, fs := range variants {
		vd := w.tcx.CreateDef(d, ty.DefPathData{Kind: ty.DPTypeNs, Name: fmt.Sprintf("V%d", i)}, middle.DefData{Kind: base.DefVariant})
		v := ty.VariantDef{Name: fmt.Sprintf("V%d", i), Def: vd, Discr: ty.VariantDiscr{Kind: ty.DiscrRelative, Offset: uint32(i)}}
		for j, f := range fs {
			v.Fields = append(v.Fields, w.fieldDef(vd, fmt.Sprintf("f%d", j), f))
		}
		vs = append(vs, v)
	}
	return w.adt(d, ty.AdtEnum, vs, repr, 0)
}

// static declares a static with initial memory a.
func (w *world) static(name string, t *ty.Ty, mut bool, a *mir.Allocation) base.DefId {
	d := w.tcx.CreateDef(w.root, ty.DefPathData{Kind: ty.DPValueNs, Name: name}, middle.DefData{Kind: base.DefStatic, StaticMut: mut})
	w.mu.Lock()
	w.typeOf[d] = t
	w.names[d] = name
	w.statics[d] = a
	w.items = append(w.items, mir.MonoStaticItem(d))
	w.mu.Unlock()
	return d
}

func mutOf(m bool) ty.Mutability {
	if m {
		return ty.Mut
	}
	return ty.Immut
}

// allocMap returns the compilation's allocation table.
func (w *world) allocMap() *mir.AllocMap { return w.tcx.AllocMap() }

// memAlloc interns read-only bytes and returns their id.
func (w *world) memAlloc(b []byte, align uint64) mir.AllocId {
	return w.allocMap().ReserveAndSetMemoryDedup(mir.AllocationFromBytes(b, align, ty.Immut), 0)
}

// fnAlloc returns the allocation id of a function's address.
func (w *world) fnAlloc(d base.DefId) mir.AllocId {
	return w.allocMap().ReserveAndSetFnAlloc(ty.Instance{Def: ty.Item(d)}, 0)
}

// callerLocation builds a `Location { file: &str, line: u32, col: u32 }`
// allocation (the lang item's layout must match).
func (w *world) callerLocation(k middle.CallerLocationKey) mir.ConstValue {
	file := w.memAlloc([]byte(k.File), 1)
	a := mir.NewAllocation(24, 8, true, ty.Immut)
	putU64(a.Bytes[8:], uint64(len(k.File)))
	putU32(a.Bytes[16:], k.Line)
	putU32(a.Bytes[20:], k.Col)
	a.Provenance.InsertPtr(0, mir.ProvenanceOf(file))
	id := w.allocMap().ReserveAndSetMemoryDedup(a, 0)
	return mir.ScalarValue(mir.ScalarFromPointer(mir.Pointer{Prov: mir.ProvenanceOf(id)}))
}

func putU64(b []byte, v uint64) {
	for i := range 8 {
		b[i] = byte(v >> (8 * i))
	}
}

func putU32(b []byte, v uint32) {
	for i := range 4 {
		b[i] = byte(v >> (8 * i))
	}
}

// build compiles the world's mono items into an executable and returns
// its path.
func (w *world) build(opts Options) (string, *CrateResult) {
	w.t.Helper()
	dir := w.t.TempDir()
	items := append([]mir.MonoItem(nil), w.items...)
	sort.SliceStable(items, func(i, j int) bool {
		return w.tcx.MonoItemSymbolName(items[i]) < w.tcx.MonoItemSymbolName(items[j])
	})
	cgu := mir.NewCodegenUnit("cgu0")
	for _, it := range items {
		vis := mir.VisibilityHidden
		if w.tcx.MonoItemSymbolName(it) == "main" {
			vis = mir.VisibilityDefault
		}
		cgu.Add(it, mir.MonoItemData{Linkage: mir.LinkageExternal, Visibility: vis})
	}
	parts := &middle.MonoItemPartitions{AllMonoItems: items, CodegenUnits: []*mir.CodegenUnit{cgu},
		HasEntry: w.hasEntry, EntryFn: w.entry, StartInstance: w.start, Allocator: w.allocShim}
	if w.cacheEntry != nil {
		parts.CacheEntries = make([]*middle.CachedItem, len(items))
		for i, it := range items {
			parts.CacheEntries[i] = w.cacheEntry(it)
		}
	}
	if opts.Object == "" {
		opts.Object = filepath.Join(dir, "prog.o")
	}
	res, err := CodegenPartitions(w.tcx, parts, opts)
	if err != nil {
		w.t.Fatalf("codegen: %v", err)
	}
	exe := filepath.Join(dir, "prog")
	args := append([]string{"-o", exe}, res.Objects...)
	args = append(args, w.extraObjs...)
	args = append(args, "-lm")
	if out, err := exec.Command("cc", args...).CombinedOutput(); err != nil {
		w.t.Fatalf("link: %v\n%s", err, out)
	}
	return exe, res
}

// run builds and runs the program, returning stdout and the exit code.
func (w *world) run() (string, int) {
	w.t.Helper()
	exe, _ := w.build(Options{})
	cmd := exec.Command(exe)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	code := 0
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
		if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			code = 128 + int(ws.Signal())
		}
	} else if err != nil {
		w.t.Fatalf("run: %v", err)
	}
	return out.String(), code
}

// expect runs the program and checks its stdout and exit code.
func (w *world) expect(want string, wantCode int) {
	w.t.Helper()
	got, code := w.run()
	if got != want || code != wantCode {
		w.t.Fatalf("got exit %d, stdout:\n%s\nwant exit %d, stdout:\n%s", code, got, wantCode, want)
	}
}

// ---------------------------------------------------------------------------
// MIR body builder

// bodyB builds a MIR body.
type bodyB struct {
	w      *world
	locals []mir.LocalDecl
	blocks []mir.BasicBlockData
	argc   int
	spread mir.Local
}

// body starts a body returning ret with the given argument types.
func (w *world) body(ret *ty.Ty, args ...*ty.Ty) *bodyB {
	b := &bodyB{w: w, argc: len(args), spread: mir.NoLocal}
	b.locals = append(b.locals, mir.NewLocalDecl(ret, base.Span{}))
	for _, a := range args {
		b.locals = append(b.locals, mir.NewLocalDecl(a, base.Span{}))
	}
	return b
}

// arg returns the local of argument i (0-based).
func (b *bodyB) arg(i int) mir.Local { return mir.Local(i + 1) }

// tmp declares a temporary.
func (b *bodyB) tmp(t *ty.Ty) mir.Local {
	b.locals = append(b.locals, mir.NewLocalDecl(t, base.Span{}))
	return mir.Local(len(b.locals) - 1)
}

// bb creates a block (terminated later with term).
func (b *bodyB) bb() mir.BasicBlock {
	b.blocks = append(b.blocks, mir.BasicBlockData{})
	return mir.BasicBlock(len(b.blocks) - 1)
}

// cleanupBB creates a cleanup block.
func (b *bodyB) cleanupBB() mir.BasicBlock {
	b.blocks = append(b.blocks, mir.BasicBlockData{IsCleanup: true})
	return mir.BasicBlock(len(b.blocks) - 1)
}

var si0 = mir.OutermostSourceInfo(base.Span{})

// assign appends `p = rv` to bb.
func (b *bodyB) assign(bb mir.BasicBlock, p mir.Place, rv mir.Rvalue) {
	b.blocks[bb].Statements = append(b.blocks[bb].Statements, mir.NewAssign(si0, p, rv))
}

// stmt appends a statement to bb.
func (b *bodyB) stmt(bb mir.BasicBlock, s mir.Statement) {
	b.blocks[bb].Statements = append(b.blocks[bb].Statements, s)
}

// term sets the terminator of bb.
func (b *bodyB) term(bb mir.BasicBlock, k mir.TerminatorKind) {
	b.blocks[bb].Terminator = &mir.Terminator{SourceInfo: si0, Kind: k}
}

// ret terminates bb with Return.
func (b *bodyB) ret(bb mir.BasicBlock) { b.term(bb, &mir.Return{}) }

// gotoBB terminates bb with Goto.
func (b *bodyB) gotoBB(bb, target mir.BasicBlock) { b.term(bb, &mir.Goto{Target: target}) }

// call terminates bb with a call of fn d.
func (b *bodyB) call(bb mir.BasicBlock, fn mir.Operand, dest mir.Place, target mir.BasicBlock, args ...mir.Operand) {
	var as []mir.Spanned[mir.Operand]
	for _, a := range args {
		as = append(as, mir.Spanned[mir.Operand]{Node: a})
	}
	b.term(bb, &mir.Call{Func: fn, Args: as, Destination: dest, Target: target, Unwind: mir.UnwindActionContinue, CallSource: mir.CallNormal})
}

// finish returns the body for def (runtime-optimized phase).
func (b *bodyB) finish(d base.DefId) *mir.Body {
	if len(b.blocks) == 0 {
		panic("test: body without blocks")
	}
	scopes := []mir.SourceScopeData{{ParentScope: mir.NoSourceScope, InlinedParentScope: mir.NoSourceScope}}
	body := mir.NewBody(mir.ItemSource(d), b.blocks, scopes, b.locals, b.argc, nil, base.Span{}, nil)
	body.Phase = mir.PhaseRuntimeOptimized
	body.SpreadArg = b.spread
	return body
}

// ---------------------------------------------------------------------------
// Operands and places

func pl(l mir.Local, elems ...mir.PlaceElem) mir.Place { return mir.NewPlace(l, elems...) }
func cp(l mir.Local, elems ...mir.PlaceElem) mir.Operand {
	return mir.CopyOf(mir.NewPlace(l, elems...))
}
func mv(l mir.Local, elems ...mir.PlaceElem) mir.Operand {
	return mir.MoveOf(mir.NewPlace(l, elems...))
}
func fld(i int, t *ty.Ty) mir.PlaceElem { return mir.FieldElem(mir.FieldIdx(i), t) }

var deref = mir.DerefElem

// use_ returns a Use rvalue.
func use_(o mir.Operand) mir.Rvalue { return &mir.Use{Operand: o} }

// binop returns a BinaryOp rvalue.
func binop(op mir.BinOp, a, b mir.Operand) mir.Rvalue { return &mir.BinaryOp{Op: op, Lhs: a, Rhs: b} }

// ci returns an integer constant of type t (bits truncated to its size).
func ci(t *ty.Ty, v int64) mir.Operand {
	size := intSize(t)
	u := base.U128From64(uint64(v))
	if v < 0 {
		u.Hi = ^uint64(0)
	}
	return mir.ConstFromScalar(t, mir.ScalarFromUint(u.Truncate(uint(size)*8), size), base.Span{})
}

// cu128 returns a 128-bit constant.
func cu128(t *ty.Ty, hi, lo uint64) mir.Operand {
	return mir.ConstFromScalar(t, mir.ScalarFromUint(base.Uint128{Hi: hi, Lo: lo}, 16), base.Span{})
}

// cf64 returns an f64 constant.
func cf64(v float64) mir.Operand {
	return mir.ConstFromScalar(ty.Types.F64, mir.ScalarFromU64(f64bits(v)), base.Span{})
}

// cbool returns a bool constant.
func cbool(v bool) mir.Operand {
	return mir.ConstFromScalar(ty.Types.Bool, mir.ScalarFromBool(v), base.Span{})
}

func intSize(t *ty.Ty) uint8 {
	switch t.Kind() {
	case ty.Bool:
		return 1
	case ty.Char:
		return 4
	case ty.Int:
		return map[ty.IntTy]uint8{ty.Isize: 8, ty.I8: 1, ty.I16: 2, ty.I32: 4, ty.I64: 8, ty.I128: 16}[t.IntTy()]
	case ty.Uint:
		return map[ty.UintTy]uint8{ty.Usize: 8, ty.U8: 1, ty.U16: 2, ty.U32: 4, ty.U64: 8, ty.U128: 16}[t.UintTy()]
	case ty.Float:
		if t.FloatTy() == ty.F32 {
			return 4
		}
		return 8
	}
	return 8
}

// cstr returns a `*const u8` constant pointing to a NUL-terminated copy
// of s.
func (w *world) cstr(s string) mir.Operand {
	id := w.memAlloc(append([]byte(s), 0), 1)
	return mir.ConstFromScalar(ty.NewImmPtr(ty.Types.U8), mir.ScalarFromPointer(mir.Pointer{Prov: mir.ProvenanceOf(id)}), base.Span{})
}

// strConst returns a `&str` constant.
func (w *world) strConst(s string) mir.Operand {
	id := w.memAlloc([]byte(s), 1)
	return mir.ConstantOf(&mir.ConstOperand{Const: mir.ValConst(mir.SliceValue(id, uint64(len(s))), ty.NewImmRef(ty.Types.Str))})
}

// fnOp returns the ZST constant naming fn d.
func (w *world) fnOp(d base.DefId) mir.Operand {
	return mir.ZeroSizedConstant(w.tcx.TypeOf(d), base.Span{})
}

// printfDecl declares libc printf.
func (w *world) printfDecl() base.DefId {
	return w.foreignFn("printf", true, ty.Types.I32, ty.NewImmPtr(ty.Types.U8))
}

// cMain declares `extern "C" fn main() -> i32` (symbol main).
func (w *world) cMain() base.DefId {
	return w.fnDecl("main", ty.AbiC, ty.Types.I32)
}

// printer is a convenience for emitting printf calls in sequence: each
// call ends the current block and continues in a new one.
type printer struct {
	b    *bodyB
	fn   base.DefId
	cur  mir.BasicBlock
	sink mir.Local
}

func (b *bodyB) printer(printf base.DefId, start mir.BasicBlock) *printer {
	return &printer{b: b, fn: printf, cur: start, sink: b.tmp(ty.Types.I32)}
}

// printf emits printf(fmt, args...).
func (p *printer) printf(format string, args ...mir.Operand) {
	next := p.b.bb()
	all := append([]mir.Operand{p.b.w.cstr(format)}, args...)
	p.b.call(p.cur, p.b.w.fnOp(p.fn), pl(p.sink), next, all...)
	p.cur = next
}

// expectOut is a shorthand for comparing outputs line by line in errors.
func expectLines(t *testing.T, got, want string) {
	t.Helper()
	if got != want {
		gl, wl := strings.Split(got, "\n"), strings.Split(want, "\n")
		for i := 0; i < len(gl) || i < len(wl); i++ {
			var g, w string
			if i < len(gl) {
				g = gl[i]
			}
			if i < len(wl) {
				w = wl[i]
			}
			if g != w {
				t.Errorf("line %d: got %q, want %q", i+1, g, w)
			}
		}
	}
}

func f64bits(v float64) uint64 { return math.Float64bits(v) }

// u128s returns small switch values.
func u128s(vs ...uint64) []base.Uint128 {
	out := make([]base.Uint128, len(vs))
	for i, v := range vs {
		out[i] = base.U128From64(v)
	}
	return out
}
