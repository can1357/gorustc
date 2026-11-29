package builtinmac

import (
	"strings"
	"unicode/utf8"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/fmtparse"
	"cmd/compile/internal/rust/syntax"
)

// This file ports rustc_builtin_macros/src/asm.rs: `asm!`, `global_asm!`
// and `naked_asm!`. Argument parsing is syntax.ParseAsmArgs (rustc_parse's
// parser/asm.rs); here the arguments are validated and the templates are
// parsed into a syntax.InlineAsm. The x86 `.intel_syntax`/`.att_syntax`
// lints are dropped.

// asmGlobalOptions are the options `global_asm!` and `naked_asm!` accept
// (rustc's InlineAsmOptions::GLOBAL_OPTIONS / NAKED_OPTIONS).
const asmGlobalOptions = syntax.AsmAttSyntax | syntax.AsmRaw

// asmIsSupportedOption is rustc's `AsmMacro::is_supported_option`.
func asmIsSupportedOption(m syntax.AsmMacro, opt syntax.InlineAsmOptions) bool {
	if m == syntax.AsmMacroAsm {
		return true
	}
	return asmGlobalOptions&opt == opt
}

// validatedAsmArgs are the asm arguments after validation (rustc's
// ValidatedAsmArgs). Operand spans are in the operands' Span fields.
type validatedAsmArgs struct {
	templates []*syntax.Expr
	operands  []syntax.InlineAsmOperand
	// namedArgs maps operand names to operand indices; namedPos is the
	// inverse.
	namedArgs   map[string]int
	namedPos    map[int]string
	regArgs     []bool
	numRegArgs  int
	clobberAbis []syntax.InlineAsmClobberAbi
	options     syntax.InlineAsmOptions
	// optionsSpans are the spans of the (configured-in) `options(...)`
	// arguments.
	optionsSpans []base.Span
}

// isRegArg reports whether operand i uses an explicit register.
func (v *validatedAsmArgs) isRegArg(i int) bool { return i < len(v.regArgs) && v.regArgs[i] }

// parseAsmMacroArgs is rustc's asm.rs `parse_args`.
func parseAsmMacroArgs(cx *ExtCtxt, sp base.Span, ts syntax.TokenStream, m syntax.AsmMacro) (*validatedAsmArgs, error) {
	args, err := syntax.ParseAsmArgs(cx.NewParser(ts), sp, m)
	if err != nil {
		return nil, err
	}
	return validateAsmArgs(cx, m, args)
}

// asmOperandReg returns the register of operand kinds that have one
// (rustc's `InlineAsmOperand::reg`).
func asmOperandReg(op *syntax.InlineAsmOperand) (syntax.InlineAsmRegOrRegClass, bool) {
	switch op.Kind {
	case syntax.AsmOperandIn, syntax.AsmOperandOut, syntax.AsmOperandInOut, syntax.AsmOperandSplitInOut:
		return op.Reg, true
	}
	return syntax.InlineAsmRegOrRegClass{}, false
}

// isStrLitExpr reports a string literal expression (cooked or raw).
func isStrLitExpr(e *syntax.Expr) bool {
	l, ok := e.Kind.(*syntax.ExprLit)
	return ok && (l.Lit.Kind == syntax.LitStr || l.Lit.Kind == syntax.LitStrRaw)
}

// validateAsmArgs is rustc's `validate_asm_args`.
func validateAsmArgs(cx *ExtCtxt, m syntax.AsmMacro, args []syntax.AsmArg) (*validatedAsmArgs, error) {
	v := &validatedAsmArgs{namedArgs: map[string]int{}, namedPos: map[int]string{}}
	allowTemplates := true

	for i := range args {
		arg := &args[i]
		for _, attr := range arg.Attrs {
			if n, _ := attr.Name(); n != "cfg" && n != "cfg_attr" {
				return nil, errorf(attr.Span, "this attribute is not supported on assembly")
			}
		}
		// Skip arguments that are configured out.
		keep, err := cx.configureAttrs(arg.Attrs)
		if err != nil {
			return nil, err
		}
		if !keep {
			continue
		}

		switch arg.Kind {
		case syntax.AsmArgTemplate:
			// The error for the first template is delayed.
			if !allowTemplates {
				if _, isMac := arg.Template.Kind.(*syntax.MacCall); !isMac && !isStrLitExpr(arg.Template) {
					if m == syntax.AsmMacroAsm {
						return nil, errorf(arg.Template.Span, "expected operand, clobber_abi, options, or additional template string")
					}
					return nil, errorf(arg.Template.Span, "expected operand, options, or additional template string")
				}
			}
			v.templates = append(v.templates, arg.Template)

		case syntax.AsmArgOperand:
			allowTemplates = false
			op := *arg.Operand
			op.Span = arg.Span
			reg, hasReg := asmOperandReg(&op)
			explicitReg := hasReg && !reg.IsClass
			slot := len(v.operands)
			v.operands = append(v.operands, op)

			switch {
			case explicitReg:
				if arg.Name.Name != "" {
					return nil, errorf(arg.Span, "explicit register arguments cannot have names")
				}
				for len(v.regArgs) <= slot {
					v.regArgs = append(v.regArgs, false)
				}
				v.regArgs[slot] = true
				v.numRegArgs++
			case arg.Name.Name != "":
				if _, dup := v.namedArgs[arg.Name.Name]; dup {
					return nil, errorf(arg.Span, "duplicate argument named `%s`", arg.Name.Name)
				}
				v.namedArgs[arg.Name.Name] = slot
				v.namedPos[slot] = arg.Name.Name
			case len(v.namedArgs) != 0 || v.numRegArgs != 0:
				return nil, errorf(arg.Span, "positional arguments cannot follow named arguments or explicit register arguments")
			}

		case syntax.AsmArgOptions:
			allowTemplates = false
			for _, o := range arg.Options {
				switch {
				case !asmIsSupportedOption(m, o.Options):
					return nil, errorf(o.Span, "the `%s` option cannot be used with `%s!`", o.Symbol, m.MacroName())
				case v.options&o.Options == o.Options:
					return nil, errorf(o.Span, "the `%s` option was already provided", o.Symbol)
				default:
					v.options |= o.Options
				}
			}
			v.optionsSpans = append(v.optionsSpans, arg.Span)

		case syntax.AsmArgClobberAbi:
			allowTemplates = false
			switch len(arg.ClobberAbis) {
			case 0:
				base.Bugf("asm: empty clobber_abi")
			case 1:
				v.clobberAbis = append(v.clobberAbis, syntax.InlineAsmClobberAbi{Abi: arg.ClobberAbis[0].Abi, Span: arg.Span})
			default:
				v.clobberAbis = append(v.clobberAbis, arg.ClobberAbis...)
			}
		}
	}

	optionsSpan := func() base.Span { return v.optionsSpans[0] }
	if v.options&(syntax.AsmNomem|syntax.AsmReadonly) == syntax.AsmNomem|syntax.AsmReadonly {
		return nil, errorf(optionsSpan(), "the `nomem` and `readonly` options are mutually exclusive")
	}
	if v.options&(syntax.AsmPure|syntax.AsmNoreturn) == syntax.AsmPure|syntax.AsmNoreturn {
		return nil, errorf(optionsSpan(), "the `pure` and `noreturn` options are mutually exclusive")
	}
	if v.options&syntax.AsmPure != 0 && v.options&(syntax.AsmNomem|syntax.AsmReadonly) == 0 {
		return nil, errorf(optionsSpan(), "the `pure` option must be combined with either `nomem` or `readonly`")
	}

	haveRealOutput := false
	var outputsSp, regclassOutputs, labelsSp []base.Span
	for i := range v.operands {
		op := &v.operands[i]
		switch op.Kind {
		case syntax.AsmOperandOut, syntax.AsmOperandSplitInOut:
			outputsSp = append(outputsSp, op.Span)
			if op.Kind == syntax.AsmOperandOut {
				haveRealOutput = haveRealOutput || op.Expr != nil
			} else {
				haveRealOutput = haveRealOutput || op.OutExpr != nil
			}
			if op.Reg.IsClass {
				regclassOutputs = append(regclassOutputs, op.Span)
			}
		case syntax.AsmOperandInOut:
			outputsSp = append(outputsSp, op.Span)
			haveRealOutput = true
			if op.Reg.IsClass {
				regclassOutputs = append(regclassOutputs, op.Span)
			}
		case syntax.AsmOperandLabel:
			labelsSp = append(labelsSp, op.Span)
		}
	}
	if v.options&syntax.AsmPure != 0 && !haveRealOutput {
		return nil, errorf(optionsSpan(), "asm with the `pure` option must have at least one output")
	}
	if v.options&syntax.AsmNoreturn != 0 && len(outputsSp) != 0 && len(labelsSp) == 0 {
		return nil, errorf(outputsSp[0], "asm outputs are not allowed with the `noreturn` option")
	}
	if v.options&syntax.AsmMayUnwind != 0 && len(labelsSp) != 0 {
		return nil, errorf(labelsSp[0], "asm labels are not allowed with the `may_unwind` option")
	}

	if len(v.clobberAbis) != 0 {
		switch m {
		case syntax.AsmMacroGlobalAsm, syntax.AsmMacroNakedAsm:
			return nil, errorf(v.clobberAbis[0].Span, "`clobber_abi` cannot be used with `%s!`", m.MacroName())
		default:
			if len(regclassOutputs) != 0 {
				return nil, errorf(regclassOutputs[0], "asm with `clobber_abi` must specify explicit registers for outputs")
			}
		}
	}
	return v, nil
}

// expandPreparsedAsm is rustc's `expand_preparsed_asm`. It returns ErrRetry
// when a template is an unresolved macro call.
func expandPreparsedAsm(cx *ExtCtxt, m syntax.AsmMacro, args *validatedAsmArgs) (*syntax.InlineAsm, error) {
	var template []syntax.InlineAsmTemplatePiece
	// Register operands are implicitly used: they cannot be referenced in
	// the template.
	used := make([]bool, len(args.operands))
	for i := range used {
		used[i] = args.isRegArg(i)
	}
	lineSpans := make([]base.Span, 0, len(args.templates))
	curarg := 0
	templateStrs := make([]syntax.InlineAsmTemplateStr, 0, len(args.templates))

	for i, templateExpr := range args.templates {
		if i != 0 {
			template = append(template, syntax.InlineAsmTemplatePiece{String: "\n"})
		}

		templateSp := templateExpr.Span
		_, templateIsMacCall := templateExpr.Kind.(*syntax.MacCall)

		// spanInTemplate is the span inside templateSp of a range of the
		// template (the whole template for macro calls, where inner spans
		// are unreliable).
		spanInTemplate := func(r fmtparse.Range) base.Span {
			if templateIsMacCall {
				return templateSp
			}
			return fromInner(templateSp, r)
		}

		ts, err := cx.ExprToSpannedString(templateExpr, "asm template must be a string literal")
		if err != nil {
			return nil, err
		}
		templateStr, templateSpan := ts.Symbol, ts.Span

		snippet, hasSnippet := cx.sourceSnippet(templateSp)
		templateStrs = append(templateStrs, syntax.InlineAsmTemplateStr{Symbol: templateStr, Snippet: snippet, Span: templateSp})

		// Raw asm is not a format string.
		if args.options&syntax.AsmRaw != 0 {
			template = append(template, syntax.InlineAsmTemplatePiece{String: templateStr})
			for n := 1 + strings.Count(templateStr, "\n"); n > 0; n-- {
				lineSpans = append(lineSpans, templateSp)
			}
			continue
		}

		parser := fmtparse.New(templateStr, strStyleArg(ts.Style), snippet, hasSnippet, false, fmtparse.InlineAsm)
		parser.Curarg = curarg

		var unverified []fmtparse.Piece
		for {
			piece, ok := parser.Next()
			if !ok || len(parser.Errors) != 0 {
				break
			}
			unverified = append(unverified, piece)
		}
		if len(parser.Errors) != 0 {
			e := parser.Errors[0]
			return nil, errorf(spanInTemplate(e.Span), "invalid asm template string: %s", e.Description)
		}

		curarg = parser.Curarg

		argSpanIdx := 0
		for pi := range unverified {
			arg := unverified[pi].Arg
			if arg == nil {
				template = append(template, syntax.InlineAsmTemplatePiece{String: unverified[pi].Lit})
				continue
			}
			span := templateSp
			if argSpanIdx < len(parser.ArgPlaces) {
				span = fromInner(templateSpan, parser.ArgPlaces[argSpanIdx])
				argSpanIdx++
			}

			var operandIdx int
			switch arg.Position.Kind {
			case fmtparse.ArgumentIs, fmtparse.ArgumentImplicitlyIs:
				idx := arg.Position.Index
				_, named := args.namedPos[idx]
				if idx >= len(args.operands) || named || args.isRegArg(idx) {
					return nil, errorf(span, "invalid reference to argument at index %d", idx)
				}
				operandIdx = idx
			case fmtparse.ArgumentNamed:
				idx, ok := args.namedArgs[arg.Position.Name]
				if !ok {
					return nil, errorf(spanInTemplate(arg.PositionSpan), "there is no argument named `%s`", arg.Position.Name)
				}
				operandIdx = idx
			}

			var modifier rune
			if ty := arg.Format.Ty; ty != "" {
				r, n := utf8.DecodeRuneInString(ty)
				if n != len(ty) {
					sp := templateSp
					if arg.Format.TySpan != nil {
						sp = spanInTemplate(*arg.Format.TySpan)
					}
					return nil, errorf(sp, "asm template modifier must be a single character")
				}
				modifier = r
			}

			used[operandIdx] = true
			template = append(template, syntax.InlineAsmTemplatePiece{
				IsPlaceholder: true,
				OperandIdx:    operandIdx,
				Modifier:      modifier,
				Span:          span,
			})
		}

		if len(parser.LineSpans) == 0 {
			for n := 1 + strings.Count(templateStr, "\n"); n > 0; n-- {
				lineSpans = append(lineSpans, templateSp)
			}
		} else {
			for _, r := range parser.LineSpans {
				lineSpans = append(lineSpans, fromInner(templateSpan, r))
			}
		}
	}

	var unused []int
	for idx, u := range used {
		if !u {
			unused = append(unused, idx)
		}
	}
	switch len(unused) {
	case 0:
	case 1:
		if _, named := args.namedPos[unused[0]]; named {
			return nil, errorf(args.operands[unused[0]].Span, "named argument never used")
		}
		return nil, errorf(args.operands[unused[0]].Span, "argument never used")
	default:
		return nil, errorf(args.operands[unused[0]].Span, "multiple unused asm arguments")
	}

	return &syntax.InlineAsm{
		AsmMacro:     m,
		Template:     template,
		TemplateStrs: templateStrs,
		Operands:     args.operands,
		ClobberAbis:  args.clobberAbis,
		Options:      args.options,
		LineSpans:    lineSpans,
	}, nil
}

// expandAsmExpr expands `asm!` and `naked_asm!` (rustc's `expand_asm` and
// `expand_naked_asm`): an expression.
func expandAsmExpr(m syntax.AsmMacro) BangExpander {
	return func(cx *ExtCtxt, sp base.Span, ts syntax.TokenStream) (MacResult, error) {
		args, err := parseAsmMacroArgs(cx, sp, ts, m)
		if err != nil {
			return nil, err
		}
		asm, err := expandPreparsedAsm(cx, m, args)
		if err != nil {
			return nil, err
		}
		return EagerExpr(cx.Expr(sp, asm)), nil
	}
}

// expandGlobalAsm expands `global_asm!` (rustc's `expand_global_asm`): an
// item.
func expandGlobalAsm(cx *ExtCtxt, sp base.Span, ts syntax.TokenStream) (MacResult, error) {
	args, err := parseAsmMacroArgs(cx, sp, ts, syntax.AsmMacroGlobalAsm)
	if err != nil {
		return nil, err
	}
	asm, err := expandPreparsedAsm(cx, syntax.AsmMacroGlobalAsm, args)
	if err != nil {
		return nil, err
	}
	return EagerItems([]*syntax.Item{cx.Item(sp, nil, asm)}), nil
}
