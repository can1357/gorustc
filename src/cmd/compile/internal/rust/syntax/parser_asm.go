package syntax

import (
	"cmd/compile/internal/rust/base"
)

// This file ports rustc_parse::parser::{asm, cfg_select}: the argument
// grammar of `asm!`/`global_asm!`/`naked_asm!` and the right-hand side of a
// `cfg_select!` branch. The builtin macros validate and lower the results.

// AsmArgKind is the tag of an AsmArg.
type AsmArgKind uint8

const (
	AsmArgTemplate AsmArgKind = iota
	AsmArgOperand
	AsmArgOptions
	AsmArgClobberAbi
)

// AsmArg is one syntactically valid, unvalidated asm macro argument.
// Fields per kind: Template: Template. Operand: Name (Name "" when
// unnamed), Operand. Options: Options. ClobberAbi: ClobberAbis.
type AsmArg struct {
	Kind        AsmArgKind
	Attrs       []*Attribute
	Span        base.Span
	Template    *Expr
	Name        base.Ident
	Operand     *InlineAsmOperand
	Options     []AsmOption
	ClobberAbis []InlineAsmClobberAbi
}

// AsmOption is one entry of `options(...)`.
type AsmOption struct {
	Symbol string
	Span   base.Span
	// Options has only this option's bit set.
	Options InlineAsmOptions
	// SpanWithComma includes a following comma.
	SpanWithComma base.Span
}

var asmOptionTable = [...]struct {
	name string
	opt  InlineAsmOptions
}{
	{"pure", AsmPure}, {"nomem", AsmNomem}, {"readonly", AsmReadonly},
	{"preserves_flags", AsmPreservesFlags}, {"noreturn", AsmNoreturn}, {"nostack", AsmNostack},
	{"may_unwind", AsmMayUnwind}, {"att_syntax", AsmAttSyntax}, {"raw", AsmRaw},
}

// ParseAsmArgs parses the arguments of an asm macro invocation (rustc's
// parse_asm_args); sp is the invocation span for the missing-template
// error.
func ParseAsmArgs(p *Parser, sp base.Span, asmMacro AsmMacro) (args []AsmArg, err error) {
	defer p.catch(&err)
	if p.token.Kind == TokEOF {
		p.fail(sp, "requires at least a template string argument")
	}
	attrs := p.parseOuterAttributes()
	first := p.parseExpr()
	args = append(args, AsmArg{Kind: AsmArgTemplate, Attrs: attrs, Span: first.Span, Template: first})
	allowTemplates := true
	for p.token.Kind != TokEOF {
		if !p.eat(TokComma) {
			p.fail(p.token.Span, "expected token: `,`")
		}
		if p.token.Kind == TokEOF {
			break
		}
		attrs := p.parseOuterAttributes()
		start := p.token.Span
		if p.eatKeyword("clobber_abi") {
			allowTemplates = false
			abis := p.parseClobberAbi()
			args = append(args, AsmArg{Kind: AsmArgClobberAbi, Attrs: attrs, Span: start.To(p.prevToken.Span), ClobberAbis: abis})
			continue
		}
		if p.eatKeyword("options") {
			allowTemplates = false
			opts := p.parseAsmOptions()
			args = append(args, AsmArg{Kind: AsmArgOptions, Attrs: attrs, Span: start.To(p.prevToken.Span), Options: opts})
			continue
		}
		var name base.Ident
		if p.token.IsIdent() && p.lookAhead(1).Kind == TokEq {
			name, _, _ = p.token.Ident()
			p.bump()
			p.expect(TokEq)
			allowTemplates = false
		}
		if op := p.parseAsmOperand(asmMacro); op != nil {
			allowTemplates = false
			args = append(args, AsmArg{Kind: AsmArgOperand, Attrs: attrs, Span: start.To(p.prevToken.Span), Name: name, Operand: op})
			continue
		}
		if !allowTemplates {
			p.unexpected()
		}
		tmpl := p.parseExpr()
		switch k := tmpl.Kind.(type) {
		case *ExprLit:
			if k.Lit.Kind != LitStr && k.Lit.Kind != LitStrRaw {
				p.fail(tmpl.Span, "%s", asmExpectedOther(asmMacro))
			}
		case *MacCall:
		default:
			p.fail(tmpl.Span, "%s", asmExpectedOther(asmMacro))
		}
		args = append(args, AsmArg{Kind: AsmArgTemplate, Attrs: attrs, Span: tmpl.Span, Template: tmpl})
	}
	return args, nil
}

func (p *Parser) eatOperandKeyword(kw string, m AsmMacro) bool {
	if !p.token.IsKeyword(kw) {
		return false
	}
	if m != AsmMacroAsm {
		p.fail(p.token.Span, "the `%s` operand cannot be used with `%s!`", kw, m.MacroName())
	}
	p.bump()
	return true
}

func (p *Parser) parseAsmOperand(m AsmMacro) *InlineAsmOperand {
	noUnderscoreInput := func() {
		if p.token.IsKeyword(KwUnderscore) {
			p.fail(p.token.Span, "_ cannot be used for input operands")
		}
	}
	optOut := func() *Expr {
		if p.eatKeyword(KwUnderscore) {
			return nil
		}
		return p.parseExpr()
	}
	switch {
	case p.eatOperandKeyword(KwIn, m):
		reg := p.parseAsmReg()
		noUnderscoreInput()
		return &InlineAsmOperand{Kind: AsmOperandIn, Reg: reg, Expr: p.parseExpr()}
	case p.eatOperandKeyword("out", m):
		reg := p.parseAsmReg()
		return &InlineAsmOperand{Kind: AsmOperandOut, Reg: reg, Expr: optOut()}
	case p.eatOperandKeyword("lateout", m):
		reg := p.parseAsmReg()
		return &InlineAsmOperand{Kind: AsmOperandOut, Reg: reg, Expr: optOut(), Late: true}
	case p.token.IsKeyword("inout") || p.token.IsKeyword("inlateout"):
		late := p.token.str() == "inlateout"
		p.eatOperandKeyword(p.token.str(), m)
		reg := p.parseAsmReg()
		noUnderscoreInput()
		e := p.parseExpr()
		if p.eat(TokFatArrow) {
			return &InlineAsmOperand{Kind: AsmOperandSplitInOut, Reg: reg, Expr: e, OutExpr: optOut(), Late: late}
		}
		return &InlineAsmOperand{Kind: AsmOperandInOut, Reg: reg, Expr: e, Late: late}
	case p.eatOperandKeyword("label", m):
		return &InlineAsmOperand{Kind: AsmOperandLabel, Block: p.parseBlock()}
	case p.eatKeyword(KwConst):
		return &InlineAsmOperand{Kind: AsmOperandConst, AnonConst: p.parseExprAnonConst()}
	case p.eatKeyword("sym"):
		e := p.parseExpr()
		pe, ok := e.Kind.(*ExprPath)
		if !ok {
			p.fail(e.Span, "expected a path for argument to `sym`")
		}
		return &InlineAsmOperand{Kind: AsmOperandSym, Sym: &InlineAsmSym{QSelf: pe.QSelf, Path: pe.Path}}
	}
	return nil
}

func (p *Parser) parseAsmOptions() []AsmOption {
	p.expect(TokOpenParen)
	var opts []AsmOption
	for !p.eat(TokCloseParen) {
		found := false
		for _, o := range asmOptionTable {
			if p.eatKeyword(o.name) {
				sp := p.prevToken.Span
				swc := sp
				if p.token.Kind == TokComma {
					swc = sp.To(p.token.Span)
				}
				opts = append(opts, AsmOption{Symbol: o.name, Span: sp, Options: o.opt, SpanWithComma: swc})
				found = true
				break
			}
		}
		if !found {
			p.unexpected()
		}
		if p.eat(TokCloseParen) {
			break
		}
		p.expect(TokComma)
	}
	return opts
}

func (p *Parser) parseClobberAbi() []InlineAsmClobberAbi {
	p.expect(TokOpenParen)
	if p.eat(TokCloseParen) {
		p.fail(p.token.Span, "at least one abi must be provided as an argument to `clobber_abi`")
	}
	var abis []InlineAsmClobberAbi
	for !p.eat(TokCloseParen) {
		s, ok := p.parseStrLit()
		if !ok {
			p.fail(p.token.Span, "expected string literal")
		}
		abis = append(abis, InlineAsmClobberAbi{Abi: s.SymbolUnescaped, Span: s.Span})
		if p.eat(TokCloseParen) {
			break
		}
		p.expect(TokComma)
	}
	return abis
}

func (p *Parser) parseAsmReg() InlineAsmRegOrRegClass {
	p.expect(TokOpenParen)
	var r InlineAsmRegOrRegClass
	switch {
	case p.token.Kind == TokIdent && p.token.IdentKind() == IdentNormal:
		r = InlineAsmRegOrRegClass{IsClass: true, Name: p.token.str()}
	case p.token.Kind == TokLiteral && p.token.Lit().Kind == LitStr:
		r = InlineAsmRegOrRegClass{Name: p.token.Lit().Symbol}
	default:
		p.fail(p.token.Span, "expected register class or explicit register")
	}
	p.bump()
	p.expect(TokCloseParen)
	return r
}

// ParseCfgSelectBranchRHS parses the right-hand side of a `cfg_select!`
// branch: a braced group (its inner tokens are returned) or an expression
// (its tokens are returned), with rustc's comma rules.
func (p *Parser) ParseCfgSelectBranchRHS() (ts TokenStream, err error) {
	defer p.catch(&err)
	if p.token.Kind == TokOpenBrace {
		tt := p.parseTokenTree()
		p.eat(TokComma)
		return tt.Group.Stream, nil
	}
	start := p.startCollect()
	e, _ := p.parseExprResAfterAttrs(resStmtExpr, attrWrapper{start: start})
	ts = p.collectFrom(start, e.Span)
	if !ExprIsComplete(e) && p.token.Kind != TokCloseBrace && p.token.Kind != TokEOF {
		p.expect(TokComma)
	} else {
		p.eat(TokComma)
	}
	return ts, nil
}

func asmExpectedOther(m AsmMacro) string {
	if m == AsmMacroAsm {
		return "expected operand, clobber_abi, options, or additional template string"
	}
	return "expected operand, options, or additional template string"
}
