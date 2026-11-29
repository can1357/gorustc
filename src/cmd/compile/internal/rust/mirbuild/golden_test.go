package mirbuild_test

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"slices"
	"strings"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/mirbuild"
	"cmd/compile/internal/rust/mirutil"
)

// Golden tests: every testdata/src/<file>.rs names, in `// golden:` header
// lines, the bodies whose built MIR is checked against
// testdata/golden/<file>.<fn>.mir, real rustc's `-Zdump-mir=built` output
// normalized by mirbuild.NormalizeRustcBuilt (see regen_test.go). A
// `// flags:` header line gives extra rustc flags; only
// `-Coverflow-checks=on|off` matters to gorustc.
//
// The THIR of each body is built with the DSL of builder_dsl_test.go by the
// builder registered for the file in goldenCases (goldens_*_test.go).

// srcFile is a golden source file and its headers.
type srcFile struct {
	name    string
	goldens []string // rustc dump names: `fn`, `fn-{closure#0}`
	scopes  []string // goldens whose source scope tree is checked too
	flags   []string
}

func (s srcFile) overflowChecks() bool { return !slices.Contains(s.flags, "-Coverflow-checks=off") }

// readSources parses the headers of testdata/src/*.rs.
func readSources(t *testing.T) []srcFile {
	paths, err := filepath.Glob("testdata/src/*.rs")
	if err != nil {
		t.Fatal(err)
	}
	var out []srcFile
	for _, p := range paths {
		f, err := os.Open(p)
		if err != nil {
			t.Fatal(err)
		}
		s := srcFile{name: strings.TrimSuffix(filepath.Base(p), ".rs")}
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			line := sc.Text()
			if !strings.HasPrefix(line, "//") {
				break
			}
			if v, ok := strings.CutPrefix(line, "// golden:"); ok {
				s.goldens = append(s.goldens, strings.Fields(v)...)
			}
			if v, ok := strings.CutPrefix(line, "// scopes:"); ok {
				s.scopes = append(s.scopes, strings.Fields(v)...)
			}
			if v, ok := strings.CutPrefix(line, "// flags:"); ok {
				s.flags = append(s.flags, strings.Fields(v)...)
			}
		}
		f.Close()
		if len(s.goldens) == 0 {
			t.Fatalf("%s: no `// golden:` header", p)
		}
		for _, fn := range s.scopes {
			if !slices.Contains(s.goldens, fn) {
				t.Fatalf("%s: `// scopes:` body %s is not a golden", p, fn)
			}
		}
		out = append(out, s)
	}
	return out
}

var dumpClosureName = regexp.MustCompile(`-\{(closure|coroutine)#([0-9]+)\}`)

// scopesPath returns the file holding the source scope tree of golden
// body fn of src.
func scopesPath(src, fn string) string {
	return strings.TrimSuffix(goldenPath(src, fn), ".mir") + ".scopes"
}

// goldenPath returns the golden file of body fn (a rustc dump name) of
// source file src: `{closure#N}` is spelled `closureN`.
func goldenPath(src, fn string) string {
	return filepath.Join("testdata", "golden", src+"."+dumpClosureName.ReplaceAllString(fn, "-${1}${2}")+".mir")
}

// goldenCases maps a source file to the builder of its bodies: it adds
// them to e and returns their defs by rustc dump name.
var goldenCases = map[string]func(e *env) map[string]base.DefId{}

// buildGolden builds the bodies of source file src and returns the env and
// their defs; a panic while building THIR fails the test.
func buildGolden(t *testing.T, src srcFile) (e *env, defs map[string]base.DefId) {
	build := goldenCases[src.name]
	if build == nil {
		t.Fatalf("no DSL builder for %s.rs in goldenCases", src.name)
	}
	e = newEnv(t, src.name, src.overflowChecks())
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("building THIR for %s: %v\n%s", src.name, r, debug.Stack())
		}
	}()
	return e, build(e)
}

// buildAndPrint runs MIR building on def and prints the result; a panic
// (Unsupported, Bug) is returned as an error.
func buildAndPrint(e *env, def base.DefId) (out string, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("panic: %v\n%s", r, debug.Stack())
		}
	}()
	body := mirbuild.BuildMir(e.tcx, def)
	return mirutil.PrintBody(e.tcx, body), nil
}

// TestBuiltGoldens compares gorustc's built MIR of every golden body with
// rustc's.
func TestBuiltGoldens(t *testing.T) {
	for _, src := range readSources(t) {
		for _, fn := range src.goldens {
			t.Run(src.name+"/"+fn, func(t *testing.T) {
				want, err := os.ReadFile(goldenPath(src.name, fn))
				if err != nil {
					t.Fatalf("missing golden (run `go test -run TestRegenGoldens -update`): %v", err)
				}
				e, defs := buildGolden(t, src)
				def, ok := defs[fn]
				if !ok {
					t.Fatalf("builder of %s.rs does not define %s", src.name, fn)
				}
				got, err := buildAndPrint(e, def)
				if err != nil {
					t.Fatal(err)
				}
				// Goldens are normalized already; normalizing again keeps
				// them comparable if the normalization gets stricter.
				if mirbuild.NormalizeBuilt(got) != mirbuild.NormalizeBuilt(string(want)) {
					t.Errorf("built MIR differs from rustc (- gorustc, + rustc):\n%s\ngorustc output:\n%s", mirbuild.DiffBuilt(got, string(want)), got)
				}
			})
		}
	}
}

// TestBuiltScopes checks the source scope tree (the nesting of `scope N
// {` blocks and the `let`/`debug` lines in them, which the golden
// comparison ignores) of the bodies named in `// scopes:` headers against
// rustc's (testdata/golden/<file>.<fn>.scopes, see
// mirbuild.BuiltScopeTree).
func TestBuiltScopes(t *testing.T) {
	for _, src := range readSources(t) {
		for _, fn := range src.scopes {
			t.Run(src.name+"/"+fn, func(t *testing.T) {
				want, err := os.ReadFile(scopesPath(src.name, fn))
				if err != nil {
					t.Fatalf("missing scopes golden (run testdata/regen.sh): %v", err)
				}
				e, defs := buildGolden(t, src)
				got, err := buildAndPrint(e, defs[fn])
				if err != nil {
					t.Fatal(err)
				}
				if g := mirbuild.BuiltScopeTree(got); g != string(want) {
					t.Errorf("source scopes differ from rustc (- gorustc, + rustc):\n%s", lineDiffText(g, string(want)))
				}
			})
		}
	}
}

// TestGoldenCasesComplete checks that every source file has a DSL builder
// and every builder a source file.
func TestGoldenCasesComplete(t *testing.T) {
	seen := map[string]bool{}
	for _, src := range readSources(t) {
		seen[src.name] = true
		if goldenCases[src.name] == nil {
			t.Errorf("no DSL builder for testdata/src/%s.rs", src.name)
		}
	}
	for name := range goldenCases {
		if !seen[name] {
			t.Errorf("DSL builder %s has no testdata/src/%s.rs", name, name)
		}
	}
}
