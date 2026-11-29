package builtinmac

import (
	"os"
	"strings"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/session"
	"cmd/compile/internal/rust/syntax"
)

// printItems renders items as rustc's `-Zunpretty=expanded` would, with
// `$crate` printed as the crate defining the builtin macros (core).
func printItems(h *testHost, items []*syntax.Item) string {
	return syntax.PrintCrate(&syntax.Crate{Items: items}, syntax.PrintCrateOptions{
		SourceMap:       h.sess.SourceMap,
		Edition:         h.crate.Edition,
		DollarCrateName: func(base.Span) string { return "core" },
	})
}

// parseTestFile loads testdata/<path> as the crate root of h (edition from
// a leading `// edition:YYYY` line, as gen_golden.sh) and parses it.
func parseTestFile(t *testing.T, path string) (*testHost, *syntax.Crate, *base.SourceFile) {
	t.Helper()
	src, err := os.ReadFile("testdata/" + path)
	if err != nil {
		t.Fatal(err)
	}
	ed := base.Edition2021
	if rest, ok := strings.CutPrefix(string(src), "// edition:"); ok {
		if e, ok := base.ParseEdition(strings.TrimSpace(strings.SplitN(rest, "\n", 2)[0])); ok {
			ed = e
		}
	}
	h := newTestHost(t, ed)
	// gen_golden.sh runs rustc in testdata with relative paths.
	h.crate.WorkDir += "/testdata"
	f := h.sess.SourceMap.AddFile(h.crate.WorkDir+"/"+path, src, 0, ed)
	for _, l := range strings.Split(string(src), "\n") {
		flags, ok := strings.CutPrefix(l, "// rustc-flags: ")
		if !ok {
			continue
		}
		if strings.Contains(flags, "--test") {
			h.shouldTest = true
			h.crate.Cfg.Add(session.Cfg{Name: "test"})
		}
		if strings.Contains(flags, "--crate-type proc-macro") {
			h.procMacroCrate = true
			h.crate.Cfg.Add(session.Cfg{Name: "proc_macro"})
		}
	}
	krate, err := syntax.ParseFile(h.sess, f)
	if err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	for _, a := range krate.Attrs {
		if l, ok := a.MetaItemList(); ok && a.HasName("feature") {
			for i := range l {
				if n, ok := l[i].Name(); ok {
					h.features[n] = true
				}
			}
		}
	}
	return h, krate, f
}

// goldenBody returns the golden expanded output of testdata/<path>.rs
// without the standard library prelude injection lines rustc prints first.
func goldenBody(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile("testdata/" + strings.TrimSuffix(path, ".rs") + ".expanded")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(b), "\n")
	for len(lines) > 0 {
		l := lines[0]
		if l == "#![feature(prelude_import)]" || l == "#![no_std]" || strings.HasPrefix(l, "extern crate ") ||
			l == "#[prelude_import]" || strings.HasPrefix(l, "use ::std::prelude::") || strings.HasPrefix(l, "use std::prelude::") ||
			strings.HasPrefix(l, "use core::prelude::") || strings.HasPrefix(l, "use ::core::prelude::") {
			lines = lines[1:]
			continue
		}
		break
	}
	return strings.Join(lines, "\n")
}

// printCrateBody renders an expanded crate with the comments of its root
// file f, as rustc's -Zunpretty=expanded prints it after the prelude.
func printCrateBody(h *testHost, krate *syntax.Crate, f *base.SourceFile) string {
	return syntax.PrintCrate(krate, syntax.PrintCrateOptions{
		SourceMap:       h.sess.SourceMap,
		File:            f,
		Edition:         h.crate.Edition,
		DollarCrateName: func(base.Span) string { return "core" },
	})
}

// runGolden parses testdata/<path>, expands it with the test expander,
// and compares the printed crate with the golden output.
func runGolden(t *testing.T, path string, setup func(h *testHost)) {
	t.Helper()
	h, krate, f := parseTestFile(t, path)
	if setup != nil {
		setup(h)
	}
	injectForTest(h, krate)
	expandCrateForTest(t, h, krate)
	if err := InjectTestHarness(h, krate, h.shouldTest, true); err != nil {
		t.Fatal(err)
	}
	if err := InjectProcMacroHarness(h, krate, h.procMacroCrate, false, h.shouldTest); err != nil {
		t.Fatal(err)
	}
	got := printCrateBody(h, krate, f)
	want := goldenFull(t, path)
	if got != want {
		t.Errorf("%s: output differs from rustc:\n%s", path, goldenLineDiff(got, want))
	}
}

// goldenLineDiff describes the first difference between got and want with some
// context.
func goldenLineDiff(got, want string) string {
	g, w := strings.Split(got, "\n"), strings.Split(want, "\n")
	i := 0
	for i < len(g) && i < len(w) && g[i] == w[i] {
		i++
	}
	var sb strings.Builder
	for j := max(0, i-3); j < i; j++ {
		sb.WriteString("    " + g[j] + "\n")
	}
	for j := i; j < min(len(g), i+4); j++ {
		sb.WriteString("got:  " + g[j] + "\n")
	}
	for j := i; j < min(len(w), i+4); j++ {
		sb.WriteString("want: " + w[j] + "\n")
	}
	return sb.String()
}

// injectForTest runs the standard library injection on krate and adds the
// inner attributes rustc's printer fakes up for expanded crates.
func injectForTest(h *testHost, krate *syntax.Crate) {
	orig := krate.Attrs
	if !syntax.ContainsAttrName(orig, "no_core") {
		ed := h.crate.Edition
		fake := []*syntax.Attribute{syntax.MkAttrNestedWord(h.sess.AttrIds, syntax.AttrInner, "feature", "prelude_import", base.Span{}, ed)}
		if ed == base.Edition2015 {
			fake = append(fake, syntax.MkAttrWord(h.sess.AttrIds, syntax.AttrInner, "no_std", base.Span{}, ed))
		}
		krate.Attrs = append(fake, orig...)
	}
	InjectStandardLibraryImports(h, krate, orig)
}

// goldenFull returns the golden expanded output of testdata/<path>.rs.
func goldenFull(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile("testdata/" + strings.TrimSuffix(path, ".rs") + ".expanded")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
