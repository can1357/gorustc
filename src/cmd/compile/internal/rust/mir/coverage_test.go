package mir

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// omitted marks a rustc variant that is intentionally not modelled.
func omitted(reason string) string { return "omitted: " + reason }

const borrowckOnly = "borrowck-only; the MIR builder must not emit it"

// coverage maps each enum of rustc_middle/src/mir/syntax.rs (at f5cedb83a)
// to its variants and how they are modelled here.
var coverage = map[string]map[string]string{
	"StatementKind": {
		"Assign": "StmtAssign", "SetDiscriminant": "StmtSetDiscriminant", "StorageLive": "StmtStorageLive",
		"StorageDead": "StmtStorageDead", "Intrinsic": "StmtIntrinsic", "ConstEvalCounter": "StmtConstEvalCounter", "Nop": "StmtNop",
		"FakeRead":                     omitted(borrowckOnly),
		"PlaceMention":                 omitted(borrowckOnly),
		"AscribeUserType":              omitted(borrowckOnly),
		"Coverage":                     omitted("coverage instrumentation is not supported"),
		"BackwardIncompatibleDropHint": omitted("edition-2024 drop-order lint only"),
	},
	"TerminatorKind": {
		"Goto": "Goto", "SwitchInt": "SwitchInt", "UnwindResume": "UnwindResume", "UnwindTerminate": "UnwindTerminate",
		"Return": "Return", "Unreachable": "Unreachable", "Drop": "Drop", "Call": "Call", "TailCall": "TailCall",
		"Assert": "Assert", "Yield": "Yield", "CoroutineDrop": "CoroutineDrop", "InlineAsm": "InlineAsm",
		"FalseEdge":   omitted(borrowckOnly),
		"FalseUnwind": omitted(borrowckOnly),
	},
	"Rvalue": {
		"Use": "Use", "Repeat": "Repeat", "Ref": "Ref", "ThreadLocalRef": "ThreadLocalRef", "RawPtr": "RawPtr", "Cast": "Cast",
		"BinaryOp": "BinaryOp", "UnaryOp": "UnaryOp", "Discriminant": "Discriminant", "Aggregate": "Aggregate",
		"CopyForDeref": "CopyForDeref", "WrapUnsafeBinder": "WrapUnsafeBinder", "Reborrow": "Reborrow",
	},
	"CastKind": {
		"PointerExposeProvenance": "CastPointerExposeProvenance", "PointerWithExposedProvenance": "CastPointerWithExposedProvenance",
		"PointerCoercion": "CastPointerCoercion", "IntToInt": "CastIntToInt", "FloatToInt": "CastFloatToInt",
		"FloatToFloat": "CastFloatToFloat", "IntToFloat": "CastIntToFloat", "PtrToPtr": "CastPtrToPtr", "FnPtrToPtr": "CastFnPtrToPtr",
		"Transmute": "CastTransmute", "BoxDerefTransmute": "CastBoxDerefTransmute", "Subtype": "CastSubtype",
	},
	"CoercionSource": {"AsCast": "CoercionAsCast", "Implicit": "CoercionImplicit"},
	"BinOp": {
		"Add": "BinAdd", "AddUnchecked": "BinAddUnchecked", "AddWithOverflow": "BinAddWithOverflow", "Sub": "BinSub",
		"SubUnchecked": "BinSubUnchecked", "SubWithOverflow": "BinSubWithOverflow", "Mul": "BinMul", "MulUnchecked": "BinMulUnchecked",
		"MulWithOverflow": "BinMulWithOverflow", "Div": "BinDiv", "Rem": "BinRem", "BitXor": "BinBitXor", "BitAnd": "BinBitAnd",
		"BitOr": "BinBitOr", "Shl": "BinShl", "ShlUnchecked": "BinShlUnchecked", "Shr": "BinShr", "ShrUnchecked": "BinShrUnchecked",
		"Eq": "BinEq", "Lt": "BinLt", "Le": "BinLe", "Ne": "BinNe", "Ge": "BinGe", "Gt": "BinGt", "Cmp": "BinCmp", "Offset": "BinOffset",
	},
	"UnOp": {"Not": "UnNot", "Neg": "UnNeg", "PtrMetadata": "UnPtrMetadata"},
	"AggregateKind": {
		"Array": "AggArray", "Tuple": "AggTuple", "Adt": "AggAdt", "Closure": "AggClosure", "Coroutine": "AggCoroutine",
		"CoroutineClosure": "AggCoroutineClosure", "RawPtr": "AggRawPtr",
	},
	"ProjectionElem": {
		"Deref": "ProjDeref", "Field": "ProjField", "Index": "ProjIndex", "ConstantIndex": "ProjConstantIndex",
		"Subslice": "ProjSubslice", "Downcast": "ProjDowncast", "OpaqueCast": "ProjOpaqueCast",
		"UnwrapUnsafeBinder": "ProjUnwrapUnsafeBinder", "PhantomDeref": "ProjPhantomDeref",
	},
	"Operand":               {"Copy": "OpCopy", "Move": "OpMove", "Constant": "OpConstant", "RuntimeChecks": "OpRuntimeChecks"},
	"RuntimeChecks":         {"UbChecks": "UbChecks", "ContractChecks": "ContractChecks", "OverflowChecks": "OverflowChecks"},
	"NonDivergingIntrinsic": {"Assume": "IntrinsicAssume", "CopyNonOverlapping": "IntrinsicCopyNonOverlapping"},
	"AssertKind": {
		"BoundsCheck": "AssertBoundsCheck", "Overflow": "AssertOverflow", "OverflowNeg": "AssertOverflowNeg",
		"DivisionByZero": "AssertDivisionByZero", "RemainderByZero": "AssertRemainderByZero",
		"ResumedAfterReturn": "AssertResumedAfterReturn", "ResumedAfterPanic": "AssertResumedAfterPanic",
		"ResumedAfterDrop": "AssertResumedAfterDrop", "MisalignedPointerDereference": "AssertMisalignedPointerDereference",
		"NullPointerDereference": "AssertNullPointerDereference", "NullReferenceConstructed": "AssertNullReferenceConstructed",
		"InvalidEnumConstruction": "AssertInvalidEnumConstruction",
	},
	"UnwindAction": {
		"Continue": "UnwindContinue", "Unreachable": "UnwindUnreachable", "Terminate": "UnwindTerminateAction", "Cleanup": "UnwindCleanup",
	},
	"UnwindTerminateReason": {"Abi": "TerminateAbi", "InCleanup": "TerminateInCleanup"},
	"CallSource": {
		"OverloadedOperator": "CallOverloadedOperator", "MatchCmp": "CallMatchCmp", "Misc": "CallMisc", "Use": "CallUse", "Normal": "CallNormal",
	},
	"InlineAsmMacro": {"Asm": "AsmMacroAsm", "NakedAsm": "AsmMacroNakedAsm"},
	"InlineAsmOperand": {
		"In": "AsmOpIn", "Out": "AsmOpOut", "InOut": "AsmOpInOut", "Const": "AsmOpConst", "SymFn": "AsmOpSymFn",
		"SymStatic": "AsmOpSymStatic", "Label": "AsmOpLabel",
	},
	"BorrowKind": {
		"Shared": "BorrowShared", "Mut": "BorrowMut (two-phase and closure-capture borrows are plain Mut)",
		"Fake": omitted(borrowckOnly),
	},
	"MutBorrowKind": {
		"Default": "BorrowMut", "TwoPhaseBorrow": omitted("two-phase activation is a borrowck concern"),
		"ClosureCapture": omitted("diagnostics only"),
	},
	"FakeBorrowKind": {"Shallow": omitted(borrowckOnly), "Deep": omitted(borrowckOnly)},
	"RawPtrKind":     {"Mut": "RawPtrMut", "Const": "RawPtrConst", "FakeForPtrMetadata": "RawPtrFakeForPtrMetadata"},
	"WithRetag":      {"Yes": "Use.NoRetag=false", "No": "Use.NoRetag=true"},
	"MirPhase":       {"Built": "PhaseBuilt", "Analysis": "PhaseAnalysis*", "Runtime": "PhaseRuntime*"},
	"AnalysisPhase":  {"Initial": "PhaseAnalysisInitial", "PostCleanup": "PhaseAnalysisPostCleanup"},
	"RuntimePhase":   {"Initial": "PhaseRuntimeInitial", "PostCleanup": "PhaseRuntimePostCleanup", "Optimized": "PhaseRuntimeOptimized"},
	"FakeReadCause": {
		"ForMatchGuard": omitted(borrowckOnly), "ForMatchedPlace": omitted(borrowckOnly), "ForGuardBinding": omitted(borrowckOnly),
		"ForLet": omitted(borrowckOnly), "ForIndex": omitted(borrowckOnly),
	},
	"BackwardIncompatibleDropReason": {"Edition2024": omitted("lint only")},
	"AssignOp": {
		"AddAssign": omitted(assignOp), "SubAssign": omitted(assignOp), "MulAssign": omitted(assignOp), "DivAssign": omitted(assignOp),
		"RemAssign": omitted(assignOp), "BitXorAssign": omitted(assignOp), "BitAndAssign": omitted(assignOp),
		"BitOrAssign": omitted(assignOp), "ShlAssign": omitted(assignOp), "ShrAssign": omitted(assignOp),
	},
}

const assignOp = "THIR-level operator; THIR uses hir.AssignOpKind and mirbuild maps it to BinOp"

// TestCoverageNames checks that the modelled names exist with the rustc
// variant names their Name methods report.
func TestCoverageNames(t *testing.T) {
	for i, n := range statementKindNames {
		if _, ok := coverage["StatementKind"][n]; !ok || StatementKind(i).Name() != n {
			t.Errorf("statement kind %s", n)
		}
	}
	terms := []TerminatorKind{&Goto{}, &SwitchInt{}, &UnwindResume{}, &UnwindTerminate{}, &Return{}, &Unreachable{}, &Drop{},
		&Call{}, &TailCall{}, &Assert{}, &Yield{}, &CoroutineDrop{}, &InlineAsm{}}
	for _, k := range terms {
		if coverage["TerminatorKind"][k.Name()] != k.Name() {
			t.Errorf("terminator %s", k.Name())
		}
	}
	for i, n := range binOpNames {
		if coverage["BinOp"][n] != "Bin"+n || BinOp(i).Name() != n {
			t.Errorf("binop %s", n)
		}
	}
	for i, n := range castKindNames {
		if coverage["CastKind"][n] != "Cast"+n || CastKindTag(i).Name() != n {
			t.Errorf("cast kind %s", n)
		}
	}
	for i := UnNot; i <= UnPtrMetadata; i++ {
		if coverage["UnOp"][i.Name()] != "Un"+i.Name() {
			t.Errorf("unop %s", i.Name())
		}
	}
	if len(coverage["ProjectionElem"]) != int(ProjPhantomDeref)+1 || len(coverage["AggregateKind"]) != int(AggRawPtr)+1 ||
		len(coverage["AssertKind"]) != int(AssertInvalidEnumConstruction)+1 || len(coverage["Rvalue"]) != 13 {
		t.Errorf("coverage table sizes disagree with the Go enums")
	}
}

// TestCoverageAgainstRustc parses the reference syntax.rs (when the rustc
// checkout is present) and checks that every variant of every enum is in
// the coverage table.
func TestCoverageAgainstRustc(t *testing.T) {
	src, err := os.ReadFile("../../../../../../../ref/rust/compiler/rustc_middle/src/mir/syntax.rs")
	if err != nil {
		t.Skip("rustc reference checkout not available")
	}
	enumRe := regexp.MustCompile(`^pub enum (\w+)`)
	variantRe := regexp.MustCompile(`^    ([A-Z]\w*)\b`)
	var cur string
	found := map[string]map[string]bool{}
	for _, line := range strings.Split(string(src), "\n") {
		if m := enumRe.FindStringSubmatch(line); m != nil {
			cur = m[1]
			found[cur] = map[string]bool{}
			continue
		}
		if line == "}" {
			cur = ""
			continue
		}
		if cur == "" {
			continue
		}
		if m := variantRe.FindStringSubmatch(line); m != nil {
			found[cur][m[1]] = true
		}
	}
	for enum, vs := range found {
		table, ok := coverage[enum]
		if !ok {
			t.Errorf("enum %s of syntax.rs is not in the coverage table", enum)
			continue
		}
		for v := range vs {
			if _, ok := table[v]; !ok {
				t.Errorf("%s::%s is neither modelled nor listed as omitted", enum, v)
			}
		}
		for v := range table {
			if !vs[v] {
				t.Errorf("coverage table lists %s::%s which syntax.rs does not have", enum, v)
			}
		}
	}
}
