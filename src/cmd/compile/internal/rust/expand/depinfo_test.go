package expand

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"cmd/compile/internal/rust/base"
)

// TestDepInfo compares DepInfo with the dep-info rustc writes
// (`--emit=dep-info`): the file list of the output rule and the
// `# env-dep:` lines.
func TestDepInfo(t *testing.T) {
	rustc := filepath.Join(toolchain(), "bin/rustc")
	if _, err := os.Stat(rustc); err != nil {
		t.Skipf("toolchain not installed: %v", err)
	}
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{
		"src/lib.rs": `mod a;
#[path = "../other/o.rs"]
mod o;
include!("inc.rs");
pub const S: &str = include_str!("data/s.txt");
pub const B: &[u8] = include_bytes!("data/b.bin");
pub const E: &str = env!("GORUSTC_DEPINFO_SET");
pub const O: Option<&str> = option_env!("GORUSTC_DEPINFO_UNSET");
`,
		"src/a.rs":       "mod b;\npub const X: &str = include_str!(\"../src/data/s.txt\");\n",
		"src/a/b.rs":     "",
		"other/o.rs":     "",
		"src/inc.rs":     "pub fn inc() {}\n",
		"src/data/s.txt": "text",
		"src/data/b.bin": "\xff\xfe\x00",
	})
	env := map[string]string{"GORUSTC_DEPINFO_SET": "v1"}
	cmd := exec.Command(rustc, "--edition", "2021", "--crate-type", "lib", "--crate-name", "lib", "--emit=dep-info",
		"-o", "out.d", "src/lib.rs")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GORUSTC_DEPINFO_SET=v1")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("rustc: %v\n%s", err, out)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "out.d"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(raw), "\n")
	want := strings.TrimSpace(strings.SplitN(lines[0], ":", 2)[1])
	var wantEnv []string
	for _, l := range lines {
		if rest, ok := strings.CutPrefix(l, "# env-dep:"); ok {
			wantEnv = append(wantEnv, rest)
		}
	}

	res, _, _, err := expandFile(t, testCrate{root: filepath.Join(dir, "src/lib.rs"), rootName: "src/lib.rs", workDir: dir,
		edition: base.Edition2021, name: "lib", env: env})
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(res.DepInfo.Files, " ")
	if got != want {
		t.Errorf("files:\n got %s\nwant %s", got, want)
	}
	var gotEnv []string
	for _, e := range res.DepInfo.Env {
		s := e.Name
		if e.Set {
			s += "=" + e.Value
		}
		gotEnv = append(gotEnv, s)
	}
	if strings.Join(gotEnv, ",") != strings.Join(wantEnv, ",") {
		t.Errorf("env deps: got %v, want %v", gotEnv, wantEnv)
	}
}
