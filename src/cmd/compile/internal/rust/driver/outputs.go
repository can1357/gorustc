package driver

import (
	"path/filepath"
	"strings"

	"cmd/compile/internal/rust/session"
)

// outputFilenames ports rustc_session::config::OutputFilenames and
// rustc_session::output::filename_for_input for the outputs gorustc writes.
type outputFilenames struct {
	outDir    string
	crateName string
	extra     string
	// filestem is the stem for dep-info and executables: the `-o` stem, or
	// the crate name plus `-C extra-filename`.
	filestem string
	// crateStem is crate name plus extra filename, the stem of metadata.
	crateStem string
	// single is the `-o` path when it names the only unnamed output.
	single   string
	explicit map[string]string // --emit KIND=PATH
}

func (inv *Invocation) outputFilenames() *outputFilenames {
	o := &outputFilenames{crateName: inv.crateName(), extra: inv.CG.ExtraFilename, explicit: map[string]string{}}
	unnamed := 0
	for _, e := range inv.Emit {
		if e.Path != "" {
			o.explicit[e.Kind] = e.Path
		} else {
			unnamed++
		}
	}
	o.crateStem = o.crateName + o.extra
	if inv.Output == "" {
		o.outDir = inv.OutDir
		stem := inv.CrateName
		if stem == "" {
			stem = inv.inputStem()
		}
		o.filestem = stem + o.extra
		return o
	}
	// With -o, rustc ignores --out-dir and -C extra-filename for the file
	// stem (with a warning) and uses -o's directory.
	o.outDir = filepath.Dir(inv.Output)
	if o.outDir == "." && !strings.HasPrefix(inv.Output, "./") {
		o.outDir = ""
	}
	base := filepath.Base(inv.Output)
	if i := strings.LastIndexByte(base, '.'); i > 0 {
		base = base[:i]
	}
	o.filestem = base
	if unnamed <= 1 {
		o.single = inv.Output
	}
	return o
}

func (o *outputFilenames) join(name string) string {
	if o.outDir == "" {
		return name
	}
	return filepath.Join(o.outDir, name)
}

// withExtension ports with_directory_and_extension: Path::set_extension
// replaces the stem's last extension.
func (o *outputFilenames) withExtension(ext string) string {
	stem := o.filestem
	if i := strings.LastIndexByte(stem, '.'); i > 0 {
		stem = stem[:i]
	}
	if ext != "" {
		stem += "." + ext
	}
	return o.join(stem)
}

// path ports OutputFilenames::path for dep-info and metadata.
func (o *outputFilenames) path(kind string) string {
	if p := o.explicit[kind]; p != "" {
		return p
	}
	if o.single != "" {
		return o.single
	}
	switch kind {
	case "metadata":
		return o.join("lib" + o.crateStem + ".rmeta")
	case "dep-info":
		return o.withExtension("d")
	}
	return o.withExtension(kind)
}

// linkPath ports out_filename for crate type t.
func (o *outputFilenames) linkPath(t session.CrateType) string {
	if p := o.explicit["link"]; p != "" {
		return p
	}
	if o.single != "" {
		return o.single
	}
	return o.defaultLinkPath(t)
}

// defaultLinkPath ports filename_for_input.
func (o *outputFilenames) defaultLinkPath(t session.CrateType) string {
	lib := o.crateName + o.extra
	switch t {
	case session.CrateRlib:
		return o.join("lib" + lib + ".rlib")
	case session.CrateDylib, session.CrateCdylib, session.CrateProcMacro:
		return o.join("lib" + lib + ".so")
	case session.CrateStaticlib:
		return o.join("lib" + lib + ".a")
	}
	return o.withExtension("")
}
