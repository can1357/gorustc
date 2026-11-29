package mbe

import (
	"fmt"
	"strings"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/syntax"
)

func countTokens(ts syntax.TokenStream) int {
	n := 0
	for _, tt := range ts.Trees() {
		if tt.Group != nil {
			n += 2 + countTokens(tt.Group.Stream)
		} else {
			n++
		}
	}
	return n
}

// BenchmarkTTMuncher runs a reversing tt-muncher to completion; every step
// re-matches and re-transcribes the remaining input. tokens/s counts the
// argument tokens of all steps.
func BenchmarkTTMuncher(b *testing.B) {
	fx := newFixture(b, base.Edition2021)
	m := fx.compile("reverse", `
		(@acc [$($acc:tt)*]) => { [$($acc),*] };
		(@acc [$($acc:tt)*] $head:tt $($rest:tt)*) => { reverse!(@acc [$head $($acc)*] $($rest)*) };
		($($t:tt)*) => { reverse!(@acc [] $($t)*) };`, true)
	var sb strings.Builder
	for i := range 200 {
		fmt.Fprintf(&sb, "x%d ", i)
	}
	args := fx.lex(sb.String())
	tokens := 0
	b.ResetTimer()
	for b.Loop() {
		in := args
		for steps := 0; ; steps++ {
			tokens += countTokens(in)
			out, _, err := m.Expand(fx.env, fx.expn(m, in.Span()), in.Span(), in)
			if err != nil {
				b.Fatal(err)
			}
			if out.Len() != 3 || !out.Get(0).Token.IsIdentNamed("reverse") {
				break
			}
			in = out.Get(2).Group.Stream
		}
	}
	b.ReportMetric(float64(tokens)/b.Elapsed().Seconds(), "tokens/s")
}

// BenchmarkLargeRepetition expands one invocation with 2000 `k => expr`
// pairs.
func BenchmarkLargeRepetition(b *testing.B) {
	fx := newFixture(b, base.Edition2021)
	m := fx.compile("map", `($($k:ident => $v:expr),* $(,)?) => { $(map.insert(stringify!($k), $v);)* }`, true)
	var sb strings.Builder
	for i := range 2000 {
		fmt.Fprintf(&sb, "k%d => v%d + %d, ", i, i, i)
	}
	args := fx.lex(sb.String())
	n := countTokens(args)
	b.ResetTimer()
	for b.Loop() {
		if _, _, err := m.Expand(fx.env, fx.expn(m, args.Span()), args.Span(), args); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportMetric(float64(n*b.N)/b.Elapsed().Seconds(), "tokens/s")
}

// BenchmarkManyRules dispatches on the first token among 100 rules (the
// html5ever pattern rustc's copy-on-write parser optimizes).
func BenchmarkManyRules(b *testing.B) {
	fx := newFixture(b, base.Edition2021)
	var sb strings.Builder
	for i := range 100 {
		fmt.Fprintf(&sb, "(k%d $e:expr) => { %d + $e };\n", i, i)
	}
	m := fx.compile("dispatch", sb.String(), true)
	args := fx.lex("k99 a + b")
	b.ResetTimer()
	for b.Loop() {
		if _, _, err := m.Expand(fx.env, fx.expn(m, args.Span()), args.Span(), args); err != nil {
			b.Fatal(err)
		}
	}
}
