package hir

import (
	"os"
	"regexp"
	"sort"
	"strings"
	"testing"

	"cmd/compile/internal/rust/base"
)

// rustcVariants lists the variants of rustc_hir's enums at the reference
// commit (f5cedb83a), extracted from compiler/rustc_hir/src/{hir.rs,def.rs}
// by extractVariants below. TestRustcVariantListIsCurrent re-extracts them
// when the reference checkout is present.
var rustcVariants = map[string]string{
	"ItemKind":           "ExternCrate Use Static Const Fn Macro Mod ForeignMod GlobalAsm TyAlias Enum Struct Union Trait TraitAlias Impl TestBinderConstraints",
	"ExprKind":           "ConstBlock Array Call MethodCall Use Tup Binary Unary Lit Cast Type DropTemps Let If Loop Match Closure Block Assign AssignOp Field Index Path AddrOf Break Continue Ret Become InlineAsm OffsetOf Struct Repeat Yield UnsafeBinderCast Err",
	"PatKind":            "Missing Wild Binding Struct TupleStruct Or Never Tuple Deref Ref Expr Guard Range Slice Err",
	"TyKind":             "InferDelegation Slice Array Ptr Ref FnPtr UnsafeBinder Never Tup Path OpaqueDef TraitAscription TraitObject Err Pat FieldOf View Infer",
	"StmtKind":           "Let Item Expr Semi",
	"QPath":              "Resolved TypeRelative",
	"GenericArg":         "Lifetime Type Const Infer",
	"Node":               "Param Item NestedUseTree ForeignItem TraitItem ImplItem Variant Field AnonConst ConstBlock ConstArg Expr ExprField ConstArgExprField Stmt PathSegment Ty AssocItemConstraint TraitRef OpaqueTy TyPat Pat PatField PatExpr Arm Block LetStmt Ctor Lifetime GenericParam Crate Infer WherePredicate PreciseCapturingNonLifetimeArg TestBinderForall TestBinderExists TestBinderBoundTypeConstraint Synthetic Err",
	"Res":                "Def PrimTy SelfTyParam SelfTyAlias SelfCtor Local ToolMod OpenMod NonMacroAttr Err",
	"TraitItemKind":      "Const Fn Type",
	"ImplItemKind":       "Const Fn Type",
	"ForeignItemKind":    "Fn Static Type",
	"GenericParamKind":   "Lifetime Type Const",
	"GenericBound":       "Trait Outlives Use",
	"WherePredicateKind": "BoundPredicate RegionPredicate",
	"ConstArgKind":       "Tup Path Anon Struct TupleCall Array Error Infer Literal",
	"PatExprKind":        "Lit Path",
	"TyPatKind":          "Range NotNull Or Err",
	"InlineAsmOperand":   "In Out InOut SplitInOut Const SymFn SymStatic Label",
	"OwnerNode":          "Item ForeignItem TraitItem ImplItem Crate Synthetic",
	"DefKind":            "Mod Struct Union Enum Variant Trait TyAlias ForeignTy TraitAlias AssocTy TyParam Fn Const ConstParam Static Ctor AssocFn AssocConst Macro ExternCrate Use ForeignMod AnonConst OpaqueTy Field LifetimeParam GlobalAsm Impl Closure SyntheticCoroutineBody TestBinderConstraints",
}

// Reasons for intentional absences.
const (
	absentLifetime   = "absent: lifetimes are erased"
	absentTestBinder = "absent: perma-unstable test_binder_constraints! test infrastructure (lifetime constraints)"
	absentDelegation = "absent: fn_delegation (`reuse`) is not used by std or the target workspace"
	absentUse        = "absent: precise capturing `use<..>` only matters for lifetimes; type/const params are always captured"
)

// Minimal well-formed children for samples.
func sE() *Expr    { return &Expr{Kind: &ExprLit{Lit: intLit(1, "")}} }
func sTy() *Ty     { return &Ty{Kind: &TyNever{}} }
func sPat() *Pat   { return &Pat{Kind: &PatWild{}} }
func sBlk() *Block { return &Block{} }
func sPath() *Path {
	return &Path{Res: structRes(defPoint), Segments: []*PathSegment{{Ident: ident("P"), Res: ErrRes}}}
}
func sQP() QPath           { return &QPathResolved{Path: sPath()} }
func sCA() *ConstArg       { return &ConstArg{Kind: &ConstArgPath{QPath: sQP()}} }
func sDecl() *FnDecl       { return &FnDecl{Splatted: -1} }
func sPoly() *PolyTraitRef { return &PolyTraitRef{TraitRef: &TraitRef{Path: sPath()}} }
func sPE() *PatExpr        { return &PatExpr{Kind: &PatExprLit{Lit: intLit(1, "")}} }
func sAnon() *AnonConst    { return &AnonConst{DefId: did(0, 1)} }

// coverage maps "Enum::Variant" to a sample value of the Go type that
// represents it, or to a string giving the reason it is absent.
var coverage = map[string]any{
	"ItemKind::ExternCrate":           &ItemExternCrate{Ident: ident("c")},
	"ItemKind::Use":                   &UseTree{Prefix: &UsePath{}, Kind: UseGlob},
	"ItemKind::Static":                &ItemStatic{Ty: sTy()},
	"ItemKind::Const":                 &ItemConst{Generics: EmptyGenerics, Ty: sTy(), Rhs: &ConstItemRhs{Direct: sCA()}},
	"ItemKind::Fn":                    &ItemFn{Sig: FnSig{Decl: sDecl()}, Generics: EmptyGenerics},
	"ItemKind::Macro":                 &ItemMacro{},
	"ItemKind::Mod":                   &ItemMod{Mod: &Mod{}},
	"ItemKind::ForeignMod":            &ItemForeignMod{},
	"ItemKind::GlobalAsm":             &ItemGlobalAsm{Asm: &InlineAsm{}},
	"ItemKind::TyAlias":               &ItemTyAlias{Generics: EmptyGenerics, Ty: sTy()},
	"ItemKind::Enum":                  &ItemEnum{Generics: EmptyGenerics},
	"ItemKind::Struct":                &ItemStruct{Generics: EmptyGenerics, Data: &VariantData{}},
	"ItemKind::Union":                 &ItemUnion{Generics: EmptyGenerics, Data: &VariantData{}},
	"ItemKind::Trait":                 &ItemTrait{Generics: EmptyGenerics, Bounds: []*PolyTraitRef{sPoly()}},
	"ItemKind::TraitAlias":            &ItemTraitAlias{Generics: EmptyGenerics},
	"ItemKind::Impl":                  &Impl{Generics: EmptyGenerics, SelfTy: sTy(), OfTrait: &TraitImplHeader{TraitRef: &TraitRef{Path: sPath()}}},
	"ItemKind::TestBinderConstraints": absentTestBinder,

	"ExprKind::ConstBlock":       &ConstBlock{},
	"ExprKind::Array":            &ExprArray{Elems: []*Expr{sE()}},
	"ExprKind::Call":             &ExprCall{Fn: sE(), Args: []*Expr{sE()}},
	"ExprKind::MethodCall":       &ExprMethodCall{Segment: &PathSegment{Ident: ident("m")}, Receiver: sE()},
	"ExprKind::Use":              &ExprUse{Expr: sE()},
	"ExprKind::Tup":              &ExprTup{Elems: []*Expr{sE()}},
	"ExprKind::Binary":           &ExprBinary{Lhs: sE(), Rhs: sE()},
	"ExprKind::Unary":            &ExprUnary{Op: UnNot, Expr: sE()},
	"ExprKind::Lit":              &ExprLit{Lit: Lit{Kind: LitStr, Str: "s"}},
	"ExprKind::Cast":             &ExprCast{Expr: sE(), Ty: sTy()},
	"ExprKind::Type":             &ExprType{Expr: sE(), Ty: sTy()},
	"ExprKind::DropTemps":        &ExprDropTemps{Expr: sE()},
	"ExprKind::Let":              &LetExpr{Pat: sPat(), Init: sE(), Ty: sTy()},
	"ExprKind::If":               &ExprIf{Cond: sE(), Then: sE(), Else: sE()},
	"ExprKind::Loop":             &ExprLoop{Body: sBlk(), Label: &Label{Ident: ident("'a")}, Source: LoopWhile},
	"ExprKind::Match":            &ExprMatch{Scrutinee: sE(), Arms: []*Arm{{Pat: sPat(), Guard: sE(), Body: sE()}}},
	"ExprKind::Closure":          &Closure{FnDecl: sDecl(), Kind: ClosureKind{Tag: ClosureCoroutine, Coroutine: CoroutineKind{Desugared: true}}},
	"ExprKind::Block":            &ExprBlock{Block: sBlk()},
	"ExprKind::Assign":           &ExprAssign{Lhs: sE(), Rhs: sE()},
	"ExprKind::AssignOp":         &ExprAssignOp{Lhs: sE(), Rhs: sE()},
	"ExprKind::Field":            &ExprFieldAccess{Expr: sE(), Field: ident("f")},
	"ExprKind::Index":            &ExprIndex{Base: sE(), Index: sE()},
	"ExprKind::Path":             &ExprPath{QPath: sQP()},
	"ExprKind::AddrOf":           &ExprAddrOf{Kind: BorrowRaw, Expr: sE()},
	"ExprKind::Break":            &ExprBreak{Value: sE()},
	"ExprKind::Continue":         &ExprContinue{},
	"ExprKind::Ret":              &ExprRet{Value: sE()},
	"ExprKind::Become":           &ExprBecome{Expr: sE()},
	"ExprKind::InlineAsm":        sampleAsm(),
	"ExprKind::OffsetOf":         &ExprOffsetOf{Container: sTy(), Fields: []base.Ident{ident("a")}},
	"ExprKind::Struct":           &ExprStruct{QPath: sQP(), Fields: []*ExprField{{Ident: ident("a"), Expr: sE()}}, Tail: StructTailExpr{Kind: StructTailBase, Base: sE()}},
	"ExprKind::Repeat":           &ExprRepeat{Elem: sE(), Count: sCA()},
	"ExprKind::Yield":            &ExprYield{Value: sE(), Source: YieldSource{Await: true}},
	"ExprKind::UnsafeBinderCast": &ExprUnsafeBinderCast{Expr: sE(), Ty: sTy()},
	"ExprKind::Err":              &ExprErr{},

	"PatKind::Missing":     &PatMissing{},
	"PatKind::Wild":        &PatWild{},
	"PatKind::Binding":     &PatBinding{Ident: ident("x"), Sub: sPat()},
	"PatKind::Struct":      &PatStruct{QPath: sQP(), Fields: []*PatField{{Ident: ident("a"), Pat: sPat()}}, HasRest: true},
	"PatKind::TupleStruct": &PatTupleStruct{QPath: sQP(), Pats: []*Pat{sPat()}, DotDot: DotDotAt(1)},
	"PatKind::Or":          &PatOr{Pats: []*Pat{sPat(), sPat()}},
	"PatKind::Never":       &PatNever{},
	"PatKind::Tuple":       &PatTuple{Pats: []*Pat{sPat()}, DotDot: NoDotDot},
	"PatKind::Deref":       &PatDeref{Sub: sPat()},
	"PatKind::Ref":         &PatRef{Sub: sPat(), Mutbl: Mut},
	"PatKind::Expr":        sPE(),
	"PatKind::Guard":       &PatGuard{Sub: sPat(), Cond: sE()},
	"PatKind::Range":       &PatRange{Lo: sPE(), End: RangeExcluded},
	"PatKind::Slice":       &PatSlice{Before: []*Pat{sPat()}, Slice: sPat(), After: []*Pat{sPat()}},
	"PatKind::Err":         &PatErr{},

	"TyKind::InferDelegation": absentDelegation,
	"TyKind::Slice":           &TySlice{Elem: sTy()},
	"TyKind::Array":           &TyArray{Elem: sTy(), Len: sCA()},
	"TyKind::Ptr":             &TyPtr{Elem: sTy()},
	"TyKind::Ref":             &TyRef{Elem: sTy()},
	"TyKind::FnPtr":           &FnPtrTy{Decl: sDecl(), Abi: AbiC},
	"TyKind::UnsafeBinder":    &UnsafeBinderTy{Inner: sTy()},
	"TyKind::Never":           &TyNever{},
	"TyKind::Tup":             &TyTup{Elems: []*Ty{sTy()}},
	"TyKind::Path":            &TyPath{QPath: &QPathTypeRelative{QSelf: sTy(), Segment: &PathSegment{Ident: ident("A")}}},
	"TyKind::OpaqueDef":       &OpaqueTy{Bounds: []*PolyTraitRef{sPoly()}},
	"TyKind::TraitAscription": &TyTraitAscription{Bounds: []*PolyTraitRef{sPoly()}},
	"TyKind::TraitObject":     &TyTraitObject{Bounds: []*PolyTraitRef{sPoly()}},
	"TyKind::Err":             &TyErr{},
	"TyKind::Pat":             &TyPattern{Base: sTy(), Pat: &TyPat{Kind: &TyPatRange{Start: sCA(), End: sCA()}}},
	"TyKind::FieldOf":         &TyFieldOf{Base: sTy(), Field: ident("f")},
	"TyKind::View":            &TyView{Base: sTy(), Fields: []base.Ident{ident("f")}},
	"TyKind::Infer":           &TyInfer{},

	"StmtKind::Let":  &LetStmt{Pat: sPat(), Init: sE(), Els: sBlk()},
	"StmtKind::Item": &StmtItem{},
	"StmtKind::Expr": &StmtExpr{Expr: sE()},
	"StmtKind::Semi": &StmtSemi{Expr: sE()},

	"QPath::Resolved":     &QPathResolved{QSelf: sTy(), Path: sPath()},
	"QPath::TypeRelative": &QPathTypeRelative{QSelf: sTy(), Segment: &PathSegment{}},

	"GenericArg::Lifetime": absentLifetime,
	"GenericArg::Type":     sTy(),
	"GenericArg::Const":    sCA(),
	"GenericArg::Infer":    &InferArg{},

	"Node::Param":                          &Param{Pat: sPat()},
	"Node::Item":                           &Item{Kind: &ItemExternCrate{}},
	"Node::NestedUseTree":                  &UseTree{Prefix: &UsePath{}},
	"Node::ForeignItem":                    &ForeignItem{Kind: &ForeignItemType{}},
	"Node::TraitItem":                      &TraitItem{Generics: EmptyGenerics, Kind: &TraitItemType{}},
	"Node::ImplItem":                       &ImplItem{Generics: EmptyGenerics, Kind: &ImplItemType{Ty: sTy()}},
	"Node::Variant":                        &Variant{Data: &VariantData{}},
	"Node::Field":                          &FieldDef{Ty: sTy()},
	"Node::AnonConst":                      sAnon(),
	"Node::ConstBlock":                     &ConstBlock{},
	"Node::ConstArg":                       sCA(),
	"Node::Expr":                           sE(),
	"Node::ExprField":                      &ExprField{Expr: sE()},
	"Node::ConstArgExprField":              &ConstArgExprField{Expr: sCA()},
	"Node::Stmt":                           &Stmt{Kind: &StmtExpr{Expr: sE()}},
	"Node::PathSegment":                    &PathSegment{},
	"Node::Ty":                             sTy(),
	"Node::AssocItemConstraint":            &AssocItemConstraint{GenArgs: &GenericArgs{}, Kind: &ConstraintEquality{Term: sTy()}},
	"Node::TraitRef":                       &TraitRef{Path: sPath()},
	"Node::OpaqueTy":                       &OpaqueTy{},
	"Node::TyPat":                          &TyPat{Kind: &TyPatNotNull{}},
	"Node::Pat":                            sPat(),
	"Node::PatField":                       &PatField{Pat: sPat()},
	"Node::PatExpr":                        sPE(),
	"Node::Arm":                            &Arm{Pat: sPat(), Body: sE()},
	"Node::Block":                          sBlk(),
	"Node::LetStmt":                        &LetStmt{Pat: sPat()},
	"Node::Ctor":                           &VariantData{Kind: VariantUnit},
	"Node::Lifetime":                       absentLifetime,
	"Node::GenericParam":                   &GenericParam{Kind: &GenericParamType{}},
	"Node::Crate":                          &Crate{Mod: &Mod{}},
	"Node::Infer":                          &InferArg{},
	"Node::WherePredicate":                 &WherePredicate{BoundedTy: sTy()},
	"Node::PreciseCapturingNonLifetimeArg": absentUse,
	"Node::TestBinderForall":               absentTestBinder,
	"Node::TestBinderExists":               absentTestBinder,
	"Node::TestBinderBoundTypeConstraint":  absentTestBinder,
	"Node::Synthetic":                      &Synthetic{},
	"Node::Err":                            &ErrNode{},

	"Res::Def":          ResDef,
	"Res::PrimTy":       ResPrimTy,
	"Res::SelfTyParam":  ResSelfTyParam,
	"Res::SelfTyAlias":  ResSelfTyAlias,
	"Res::SelfCtor":     ResSelfCtor,
	"Res::Local":        ResLocal,
	"Res::ToolMod":      ResToolMod,
	"Res::OpenMod":      ResOpenMod,
	"Res::NonMacroAttr": ResNonMacroAttr,
	"Res::Err":          ResErr,

	"TraitItemKind::Const": &TraitItemConst{Ty: sTy()},
	"TraitItemKind::Fn":    &TraitItemFn{Sig: FnSig{Decl: sDecl()}},
	"TraitItemKind::Type":  &TraitItemType{Default: sTy()},
	"ImplItemKind::Const":  &ImplItemConst{Ty: sTy(), Rhs: &ConstItemRhs{Direct: sCA()}},
	"ImplItemKind::Fn":     &ImplItemFn{Sig: FnSig{Decl: sDecl()}},
	"ImplItemKind::Type":   &ImplItemType{Ty: sTy()},

	"ForeignItemKind::Fn":     &ForeignItemFn{Sig: FnSig{Decl: sDecl()}, Generics: EmptyGenerics},
	"ForeignItemKind::Static": &ForeignItemStatic{Ty: sTy()},
	"ForeignItemKind::Type":   &ForeignItemType{},

	"GenericParamKind::Lifetime": absentLifetime,
	"GenericParamKind::Type":     &GenericParamType{Default: sTy()},
	"GenericParamKind::Const":    &GenericParamConst{Ty: sTy(), Default: sCA()},

	"GenericBound::Trait":    sPoly(),
	"GenericBound::Outlives": absentLifetime,
	"GenericBound::Use":      absentUse,

	"WherePredicateKind::BoundPredicate":  &WherePredicate{BoundedTy: sTy()},
	"WherePredicateKind::RegionPredicate": absentLifetime,

	"ConstArgKind::Tup":       &ConstArgTup{Elems: []*ConstArg{sCA()}},
	"ConstArgKind::Path":      &ConstArgPath{QPath: sQP()},
	"ConstArgKind::Anon":      &ConstArgAnon{Anon: sAnon()},
	"ConstArgKind::Struct":    &ConstArgStruct{QPath: sQP(), Fields: []*ConstArgExprField{{Expr: sCA()}}},
	"ConstArgKind::TupleCall": &ConstArgTupleCall{QPath: sQP(), Args: []*ConstArg{sCA()}},
	"ConstArgKind::Array":     &ConstArgArray{Elems: []*ConstArg{sCA()}},
	"ConstArgKind::Error":     &ConstArgError{},
	"ConstArgKind::Infer":     &ConstArgInfer{},
	"ConstArgKind::Literal":   &ConstArgLiteral{Lit: intLit(3, ""), Negated: true},

	"PatExprKind::Lit":  &PatExprLit{Lit: intLit(1, "")},
	"PatExprKind::Path": &PatExprPath{QPath: sQP()},

	"TyPatKind::Range":   &TyPatRange{Start: sCA(), End: sCA()},
	"TyPatKind::NotNull": &TyPatNotNull{},
	"TyPatKind::Or":      &TyPatOr{Pats: []*TyPat{{Kind: &TyPatNotNull{}}}},
	"TyPatKind::Err":     &TyPatErr{},

	"InlineAsmOperand::In":         &AsmIn{Expr: sE()},
	"InlineAsmOperand::Out":        &AsmOut{},
	"InlineAsmOperand::InOut":      &AsmInOut{Expr: sE()},
	"InlineAsmOperand::SplitInOut": &AsmSplitInOut{InExpr: sE()},
	"InlineAsmOperand::Const":      &AsmConst{AnonConst: &ConstBlock{}},
	"InlineAsmOperand::SymFn":      &AsmSymFn{Expr: sE()},
	"InlineAsmOperand::SymStatic":  &AsmSymStatic{QPath: sQP()},
	"InlineAsmOperand::Label":      &AsmLabel{Block: sBlk()},

	"OwnerNode::Item":        &Item{Kind: &ItemExternCrate{}},
	"OwnerNode::ForeignItem": &ForeignItem{Kind: &ForeignItemType{}},
	"OwnerNode::TraitItem":   &TraitItem{Generics: EmptyGenerics, Kind: &TraitItemType{}},
	"OwnerNode::ImplItem":    &ImplItem{Generics: EmptyGenerics, Kind: &ImplItemType{Ty: sTy()}},
	"OwnerNode::Crate":       &Crate{Mod: &Mod{}},
	"OwnerNode::Synthetic":   &Synthetic{},

	"DefKind::Mod":                    base.DefMod,
	"DefKind::Struct":                 base.DefStruct,
	"DefKind::Union":                  base.DefUnion,
	"DefKind::Enum":                   base.DefEnum,
	"DefKind::Variant":                base.DefVariant,
	"DefKind::Trait":                  base.DefTrait,
	"DefKind::TyAlias":                base.DefTyAlias,
	"DefKind::ForeignTy":              base.DefForeignTy,
	"DefKind::TraitAlias":             base.DefTraitAlias,
	"DefKind::AssocTy":                base.DefAssocTy,
	"DefKind::TyParam":                base.DefTyParam,
	"DefKind::Fn":                     base.DefFn,
	"DefKind::Const":                  base.DefConst,
	"DefKind::ConstParam":             base.DefConstParam,
	"DefKind::Static":                 StaticDefKind(Safe, Mut, false),
	"DefKind::Ctor":                   CtorDefKind(base.CtorOfVariant, base.CtorConst),
	"DefKind::AssocFn":                base.DefAssocFn,
	"DefKind::AssocConst":             base.DefAssocConst,
	"DefKind::Macro":                  MacroDefKind(MacroKindsBang | MacroKindsAttr),
	"DefKind::ExternCrate":            base.DefExternCrate,
	"DefKind::Use":                    base.DefUse,
	"DefKind::ForeignMod":             base.DefForeignMod,
	"DefKind::AnonConst":              base.DefAnonConst,
	"DefKind::OpaqueTy":               base.DefOpaqueTy,
	"DefKind::Field":                  base.DefField,
	"DefKind::LifetimeParam":          base.DefLifetimeParam,
	"DefKind::GlobalAsm":              base.DefGlobalAsm,
	"DefKind::Impl":                   ImplDefKind(true),
	"DefKind::Closure":                base.DefClosure,
	"DefKind::SyntheticCoroutineBody": base.DefSyntheticCoroutineBody,
	"DefKind::TestBinderConstraints":  absentTestBinder,
}

func sampleAsm() *InlineAsm {
	return &InlineAsm{
		Template: []InlineAsmTemplatePiece{{String: "mov "}, {IsPlaceholder: true, OperandIdx: 0}},
		Operands: []AsmOperandSpan{
			{Op: &AsmIn{Reg: InlineAsmRegOrRegClass{IsClass: true, Name: "reg"}, Expr: sE()}},
			{Op: &AsmOut{Reg: InlineAsmRegOrRegClass{Name: "eax"}}},
			{Op: &AsmSplitInOut{InExpr: sE(), OutExpr: sE(), Late: true}},
			{Op: &AsmConst{AnonConst: &ConstBlock{}}},
			{Op: &AsmSymStatic{QPath: sQP()}},
			{Op: &AsmLabel{Block: sBlk()}},
		},
		Options: AsmNostack,
	}
}

// walkAll is a visitor with every default; walking must not panic.
type walkAll struct{ VisitorBase }

func newWalkAll() *walkAll { w := &walkAll{}; w.Self = w; return w }

func TestCoverageChecklist(t *testing.T) {
	var keys []string
	for enum, vs := range rustcVariants {
		for _, v := range strings.Fields(vs) {
			keys = append(keys, enum+"::"+v)
		}
	}
	sort.Strings(keys)
	seen := map[string]bool{}
	present, absent := 0, 0
	for _, k := range keys {
		seen[k] = true
		sample, ok := coverage[k]
		if !ok {
			t.Errorf("%s: neither modeled nor listed as absent", k)
			continue
		}
		if reason, isAbsent := sample.(string); isAbsent {
			if !strings.HasPrefix(reason, "absent: ") {
				t.Errorf("%s: bad absence reason %q", k, reason)
			}
			absent++
			continue
		}
		present++
		enum := k[:strings.Index(k, "::")]
		checkSample(t, k, enum, sample)
	}
	for k := range coverage {
		if !seen[k] {
			t.Errorf("coverage entry %s is not a rustc variant", k)
		}
	}
	t.Logf("%d variants modeled, %d intentionally absent", present, absent)
}

// checkSample verifies that the sample implements the Go interface of its
// enum, and that the printer and the default visitor handle it.
func checkSample(t *testing.T, key, enum string, sample any) {
	t.Helper()
	ok := true
	var printed string
	w := newWalkAll()
	switch enum {
	case "ItemKind":
		k, isKind := sample.(ItemKind)
		ok = isKind
		if isKind {
			it := &Item{Kind: k}
			printed = PrintNode(it, PrintOptions{})
			w.VisitItem(it)
		}
	case "ExprKind":
		k, isKind := sample.(ExprKind)
		ok = isKind
		if isKind {
			e := &Expr{Kind: k}
			printed = PrintExpr(e)
			w.VisitExpr(e)
		}
	case "PatKind":
		k, isKind := sample.(PatKind)
		ok = isKind
		if isKind {
			p := &Pat{Kind: k}
			printed = PrintPat(p)
			w.VisitPat(p)
		}
	case "TyKind":
		k, isKind := sample.(TyKind)
		ok = isKind
		if isKind {
			ty := &Ty{Kind: k}
			printed = PrintTy(ty)
			VisitTyUnambig(w, ty)
		}
	case "StmtKind":
		k, isKind := sample.(StmtKind)
		ok = isKind
		if isKind {
			s := &Stmt{Kind: k}
			printed = PrintNode(s, PrintOptions{})
			w.VisitStmt(s)
		}
	case "QPath":
		q, isKind := sample.(QPath)
		ok = isKind
		if isKind {
			e := &Expr{Kind: &ExprPath{QPath: q}}
			printed = PrintExpr(e)
			w.VisitExpr(e)
			_ = q.Span()
			_ = q.LastSegmentSpan()
		}
	case "GenericArg":
		a, isKind := sample.(GenericArg)
		ok = isKind
		if isKind {
			ga := &GenericArgs{Args: []GenericArg{a}}
			printed = PrintTy(&Ty{Kind: &TyPath{QPath: &QPathResolved{Path: &Path{Segments: []*PathSegment{{Ident: ident("S"), Args: ga}}}}}})
			w.VisitGenericArgs(ga)
		}
	case "Node":
		n, isKind := sample.(Node)
		ok = isKind
		if isKind {
			printed = PrintNode(n, PrintOptions{})
		}
	case "OwnerNode":
		o, isKind := sample.(OwnerNode)
		ok = isKind
		if isKind {
			printed = PrintNode(o, PrintOptions{})
		}
	case "Res":
		_, ok = sample.(ResKind)
	case "DefKind":
		switch sample.(type) {
		case base.DefKind, DefKind:
		default:
			ok = false
		}
	case "TraitItemKind":
		k, isKind := sample.(TraitItemKind)
		ok = isKind
		if isKind {
			ti := &TraitItem{Generics: EmptyGenerics, Kind: k}
			printed = PrintNode(ti, PrintOptions{})
			w.VisitTraitItem(ti)
		}
	case "ImplItemKind":
		k, isKind := sample.(ImplItemKind)
		ok = isKind
		if isKind {
			ii := &ImplItem{Generics: EmptyGenerics, Kind: k}
			printed = PrintNode(ii, PrintOptions{})
			w.VisitImplItem(ii)
		}
	case "ForeignItemKind":
		k, isKind := sample.(ForeignItemKind)
		ok = isKind
		if isKind {
			fi := &ForeignItem{Kind: k}
			printed = PrintNode(fi, PrintOptions{})
			w.VisitForeignItem(fi)
		}
	case "GenericParamKind":
		k, isKind := sample.(GenericParamKind)
		ok = isKind
		if isKind {
			gp := &GenericParam{Kind: k}
			printed = PrintNode(gp, PrintOptions{})
			w.VisitGenericParam(gp)
		}
	case "GenericBound":
		_, ok = sample.(*PolyTraitRef)
	case "WherePredicateKind":
		_, ok = sample.(*WherePredicate)
	case "ConstArgKind":
		k, isKind := sample.(ConstArgKind)
		ok = isKind
		if isKind {
			c := &ConstArg{Kind: k}
			printed = PrintNode(c, PrintOptions{})
			VisitConstArgUnambig(w, c)
		}
	case "PatExprKind":
		k, isKind := sample.(PatExprKind)
		ok = isKind
		if isKind {
			pe := &PatExpr{Kind: k}
			printed = PrintNode(pe, PrintOptions{})
			w.VisitPatExpr(pe)
		}
	case "TyPatKind":
		k, isKind := sample.(TyPatKind)
		ok = isKind
		if isKind {
			tp := &TyPat{Kind: k}
			printed = PrintNode(tp, PrintOptions{})
			w.VisitPatternTypePattern(tp)
		}
	case "InlineAsmOperand":
		op, isKind := sample.(InlineAsmOperand)
		ok = isKind
		if isKind {
			asm := &InlineAsm{Operands: []AsmOperandSpan{{Op: op}}}
			printed = PrintExpr(&Expr{Kind: asm})
			w.VisitInlineAsm(asm, HirId{})
		}
	default:
		t.Errorf("%s: no check for enum %s", key, enum)
	}
	if !ok {
		t.Errorf("%s: sample %T does not implement the %s representation", key, sample, enum)
	}
	if strings.Contains(printed, "<*hir.") {
		t.Errorf("%s: printer fallback in %q", key, printed)
	}
}

// extractVariants returns the variant names of `pub enum name` in src
// (comments, attributes and lifetimes already stripped).
func extractVariants(src, name string) []string {
	m := regexp.MustCompile(`pub enum ` + name + `\b[^{]*\{`).FindStringIndex(src)
	if m == nil {
		return nil
	}
	i, depth := m[1], 1
	j := i
	for depth > 0 {
		switch src[j] {
		case '{', '(', '[':
			depth++
		case '}', ')', ']':
			depth--
		}
		j++
	}
	body := regexp.MustCompile(`#\[[^\]]*\]`).ReplaceAllString(src[i:j-1], "")
	var vs []string
	tok := ""
	depth = 0
	for _, c := range body {
		switch {
		case strings.ContainsRune("{([<", c):
			if depth == 0 && tok != "" {
				vs = append(vs, tok)
				tok = ""
			}
			depth++
		case strings.ContainsRune("})]>", c):
			depth--
		case depth == 0 && (c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'):
			tok += string(c)
		case depth == 0 && c == ',':
			if tok != "" {
				vs = append(vs, tok)
			}
			tok = ""
		}
	}
	if tok != "" {
		vs = append(vs, tok)
	}
	return vs
}

func TestRustcVariantListIsCurrent(t *testing.T) {
	root := os.Getenv("GORUSTC_REF")
	if root == "" {
		root = "/work/gorustc/ref/rust"
	}
	dir := root + "/compiler/rustc_hir/src/"
	hir, err1 := os.ReadFile(dir + "hir.rs")
	def, err2 := os.ReadFile(dir + "def.rs")
	if err1 != nil || err2 != nil {
		t.Skipf("rustc reference not available at %s", root)
	}
	src := string(hir) + string(def)
	src = regexp.MustCompile(`//[^\n]*`).ReplaceAllString(src, "")
	src = regexp.MustCompile(`'[a-z_]+\b`).ReplaceAllStringFunc(src, func(s string) string { return "" })
	for enum, want := range rustcVariants {
		got := strings.Join(extractVariants(src, enum), " ")
		if got != want {
			t.Errorf("%s variants changed:\n got %s\nwant %s", enum, got, want)
		}
	}
}
