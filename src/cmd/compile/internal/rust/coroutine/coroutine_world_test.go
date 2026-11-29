package coroutine

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/session"
	"cmd/compile/internal/rust/ty"
	"testing"
)

// Coroutine additions to the test world: coroutine definitions and types,
// the core items async/gen desugarings use, and the queries the transform
// asks for.

func (w *world) provideCoroutine() {
	tcx := w.tcx
	middle.CoroutineKindQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) ty.CoroutineKind { return w.coroutineKinds[d] })
	middle.InhabitedPredicateTypeQuery.ProvideFor(tcx, func(*middle.Ctxt, *ty.Ty) *middle.InhabitedPredicate { return middle.InhabitedTrue })
	middle.ClosureTypeinfoQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) *ty.ClosureTypeInfo {
		if t := w.typeinfo[d]; t != nil {
			return t
		}
		return &ty.ClosureTypeInfo{}
	})
	middle.MirBuiltQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) *mir.Steal[mir.Body] {
		if b := w.built[d]; b != nil {
			return mir.NewSteal(b)
		}
		base.Bugf("world: no mir_built for %v", d)
		return nil
	})
	middle.ExplicitPredicatesOfQuery.ProvideFor(tcx, func(*middle.Ctxt, base.DefId) *ty.GenericPredicates { return &ty.GenericPredicates{} })
	middle.CoroutineForClosureQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) base.DefId { return w.coroutineForClosure[d] })
	middle.CoroutineByMoveBodyDefIdQuery.ProvideFor(tcx, coroutineByMoveBodyDefId)
	middle.ImplTraitHeaderQuery.ProvideFor(tcx, func(*middle.Ctxt, base.DefId) *ty.ImplTraitHeader { return nil })
	middle.PredicatesOfQuery.ProvideFor(tcx, func(*middle.Ctxt, base.DefId) *ty.GenericPredicates { return &ty.GenericPredicates{} })
}

// newCoroutineWorld returns a world with the prelude and the core items of
// async/gen desugarings.
func newCoroutineWorld(t testing.TB, p session.PanicStrategy) *world {
	w := newWorld(t, p)
	w.coroutinePrelude()
	return w
}

func (w *world) coroutinePrelude() {
	w.setLang("Poll", w.enumDef("Poll", []string{"T"}, tupleVariant("Ready", "T"), tupleVariant("Pending")).Did)
	w.setLang("Context", w.structDef("Context", nil, field{"waker", "usize"}).Did)
	w.setLang("ResumeTy", w.tupleStruct("ResumeTy", nil, "NonNull<Context>").Did)
	w.copyAdts[w.lookup("ResumeTy")] = true
	w.setLang("get_context", w.fn("get_context", nil, "&mut Context", "ResumeTy"))
	w.setLang("pin", w.structDef("Pin", []string{"P"}, field{"pointer", "P"}).Did)
	w.inherentFn("Pin", []string{"P"}, "Pin<P>", "new_unchecked", "Pin<P>", "P")
	w.trait("IntoFuture", nil, "into_future(Self) -> Self")
	w.setLang("future_trait", w.trait("Future", nil, "poll(Pin<&mut Self>, &mut Context) -> Poll<()>"))
	w.setLang("coroutine_state", w.enumDef("CoroutineState", []string{"Y", "R"}, tupleVariant("Yielded", "Y"), tupleVariant("Complete", "R")).Did)
	w.setLang("AsyncGenPending", w.inherentConst("Poll", []string{"T"}, "Poll<Option<T>>", "PENDING"))
	w.setLang("AsyncGenFinished", w.inherentConst("Poll", []string{"T"}, "Poll<Option<T>>", "FINISHED"))
	w.setLang("AsyncGenReady", w.inherentFn("Poll", []string{"T"}, "Poll<Option<T>>", "async_gen_ready", "Poll<Option<T>>", "T"))
}

// inherentImpl declares `impl<params> selfTy {}` and returns it.
func (w *world) inherentImpl(params []string, selfTy string) base.DefId {
	impl := w.tcx.CreateDef(w.root, ty.DefPathData{Kind: ty.DPImpl}, middle.DefData{Kind: base.DefImpl})
	w.setGenerics(impl, base.NoDef, params...)
	w.typeOf[impl] = w.ty(selfTy)
	return impl
}

// inherentFn declares `impl<params> selfTy { fn name(inputs) -> output }`,
// recorded as both `name` and `typeName::name`.
func (w *world) inherentFn(typeName string, params []string, selfTy, name, output string, inputs ...string) base.DefId {
	impl := w.inherentImpl(params, selfTy)
	d := w.def(impl, ty.DPValueNs, name, base.DefAssocFn)
	w.names[typeName+"::"+name] = d
	w.setGenerics(d, impl)
	var in []*ty.Ty
	for _, s := range inputs {
		in = append(in, w.ty(s))
	}
	w.sigs[d] = ty.NewFnSig(in, w.ty(output), false, ty.Safe, ty.AbiRust)
	w.typeOf[d] = ty.NewFnDef(d, w.tcx.IdentityArgs(d))
	w.assoc[d] = &ty.AssocItem{Def: d, Kind: ty.AssocFn, Name: name, Container: ty.ContainerInherentImpl, TraitItem: base.NoDef}
	w.params = map[string]*ty.Ty{}
	return d
}

// inherentConst declares `impl<params> selfTy { const name: selfTy }`.
func (w *world) inherentConst(typeName string, params []string, selfTy, name string) base.DefId {
	impl := w.inherentImpl(params, selfTy)
	d := w.def(impl, ty.DPValueNs, name, base.DefAssocConst)
	w.setGenerics(d, impl)
	w.typeOf[d] = w.ty(selfTy)
	w.assoc[d] = &ty.AssocItem{Def: d, Kind: ty.AssocConst, Name: name, Container: ty.ContainerInherentImpl, TraitItem: base.NoDef}
	w.params = map[string]*ty.Ty{}
	return d
}

// Common coroutine kinds.
var (
	asyncFnKind      = ty.CoroutineKind{Tag: ty.DesugaredCoroutine, Desugaring: ty.DesugarAsync, Source: ty.SourceFn}
	asyncBlockKind   = ty.CoroutineKind{Tag: ty.DesugaredCoroutine, Desugaring: ty.DesugarAsync, Source: ty.SourceBlock}
	asyncClosureKind = ty.CoroutineKind{Tag: ty.DesugaredCoroutine, Desugaring: ty.DesugarAsync, Source: ty.SourceClosure}
	genBlockKind     = ty.CoroutineKind{Tag: ty.DesugaredCoroutine, Desugaring: ty.DesugarGen, Source: ty.SourceBlock}
	asyncGenKind     = ty.CoroutineKind{Tag: ty.DesugaredCoroutine, Desugaring: ty.DesugarAsyncGen, Source: ty.SourceBlock}
	movableKind      = ty.CoroutineKind{Tag: ty.PlainCoroutine, Movability: ty.Movable}
	staticKind       = ty.CoroutineKind{Tag: ty.PlainCoroutine, Movability: ty.Static}
)

// coroutineSpec describes a coroutine definition.
type coroutineSpec struct {
	// parent is the enclosing body (a fn or closure).
	parent base.DefId
	// path names the coroutine's body in dumps (`f::{closure#0}`).
	path string
	// text is the type's text in dumps, between the braces; a plain
	// coroutine's text is its span (`{coroutine@SPAN}`).
	text string
	kind ty.CoroutineKind
	// kindTy is the closure kind type (unit except for the coroutines of
	// coroutine-closures).
	kindTy                      *ty.Ty
	resume, yield, ret          string
	upvars                      []string
	resumeTy, yieldTy, returnTy *ty.Ty
}

// coroutine declares a coroutine and returns its def and type.
func (w *world) coroutine(s coroutineSpec) (base.DefId, *ty.Ty) {
	d := w.tcx.CreateDef(s.parent, ty.DefPathData{Kind: ty.DPClosure}, middle.DefData{Kind: base.DefClosure})
	w.names[s.path] = d
	w.generics[d] = ty.NewGenerics(s.parent, w.tcx.GenericsOf(s.parent).Count(), nil, false)
	w.scopeOf(s.parent)
	var ups []*ty.Ty
	for _, u := range s.upvars {
		ups = append(ups, w.ty(u))
	}
	kindTy := s.kindTy
	if kindTy == nil {
		kindTy = ty.Types.Unit
	}
	args := ty.NewCoroutineArgs(w.tcx.IdentityArgs(s.parent), kindTy, w.ty(s.resume), w.ty(s.yield), w.ty(s.ret), ty.NewTup(ups...))
	t := ty.NewCoroutine(d, args.Args)
	w.typeOf[d] = t
	w.coroutineKinds[d] = s.kind
	if s.kind.Tag == ty.PlainCoroutine {
		w.closureTys[s.text] = t
	} else {
		w.coroutineTys[s.text] = t
	}
	w.params = map[string]*ty.Ty{}
	return d, t
}

// asyncFn declares `async fn name<params>(inputs) -> output` and its body
// coroutine `name::{closure#0}` capturing the inputs; it returns the
// coroutine def.
func (w *world) asyncFn(name string, params []string, output string, inputs ...string) base.DefId {
	fn := w.def(w.root, ty.DPValueNs, name, base.DefFn)
	w.setGenerics(fn, base.NoDef, params...)
	text := "async fn body of " + name + "()"
	if len(params) > 0 {
		text = "async fn body of " + name + "<" + joinNames(params) + ">()"
	}
	co, coTy := w.coroutine(coroutineSpec{parent: fn, path: name + "::{closure#0}", text: text, kind: asyncFnKind,
		resume: "ResumeTy", yield: "()", ret: output, upvars: inputs})
	w.scopeOf(fn)
	var in []*ty.Ty
	for _, s := range inputs {
		in = append(in, w.ty(s))
	}
	w.sigs[fn] = ty.NewFnSig(in, coTy, false, ty.Safe, ty.AbiRust)
	w.typeOf[fn] = ty.NewFnDef(fn, w.tcx.IdentityArgs(fn))
	w.params = map[string]*ty.Ty{}
	return co
}

// scopeOf puts the generic parameters of def in scope for type parsing.
func (w *world) scopeOf(def base.DefId) {
	w.params = map[string]*ty.Ty{}
	g := w.tcx.GenericsOf(def)
	for i := range g.Count() {
		p := g.ParamAt(w.tcx, i)
		w.params[p.Name] = ty.NewParam(p.Index, p.Name)
	}
}

func joinNames(ns []string) string {
	s := ""
	for i, n := range ns {
		if i > 0 {
			s += ", "
		}
		s += n
	}
	return s
}

// upvarCapture returns a capture of root variable v (identified by its
// HIR local id in the enclosing fn) with projections proj, by value or
// by ref.
func upvarCapture(closure base.DefId, name string, v hir.ItemLocalId, baseTy *ty.Ty, kind ty.UpvarCapture, proj ...ty.HirProjection) *ty.CapturedPlace {
	return &ty.CapturedPlace{
		VarIdent: base.Ident{Name: name},
		Place: ty.HirPlace{
			BaseTy:      baseTy,
			Base:        ty.HirPlaceBase{Kind: ty.PlaceUpvar, Upvar: ty.UpvarId{VarPath: ty.UpvarPath{HirId: hir.HirId{Local: v}}, ClosureExprId: closure}},
			Projections: proj,
		},
		Info: ty.CaptureInfo{CaptureKind: kind},
	}
}

// asyncClosureSpec describes `async [move] |args| body` inside fn parent.
type asyncClosureSpec struct {
	parent base.DefId
	// path is the closure's path (`f::{closure#0}`).
	path string
	// closureText and bodyText are the type texts of the
	// coroutine-closure and of its coroutine.
	closureText, bodyText string
	// kind is the closure kind (of the by-ref coroutine).
	kind ty.ClosureKind
	// inputs are the closure's argument types, ret its output.
	inputs []string
	ret    string
	// upvars are the closure's (by-move) upvar types, byRefUpvars the
	// by-ref coroutine's captures of them.
	upvars, byRefUpvars []string
}

// asyncClosure declares an async closure, its coroutine and the
// synthetic by-move body definition, and returns the closure, coroutine
// and synthetic defs. The synthetic body's coroutine type is the by-move
// coroutine type.
func (w *world) asyncClosure(s asyncClosureSpec) (closure, coroutine, synthetic base.DefId) {
	closure = w.tcx.CreateDef(s.parent, ty.DefPathData{Kind: ty.DPClosure}, middle.DefData{Kind: base.DefClosure})
	w.names[s.path] = closure
	n := w.tcx.GenericsOf(s.parent).Count()
	w.generics[closure] = ty.NewGenerics(s.parent, n, nil, false)
	w.coroutineKinds[closure] = ty.CoroutineKind{}

	coUpvars := append(append([]string(nil), s.inputs...), s.byRefUpvars...)
	coroutine, _ = w.coroutine(coroutineSpec{parent: closure, path: s.path + "::{closure#0}", text: s.bodyText,
		kind: asyncClosureKind, kindTy: ty.FromClosureKind(s.kind), resume: "ResumeTy", yield: "()", ret: s.ret, upvars: coUpvars})
	synthetic = w.tcx.CreateDef(closure, ty.DefPathData{Kind: ty.DPSyntheticCoroutineBody}, middle.DefData{Kind: base.DefSyntheticCoroutineBody})
	w.names[s.path+"::{synthetic#0}"] = synthetic
	w.generics[synthetic] = w.generics[coroutine]
	w.coroutineKinds[synthetic] = asyncClosureKind

	w.scopeOf(s.parent)
	tys := func(ss []string) []*ty.Ty {
		var out []*ty.Ty
		for _, x := range ss {
			out = append(out, w.ty(x))
		}
		return out
	}
	inputs := ty.NewTup(tys(s.inputs)...)
	parts := ty.NewFnPtr(ty.NewFnSig([]*ty.Ty{w.ty("ResumeTy"), inputs}, ty.NewTup(ty.Types.Unit, w.ty(s.ret)), false, ty.Safe, ty.AbiRustCall))
	byRef := ty.NewFnPtr(ty.NewFnSig(nil, ty.NewTup(tys(s.byRefUpvars)...), false, ty.Safe, ty.AbiRust))
	args := ty.NewCoroutineClosureArgs(w.tcx.IdentityArgs(s.parent), ty.FromClosureKind(s.kind), parts, ty.NewTup(tys(s.upvars)...), byRef)
	w.typeOf[closure] = ty.NewCoroutineClosure(closure, args.Args)
	w.coroutineForClosure[closure] = coroutine
	w.coroutineTys[s.closureText] = w.typeOf[closure]

	sig := args.CoroutineClosureSig()
	byMove := sig.ToCoroutineGivenKindAndUpvars(args.ParentArgs(), coroutine, ty.ClosureFnOnce, args.TupledUpvarsTy(), args.CoroutineCapturesByRefTy())
	w.typeOf[synthetic] = byMove
	w.bodyTys[synthetic] = map[string]*ty.Ty{s.bodyText: byMove}
	w.params = map[string]*ty.Ty{}
	return closure, coroutine, synthetic
}

// provideMirPromoted makes mir_promoted of def return b.
func provideMirPromoted(w *world, def base.DefId, b *mir.Body) {
	middle.MirPromotedQuery.ProvideFor(w.tcx, func(_ *middle.Ctxt, d base.DefId) *mir.WithPromoted {
		if d != def {
			base.Bugf("world: no mir_promoted for %v", d)
		}
		return &mir.WithPromoted{Body: mir.NewSteal(b), Promoted: mir.NewSteal(&[]*mir.Body{})}
	})
}
