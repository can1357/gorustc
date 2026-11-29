package builtinmac

import (
	"strings"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/syntax"
)

func TestAsmGolden(t *testing.T) { runFormatAsmGoldens(t, "asm") }

func TestAsmErrors(t *testing.T) {
	for _, c := range []struct{ mac, args, msg, at string }{
		{"asm", ``, "requires at least a template string argument", ""},
		{"asm", `"{}", in(reg) a, options(raw)`, "argument never used", "in(reg) a"},
		{"asm", `"{} {}", in("rdi") a, in(reg) b`, "positional arguments cannot follow named arguments or explicit register arguments", "in(reg) b"},
		{"asm", `"{}", x = in(reg) a, in(reg) b`, "positional arguments cannot follow named arguments or explicit register arguments", "in(reg) b"},
		{"asm", `"{x}", x = in(reg) a, x = in(reg) b`, "duplicate argument named `x`", "x = in(reg) b"},
		{"asm", `"", x = in("eax") a`, "explicit register arguments cannot have names", `x = in("eax") a`},
		{"asm", `"", options(nomem, readonly)`, "the `nomem` and `readonly` options are mutually exclusive", "options(nomem, readonly)"},
		{"asm", `"", options(pure, noreturn, nomem)`, "the `pure` and `noreturn` options are mutually exclusive", ""},
		{"asm", `"", options(pure)`, "the `pure` option must be combined with either `nomem` or `readonly`", ""},
		{"asm", `"{}", in(reg) a, options(pure, nomem)`, "asm with the `pure` option must have at least one output", ""},
		{"asm", `"{}", out(reg) _, options(noreturn)`, "asm outputs are not allowed with the `noreturn` option", "out(reg) _"},
		{"asm", `"jmp {}", label {}, options(may_unwind)`, "asm labels are not allowed with the `may_unwind` option", "label {}"},
		{"asm", `"{}", out(reg) _, clobber_abi("C")`, "asm with `clobber_abi` must specify explicit registers for outputs", "out(reg) _"},
		{"asm", `"", options(nomem, nomem)`, "the `nomem` option was already provided", "nomem"},
		{"asm", `"{y}", x = in(reg) a`, "there is no argument named `y`", "y"},
		{"asm", `"{1}", in(reg) a`, "invalid reference to argument at index 1", "{1}"},
		{"asm", `"{0}", x = in(reg) a`, "invalid reference to argument at index 0", "{0}"},
		{"asm", `"{0:ab}", in(reg) a`, "asm template modifier must be a single character", "ab"},
		{"asm", `"{", in(reg) a`, "invalid asm template string: expected `}` but string was terminated", ""},
		{"asm", `"", in(reg) a, in(reg) b`, "multiple unused asm arguments", "in(reg) a"},
		{"asm", `"", in(reg) a`, "argument never used", "in(reg) a"},
		{"asm", `"", x = in(reg) a`, "named argument never used", "x = in(reg) a"},
		{"asm", `"", 1`, "expected operand, clobber_abi, options, or additional template string", "1"},
		{"asm", `1`, "asm template must be a string literal", "1"},
		{"asm", `"", #[inline] in(reg) a`, "this attribute is not supported on assembly", "#[inline]"},
		{"naked_asm", `"", 1`, "expected operand, options, or additional template string", "1"},
		{"naked_asm", `"", options(nostack)`, "the `nostack` option cannot be used with `naked_asm!`", "nostack"},
		{"naked_asm", `"", clobber_abi("C")`, "`clobber_abi` cannot be used with `naked_asm!`", `clobber_abi("C")`},
		{"global_asm", `"", options(nomem)`, "the `nomem` option cannot be used with `global_asm!`", "nomem"},
		{"global_asm", `"", clobber_abi("C")`, "`clobber_abi` cannot be used with `global_asm!`", `clobber_abi("C")`},
		{"global_asm", `"{}", in(reg) 1`, "the `in` operand cannot be used with `global_asm!`", ""},
	} {
		h := newTestHost(t, base.Edition2021)
		ts := h.lex(c.args)
		k := FragExpr
		if c.mac == "global_asm" {
			k = FragItems
		}
		_, err := h.expandBang(c.mac, ts, ts.Span(), k)
		if err == nil || !strings.Contains(err.Error(), c.msg) {
			t.Errorf("%s!(%s): got %v, want %q", c.mac, c.args, err, c.msg)
			continue
		}
		if e, ok := err.(*Error); ok && c.at != "" {
			if got := h.sess.SourceMap.Text(e.Span); got != c.at {
				t.Errorf("%s!(%s): error at %q, want %q", c.mac, c.args, got, c.at)
			}
		}
	}
}

func TestAsmRetry(t *testing.T) {
	h := newTestHost(t, base.Edition2021)
	ts := h.lex(`not_yet_defined!(), in(reg) a`)
	if _, err := h.expandBang("asm", ts, ts.Span(), FragExpr); err != ErrRetry {
		t.Fatalf("got %v, want ErrRetry", err)
	}
}

// TestAsmSpans checks what the printer does not show: placeholder and line
// spans, template strings with snippets, operand spans, and that implicit
// operand numbering continues across template strings.
func TestAsmSpans(t *testing.T) {
	h := newTestHost(t, base.Edition2021)
	ts := h.lex("\"a {}\\nb {x:e}\", r\"{}\", concat!(\"{}\"), in(reg) p, in(reg) q, in(reg) r, x = out(reg) y")
	f, err := h.expandBang("asm", ts, ts.Span(), FragExpr)
	if err != nil {
		t.Fatal(err)
	}
	text := func(sp base.Span) string { return h.sess.SourceMap.Text(sp) }
	asm := f.Expr.Kind.(*syntax.InlineAsm)
	if f.Expr.Span != ts.Span() {
		t.Errorf("expression span is not the macro span")
	}
	var pieces []string
	for _, p := range asm.Template {
		if p.IsPlaceholder {
			pieces = append(pieces, string(rune('0'+p.OperandIdx))+"@"+text(p.Span))
		} else {
			pieces = append(pieces, p.String)
		}
	}
	want := []string{"a ", "0@{}", "\nb ", "3@{x:e}", "\n", "1@{}", "\n", `2@concat!("{}")`}
	if strings.Join(pieces, "|") != strings.Join(want, "|") {
		t.Errorf("template %q, want %q", pieces, want)
	}
	if asm.Template[3].Modifier != 'e' {
		t.Errorf("modifier %q", asm.Template[3].Modifier)
	}
	var lines []string
	for _, sp := range asm.LineSpans {
		lines = append(lines, text(sp))
	}
	if got := strings.Join(lines, "|"); got != `a {}|b {x:e}|{}|concat!("{}")` {
		t.Errorf("line spans %s", got)
	}
	if s := asm.TemplateStrs; len(s) != 3 || s[0].Symbol != "a {}\nb {x:e}" || s[0].Snippet != `"a {}\nb {x:e}"` ||
		s[1].Snippet != `r"{}"` || s[2].Snippet != `concat!("{}")` || text(s[2].Span) != `concat!("{}")` {
		t.Errorf("template strs %+v", s)
	}
	var ops []string
	for _, op := range asm.Operands {
		ops = append(ops, text(op.Span))
	}
	if got := strings.Join(ops, "|"); got != "in(reg) p|in(reg) q|in(reg) r|x = out(reg) y" {
		t.Errorf("operand spans %s", got)
	}

	// global_asm! is an item; a raw template keeps its braces.
	ts = h.lex(`"{} x", options(raw)`)
	f, err = h.expandBang("global_asm", ts, ts.Span(), FragItems)
	if err != nil {
		t.Fatal(err)
	}
	g := f.Items[0].Kind.(*syntax.InlineAsm)
	if g.AsmMacro != syntax.AsmMacroGlobalAsm || len(g.Template) != 1 || g.Template[0].String != "{} x" || g.Options != syntax.AsmRaw {
		t.Errorf("global_asm raw: %+v", g)
	}
}
