package session

import (
	"path/filepath"
	"strings"
)

// RemapScope is a set of rustc's RemapPathScopeComponents: the places where
// `--remap-path-prefix` applies to a file name.
type RemapScope uint8

const (
	// RemapMacro covers `file!()` and panic locations (`Location::caller`).
	RemapMacro RemapScope = 1 << iota
	// RemapDiagnostics covers printed compiler messages, including span
	// strings in dumps such as `{closure@path:L:C: L:C}`.
	RemapDiagnostics
	// RemapDebuginfo covers DWARF file names.
	RemapDebuginfo
	// RemapCoverage covers coverage maps.
	RemapCoverage
	// RemapDocumentation covers rustdoc output.
	RemapDocumentation

	// RemapObject is `object`: everything that ends up in build outputs.
	RemapObject = RemapMacro | RemapDebuginfo | RemapCoverage | RemapDocumentation
	// RemapAll is `all`, and rustc's default without `--remap-path-scope`.
	RemapAll = RemapObject | RemapDiagnostics
)

// ParseRemapScope parses a `--remap-path-scope` value (comma-separated
// macro, diagnostics, debuginfo, coverage, documentation, object, all);
// "" yields RemapAll. Unknown words are ignored: the driver validated the
// flag.
func ParseRemapScope(s string) RemapScope {
	if s == "" {
		return RemapAll
	}
	var r RemapScope
	for _, w := range strings.Split(s, ",") {
		switch strings.TrimSpace(w) {
		case "macro":
			r |= RemapMacro
		case "diagnostics":
			r |= RemapDiagnostics
		case "debuginfo":
			r |= RemapDebuginfo
		case "coverage":
			r |= RemapCoverage
		case "documentation":
			r |= RemapDocumentation
		case "object":
			r |= RemapObject
		case "all":
			r |= RemapAll
		}
	}
	return r
}

// FileName returns the name rustc prints for a source file of the crate in
// one scope (a single Remap* bit): local is the file's local name (see
// DisplayPath). It ports rustc_span's FilePathMapping::to_real_filename
// followed by RealFileName::path(scope): when the crate's
// `--remap-path-scope` covers scope, the last `--remap-path-prefix` whose
// FROM is a component-wise prefix of local replaces it; otherwise local is
// returned unchanged.
func (c *Crate) FileName(local string, scope RemapScope) string {
	if ParseRemapScope(c.RemapPathScope)&scope == 0 {
		return local
	}
	return RemapPath(c.RemapPathPrefix, local)
}

// FileNameAt is FileName(DisplayPath(abs), scope).
func (c *Crate) FileNameAt(abs string, scope RemapScope) string {
	return c.FileName(c.DisplayPath(abs), scope)
}

// ImportedFileName is FileName for a span of crate c that is code-generated
// on behalf of another crate (a generic or inline function of c
// instantiated downstream, whose panic Location is built there). rustc then
// sees c's source files through c's metadata and maps the virtual
// `/rustc/<commit>/library` prefix of the standard library back to the
// local rust-src checkout, so such names read as absolute local paths;
// every other name is as in FileName. VirtualSourceDir is that prefix.
func (c *Crate) ImportedFileName(abs, local string, scope RemapScope) string {
	n := c.FileName(local, scope)
	if c.VirtualSourceDir != "" {
		if _, ok := stripPathPrefix(n, c.VirtualSourceDir); ok {
			return abs
		}
	}
	return n
}

// RemapPath is rustc's FilePathMapping::map_prefix: the last mapping whose
// From is a component-wise prefix of path replaces that prefix with To.
func RemapPath(mapping []RemapPrefix, path string) string {
	if path == "" {
		return path
	}
	for i := len(mapping) - 1; i >= 0; i-- {
		rest, ok := stripPathPrefix(path, mapping[i].From)
		if !ok {
			continue
		}
		to := mapping[i].To
		if rest == "" {
			return to
		}
		if to == "" {
			return rest
		}
		if strings.HasSuffix(to, string(filepath.Separator)) {
			return to + rest
		}
		return to + string(filepath.Separator) + rest
	}
	return path
}

// stripPathPrefix is Rust's Path::strip_prefix: prefix must equal whole
// leading components of path.
func stripPathPrefix(path, prefix string) (string, bool) {
	pc, xc := pathComponents(path), pathComponents(prefix)
	if len(xc) > len(pc) {
		return "", false
	}
	for i := range xc {
		if pc[i] != xc[i] {
			return "", false
		}
	}
	return strings.Join(pc[len(xc):], string(filepath.Separator)), true
}

// pathComponents splits a path like Rust's Path::components: the root is
// a component; empty components and `.` components other than a leading
// one vanish.
func pathComponents(p string) []string {
	var out []string
	sep := string(filepath.Separator)
	if strings.HasPrefix(p, sep) {
		out = append(out, sep)
	}
	for i, c := range strings.Split(p, sep) {
		if c == "" || (c == "." && (i > 0 || len(out) > 0)) {
			continue
		}
		out = append(out, c)
	}
	return out
}
