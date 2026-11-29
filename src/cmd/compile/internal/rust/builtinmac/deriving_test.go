package builtinmac

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/syntax"
)

// TestDeriveGolden expands every `#[derive]`/`#[derive_const]` of each
// testdata/derive/*.rs file with the builtin derives and compares the
// printed crate with rustc's `-Zunpretty=expanded` output.
func TestDeriveGolden(t *testing.T) {
	files, err := filepath.Glob("testdata/derive/*.rs")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) == 0 {
		t.Fatal("no derive test inputs")
	}
	for _, path := range files {
		name := strings.TrimPrefix(path, "testdata/")
		t.Run(filepath.Base(name), func(t *testing.T) {
			h, krate, f := parseTestFile(t, name)
			for _, a := range krate.Attrs {
				if a.HasName("feature") {
					list, _ := a.MetaItemList()
					for i := range list {
						if list[i].Item != nil {
							h.features[list[i].Item.Path.Segments[0].Ident.Name] = true
						}
					}
				}
			}
			krate.Items = expandDerivesInItems(t, h, krate.Items)
			got := syntax.PrintCrate(krate, syntax.PrintCrateOptions{
				SourceMap:       h.sess.SourceMap,
				File:            f,
				Edition:         h.crate.Edition,
				DollarCrateName: func(base.Span) string { return "core" },
			})
			want := deriveGoldenBody(t, name)
			if got != want {
				t.Errorf("mismatch for %s\n%s", name, lineDiff(want, got))
			}
		})
	}
}

// deriveGoldenBody returns the golden output without the lines of the
// standard library prelude injection.
func deriveGoldenBody(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile("testdata/" + strings.TrimSuffix(path, ".rs") + ".expanded")
	if err != nil {
		t.Fatal(err)
	}
	// Each injected line is dropped once.
	drop := map[string]bool{"#![feature(prelude_import)]": true, "extern crate std;": true, "#[prelude_import]": true,
		"#[macro_use]": true}
	if !strings.Contains(string(src(t, path)), "#![no_std]") {
		drop["#![no_std]"] = true
	}
	preludeUse := true
	var out []string
	for _, l := range strings.Split(string(b), "\n") {
		if drop[l] {
			delete(drop, l)
			continue
		}
		if preludeUse && (strings.HasPrefix(l, "use std::prelude::rust_20") || strings.HasPrefix(l, "use ::std::prelude::rust_20")) {
			preludeUse = false
			continue
		}
		out = append(out, l)
	}
	return strings.Join(out, "\n")
}

// src returns the test input testdata/<path>.
func src(t *testing.T, path string) []byte {
	b, err := os.ReadFile("testdata/" + path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// lineDiff shows the first differing line of want and got with context.
func lineDiff(want, got string) string {
	w, g := strings.Split(want, "\n"), strings.Split(got, "\n")
	for i := 0; i < len(w) || i < len(g); i++ {
		var wl, gl string
		if i < len(w) {
			wl = w[i]
		}
		if i < len(g) {
			gl = g[i]
		}
		if wl != gl {
			lo := max(0, i-5)
			return "context:\n" + strings.Join(w[lo:i], "\n") + "\nwant: " + wl + "\ngot:  " + gl
		}
	}
	return ""
}

// expandDerivesInItems expands the derives of items (recursively into
// modules and function bodies) and returns the items with the derived
// impls following each annotated item.
func expandDerivesInItems(t *testing.T, h *testHost, items []*syntax.Item) []*syntax.Item {
	var out []*syntax.Item
	for _, it := range items {
		expandDerivesInside(t, h, it)
		out = append(out, it)
		for _, a := range expandItemDerives(t, h, ItemAnnotatable(it)) {
			out = append(out, a.Item)
		}
	}
	return out
}

// expandDerivesInside expands derives nested in modules and fn bodies.
func expandDerivesInside(t *testing.T, h *testHost, it *syntax.Item) {
	switch k := it.Kind.(type) {
	case *syntax.ItemMod:
		k.Items = expandDerivesInItems(t, h, k.Items)
	case *syntax.Fn:
		if k.Body == nil {
			return
		}
		var stmts []*syntax.Stmt
		for _, s := range k.Body.Stmts {
			stmts = append(stmts, s)
			si, ok := s.Kind.(*syntax.StmtItem)
			if !ok {
				continue
			}
			expandDerivesInside(t, h, si.Item)
			for _, a := range expandItemDerives(t, h, StmtAnnotatable(s)) {
				stmts = append(stmts, a.Stmt)
			}
		}
		k.Body.Stmts = stmts
	}
}

// expandItemDerives removes the `#[derive]`/`#[derive_const]` attributes of
// the annotated item and runs each derive they list, in order, as the
// expansion driver does: an expansion for the attribute, and a child
// expansion per derive path.
func expandItemDerives(t *testing.T, h *testHost, ann Annotatable) []Annotatable {
	out, err := expandItemDerivesErr(t, h, ann)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// expandItemDerivesErr is expandItemDerives returning the first derive
// error.
func expandItemDerivesErr(t *testing.T, h *testHost, ann Annotatable) ([]Annotatable, error) {
	var item *syntax.Item
	if ann.Kind == AnnItem {
		item = ann.Item
	} else {
		item = ann.Stmt.Kind.(*syntax.StmtItem).Item
	}
	var deriveAttrs []*syntax.Attribute
	var kept []*syntax.Attribute
	for _, a := range item.Attrs {
		if a.HasName("derive") || a.HasName("derive_const") {
			deriveAttrs = append(deriveAttrs, a)
		} else {
			kept = append(kept, a)
		}
	}
	if len(deriveAttrs) == 0 {
		return nil, nil
	}
	item.Attrs = kept

	// The impls of a later derive attribute end up before those of an
	// earlier one: each expansion's output is placed right after the item.
	var out []Annotatable
	for _, attr := range deriveAttrs {
		var attrOut []Annotatable
		isConst := attr.HasName("derive_const")
		list, ok := attr.MetaItemList()
		if !ok {
			t.Fatalf("malformed derive attribute")
		}
		saved := h.expn
		h.enter(attr.AttrPath()[0], base.MacroAttr, attr.Span)
		h.deriveCopy, h.deriveOrd = false, false
		for i := range list {
			switch list[i].Item.Path.Segments[len(list[i].Item.Path.Segments)-1].Ident.Name {
			case "Copy":
				h.deriveCopy = true
			case "Ord":
				h.deriveOrd = true
			}
		}
		for i := range list {
			mi := list[i].Item
			name := mi.Path.Segments[len(mi.Path.Segments)-1].Ident.Name
			b, ok := Lookup(name)
			if !ok || b.Kind != BuiltinDerive {
				t.Fatalf("no builtin derive %q", name)
			}
			parent := h.expn
			h.enter(name, base.MacroDerive, mi.Path.Span)
			res, err := b.Attr(h.cx(), mi.Path.Span, mi, ann.Clone(), isConst)
			h.expn = parent
			if err != nil {
				return nil, err
			}
			attrOut = append(attrOut, res...)
		}
		h.expn = saved
		out = append(attrOut, out...)
	}
	return out, nil
}

// TestDeriveErrors checks the errors rustc reports for invalid derive
// input (messages as printed by rustc).
func TestDeriveErrors(t *testing.T) {
	cases := []struct{ src, msg string }{
		{"#[derive(Debug)] union U { a: u8 }", "this trait cannot be derived for unions"},
		{"#[derive(Default)] enum E { A, B }", "`#[derive(Default)]` on enum with no `#[default]`"},
		{"#[derive(Default)] enum E { #[default] A, #[default] B }", "multiple declared defaults"},
		{"#[derive(Default)] enum E { #[default] A(u8) }", "the `#[default]` attribute may only be used on unit enum variants"},
		{"#[derive(Default)] enum E { #[default] #[non_exhaustive] A }", "default variant must be exhaustive"},
		{"#[derive(Default)] enum E { #[default] #[default] A }", "multiple `#[default]` attributes"},
		{"#[derive(Default)] enum E { #[default = 1] A }", "`#[default]` attribute does not accept a value"},
		{"#[derive(Default)] struct S { #[default] a: u8 }", "the `#[default]` attribute may only be used on unit enum variants"},
		{"#[derive(std::from::From)] enum E { A }", "`#[derive(From)]` used on an enum"},
		{"#[derive(std::from::From)] struct S(u8, u8);", "`#[derive(From)]` used on a struct with multiple fields"},
		{"#[derive(std::from::From)] struct S;", "`#[derive(From)]` used on a struct with no fields"},
		{"#[derive(std::from::From)] union U { a: u8 }", "`#[derive(From)]` used on a union"},
		{"#[derive(Clone)] struct S<T>(m!());", "`derive` cannot be used on items with type macros"},
		{"#[derive(CoercePointee)] #[repr(transparent)] struct S<T>(Box<T>);", "`derive(CoercePointee)` requires `T` to be marked `?Sized`"},
		{"#[derive(CoercePointee)] #[repr(transparent)] struct S<T: ?Sized, U>(Box<T>, U);",
			"exactly one generic type parameter must be marked as `#[pointee]` to derive `CoercePointee` traits"},
		{"#[derive(CoercePointee)] #[repr(transparent)] struct S<#[pointee] T: ?Sized, #[pointee] U: ?Sized>(Box<T>, Box<U>);",
			"only one type parameter can be marked as `#[pointee]` when deriving `CoercePointee` traits"},
		{"#[derive(CoercePointee)] #[repr(transparent)] enum E<T: ?Sized> { A(Box<T>) }",
			"`CoercePointee` can only be derived on `struct`s with `#[repr(transparent)]`"},
		{"#[derive(CoercePointee)] #[repr(transparent)] struct S;", "`CoercePointee` can only be derived on `struct`s with at least one field"},
		{"#[derive(CoercePointee)] #[repr(transparent)] struct S(Box<u8>);",
			"`CoercePointee` can only be derived on `struct`s that are generic over at least one type"},
		{"#[derive(CoercePointee)] #[repr(transparent)] struct S<T: ?Sized>(#[pointee] Box<T>);",
			"the `#[pointee]` attribute may only be used on generic parameters"},
		{"#[derive(Reborrow)] enum E { A }", "`derive(Reborrow)` is only supported for structs, not enums"},
		{"#[derive(CoerceShared)] struct S<'a>(&'a mut u8);", "`derive(CoerceShared)` requires exactly one `#[coerce_shared(Target)]` attribute"},
		{"#[derive(CoerceShared)] #[coerce_shared(R<'a>)] #[coerce_shared(R<'a>)] struct S<'a>(&'a mut u8);",
			"duplicate `#[coerce_shared(Target)]` attribute for `derive(CoerceShared)`"},
		{"#[derive(CoerceShared)] #[coerce_shared(R)] struct S<'a>(&'a mut u8);", malformedCoerceShared},
		{"#[derive(CoerceShared)] #[coerce_shared(&'a u8)] struct S<'a>(&'a mut u8);", malformedCoerceShared},
		{`#[derive(CoerceShared)] #[coerce_shared = "x"] struct S<'a>(&'a mut u8);`, malformedCoerceShared},
	}
	for _, c := range cases {
		h := newTestHost(t, base.Edition2021)
		f := h.addFile("<derive-error>", c.src)
		krate, err := syntax.ParseFile(h.sess, f)
		if err != nil {
			t.Fatalf("parse %q: %v", c.src, err)
		}
		_, err = expandItemDerivesErr(t, h, ItemAnnotatable(krate.Items[0]))
		if err == nil || err.Error() != c.msg {
			t.Errorf("%s:\n got error %v\nwant %s", c.src, err, c.msg)
		}
	}
}
