package hir

import (
	"fmt"
	"sync"

	"cmd/compile/internal/rust/base"
)

// MacroKinds is the set of ways a macro can be invoked (rustc's MacroKinds
// bitflags): a macro_rules macro is BANG, an `attr`/`derive` proc macro is
// ATTR/DERIVE, and a decl macro can be several.
type MacroKinds uint8

const (
	MacroKindsBang   MacroKinds = 1 << 0
	MacroKindsAttr   MacroKinds = 1 << 1
	MacroKindsDerive MacroKinds = 1 << 2
)

// MacroKindsOf converts a single macro kind to a set.
func MacroKindsOf(k base.MacroKind) MacroKinds {
	switch k {
	case base.MacroBang:
		return MacroKindsBang
	case base.MacroAttr:
		return MacroKindsAttr
	}
	return MacroKindsDerive
}

// Has reports whether every kind in o is in k.
func (k MacroKinds) Has(o MacroKinds) bool { return k&o == o }

// DefKind is rustc_hir::def::DefKind: the definition kind tag
// ([base.DefKind]) plus the payload rustc keeps in some variants. It is
// comparable with ==.
type DefKind struct {
	Tag base.DefKind
	// CtorOf and CtorKind are set for base.DefCtor.
	CtorOf   base.CtorOf
	CtorKind base.CtorKind
	// Safety, Mutability and Nested are set for base.DefStatic.
	Safety     Safety
	Mutability Mutability
	Nested     bool
	// MacroKinds is set for base.DefMacro.
	MacroKinds MacroKinds
	// OfTrait is set for base.DefImpl.
	OfTrait bool
}

// Kind returns a payload-free DefKind for tag. Use the dedicated
// constructors for Ctor, Static, Macro and Impl.
func Kind(tag base.DefKind) DefKind { return DefKind{Tag: tag} }

// CtorDefKind returns DefKind::Ctor(of, kind).
func CtorDefKind(of base.CtorOf, kind base.CtorKind) DefKind {
	return DefKind{Tag: base.DefCtor, CtorOf: of, CtorKind: kind}
}

// StaticDefKind returns DefKind::Static{safety, mutability, nested}.
func StaticDefKind(safety Safety, mutbl Mutability, nested bool) DefKind {
	return DefKind{Tag: base.DefStatic, Safety: safety, Mutability: mutbl, Nested: nested}
}

// MacroDefKind returns DefKind::Macro(kinds).
func MacroDefKind(kinds MacroKinds) DefKind {
	return DefKind{Tag: base.DefMacro, MacroKinds: kinds}
}

// ImplDefKind returns DefKind::Impl{of_trait}.
func ImplDefKind(ofTrait bool) DefKind { return DefKind{Tag: base.DefImpl, OfTrait: ofTrait} }

// Ns returns the namespace definitions of this kind live in.
func (k DefKind) Ns() (base.Namespace, bool) { return k.Tag.Namespace() }

// IsAssoc reports whether k is an associated item kind.
func (k DefKind) IsAssoc() bool {
	switch k.Tag {
	case base.DefAssocConst, base.DefAssocFn, base.DefAssocTy:
		return true
	}
	return false
}

// IsModuleLike reports whether k is a module in the name-resolution sense.
func (k DefKind) IsModuleLike() bool {
	switch k.Tag {
	case base.DefMod, base.DefEnum, base.DefTrait:
		return true
	}
	return false
}

// IsAdt reports whether k is a struct, union or enum.
func (k DefKind) IsAdt() bool {
	switch k.Tag {
	case base.DefStruct, base.DefUnion, base.DefEnum:
		return true
	}
	return false
}

// IsFnLike reports whether k has a fn-like body.
func (k DefKind) IsFnLike() bool {
	switch k.Tag {
	case base.DefFn, base.DefAssocFn, base.DefClosure, base.DefSyntheticCoroutineBody:
		return true
	}
	return false
}

// HasGenerics reports whether the generics_of query applies to k.
func (k DefKind) HasGenerics() bool {
	switch k.Tag {
	case base.DefConstParam, base.DefExternCrate, base.DefForeignMod, base.DefGlobalAsm,
		base.DefLifetimeParam, base.DefMacro, base.DefMod, base.DefTyParam, base.DefUse:
		return false
	}
	return true
}

// HasCodegenAttrs reports whether codegen attributes apply to k.
func (k DefKind) HasCodegenAttrs() bool {
	switch k.Tag {
	case base.DefFn, base.DefAssocFn, base.DefCtor, base.DefClosure, base.DefStatic,
		base.DefSyntheticCoroutineBody:
		return true
	}
	return false
}

func (k DefKind) String() string {
	switch k.Tag {
	case base.DefCtor:
		of, kind := "Struct", "Fn"
		if k.CtorOf == base.CtorOfVariant {
			of = "Variant"
		}
		if k.CtorKind == base.CtorConst {
			kind = "Const"
		}
		return "Ctor(" + of + "," + kind + ")"
	case base.DefStatic:
		s := "Static"
		if k.Mutability == Mut {
			s += "(mut)"
		}
		return s
	case base.DefImpl:
		if k.OfTrait {
			return "Impl(trait)"
		}
		return "Impl"
	}
	return k.Tag.String()
}

// NonMacroAttrKind classifies attributes that are not macros.
type NonMacroAttrKind uint8

const (
	// NonMacroAttrBuiltin is a single-segment language attribute
	// (`#[inline]`); its name is Res.NameStr().
	NonMacroAttrBuiltin NonMacroAttrKind = iota
	// NonMacroAttrTool is a tool attribute (`#[rustfmt::skip]`).
	NonMacroAttrTool
	// NonMacroAttrDeriveHelper is a derive helper attribute.
	NonMacroAttrDeriveHelper
	// NonMacroAttrDeriveHelperCompat is a derive helper used before its
	// derive was expanded.
	NonMacroAttrDeriveHelperCompat
)

// ResKind is the variant of a [Res].
type ResKind uint8

const (
	// ResNone is the absence of a resolution (Option::None in rustc's
	// PerNS<Option<Res>>). It never appears in a resolved HIR path.
	ResNone ResKind = iota
	// ResDef is Res::Def(DefKind, DefId).
	ResDef
	// ResPrimTy is a primitive type (`i32`, `str`).
	ResPrimTy
	// ResSelfTyParam is `Self` inside a trait; DefId is the trait.
	ResSelfTyParam
	// ResSelfTyAlias is `Self` elsewhere; DefId is the item introducing it
	// (impl, struct, ...), IsTraitImpl says whether inside `impl Tr for T`.
	ResSelfTyAlias
	// ResSelfCtor is the `Self` constructor; DefId is the impl.
	ResSelfCtor
	// ResLocal is a local variable; Local is the canonical binding HirId.
	ResLocal
	// ResToolMod is a tool attribute module (`rustfmt` in `#[rustfmt::skip]`).
	ResToolMod
	// ResOpenMod is an open module of a namespaced crate; NameStr is its name.
	ResOpenMod
	// ResNonMacroAttr is a non-macro attribute; Attr and NameStr describe it.
	ResNonMacroAttr
	// ResErr is a failed resolution.
	ResErr
)

var resKindNames = [...]string{
	ResNone: "None", ResDef: "Def", ResPrimTy: "PrimTy", ResSelfTyParam: "SelfTyParam",
	ResSelfTyAlias: "SelfTyAlias", ResSelfCtor: "SelfCtor", ResLocal: "Local",
	ResToolMod: "ToolMod", ResOpenMod: "OpenMod", ResNonMacroAttr: "NonMacroAttr", ResErr: "Err",
}

func (k ResKind) String() string { return resKindNames[k] }

// Res is the resolution of a path (rustc_hir::def::Res). It is a flat,
// comparable struct; which fields are meaningful depends on Kind.
type Res struct {
	Kind ResKind
	// Def is the definition kind for ResDef.
	Def DefKind
	// Prim is the primitive type for ResPrimTy.
	Prim PrimTy
	// IsTraitImpl is set for ResSelfTyAlias inside a trait impl.
	IsTraitImpl bool
	// Attr is the attribute kind for ResNonMacroAttr.
	Attr NonMacroAttrKind
	// DefId is the definition for ResDef, the trait for ResSelfTyParam,
	// the alias target for ResSelfTyAlias, the impl for ResSelfCtor and
	// the owner of the binding for ResLocal (see LocalHirId).
	DefId base.DefId
	// aux is the binding's local id for ResLocal and the interned name
	// (a resName) for ResOpenMod and ResNonMacroAttr (see NameStr).
	aux uint32
}

// resName is an interned Res name: a process-wide index into resNames
// (0 is ""). The names are module and attribute names, a small set, so
// the table is never pruned.
type resName uint32

var resNames struct {
	mu   sync.RWMutex
	ids  map[string]resName
	strs []string
}

func internResName(s string) resName {
	if s == "" {
		return 0
	}
	resNames.mu.RLock()
	id, ok := resNames.ids[s]
	resNames.mu.RUnlock()
	if ok {
		return id
	}
	resNames.mu.Lock()
	defer resNames.mu.Unlock()
	if id, ok := resNames.ids[s]; ok {
		return id
	}
	if resNames.ids == nil {
		resNames.ids = map[string]resName{}
		resNames.strs = []string{""}
	}
	id = resName(len(resNames.strs))
	resNames.strs = append(resNames.strs, s)
	resNames.ids[s] = id
	return id
}

func (n resName) String() string {
	if n == 0 {
		return ""
	}
	resNames.mu.RLock()
	defer resNames.mu.RUnlock()
	return resNames.strs[n]
}

// DefRes returns Res::Def(kind, id).
func DefRes(kind DefKind, id base.DefId) Res { return Res{Kind: ResDef, Def: kind, DefId: id} }

// PrimRes returns Res::PrimTy(p).
func PrimRes(p PrimTy) Res { return Res{Kind: ResPrimTy, Prim: p} }

// SelfTyParamRes returns Res::SelfTyParam{trait_}.
func SelfTyParamRes(trait base.DefId) Res { return Res{Kind: ResSelfTyParam, DefId: trait} }

// SelfTyAliasRes returns Res::SelfTyAlias{alias_to, is_trait_impl}.
func SelfTyAliasRes(aliasTo base.DefId, isTraitImpl bool) Res {
	return Res{Kind: ResSelfTyAlias, DefId: aliasTo, IsTraitImpl: isTraitImpl}
}

// SelfCtorRes returns Res::SelfCtor(impl).
func SelfCtorRes(impl base.DefId) Res { return Res{Kind: ResSelfCtor, DefId: impl} }

// LocalRes returns Res::Local(id).
func LocalRes(id HirId) Res { return Res{Kind: ResLocal, DefId: id.Owner, aux: uint32(id.Local)} }

// ToolModRes is Res::ToolMod.
var ToolModRes = Res{Kind: ResToolMod}

// OpenModRes returns Res::OpenMod(name).
func OpenModRes(name string) Res { return Res{Kind: ResOpenMod, aux: uint32(internResName(name))} }

// NonMacroAttrRes returns Res::NonMacroAttr(kind); name is the builtin
// attribute's name for NonMacroAttrBuiltin and empty otherwise.
func NonMacroAttrRes(kind NonMacroAttrKind, name string) Res {
	return Res{Kind: ResNonMacroAttr, Attr: kind, aux: uint32(internResName(name))}
}

// ErrRes is Res::Err.
var ErrRes = Res{Kind: ResErr}

// LocalHirId returns the binding of a ResLocal (the zero HirId for other
// kinds).
func (r Res) LocalHirId() HirId {
	if r.Kind != ResLocal {
		return HirId{}
	}
	return HirId{Owner: r.DefId, Local: ItemLocalId(r.aux)}
}

// NameStr returns the module name of a ResOpenMod and the attribute name
// of a builtin ResNonMacroAttr.
func (r Res) NameStr() string {
	if r.Kind != ResOpenMod && r.Kind != ResNonMacroAttr {
		return ""
	}
	return resName(r.aux).String()
}

// IsSome reports whether r is a resolution (not ResNone).
func (r Res) IsSome() bool { return r.Kind != ResNone }

// IsDef reports whether r is Res::Def with the given tag.
func (r Res) IsDef(tag base.DefKind) bool { return r.Kind == ResDef && r.Def.Tag == tag }

// OptDefId returns the DefId of a Res::Def.
func (r Res) OptDefId() (base.DefId, bool) {
	if r.Kind == ResDef {
		return r.DefId, true
	}
	return base.NoDef, false
}

// DefIdOf returns the DefId of a Res::Def and panics otherwise (rustc's
// Res::def_id).
func (r Res) DefIdOf() base.DefId {
	if r.Kind != ResDef {
		base.Bugf("attempted DefIdOf on invalid res: %v", r)
	}
	return r.DefId
}

// ModDefId returns the DefId if r resolves to a module.
func (r Res) ModDefId() (base.DefId, bool) {
	if r.IsDef(base.DefMod) {
		return r.DefId, true
	}
	return base.NoDef, false
}

// ModuleLikeDefId returns the DefId if r is module-like (mod, enum, trait).
func (r Res) ModuleLikeDefId() (base.DefId, bool) {
	if r.Kind == ResDef && r.Def.IsModuleLike() {
		return r.DefId, true
	}
	return base.NoDef, false
}

// MacroKinds returns the macro kinds r can be invoked as.
func (r Res) MacroKinds() (MacroKinds, bool) {
	switch {
	case r.IsDef(base.DefMacro):
		return r.Def.MacroKinds, true
	case r.Kind == ResNonMacroAttr:
		return MacroKindsAttr, true
	}
	return 0, false
}

// Ns returns the namespace r belongs to; false for Res::Err (and ResNone).
func (r Res) Ns() (base.Namespace, bool) {
	switch r.Kind {
	case ResDef:
		return r.Def.Ns()
	case ResPrimTy, ResSelfTyParam, ResSelfTyAlias, ResToolMod, ResOpenMod:
		return base.TypeNS, true
	case ResSelfCtor, ResLocal:
		return base.ValueNS, true
	case ResNonMacroAttr:
		return base.MacroNS, true
	}
	return 0, false
}

// MatchesNs reports whether r can be in ns (always true for Res::Err).
func (r Res) MatchesNs(ns base.Namespace) bool {
	actual, ok := r.Ns()
	return !ok || actual == ns
}

// ExpectedInTupleStructPat reports whether a path with this resolution can
// appear in a tuple struct/variant pattern.
func (r Res) ExpectedInTupleStructPat() bool {
	return (r.IsDef(base.DefCtor) && r.Def.CtorKind == base.CtorFn) || r.Kind == ResSelfCtor
}

// ExpectedInUnitStructPat reports whether a path with this resolution can
// appear in a unit struct/variant pattern.
func (r Res) ExpectedInUnitStructPat() bool {
	return (r.IsDef(base.DefCtor) && r.Def.CtorKind == base.CtorConst) || r.Kind == ResSelfCtor
}

// InNamespace places the resolution of a module-like path segment in its
// namespaces (rustc's Res::in_namespace).
func (r Res) InNamespace() PerNS[Res] {
	switch {
	case r.IsDef(base.DefMod) || r.IsDef(base.DefTrait):
		return PerNS[Res]{TypeNS: r}
	case r.IsDef(base.DefEnum):
		return PerNS[Res]{ValueNS: r}
	case r.Kind == ResErr:
		return PerNS[Res]{TypeNS: r, ValueNS: r, MacroNS: r}
	}
	base.Bugf("bad path segment res %v", r)
	return PerNS[Res]{}
}

func (r Res) String() string {
	switch r.Kind {
	case ResDef:
		return fmt.Sprintf("Def(%v,%d:%d)", r.Def, r.DefId.Krate, r.DefId.Index)
	case ResPrimTy:
		return "PrimTy(" + r.Prim.String() + ")"
	case ResSelfTyParam:
		return fmt.Sprintf("SelfTyParam(%d:%d)", r.DefId.Krate, r.DefId.Index)
	case ResSelfTyAlias:
		s := fmt.Sprintf("SelfTyAlias(%d:%d", r.DefId.Krate, r.DefId.Index)
		if r.IsTraitImpl {
			s += ",trait-impl"
		}
		return s + ")"
	case ResSelfCtor:
		return fmt.Sprintf("SelfCtor(%d:%d)", r.DefId.Krate, r.DefId.Index)
	case ResLocal:
		return fmt.Sprintf("Local(%d)", r.aux)
	case ResOpenMod:
		return "OpenMod(" + r.NameStr() + ")"
	case ResNonMacroAttr:
		return "NonMacroAttr(" + r.NameStr() + ")"
	}
	return r.Kind.String()
}

// PerNS holds one value per namespace.
type PerNS[T any] struct {
	ValueNS T
	TypeNS  T
	MacroNS T
}

// Get returns the value for ns.
func (p *PerNS[T]) Get(ns base.Namespace) T {
	switch ns {
	case base.ValueNS:
		return p.ValueNS
	case base.TypeNS:
		return p.TypeNS
	}
	return p.MacroNS
}

// Set stores the value for ns.
func (p *PerNS[T]) Set(ns base.Namespace, v T) {
	switch ns {
	case base.ValueNS:
		p.ValueNS = v
	case base.TypeNS:
		p.TypeNS = v
	default:
		p.MacroNS = v
	}
}

// PresentItems returns the resolutions that are present, in rustc's order
// (type, value, macro).
func PresentItems(p PerNS[Res]) []Res {
	var out []Res
	for _, r := range [3]Res{p.TypeNS, p.ValueNS, p.MacroNS} {
		if r.IsSome() {
			out = append(out, r)
		}
	}
	return out
}

// PartialRes is the result of resolving a path before HIR lowering: the
// resolution of a prefix plus the number of trailing segments left for type
// checking (`<T>::Assoc::method` has a TyParam base and 2 unresolved).
type PartialRes struct {
	BaseRes            Res
	UnresolvedSegments int
}

// NewPartialRes returns a fully resolved PartialRes.
func NewPartialRes(r Res) PartialRes { return PartialRes{BaseRes: r} }

// PartialResWithUnresolved returns a PartialRes with n unresolved segments
// (0 when r is Res::Err).
func PartialResWithUnresolved(r Res, n int) PartialRes {
	if r.Kind == ResErr {
		n = 0
	}
	return PartialRes{BaseRes: r, UnresolvedSegments: n}
}

// FullRes returns the resolution if no segment is unresolved.
func (p PartialRes) FullRes() (Res, bool) {
	if p.UnresolvedSegments == 0 {
		return p.BaseRes, true
	}
	return Res{}, false
}

// ExpectFullRes returns the resolution and panics if segments remain.
func (p PartialRes) ExpectFullRes() Res {
	if p.UnresolvedSegments != 0 {
		base.Bugf("unexpected unresolved segments")
	}
	return p.BaseRes
}

// PrimTy is a primitive type, named through a path. The order matches
// rustc's PrimTy::ALL.
type PrimTy uint8

const (
	PrimI8 PrimTy = iota
	PrimI16
	PrimI32
	PrimI64
	PrimI128
	PrimIsize
	PrimU8
	PrimU16
	PrimU32
	PrimU64
	PrimU128
	PrimUsize
	PrimF16
	PrimF32
	PrimF64
	PrimF128
	PrimBool
	PrimChar
	PrimStr
	numPrimTys
)

var primTyNames = [numPrimTys]string{
	"i8", "i16", "i32", "i64", "i128", "isize",
	"u8", "u16", "u32", "u64", "u128", "usize",
	"f16", "f32", "f64", "f128", "bool", "char", "str",
}

// AllPrimTys lists every primitive type in rustc's PrimTy::ALL order.
var AllPrimTys = func() [numPrimTys]PrimTy {
	var a [numPrimTys]PrimTy
	for i := range a {
		a[i] = PrimTy(i)
	}
	return a
}()

// Name returns the primitive's name (`i32`, `str`, ...).
func (p PrimTy) Name() string { return primTyNames[p] }

func (p PrimTy) String() string { return primTyNames[p] }

// PrimTyFromName returns the primitive type named name.
func PrimTyFromName(name string) (PrimTy, bool) {
	for i, n := range primTyNames {
		if n == name {
			return PrimTy(i), true
		}
	}
	return 0, false
}

// IntTy returns the signed integer type of p.
func (p PrimTy) IntTy() (IntTy, bool) {
	switch p {
	case PrimI8:
		return I8, true
	case PrimI16:
		return I16, true
	case PrimI32:
		return I32, true
	case PrimI64:
		return I64, true
	case PrimI128:
		return I128, true
	case PrimIsize:
		return Isize, true
	}
	return 0, false
}

// UintTy returns the unsigned integer type of p.
func (p PrimTy) UintTy() (UintTy, bool) {
	switch p {
	case PrimU8:
		return U8, true
	case PrimU16:
		return U16, true
	case PrimU32:
		return U32, true
	case PrimU64:
		return U64, true
	case PrimU128:
		return U128, true
	case PrimUsize:
		return Usize, true
	}
	return 0, false
}

// FloatTy returns the float type of p.
func (p PrimTy) FloatTy() (FloatTy, bool) {
	switch p {
	case PrimF16:
		return F16, true
	case PrimF32:
		return F32, true
	case PrimF64:
		return F64, true
	case PrimF128:
		return F128, true
	}
	return 0, false
}
