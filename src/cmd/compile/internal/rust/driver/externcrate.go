package driver

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
)

var externCrateRE = sync.OnceValue(func() *regexp.Regexp {
	return regexp.MustCompile(`\bextern\s+crate\s+([A-Za-z_][A-Za-z0-9_]*)`)
})

// externCrateFlags returns, for each `extern crate NAME` in the crate's
// source files whose NAME is neither given by --extern nor a sysroot
// crate, a path-less extern without prelude entry when a candidate
// `lib<NAME>*.{rlib,rmeta,so}` exists in the dependency search paths.
// rustc's crate locator finds such crates when the resolver meets the
// item; gorustc fixes the graph before parsing, so the files of the module
// tree (the root and the files of out-of-line `mod NAME;` declarations,
// followed by rustc's default paths and literal `#[path]`s) are scanned
// up front. Items under a false cfg or in comments only cost a load;
// names no search path offers are left to the resolver ("can't find
// crate"). `extern crate` items produced by macros are not seen.
func externCrateFlags(rootFile string, given []ExternFlag, searchPaths []SearchPath) []ExternFlag {
	hasDeps := false
	for _, sp := range searchPaths {
		hasDeps = hasDeps || sp.Kind == PathDependency || sp.Kind == PathCrate || sp.Kind == PathAll
	}
	if !hasDeps {
		return nil
	}
	seen := map[string]bool{"self": true}
	for _, e := range given {
		seen[e.Name] = true
	}
	for _, c := range sysrootCrates {
		seen[c.name] = true
	}
	var out []ExternFlag
	var dirs map[string][]string
	re := externCrateRE()
	modRE := modDeclRE()
	type file struct{ path, modDir string }
	files := []file{{rootFile, filepath.Dir(rootFile)}}
	visited := map[string]bool{rootFile: true}
	for i := 0; i < len(files) && i < 4096; i++ {
		f := files[i]
		src, err := os.ReadFile(f.path)
		if err != nil {
			continue // the parser reports unreadable files
		}
		if bytes.Contains(src, []byte("mod")) {
			for _, m := range modRE.FindAllSubmatch(src, -1) {
				var cands []string
				if attr := m[1]; attr != nil {
					cands = []string{joinSourcePath(filepath.Dir(f.path), string(attr))}
				} else {
					n := string(m[2])
					cands = []string{filepath.Join(f.modDir, n+".rs"), filepath.Join(f.modDir, n, "mod.rs")}
				}
				for _, c := range cands {
					if visited[c] {
						continue
					}
					if st, err := os.Stat(c); err == nil && st.Mode().IsRegular() {
						visited[c] = true
						dir := filepath.Dir(c)
						if b := filepath.Base(c); b != "mod.rs" {
							dir = filepath.Join(dir, strings.TrimSuffix(b, ".rs"))
						}
						files = append(files, file{c, dir})
						break
					}
				}
			}
		}
		if !bytes.Contains(src, []byte("crate")) {
			continue
		}
		for _, m := range re.FindAllSubmatch(src, -1) {
			name := string(m[1])
			if seen[name] {
				continue
			}
			seen[name] = true
			if dirs == nil {
				dirs = searchDirListings(searchPaths)
			}
			if hasLibraryFile(dirs, name) {
				out = append(out, ExternFlag{Name: name, NoPrelude: true})
			}
		}
	}
	return out
}

// modDeclRE matches an out-of-line module declaration, with an optional
// literal `#[path = "..."]` directly before it (group 1) and the name
// (group 2).
var modDeclRE = sync.OnceValue(func() *regexp.Regexp {
	return regexp.MustCompile(`(?:#\[\s*path\s*=\s*"([^"\\]+)"\s*\]\s*)?(?:pub(?:\s*\([^)]*\))?\s+)?\bmod\s+([A-Za-z_][A-Za-z0-9_]*)\s*;`)
})

func searchDirListings(searchPaths []SearchPath) map[string][]string {
	dirs := map[string][]string{}
	for _, sp := range searchPaths {
		if sp.Kind != PathDependency && sp.Kind != PathCrate && sp.Kind != PathAll {
			continue
		}
		if _, ok := dirs[sp.Dir]; ok {
			continue
		}
		ents, _ := os.ReadDir(sp.Dir)
		names := make([]string, len(ents))
		for i, e := range ents {
			names[i] = e.Name()
		}
		dirs[sp.Dir] = names
	}
	return dirs
}

func hasLibraryFile(dirs map[string][]string, name string) bool {
	for _, names := range dirs {
		for _, n := range names {
			stem, ok := strings.CutPrefix(n, "lib"+name)
			if !ok {
				continue
			}
			for _, ext := range [...]string{".rlib", ".rmeta", ".so"} {
				if s, ok := strings.CutSuffix(stem, ext); ok && (s == "" || s[0] == '-') {
					return true
				}
			}
		}
	}
	return false
}
