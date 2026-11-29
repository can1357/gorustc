package builtinmac

import "cmd/compile/internal/rust/syntax"

// formatAsmBuiltins returns the builtins of format.rs, asm.rs and assert.rs
// under the names rustc's `register_builtin_macros` gives them.
func formatAsmBuiltins() []*Builtin {
	bang := func(name string, f BangExpander) *Builtin {
		return &Builtin{Name: name, Kind: BuiltinBang, Bang: f}
	}
	return []*Builtin{
		bang("asm", expandAsmExpr(syntax.AsmMacroAsm)),
		bang("assert", expandAssert),
		bang("const_format_args", expandFormatArgs),
		bang("format_args", expandFormatArgs),
		bang("format_args_nl", expandFormatArgsNl),
		bang("global_asm", expandGlobalAsm),
		bang("naked_asm", expandAsmExpr(syntax.AsmMacroNakedAsm)),
	}
}
