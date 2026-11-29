package driver

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
)

// CrateSources is what a crate's compilation reads, for dep-info.
type CrateSources struct {
	// Files are source paths in the spelling rustc would print them: the
	// root as given on the command line, other files joined to it.
	Files []string
	// EnvDeps are the environment variables read through `env!` and
	// `option_env!`, sorted.
	EnvDeps []string
}

// scanCrateSources approximates the set of files and environment variables
// a crate depends on without parsing it: the root file, every `.rs` file
// under the root's directory (skipping `target`, `node_modules`, hidden
// directories and nested packages, i.e. directories with their own
// Cargo.toml), files named by literal `include!`/`include_str!`/
// `include_bytes!`/`#[path]` arguments (also the
// `concat!(env!("VAR"), "...")` form), and the variables named by literal
// `env!`/`option_env!` calls in those files.
//
// It over-approximates the files (cargo merely rebuilds more often) and
// can miss inputs named through macros. It is the one place to replace once
// the parser can enumerate the module tree.
//
// Relative paths are resolved against wd for reading and reported as
// written.
func scanCrateSources(root, wd string, getenv func(string) (string, bool)) (*CrateSources, error) {
	fsPath := func(p string) string {
		if filepath.IsAbs(p) {
			return p
		}
		return filepath.Join(wd, p)
	}
	if _, err := os.Stat(fsPath(root)); err != nil {
		return nil, err
	}
	rootDir := filepath.Dir(root)
	seen := map[string]bool{filepath.Clean(root): true}
	files := []string{root}
	fsRootDir := fsPath(rootDir)
	err := filepath.WalkDir(fsRootDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if p == fsRootDir {
				return err
			}
			return nil
		}
		if d.IsDir() {
			if p == fsRootDir {
				return nil
			}
			n := d.Name()
			if n == "target" || n == "node_modules" || strings.HasPrefix(n, ".") {
				return filepath.SkipDir
			}
			if _, err := os.Stat(filepath.Join(p, "Cargo.toml")); err == nil {
				return filepath.SkipDir
			}
			return nil
		}
		rel, _ := filepath.Rel(fsRootDir, p)
		shown := filepath.Join(rootDir, rel)
		if strings.HasSuffix(p, ".rs") && d.Type().IsRegular() && !seen[filepath.Clean(shown)] {
			seen[filepath.Clean(shown)] = true
			files = append(files, shown)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Strings(files[1:])

	envSeen := map[string]bool{}
	var envs []string
	addEnv := func(name string) {
		if !envSeen[name] {
			envSeen[name] = true
			envs = append(envs, name)
		}
	}
	addFile := func(p string) {
		c := filepath.Clean(p)
		if seen[c] {
			return
		}
		if st, err := os.Stat(fsPath(p)); err == nil && st.Mode().IsRegular() {
			seen[c] = true
			files = append(files, p)
		}
	}
	res := sourceREs()
	// Included files may themselves be Rust (include!, #[path]); scan the
	// list as it grows.
	for i := 0; i < len(files); i++ {
		f := files[i]
		if !strings.HasSuffix(f, ".rs") {
			continue
		}
		src, err := os.ReadFile(fsPath(f))
		if err != nil {
			return nil, err
		}
		dir := filepath.Dir(f)
		for _, m := range res.envRef.FindAllSubmatch(src, -1) {
			addEnv(string(m[1]))
		}
		for _, m := range res.include.FindAllSubmatch(src, -1) {
			addFile(joinSourcePath(dir, string(m[1])))
		}
		for _, m := range res.includeEnv.FindAllSubmatch(src, -1) {
			if v, ok := getenv(string(m[1])); ok {
				addFile(v + string(m[2]))
			}
		}
		for _, m := range res.pathAttr.FindAllSubmatch(src, -1) {
			addFile(joinSourcePath(dir, string(m[1])))
		}
	}
	sort.Strings(envs)
	return &CrateSources{Files: files, EnvDeps: envs}, nil
}

func joinSourcePath(dir, p string) string {
	if filepath.IsAbs(p) {
		return p
	}
	return filepath.Join(dir, p)
}

// sourceREs are compiled on first use, not at start-up.
var sourceREs = sync.OnceValue(func() (r struct{ envRef, include, includeEnv, pathAttr *regexp.Regexp }) {
	r.envRef = regexp.MustCompile(`\b(?:option_)?env!\s*[\(\[\{]\s*"([^"\\]+)"`)
	r.include = regexp.MustCompile(`\binclude(?:_str|_bytes)?!\s*[\(\[\{]\s*"([^"\\]+)"\s*[\)\]\}]`)
	r.includeEnv = regexp.MustCompile(`\binclude(?:_str|_bytes)?!\s*[\(\[\{]\s*concat!\s*[\(\[\{]\s*env!\s*[\(\[\{]\s*"([^"\\]+)"\s*[\)\]\}]\s*,\s*"([^"\\]*)"\s*,?\s*[\)\]\}]`)
	r.pathAttr = regexp.MustCompile(`#\[\s*path\s*=\s*"([^"\\]+)"\s*\]`)
	return r
})
