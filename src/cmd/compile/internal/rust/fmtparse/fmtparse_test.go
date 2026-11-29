package fmtparse

import (
	"fmt"
	"math/rand/v2"
	"reflect"
	"strings"
	"testing"
)

func lit(s string) Piece { return Piece{Lit: s} }
func arg(pos Position, span Range, f FormatSpec) Piece {
	return Piece{Arg: &Argument{Position: pos, PositionSpan: span, Format: f}}
}
func implicit(i int) Position      { return Position{Kind: ArgumentImplicitlyIs, Index: i} }
func explicit(i int) Position      { return Position{Kind: ArgumentIs, Index: i} }
func named(n string) Position      { return Position{Kind: ArgumentNamed, Name: n} }
func cnt(k CountKind, n int) Count { return Count{Kind: k, N: n} }

func collect(t *testing.T, p *Parser) []Piece {
	t.Helper()
	return p.All()
}

func same(t *testing.T, fmt string, want []Piece) {
	t.Helper()
	p := New(fmt, -1, "", false, false, Format)
	got := collect(t, p)
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%q:\n got %s\nwant %s", fmt, dump(got), dump(want))
	}
}

func dump(ps []Piece) string {
	var b strings.Builder
	for _, p := range ps {
		if p.Arg == nil {
			b.WriteString("Lit(" + p.Lit + ") ")
		} else {
			b.WriteString(strings.ReplaceAll(strings.TrimSpace(fmt.Sprintf("%+v ", *p.Arg)), "\n", " "))
		}
	}
	return b.String()
}

func musterr(t *testing.T, s string) {
	t.Helper()
	p := New(s, -1, "", false, false, Format)
	p.Next()
	if len(p.Errors) == 0 {
		t.Errorf("%q: expected error", s)
	}
}

func TestSimple(t *testing.T) {
	same(t, "asdf", []Piece{lit("asdf")})
	same(t, "a{{b", []Piece{lit("a"), lit("{b")})
	same(t, "a}}b", []Piece{lit("a"), lit("}b")})
	same(t, "a}}", []Piece{lit("a"), lit("}")})
	same(t, "}}", []Piece{lit("}")})
	same(t, "\\}}", []Piece{lit("\\"), lit("}")})
}

func TestInvalid(t *testing.T) {
	for _, s := range []string{"{", "}", "{3a}", "{:|}", "{:>>>}",
		"{18446744073709551616}", "{:18446744073709551616}", "{:.18446744073709551616}"} {
		musterr(t, s)
	}
}

func TestFormatEmpty(t *testing.T) {
	same(t, "{}", []Piece{arg(implicit(0), Range{2, 2}, FormatSpec{})})
}

func TestFormatTabEmpty(t *testing.T) {
	p := New("\t{}", -1, `"\t{}"`, true, false, Format)
	want := []Piece{lit("\t"), arg(implicit(0), Range{4, 4}, FormatSpec{})}
	if got := collect(t, p); !reflect.DeepEqual(got, want) {
		t.Errorf("got %s", dump(got))
	}
}

func TestFormatOpenBraceTab(t *testing.T) {
	p := New("{\t", -1, `"{\t"`, true, false, Format)
	collect(t, p)
	if p.Errors[0].Span != (Range{4, 4}) {
		t.Errorf("span %v", p.Errors[0].Span)
	}
}

func TestFormatPositionAndNamed(t *testing.T) {
	same(t, "{3}", []Piece{arg(explicit(3), Range{2, 3}, FormatSpec{})})
	same(t, "{3:}", []Piece{arg(explicit(3), Range{2, 3}, FormatSpec{})})
	same(t, "{name}", []Piece{arg(named("name"), Range{2, 6}, FormatSpec{})})
	same(t, "{name} {}", []Piece{
		arg(named("name"), Range{2, 6}, FormatSpec{}), lit(" "),
		arg(implicit(0), Range{9, 9}, FormatSpec{})})
}

func TestFormatRaw(t *testing.T) {
	snippet := "r#\"assertion `left {op} right` failed\"#"
	src := "assertion `left {op} right` failed"
	p := New(src, 1, snippet, true, true, Format)
	want := []Piece{lit("assertion `left "), arg(named("op"), Range{20, 22}, FormatSpec{}), lit(" right` failed")}
	if got := collect(t, p); !reflect.DeepEqual(got, want) {
		t.Errorf("got %s", dump(got))
	}
}

func TestFormatType(t *testing.T) {
	same(t, "{3:x}", []Piece{arg(explicit(3), Range{2, 3}, FormatSpec{Ty: "x"})})
}

func TestFormatAlignFill(t *testing.T) {
	same(t, "{3:>}", []Piece{arg(explicit(3), Range{2, 3}, FormatSpec{Align: AlignRight})})
	same(t, "{3:0<}", []Piece{arg(explicit(3), Range{2, 3},
		FormatSpec{HasFill: true, Fill: '0', FillSpan: &Range{4, 5}, Align: AlignLeft})})
	same(t, "{3:*<abcd}", []Piece{arg(explicit(3), Range{2, 3},
		FormatSpec{HasFill: true, Fill: '*', FillSpan: &Range{4, 5}, Align: AlignLeft, Ty: "abcd", TySpan: &Range{6, 10}})})
}

func TestFormatCounts(t *testing.T) {
	same(t, "{:10x}", []Piece{arg(implicit(0), Range{2, 2},
		FormatSpec{Width: cnt(CountIs, 10), WidthSpan: &Range{3, 5}, Ty: "x"})})
	same(t, "{:10$.10x}", []Piece{arg(implicit(0), Range{2, 2},
		FormatSpec{Precision: cnt(CountIs, 10), PrecisionSpan: &Range{6, 9}, Width: cnt(CountIsParam, 10), WidthSpan: &Range{3, 6}, Ty: "x"})})
	same(t, "{1:0$.10x}", []Piece{arg(explicit(1), Range{2, 3},
		FormatSpec{Precision: cnt(CountIs, 10), PrecisionSpan: &Range{6, 9}, Width: cnt(CountIsParam, 0), WidthSpan: &Range{4, 6}, Ty: "x"})})
	same(t, "{:.*x}", []Piece{arg(implicit(1), Range{2, 2},
		FormatSpec{Precision: cnt(CountIsStar, 0), PrecisionSpan: &Range{3, 5}, Ty: "x"})})
	same(t, "{:.10$x}", []Piece{arg(implicit(0), Range{2, 2},
		FormatSpec{Precision: cnt(CountIsParam, 10), PrecisionSpan: &Range{3, 7}, Ty: "x"})})
	same(t, "{:a$.b$?}", []Piece{arg(implicit(0), Range{2, 2},
		FormatSpec{Precision: Count{Kind: CountIsName, Name: "b", NameSpan: Range{6, 7}}, PrecisionSpan: &Range{5, 8},
			Width: Count{Kind: CountIsName, Name: "a", NameSpan: Range{3, 4}}, WidthSpan: &Range{3, 5}, Ty: "?"})})
	same(t, "{:.4}", []Piece{arg(implicit(0), Range{2, 2},
		FormatSpec{Precision: cnt(CountIs, 4), PrecisionSpan: &Range{3, 5}})})
}

func TestFormatFlags(t *testing.T) {
	same(t, "{:-}", []Piece{arg(implicit(0), Range{2, 2}, FormatSpec{Sign: SignMinus})})
	same(t, "{:+#}", []Piece{arg(implicit(0), Range{2, 2}, FormatSpec{Sign: SignPlus, Alternate: true})})
	same(t, "{:x?}", []Piece{arg(implicit(0), Range{2, 2}, FormatSpec{DebugHex: DebugHexLower, Ty: "?"})})
	same(t, "{:#X?}", []Piece{arg(implicit(0), Range{2, 2}, FormatSpec{Alternate: true, DebugHex: DebugHexUpper, Ty: "?"})})
	same(t, "{:08.3e}", []Piece{arg(implicit(0), Range{2, 2}, FormatSpec{ZeroPad: true, Width: cnt(CountIs, 8), WidthSpan: &Range{4, 5},
		Precision: cnt(CountIs, 3), PrecisionSpan: &Range{5, 7}, Ty: "e", TySpan: &Range{7, 8}})})
}

func TestFormatMixture(t *testing.T) {
	same(t, "abcd {3:x} efg", []Piece{lit("abcd "), arg(explicit(3), Range{7, 8}, FormatSpec{Ty: "x"}), lit(" efg")})
}

func TestFormatWhitespace(t *testing.T) {
	same(t, "{ }", []Piece{arg(implicit(0), Range{2, 3}, FormatSpec{})})
	same(t, "{  }", []Piece{arg(implicit(0), Range{2, 4}, FormatSpec{})})
}

func TestAsmLinespans(t *testing.T) {
	asm := "\n        .intel_syntax noprefix\n        nop"
	p := New(asm, 0, "r\""+asm+"\"", true, false, InlineAsm)
	if !p.IsSourceLiteral {
		t.Fatal("not source literal")
	}
	if got := collect(t, p); !reflect.DeepEqual(got, []Piece{lit(asm)}) {
		t.Errorf("got %s", dump(got))
	}
	if want := []Range{{2, 2}, {11, 33}, {42, 45}}; !reflect.DeepEqual(p.LineSpans, want) {
		t.Errorf("line spans %v", p.LineSpans)
	}
}

func TestAsmConcat(t *testing.T) {
	asm := "invalid_instruction"
	p := New(asm, -1, `concat!("invalid", "_", "instruction")`, true, false, InlineAsm)
	if p.IsSourceLiteral {
		t.Fatal("source literal")
	}
	if got := collect(t, p); !reflect.DeepEqual(got, []Piece{lit(asm)}) {
		t.Errorf("got %s", dump(got))
	}
	if len(p.LineSpans) != 0 {
		t.Errorf("line spans %v", p.LineSpans)
	}
}

func TestAsmModifier(t *testing.T) {
	p := New("mov {0:e}, {x:r}", -1, "", false, false, InlineAsm)
	got := collect(t, p)
	want := []Piece{lit("mov "), arg(explicit(0), Range{6, 7}, FormatSpec{Ty: "e", TySpan: &Range{8, 9}}), lit(", "),
		arg(named("x"), Range{13, 14}, FormatSpec{Ty: "r", TySpan: &Range{15, 16}})}
	if !reflect.DeepEqual(got, want) || len(p.Errors) != 0 {
		t.Errorf("got %s %v", dump(got), p.Errors)
	}
}

func TestDiagnostic(t *testing.T) {
	for _, c := range []struct {
		lit, ty string
		tySpan  Range
	}{{"{thing:blah}", "blah", Range{7, 12}}, {"{thing:+}", "+", Range{7, 9}}} {
		p := New(c.lit, -1, "", false, false, Diagnostic)
		got := collect(t, p)
		want := []Piece{arg(named("thing"), Range{2, 7}, FormatSpec{Ty: c.ty, TySpan: &c.tySpan})}
		if !reflect.DeepEqual(got, want) || len(p.Errors) != 0 || p.IsSourceLiteral || len(p.LineSpans) != 0 {
			t.Errorf("%q: got %s", c.lit, dump(got))
		}
	}
}

func TestPlusSignMissingColon(t *testing.T) {
	p := New("{+}", -1, "", false, false, Format)
	collect(t, p)
	e := p.Errors[0]
	if !strings.Contains(e.Description, "`+` sign flag must appear after `:`") ||
		!strings.Contains(e.Label, "expected `:` before `+` sign flag") || e.Span != (Range{2, 3}) {
		t.Errorf("%+v", e)
	}
}

// Escaped literal: spans must point into the original snippet.
func TestEscapedSnippetSpans(t *testing.T) {
	p := New("\u00e9\n{abc}", -1, `"\u{e9}\n{abc}"`, true, false, Format)
	got := collect(t, p)
	if !p.IsSourceLiteral || len(got) != 2 || got[1].Arg.PositionSpan != (Range{10, 13}) {
		t.Errorf("got %s", dump(got))
	}
	// line continuation
	p = New("ab{x}", -1, "\"a\\\n   b{x}\"", true, false, Format)
	got = collect(t, p)
	if !p.IsSourceLiteral || got[1].Arg.PositionSpan != (Range{9, 10}) {
		t.Errorf("got %s", dump(got))
	}
	// println appended newline
	p = New("{x}\n", -1, `"{x}"`, true, true, Format)
	got = collect(t, p)
	if !p.IsSourceLiteral || got[0].Arg.PositionSpan != (Range{2, 3}) {
		t.Errorf("got %s", dump(got))
	}
	// mismatched snippet falls back
	p = New("{x}", -1, `"{y}z"`, true, false, Format)
	collect(t, p)
	if p.IsSourceLiteral {
		t.Error("mismatch accepted")
	}
}

func TestStarConsumesTwo(t *testing.T) {
	p := New("{} {:.*} {}", -1, "", false, false, Format)
	got := collect(t, p)
	if got[2].Arg.Position != implicit(2) || got[2].Arg.Format.Precision != cnt(CountIsStar, 1) ||
		got[4].Arg.Position != implicit(3) || p.Curarg != 4 {
		t.Errorf("got %s", dump(got))
	}
}

// Harvested from library/{core,std,alloc}.
var libraryStrings = []string{
	"0o{mode:06o}", "0x{:04X}", "FieldId({:#034x})", "TypeId({:#034x})", "Foo({1:.*})", "Foo({:.2})",
	"Hello {0} is {1:.5}", "Hello {0} is {2:.1$}", "Hello {1:0$}!", "Hello {1} is {2:.*}",
	"Hello {1} is {2:.0$}", "Hello {:-<5}!", "Hello {:05}!", "Hello {:+}!", "Hello {:1$}!",
	"Hello {:5}!", "Hello {:<5}!", "Hello {:>5}!", "Hello {:^15}!", "Hello {:^5}!", "Hello {:width$}!",
	"Hello {} is {2:.*}", "Hello {} is {:.*}", "Hello {} is {number:.prec$}",
	"{}, `{name:>8.*}` has 3 right-aligned characters", ".{:0<width$}", "U+{:04X}",
	"Caller is {addr:p}", "The origin is: {origin:#?}", "Reserved scope {snum:X}", "Current permissions: {:o}",
	"Hash is {:x}!", "ExitStatus(unix_wait_status({v}, {disp:?}))", "Error: {report:?}",
	"Bar {{ bar: 10, .. }}", "{:e}", "{:#?}", "{:x?}", "{:>8.3$}", "{0:1$}", "{name:width$.prec$}",
	"{:#010b}", "{:+.3e}", "{:>width$.prec$}",
}

func TestLibraryStrings(t *testing.T) {
	for _, s := range libraryStrings {
		ps, err := Parse(s, Format)
		if err != nil || len(ps) == 0 {
			t.Errorf("%q: %v", s, err)
		}
	}
}

func TestFuzzNoPanic(t *testing.T) {
	alphabet := []rune("{}:<>^+-#0123456789.$*?xXeab_ r\\\"\n\té💩")
	rng := rand.New(rand.NewPCG(1, 2))
	for range 50000 {
		n := rng.IntN(16)
		var b strings.Builder
		for range n {
			b.WriteRune(alphabet[rng.IntN(len(alphabet))])
		}
		s := b.String()
		for _, mode := range []ParseMode{Format, InlineAsm, Diagnostic} {
			New(s, -1, "", false, rng.IntN(2) == 0 && strings.HasSuffix(s, "\n"), mode).All()
			New(s, -1, `"`+s+`"`, true, false, mode).All()
			New(s, 1, `r#"`+s+`"#`, true, false, mode).All()
			sn := b.String()
			if len(sn) > 2 {
				New(s, -1, sn[:len(sn)/2], true, false, mode).All()
			}
		}
	}
}

func FuzzParse(f *testing.F) {
	for _, s := range libraryStrings {
		f.Add(s, s)
	}
	f.Fuzz(func(t *testing.T, s, snippet string) {
		New(s, -1, snippet, true, false, Format).All()
		New(s, 0, snippet, true, false, InlineAsm).All()
	})
}
