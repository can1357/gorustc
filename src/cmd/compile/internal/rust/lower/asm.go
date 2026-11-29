package lower

import (
	"fmt"
	"strings"
	"sync"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/syntax"
)

// This file ports rustc_ast_lowering/src/asm.rs for x86_64. Registers and
// register classes stay names; only `clobber_abi` needs the register
// model (canonical names and overlaps of rustc_target::asm::x86).

func (lc *loweringContext) lowerInlineAsm(sp base.Span, asm *syntax.InlineAsm) *hir.InlineAsm {
	// Validate the clobber ABIs (x86_64 System V target: "C", "system" and
	// "sysv64" are SysV; "win64"/"efiapi" are Win64).
	type clobber struct {
		win  bool
		span base.Span
	}
	var clobbers []clobber
	seen := map[bool]bool{}
	for _, c := range asm.ClobberAbis {
		var win bool
		switch c.Abi {
		case "C", "system", "sysv64":
		case "win64", "efiapi":
			win = true
		default:
			base.Bugf("invalid ABI for `clobber_abi`: %q", c.Abi)
		}
		if seen[win] {
			base.Bugf("`%s` ABI specified multiple times", c.Abi)
		}
		seen[win] = true
		clobbers = append(clobbers, clobber{win, c.Span})
	}

	lowerReg := func(r syntax.InlineAsmRegOrRegClass) hir.InlineAsmRegOrRegClass {
		// Explicit registers carry their canonical name, as rustc's
		// InlineAsmReg does ("eax" is "ax").
		if !r.IsClass {
			if c, ok := canonX86Reg(r.Name); ok {
				return hir.InlineAsmRegOrRegClass{Name: c}
			}
		}
		return hir.InlineAsmRegOrRegClass{IsClass: r.IsClass, Name: r.Name}
	}
	ops := make([]hir.AsmOperandSpan, 0, len(asm.Operands))
	for i := range asm.Operands {
		op := &asm.Operands[i]
		var h hir.InlineAsmOperand
		switch op.Kind {
		case syntax.AsmOperandIn:
			h = alloc(lc.a.NewAsmIn(), hir.AsmIn{Reg: lowerReg(op.Reg), Expr: lc.lowerExpr(op.Expr)})
		case syntax.AsmOperandOut:
			o := alloc(lc.a.NewAsmOut(), hir.AsmOut{Reg: lowerReg(op.Reg), Late: op.Late})
			if op.Expr != nil {
				o.Expr = lc.lowerExpr(op.Expr)
			}
			h = o
		case syntax.AsmOperandInOut:
			h = alloc(lc.a.NewAsmInOut(), hir.AsmInOut{Reg: lowerReg(op.Reg), Late: op.Late, Expr: lc.lowerExpr(op.Expr)})
		case syntax.AsmOperandSplitInOut:
			o := alloc(lc.a.NewAsmSplitInOut(), hir.AsmSplitInOut{Reg: lowerReg(op.Reg), Late: op.Late, InExpr: lc.lowerExpr(op.Expr)})
			if op.OutExpr != nil {
				o.OutExpr = lc.lowerExpr(op.OutExpr)
			}
			h = o
		case syntax.AsmOperandConst:
			h = alloc(lc.a.NewAsmConst(), hir.AsmConst{AnonConst: lc.lowerConstBlock(op.AnonConst)})
		case syntax.AsmOperandSym:
			sym := op.Sym
			var static base.DefId
			if r, ok := lc.fullRes(sym.ID); ok && r.R.IsDef(base.DefStatic) {
				static = r.R.DefId
				qpath := lc.lowerQPath(sym.ID, sym.QSelf, &sym.Path, paramOptional, false, disallowed(posPath), nil)
				h = alloc(lc.a.NewAsmSymStatic(), hir.AsmSymStatic{QPath: qpath, DefId: static})
			} else {
				e := &syntax.Expr{ID: sym.ID, Kind: &syntax.ExprPath{QSelf: sym.QSelf, Path: sym.Path}, Span: op.Span}
				h = alloc(lc.a.NewAsmSymFn(), hir.AsmSymFn{Expr: lc.lowerExpr(e)})
			}
		case syntax.AsmOperandLabel:
			h = alloc(lc.a.NewAsmLabel(), hir.AsmLabel{Block: lc.lowerBlock(op.Block, false)})
		}
		ops = append(ops, hir.AsmOperandSpan{Op: h, Span: op.Span})
	}

	// Registers used as outputs (canonical names), for clobber_abi.
	usedOutput := map[string]bool{}
	for _, op := range ops {
		reg, ok := hir.AsmOperandRegOf(op.Op)
		if !ok || reg.IsClass {
			continue
		}
		output := false
		switch op.Op.(type) {
		case *hir.AsmOut, *hir.AsmInOut, *hir.AsmSplitInOut:
			output = true
		}
		if output {
			if c, ok := canonX86Reg(reg.Name); ok {
				usedOutput[c] = true
			}
		}
	}
	clobbered := map[string]bool{}
	for _, c := range clobbers {
		for _, r := range x86ClobberedRegs(c.win) {
			if clobbered[r] {
				continue
			}
			used := false
			for _, o := range x86OverlappingRegs(r) {
				if usedOutput[o] {
					used = true
				}
			}
			if !used {
				ops = append(ops, hir.AsmOperandSpan{Op: alloc(lc.a.NewAsmOut(), hir.AsmOut{Reg: hir.InlineAsmRegOrRegClass{Name: r}, Late: true}), Span: c.span})
				clobbered[r] = true
			}
		}
	}

	template := make([]hir.InlineAsmTemplatePiece, len(asm.Template))
	for i, p := range asm.Template {
		template[i] = hir.InlineAsmTemplatePiece{IsPlaceholder: p.IsPlaceholder, String: p.String, OperandIdx: p.OperandIdx, Modifier: p.Modifier, Span: p.Span}
	}
	strs := make([]hir.AsmTemplateStr, len(asm.TemplateStrs))
	for i, s := range asm.TemplateStrs {
		strs[i] = hir.AsmTemplateStr{Sym: s.Symbol, Snippet: s.Snippet, Span: s.Span}
	}
	return alloc(lc.a.NewInlineAsm(), hir.InlineAsm{
		AsmMacro:     hir.AsmMacro(asm.AsmMacro),
		Template:     template,
		TemplateStrs: strs,
		Operands:     ops,
		Options:      hir.InlineAsmOptions(asm.Options),
		LineSpans:    asm.LineSpans,
	})
}

// x86RegAliases maps the explicit x86 register names to their canonical
// names, built on first use.
var x86RegAliases = sync.OnceValue(func() map[string]string {
	m := map[string]string{}
	for _, r := range []string{"ax", "bx", "cx", "dx", "si", "di"} {
		m[r], m["e"+r], m["r"+r] = r, r, r
	}
	for i := 8; i <= 15; i++ {
		r := fmt.Sprintf("r%d", i)
		m[r], m[r+"w"], m[r+"d"], m[r+"b"] = r, r, r, r+"b"
	}
	for _, r := range []string{"al", "ah", "bl", "bh", "cl", "ch", "dl", "dh", "sil", "dil", "bp", "sp"} {
		m[r] = r
	}
	for i := range 32 {
		x, y, z := fmt.Sprintf("xmm%d", i), fmt.Sprintf("ymm%d", i), fmt.Sprintf("zmm%d", i)
		if i < 16 {
			m[x], m[y], m[z] = x, y, z
		} else {
			m[x], m[y], m[z] = z, z, z
		}
	}
	for i := range 8 {
		for _, p := range []string{"k", "mm", "tmm"} {
			r := fmt.Sprintf("%s%d", p, i)
			m[r] = r
		}
		r := fmt.Sprintf("st(%d)", i) // x87 registers are named st(i)
		m[r] = r
	}
	m["st"] = "st(0)"
	return m
})

// canonX86Reg returns the canonical name of an explicit register.
func canonX86Reg(name string) (string, bool) {
	c, ok := x86RegAliases()[strings.ToLower(name)]
	return c, ok
}

// x86OverlappingRegs lists the registers that alias r (r included).
func x86OverlappingRegs(r string) []string {
	switch r {
	case "ax", "bx", "cx", "dx":
		return []string{r, r[:1] + "l", r[:1] + "h"}
	case "al", "bl", "cl", "dl", "ah", "bh", "ch", "dh":
		return []string{r[:1] + "x", r}
	case "si", "di":
		return []string{r, r + "l"}
	case "sil", "dil":
		return []string{r[:2], r}
	}
	var n int
	if _, err := fmt.Sscanf(r, "r%d", &n); err == nil && n >= 8 && n <= 15 {
		if strings.HasSuffix(r, "b") {
			return []string{r[:len(r)-1], r}
		}
		return []string{r, r + "b"}
	}
	for _, p := range []string{"xmm", "ymm", "zmm"} {
		if strings.HasPrefix(r, p) {
			if _, err := fmt.Sscanf(r[len(p):], "%d", &n); err == nil && n < 16 {
				return []string{fmt.Sprintf("xmm%d", n), fmt.Sprintf("ymm%d", n), fmt.Sprintf("zmm%d", n)}
			}
		}
	}
	return []string{r}
}

// x86ClobberedRegs is rustc's InlineAsmClobberAbi::{X86_64SysV,X86_64Win}
// clobbered_regs.
func x86ClobberedRegs(win bool) []string {
	var out []string
	if win {
		out = append(out, "ax", "cx", "dx", "r8", "r9", "r10", "r11")
	} else {
		out = append(out, "ax", "cx", "dx", "si", "di", "r8", "r9", "r10", "r11")
	}
	for i := range 16 {
		out = append(out, fmt.Sprintf("xmm%d", i))
	}
	for i := 16; i < 32; i++ {
		out = append(out, fmt.Sprintf("zmm%d", i))
	}
	for _, p := range []string{"k", "mm", "st(%d)", "tmm"} {
		if !strings.Contains(p, "%") {
			p += "%d"
		}
		for i := range 8 {
			out = append(out, fmt.Sprintf(p, i))
		}
	}
	return out
}
