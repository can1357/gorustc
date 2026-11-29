package mirbuild_test

import (
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"cmd/compile/internal/rust/mirbuild"
)

var update = flag.Bool("update", false, "regenerate testdata/golden and testdata/raw from real rustc")

// rustcPath returns the oracle rustc: $TC/bin/rustc, defaulting TC to the
// pinned nightly toolchain; "" if it is not installed.
func rustcPath() string {
	tc := os.Getenv("TC")
	if tc == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		tc = filepath.Join(home, ".rustup", "toolchains", "nightly-2026-11-08-x86_64-unknown-linux-gnu")
	}
	p := filepath.Join(tc, "bin", "rustc")
	if _, err := os.Stat(p); err != nil {
		return ""
	}
	return p
}

// rustcBuiltDumps compiles testdata/src/<name>.rs (or the file at path)
// as a library with `-Zdump-mir=built` and returns the raw dumps of the
// requested bodies (rustc dump names).
func rustcBuiltDumps(t *testing.T, rustc, path, name string, flags, fns []string) map[string]string {
	dir := t.TempDir()
	args := []string{"--edition", "2024", "--crate-type", "lib", "--crate-name", name,
		"-Zdump-mir=built", "-Zdump-mir-dir=" + dir, "-o", filepath.Join(dir, "lib.rlib")}
	args = append(args, flags...)
	args = append(args, path)
	cmd := exec.Command(rustc, args...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%s %s: %v\n%s", rustc, strings.Join(args, " "), err, out)
	}
	dumps := map[string]string{}
	for _, fn := range fns {
		// rustc names dumps <crate>.<fn>.<pass counter>.built.after.mir.
		matches, err := filepath.Glob(filepath.Join(dir, globEscape(name+"."+fn)+".*.built.after.mir"))
		if err != nil {
			t.Fatal(err)
		}
		if len(matches) != 1 {
			t.Fatalf("%s: want one built dump of %s, found %v", path, fn, matches)
		}
		b, err := os.ReadFile(matches[0])
		if err != nil {
			t.Fatal(err)
		}
		dumps[fn] = string(b)
	}
	return dumps
}

func globEscape(s string) string {
	r := strings.NewReplacer(`[`, `\[`, `]`, `\]`, `*`, `\*`, `?`, `\?`, `{`, `\{`, `}`, `\}`)
	return r.Replace(s)
}

// TestRegenGoldens keeps testdata/golden in sync with testdata/src. With
// -update it regenerates every golden from real rustc (and the raw dump of
// TestNormalizeRustcBuiltRawDump) and deletes stale goldens; testdata/
// regen.sh runs it. Without -update it checks that every golden body has a
// golden file and no file is stale, and, when the pinned rustc is
// installed and -short is not set, that the goldens match what rustc
// produces today.
func TestRegenGoldens(t *testing.T) {
	srcs := readSources(t)
	want := map[string]bool{}
	for _, s := range srcs {
		for _, fn := range s.goldens {
			want[goldenPath(s.name, fn)] = true
		}
		for _, fn := range s.scopes {
			want[scopesPath(s.name, fn)] = true
		}
	}
	rustc := rustcPath()
	if *update && rustc == "" {
		t.Fatal("-update needs the pinned nightly rustc (set TC to the toolchain directory)")
	}
	if *update {
		if err := os.MkdirAll(filepath.Join("testdata", "golden"), 0o777); err != nil {
			t.Fatal(err)
		}
	}
	if rustc != "" && (*update || !testing.Short()) {
		var mu sync.Mutex
		t.Run("rustc", func(t *testing.T) {
			for _, s := range srcs {
				t.Run(s.name, func(t *testing.T) {
					t.Parallel()
					dumps := rustcBuiltDumps(t, rustc, filepath.Join("testdata", "src", s.name+".rs"), s.name, s.flags, s.goldens)
					files := map[string]string{}
					for _, fn := range s.goldens {
						files[goldenPath(s.name, fn)] = mirbuild.NormalizeRustcBuilt(dumps[fn])
					}
					for _, fn := range s.scopes {
						files[scopesPath(s.name, fn)] = mirbuild.BuiltScopeTree(dumps[fn])
					}
					for path, got := range files {
						if *update {
							mu.Lock()
							err := os.WriteFile(path, []byte(got), 0o666)
							mu.Unlock()
							if err != nil {
								t.Fatal(err)
							}
							continue
						}
						old, err := os.ReadFile(path)
						if err != nil {
							t.Errorf("missing golden %s: %v", path, err)
						} else if string(old) != got {
							t.Errorf("%s is out of date with rustc (run testdata/regen.sh)", path)
						}
					}
				})
			}
		})
		if *update {
			regenRawDump(t, rustc)
		}
	}
	files, err := filepath.Glob(filepath.Join("testdata", "golden", "*.mir"))
	if err != nil {
		t.Fatal(err)
	}
	scopeFiles, err := filepath.Glob(filepath.Join("testdata", "golden", "*.scopes"))
	if err != nil {
		t.Fatal(err)
	}
	files = append(files, scopeFiles...)
	for _, f := range files {
		if want[f] {
			continue
		}
		if *update {
			if err := os.Remove(f); err != nil {
				t.Fatal(err)
			}
			continue
		}
		t.Errorf("stale golden %s: no source names it", f)
	}
	if !*update {
		for f := range want {
			if !slices.Contains(files, f) {
				t.Errorf("missing golden %s (run testdata/regen.sh)", f)
			}
		}
	}
}

const (
	rawDumpSrc  = "testdata/raw/normalize_input.rs"
	rawDumpFn   = "normalize_input"
	rawDumpFile = "testdata/raw/normalize_input.built.after.mir"
	rawDumpNorm = "testdata/raw/normalize_input.normalized.mir"
)

// regenRawDump refreshes the raw rustc dump of TestNormalizeRustcBuiltRawDump
// and its expected normalization.
func regenRawDump(t *testing.T, rustc string) {
	dumps := rustcBuiltDumps(t, rustc, rawDumpSrc, "normalize_input", nil, []string{rawDumpFn})
	raw := dumps[rawDumpFn]
	if err := os.WriteFile(rawDumpFile, []byte(raw), 0o666); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(rawDumpNorm, []byte(mirbuild.NormalizeRustcBuilt(raw)), 0o666); err != nil {
		t.Fatal(err)
	}
}
