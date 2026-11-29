package expand

import (
	"os"
	"path/filepath"
	"strings"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/session"
	"cmd/compile/internal/rust/syntax"
)

// This file ports module.rs: finding and loading the files of out-of-line
// modules (`mod foo;`).

// modulePathSuccess is a resolved module file with the directory ownership
// of its contents.
type modulePathSuccess struct {
	filePath     string
	dirOwnership DirOwnership
}

// parsedExternalMod is a loaded out-of-line module.
type parsedExternalMod struct {
	attrs        []*syntax.Attribute // inner attributes of the file
	items        []*syntax.Item
	spans        syntax.ModSpans
	filePath     string
	dirPath      string
	dirOwnership DirOwnership
}

// parseExternalMod loads the file of `mod ident;` (rustc's
// `parse_external_mod`): file lookup, circular inclusion check, parsing
// with the crate's edition.
func (cx *ExtCtxt) parseExternalMod(ident base.Ident, span base.Span, module *ModuleData, own DirOwnership, attrs []*syntax.Attribute) (*parsedExternalMod, error) {
	mp, err := cx.modFilePath(ident, span, attrs, module.DirPath, own)
	if err != nil {
		return nil, err
	}
	for i, p := range module.FilePathStack {
		if p == mp.filePath {
			cycle := append(append([]string(nil), module.FilePathStack[i:]...), module.FilePathStack[i])
			return nil, errorf(span, "circular modules: %s", strings.Join(cycle, " -> "))
		}
	}
	if e, ok := cx.prefetch.take(mp.filePath); ok {
		if _, seen := cx.files[mp.filePath]; !seen {
			cx.registerFile(mp.filePath, e.f)
		}
		return &parsedExternalMod{attrs: e.attrs, items: e.items, spans: e.spans, filePath: mp.filePath,
			dirPath: parentPath(mp.filePath), dirOwnership: mp.dirOwnership}, nil
	}
	f, err := cx.loadModFile(mp.filePath)
	if err != nil {
		return nil, errorf(span, "couldn't read `%s`: %v", mp.filePath, err)
	}
	ts, err := syntax.LexFile(f)
	if err != nil {
		if le, ok := err.(*syntax.LexError); ok {
			return nil, &Error{Span: le.Span, Msg: le.Msg}
		}
		return nil, err
	}
	p := syntax.NewParser(cx.Sess, ts)
	p.SetSkeleton(cx.lazyBodies)
	innerAttrs, items, spans, err := p.ParseModBody()
	if err != nil {
		return nil, err
	}
	return &parsedExternalMod{attrs: innerAttrs, items: items, spans: spans, filePath: mp.filePath,
		dirPath: parentPath(mp.filePath), dirOwnership: mp.dirOwnership}, nil
}

// loadModFile registers a module file in the source map as a file of the
// crate and records it as a dependency. path is the local file name (see
// [ExtCtxt.ioPath]).
func (cx *ExtCtxt) loadModFile(path string) (*base.SourceFile, error) {
	if f, ok := cx.files[path]; ok {
		return f, nil
	}
	io := cx.ioPath(path)
	f, err := cx.Sess.SourceMap.LoadNamedFile(cx.displayName(path), io, cx.krate.Num, cx.krate.Edition)
	if err != nil {
		return nil, err
	}
	cx.registerFile(path, f)
	return f, nil
}

// modDirPath returns the directory and ownership for the contents of a
// loaded module (rustc's `mod_dir_path`).
func (cx *ExtCtxt) modDirPath(ident base.Ident, span base.Span, attrs []*syntax.Attribute, module *ModuleData, own DirOwnership, inline bool) (string, DirOwnership, error) {
	if inline {
		fp, ok, err := modFilePathFromAttr(attrs, module.DirPath)
		if err != nil {
			return "", own, err
		}
		if ok {
			// For inline modules the `#[path]` is the directory, for
			// historical reasons.
			return fp, DirOwnership{Kind: DirOwned}, nil
		}
		dir := module.DirPath
		if own.Kind == DirOwned && own.Relative.Name != "" {
			dir = joinPath(dir, own.Relative.Name)
			own.Relative = base.Ident{}
		}
		return joinPath(dir, ident.Name), own, nil
	}
	mp, err := cx.modFilePath(ident, span, attrs, module.DirPath, own)
	fp := ""
	if err == nil {
		own = mp.dirOwnership
		fp = mp.filePath
	}
	return parentPath(fp), own, nil
}

// modFilePath is rustc's `mod_file_path`.
func (cx *ExtCtxt) modFilePath(ident base.Ident, span base.Span, attrs []*syntax.Attribute, dirPath string, own DirOwnership) (modulePathSuccess, error) {
	fp, ok, err := modFilePathFromAttr(attrs, dirPath)
	if err != nil {
		return modulePathSuccess{}, err
	}
	if ok {
		// All `#[path]` files are treated as though they are a `mod.rs`
		// file.
		return modulePathSuccess{filePath: fp, dirOwnership: DirOwnership{Kind: DirOwned}}, nil
	}
	var relative base.Ident
	if own.Kind == DirOwned {
		relative = own.Relative
	}
	res, multiple, err := defaultSubmodPath(cx.krate.WorkDir, ident, relative, dirPath)
	if own.Kind == DirUnownedViaBlock {
		if err == nil || multiple {
			return modulePathSuccess{}, errorf(span, "cannot declare a non-inline module inside a block unless it has a path attribute (`mod %s;`)", ident.Name)
		}
		return modulePathSuccess{}, errorf(span, "cannot declare a non-inline module inside a block unless it has a path attribute")
	}
	if err != nil {
		return modulePathSuccess{}, errorf(span, "%s", err.Error())
	}
	return res, nil
}

// modFilePathFromAttr returns dirPath joined with the value of the first
// `#[path = "..."]` attribute (rustc's `mod_file_path_from_attr`).
func modFilePathFromAttr(attrs []*syntax.Attribute, dirPath string) (string, bool, error) {
	for _, a := range attrs {
		if a.Kind != syntax.AttrNormal || !a.HasName("path") {
			continue
		}
		v, ok := a.ValueStr()
		if !ok {
			return "", false, errorf(a.Span, "malformed `path` attribute input: must be of the form `#[path = \"file\"]`")
		}
		return joinPath(dirPath, v), true, nil
	}
	return "", false, nil
}

// defaultSubmodPath is rustc's `default_submod_path`: `<relative>/ident.rs`
// or `<relative>/ident/mod.rs` below dirPath. multiple reports that both
// exist.
func defaultSubmodPath(workDir string, ident base.Ident, relative base.Ident, dirPath string) (res modulePathSuccess, multiple bool, err error) {
	prefix := ""
	if relative.Name != "" {
		prefix = relative.Name + string(filepath.Separator)
	}
	defaultPath := joinPath(dirPath, prefix+ident.Name+".rs")
	secondaryPath := joinPath(dirPath, prefix+ident.Name+string(filepath.Separator)+"mod.rs")
	de, se := fileExists(ioPath(workDir, defaultPath)), fileExists(ioPath(workDir, secondaryPath))
	switch {
	case de && !se:
		return modulePathSuccess{filePath: defaultPath, dirOwnership: DirOwnership{Kind: DirOwned, Relative: ident}}, false, nil
	case !de && se:
		return modulePathSuccess{filePath: secondaryPath, dirOwnership: DirOwnership{Kind: DirOwned}}, false, nil
	case !de && !se:
		return res, false, errorf(ident.Span, "file not found for module `%s` (looked for %s and %s)", ident.Name, defaultPath, secondaryPath)
	}
	return res, true, errorf(ident.Span, "file for module `%s` found at both \"%s\" and \"%s\"", ident.Name, defaultPath, secondaryPath)
}

// fileExists is rustc's `SourceMap::file_exists`.
func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// joinPath is Rust's `Path::join`: b replaces a when absolute; no
// normalization of `.` or `..` components (they stay visible in file
// names, as with rustc).
func joinPath(a, b string) string {
	if filepath.IsAbs(b) || a == "" {
		return b
	}
	if strings.HasSuffix(a, string(filepath.Separator)) {
		return a + b
	}
	return a + string(filepath.Separator) + b
}

// parentPath is Rust's `Path::parent().unwrap_or(path)`: p without its
// last component, without normalization.
func parentPath(p string) string {
	q := strings.TrimRight(p, string(filepath.Separator))
	i := strings.LastIndexByte(q, filepath.Separator)
	switch {
	case i < 0:
		if q == "" {
			return p
		}
		return ""
	case i == 0:
		return string(filepath.Separator)
	}
	return strings.TrimRight(q[:i], string(filepath.Separator))
}

// File names. As in rustc, module and include paths are computed from the
// crate root's name as given on the command line (relative to the crate's
// work directory, or absolute); these local names are what `file!()`
// prints (after `--remap-path-prefix`), while I/O resolves them against
// the work directory.

// RootDisplayName is the name to register the crate root under
// (SourceFile.Name): RootFileName (RootFile when unset) as `file!()`
// prints it.
func RootDisplayName(c *session.Crate) string {
	local := c.RootFileName
	if local == "" {
		local = c.RootFile
	}
	return c.FileName(local, session.RemapMacro)
}

// ioPath returns the file system path of local file name name.
func ioPath(workDir, name string) string {
	if workDir == "" {
		return name
	}
	return joinPath(workDir, name)
}

func (cx *ExtCtxt) ioPath(name string) string { return ioPath(cx.krate.WorkDir, name) }

// displayName is the name rustc gives a file with local name local in
// `file!()` (rustc's `RealFileName::path(MACRO)`).
func (cx *ExtCtxt) displayName(local string) string {
	return cx.krate.FileName(local, session.RemapMacro)
}
