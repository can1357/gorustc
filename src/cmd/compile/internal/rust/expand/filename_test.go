package expand

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/session"
)

// fileNameTree is a multi-file crate whose `file!()` values cover the
// crate root, module files (`foo.rs`, `foo/mod.rs`, nested), `#[path]`
// (including `..`), `include!` and `include_str!`-adjacent naming.
var fileNameTree = map[string]string{
	"proj/src/lib.rs": `pub const ROOT: &str = file!();
pub mod a;
pub mod d;
#[path = "../extra/p.rs"]
pub mod p;
include!("inc/i.rs");
pub mod m {
    pub mod n;
}
`,
	"proj/src/a.rs":     "pub const A: &str = file!();\npub mod b;\n",
	"proj/src/a/b.rs":   "pub const B: &str = file!();\n",
	"proj/src/d/mod.rs": "pub const D: &str = file!();\npub mod e;\n",
	"proj/src/d/e.rs":   "pub const E: &str = file!();\n",
	"proj/extra/p.rs":   "pub const P: &str = file!();\npub mod q;\n",
	"proj/extra/q.rs":   "pub const Q: &str = file!();\n",
	"proj/src/inc/i.rs": "pub const I: &str = file!();\n",
	"proj/src/m/n.rs":   "pub const N: &str = file!();\n",
}

// fileNameCases: how rustc is invoked (work dir relative to the temp
// dir, root as given; "@DIR@" stands for the temp dir) and remappings.
var fileNameCases = []struct {
	name, workDir, root string
	remap               [][2]string
}{
	{name: "relative", workDir: "proj", root: "src/lib.rs"},
	{name: "relative_dot", workDir: "proj", root: "./src/lib.rs"},
	{name: "from_parent", workDir: ".", root: "proj/src/lib.rs"},
	{name: "absolute", workDir: "proj", root: "@DIR@/proj/src/lib.rs"},
	{name: "remap_abs", workDir: "proj", root: "@DIR@/proj/src/lib.rs", remap: [][2]string{{"@DIR@/proj", "/remapped"}}},
	{name: "remap_rel", workDir: "proj", root: "src/lib.rs", remap: [][2]string{{"src", "SRC"}, {"src/a", "AAA"}}},
	{name: "remap_nomatch_partial", workDir: "proj", root: "src/lib.rs", remap: [][2]string{{"sr", "X"}}},
}

// TestFileNames compares `file!()` values with rustc (goldens in
// testdata/filename, regenerated with -update).
func TestFileNames(t *testing.T) {
	for _, c := range fileNameCases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			writeTree(t, dir, fileNameTree)
			sub := func(s string) string { return strings.ReplaceAll(s, "@DIR@", dir) }
			wd := filepath.Join(dir, c.workDir)
			root := sub(c.root)
			var remap []session.RemapPrefix
			var extra []string
			for _, r := range c.remap {
				remap = append(remap, session.RemapPrefix{From: sub(r[0]), To: r[1]})
				extra = append(extra, "--remap-path-prefix", sub(r[0])+"="+r[1])
			}
			extra = append(extra, "--crate-name", "lib")
			golden := filepath.Join("testdata/filename", c.name+".expanded")
			if *update {
				os.MkdirAll("testdata/filename", 0o755)
				out := rustcExpandedIn(t, wd, root, "2021", extra...)
				if err := os.WriteFile(golden, []byte(strings.ReplaceAll(out, dir, "@DIR@")), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			want, err := os.ReadFile(golden)
			if err != nil {
				t.Skip("no golden (run with -update)")
			}
			abs := root
			if !filepath.IsAbs(abs) {
				abs = filepath.Join(wd, root)
			}
			res, sm, _, err := expandFile(t, testCrate{root: abs, rootName: root, workDir: wd, remap: remap,
				edition: base.Edition2021, name: "lib"})
			if err != nil {
				t.Fatalf("expand: %v", err)
			}
			got := strings.ReplaceAll(printExpanded(res, sm, abs), dir, "@DIR@")
			if got != string(want) {
				t.Errorf("mismatch with rustc: %s\n--- got:\n%s", diffLines(string(want), got), got)
			}
		})
	}
}
