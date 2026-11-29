package expand

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"cmd/compile/internal/rust/base"
)

// modCases are out-of-line module layouts, compared with rustc
// (goldens in testdata/mod). Every tree has its root at lib.rs.
var modCases = []struct {
	name  string
	files map[string]string
}{
	{"file_and_dir", map[string]string{
		"lib.rs": "mod a;\nmod d;\n", "a.rs": "pub mod b;\n", "a/b.rs": "pub fn b() {}\n",
		"d/mod.rs": "pub mod e;\n", "d/e.rs": "pub fn e() {}\n"}},
	{"path_attr_file", map[string]string{
		"lib.rs": "#[path = \"x/y.rs\"]\nmod a;\n", "x/y.rs": "mod c;\n", "x/c.rs": "pub fn c() {}\n"}},
	{"path_attr_inline", map[string]string{
		"lib.rs": "#[path = \"dir\"]\nmod m {\n    mod n;\n}\n", "dir/n.rs": "pub fn n() {}\n"}},
	{"inline_in_non_mod_rs", map[string]string{
		"lib.rs": "mod a;\n", "a.rs": "mod inner {\n    mod deep;\n}\n", "a/inner/deep.rs": "pub fn deep() {}\n"}},
	{"path_in_inline_mod", map[string]string{
		"lib.rs": "mod m {\n    #[path = \"p.rs\"]\n    mod q;\n}\n", "m/p.rs": "pub fn q() {}\n"}},
	{"path_inline_in_file_mod", map[string]string{
		"lib.rs": "mod a;\n", "a.rs": "#[path = \"q\"]\nmod x {\n    mod y;\n}\n", "q/y.rs": "pub fn y() {}\n"}},
	{"mod_in_block_with_path", map[string]string{
		"lib.rs": "fn f() {\n    #[path = \"blk.rs\"]\n    mod blk;\n}\n", "blk.rs": "pub fn blk() {}\n"}},
	{"macro_generated_mod", map[string]string{
		"lib.rs": "macro_rules! gen { () => { mod g; } }\nmod a;\n", "a.rs": "gen!();\n", "a/g.rs": "pub fn g() {}\n"}},
	{"cfg_mod_not_loaded", map[string]string{
		"lib.rs": "#[cfg(windows)]\nmod missing;\nmod a;\n", "a.rs": "pub fn a() {}\n"}},
	{"cfg_attr_path", map[string]string{
		"lib.rs": "#[cfg_attr(unix, path = \"alt.rs\")]\nmod a;\n", "alt.rs": "pub fn alt() {}\n"}},
	{"inner_cfg_false", map[string]string{
		"lib.rs": "mod a;\nmod b;\n", "a.rs": "#![cfg(windows)]\npub fn a() {}\n", "b.rs": "#![cfg_attr(unix, allow(dead_code))]\npub fn b() {}\n"}},
	{"nested_path_dirs", map[string]string{
		"lib.rs": "mod a {\n    pub mod b {\n        pub mod c;\n    }\n}\n", "a/b/c.rs": "pub mod d;\n", "a/b/c/d.rs": "pub fn d() {}\n"}},
	{"path_to_mod_rs_sibling", map[string]string{
		"lib.rs": "#[path = \"other/thing.rs\"]\nmod t;\n", "other/thing.rs": "mod sib;\n", "other/sib.rs": "pub fn s() {}\n"}},
	{"dotdot_path", map[string]string{
		"src/lib.rs": "#[path = \"../shared/s.rs\"]\nmod s;\n", "shared/s.rs": "pub fn file() -> &'static str { file!() }\n"}},
}

func TestModuleLookup(t *testing.T) {
	for _, c := range modCases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			writeTree(t, dir, c.files)
			rootRel := "lib.rs"
			if _, ok := c.files["src/lib.rs"]; ok {
				rootRel = "src/lib.rs"
			}
			root := filepath.Join(dir, rootRel)
			golden := filepath.Join("testdata/mod", c.name+".expanded")
			if *update {
				os.MkdirAll("testdata/mod", 0o755)
				out := rustcExpandedIn(t, dir, rootRel, "2021", "--crate-name", "lib")
				if err := os.WriteFile(golden, []byte(out), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			want, err := os.ReadFile(golden)
			if err != nil {
				t.Skip("no golden (run with -update)")
			}
			res, sm, _, err := expandFile(t, testCrate{root: root, edition: base.Edition2021, name: "lib", workDir: dir})
			if err != nil {
				t.Fatalf("expand: %v", err)
			}
			checkNodeIds(t, res.Crate)
			got := printExpanded(res, sm, root)
			if got != string(want) {
				t.Errorf("mismatch with rustc: %s\n--- got:\n%s", diffLines(string(want), got), got)
			}
		})
	}
}

// TestModuleErrors checks the module lookup errors.
func TestModuleErrors(t *testing.T) {
	cases := []struct {
		name  string
		files map[string]string
		want  string
	}{
		{"not_found", map[string]string{"lib.rs": "mod nope;\n"}, "file not found for module `nope`"},
		{"both", map[string]string{"lib.rs": "mod a;\n", "a.rs": "", "a/mod.rs": ""}, "file for module `a` found at both"},
		{"circular", map[string]string{"lib.rs": "#[path = \"lib.rs\"]\nmod again;\n"}, "circular modules"},
		{"in_block", map[string]string{"lib.rs": "fn f() { mod blk; }\n", "blk.rs": ""}, "cannot declare a non-inline module inside a block"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			writeTree(t, dir, c.files)
			_, _, _, err := expandFile(t, testCrate{root: filepath.Join(dir, "lib.rs"), edition: base.Edition2021})
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("got error %v, want %q", err, c.want)
			}
		})
	}
}

// TestModulePrefetch checks that statically known module files are parsed
// ahead of expansion and handed to it (hits), while macro-generated,
// cfg_attr-dependent and cfg'd-out modules go through the inline path,
// with the same expansion result.
func TestModulePrefetch(t *testing.T) {
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{
		"lib.rs": "mod a;\nmod d;\n#[path = \"x/p.rs\"]\nmod p;\nmod m {\n    mod n;\n}\n" +
			"macro_rules! gen { () => { mod g; } }\ngen!();\n" +
			"#[cfg_attr(unix, path = \"alt.rs\")]\nmod c;\n#[cfg(windows)]\nmod w;\n",
		"a.rs": "pub mod b;\n", "a/b.rs": "pub fn b() {}\n",
		"d/mod.rs": "pub mod e;\n", "d/e.rs": "",
		"x/p.rs": "mod q;\n", "x/q.rs": "",
		"m/n.rs": "", "g.rs": "pub fn g() {}\n", "alt.rs": "",
	})
	sm := base.NewSourceMap()
	var cx *ExtCtxt
	res, _, _, err := expandFile(t, testCrate{root: filepath.Join(dir, "lib.rs"), edition: base.Edition2021, sm: sm,
		inspect: func(c *ExtCtxt) { cx = c }})
	if err != nil {
		t.Fatal(err)
	}
	checkNodeIds(t, res.Crate)
	// a, a/b, d, d/e, p, q, m/n are prefetched; g (macro output) and
	// c (cfg_attr) are parsed inline; w is configured out.
	if cx.prefetch.hits != 7 {
		t.Errorf("prefetch hits %d, want 7", cx.prefetch.hits)
	}
	got := strings.Join(res.DepInfo.Files, " ")
	// Load order as without prefetching: `c` is loaded when collected,
	// `g` only once `gen!()` has expanded.
	want := "lib.rs a.rs a/b.rs d/mod.rs d/e.rs x/p.rs x/q.rs m/n.rs alt.rs g.rs"
	if got != want {
		t.Errorf("dep files %s, want %s", got, want)
	}
}
