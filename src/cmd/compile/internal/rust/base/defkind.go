package base

// Namespace is one of the three namespaces a name can be bound in.
type Namespace uint8

const (
	TypeNS Namespace = iota
	ValueNS
	MacroNS
)

func (n Namespace) String() string {
	switch n {
	case TypeNS:
		return "type"
	case ValueNS:
		return "value"
	}
	return "macro"
}

// CtorOf says what a constructor definition constructs.
type CtorOf uint8

const (
	CtorOfStruct CtorOf = iota
	CtorOfVariant
)

// CtorKind is the shape of a constructor: `S(..)` is a function, `S` a
// constant.
type CtorKind uint8

const (
	CtorFn CtorKind = iota
	CtorConst
)

// MacroKind distinguishes the three ways a macro can be invoked.
type MacroKind uint8

const (
	MacroBang MacroKind = iota
	MacroAttr
	MacroDerive
)

// DefKind classifies a definition. It mirrors rustc_hir::def::DefKind;
// payload-carrying kinds (Ctor, Macro, Static, Impl) keep their payload in
// the definition table, with [DefKind] holding only the tag.
type DefKind uint8

const (
	DefMod DefKind = iota
	DefStruct
	DefUnion
	DefEnum
	DefVariant
	DefTrait
	DefTyAlias
	DefForeignTy
	DefTraitAlias
	DefAssocTy
	DefTyParam
	DefFn
	DefConst
	DefConstParam
	DefStatic
	DefCtor
	DefAssocFn
	DefAssocConst
	DefMacro
	DefExternCrate
	DefUse
	DefForeignMod
	DefAnonConst
	DefInlineConst
	DefOpaqueTy
	DefField
	DefLifetimeParam
	DefGlobalAsm
	DefImpl
	DefClosure
	DefSyntheticCoroutineBody
)

var defKindNames = [...]string{
	DefMod: "Mod", DefStruct: "Struct", DefUnion: "Union", DefEnum: "Enum",
	DefVariant: "Variant", DefTrait: "Trait", DefTyAlias: "TyAlias",
	DefForeignTy: "ForeignTy", DefTraitAlias: "TraitAlias", DefAssocTy: "AssocTy",
	DefTyParam: "TyParam", DefFn: "Fn", DefConst: "Const", DefConstParam: "ConstParam",
	DefStatic: "Static", DefCtor: "Ctor", DefAssocFn: "AssocFn", DefAssocConst: "AssocConst",
	DefMacro: "Macro", DefExternCrate: "ExternCrate", DefUse: "Use", DefForeignMod: "ForeignMod",
	DefAnonConst: "AnonConst", DefInlineConst: "InlineConst", DefOpaqueTy: "OpaqueTy",
	DefField: "Field", DefLifetimeParam: "LifetimeParam", DefGlobalAsm: "GlobalAsm",
	DefImpl: "Impl", DefClosure: "Closure", DefSyntheticCoroutineBody: "SyntheticCoroutineBody",
}

func (k DefKind) String() string {
	if int(k) < len(defKindNames) {
		return defKindNames[k]
	}
	return "DefKind?"
}

// Namespace returns the namespace definitions of this kind are bound in, and
// false for kinds that are not nameable (impls, closures, ...).
func (k DefKind) Namespace() (Namespace, bool) {
	switch k {
	case DefMod, DefStruct, DefUnion, DefEnum, DefVariant, DefTrait, DefTyAlias,
		DefForeignTy, DefTraitAlias, DefAssocTy, DefTyParam:
		return TypeNS, true
	case DefFn, DefConst, DefConstParam, DefStatic, DefCtor, DefAssocFn, DefAssocConst:
		return ValueNS, true
	case DefMacro:
		return MacroNS, true
	}
	return 0, false
}
