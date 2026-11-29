package ty

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"cmd/compile/internal/rust/base"
)

// PrintEnv supplies what the printer needs from the definition table and
// queries. It is implemented by *middle.Ctxt. Printing with a nil PrintEnv
// prints definitions as DefIds.
type PrintEnv interface {
	DefaultEnv
	ParentEnv
	// DefKey returns the parent and path component of a definition.
	DefKey(def base.DefId) DefKey
	// DefKind returns the kind of a definition.
	DefKind(def base.DefId) base.DefKind
	// CrateName returns the name of a crate as used in paths.
	CrateName(c base.CrateNum) string
	// LocalCrate returns the crate rustc would be compiling (LOCAL_CRATE):
	// its items print without the crate name, and its closures with their
	// source location.
	LocalCrate() base.CrateNum
	// VisibleParent returns the visible_parent_map entry of def computed
	// for compiling crate local, if any (see [VisibleParent]).
	VisibleParent(local base.CrateNum, def base.DefId) (VisibleParent, bool)
	// TrimmedDefPath returns the trimmed name of def (rustc
	// trimmed_def_paths) for compiling crate local, if it has one.
	TrimmedDefPath(local base.CrateNum, def base.DefId) (string, bool)
	// ImplTraitRef returns the trait ref of a trait impl.
	ImplTraitRef(impl base.DefId) (TraitRef, bool)
	// FnSig returns the signature of a function item.
	FnSig(def base.DefId) *FnSig
	// SafeTargetFeatures reports a safe fn with `#[target_feature]`
	// (rustc codegen_fn_attrs(def).safe_target_features).
	SafeTargetFeatures(def base.DefId) bool
	// TraitDef returns the definition of a trait.
	TraitDef(def base.DefId) *TraitDef
	// CoroutineKind returns the coroutine kind of a closure/coroutine def.
	CoroutineKind(def base.DefId) CoroutineKind
	// CoroutineForClosure returns the coroutine of a coroutine-closure.
	CoroutineForClosure(def base.DefId) base.DefId
	// FnTraitKind returns the closure kind of the Fn, FnMut and FnOnce
	// lang item traits.
	FnTraitKind(def base.DefId) (ClosureKind, bool)
	// AsyncFnTraitKind returns the closure kind of the AsyncFn,
	// AsyncFnMut and AsyncFnOnce lang item traits.
	AsyncFnTraitKind(def base.DefId) (ClosureKind, bool)
	// FnTraitDef returns the Fn* (or AsyncFn* if async) lang item trait of
	// kind (rustc fn_trait_kind_to_def_id).
	FnTraitDef(kind ClosureKind, async bool) (base.DefId, bool)
	// LangItemName returns the `#[lang = ".."]` name of def, if it is a
	// lang item.
	LangItemName(def base.DefId) (string, bool)
	// ExplicitSuperPredicatesOf returns the explicit `Self: ...` bounds of
	// a trait (rustc explicit_super_predicates_of).
	ExplicitSuperPredicatesOf(def base.DefId) []SpannedPredicate
	// ExplicitItemBounds returns the bounds written on an opaque type or
	// associated type, in terms of its own generics (rustc
	// explicit_item_bounds).
	ExplicitItemBounds(def base.DefId) []SpannedPredicate
	// DefSpan returns the span of a definition (for closures and async
	// blocks: the closure head / the `async` keyword, as rustc's def_span).
	DefSpan(def base.DefId) base.Span
	// SpanString formats a span as rustc's span_to_diagnostic_string:
	// `file:line:col: line:col` with the file as rustc would name it.
	SpanString(sp base.Span) string
	// SpanSnippet returns the source text of a span (rustc
	// span_to_snippet).
	SpanSnippet(sp base.Span) (string, bool)
}

// VisibleParent is one entry of rustc's visible_parent_map: the module
// through which an upstream definition is publicly reachable, and the name
// it is exported under there. Name is used when Parent is not the
// definition's real parent (a re-export); an empty Name then means no
// public, non-`_` re-export exists and the real def path is printed.
type VisibleParent struct {
	Parent base.DefId
	Name   string
}

// PrintStyle selects one of rustc's printing modes for definition paths.
// The zero value is rustc's Display under with_no_trimmed_paths, the style
// of MIR local declarations, THIR dumps and Debug output
// (`std::vec::Vec<i32>`).
type PrintStyle struct {
	// Trimmed prints a definition with a program-wide unique name as just
	// that name (rustc trimmed_def_paths, on for every rustc Display that
	// is not wrapped in with_no_trimmed_paths, e.g. -Zunpretty=hir,typed:
	// `Vec<i32>`).
	Trimmed bool
	// NoVisiblePaths prints upstream definitions by their defining path
	// instead of their public re-export path (rustc with_no_visible_paths).
	NoVisiblePaths bool
	// ForcedImplFilenameLine prints impls of the local crate as
	// `<impl at FILE:L:C: L:C>` (rustc with_forced_impl_filename_line, used
	// by MIR dump headers).
	ForcedImplFilenameLine bool
}

var (
	// DisplayStyle is rustc's plain Display (`ty.to_string()`), with
	// trimmed paths.
	DisplayStyle = PrintStyle{Trimmed: true}
	// NoTrimmedStyle is rustc's Display under with_no_trimmed_paths (the
	// default of the Print* functions).
	NoTrimmedStyle = PrintStyle{}
)

// TypeName returns the string std::any::type_name produces for t (rustc
// rustc_const_eval::util::type_name): defining paths, crate names always
// printed, closures by def path.
func TypeName(env PrintEnv, t *Ty) string {
	p := printer{env: env, typeName: true}
	p.printType(t)
	return p.String()
}

// Display formats t as rustc's Display (`ty.to_string()`, trimmed paths),
// the style of -Zunpretty=hir,typed.
func Display(env PrintEnv, t *Ty) string { return DisplayStyle.Ty(env, t) }

// Print formats t as rustc's Display under with_no_trimmed_paths (MIR
// local declarations, `{:?}`): visible paths, local crate unqualified.
func Print(env PrintEnv, t *Ty) string { return NoTrimmedStyle.Ty(env, t) }

// PrintConst formats a const (style NoTrimmedStyle).
func PrintConst(env PrintEnv, c *Const) string { return NoTrimmedStyle.Const(env, c) }

// PrintFnSig formats a signature as a fn pointer type would print (style
// NoTrimmedStyle).
func PrintFnSig(env PrintEnv, s *FnSig) string { return NoTrimmedStyle.FnSig(env, s) }

// PrintTraitRef formats `<Self as Trait<..>>` (style NoTrimmedStyle).
func PrintTraitRef(env PrintEnv, t TraitRef) string { return NoTrimmedStyle.TraitRef(env, t) }

// PrintTraitPath formats only the trait path of t, `Trait<..>` (rustc
// print_only_trait_path; style NoTrimmedStyle).
func PrintTraitPath(env PrintEnv, t TraitRef) string { return NoTrimmedStyle.TraitPath(env, t) }

// PrintPredicate formats a predicate (style NoTrimmedStyle).
func PrintPredicate(env PrintEnv, pr *Predicate) string { return NoTrimmedStyle.Predicate(env, pr) }

// PrintInstance formats an instance (`path::<args>` plus a suffix for
// non-item kinds; style NoTrimmedStyle).
func PrintInstance(env PrintEnv, i Instance) string { return NoTrimmedStyle.Instance(env, i) }

// PrintDefPath formats the path of def with its full args (rustc
// def_path_str_with_args under with_no_trimmed_paths).
func PrintDefPath(env PrintEnv, def base.DefId, args GenericArgs) string {
	return NoTrimmedStyle.DefPath(env, def, args)
}

// PrintValuePath is PrintDefPath in value namespace (`f::<T>`).
func PrintValuePath(env PrintEnv, def base.DefId, args GenericArgs) string {
	return NoTrimmedStyle.ValuePath(env, def, args)
}

func (s PrintStyle) printer(env PrintEnv) printer { return printer{env: env, style: s} }

// Ty formats a type.
func (s PrintStyle) Ty(env PrintEnv, t *Ty) string {
	p := s.printer(env)
	p.printType(t)
	return p.String()
}

// Const formats a const.
func (s PrintStyle) Const(env PrintEnv, c *Const) string {
	p := s.printer(env)
	p.printConst(c, false)
	return p.String()
}

// FnSig formats a signature as a fn pointer type would print.
func (s PrintStyle) FnSig(env PrintEnv, sig *FnSig) string {
	p := s.printer(env)
	p.printFnSig(sig)
	return p.String()
}

// TraitRef formats `<Self as Trait<..>>`.
func (s PrintStyle) TraitRef(env PrintEnv, t TraitRef) string {
	p := s.printer(env)
	p.WriteString("<")
	p.printType(t.SelfTy())
	p.WriteString(" as ")
	p.printDefPath(t.Def, t.Args, p.fullLts(t.Def))
	p.WriteString(">")
	return p.String()
}

// TraitPath formats only the trait path of t, `Trait<..>`.
func (s PrintStyle) TraitPath(env PrintEnv, t TraitRef) string {
	p := s.printer(env)
	p.printDefPath(t.Def, t.Args, p.fullLts(t.Def))
	return p.String()
}

// Predicate formats a predicate.
func (s PrintStyle) Predicate(env PrintEnv, pr *Predicate) string {
	p := s.printer(env)
	p.printPredicate(pr)
	return p.String()
}

// Instance formats an instance.
func (s PrintStyle) Instance(env PrintEnv, i Instance) string {
	p := s.printer(env)
	p.printValuePath(i.DefId(), i.Args)
	switch i.Def.Tag {
	case InstItem:
	case InstIntrinsic:
		p.WriteString(" - intrinsic")
	case InstLlvmIntrinsic:
		p.WriteString(" - LLVM intrinsic")
	case InstVirtual:
		p.WriteString(" - virtual#" + strconv.Itoa(i.Def.Index))
	default:
		p.WriteString(" - ")
		p.printShim(i.Def)
	}
	return p.String()
}

// DefPath formats the path of def with its full args (rustc
// def_path_str_with_args) in type namespace. Empty args are rustc's empty
// argument list (def_path_str): no erased lifetimes are added, so trimmed
// and visible paths apply.
func (s PrintStyle) DefPath(env PrintEnv, def base.DefId, args GenericArgs) string {
	p := s.printer(env)
	lts := 0
	if !args.IsEmpty() {
		lts = p.fullLts(def)
	}
	p.printDefPath(def, args, lts)
	return p.String()
}

// ValuePath is DefPath in value namespace (`f::<T>`).
func (s PrintStyle) ValuePath(env PrintEnv, def base.DefId, args GenericArgs) string {
	p := s.printer(env)
	p.printValuePath(def, args)
	return p.String()
}

// printer implements both rustc's FmtPrinter (Display; typeName false) and
// TypeNamePrinter (typeName true).
type printer struct {
	strings.Builder
	env      PrintEnv
	style    PrintStyle
	typeName bool // std::any::type_name mode (rustc TypeNamePrinter)
	inValue  bool // value namespace: generic args printed as `::<..>`
	// emptyPath is rustc FmtPrinter's empty_path: nothing of the current
	// path has been written (the local crate name is omitted).
	emptyPath bool
	// staticRegions is set while printing the header of an impl without
	// lifetime parameters (see printImplPath): every region there is
	// 'static, which rustc prints since impl headers are not erased.
	staticRegions bool
	// implArgs instantiate the parameters of that header as they are
	// printed; arguments come from erased code and print without regions.
	implArgs    GenericArgs
	hasImplArgs bool
}

// regionName is how an erased region prints in the current position.
func (p *printer) regionName() string {
	if p.staticRegions {
		return "'static"
	}
	return "'_"
}

// ownArgsNoDefaults is Generics.OwnArgsNoDefaults for args printed in the
// current position: inside a lazily instantiated impl header the defaults
// are compared after instantiation, as rustc compares the instantiated
// header. Substitution preserves equality, so the instantiated list is
// never longer.
func (p *printer) ownArgsNoDefaults(g *Generics, args GenericArgs) []GenericArg {
	own := g.OwnArgsNoDefaults(p.env, args)
	if p.hasImplArgs && args.HasParam() {
		own = own[:len(g.OwnArgsNoDefaults(p.env, Instantiate(args, p.implArgs)))]
	}
	return own
}

// printImplArg prints argument i of the impl header being printed, outside
// static-region mode; false if there is no such argument.
func (p *printer) printImplArg(i uint32) bool {
	if !p.hasImplArgs || int(i) >= p.implArgs.Len() {
		return false
	}
	was, args, has := p.staticRegions, p.implArgs, p.hasImplArgs
	p.staticRegions, p.implArgs, p.hasImplArgs = false, GenericArgs{}, false
	p.printArg(args.At(int(i)))
	p.staticRegions, p.implArgs, p.hasImplArgs = was, args, has
	return true
}

func (p *printer) sub() printer {
	return printer{env: p.env, style: p.style, typeName: p.typeName}
}

func (p *printer) tyString(t *Ty) string {
	q := p.sub()
	q.printType(t)
	return q.String()
}

func (p *printer) local() base.CrateNum { return p.env.LocalCrate() }

func (p *printer) printValuePath(def base.DefId, args GenericArgs) {
	was := p.inValue
	p.inValue = true
	p.printDefPath(def, args, p.fullLts(def))
	p.inValue = was
}

func (p *printer) printShim(k InstanceKind) {
	switch k.Tag {
	case InstVTableShim:
		p.WriteString("shim(vtable)")
	case InstReifyShim:
		switch k.Reify {
		case ReifyFnPtr:
			p.WriteString("shim(reify-fnptr)")
		case ReifyVtable:
			p.WriteString("shim(reify-vtable)")
		default:
			p.WriteString("shim(reify)")
		}
	case InstThreadLocalShim:
		p.WriteString("shim(tls)")
	case InstFnPtrShim, InstCloneShim, InstFnPtrAsPtrShim, InstFnPtrFromPtrShim, InstAsyncDropGlue:
		p.WriteString("shim(" + p.tyString(k.Ty) + ")")
	case InstClosureOnceShim, InstConstructCoroutineInClosureShim:
		p.WriteString("shim")
	case InstDropGlue:
		if k.Ty == nil {
			p.WriteString("shim(None)")
		} else {
			p.WriteString("shim(Some(" + p.tyString(k.Ty) + "))")
		}
	case InstFutureDropPollShim:
		p.WriteString("dropshim(" + p.tyString(k.Ty) + "-" + p.tyString(k.Ty2) + ")")
	case InstAsyncDropGlueCtorShim:
		p.WriteString("shim(Some(" + p.tyString(k.Ty) + "))")
	}
}

func (p *printer) printArg(a GenericArg) {
	if a.ty != nil {
		p.printType(a.ty)
	} else {
		p.printConst(a.ct, false)
	}
}

func printArg(env PrintEnv, a GenericArg, _ bool) string {
	p := printer{env: env}
	if a.IsZero() {
		return "<no arg>"
	}
	p.printArg(a)
	return p.String()
}

func (p *printer) commaSepArgs(args []GenericArg) {
	for i, a := range args {
		if i > 0 {
			p.WriteString(", ")
		}
		p.printArg(a)
	}
}

// printOwnArgs prints lts erased lifetime arguments as `'_` followed by
// args, comma separated, and reports whether anything was printed.
func (p *printer) printOwnArgs(lts int, args []GenericArg) bool {
	for i := range lts {
		if i > 0 {
			p.WriteString(", ")
		}
		p.WriteString(p.regionName())
	}
	if lts > 0 && len(args) > 0 {
		p.WriteString(", ")
	}
	p.commaSepArgs(args)
	return lts+len(args) > 0
}

func (p *printer) commaSepTys(tys []*Ty) {
	for i, t := range tys {
		if i > 0 {
			p.WriteString(", ")
		}
		p.printType(t)
	}
}

func (p *printer) writeArgList(a GenericArgs) {
	p.WriteString("[")
	p.commaSepArgs(a.Slice())
	p.WriteString("]")
}

// genericDelims writes `<`, f, `>` with value-namespace mode off inside
// (rustc generic_delimiters).
func (p *printer) genericDelims(f func()) {
	was := p.inValue
	p.inValue = false
	p.WriteString("<")
	f()
	p.WriteString(">")
	p.inValue = was
}

func (p *printer) printType(t *Ty) {
	if p.typeName {
		switch t.kind {
		case Param, Infer, Error:
			p.WriteString("_")
			return
		case Adt, Closure, CoroutineClosure, Coroutine, FnDef:
			p.printDefPath(t.def, t.args, p.fullLts(t.def))
			return
		case Alias:
			switch AliasTyKind(t.sub) {
			case Projection, Opaque:
				p.printDefPath(t.def, t.args, p.fullLts(t.def))
				return
			case Free:
				base.Bugf("type_name: unexpected free alias %v", t)
			default:
				base.Bugf("type_name: unexpected inherent projection %v", t)
			}
		case Foreign:
			p.printDefPath(t.def, GenericArgs{}, 0)
			return
		case CoroutineWitness:
			base.Bugf("type_name: unexpected CoroutineWitness")
		}
	}
	p.prettyType(t)
}

func (p *printer) prettyType(t *Ty) {
	switch t.kind {
	case Bool:
		p.WriteString("bool")
	case Char:
		p.WriteString("char")
	case Int:
		p.WriteString(IntTy(t.sub).Name())
	case Uint:
		p.WriteString(UintTy(t.sub).Name())
	case Float:
		p.WriteString(FloatTy(t.sub).Name())
	case Str:
		p.WriteString("str")
	case Never:
		p.WriteString("!")
	case Pat:
		p.WriteString("pattern_type!(")
		p.printType(t.elem)
		p.WriteString(" is ")
		p.printPattern(t.ext.(*Pattern))
		p.WriteString(")")
	case RawPtr:
		p.WriteString("*")
		p.WriteString(Mutability(t.sub).PtrStr())
		p.WriteString(" ")
		p.printType(t.elem)
	case Ref:
		p.WriteString("&")
		if p.staticRegions {
			p.WriteString("'static ")
		}
		p.WriteString(Mutability(t.sub).PrefixStr())
		p.printType(t.elem)
	case Tuple:
		f := t.TupleFields().Slice()
		p.WriteString("(")
		p.commaSepTys(f)
		if len(f) == 1 {
			p.WriteString(",")
		}
		p.WriteString(")")
	case FnDef:
		if p.env == nil {
			p.WriteString("fn item {")
			p.printValuePath(t.def, t.args)
			p.WriteString("}")
			return
		}
		sig := Instantiate(p.env.FnSig(t.def), t.args)
		if p.env.SafeTargetFeatures(t.def) {
			p.WriteString("#[target_feature(..)] ")
			sig = sig.WithSafety(Safe)
		}
		p.printFnSig(sig)
		p.WriteString(" {")
		p.printValuePath(t.def, t.args)
		p.WriteString("}")
	case FnPtr:
		p.printFnSig(t.ext.(*FnSig))
	case Infer:
		v := t.InferTy()
		switch v.Kind {
		case TyVar:
			p.WriteString("_")
		case IntVar:
			p.WriteString("{integer}")
		case FloatVar:
			p.WriteString("{float}")
		case FreshTy:
			p.WriteString("FreshTy(" + strconv.Itoa(int(v.Index)) + ")")
		case FreshIntTy:
			p.WriteString("FreshIntTy(" + strconv.Itoa(int(v.Index)) + ")")
		case FreshFloatTy:
			p.WriteString("FreshFloatTy(" + strconv.Itoa(int(v.Index)) + ")")
		}
	case Error:
		p.WriteString("{type error}")
	case Param:
		if !p.printImplArg(t.ParamTy().Index) {
			p.WriteString(t.ext.(string))
		}
	case Adt:
		p.printDefPath(t.def, t.args, p.fullLts(t.def))
	case Dynamic:
		if p.staticRegions {
			p.WriteString("(dyn ")
			p.printDynExistential(t.Preds())
			p.WriteString(" + 'static)")
			return
		}
		p.WriteString("dyn ")
		p.printDynExistential(t.Preds())
	case Foreign:
		p.printDefPath(t.def, GenericArgs{}, 0)
	case Alias:
		p.printAlias(t)
	case Coroutine:
		p.printCoroutine(t)
	case CoroutineWitness:
		p.WriteString("{coroutine witness")
		p.printClosureInner(t.def, t.args)
		p.WriteString("}")
	case Closure:
		p.WriteString("{closure")
		p.printClosureInner(t.def, t.args)
		p.WriteString("}")
	case CoroutineClosure:
		p.WriteString("{")
		if p.env != nil {
			ck := p.env.CoroutineKind(p.env.CoroutineForClosure(t.def))
			if ck.Tag != DesugaredCoroutine || ck.Source != SourceClosure {
				base.Bugf("ty: print: coroutine of coroutine-closure %v is %v", t.def, ck)
			}
			p.WriteString(ck.Desugaring.String())
		} else {
			p.WriteString("async ")
		}
		p.WriteString("closure")
		p.printClosureInner(t.def, t.args)
		p.WriteString("}")
	case Array:
		p.WriteString("[")
		p.printType(t.elem)
		p.WriteString("; ")
		p.printConst(t.ext.(*Const), false)
		p.WriteString("]")
	case Slice:
		p.WriteString("[")
		p.printType(t.elem)
		p.WriteString("]")
	default:
		base.Bugf("ty: print: bad kind %v", t.kind)
	}
}

// printCoroutine prints a coroutine type (rustc pretty_print_type,
// non-verbose): `{async block@SPAN}`, `{async fn body of f()}`,
// `{static coroutine@SPAN}`.
func (p *printer) printCoroutine(t *Ty) {
	p.WriteString("{")
	var ck CoroutineKind
	if p.env != nil {
		ck = p.env.CoroutineKind(t.def)
	}
	if ck.Tag == PlainCoroutine && ck.Movability == Static {
		p.WriteString("static ")
	}
	if ck.Tag == NotCoroutine {
		p.WriteString("coroutine")
	} else {
		p.WriteString(ck.String())
	}
	if ck.IsFnLike() {
		p.WriteString(" of ")
		fn := p.env.Parent(t.def)
		p.printDefPath(fn, t.args, p.fullLts(fn))
		p.WriteString("()")
	} else {
		p.printClosureInner(t.def, t.args)
	}
	p.WriteString("}")
}

// printClosureInner prints `@` and the closure's source location (local
// closures) or def path (rustc pretty_print_closure_inner).
func (p *printer) printClosureInner(def base.DefId, args GenericArgs) {
	p.WriteString("@")
	if p.env != nil && def.Krate == p.local() {
		p.WriteString(p.env.SpanString(p.env.DefSpan(def)))
		return
	}
	p.printDefPath(def, args, p.fullLts(def))
}

// printAlias prints an alias type (rustc pretty_print_type for Alias and
// the AliasTerm printer).
func (p *printer) printAlias(t *Ty) {
	if p.env == nil {
		p.printDefPath(t.def, t.args, 0)
		return
	}
	switch AliasTyKind(t.sub) {
	case Inherent:
		p.printInherentProjection(t.def, t.args)
	case Projection:
		if p.isImplTraitInTrait(t.def) {
			p.printOpaqueImplType(t.def, t.args)
			return
		}
		p.printDefPath(t.def, t.args, p.fullLts(t.def))
	case Free:
		p.printDefPath(t.def, t.args, p.fullLts(t.def))
	case Opaque:
		parent := p.env.Parent(t.def)
		switch p.env.DefKind(parent) {
		case base.DefTyAlias, base.DefAssocTy:
			if pt := p.env.TypeOf(parent); pt.kind == Alias && AliasTyKind(pt.sub) == Opaque && pt.def == t.def {
				// The alias is exactly the opaque: print the alias.
				p.printDefPath(parent, t.args, p.fullLts(parent))
				return
			}
			p.printDefPath(t.def, t.args, p.fullLts(t.def))
		default:
			p.printOpaqueImplType(t.def, t.args)
		}
	}
}

// isImplTraitInTrait reports whether def is a synthesized RPITIT
// associated type (rustc is_impl_trait_in_trait).
func (p *printer) isImplTraitInTrait(def base.DefId) bool {
	return p.env.DefKey(def).Data.Data.Kind == DPAnonAssocTy && p.env.DefKind(def) == base.DefAssocTy
}

// printInherentProjection prints `Self::Name<args>` (rustc
// pretty_print_inherent_projection).
func (p *printer) printInherentProjection(def base.DefId, args GenericArgs) {
	p.printPathWithQualified(args.TypeAt(0), args.TypeAt(0), nil)
	p.printPathSimpleSuffix(p.env.DefKey(def).Data)
	own := args.Slice()[1:]
	if len(own) > 0 {
		if p.inValue {
			p.WriteString("::")
		}
		p.genericDelims(func() { p.commaSepArgs(own) })
	}
}

type opaqueFnKey struct {
	args  TyList
	self  *Ty
	async bool
}

type opaqueFnEntry struct {
	kind ClosureKind
	ret  Term
}

type opaqueAssoc struct {
	def  base.DefId
	term Term
}

type opaqueTrait struct {
	pred  TraitPredicate
	assoc []opaqueAssoc
}

// printOpaqueImplType prints `impl Bounds` from the explicit item bounds of
// an opaque type or RPITIT (rustc pretty_print_opaque_impl_type).
func (p *printer) printOpaqueImplType(def base.DefId, args GenericArgs) {
	env := p.env
	var traits []*opaqueTrait
	var fnKeys []opaqueFnKey
	fnTraits := map[opaqueFnKey]*opaqueFnEntry{}
	hasSized, hasNegSized, hasMetaSized := false, false, false

	insert := func(pred TraitPredicate, projDef base.DefId, term Term, hasProj bool) {
		kind, isFn := env.FnTraitKind(pred.Def())
		async := false
		if !isFn {
			kind, isFn = env.AsyncFnTraitKind(pred.Def())
			async = isFn
		}
		if pred.Polarity == Positive && isFn && pred.TraitRef.Args.Len() > 1 {
			if tup := pred.TraitRef.Args.At(1).Ty(); tup != nil && tup.kind == Tuple {
				k := opaqueFnKey{args: tup.TupleFields(), self: pred.SelfTy(), async: async}
				e, ok := fnTraits[k]
				if !ok {
					e = &opaqueFnEntry{kind: kind}
					fnTraits[k] = e
					fnKeys = append(fnKeys, k)
				}
				if kind.Extends(e.kind) {
					e.kind = kind
				}
				if hasProj && env.DefKey(projDef).Data.Data.Name == "Output" {
					e.ret = term
				}
				return
			}
		}
		var tr *opaqueTrait
		for _, x := range traits {
			if x.pred == pred {
				tr = x
				break
			}
		}
		if tr == nil {
			tr = &opaqueTrait{pred: pred}
			traits = append(traits, tr)
		}
		if hasProj {
			for i := range tr.assoc {
				if tr.assoc[i].def == projDef {
					tr.assoc[i].term = term
					return
				}
			}
			tr.assoc = append(tr.assoc, opaqueAssoc{projDef, term})
		}
	}

	for _, sp := range env.ExplicitItemBounds(def) {
		pr := Instantiate(sp.Pred, args)
		switch pr.kind {
		case PredTrait:
			tp := pr.Trait()
			if name, ok := env.LangItemName(tp.Def()); ok {
				switch name {
				case "sized":
					if tp.Polarity == Positive {
						hasSized = true
						continue
					}
					hasNegSized = true
				case "meta_sized":
					hasMetaSized = true
					continue
				case "pointee_sized":
					base.Bugf("ty: print: `PointeeSized` bound on opaque %v", def)
				}
			}
			insert(tp, base.NoDef, Term{}, false)
		case PredProjection:
			pp := pr.Projection()
			tr := pp.Alias.TraitRef(env)
			insert(TraitPredicate{TraitRef: tr, Polarity: Positive}, pp.Alias.Def, pp.Term, true)
		}
	}

	p.WriteString("impl ")
	first := true
	parenNeeded := len(fnKeys) > 1 || len(traits) > 0 || !hasSized
	for _, k := range fnKeys {
		e := fnTraits[k]
		if !first {
			p.WriteString(" + ")
		}
		if parenNeeded {
			p.WriteString("(")
		}
		traitDef, ok := env.FnTraitDef(e.kind, k.async)
		if !ok {
			base.Bugf("ty: print: missing Fn lang item for %v", e.kind)
		}
		if !e.ret.IsZero() {
			p.WriteString(env.DefKey(traitDef).Data.Data.Name)
			p.WriteString("(")
			p.commaSepTys(k.args.Slice())
			p.WriteString(")")
			if rt := e.ret.Ty(); rt != nil && !rt.IsUnit() {
				p.WriteString(" -> ")
				p.printArg(GenericArg(e.ret))
			}
			if parenNeeded {
				p.WriteString(")")
			}
			first = false
		} else {
			// Rendered like a regular trait below (rustc keeps the
			// already written parenthesis).
			traits = append(traits, &opaqueTrait{pred: TraitPredicate{
				TraitRef: NewTraitRef(traitDef, TypeArg(k.self), TypeArg(NewTupFromList(k.args))),
				Polarity: Positive,
			}})
		}
	}
	for _, tr := range traits {
		if !first {
			p.WriteString(" + ")
		}
		if tr.pred.Polarity == Negative {
			p.WriteString("!")
		}
		p.printDefPath(tr.pred.Def(), GenericArgs{}, 0)
		g := env.GenericsOf(tr.pred.Def())
		own := p.ownArgsNoDefaults(g, tr.pred.TraitRef.Args)
		if g.OwnLifetimes+len(own)+len(tr.assoc) > 0 {
			p.genericDelims(func() {
				any := p.printOwnArgs(g.OwnLifetimes, own)
				for _, a := range tr.assoc {
					if any {
						p.WriteString(", ")
					}
					any = true
					p.WriteString(env.DefKey(a.def).Data.Data.Name)
					p.WriteString(" = ")
					p.printArg(GenericArg(a.term))
				}
			})
		}
		first = false
	}
	// The local crate never enables sized_hierarchy in programs gorustc
	// dumps, so `MetaSized`/`PointeeSized` are spelled the classic way.
	addSized := hasSized && (first || hasNegSized)
	addMaybeSized := hasMetaSized && !hasNegSized
	if addSized || addMaybeSized {
		if !first {
			p.WriteString(" + ")
		}
		if addMaybeSized {
			p.WriteString("?")
		}
		p.WriteString("Sized")
	}
}

func (p *printer) printFnSig(s *FnSig) {
	p.WriteString(s.safety.PrefixStr())
	if s.abi != AbiRust {
		p.WriteString("extern ")
		p.WriteString(s.abi.String())
		p.WriteString(" ")
	}
	p.WriteString("fn")
	sp, hasSplat := s.Splatted()
	if !hasSplat {
		sp = -1
	}
	p.printFnSigParts(s.Inputs(), s.cvariadic, sp, s.Output())
}

func (p *printer) printFnSigParts(inputs []*Ty, cvariadic bool, splat int, output *Ty) {
	p.WriteString("(")
	for i, t := range inputs {
		if i > 0 {
			p.WriteString(", ")
		}
		if i == splat {
			p.WriteString("#[rustc_splat] ")
		}
		p.printType(t)
	}
	if cvariadic {
		if len(inputs) > 0 {
			p.WriteString(", ")
		}
		p.WriteString("...")
	}
	p.WriteString(")")
	if !output.IsUnit() {
		p.WriteString(" -> ")
		p.printType(output)
	}
}

func (p *printer) printPattern(pat *Pattern) {
	switch pat.kind {
	case PatNotNull:
		p.WriteString("!null")
	case PatOr:
		p.WriteString("(")
		for i, q := range pat.Or() {
			if i > 0 {
				p.WriteString(" | ")
			}
			p.printPattern(q)
		}
		p.WriteString(")")
	case PatRange:
		p.printConst(pat.start, false)
		if s, ok := pat.end.TryToScalar(); ok {
			bits := uint(s.size) * 8
			var max base.Uint128
			hasMax := true
			switch pat.end.ty.kind {
			case Int:
				max = base.Uint128{}.Not().Shr(129 - bits)
			case Uint:
				max = base.Uint128{}.Not().Shr(128 - bits)
			case Char:
				max = base.U128From64(unicode.MaxRune)
			default:
				hasMax = false
			}
			if hasMax && s.data == max {
				p.WriteString("..")
				return
			}
		}
		p.WriteString("..=")
		p.printConst(pat.end, false)
	}
}

// ---- paths ----

// mayHaveGenerics reports whether generics_of is defined for kind.
func mayHaveGenerics(k base.DefKind) bool {
	switch k {
	case base.DefStruct, base.DefUnion, base.DefEnum, base.DefVariant, base.DefTrait, base.DefTyAlias,
		base.DefTraitAlias, base.DefAssocTy, base.DefFn, base.DefConst, base.DefStatic, base.DefCtor,
		base.DefAssocFn, base.DefAssocConst, base.DefAnonConst, base.DefInlineConst, base.DefOpaqueTy,
		base.DefImpl, base.DefClosure, base.DefSyntheticCoroutineBody, base.DefForeignTy:
		return true
	}
	return false
}

// fullLts returns the number of erased (early-bound) lifetime arguments
// that rustc's full argument list of def holds, including its parents'.
// rustc prints each as `'_`; they also make an argument list non-empty,
// which disables path trimming for that segment.
func (p *printer) fullLts(def base.DefId) int {
	if p.env == nil || !mayHaveGenerics(p.env.DefKind(def)) {
		return 0
	}
	n := 0
	for g := p.env.GenericsOf(def); ; g = p.env.GenericsOf(g.Parent) {
		n += g.OwnLifetimes
		if !g.Parent.IsValid() {
			return n
		}
	}
}

// printDefPath prints the path of def applied to args, which carry lts
// erased lifetime arguments (rustc print_def_path).
func (p *printer) printDefPath(def base.DefId, args GenericArgs, lts int) {
	if p.env == nil {
		p.WriteString(def.String())
		if !args.IsEmpty() {
			if p.inValue {
				p.WriteString("::")
			}
			p.genericDelims(func() { p.commaSepArgs(args.Slice()) })
		}
		return
	}
	if !p.typeName {
		if args.IsEmpty() && lts == 0 {
			if p.tryPrintTrimmedDefPath(def) || p.tryPrintVisibleDefPath(def) {
				return
			}
		}
		key := p.env.DefKey(def)
		if key.Data.Data.Kind == DPImpl && def.Krate == p.local() && p.style.ForcedImplFilenameLine {
			p.printDefPath(base.DefId{Krate: def.Krate, Index: key.Parent}, GenericArgs{}, 0)
			if !p.emptyPath {
				p.WriteString("::")
			}
			p.WriteString("<impl at " + p.env.SpanString(p.env.DefSpan(def)) + ">")
			p.emptyPath = false
			return
		}
	}
	p.defaultPrintDefPath(def, args, lts)
}

// defaultPrintDefPath is rustc's Printer::default_print_def_path.
func (p *printer) defaultPrintDefPath(def base.DefId, args GenericArgs, lts int) {
	key := p.env.DefKey(def)
	switch key.Data.Data.Kind {
	case DPCrateRoot:
		p.printCrateName(def.Krate)
		return
	case DPImpl:
		p.printImplPath(def, args)
		return
	}
	parent := base.DefId{Krate: def.Krate, Index: key.Parent}
	parentArgs := args
	parentLts := 0
	traitQualifyParent := false
	if !args.IsEmpty() || lts > 0 {
		g := p.env.GenericsOf(def)
		n := min(g.ParentCount, args.Len())
		parentArgs = args.Prefix(n)
		if g.Parent.IsValid() {
			parentLts = min(lts, p.fullLts(g.Parent))
		}
		switch key.Data.Data.Kind {
		case DPClosure:
			ck := p.env.CoroutineKind(def)
			if ck.Tag == DesugaredCoroutine && ck.Source == SourceClosure && args.Len() > n {
				p.printCoroutineWithKind(def, parentArgs, parentLts, args.At(n).ExpectTy())
				return
			}
		case DPSyntheticCoroutineBody, DPAnonConst:
		default:
			// rustc compares full counts (lifetimes included): the recursive
			// call below passes only the parent's arguments, which are then
			// fewer than def's own full count, ending the recursion.
			if !(g.IsOwnEmpty() && g.OwnLifetimes == 0) && args.Len()+lts >= g.Count()+p.fullLts(def) {
				own := p.ownArgsNoDefaults(g, args)
				p.printDefPath(def, parentArgs, parentLts)
				if g.OwnLifetimes+len(own) > 0 {
					if p.inValue && !p.typeName {
						p.WriteString("::")
					}
					p.genericDelims(func() { p.printOwnArgs(g.OwnLifetimes, own) })
				}
				return
			}
		}
		traitQualifyParent = g.HasSelf && g.Parent == parent && parentArgs.Len() == g.ParentCount &&
			p.env.GenericsOf(parent).ParentCount == 0
	}
	if traitQualifyParent {
		tr := TraitRef{Def: parent, Args: parentArgs}
		p.printPathWithQualified(tr.SelfTy(), tr.SelfTy(), &tr)
	} else {
		p.printDefPath(parent, parentArgs, parentLts)
	}
	p.printPathSimpleSuffix(key.Data)
}

func (p *printer) printCrateName(c base.CrateNum) {
	if p.typeName {
		p.WriteString(p.env.CrateName(c))
		return
	}
	if c == p.local() {
		p.emptyPath = true
		return
	}
	p.WriteString(p.env.CrateName(c))
	p.emptyPath = false
}

// tryPrintTrimmedDefPath prints the trimmed name of def if the style trims
// paths and def has one (rustc try_print_trimmed_def_path).
func (p *printer) tryPrintTrimmedDefPath(def base.DefId) bool {
	if !p.style.Trimmed {
		return false
	}
	name, ok := p.env.TrimmedDefPath(p.local(), def)
	if !ok {
		return false
	}
	if isRawGuess(name) {
		p.WriteString("r#")
	}
	p.WriteString(name)
	p.emptyPath = false
	return true
}

// tryPrintVisibleDefPath prints the public path of an upstream definition
// through re-exports (rustc try_print_visible_def_path).
func (p *printer) tryPrintVisibleDefPath(def base.DefId) bool {
	if p.style.NoVisiblePaths {
		return false
	}
	return p.tryPrintVisibleDefPathRecur(def, nil)
}

func (p *printer) tryPrintVisibleDefPathRecur(def base.DefId, callers []base.DefId) bool {
	local := p.local()
	key := p.env.DefKey(def)
	if key.Data.Data.Kind == DPCrateRoot {
		// Every crate is named by its crate name (rustc prints the
		// `extern crate` item only for non-injected `extern crate`s with
		// a span; gorustc treats all dependencies as extern-prelude
		// crates).
		p.printCrateName(def.Krate)
		return true
	}
	if def.Krate == local {
		return false
	}
	if key.Data.Data.Kind == DPCtor {
		key = p.env.DefKey(base.DefId{Krate: def.Krate, Index: key.Parent})
	}
	vp, ok := p.env.VisibleParent(local, def)
	if !ok {
		return false
	}
	actual, hasActual := p.env.DefKey(def), true
	actualParent := base.DefId{Krate: def.Krate, Index: actual.Parent}
	if actual.Parent == base.InvalidDefIndex {
		hasActual = false
	}
	data := key.Data.Data
	switch {
	case data.Kind == DPTypeNs && (!hasActual || vp.Parent != actualParent):
		if vp.Name == "" {
			return false
		}
		data.Name = vp.Name
	case data.Kind == DPCrateRoot:
		data = DefPathData{Kind: DPTypeNs, Name: p.env.CrateName(def.Krate)}
	}
	if slices.Contains(callers, vp.Parent) {
		return false
	}
	if !p.tryPrintVisibleDefPathRecur(vp.Parent, append(callers, vp.Parent)) {
		return false
	}
	p.printPathSimpleSuffix(DisambiguatedDefPathData{Data: data})
	return true
}

// printPathSimpleSuffix appends the last path segment (rustc
// print_path_with_simple of FmtPrinter / TypeNamePrinter).
func (p *printer) printPathSimpleSuffix(d DisambiguatedDefPathData) {
	if p.typeName {
		p.WriteString("::")
		p.WriteString(d.Data.String())
		return
	}
	if d.Data.Kind == DPForeignMod || d.Data.Kind == DPCtor {
		return
	}
	if !p.emptyPath {
		p.WriteString("::")
	}
	if d.Data.IsNamed() && isRawGuess(d.Data.Name) {
		p.WriteString("r#")
	}
	p.WriteString(d.AsSym(false))
	p.emptyPath = false
}

// isRawGuess reports whether a name must be printed as a raw identifier
// (rustc Ident::is_raw_guess: a reserved word other than the path-segment
// keywords).
func isRawGuess(name string) bool {
	switch name {
	case "_", "crate", "self", "Self", "super", "{{root}}", "$crate":
		return false
	case "as", "break", "const", "continue", "else", "enum", "extern", "false", "fn", "for",
		"if", "impl", "in", "let", "loop", "match", "mod", "move", "mut", "pub", "ref", "return",
		"static", "struct", "trait", "true", "type", "unsafe", "use", "where", "while",
		"abstract", "become", "box", "do", "final", "macro", "override", "priv", "typeof",
		"unsized", "virtual", "yield", "async", "await", "dyn", "try", "gen":
		return true
	}
	return false
}

func (p *printer) printCoroutineWithKind(def base.DefId, parentArgs GenericArgs, parentLts int, kind *Ty) {
	if !p.typeName {
		p.printDefPath(def, parentArgs, parentLts)
		if p.inValue {
			p.WriteString("::")
		}
		p.genericDelims(func() { p.printType(kind) })
		return
	}
	p.printDefPath(def, parentArgs, parentLts)
	ct := p.env.TypeOf(def)
	if ct.kind != Coroutine {
		return
	}
	defaultKind := ct.CoroutineArgs().KindTy()
	if kind == defaultKind {
		return
	}
	k, ok := kind.ToOptClosureKind()
	if !ok || k == ClosureFn {
		return
	}
	if k == ClosureFnMut {
		p.WriteString("::{{call_mut}}")
	} else {
		p.WriteString("::{{call_once}}")
	}
}

func (p *printer) printImplPath(impl base.DefId, args GenericArgs) {
	selfTy := p.env.TypeOf(impl)
	tr, hasTrait := p.env.ImplTraitRef(impl)
	g := p.env.GenericsOf(impl)
	instantiate := g.Count() <= args.Len()
	// rustc prints the impl header unerased. An impl without lifetime
	// parameters (elided header lifetimes are parameters too) has only
	// 'static regions, so they print exactly: `<(dyn Any + 'static)>`.
	// With lifetime parameters their names and positions are unknown here
	// and regions print erased.
	if g.OwnLifetimes == 0 && !p.typeName {
		was, wasArgs, wasHas := p.staticRegions, p.implArgs, p.hasImplArgs
		p.staticRegions, p.implArgs, p.hasImplArgs = true, args, instantiate
		defer func() { p.staticRegions, p.implArgs, p.hasImplArgs = was, wasArgs, wasHas }()
		p.printImplPathOf(impl, selfTy, tr, hasTrait, instantiate, args)
		return
	}
	if instantiate {
		selfTy = Instantiate(selfTy, args)
		if hasTrait {
			tr = Instantiate(tr, args)
		}
	}
	p.printImplPathOf(impl, selfTy, tr, hasTrait, false, args)
}

// printImplPathOf prints the path of impl with header selfTy/tr; when
// lazy, the header is uninstantiated and its parameters print as
// p.implArgs (selfTy is instantiated with args only to locate the impl).
func (p *printer) printImplPathOf(impl base.DefId, selfTy *Ty, tr TraitRef, hasTrait, lazy bool, args GenericArgs) {
	located := selfTy
	locatedTr := tr
	if lazy {
		located = Instantiate(selfTy, args)
		if hasTrait {
			locatedTr = Instantiate(tr, args)
		}
	}
	key := p.env.DefKey(impl)
	parent := base.DefId{Krate: impl.Krate, Index: key.Parent}
	inSelfMod := false
	if d, ok := CharacteristicDefId(located); ok {
		inSelfMod = p.env.Parent(d) == parent
	}
	inTraitMod := hasTrait && p.env.Parent(locatedTr.Def) == parent
	var trp *TraitRef
	if hasTrait {
		trp = &tr
	}
	if !inSelfMod && !inTraitMod {
		p.printDefPath(parent, GenericArgs{}, 0)
		if p.typeName || !p.emptyPath {
			p.WriteString("::")
		}
		p.genericDelims(func() {
			p.WriteString("impl ")
			if trp != nil {
				p.printDefPath(trp.Def, trp.Args, p.fullLts(trp.Def))
				p.WriteString(" for ")
			}
			p.printType(selfTy)
		})
		p.emptyPath = false
		return
	}
	p.printPathWithQualified(selfTy, located, trp)
}

// printPathWithQualified is rustc path_qualified; kindTy is selfTy as
// instantiated (it differs while an impl header prints lazily).
func (p *printer) printPathWithQualified(selfTy, kindTy *Ty, tr *TraitRef) {
	defer func() { p.emptyPath = false }()
	if tr == nil {
		switch kindTy.kind {
		case Adt, Foreign, Bool, Char, Str, Int, Uint, Float:
			p.printType(selfTy)
			return
		}
	}
	p.genericDelims(func() {
		p.printType(selfTy)
		if tr != nil {
			p.WriteString(" as ")
			p.printDefPath(tr.Def, tr.Args, p.fullLts(tr.Def))
		}
	})
}

// CharacteristicDefId returns a def characterizing t, used to decide
// whether an impl lives in the same module as its self type (rustc
// characteristic_def_id_of_type).
func CharacteristicDefId(t *Ty) (base.DefId, bool) {
	return characteristicDefId(t, map[*Ty]bool{})
}

func characteristicDefId(t *Ty, visited map[*Ty]bool) (base.DefId, bool) {
	switch t.kind {
	case Adt:
		return t.def, true
	case Dynamic:
		return t.Preds().PrincipalDefId()
	case Pat, Array, Slice, RawPtr, Ref:
		return characteristicDefId(t.elem, visited)
	case Tuple:
		for _, f := range t.TupleFields().Slice() {
			if !visited[f] {
				visited[f] = true
				if d, ok := characteristicDefId(f, visited); ok {
					return d, true
				}
			}
		}
		return base.NoDef, false
	case FnDef, Closure, CoroutineClosure, Coroutine, CoroutineWitness, Foreign:
		return t.def, true
	}
	return base.NoDef, false
}

// ---- trait objects ----

func (p *printer) printDynExistential(preds ExistentialPredicates) {
	first := true
	if principal, ok := preds.Principal(); ok {
		p.printDynPrincipal(principal, preds)
		first = false
	}
	autos := preds.AutoTraits()
	if len(autos) > 0 {
		// Sorted by their untrimmed path, printed in the current style.
		type named struct {
			def base.DefId
			key string
		}
		ns := make([]named, len(autos))
		for i, d := range autos {
			q := printer{env: p.env}
			q.printDefPath(d, GenericArgs{}, 0)
			ns[i] = named{d, q.String()}
		}
		slices.SortStableFunc(ns, func(a, b named) int { return strings.Compare(a.key, b.key) })
		for _, n := range ns {
			if !first {
				p.WriteString(" + ")
			}
			first = false
			p.printDefPath(n.def, GenericArgs{}, 0)
		}
	}
}

func (p *printer) printDynPrincipal(principal ExistentialTraitRef, preds ExistentialPredicates) {
	p.printDefPath(principal.Def, GenericArgs{}, 0)
	projs := preds.ProjectionBounds()
	if p.env == nil {
		if !principal.Args.IsEmpty() || len(projs) > 0 {
			p.genericDelims(func() {
				p.commaSepArgs(principal.Args.Slice())
				for i, pr := range projs {
					if i > 0 || !principal.Args.IsEmpty() {
						p.WriteString(", ")
					}
					p.WriteString(pr.Def.String() + " = ")
					p.printArg(GenericArg(pr.Term))
				}
			})
		}
		return
	}
	if _, isFn := p.env.FnTraitKind(principal.Def); isFn && principal.Args.Len() > 0 {
		if a := principal.Args.At(0); a.ty != nil && a.ty.kind == Tuple && len(projs) == 1 {
			ret := projs[0].Term.Ty()
			if ret == nil {
				base.Bugf("ty: print: Fn trait object return type is a const")
			}
			p.printFnSigParts(a.ty.TupleFields().Slice(), false, -1, ret)
			return
		}
	}
	withSelf := principal.WithSelfTy(Types.TraitObjectDummySelf)
	g := p.env.GenericsOf(withSelf.Def)
	args := p.ownArgsNoDefaults(g, withSelf.Args)

	super := elaborateSuperProjections(p.env, withSelf)
	var shown []ExistentialProjection
	for _, pr := range projs {
		implied := false
		for _, sp := range super {
			if ProjectionErasingSelf(sp) == pr {
				implied = true
				break
			}
		}
		if !implied {
			shown = append(shown, pr)
		}
	}
	slices.SortStableFunc(shown, func(a, b ExistentialProjection) int {
		return strings.Compare(p.itemName(a.Def), p.itemName(b.Def))
	})
	if g.OwnLifetimes+len(args) == 0 && len(shown) == 0 {
		return
	}
	p.genericDelims(func() {
		any := p.printOwnArgs(g.OwnLifetimes, args)
		for _, pr := range shown {
			if any {
				p.WriteString(", ")
			}
			any = true
			p.printExistentialProjection(pr)
		}
	})
}

func (p *printer) itemName(def base.DefId) string {
	return p.env.DefKey(def).Data.Data.Name
}

func (p *printer) printExistentialProjection(pr ExistentialProjection) {
	p.WriteString(p.itemName(pr.Def))
	g := p.env.GenericsOf(pr.Def)
	if own := pr.Args.Slice()[g.ParentCount-1:]; len(own)+g.OwnLifetimes > 0 {
		p.genericDelims(func() { p.printOwnArgs(g.OwnLifetimes, own) })
	}
	p.WriteString(" = ")
	p.printArg(GenericArg(pr.Term))
}

// elaborateSuperProjections returns the projection predicates implied by
// the supertraits of tr, following only `Self:` bounds transitively (rustc
// elaborate(..).filter_only_self() restricted to projections).
func elaborateSuperProjections(env PrintEnv, tr TraitRef) []ProjectionPredicate {
	var out []ProjectionPredicate
	seen := map[*Predicate]bool{}
	stack := []TraitRef{tr}
	for len(stack) > 0 {
		cur := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		for _, sp := range env.ExplicitSuperPredicatesOf(cur.Def) {
			pr := Instantiate(sp.Pred, cur.Args)
			if seen[pr] {
				continue
			}
			seen[pr] = true
			switch pr.kind {
			case PredTrait:
				t := pr.Trait()
				if t.Polarity == Positive {
					stack = append(stack, t.TraitRef)
				}
			case PredProjection:
				out = append(out, pr.Projection())
			}
		}
	}
	return out
}

// ---- predicates ----

func (p *printer) printPredicate(pr *Predicate) {
	switch pr.kind {
	case PredTrait:
		t := pr.Trait()
		p.printType(t.SelfTy())
		p.WriteString(": ")
		if t.Polarity == Negative {
			p.WriteString("!")
		}
		p.printTraitSugared(t.TraitRef)
	case PredProjection:
		pp := pr.Projection()
		if pp.Alias.Kind == ProjectionTy && p.env != nil && p.isImplTraitInTrait(pp.Alias.Def) {
			p.printOpaqueImplType(pp.Alias.Def, pp.Alias.Args)
		} else if pp.Alias.Kind == InherentTy && p.env != nil {
			p.printInherentProjection(pp.Alias.Def, pp.Alias.Args)
		} else {
			p.printDefPath(pp.Alias.Def, pp.Alias.Args, p.fullLts(pp.Alias.Def))
		}
		p.WriteString(" == ")
		p.printArg(GenericArg(pp.Term))
	case PredConstArgHasType:
		c, t := pr.ConstArgHasType()
		p.WriteString("the constant `")
		p.printConst(c, false)
		p.WriteString("` has type `")
		p.printType(t)
		p.WriteString("`")
	case PredWellFormed:
		p.printArg(GenericArg(pr.term))
		p.WriteString(" well-formed")
	case PredConstEvaluatable:
		p.WriteString("the constant `")
		p.printConst(pr.ct, false)
		p.WriteString("` can be evaluated")
	case PredDynCompatible:
		p.WriteString("the trait `")
		p.printDefPath(pr.def, GenericArgs{}, 0)
		p.WriteString("` is dyn-compatible")
	case PredSubtype:
		p.printType(pr.ty)
		p.WriteString(" <: ")
		p.printType(pr.ty2)
	case PredCoerce:
		p.printType(pr.ty)
		p.WriteString(" -> ")
		p.printType(pr.ty2)
	case PredConstEquate:
		p.WriteString("the constant `")
		p.printConst(pr.ct, false)
		p.WriteString("` equals `")
		p.printConst(pr.ct2, false)
		p.WriteString("`")
	case PredAmbiguous:
		p.WriteString("ambiguous")
	}
}

func (p *printer) printTraitSugared(t TraitRef) {
	if p.env != nil && p.env.TraitDef(t.Def).ParenSugar && t.Args.Len() > 1 {
		if a := t.Args.At(1); a.ty != nil && a.ty.kind == Tuple {
			p.WriteString(p.itemName(t.Def))
			p.WriteString("(")
			p.commaSepTys(a.ty.TupleFields().Slice())
			p.WriteString(")")
			return
		}
	}
	p.printDefPath(t.Def, t.Args, p.fullLts(t.Def))
}

// ---- consts ----

func (p *printer) printConst(c *Const, printTy bool) {
	switch c.kind {
	case ConstUnevaluated:
		if p.env == nil {
			p.printValuePath(c.def, c.args)
			return
		}
		key := p.env.DefKey(c.def)
		if key.Data.Data.Kind == DPAnonConst {
			// Local anonymous constants print as their source text;
			// others by crate name and verbose def path, never through
			// print_def_path (which could recurse through an impl whose
			// self type mentions the constant).
			if c.def.Krate == p.local() {
				if s, ok := p.env.SpanSnippet(p.env.DefSpan(c.def)); ok {
					p.WriteString(s)
					return
				}
			}
			p.WriteString(p.env.CrateName(c.def.Krate))
			p.WriteString(defPathOf(p.env, c.def).StringNoCrateVerbose())
			return
		}
		p.printValuePath(c.def, c.args)
	case ConstInfer:
		p.WriteString("_")
	case ConstParam:
		if !p.printImplArg(c.ParamConst().Index) {
			p.WriteString(c.name)
		}
	case ConstValue:
		p.printValTree(c.ty, c.val, printTy)
	case ConstError:
		p.WriteString("{const error}")
	}
}

// defPathOf builds the def path of def from DefKeys.
func defPathOf(env PrintEnv, def base.DefId) DefPath {
	var data []DisambiguatedDefPathData
	for {
		k := env.DefKey(def)
		if k.Data.Data.Kind == DPCrateRoot {
			break
		}
		data = append(data, k.Data)
		def = base.DefId{Krate: def.Krate, Index: k.Parent}
	}
	slices.Reverse(data)
	return DefPath{Krate: def.Krate, Data: data}
}

func rawBytes(v ValTree) ([]byte, bool) {
	if !v.isBranch {
		return nil, false
	}
	out := make([]byte, 0, len(v.Branch()))
	for _, c := range v.Branch() {
		s, ok := c.TryToScalar()
		if !ok || s.size != 1 {
			return nil, false
		}
		out = append(out, byte(s.data.Lo))
	}
	return out, true
}

func (p *printer) printValTree(t *Ty, v ValTree, printTy bool) {
	if v.isBranch {
		switch t.kind {
		case Ref:
			inner := t.elem
			switch {
			case inner.kind == Slice && inner.elem == Types.U8:
				b, ok := rawBytes(v)
				if !ok {
					base.Bugf("ty: print: cannot convert valtree to bytes for %v", t)
				}
				p.printByteStr(b)
				return
			case inner.kind == Str:
				b, ok := rawBytes(v)
				if !ok {
					base.Bugf("ty: print: cannot convert valtree to bytes for %v", t)
				}
				p.WriteString(rustDebugStr(string(b)))
				return
			}
			p.WriteString("&")
			p.printValTree(inner, v, printTy)
			return
		case Array:
			if t.elem == Types.U8 {
				if b, ok := rawBytes(v); ok {
					p.WriteString("*")
					p.printByteStr(b)
					return
				}
			}
			p.WriteString("[")
			p.commaSepConsts(v.Branch())
			p.WriteString("]")
			return
		case Tuple:
			fs := v.Branch()
			p.WriteString("(")
			p.commaSepConsts(fs)
			if len(fs) == 1 {
				p.WriteString(",")
			}
			p.WriteString(")")
			return
		case Adt:
			p.printAdtConst(t, v)
			return
		case FnDef:
			p.printValuePath(t.def, t.args)
			return
		}
	} else {
		if t.kind == Ref {
			p.WriteString("&")
			p.printScalarInt(v.leaf, t.elem, printTy)
			return
		}
		p.printScalarInt(v.leaf, t, printTy)
		return
	}
	if v.IsZST() {
		p.WriteString("<ZST>")
	} else {
		p.WriteString(fmt.Sprintf("ValTree(%v)", v.Branch()))
	}
	if printTy {
		p.WriteString(": ")
		p.printType(t)
	}
}

func (p *printer) commaSepConsts(cs []*Const) {
	for i, c := range cs {
		if i > 0 {
			p.WriteString(", ")
		}
		p.printConst(c, false)
	}
}

func (p *printer) printAdtConst(t *Ty, v ValTree) {
	a := t.AdtDef()
	if len(a.Variants) == 0 {
		p.WriteString("{unreachable(): ")
		p.printType(t)
		p.WriteString("}")
		return
	}
	fields := v.Branch()
	vi := 0
	if a.IsEnum() {
		s, ok := fields[0].TryToScalar()
		if !ok {
			base.Bugf("ty: print: enum valtree without variant index")
		}
		vi = int(s.data.Lo)
		fields = fields[1:]
	}
	vd := &a.Variants[vi]
	p.printValuePath(vd.Def, t.args)
	switch {
	case vd.HasCtor && vd.CtorKind == base.CtorConst:
	case vd.HasCtor && vd.CtorKind == base.CtorFn:
		p.WriteString("(")
		p.commaSepConsts(fields)
		p.WriteString(")")
	default:
		p.WriteString(" { ")
		for i, f := range fields {
			if i > 0 {
				p.WriteString(", ")
			}
			p.WriteString(vd.Fields[i].Name)
			p.WriteString(": ")
			p.printConst(f, false)
		}
		p.WriteString(" }")
	}
}

func (p *printer) printByteStr(b []byte) {
	p.WriteString(`b"`)
	for _, c := range b {
		switch c {
		case '\t':
			p.WriteString(`\t`)
		case '\r':
			p.WriteString(`\r`)
		case '\n':
			p.WriteString(`\n`)
		case '\\':
			p.WriteString(`\\`)
		case '\'':
			p.WriteString(`\'`)
		case '"':
			p.WriteString(`\"`)
		default:
			if c >= 0x20 && c < 0x7f {
				p.WriteByte(c)
			} else {
				p.WriteString(fmt.Sprintf(`\x%02x`, c))
			}
		}
	}
	p.WriteString(`"`)
}

func (p *printer) printScalarInt(s ScalarInt, t *Ty, printTy bool) {
	switch t.kind {
	case Bool:
		if s == ScalarIntFromBool(false) {
			p.WriteString("false")
			return
		}
		if s == ScalarIntFromBool(true) {
			p.WriteString("true")
			return
		}
	case Float:
		p.WriteString(formatFloat(s, FloatTy(t.sub)))
		return
	case Int, Uint:
		p.WriteString(formatConstInt(s, t.kind == Int, t.IsPtrSizedIntegral(), printTy))
		return
	case Char:
		if r := rune(s.data.Lo); s.data.Hi == 0 && s.data.Lo <= unicode.MaxRune && utf8.ValidRune(r) {
			p.WriteString(rustDebugChar(r))
			return
		}
	case Ref, RawPtr, FnPtr:
		p.WriteString("{0x" + s.data.Big().Text(16) + " as ")
		p.printType(t)
		p.WriteString("}")
		return
	case Pat:
		p.printScalarInt(s, t.elem, printTy)
		p.WriteString(" is ")
		p.printPattern(t.ext.(*Pattern))
		return
	}
	body := "transmute(())"
	if s.size != 0 {
		body = "transmute(0x" + s.data.Big().Text(16) + ")"
	}
	if printTy {
		p.WriteString("{" + body + ": ")
		p.printType(t)
		p.WriteString("}")
	} else {
		p.WriteString(body)
	}
}

// formatConstInt formats an integer like rustc's ConstInt Debug (with type
// suffix when alt).
func formatConstInt(s ScalarInt, signed, ptrSized, alt bool) string {
	size := uint(s.size)
	raw := s.data
	name := func(prefix string) string {
		if ptrSized {
			return prefix + "size"
		}
		return prefix + strconv.Itoa(int(size*8))
	}
	if signed {
		bits := size * 8
		min := base.U128From64(1).Shl(bits - 1)
		max := min.Sub(base.U128From64(1))
		switch {
		case raw == min:
			return name("i") + "::MIN"
		case raw == max:
			return name("i") + "::MAX"
		}
		out := raw.SignExtend(bits).BigSigned().String()
		if alt {
			out += "_" + name("i")
		}
		return out
	}
	max := base.Uint128{}.Not().Truncate(size * 8)
	if raw == max {
		return name("u") + "::MAX"
	}
	out := raw.String()
	if alt {
		out += "_" + name("u")
	}
	return out
}

func formatFloat(s ScalarInt, ft FloatTy) string {
	var v string
	finite := true
	switch ft {
	case F32:
		f := float64(fromBits32(uint32(s.data.Lo)))
		v = strconv.FormatFloat(f, 'g', -1, 32)
		finite = !isInfNaN(f)
	case F64:
		f := fromBits64(s.data.Lo)
		v = strconv.FormatFloat(f, 'g', -1, 64)
		finite = !isInfNaN(f)
	default:
		return "transmute(0x" + s.data.Big().Text(16) + ")"
	}
	switch v {
	case "+Inf":
		v = "inf"
	case "-Inf":
		v = "-inf"
	case "NaN":
		v = "NaN"
	}
	suffix := ft.Name()
	if !finite {
		return v + "_" + suffix
	}
	return v + suffix
}

// rustDebugChar formats r as Rust's `{:?}` of a char.
func rustDebugChar(r rune) string {
	var b strings.Builder
	b.WriteByte('\'')
	writeEscaped(&b, r, true)
	b.WriteByte('\'')
	return b.String()
}

// rustDebugStr formats s as Rust's `{:?}` of a str.
func rustDebugStr(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		writeEscaped(&b, r, false)
	}
	b.WriteByte('"')
	return b.String()
}

// writeEscaped follows char::escape_debug_ext: `\0 \t \r \n \\`, the quote
// of the literal kind, grapheme extenders and non-printable characters as
// `\u{..}`.
func writeEscaped(b *strings.Builder, r rune, inChar bool) {
	switch r {
	case 0:
		b.WriteString(`\0`)
	case '\t':
		b.WriteString(`\t`)
	case '\r':
		b.WriteString(`\r`)
	case '\n':
		b.WriteString(`\n`)
	case '\\':
		b.WriteString(`\\`)
	case '\'':
		if inChar {
			b.WriteString(`\'`)
		} else {
			b.WriteByte('\'')
		}
	case '"':
		if inChar {
			b.WriteByte('"')
		} else {
			b.WriteString(`\"`)
		}
	default:
		if unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Me, r) || !unicode.IsPrint(r) && r != ' ' {
			b.WriteString(`\u{` + strconv.FormatInt(int64(r), 16) + `}`)
		} else {
			b.WriteRune(r)
		}
	}
}

func fromBits32(b uint32) float32 { return math.Float32frombits(b) }
func fromBits64(b uint64) float64 { return math.Float64frombits(b) }
func isInfNaN(f float64) bool     { return math.IsInf(f, 0) || math.IsNaN(f) }
