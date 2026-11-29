package traits

import (
	"fmt"
	"strings"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/infer"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/ty"
)

// dslPrelude declares the lang items the scenarios use (core's shapes).
// It is not emitted into the rustc validation files, which use the real
// core/std items of the same names.
const dslPrelude = `
#[lang = "meta_sized"] trait MetaSized {}
#[lang = "sized"] #[fundamental] trait Sized: MetaSized {}
#[lang = "clone"] trait Clone: Sized {}
#[lang = "copy"] trait Copy: Clone {}
#[lang = "phantom_data"] struct PhantomData<T: ?Sized>;
#[lang = "manually_drop"] struct ManuallyDrop<T: ?Sized> { value: T }
#[lang = "owned_box"] #[fundamental] struct Box<T: ?Sized>(*const T);
#[lang = "unsize"] trait Unsize<T: ?Sized> {}
#[lang = "coerce_unsized"] trait CoerceUnsized<T: ?Sized> {}
#[lang = "tuple_trait"] trait Tuple {}
#[lang = "fn_once"] #[fundamental] #[rustc_paren_sugar] trait FnOnce<Args: Tuple> { type Output; }
#[lang = "fn_mut"] #[fundamental] #[rustc_paren_sugar] trait FnMut<Args: Tuple>: FnOnce<Args> {}
#[lang = "fn"] #[fundamental] #[rustc_paren_sugar] trait Fn<Args: Tuple>: FnMut<Args> {}
#[lang = "discriminant_kind"] trait DiscriminantKind { type Discriminant; }
#[lang = "pointee_trait"] trait Pointee { type Metadata; }
#[lang = "dyn_metadata"] struct DynMetadata<T: ?Sized>(*const T);
#[lang = "future_trait"] trait Future { type Output; }
#[lang = "iterator"] trait Iterator { type Item; }
#[lang = "coroutine"] trait Coroutine<R> { type Yield; type Return; }
#[lang = "freeze"] unsafe auto trait Freeze {}
#[lang = "unpin"] auto trait Unpin {}
unsafe auto trait Send {}
unsafe auto trait Sync {}
#[lang = "destruct"] trait Destruct {}
#[lang = "fn_ptr_trait"] trait FnPtr {}
#[lang = "bikeshed_guaranteed_no_drop"] trait BikeshedGuaranteedNoDrop {}
#[lang = "Option"] enum Option<T> { None, Some(T) }
#[lang = "Poll"] enum Poll<T> { Ready(T), Pending }
impl<T: ?Sized> Clone for &T {}
impl<T: ?Sized> Copy for &T {}
impl<T: ?Sized> Clone for *const T {}
impl<T: ?Sized> Copy for *const T {}
impl<T: ?Sized> Clone for *mut T {}
impl<T: ?Sized> Copy for *mut T {}
impl<T: Clone, const N: usize> Clone for [T; N] {}
impl<T: Copy, const N: usize> Copy for [T; N] {}
impl Clone for ! {}
impl Copy for ! {}
impl Clone for bool {}
impl Copy for bool {}
impl Clone for char {}
impl Copy for char {}
impl Clone for u8 {} impl Copy for u8 {}
impl Clone for u16 {} impl Copy for u16 {}
impl Clone for u32 {} impl Copy for u32 {}
impl Clone for u64 {} impl Copy for u64 {}
impl Clone for usize {} impl Copy for usize {}
impl Clone for i8 {} impl Copy for i8 {}
impl Clone for i16 {} impl Copy for i16 {}
impl Clone for i32 {} impl Copy for i32 {}
impl Clone for i64 {} impl Copy for i64 {}
impl Clone for isize {} impl Copy for isize {}
impl Clone for f32 {} impl Copy for f32 {}
impl Clone for f64 {} impl Copy for f64 {}
impl<T: ?Sized> !Send for *const T {}
impl<T: ?Sized> !Send for *mut T {}
impl<T: ?Sized> !Sync for *const T {}
impl<T: ?Sized> !Sync for *mut T {}
unsafe impl<T: ?Sized + Send> Send for Box<T> {}
unsafe impl<T: ?Sized + Sync> Sync for Box<T> {}
unsafe impl<T: Sync + ?Sized> Send for &T {}
impl<A: Tuple, F: Fn<A> + ?Sized> FnOnce<A> for &F { type Output = <F as FnOnce<A>>::Output; }
impl<A: Tuple, F: Fn<A> + ?Sized> FnMut<A> for &F {}
impl<A: Tuple, F: Fn<A> + ?Sized> Fn<A> for &F {}
impl<A: Tuple, F: FnOnce<A> + ?Sized> FnOnce<A> for Box<F> { type Output = <F as FnOnce<A>>::Output; }
impl<A: Tuple, F: FnMut<A> + ?Sized> FnMut<A> for Box<F> {}
impl<A: Tuple, F: Fn<A> + ?Sized> Fn<A> for Box<F> {}
impl<T: ?Sized + Unsize<U>, U: ?Sized> CoerceUnsized<Box<U>> for Box<T> {}
impl<T: ?Sized + Unsize<U>, U: ?Sized> CoerceUnsized<&U> for &T {}
impl<T: ?Sized + Unsize<U>, U: ?Sized> CoerceUnsized<*const U> for *const T {}
`

// mapOf converts a map to a provider lookup with a default.
func (w *world) installProviders() {
	tcx := w.tcx
	middle.CrateVisibleSetQuery.ProvideFor(tcx, func(_ *middle.Ctxt, c base.CrateNum) *middle.CrateSet {
		s := middle.NewCrateSet(int(w.downRoot.Krate) + 1)
		for d := w.coreRoot.Krate; d <= c; d++ {
			s.Add(d)
		}
		return s
	})
	middle.CrateFeaturesQuery.ProvideFor(tcx, func(_ *middle.Ctxt, _ base.CrateNum) *middle.Features {
		return middle.NewFeatures(w.features)
	})
	middle.MirCoroutineWitnessesQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) *mir.CoroutineLayout {
		l := &mir.CoroutineLayout{}
		for _, t := range w.saved[d] {
			l.FieldTys = append(l.FieldTys, mir.CoroutineSavedTy{Ty: t})
		}
		return l
	})
	emptyGen := ty.NewGenerics(base.NoDef, 0, nil, false)
	middle.GenericsOfQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) *ty.Generics {
		if g, ok := w.generics[d]; ok {
			return g
		}
		return emptyGen
	})
	preds := func(_ *middle.Ctxt, d base.DefId) *ty.GenericPredicates {
		if p, ok := w.preds[d]; ok {
			return p
		}
		return &ty.GenericPredicates{Parent: base.NoDef}
	}
	middle.PredicatesOfQuery.ProvideFor(tcx, preds)
	middle.ExplicitPredicatesOfQuery.ProvideFor(tcx, preds)
	middle.ExplicitSuperPredicatesOfQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) []ty.SpannedPredicate { return w.superPreds[d] })
	middle.ExplicitImpliedPredicatesOfQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) []ty.SpannedPredicate { return w.impliedPreds[d] })
	middle.ExplicitItemBoundsQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) []ty.SpannedPredicate {
		var out []ty.SpannedPredicate
		for _, p := range w.itemBounds[d] {
			out = append(out, ty.SpannedPredicate{Pred: p})
		}
		return out
	})
	selfBounds := func(tcx *middle.Ctxt, d base.DefId) ([]*ty.Predicate, []*ty.Predicate) {
		self := ty.NewAlias(ty.AliasTy{Kind: w.aliasKind(d), Def: d, Args: ty.IdentityArgs(tcx, d)})
		all := middle.Elaborate(tcx, w.itemBounds[d])
		var own []*ty.Predicate
		for _, p := range w.itemBounds[d] {
			if predSelfTy(p) == self {
				own = append(own, p)
			}
		}
		onlySelf := middle.ElaborateOnlySelf(tcx, own)
		inSelf := map[*ty.Predicate]bool{}
		for _, p := range onlySelf {
			inSelf[p] = true
		}
		var non []*ty.Predicate
		for _, p := range all {
			if !inSelf[p] {
				non = append(non, p)
			}
		}
		return onlySelf, non
	}
	middle.ItemBoundsQuery.ProvideFor(tcx, func(tcx *middle.Ctxt, d base.DefId) ty.Clauses {
		return ty.NewClauses(middle.Elaborate(tcx, w.itemBounds[d])...)
	})
	middle.ItemSelfBoundsQuery.ProvideFor(tcx, func(tcx *middle.Ctxt, d base.DefId) ty.Clauses {
		s, _ := selfBounds(tcx, d)
		return ty.NewClauses(s...)
	})
	middle.ItemNonSelfBoundsQuery.ProvideFor(tcx, func(tcx *middle.Ctxt, d base.DefId) ty.Clauses {
		_, n := selfBounds(tcx, d)
		return ty.NewClauses(n...)
	})
	middle.TypeOfQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) *ty.Ty {
		t, ok := w.typeOf[d]
		if !ok {
			panic(fmt.Sprintf("dsl: no type_of for %v", tcx.DefPathDebugStr(d)))
		}
		return t
	})
	middle.AdtDefQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) *ty.AdtDef { return w.adts[d] })
	middle.AdtSizednessConstraintQuery.ProvideFor(tcx, func(tcx *middle.Ctxt, k middle.SizednessKey) *ty.Ty {
		a := w.adts[k.Adt]
		if !a.IsStruct() {
			return nil
		}
		fs := a.NonEnumVariant().Fields
		if len(fs) == 0 {
			return nil
		}
		return sizednessConstraintFor(tcx, k.Kind, tcx.TypeOf(fs[len(fs)-1].Did))
	})
	middle.TraitDefQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) *ty.TraitDef { return w.traitDefs[d] })
	middle.ImplTraitHeaderQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) *ty.ImplTraitHeader { return w.implHeaders[d] })
	middle.AssociatedItemDefIdsQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) []base.DefId {
		var out []base.DefId
		for _, a := range w.assocList[d] {
			out = append(out, a.Def)
		}
		return out
	})
	middle.AssociatedItemQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) *ty.AssocItem { return w.assocItem[d] })
	middle.AssociatedItemsQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) *ty.AssocItems { return ty.NewAssocItems(w.assocList[d]) })
	middle.ImplItemImplementorIdsQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) map[base.DefId]base.DefId {
		m := map[base.DefId]base.DefId{}
		for _, a := range w.assocList[d] {
			m[a.TraitItem] = a.Def
		}
		return m
	})
	empty := &ty.TraitImpls{}
	middle.TraitImplsOfQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) *ty.TraitImpls {
		if ti, ok := w.traitImpls[d]; ok {
			return ti
		}
		return empty
	})
	middle.DefaultnessQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) ty.Defaultness { return w.defaultness[d] })
	middle.IsDynCompatibleQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) bool { return !w.dynIncompat[d] })
	middle.SpecializesQuery.ProvideFor(tcx, func(tcx *middle.Ctxt, k [2]base.DefId) bool {
		if tcx.ImplPolarity(k[0]) != tcx.ImplPolarity(k[1]) {
			return false
		}
		return SpecializesRaw(tcx, k[0], k[1])
	})
	middle.ImplParentQuery.ProvideFor(tcx, func(tcx *middle.Ctxt, impl base.DefId) base.DefId {
		tr, _ := tcx.ImplTraitRef(impl)
		var cands []base.DefId
		for _, o := range tcx.AllImpls(tr.Def) {
			if o != impl && tcx.Specializes(impl, o) && !tcx.Specializes(o, impl) {
				cands = append(cands, o)
			}
		}
		for _, c := range cands {
			best := true
			for _, o := range cands {
				if o != c && !tcx.Specializes(c, o) {
					best = false
				}
			}
			if best {
				return c
			}
		}
		return base.NoDef
	})
	middle.FnSigQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) *ty.FnSig { return w.fnSigs[d] })
	middle.CodegenFnAttrsQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) *middle.CodegenFnAttrs { return &middle.CodegenFnAttrs{} })
	middle.LangItemsQuery.ProvideFor(tcx, func(*middle.Ctxt, struct{}) *middle.LangItems { return w.lang })
	middle.CoroutineKindQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) ty.CoroutineKind { return w.coroutines[d] })
	middle.CoroutineForClosureQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) base.DefId { return w.coroutineFor[d] })
	middle.ConstnessQuery.ProvideFor(tcx, func(*middle.Ctxt, base.DefId) ty.Constness { return ty.ConstnessNotConst })
	middle.UnsizingParamsForAdtQuery.ProvideFor(tcx, func(tcx *middle.Ctxt, d base.DefId) []bool {
		a := w.adts[d]
		g := tcx.GenericsOf(d)
		out := make([]bool, g.Count())
		if !a.IsStruct() {
			return out
		}
		fs := a.NonEnumVariant().Fields
		if len(fs) == 0 {
			return out
		}
		mark := func(t *ty.Ty, v bool) {
			for x := range t.Walk() {
				if xt := x.Ty(); xt != nil && xt.Kind() == ty.Param {
					out[xt.ParamTy().Index] = v
				}
			}
		}
		mark(tcx.TypeOf(fs[len(fs)-1].Did), true)
		for _, f := range fs[:len(fs)-1] {
			mark(tcx.TypeOf(f.Did), false)
		}
		return out
	})
	middle.ImplSelfIsGuaranteedUnsizedQuery.ProvideFor(tcx, func(*middle.Ctxt, base.DefId) bool { return false })
	middle.GenericsRequireSizedSelfQuery.ProvideFor(tcx, func(*middle.Ctxt, base.DefId) bool { return false })
}

func (w *world) aliasKind(d base.DefId) ty.AliasTyKind {
	if w.tcx.DefKind(d) == base.DefOpaqueTy {
		return ty.Opaque
	}
	return ty.Projection
}

// closure creates a closure type of kind k (or an unresolved kind if
// k < 0) with signature `fn(inputs) -> output` (inputs tupled) and the
// given upvar types.
func (w *world) closure(kindTy *ty.Ty, inputs []*ty.Ty, output *ty.Ty, upvars ...*ty.Ty) *ty.Ty {
	w.nclosures++
	host := w.tcx.CreateDef(w.root, ty.DefPathData{Kind: ty.DPValueNs, Name: fmt.Sprintf("host%d", w.nclosures)}, middle.DefData{Kind: base.DefFn})
	def := w.tcx.CreateDef(host, ty.DefPathData{Kind: ty.DPClosure}, middle.DefData{Kind: base.DefClosure})
	w.generics[def] = ty.NewGenerics(host, 0, nil, false)
	sig := ty.NewFnSig([]*ty.Ty{ty.NewTup(inputs...)}, output, false, ty.Safe, ty.AbiRustCall)
	args := ty.NewClosureArgs(ty.GenericArgs{}, kindTy, ty.NewFnPtr(sig), ty.NewTup(upvars...))
	return ty.NewClosure(def, args.Args)
}

// asyncClosure creates an async closure (coroutine-closure) of closure
// kind kindTy taking inputs and returning a future of output, with the
// given by-move upvars and by-ref captures.
func (w *world) asyncClosure(kindTy *ty.Ty, inputs []*ty.Ty, output *ty.Ty, upvars, byRef []*ty.Ty) *ty.Ty {
	w.nclosures++
	host := w.tcx.CreateDef(w.root, ty.DefPathData{Kind: ty.DPValueNs, Name: fmt.Sprintf("host%d", w.nclosures)}, middle.DefData{Kind: base.DefFn})
	def := w.tcx.CreateDef(host, ty.DefPathData{Kind: ty.DPClosure}, middle.DefData{Kind: base.DefClosure})
	w.generics[def] = ty.NewGenerics(host, 0, nil, false)
	coro := w.tcx.CreateDef(def, ty.DefPathData{Kind: ty.DPClosure}, middle.DefData{Kind: base.DefClosure})
	w.generics[coro] = ty.NewGenerics(host, 0, nil, false)
	w.coroutines[coro] = ty.CoroutineKind{Tag: ty.DesugaredCoroutine, Desugaring: ty.DesugarAsync, Source: ty.SourceClosure}
	w.coroutineFor[def] = coro
	parts := ty.NewFnPtr(ty.NewFnSig([]*ty.Ty{ty.Types.Unit, ty.NewTup(inputs...)}, ty.NewTup(ty.Types.Unit, output), false, ty.Safe, ty.AbiRust))
	byRefTy := ty.NewFnPtr(ty.NewFnSig(nil, ty.NewTup(byRef...), false, ty.Safe, ty.AbiRust))
	args := ty.NewCoroutineClosureArgs(ty.GenericArgs{}, kindTy, parts, ty.NewTup(upvars...), byRefTy)
	return ty.NewCoroutineClosure(def, args.Args)
}

// coroutine creates an `async` (or gen) coroutine type returning ret.
func (w *world) coroutine(kind ty.CoroutineKind, resume, yield, ret *ty.Ty) *ty.Ty {
	return w.coroutineWith(kind, nil, nil, resume, yield, ret)
}

// coroutineWith declares a coroutine with upvar types and the types saved
// across its suspension points (its witness types).
func (w *world) coroutineWith(kind ty.CoroutineKind, upvars, saved []*ty.Ty, resume, yield, ret *ty.Ty) *ty.Ty {
	w.nclosures++
	host := w.tcx.CreateDef(w.root, ty.DefPathData{Kind: ty.DPValueNs, Name: fmt.Sprintf("host%d", w.nclosures)}, middle.DefData{Kind: base.DefFn})
	def := w.tcx.CreateDef(host, ty.DefPathData{Kind: ty.DPClosure}, middle.DefData{Kind: base.DefClosure})
	w.generics[def] = ty.NewGenerics(host, 0, nil, false)
	w.coroutines[def] = kind
	w.saved[def] = saved
	args := ty.NewCoroutineArgs(ty.GenericArgs{}, ty.Types.Unit, resume, yield, ret, ty.NewTup(upvars...))
	return ty.NewCoroutine(def, args.Args)
}

// ---- query helpers ----

// env returns the param env of fn item name ("" for the empty env) and
// the item's scope for lowering query strings.
func (w *world) env(fn string) (ty.ParamEnv, map[string]ty.GenericArg) {
	if fn == "" {
		return ty.EmptyParamEnv, map[string]ty.GenericArg{}
	}
	d := w.lookup(fn)
	return w.tcx.ParamEnv(d), w.info[d].params
}

// newInfcx returns an inference context for mode.
func (w *world) newInfcx(mode ty.TypingMode) *infer.InferCtxt {
	b := infer.NewBuilder(w.tcx)
	if mode.Kind == ty.TypingTypeck {
		b = b.WithDefiningOpaqueTypes(nil)
	}
	return b.Build(mode)
}

var typeckMode = ty.TypingMode{Kind: ty.TypingTypeck, Anchor: base.NoDef}

// parsePred parses `Type: Trait<..>` (possibly `Type: !Trait`) or
// `<T as Tr>::A == Type`.
func (w *world) parsePred(sc map[string]ty.GenericArg, src string) *ty.Predicate {
	if strings.HasPrefix(src, "WF(") && strings.HasSuffix(src, ")") {
		return ty.NewWellFormed(ty.TypeTerm(w.parseTy(sc, src[3:len(src)-1])))
	}
	if i := strings.Index(src, "=="); i >= 0 {
		lhs := w.parseTy(sc, src[:i])
		rhs := w.parseTy(sc, src[i+2:])
		a := lhs.Alias()
		return ty.NewProjectionPredicate(ty.ProjectionPredicate{Alias: a.ToTerm(), Term: ty.TypeTerm(rhs)})
	}
	p := &parser{toks: lex(src)}
	self := w.lowerTy(sc, p.parseType())
	p.expect(":")
	bs := p.parseBounds()
	return w.lowerBound(sc, self, bs[0])[0]
}

func (w *world) parseTy(sc map[string]ty.GenericArg, src string) *ty.Ty {
	p := &parser{toks: lex(src)}
	return w.lowerTy(sc, p.parseType())
}

// show prints a type with the world's names.
func (w *world) show(t *ty.Ty) string {
	s := ty.Print(w.tcx, t)
	return strings.ReplaceAll(s, "t::", "")
}

func (w *world) showArgs(a ty.GenericArgs) string {
	var parts []string
	for _, x := range a.Slice() {
		if t := x.Ty(); t != nil {
			parts = append(parts, w.show(t))
		} else {
			parts = append(parts, ty.PrintConst(w.tcx, x.Const()))
		}
	}
	return "[" + strings.Join(parts, ", ") + "]"
}

// describe summarizes a selection result.
func (w *world) describe(infcx *infer.InferCtxt, src *ImplSource, err *SelectionError) string {
	w.lastImplArgs = ty.GenericArgs{}
	switch {
	case err != nil && err.Kind == SelTraitDynIncompatible:
		return "error(dyn-incompatible " + w.declNameOf(err.Def) + ")"
	case err != nil:
		return "error(" + err.Error() + ")"
	case src == nil:
		return "ambiguous"
	}
	switch src.Kind {
	case middle.ImplSourceUserDefined:
		w.lastImplArgs = resolve(infcx, src.Args)
		return w.declNameOf(src.Impl) + w.showArgs(w.lastImplArgs)
	case middle.ImplSourceParam:
		return "param"
	}
	switch src.Builtin.Kind {
	case middle.BuiltinObject:
		return fmt.Sprintf("object(%d)", src.Builtin.Index)
	case middle.BuiltinTraitUpcasting:
		return fmt.Sprintf("upcast(%d)", src.Builtin.Index)
	}
	return "builtin"
}

func (w *world) declNameOf(d base.DefId) string {
	if i, ok := w.info[d]; ok && i.decl != nil {
		return i.decl.name
	}
	return w.tcx.DefPathDebugStr(d)
}

// selectIn selects a trait goal in fn's param env with a fresh inference
// context; `?N` in the goal are inference variables. It returns the
// description and the context.
func (w *world) selectIn(mode ty.TypingMode, fn, goal string) (string, *infer.InferCtxt, map[int]*ty.Ty) {
	env, sc := w.env(fn)
	infcx := w.newInfcx(mode)
	w.cur = &inferScope{infcx: infcx, vars: map[int]*ty.Ty{}}
	pred := w.parsePred(sc, goal)
	vars := w.cur.vars
	s := NewSelectionContext(infcx)
	src, err := s.Select(infer.NewObligation(infer.DummyCause(), env, pred))
	return w.describe(infcx, src, err), infcx, vars
}

// evaluate evaluates a goal and returns the EvaluationResult name.
func (w *world) evaluate(mode ty.TypingMode, fn, goal string) string {
	env, sc := w.env(fn)
	infcx := w.newInfcx(mode)
	w.cur = &inferScope{infcx: infcx, vars: map[int]*ty.Ty{}}
	pred := w.parsePred(sc, goal)
	r := EvaluateObligationNoOverflow(infcx, infer.NewObligation(infer.DummyCause(), env, pred))
	return evalName(r)
}

func evalName(r EvaluationResult) string { return evalResultName(r) }

// fulfill registers goals and runs the fulfillment engine to completion
// (errors on ambiguity) and returns "ok" or the error codes, plus the
// inference variables of the goals resolved.
func (w *world) fulfill(mode ty.TypingMode, fn string, goals ...string) (string, *infer.InferCtxt, map[int]*ty.Ty) {
	env, sc := w.env(fn)
	infcx := w.newInfcx(mode)
	w.cur = &inferScope{infcx: infcx, vars: map[int]*ty.Ty{}}
	ocx := NewObligationCtxt(infcx)
	type unify struct{ a, b *ty.Ty }
	var unifies []unify
	for _, g := range goals {
		if l, r, ok := strings.Cut(g, " := "); ok {
			unifies = append(unifies, unify{w.parseTy(sc, l), w.parseTy(sc, r)})
			continue
		}
		ocx.RegisterObligation(infer.NewObligation(infer.DummyCause(), env, w.parsePred(sc, g)))
	}
	vars := w.cur.vars
	prefix := ""
	if len(unifies) > 0 {
		// Goals `?N := T` are unified after a first fulfillment round, to
		// check that stalled obligations make progress afterwards.
		if errs := ocx.TryEvaluateObligations(); len(errs) > 0 {
			return "early-error", infcx, vars
		}
		prefix = fmt.Sprintf("stalled(%d) ", len(ocx.PendingObligations()))
		for _, u := range unifies {
			if err := ocx.Eq(infer.DummyCause(), env, u.a, u.b); err != nil {
				return prefix + "unify-error", infcx, vars
			}
		}
	}
	errs := ocx.EvaluateObligationsErrorOnAmbiguity()
	if len(errs) == 0 {
		return prefix + "ok", infcx, vars
	}
	parts := []string{}
	for _, e := range errs {
		parts = append(parts, [...]string{"cycle", "select", "project", "subtype", "const-equate", "ambiguity"}[e.Code])
	}
	return prefix + strings.Join(parts, ","), infcx, vars
}

// normalize normalizes a type in fn's env and mode; obligations are solved
// with an ObligationCtxt (errors and ambiguity make the result nil).
func (w *world) normalize(mode ty.TypingMode, fn, src string) *ty.Ty {
	env, sc := w.env(fn)
	infcx := w.newInfcx(mode)
	w.cur = &inferScope{infcx: infcx, vars: map[int]*ty.Ty{}}
	t := w.parseTy(sc, src)
	ocx := NewObligationCtxt(infcx)
	n := OcxNormalize(ocx, infer.DummyCause(), env, t)
	if errs := ocx.EvaluateObligationsErrorOnAmbiguity(); len(errs) > 0 {
		return nil
	}
	return resolve(infcx, n)
}

// normalizeErasing runs the normalize_erasing_regions query machinery
// (nil on failure).
func (w *world) normalizeErasing(mode ty.TypingMode, fn, src string) *ty.Ty {
	env, sc := w.env(fn)
	t := w.parseTy(sc, src)
	r, ok := w.tcx.TryNormalizeErasingRegions(ty.TypingEnv{Mode: mode, ParamEnv: env}, t)
	if !ok {
		return nil
	}
	return r
}

// sameTy reports whether t is (by identity) the type want written in fn's
// scope; want "error" matches nil.
func (w *world) sameTy(fn string, t *ty.Ty, want string) bool {
	if want == "error" || t == nil {
		return want == "error" && t == nil
	}
	_, sc := w.env(fn)
	return t == w.parseTy(sc, want)
}

// sizednessConstraintFor is rustc_ty_utils sizedness_constraint_for_ty.
func sizednessConstraintFor(tcx *middle.Ctxt, kind middle.SizedTraitKind, t *ty.Ty) *ty.Ty {
	switch t.Kind() {
	case ty.Str, ty.Slice, ty.Dynamic:
		if kind == middle.SizedTrait {
			return t
		}
		return nil
	case ty.Foreign, ty.Param, ty.Alias:
		return t
	case ty.Tuple:
		f := t.TupleFields()
		if f.Len() == 0 {
			return nil
		}
		return sizednessConstraintFor(tcx, kind, f.At(f.Len()-1))
	case ty.Adt:
		c := tcx.AdtSizednessConstraint(t.DefId(), kind)
		if c == nil {
			return nil
		}
		return sizednessConstraintFor(tcx, kind, ty.Instantiate(c, t.Args()))
	}
	return nil
}

// opaque declares an opaque type `name` (an `impl Bounds` with the given
// hidden type) usable in query strings.
func (w *world) opaque(name, bounds, hidden string) *ty.Ty {
	host := w.tcx.CreateDef(w.root, ty.DefPathData{Kind: ty.DPValueNs, Name: "host_" + name}, middle.DefData{Kind: base.DefFn})
	def := w.tcx.CreateDef(host, ty.DefPathData{Kind: ty.DPOpaqueTy}, middle.DefData{Kind: base.DefOpaqueTy})
	w.generics[def] = ty.NewGenerics(base.NoDef, 0, nil, false)
	w.preds[def] = &ty.GenericPredicates{Parent: base.NoDef}
	op := ty.NewOpaque(def, ty.GenericArgs{})
	w.namedTys[name] = op
	sc := map[string]ty.GenericArg{}
	p := &parser{toks: lex(bounds)}
	bs := p.parseBounds()
	w.itemBounds[def] = []*ty.Predicate{w.sizedPred(op)}
	for _, b := range bs {
		w.itemBounds[def] = append(w.itemBounds[def], w.lowerBound(sc, op, b)...)
	}
	w.typeOf[def] = w.parseTy(sc, hidden)
	return op
}

// splitTop splits s at top-level commas (outside <>, (), []).
func splitTop(s string) []string {
	var out []string
	depth, start := 0, 0
	for i, r := range s {
		switch r {
		case '<', '(', '[':
			depth++
		case '>', ')', ']':
			depth--
		case ',':
			if depth == 0 {
				out = append(out, strings.TrimSpace(s[start:i]))
				start = i + 1
			}
		}
	}
	if t := strings.TrimSpace(s[start:]); t != "" {
		out = append(out, t)
	}
	return out
}

// sameArg compares a generic argument with a type written in fn's scope
// by identity; `_` matches an unresolved type inference variable.
func (w *world) sameArg(fn string, a ty.GenericArg, want string) bool {
	if !a.IsType() {
		return ty.PrintConst(w.tcx, a.Const()) == want
	}
	if want == "_" {
		return a.Ty().IsTyVar()
	}
	_, sc := w.env(fn)
	return a.Ty() == w.parseTy(sc, want)
}

// sameImplSource compares a selection description `impl#N[args]` with
// want, comparing the impl name textually and the arguments by identity.
func (w *world) sameImplSource(fn, got, want string) bool {
	gi, wi := strings.IndexByte(got, '['), strings.IndexByte(want, '[')
	if gi < 0 || wi < 0 || !strings.HasPrefix(got, "impl#") || got[:gi] != want[:wi] || !strings.HasSuffix(want, "]") {
		return got == want
	}
	wants := splitTop(want[wi+1 : len(want)-1])
	args := w.lastImplArgs.Slice()
	if len(args) != len(wants) {
		return false
	}
	for i, a := range args {
		if !w.sameArg(fn, a, wants[i]) {
			return false
		}
	}
	return true
}

// sameFulfillment compares a fulfillment outcome `code ?k=T ...` with the
// result code and the resolved inference variables, types by identity.
func (w *world) sameFulfillment(fn, code string, infcx *infer.InferCtxt, vars map[int]*ty.Ty, want string) bool {
	parts := strings.Split(want, " ?")
	if parts[0] != code {
		return false
	}
	if len(parts)-1 != len(vars) {
		return false
	}
	for _, b := range parts[1:] {
		var k int
		eq := strings.IndexByte(b, '=')
		if eq < 0 {
			return false
		}
		if _, err := fmt.Sscan(b[:eq], &k); err != nil {
			return false
		}
		v, ok := vars[k]
		if !ok || !w.sameArg(fn, ty.TypeArg(resolve(infcx, v)), b[eq+1:]) {
			return false
		}
	}
	return true
}

// viewNamed returns the crate view called name in check specs: "" is the
// whole program, "local" the declarations' crate, "down" the downstream
// crate.
func (w *world) viewNamed(name string) ty.CrateView {
	switch name {
	case "":
		return ty.WholeProgram
	case "local":
		return ty.ViewOf(w.root)
	case "down":
		return ty.ViewOf(w.downRoot)
	}
	panic("dsl: unknown view " + name)
}
