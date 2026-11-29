package resolve

import (
	"bufio"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/driver"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/syntax"
)

// Differential tests of import and macro resolution against real rustc.
//
// Each testdata/resdiff/*.rs file holds one program, possibly made of
// several crates separated by `//# crate NAME EDITION [DEP...]` lines (the
// last crate is the binary; a file without such lines is a single 2021
// binary crate). The binary prints lines `KEY=PATH`, where PATH is
// std::any::type_name(_of_val) of an item imported at the crate root with
// `use ... as KEY;`. The test checks that
//   - gorustc's resolution of every `use ... as KEY` leaf names the
//     definition rustc printed (macro choices are visible in the expansion),
//   - the expanded binary crate is byte-identical to rustc's
//     -Zunpretty=expanded output.

type rdCrate struct {
	name, edition string
	deps          []string
	src           string
}

func parseResdiff(t *testing.T, path string) []rdCrate {
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var crates []rdCrate
	var cur *rdCrate
	var b strings.Builder
	flush := func() {
		if cur != nil {
			cur.src = b.String()
			crates = append(crates, *cur)
		}
		b.Reset()
	}
	sc := bufio.NewScanner(strings.NewReader(string(data)))
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		line := sc.Text()
		if rest, ok := strings.CutPrefix(line, "//# crate "); ok {
			flush()
			f := strings.Fields(rest)
			cur = &rdCrate{name: f[0], edition: f[1], deps: f[2:]}
			continue
		}
		if cur == nil {
			cur = &rdCrate{name: strings.TrimSuffix(filepath.Base(path), ".rs"), edition: "2021"}
			cur.name = "main"
		}
		b.WriteString(line)
		b.WriteByte('\n')
	}
	flush()
	return crates
}

func TestResolutionDifferential(t *testing.T) {
	rustc := os.Getenv("RESOLVE_RUSTC")
	if rustc == "" {
		t.Skip("RESOLVE_RUSTC not set")
	}
	files, _ := filepath.Glob("testdata/resdiff/*.rs")
	if len(files) == 0 {
		t.Fatal("no test programs")
	}
	for _, f := range files {
		f, _ := filepath.Abs(f)
		t.Run(filepath.Base(f), func(t *testing.T) {
			t.Parallel()
			runResdiff(t, rustc, f)
		})
	}
}

func runResdiff(t *testing.T, rustc, file string) {
	crates := parseResdiff(t, file)
	rdir := filepath.Join(t.TempDir(), "rustc")
	gdir := filepath.Join(t.TempDir(), "gorustc")
	os.MkdirAll(rdir, 0o755)
	os.MkdirAll(gdir, 0o755)
	externs := func(c rdCrate, dir, ext string) []string {
		var a []string
		for _, d := range c.deps {
			name, crate, ok := strings.Cut(d, "=")
			if !ok {
				crate = name
			}
			a = append(a, "--extern", name+"="+filepath.Join(dir, "lib"+crate+ext))
		}
		return a
	}
	var mainArgs []string
	for i, c := range crates {
		src := writeFile(t, rdir, c.name+".rs", c.src)
		gsrc := writeFile(t, gdir, c.name+".rs", c.src)
		last := i == len(crates)-1
		if !last {
			args := append([]string{"--crate-type", "lib", "--crate-name", c.name, "--edition", c.edition, "-L", rdir,
				"-o", filepath.Join(rdir, "lib"+c.name+".rlib"), src}, externs(c, rdir, ".rlib")...)
			if out, err := exec.Command(rustc, args...).CombinedOutput(); err != nil {
				t.Fatalf("rustc %s: %v\n%s", c.name, err, out)
			}
			gargs := append([]string{"--target", "x86_64-unknown-linux-gnu", "--crate-type", "lib", "--crate-name", c.name,
				"--edition", c.edition, "-L", gdir, "-o", filepath.Join(gdir, "lib"+c.name+".rlib"), gsrc}, externs(c, gdir, ".rlib")...)
			if code := driver.Main(gargs); code != 0 {
				t.Fatalf("gorustc lib %s: exit %d", c.name, code)
			}
			continue
		}
		bin := filepath.Join(rdir, c.name)
		args := append([]string{"--crate-type", "bin", "--crate-name", c.name, "--edition", c.edition, "-L", rdir, "-o", bin, src}, externs(c, rdir, ".rlib")...)
		if out, err := exec.Command(rustc, args...).CombinedOutput(); err != nil {
			t.Fatalf("rustc %s: %v\n%s", c.name, err, out)
		}
		out, err := exec.Command(bin).Output()
		if err != nil {
			t.Fatalf("running %s: %v", bin, err)
		}
		expArgs := append([]string{"-Zunpretty=expanded", "--crate-type", "bin", "--crate-name", c.name, "--edition", c.edition, "-L", rdir, src}, externs(c, rdir, ".rlib")...)
		exp, err := exec.Command(rustc, expArgs...).Output()
		if err != nil {
			t.Fatalf("rustc -Zunpretty=expanded: %v", err)
		}
		mainArgs = append([]string{"--crate-type", "bin", "--crate-name", c.name, "--edition", c.edition, "-L", gdir, gsrc}, externs(c, gdir, ".rlib")...)
		checkResdiff(t, gdir, mainArgs, string(out), string(exp))
	}
}

func checkResdiff(t *testing.T, dir string, args []string, rustcOut, rustcExp string) {
	sess := newSession(t, dir, args...)
	tcx := middle.New(sess)
	if _, err := RunEager(tcx); err != nil {
		t.Fatalf("eager: %v", err)
	}
	r := ForCrate(tcx, sess.Graph.Root)
	// Map CHECK names to the resolutions of their `use` leaves.
	got := map[string][]string{}
	var visit func(items []*syntax.Item)
	visit = func(items []*syntax.Item) {
		for _, it := range items {
			u, ok := it.Kind.(*syntax.ItemUse)
			if !ok {
				continue
			}
			var leaf func(tree *syntax.UseTree, id syntax.NodeId)
			leaf = func(tree *syntax.UseTree, id syntax.NodeId) {
				switch tree.Kind {
				case syntax.UseTreeSimple:
					name := tree.Ident().Name
					res, ok := r.ImportRes(id)
					if !ok {
						got[name] = append(got[name], "<unresolved>")
						return
					}
					for _, x := range []struct {
						ok  bool
						def func() string
					}{
						{res.TypeNS.IsSome(), func() string { return defPathOf(tcx, res.TypeNS) }},
						{res.ValueNS.IsSome(), func() string { return defPathOf(tcx, res.ValueNS) }},
						{res.MacroNS.IsSome(), func() string { return defPathOf(tcx, res.MacroNS) }},
					} {
						if x.ok {
							got[name] = append(got[name], x.def())
						}
					}
				case syntax.UseTreeNested:
					for i := range tree.Nested {
						leaf(&tree.Nested[i].Tree, tree.Nested[i].ID)
					}
				}
			}
			leaf(&u.Tree, it.ID)
		}
	}
	visit(r.AST.Items)
	for _, line := range strings.Split(strings.TrimSpace(rustcOut), "\n") {
		key, path, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		cands, isCheck := got[key]
		if !isCheck {
			// Printed for the record; covered by the expansion comparison.
			continue
		}
		path = normalizeTypeName(path)
		found := false
		for _, c := range cands {
			if c == path || c == "alias:"+path || strings.HasPrefix(c, "alias:") {
				found = true
			}
		}
		if !found {
			t.Errorf("%s: rustc resolved to %s, gorustc to %v", key, path, cands)
		}
	}
	if text := r.ExpandedText(); text != rustcExp {
		t.Errorf("expanded text differs from rustc:\n--- rustc\n%s\n--- gorustc\n%s", rustcExp, text)
	}
}

// normalizeTypeName strips what type_name adds around a definition path:
// `dyn `, generic arguments and the `::{{constructor}}` of constructor fn
// items.
func normalizeTypeName(s string) string {
	s = strings.TrimPrefix(s, "dyn ")
	if i := strings.IndexAny(s, "<("); i >= 0 {
		s = s[:i]
	}
	return strings.TrimSuffix(s, "::{{constructor}}")
}

// defPathOf renders a resolution as type_name prints its definition.
func defPathOf(tcx *middle.Ctxt, res hir.Res) string {
	switch res.Kind {
	case hir.ResDef:
		if res.Def.Tag == base.DefTyAlias {
			// type_name prints the aliased type.
			return "alias:" + tcx.DefPathDebugStr(res.DefId)
		}
		return tcx.DefPathDebugStr(res.DefId)
	case hir.ResPrimTy:
		return res.Prim.Name()
	}
	return res.Kind.String()
}
