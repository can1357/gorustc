package syntax

import (
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"cmd/compile/internal/rust/base"
)

// TestStringify compares TTsToString with rustc's `stringify!` output for
// the table in print_tokens_cases_test.go (generated with real rustc).
func TestStringify(t *testing.T) {
	if len(stringifyCases) < 40 {
		t.Fatalf("only %d stringify cases", len(stringifyCases))
	}
	for _, tc := range stringifyCases {
		ed, ok := base.ParseEdition(tc.edition)
		if !ok {
			t.Fatalf("bad edition %q", tc.edition)
		}
		ts, err := Lex(tc.src, 1, LexOptions{Edition: ed, Strip: StripNothing})
		if err != nil {
			t.Errorf("lex %q: %v", tc.src, err)
			continue
		}
		got := TTsToString(ts, func(base.Span) base.Edition { return ed })
		if got != tc.want {
			t.Errorf("stringify!(%s) [%s]:\n got %q\nwant %q", tc.src, tc.edition, got, tc.want)
		}
	}
}

// TestStringifyFiles compares TTsToString over whole files with real
// rustc's `stringify!{<file>}`. It is opt-in:
//
//	RUST_STRINGIFY_FILES=dir[:dir...] [RUST_STRINGIFY_N=300] [RUST_STRINGIFY_EDITION=2024] \
//	    go test -run TestStringifyFiles -v cmd/compile/internal/rust/syntax
//
// It picks N files spread over the sorted list of .rs files (skipping files
// with a shebang, BOM, frontmatter or CR), compiles one program printing
// stringify! of each with $RUSTC (default: the pinned nightly toolchain),
// and compares the outputs.
func TestStringifyFiles(t *testing.T) {
	dirs := os.Getenv("RUST_STRINGIFY_FILES")
	if dirs == "" {
		t.Skip("set RUST_STRINGIFY_FILES to compare whole files with rustc's stringify!")
	}
	ed, ok := base.ParseEdition(os.Getenv("RUST_STRINGIFY_EDITION"))
	if !ok {
		ed = base.Edition2024
	}
	n := 300
	if v, err := strconv.Atoi(os.Getenv("RUST_STRINGIFY_N")); err == nil {
		n = v
	}
	rustc := os.Getenv("RUSTC")
	if rustc == "" {
		home, _ := os.UserHomeDir()
		rustc = filepath.Join(home, ".rustup/toolchains/nightly-2026-11-08-x86_64-unknown-linux-gnu/bin/rustc")
	}
	var all []string
	for _, d := range strings.Split(dirs, ":") {
		filepath.WalkDir(d, func(p string, de fs.DirEntry, err error) error {
			if err == nil && !de.IsDir() && strings.HasSuffix(p, ".rs") {
				all = append(all, p)
			}
			return nil
		})
	}
	sort.Strings(all)
	var files []string
	var srcs []string
	step := max(1, len(all)/max(n, 1))
	for i := 0; i < len(all) && len(files) < n; i += step {
		b, err := os.ReadFile(all[i])
		s := string(b)
		if err != nil || !utf8.ValidString(s) || len(s) > 200000 || strings.HasPrefix(s, "#!") ||
			strings.HasPrefix(s, "\uFEFF") || strings.HasPrefix(strings.TrimLeft(s, " \t\n"), "---") ||
			strings.Contains(s, "\r") {
			continue
		}
		if _, err := Lex(s, 1, LexOptions{Edition: ed, Strip: StripNothing}); err != nil {
			continue
		}
		files = append(files, all[i])
		srcs = append(srcs, s)
	}
	var prog strings.Builder
	prog.WriteString("#![allow(unused)]\nfn main() {\n")
	for _, s := range srcs {
		fmt.Fprintf(&prog, "{ let s: &str = stringify!{\n%s\n}; print!(\"{}\\u{1}\", s); }\n", s)
	}
	prog.WriteString("}\n")
	tmp := t.TempDir()
	main := filepath.Join(tmp, "m.rs")
	if err := os.WriteFile(main, []byte(prog.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(tmp, "m")
	if out, err := exec.Command(rustc, "--edition", ed.String(), "-Awarnings", "-o", bin, main).CombinedOutput(); err != nil {
		t.Fatalf("rustc: %v\n%.3000s", err, out)
	}
	exp, err := exec.Command(bin).Output()
	if err != nil {
		t.Fatal(err)
	}
	wants := strings.Split(string(exp), "\x01")
	if len(wants) != len(files)+1 {
		t.Fatalf("%d files, %d outputs", len(files), len(wants)-1)
	}
	bad := 0
	for i, path := range files {
		ts, _ := Lex(srcs[i], 1, LexOptions{Edition: ed, Strip: StripNothing})
		got := TTsToString(ts, func(base.Span) base.Edition { return ed })
		if got != wants[i] {
			bad++
			j := 0
			for j < len(got) && j < len(wants[i]) && got[j] == wants[i][j] {
				j++
			}
			lo := max(0, j-80)
			t.Errorf("%s: differs at byte %d:\n got …%q\nwant …%q", path, j, got[lo:min(len(got), j+80)],
				wants[i][lo:min(len(wants[i]), j+80)])
		}
	}
	t.Logf("%d files compared, %d differ", len(files), bad)
}

func TestDesugarDocComments(t *testing.T) {
	ts, err := Lex("/// a \"b\"\n//! c\nx { /** d */ }", 1, LexOptions{Edition: base.Edition2021})
	if err != nil {
		t.Fatal(err)
	}
	got := ts.DesugarDocComments().String()
	want := `#[doc = r#" a "b""#] #![doc = r" c"] x { #[doc = r" d "] }`
	if got != want {
		t.Errorf("desugar:\n got %q\nwant %q", got, want)
	}
}
