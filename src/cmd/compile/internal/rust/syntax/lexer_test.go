package syntax

import (
	"strings"
	"testing"

	"cmd/compile/internal/rust/base"
)

func lexStr(t *testing.T, src string, ed base.Edition) TokenStream {
	t.Helper()
	ts, err := Lex(src, 1, LexOptions{Edition: ed, Strip: StripShebangAndFrontmatter})
	if err != nil {
		t.Fatalf("lex %q (edition %s): %v", src, ed, err)
	}
	if terr := checkTiling(strings.TrimPrefix(src, ""), 1, ts); terr != nil && !strings.Contains(src, "\r") {
		t.Fatalf("lex %q: tiling: %v", src, terr)
	}
	return ts
}

// flat renders token trees with explicit structure: tokens separated by
// spaces, spacing marked as `+` (Joint) or `~` (JointHidden) after a token.
func flat(ts TokenStream) string {
	var sb strings.Builder
	var walk func(TokenStream)
	walk = func(s TokenStream) {
		for i := range s.trees {
			tt := &s.trees[i]
			if sb.Len() > 0 {
				sb.WriteByte(' ')
			}
			if tt.Group != nil {
				sb.WriteString(TokenKindString(tt.Group.Delim.OpenToken(base.Span{})))
				walk(tt.Group.Stream)
				sb.WriteByte(' ')
				sb.WriteString(TokenKindString(tt.Group.Delim.CloseToken(base.Span{})))
				continue
			}
			sb.WriteString(TokenKindString(tt.Token))
			switch tt.Spacing {
			case SpacingJoint:
				sb.WriteByte('+')
			case SpacingJointHidden:
				sb.WriteByte('~')
			}
		}
	}
	walk(ts)
	return sb.String()
}

func TestLexBasic(t *testing.T) {
	tests := []struct {
		src  string
		ed   base.Edition
		want string
	}{
		{"a+b", base.Edition2021, "a+ +~ b"},
		{"a += b", base.Edition2021, "a += b"},
		{"x<<=1", base.Edition2021, "x+ <<=~ 1"},
		{"a..=b ...c ..", base.Edition2021, "a+ ..=~ b ...~ c .."},
		{"Vec<Vec<u8>>", base.Edition2021, "Vec+ <~ Vec+ <~ u8+ >>"},
		{"a<-b", base.Edition2021, "a+ <-~ b"},
		{"1..2", base.Edition2021, "1+ ..~ 2"},
		{"1.foo()", base.Edition2021, "1+ .~ foo~ ( )"},
		{"1.0.1", base.Edition2021, "1.0+ .~ 1"},
		{"x.0.1", base.Edition2021, "x+ .~ 0.1"},
		{"1e10 1E-3f32 0x1F 0o17 0b1010_1010u8 1_000i64", base.Edition2021, "1e10 1E-3f32 0x1F 0o17 0b1010_1010u8 1_000i64"},
		{"0x1p3", base.Edition2021, "0x1p3"},
		{"'a 'static '_ 'r#fn", base.Edition2021, "'a 'static '_ 'r#fn"},
		{"'a' '\\n' '\\'' b'x' '\\u{1F600}'", base.Edition2021, "'a' '\\n' '\\'' b'x' '\\u{1F600}'"},
		{`"a\"b" r"raw" r#"x"y"# br"b" b"\xff" c"c\u{e9}" cr#"x"#`, base.Edition2021, `"a\"b" r"raw" r#"x"y"# br"b" b"\xff" c"c\u{e9}" cr#"x"#`},
		{`c"x"`, base.Edition2018, `c~ "x"`},
		{`r#match k#fn`, base.Edition2021, `r#match k#fn`},
		{`k#fn`, base.Edition2018, `k+ #~ fn`},
		{`'r#a`, base.Edition2018, `'r+ #~ a`},
		{`foo#bar`, base.Edition2018, `foo+ #~ bar`},
		{`#"x"#`, base.Edition2021, `#~ "x"+ #`},
		{`##`, base.Edition2021, `#+ #`},
		{"/// doc\nfn f() {}", base.Edition2021, "/// doc fn f~ ( ) { }"},
		{"//! inner\n/** block */ /*! iblock */ /*** not */ //// not", base.Edition2021, "//! inner /** block */ /*! iblock */"},
		{"/* /* nested */ */ x", base.Edition2021, "x"},
		{"#!/usr/bin/env run\nfn main(){}", base.Edition2021, "fn main~ ( ) { }"},
		{"#![allow(x)]", base.Edition2021, "#+ !~ [ allow~ ( x~ ) ]"},
		{"---\n[package]\n---\nfn x(){}", base.Edition2024, "fn x~ ( ) { }"},
		{"\uFEFFfn x(){}", base.Edition2021, "fn x~ ( ) { }"},
		{"a\r\nb", base.Edition2021, "a b"},
		{"$x:ident", base.Edition2021, "$~ x+ :~ ident"},
		{"é ŝ ﬁ", base.Edition2021, "é ŝ ﬁ"},
		{"1.e3", base.Edition2021, "1+ .~ e3"},
		{"1.", base.Edition2021, "1."},
		{"2.0e+5_f64", base.Edition2021, "2.0e+5_f64"},
		{"x?;", base.Edition2021, "x+ ?+ ;"},
		{"&&& ||| ::<>", base.Edition2021, "&&+ & ||+ | ::+ <+ >"},
		{"=> -> == != <= >=", base.Edition2021, "=> -> == != <= >="},
	}
	for _, tc := range tests {
		got := flat(lexStr(t, tc.src, tc.ed))
		if got != tc.want {
			t.Errorf("lex %q (%s):\n got %s\nwant %s", tc.src, tc.ed, got, tc.want)
		}
	}
}

func TestLexNFC(t *testing.T) {
	// "e" followed by U+0301 COMBINING ACUTE ACCENT normalizes to U+00E9.
	ts := lexStr(t, "e\u0301", base.Edition2021)
	if name := ts.Get(0).Token.Name(); name != "\u00e9" {
		t.Errorf("NFC: got %q", name)
	}
}

func TestLexSpansCRLF(t *testing.T) {
	src := "a\r\n\"x\r\ny\"\r\nb"
	ts, err := Lex(src, 10, LexOptions{Edition: base.Edition2021})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, tt := range ts.Trees() {
		sp := tt.Token.Span
		got = append(got, src[sp.Lo-10:sp.Hi-10])
	}
	if strings.Join(got, "|") != "a|\"x\r\ny\"|b" {
		t.Errorf("CRLF spans: %q", got)
	}
	if sym := ts.Get(1).Token.Lit().Symbol; sym != "x\ny" {
		t.Errorf("CRLF string symbol %q", sym)
	}
}

func TestLexErrors(t *testing.T) {
	tests := []struct {
		src  string
		ed   base.Edition
		want string
	}{
		{"\"abc", base.Edition2021, "unterminated double quote string"},
		{"'\\", base.Edition2021, "unterminated character literal"},
		{"'ab", base.Edition2021, ""},
		{"/* x", base.Edition2021, "unterminated block comment"},
		{"r#\"x\"", base.Edition2021, "unterminated raw string"},
		{"r#_", base.Edition2021, "cannot be a raw identifier"},
		{"r#self", base.Edition2021, "cannot be a raw identifier"},
		{"foo#bar", base.Edition2021, "prefix `foo` is unknown"},
		{"#\"x\"#", base.Edition2024, "invalid string literal"},
		{"##", base.Edition2024, "reserved multi-hash token"},
		{"0x", base.Edition2021, "no valid digits"},
		{"0b102", base.Edition2021, "invalid digit for a base 2 literal"},
		{"1e", base.Edition2021, "expected at least one digit in exponent"},
		{"0x1.0e1", base.Edition2021, "hexadecimal float literal is not supported"},
		{"0b1.0", base.Edition2021, "binary float literal is not supported"},
		{"1_", base.Edition2021, ""},
		{"\"a\"_", base.Edition2021, "underscore literal suffix"},
		{"'\\q'", base.Edition2021, "unknown character escape"},
		{"\"\\x80\"", base.Edition2021, "out of range hex escape"},
		{"b\"é\"", base.Edition2021, "non-ASCII character in byte literal"},
		{"c\"\\0\"", base.Edition2021, "null characters in C string literals"},
		{"'\\u{D800}'", base.Edition2021, "invalid unicode character escape"},
		{"(]", base.Edition2021, "mismatched closing delimiter"},
		{")", base.Edition2021, "unexpected closing delimiter"},
		{"{", base.Edition2021, "unclosed delimiter"},
		{"€", base.Edition2021, "unknown start of token"},
		{"'1a", base.Edition2021, "lifetimes cannot start with a number"},
		{"/// a\rb", base.Edition2021, "bare CR not allowed in doc-comment"},
		{"\"a\rb\"", base.Edition2021, "bare CR not allowed in string"},
		{"'r#a'", base.Edition2021, "character literal may only contain one codepoint"},
		{"---\nx\n----\n", base.Edition2024, "frontmatter close does not match"},
		{"x\xff", base.Edition2021, "valid UTF-8"},
	}
	for _, tc := range tests {
		_, err := Lex(tc.src, 1, LexOptions{Edition: tc.ed, Strip: StripShebangAndFrontmatter})
		switch {
		case tc.want == "" && err != nil:
			t.Errorf("lex %q: unexpected error %v", tc.src, err)
		case tc.want != "" && err == nil:
			t.Errorf("lex %q: no error, want %q", tc.src, tc.want)
		case tc.want != "" && !strings.Contains(err.Error(), tc.want):
			t.Errorf("lex %q: error %q, want %q", tc.src, err, tc.want)
		}
	}
}
