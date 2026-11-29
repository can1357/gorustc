package thir

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"

	"cmd/compile/internal/rust/ty"
)

// coverage lists every variant, at the ported rustc commit, of the enums
// of THIR, adjustments, HIR places, closure captures and region scopes,
// with the Go value modelling it or the reason it is omitted.
type variant struct {
	rust    string
	model   any    // the Go type (as a typed nil pointer) or constant
	omitted string // reason, when model is nil
}

type enumCoverage struct {
	file     string // under compiler/
	enum     string
	iface    string // Go marker method for interface-typed enums
	variants []variant
}

var coverage = []enumCoverage{
	{"rustc_middle/src/thir.rs", "ExprKind", "isExprKind", []variant{
		{"Scope", (*ExprScope)(nil), ""},
		{"If", (*ExprIf)(nil), ""},
		{"Call", (*ExprCall)(nil), ""},
		{"ByUse", (*ExprByUse)(nil), ""},
		{"Deref", (*ExprDeref)(nil), ""},
		{"Binary", (*ExprBinary)(nil), ""},
		{"LogicalOp", (*ExprLogicalOp)(nil), ""},
		{"Unary", (*ExprUnary)(nil), ""},
		{"Cast", (*ExprCast)(nil), ""},
		{"ValueExpr", (*ExprValueExpr)(nil), ""},
		{"NeverToAny", (*ExprNeverToAny)(nil), ""},
		{"PointerCoercion", (*ExprPointerCoercion)(nil), ""},
		{"Loop", (*ExprLoop)(nil), ""},
		{"LoopMatch", (*ExprLoopMatch)(nil), ""},
		{"Let", (*ExprLet)(nil), ""},
		{"Match", (*ExprMatch)(nil), ""},
		{"Block", (*ExprBlock)(nil), ""},
		{"Assign", (*ExprAssign)(nil), ""},
		{"AssignOp", (*ExprAssignOp)(nil), ""},
		{"Field", (*ExprField)(nil), ""},
		{"Index", (*ExprIndex)(nil), ""},
		{"VarRef", (*ExprVarRef)(nil), ""},
		{"UpvarRef", (*ExprUpvarRef)(nil), ""},
		{"Borrow", (*ExprBorrow)(nil), ""},
		{"RawBorrow", (*ExprRawBorrow)(nil), ""},
		{"Break", (*ExprBreak)(nil), ""},
		{"Continue", (*ExprContinue)(nil), ""},
		{"ConstContinue", (*ExprConstContinue)(nil), ""},
		{"Return", (*ExprReturn)(nil), ""},
		{"Become", (*ExprBecome)(nil), ""},
		{"ConstBlock", (*ExprConstBlock)(nil), ""},
		{"Repeat", (*ExprRepeat)(nil), ""},
		{"Array", (*ExprArray)(nil), ""},
		{"Tuple", (*ExprTuple)(nil), ""},
		{"Adt", (*AdtExpr)(nil), ""},
		{"PlaceTypeAscription", (*ExprPlaceTypeAscription)(nil), ""},
		{"ValueTypeAscription", (*ExprValueTypeAscription)(nil), ""},
		{"PlaceUnwrapUnsafeBinder", (*ExprPlaceUnwrapUnsafeBinder)(nil), ""},
		{"ValueUnwrapUnsafeBinder", (*ExprValueUnwrapUnsafeBinder)(nil), ""},
		{"WrapUnsafeBinder", (*ExprWrapUnsafeBinder)(nil), ""},
		{"Closure", (*ClosureExpr)(nil), ""},
		{"Literal", (*ExprLiteral)(nil), ""},
		{"NonHirLiteral", (*ExprNonHirLiteral)(nil), ""},
		{"ZstLiteral", (*ExprZstLiteral)(nil), ""},
		{"NamedConst", (*ExprNamedConst)(nil), ""},
		{"ConstParam", (*ExprConstParam)(nil), ""},
		{"StaticRef", (*ExprStaticRef)(nil), ""},
		{"InlineAsm", (*InlineAsmExpr)(nil), ""},
		{"ThreadLocalRef", (*ExprThreadLocalRef)(nil), ""},
		{"Yield", (*ExprYield)(nil), ""},
		{"Reborrow", (*ExprReborrow)(nil), ""},
	}},
	{"rustc_middle/src/thir.rs", "PatKind", "isPatKind", []variant{
		{"Missing", (*PatMissing)(nil), ""},
		{"Wild", (*PatWild)(nil), ""},
		{"Binding", (*PatBinding)(nil), ""},
		{"Variant", (*PatVariant)(nil), ""},
		{"Leaf", (*PatLeaf)(nil), ""},
		{"Deref", (*PatDeref)(nil), ""},
		{"DerefPattern", (*PatDerefPattern)(nil), ""},
		{"Constant", (*PatConstant)(nil), ""},
		{"Range", (*PatRange)(nil), ""},
		{"Slice", (*PatSlice)(nil), ""},
		{"Array", (*PatArray)(nil), ""},
		{"Or", (*PatOr)(nil), ""},
		{"Guard", (*PatGuard)(nil), ""},
		{"Never", (*PatNever)(nil), ""},
		{"Error", (*PatError)(nil), ""},
	}},
	{"rustc_middle/src/thir.rs", "StmtKind", "isStmtKind", []variant{
		{"Expr", (*StmtExpr)(nil), ""},
		{"Let", (*StmtLet)(nil), ""},
	}},
	{"rustc_middle/src/thir.rs", "InlineAsmOperand", "isAsmOperand", []variant{
		{"In", (*AsmIn)(nil), ""},
		{"Out", (*AsmOut)(nil), ""},
		{"InOut", (*AsmInOut)(nil), ""},
		{"SplitInOut", (*AsmSplitInOut)(nil), ""},
		{"Const", (*AsmConst)(nil), ""},
		{"SymFn", (*AsmSymFn)(nil), ""},
		{"SymStatic", (*AsmSymStatic)(nil), ""},
		{"Label", (*AsmLabel)(nil), ""},
	}},
	{"rustc_middle/src/thir.rs", "AdtExprBase", "", []variant{
		{"None", AdtBaseNone, ""},
		{"Base", AdtBaseBase, ""},
		{"DefaultFields", AdtBaseDefaultFields, ""},
	}},
	{"rustc_middle/src/thir.rs", "BodyTy", "", []variant{
		{"Const", BodyConst, ""},
		{"Fn", BodyFn, ""},
		{"GlobalAsm", BodyGlobalAsm, ""},
	}},
	{"rustc_middle/src/thir.rs", "BlockSafety", "", []variant{
		{"Safe", BlockSafe, ""},
		{"BuiltinUnsafe", BlockBuiltinUnsafe, ""},
		{"ExplicitUnsafe", BlockExplicitUnsafe, ""},
	}},
	{"rustc_middle/src/thir.rs", "LogicalOp", "", []variant{
		{"And", LogicalAnd, ""},
		{"Or", LogicalOr, ""},
	}},
	{"rustc_middle/src/thir.rs", "DerefPatBorrowMode", "", []variant{
		{"Borrow", ty.DerefPatBorrow, ""},
		{"Box", ty.DerefPatBox, ""},
	}},
	{"rustc_middle/src/thir.rs", "PatRangeBoundary", "", []variant{
		{"Finite", BoundaryFinite, ""},
		{"NegInfinity", BoundaryNegInfinity, ""},
		{"PosInfinity", BoundaryPosInfinity, ""},
	}},
	{"rustc_middle/src/ty/adjustment.rs", "PointerCoercion", "", []variant{
		{"ReifyFnPointer", ty.ReifyFnPointer, ""},
		{"UnsafeFnPointer", ty.UnsafeFnPointer, ""},
		{"ClosureFnPointer", ty.ClosureFnPointer, ""},
		{"MutToConstPointer", ty.MutToConstPointer, ""},
		{"ArrayToPointer", ty.ArrayToPointer, ""},
		{"Unsize", ty.Unsize, ""},
	}},
	{"rustc_middle/src/ty/adjustment.rs", "Adjust", "", []variant{
		{"NeverToAny", ty.AdjustNeverToAny, ""},
		{"Deref", ty.AdjustDeref, ""},
		{"Borrow", ty.AdjustBorrow, ""},
		{"Pointer", ty.AdjustPointer, ""},
		{"GenericReborrow", ty.AdjustGenericReborrow, ""},
	}},
	{"rustc_middle/src/ty/adjustment.rs", "DerefAdjustKind", "", []variant{
		{"Builtin", ty.DerefBuiltin, ""},
		{"Overloaded", ty.DerefOverloaded, ""},
		{"Pin", ty.DerefPin, ""},
	}},
	{"rustc_middle/src/ty/adjustment.rs", "AllowTwoPhase", "", []variant{
		{"Yes", ty.AutoBorrowMutTwoPhase, ""},
		{"No", ty.AutoBorrowMut, ""},
	}},
	{"rustc_middle/src/ty/adjustment.rs", "AutoBorrowMutability", "", []variant{
		{"Mut", ty.AutoBorrowMut, ""},
		{"Not", ty.AutoBorrowNot, ""},
	}},
	{"rustc_middle/src/ty/adjustment.rs", "AutoBorrow", "", []variant{
		{"Ref", ty.AutoBorrowRef, ""},
		{"RawPtr", ty.AutoBorrowRawPtr, ""},
		{"Pin", ty.AutoBorrowPin, ""},
	}},
	{"rustc_middle/src/ty/adjustment.rs", "CustomCoerceUnsized", "", []variant{
		{"Struct", ty.CustomCoerceUnsized{}, ""},
	}},
	{"rustc_middle/src/ty/adjustment.rs", "PatAdjust", "", []variant{
		{"BuiltinDeref", ty.PatBuiltinDeref, ""},
		{"OverloadedDeref", ty.PatOverloadedDeref, ""},
		{"PinDeref", ty.PatPinDeref, ""},
	}},
	{"rustc_middle/src/hir/place.rs", "PlaceBase", "", []variant{
		{"Rvalue", ty.PlaceRvalue, ""},
		{"StaticItem", ty.PlaceStaticItem, ""},
		{"Local", ty.PlaceLocal, ""},
		{"Upvar", ty.PlaceUpvar, ""},
	}},
	{"rustc_middle/src/hir/place.rs", "ProjectionKind", "", []variant{
		{"Deref", ty.ProjDeref, ""},
		{"Field", ty.ProjField, ""},
		{"Index", ty.ProjIndex, ""},
		{"Subslice", ty.ProjSubslice, ""},
		{"OpaqueCast", ty.ProjOpaqueCast, ""},
		{"UnwrapUnsafeBinder", ty.ProjUnwrapUnsafeBinder, ""},
	}},
	{"rustc_middle/src/ty/closure.rs", "UpvarCapture", "", []variant{
		{"ByRef", ty.CaptureByRef, ""},
		{"ByUse", ty.CaptureByUse, ""},
		{"ByValue", ty.CaptureByValue, ""},
	}},
	{"rustc_middle/src/ty/closure.rs", "BorrowKind", "", []variant{
		{"Immutable", ty.BorrowImmutable, ""},
		{"UniqueImmutable", ty.BorrowUniqueImmutable, ""},
		{"Mutable", ty.BorrowMutable, ""},
	}},
	{"rustc_middle/src/ty/typeck_results.rs", "SplattedDef", "", []variant{
		{"FnDef", ty.SplattedFnDef, ""},
		{"FnPtr", ty.SplattedFnPtr, ""},
	}},
	{"rustc_middle/src/ty/typeck_results.rs", "UserTypeKind", "", []variant{
		{"Ty", nil, "user type annotations only feed borrowck"},
		{"TypeOf", nil, "user type annotations only feed borrowck"},
	}},
	{"rustc_middle/src/middle/region.rs", "ScopeData", "", []variant{
		{"Node", ScopeNode, ""},
		{"CallSite", ScopeCallSite, ""},
		{"Arguments", ScopeArguments, ""},
		{"Destruction", ScopeDestruction, ""},
		{"IfThen", ScopeIfThen, ""},
		{"IfThenRescope", ScopeIfThenRescope, ""},
		{"MatchGuard", ScopeMatchGuard, ""},
		{"Remainder", ScopeRemainder, ""},
	}},
}

// omittedFields documents struct fields of the ported types that are not
// modelled.
var omittedFields = map[string]string{
	"Thir.loop_hint_attrs": "unroll hints only matter to LLVM",
	"AdtExpr.user_ty, NonHirLiteral.user_ty, ZstLiteral.user_ty, NamedConst.user_ty, *TypeAscription.user_ty": "user types only feed borrowck",
	"ClosureExpr.fake_reads":                            "fake reads only feed borrowck",
	"StaticRef.alloc_id":                                "MIR building creates the static's allocation",
	"InlineAsmOperand::Const.value":                     "kept as the unevaluated anon const (def, args, ty), not a mir::Const",
	"Pat.extra (PatExtra: expanded_const, ascriptions)": "diagnostics (check_match) and borrowck only",
	"TypeckResults.user_provided_types/sigs":            "borrowck only",
	"TypeckResults.rust_2024_migration_desugared_pats, closure_kind_origins, used_trait_imports, tainted_by_errors": "lints/diagnostics only",
	"TypeckResults.closure_fake_reads, potentially_region_dependent_goals":                                          "borrowck only",
	"TypeckResults.coroutine_stalled_predicates":                                                                    "only re-checked for errors (check_coroutine_obligations)",
	"TypeckResults.closure_size_eval, transmutes_to_check, offloads_to_check":                                       "profiling/late checks only",
	"ScopeTree.backwards_incompatible_scope, TempLifetime.backwards_incompatible":                                   "lint only",
}

// goVariants returns the type names with the marker method iface declared
// in this package's non-test sources.
func goVariants(t *testing.T, iface string) []string {
	t.Helper()
	fset := token.NewFileSet()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, f, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range file.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok || fd.Recv == nil || fd.Name.Name != iface {
				continue
			}
			if star, ok := fd.Recv.List[0].Type.(*ast.StarExpr); ok {
				out = append(out, star.X.(*ast.Ident).Name)
			}
		}
	}
	sort.Strings(out)
	return out
}

var rustVariantRe = regexp.MustCompile(`^    ([A-Z][A-Za-z0-9]*)\b`)

// rustVariants extracts the variant names of `pub enum name` from a rustc
// source file.
func rustVariants(t *testing.T, src, name string) []string {
	t.Helper()
	lines := strings.Split(src, "\n")
	start := -1
	for i, l := range lines {
		if strings.HasPrefix(l, "pub enum "+name+" ") || strings.HasPrefix(l, "pub enum "+name+"<") {
			start = i
			break
		}
	}
	if start < 0 {
		t.Fatalf("enum %s not found", name)
	}
	var out []string
	for _, l := range lines[start+1:] {
		if strings.HasPrefix(l, "}") {
			break
		}
		if m := rustVariantRe.FindStringSubmatch(l); m != nil {
			out = append(out, m[1])
		}
	}
	return out
}

func TestVariantCoverage(t *testing.T) {
	refRoot := filepath.Join("..", "..", "..", "..", "..", "..", "..", "ref", "rust", "compiler")
	for _, ec := range coverage {
		var listed []string
		for _, v := range ec.variants {
			listed = append(listed, v.rust)
			if (v.model == nil) == (v.omitted == "") {
				t.Errorf("%s::%s must be modelled xor omitted with a reason", ec.enum, v.rust)
			}
		}
		if src, err := os.ReadFile(filepath.Join(refRoot, ec.file)); err == nil {
			want := rustVariants(t, string(src), ec.enum)
			if !slices.Equal(listed, want) {
				t.Errorf("%s (%s): table %v, rustc %v", ec.enum, ec.file, listed, want)
			}
		} else {
			t.Logf("rustc sources not found (%v); checking the Go side only", err)
		}
		if ec.iface == "" {
			continue
		}
		var modelled []string
		for _, v := range ec.variants {
			if v.model != nil {
				modelled = append(modelled, reflect.TypeOf(v.model).Elem().Name())
			}
		}
		sort.Strings(modelled)
		if got := goVariants(t, ec.iface); !slices.Equal(got, modelled) {
			t.Errorf("%s: Go types %v, table %v", ec.enum, got, modelled)
		}
	}
	for f, why := range omittedFields {
		if why == "" {
			t.Errorf("omitted field %s needs a reason", f)
		}
	}
}
