package lower

import (
	"bufio"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"

	"cmd/compile/internal/rust/base"
)

// HirIds of lifetimes are not allocated (lifetimes are erased), so local
// ids differ from rustc's; dumps are compared after renumbering. That only
// works if the ids we do allocate come in rustc's relative order. These
// tests check it: testdata/**/*.hirorder hold, per owner, the node kinds
// of rustc's `-Zunpretty=hir-tree` in local id order with lifetime nodes
// removed (regenerate with GORUSTC_REGEN_HIRORDER=1, see regen.sh).

var (
	hirTreeOwner   = regexp.MustCompile(`^DefId\(\d+:\d+ ~ [^\]]*\]([^)]*)\) => OwnerNodes \{$`)
	hirTreeOpen    = regexp.MustCompile(`^(\s*)(?:[\w#]+: )?(\w+) ?[{(]$`)
	hirTreeClose   = regexp.MustCompile(`^(\s*)[})\]],?$`)
	hirTreeHirId   = regexp.MustCompile(`^(\s*)(?:hir_id|hir_ref_id): HirId\(DefId\(.*\)\.(\d+)\),$`)
	hirTreeBareId  = regexp.MustCompile(`^(\s*)HirId\(DefId\(.*\)\.(\d+)\),?$`)
	hirTreeLtParam = regexp.MustCompile(`^\s*kind: Lifetime \{$`)
	hirTreeRegion  = regexp.MustCompile(`^\s*kind: RegionPredicate\($`)
)

// parseHirTree extracts, per owner (def path without the crate), the
// kinds of the nodes in local id order, dropping lifetimes and lifetime
// parameters.
func parseHirTree(text string) map[string][]string {
	type frame struct {
		indent int
		name   string
		id     int // local id recorded for this struct, or -1
	}
	out := map[string][]string{}
	var owner string
	var kinds map[int]string
	var stack []frame
	flush := func() {
		if kinds == nil {
			return
		}
		ids := make([]int, 0, len(kinds))
		for id := range kinds {
			ids = append(ids, id)
		}
		sort.Ints(ids)
		var seq []string
		for _, id := range ids {
			if k := kinds[id]; k != "Lifetime" && k != "LifetimeParam" {
				seq = append(seq, k)
			}
		}
		out[owner] = seq
	}
	sc := bufio.NewScanner(strings.NewReader(text))
	sc.Buffer(make([]byte, 1<<20), 1<<26)
	for sc.Scan() {
		line := sc.Text()
		if m := hirTreeOwner.FindStringSubmatch(line); m != nil {
			flush()
			owner, kinds, stack = m[1], map[int]string{}, nil
			continue
		}
		if kinds == nil {
			continue
		}
		if m := hirTreeHirId.FindStringSubmatch(line); m != nil && len(stack) > 0 {
			id, _ := strconv.Atoi(m[2])
			top := &stack[len(stack)-1]
			if _, seen := kinds[id]; !seen && top.name != "BodyId" { // a BodyId names its value expr
				kinds[id] = top.name
			}
			top.id = id
			continue
		}
		if m := hirTreeBareId.FindStringSubmatch(line); m != nil && len(stack) > 0 {
			kind := map[string]string{"Tuple": "Ctor", "Unit": "Ctor", "Nested": "UseTree"}[stack[len(stack)-1].name]
			if kind != "" {
				id, _ := strconv.Atoi(m[2])
				if _, seen := kinds[id]; !seen {
					kinds[id] = kind
				}
			}
			continue
		}
		if hirTreeLtParam.MatchString(line) && len(stack) > 0 {
			if top := stack[len(stack)-1]; top.name == "GenericParam" && top.id >= 0 {
				kinds[top.id] = "LifetimeParam"
			}
		}
		if hirTreeRegion.MatchString(line) && len(stack) > 0 {
			if top := stack[len(stack)-1]; top.name == "WherePredicate" && top.id >= 0 {
				kinds[top.id] = "Lifetime" // region predicates are erased
			}
		}
		if m := hirTreeOpen.FindStringSubmatch(line); m != nil {
			stack = append(stack, frame{indent: len(m[1]), name: m[2], id: -1})
			continue
		}
		if m := hirTreeClose.FindStringSubmatch(line); m != nil {
			ind := len(m[1])
			for len(stack) > 0 && stack[len(stack)-1].indent >= ind {
				stack = stack[:len(stack)-1]
			}
		}
	}
	flush()
	return out
}

// ourHirOrder lists, per owner, the node kinds of our lowering in local
// id order.
func ourHirOrder(c *testCrate) map[string][]string {
	out := map[string][]string{}
	for d, info := range c.lowerAll() {
		var seq []string
		for id, n := range info.Nodes.All() {
			if id.Local == 0 {
				continue
			}
			name := reflect.TypeOf(n).Elem().Name()
			switch name {
			case "VariantData":
				name = "Ctor"
			case "Infer":
				name = "InferArg"
			}
			seq = append(seq, name)
		}
		out[c.tcx.DefPath(d).StringNoCrateVerbose()] = seq
	}
	return out
}

// hirOrderInputs lists the lowering inputs with their rustc invocation.
func hirOrderInputs(t *testing.T) []struct{ file, golden, ed, crateType string } {
	var out []struct{ file, golden, ed, crateType string }
	for _, f := range fixtures(t, "t0/*.expanded.rs") {
		out = append(out, struct{ file, golden, ed, crateType string }{f, strings.TrimSuffix(f, ".expanded.rs") + ".hirorder", "2021", "bin"})
	}
	for _, f := range fixtures(t, "snippets/*.rs") {
		src, _ := os.ReadFile(f)
		ed := map[base.Edition]string{base.Edition2015: "2015", base.Edition2018: "2018", base.Edition2021: "2021", base.Edition2024: "2024"}[snippetEdition(string(src))]
		stem := strings.TrimSuffix(f, ".rs")
		out = append(out, struct{ file, golden, ed, crateType string }{stem + ".expanded", stem + ".hirorder", ed, "lib"})
	}
	return out
}

var injectedPrelude = regexp.MustCompile(`(?m)^#!\[feature\(prelude_import\)\]\n|^#!\[no_std\]\n|^extern crate std;\n|^#\[prelude_import\]\nuse [^;]*;\n`)

// stripInjectedPrelude removes the standard library injection that
// -Zunpretty=expanded prints.
func stripInjectedPrelude(src string) string { return injectedPrelude.ReplaceAllString(src, "") }

// TestRegenHirOrder writes the .hirorder goldens from the real rustc
// (GORUSTC_REGEN_HIRORDER=1; TC selects the toolchain).
func TestRegenHirOrder(t *testing.T) {
	if os.Getenv("GORUSTC_REGEN_HIRORDER") == "" {
		t.Skip("set GORUSTC_REGEN_HIRORDER=1 to regenerate")
	}
	tc := os.Getenv("TC")
	if tc == "" {
		tc = filepath.Join(os.Getenv("HOME"), ".rustup/toolchains/nightly-2026-11-08-x86_64-unknown-linux-gnu")
	}
	for _, in := range hirOrderInputs(t) {
		// rustc injects its own prelude: drop the one -Zunpretty=expanded
		// printed so owners keep the disambiguators of our input.
		srcb, err := os.ReadFile(in.file)
		if err != nil {
			t.Fatal(err)
		}
		tmp := filepath.Join(t.TempDir(), "x.rs")
		if err := os.WriteFile(tmp, []byte(stripInjectedPrelude(string(srcb))), 0o644); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(filepath.Join(tc, "bin/rustc"), "--edition", in.ed, "--crate-type", in.crateType,
			"--crate-name", "x", "-Zunpretty=hir-tree", tmp)
		outb, err := cmd.Output()
		if err != nil {
			os.Remove(in.golden)
			t.Logf("%s: rustc failed, no golden", in.file)
			continue
		}
		tree := parseHirTree(string(outb))
		owners := make([]string, 0, len(tree))
		for o := range tree {
			owners = append(owners, o)
		}
		sort.Strings(owners)
		var sb strings.Builder
		for _, o := range owners {
			sb.WriteString(o + "\t" + strings.Join(tree[o], " ") + "\n")
		}
		if err := os.WriteFile(in.golden, []byte(sb.String()), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// TestHirIdOrderVsRustc checks that within every owner our HirIds come in
// rustc's order once rustc's lifetime nodes are removed.
func TestHirIdOrderVsRustc(t *testing.T) {
	inputs := structureInputs(t)
	for _, in := range hirOrderInputs(t) {
		gold, err := os.ReadFile(in.golden)
		if err != nil {
			continue // rustc could not compile this expanded text
		}
		want := map[string][]string{}
		for _, l := range strings.Split(strings.TrimRight(string(gold), "\n"), "\n") {
			owner, kinds, _ := strings.Cut(l, "\t")
			want[owner] = strings.Fields(kinds)
		}
		name := filepath.Base(in.file)
		if strings.HasSuffix(name, ".expanded") {
			name = strings.TrimSuffix(name, ".expanded") + ".rs"
		}
		src, ok := inputs[name]
		if !ok {
			t.Fatalf("no input %s", name)
		}
		t.Run(name, func(t *testing.T) {
			c := newTestCrate(t, src.src, src.ed)
			for owner, got := range ourHirOrder(c) {
				w, ok := want[owner]
				if !ok {
					t.Errorf("owner %q not in rustc's HIR", owner)
					continue
				}
				if strings.Join(got, " ") != strings.Join(w, " ") {
					t.Errorf("owner %q: HirId order differs (-rustc +ours):\n%s", owner,
						diffLines(strings.Join(w, "\n"), strings.Join(got, "\n")))
				}
			}
		})
	}
}
