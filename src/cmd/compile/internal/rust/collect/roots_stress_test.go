//go:build collect_stress

package collect_test

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/collect"
	"cmd/compile/internal/rust/driver"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/pipeline"
	"cmd/compile/internal/rust/resolve"
	"cmd/compile/internal/rust/syntax"
)

// rootClass is mono's scanCrate classification of a crate's
// attribute-rooted items (the root-crate static loop over hir_crate_items
// is the same on both sides and left out; lazy builtins are keyed by
// definition instead of symbol).
type rootClass struct {
	roots, lazy, exported []base.DefId
	globalAlloc, allocErr bool
}

// rootClassDirect re-implements scanCrate's decision from CodegenFnAttrs.
func rootClassDirect(tcx *middle.Ctxt, c base.CrateNum, isRoot bool) rootClass {
	var out rootClass
	builtins := syntax.ContainsAttrName(tcx.HirKrateAttrs(c), "compiler_builtins")
	for _, def := range tcx.CrateCodegenAttrItems(c) {
		kind := tcx.DefKind(def)
		switch kind {
		case base.DefGlobalAsm:
			out.roots = append(out.roots, def)
			continue
		case base.DefStatic, base.DefFn, base.DefAssocFn:
		default:
			continue
		}
		static := kind == base.DefStatic
		a := tcx.CodegenFnAttrs(def)
		extern := a.ContainsExternIndicator()
		used := a.Flags&(middle.AttrUsedCompiler|middle.AttrUsedLinker) != 0
		if !(extern || used || (static && isRoot)) {
			continue
		}
		if builtins && extern && !used {
			out.lazy = append(out.lazy, def)
			continue
		}
		if !static && tcx.DefHasTypeOrConstParams(def) {
			continue
		}
		out.roots = append(out.roots, def)
		stdInternal := a.Has(middle.AttrRustcStdInternalSymbol) || a.Has(middle.AttrExternallyImplementableItem)
		if extern && !stdInternal && !builtins {
			out.exported = append(out.exported, def)
		}
		if kind == base.DefFn && stdInternal {
			switch n, _ := tcx.OptItemName(def); n {
			case "__rust_alloc":
				out.globalAlloc = true
			case "__rust_alloc_error_handler":
				out.allocErr = true
			}
		}
	}
	return out
}

// rootClassRows derives the same classification from the roots table plus
// the definition table only.
func rootClassRows(tcx *middle.Ctxt, c base.CrateNum, isRoot bool, rows []middle.RootItem) rootClass {
	var out rootClass
	builtins := syntax.ContainsAttrName(tcx.HirKrateAttrs(c), "compiler_builtins")
	for _, r := range rows {
		if r.Role&middle.RootGlobalAsm != 0 {
			out.roots = append(out.roots, r.Def)
			continue
		}
		kind := tcx.DefKind(r.Def)
		static := kind == base.DefStatic
		extern := r.Role&middle.RootExtern != 0
		used := r.Role&middle.RootUsed != 0
		if !(extern || used || (static && isRoot)) {
			continue
		}
		if builtins && extern && !used {
			out.lazy = append(out.lazy, r.Def)
			continue
		}
		if !static && r.Generic {
			continue
		}
		out.roots = append(out.roots, r.Def)
		stdInternal := r.Role&middle.RootStdInternal != 0
		if extern && !stdInternal && !builtins {
			out.exported = append(out.exported, r.Def)
		}
		if kind == base.DefFn && stdInternal {
			switch n, _ := tcx.OptItemName(r.Def); n {
			case "__rust_alloc":
				out.globalAlloc = true
			case "__rust_alloc_error_handler":
				out.allocErr = true
			}
		}
	}
	return out
}

// TestCodegenRootsEquality checks, on every crate of a std hello-world
// session, that mono's root classification derived from
// crate_codegen_roots equals the one computed directly from
// codegen_fn_attrs, also with every crate treated as the root crate, and
// that crate_native_libs equals the direct conversion of
// NativeLibraries. Run on demand:
//
//	GORUSTC_COLLECT_STRESS=1 go test -tags collect_stress -run TestCodegenRootsEquality -v cmd/compile/internal/rust/collect
func TestCodegenRootsEquality(t *testing.T) {
	if os.Getenv("GORUSTC_COLLECT_STRESS") == "" {
		t.Skip("set GORUSTC_COLLECT_STRESS=1 to run")
	}
	pipeline.Install()
	dir := t.TempDir()
	src := filepath.Join(dir, "hello.rs")
	if err := os.WriteFile(src, []byte("fn main() { println!(\"hello\"); }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sess, err := driver.NewSession([]string{"--edition", "2024", "--crate-type", "bin", "--crate-name", "hello", src}, os.Environ(), dir)
	if err != nil {
		t.Fatal(err)
	}
	tcx := middle.New(sess)
	if _, err := resolve.RunEager(tcx); err != nil {
		t.Fatal(err)
	}
	var nRows, nRoots, nLazy, nExported, nLibs, mismatches int
	for _, cr := range sess.Graph.Crates {
		c := cr.Num
		rows := tcx.CrateCodegenRoots(c)
		nRows += len(rows)
		for _, isRoot := range []bool{false, true} {
			want := rootClassDirect(tcx, c, isRoot)
			got := rootClassRows(tcx, c, isRoot, rows)
			if !reflect.DeepEqual(want, got) {
				mismatches++
				t.Errorf("%s (root=%v): rows give %+v, direct %+v", cr.Name, isRoot, got, want)
			}
			if isRoot == (c == sess.Graph.Root) {
				nRoots += len(want.roots)
				nLazy += len(want.lazy)
				nExported += len(want.exported)
			}
		}
		libs := tcx.CrateNativeLibs(c)
		nLibs += len(libs)
		var direct []string
		for _, l := range collect.NativeLibraries(tcx, c) {
			if l.Relevant && l.Kind != collect.NativeLibWasmImportModule {
				direct = append(direct, l.Name)
			}
		}
		var names []string
		for _, l := range libs {
			names = append(names, l.Name)
		}
		if !reflect.DeepEqual(names, direct) {
			mismatches++
			t.Errorf("%s: native libs %v, direct %v", cr.Name, names, direct)
		}
	}
	t.Logf("crates=%d rows=%d roots=%d lazy=%d exported=%d nativeLibs=%d mismatches=%d",
		len(sess.Graph.Crates), nRows, nRoots, nLazy, nExported, nLibs, mismatches)
}
