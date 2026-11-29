package driver

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"cmd/compile/internal/rust/backend"
	"cmd/compile/internal/rust/linker"
	"cmd/compile/internal/rust/session"
)

// Link produces sess.Opts.Output from the object files of the whole
// program: an executable or shared object through the system C compiler
// driver, or a static archive. It reads only sess.Opts: the driver fills
// NativeLibs and LinkSearch from the graph in link order, the pipeline
// fills ExportedSymbols for a cdylib. It is the port of rustc_codegen_ssa's
// back::link::linker_with_args and back::linker::GccLinker for a GNU-like
// linker on Linux, for a program whose Rust code is entirely in objects
// (there are no upstream rlibs: gorustc compiles the whole program at once).
//
// units are the program's compiled items handed over in memory (codegen
// with Options.Units, which the pipeline requests when UseLinkUnits
// holds); objects then hold only the other inputs (the `.asm.o` of module
// assembly). They go to the in-process linker; `--print link-args` shows
// the cc line without them.
func Link(sess *session.Session, objects []string, units []*backend.Unit) error {
	defer sess.Timings.Start("link")()
	switch sess.Opts.Kind {
	case session.CrateBin, session.CrateCdylib:
		cmd, err := linkCommand(sess, objects)
		if err != nil {
			return err
		}
		if sess.Opts.PrintLinkArgs {
			fmt.Println(formatCommand(cmd))
		}
		reason := sess.Opts.ExternalLinker
		if reason == "" {
			res, err := linker.Link(linker.Config{
				Args:        cmd.Args,
				Dir:         sess.Graph.Crates[sess.Graph.Root].WorkDir,
				Incremental: sess.Opts.IncrementalLink,
				Units:       units,
				TempDir:     sess.Opts.TempDir,
			})
			var unsup *linker.UnsupportedError
			switch {
			case err == nil:
				for _, t := range res.Timings {
					sess.Timings.Add("link: "+t.Phase, t.Duration)
				}
				if sess.Opts.Cache.Stats {
					mode := ""
					switch {
					case res.Patched:
						mode = " (patched in place)"
					case sess.Opts.IncrementalLink:
						mode = " (full link: " + res.FullReason + ")"
					}
					fmt.Fprintf(os.Stderr, "gorustc linker: in-process%s\n", mode)
				}
				return nil
			case errors.As(err, &unsup) && len(units) > 0:
				// The program's code exists only in memory: cc cannot
				// link it. The stats line names the feature so that such
				// failures can be counted across a build.
				if sess.Opts.Cache.Stats {
					fmt.Fprintf(os.Stderr, "gorustc linker: in-process unsupported (%s)\n", unsup.Feature)
				}
				return fmt.Errorf("in-process linker: %v (link with the external linker: -Zgorustc-linker=cc or GORUSTC_LINKER=cc)", err)
			case errors.As(err, &unsup):
				fmt.Fprintf(os.Stderr, "gorustc: in-process linker: %v; falling back to %s\n", err, cmd.Path)
				reason = "in-process linker: " + err.Error()
			default:
				return fmt.Errorf("linking failed: %v", err)
			}
		}
		if len(units) > 0 {
			return fmt.Errorf("gorustc: bug: in-memory units passed to the external linker")
		}
		if sess.Opts.Cache.Stats {
			fmt.Fprintf(os.Stderr, "gorustc linker: external (%s)\n", reason)
		}
		return runLinker(cmd)
	case session.CrateStaticlib:
		if len(units) > 0 {
			return fmt.Errorf("gorustc: bug: in-memory units passed for a staticlib")
		}
		return archive(sess, objects)
	}
	return fmt.Errorf("gorustc: cannot link crate type %d", sess.Opts.Kind)
}

// linkerCommand is a program and its arguments.
type linkerCommand struct {
	Path string
	Args []string
}

func formatCommand(c *linkerCommand) string {
	parts := []string{fmt.Sprintf("%q", c.Path)}
	for _, a := range c.Args {
		parts = append(parts, fmt.Sprintf("%q", a))
	}
	return strings.Join(parts, " ")
}

// fuseLd returns the `-fuse-ld=` flag selecting the fastest installed
// linker: mold, then lld; empty leaves the C compiler's default. A
// `-C link-arg=-fuse-ld=...` comes later on the command line and wins.
var fuseLd = func() string {
	if _, err := exec.LookPath("mold"); err == nil {
		return "-fuse-ld=mold"
	}
	if _, err := exec.LookPath("ld.lld"); err == nil {
		return "-fuse-ld=lld"
	}
	return ""
}

// linkCommand builds the `cc` command line for a bin or cdylib, in rustc's
// argument order: export list, objects, `--as-needed`, native libraries in
// Options.NativeLibs order, order-independent options, user link args.
func linkCommand(sess *session.Session, objects []string) (*linkerCommand, error) {
	o := &sess.Opts
	l := &gccArgs{}
	l.path = o.Linker
	if l.path == "" {
		l.path = "cc"
	}

	if o.Kind == session.CrateCdylib {
		if o.TempDir == "" {
			return nil, fmt.Errorf("gorustc: linking a cdylib needs Options.TempDir for its version script")
		}
		// GccLinker::export_symbols: a version script exporting exactly
		// the given symbols.
		var b strings.Builder
		b.WriteString("{\n")
		if len(o.ExportedSymbols) > 0 {
			b.WriteString("  global:\n")
			for _, s := range o.ExportedSymbols {
				fmt.Fprintf(&b, "    %s;\n", s)
			}
		}
		b.WriteString("\n  local:\n    *;\n};\n")
		list := filepath.Join(o.TempDir, "list")
		if err := os.WriteFile(list, []byte(b.String()), 0o666); err != nil {
			return nil, fmt.Errorf("failed to write version script: %v", err)
		}
		l.link("--version-script=" + list)
		l.link("--no-undefined-version")
	}
	l.cc("-m64")
	l.args = append(l.args, objects...)
	l.args = append(l.args, imageLinkArgs(o)...)
	l.link("--as-needed")

	for _, lib := range o.NativeLibs {
		l.nativeLib(lib)
	}
	l.hintDynamic()

	for _, d := range o.LinkSearch {
		l.cc("-L")
		l.args = append(l.args, d)
	}
	if f := fuseLd(); f != "" {
		l.cc(f)
	}
	l.link("--eh-frame-hdr")
	l.link("-z", "noexecstack")
	l.cc("-o")
	l.args = append(l.args, o.Output)
	l.link("--gc-sections")
	if o.Kind == session.CrateCdylib {
		l.cc("-shared")
	} else {
		l.cc("-pie")
	}
	l.link("-z", "relro", "-z", "now")
	if o.OptLevel > 0 && !o.OptSize {
		l.link("-O1")
	}
	switch o.Strip {
	case "debuginfo":
		l.link("--strip-debug")
	case "symbols":
		l.link("--strip-all")
	}
	if !o.DefaultLinkerLibraries {
		l.cc("-nodefaultlibs")
	}
	l.args = append(l.args, o.LinkArgs...)
	return &linkerCommand{Path: l.path, Args: l.args}, nil
}

// gccArgs accumulates arguments for a C compiler driver, the "cc" flavor
// of GccLinker: linker options go through `-Wl,`.
type gccArgs struct {
	path         string
	args         []string
	hintedStatic int // 0 unknown, 1 static, 2 dynamic
}

func (g *gccArgs) cc(a ...string) { g.args = append(g.args, a...) }
func (g *gccArgs) link(a ...string) {
	g.args = append(g.args, "-Wl,"+strings.Join(a, ","))
}

func (g *gccArgs) hintStatic() {
	if g.hintedStatic != 1 {
		g.link("-Bstatic")
		g.hintedStatic = 1
	}
}

func (g *gccArgs) hintDynamic() {
	if g.hintedStatic != 2 {
		g.link("-Bdynamic")
		g.hintedStatic = 2
	}
}

// nativeLib ports link_dylib_by_name / link_staticlib_by_name /
// link_staticlib_by_path.
func (g *gccArgs) nativeLib(lib session.NativeLib) {
	colon := ""
	if lib.Verbatim {
		colon = ":"
	}
	switch lib.Kind {
	case "static":
		g.hintStatic()
		arg := "-l" + colon + lib.Name
		if lib.Path != "" {
			arg = lib.Path
		}
		if lib.WholeArchive {
			g.link("--whole-archive")
			g.args = append(g.args, arg)
			g.link("--no-whole-archive")
		} else {
			g.args = append(g.args, arg)
		}
	case "framework":
		g.hintDynamic()
		g.cc("-framework", lib.Name)
	default:
		g.hintDynamic()
		if lib.NoAsNeeded {
			g.link("--no-as-needed")
		}
		g.cc("-l" + colon + lib.Name)
		if lib.NoAsNeeded {
			g.link("--as-needed")
		}
	}
}

// graphNativeLibs returns the native libraries of the whole graph in link
// order, for Options.NativeLibs: the root crate's first, then every other
// crate's in reverse topological order (a crate's libraries precede those
// of its dependencies, so static archives resolve against later ones). A
// dynamic library already listed is not repeated. The root's bundled static
// libraries are resolved against its search paths here; other crates'
// were resolved when they were compiled.
func graphNativeLibs(g *session.Graph) ([]session.NativeLib, error) {
	var out []session.NativeLib
	seenDylib := map[string]bool{}
	add := func(l session.NativeLib) {
		if l.Kind != "static" {
			key := l.Kind + ":" + l.Name
			if seenDylib[key] {
				return
			}
			seenDylib[key] = true
		}
		out = append(out, l)
	}
	root := g.Crate(g.Root)
	rootLibs, err := resolveNativeLibs(root.NativeLibs, searchPathsOf(root.LinkSearch))
	if err != nil {
		return nil, err
	}
	for _, l := range rootLibs {
		add(l)
	}
	for i := len(g.Crates) - 1; i >= 0; i-- {
		c := g.Crates[i]
		if c.Num == g.Root || c.ProcMacroDylib != "" {
			continue
		}
		for _, l := range c.NativeLibs {
			add(l)
		}
	}
	return out, nil
}

func searchPathsOf(dirs []string) []SearchPath {
	out := make([]SearchPath, len(dirs))
	for i, d := range dirs {
		out[i] = SearchPath{Kind: PathNative, Dir: d}
	}
	return out
}

// graphLinkSearch returns the `-L` directories for Options.LinkSearch: the
// root crate's native search directories, then every other crate's, without
// repetition.
func graphLinkSearch(g *session.Graph) []string {
	seen := map[string]bool{}
	var out []string
	add := func(c *session.Crate) {
		for _, d := range c.LinkSearch {
			if !seen[d] {
				seen[d] = true
				out = append(out, d)
			}
		}
	}
	add(g.Crate(g.Root))
	for i := len(g.Crates) - 1; i >= 0; i-- {
		if g.Crates[i].Num != g.Root {
			add(g.Crates[i])
		}
	}
	return out
}

func runLinker(cmd *linkerCommand) error {
	c := exec.Command(cmd.Path, cmd.Args...)
	c.Env = append(os.Environ(), "LC_ALL=C")
	var out bytes.Buffer
	c.Stdout, c.Stderr = &out, &out
	if err := c.Run(); err != nil {
		return fmt.Errorf("linking with `%s` failed: %v\n%s\n%s", cmd.Path, err, formatCommand(cmd), strings.TrimSpace(out.String()))
	}
	return nil
}

// archive writes a staticlib: the program's objects plus the members of
// every bundled static native library, as rustc's staticlib bundles them;
// dynamic libraries are reported through `--print native-static-libs`.
func archive(sess *session.Session, objects []string) error {
	var script strings.Builder
	tmp := sess.Opts.Output + ".gorustc-tmp.a"
	fmt.Fprintf(&script, "CREATE %s\n", tmp)
	for _, o := range objects {
		fmt.Fprintf(&script, "ADDMOD %s\n", o)
	}
	var dynamic []string
	for _, l := range sess.Opts.NativeLibs {
		switch {
		case l.Kind == "static" && l.Path != "":
			fmt.Fprintf(&script, "ADDLIB %s\n", l.Path)
		case l.Kind == "static":
			return fmt.Errorf("staticlib: static library `%s` marked -bundle cannot be bundled", l.Name)
		default:
			dynamic = append(dynamic, "-l"+l.Name)
		}
	}
	script.WriteString("SAVE\nEND\n")
	c := exec.Command("ar", "-M")
	c.Stdin = strings.NewReader(script.String())
	var out bytes.Buffer
	c.Stdout, c.Stderr = &out, &out
	os.Remove(tmp)
	if err := c.Run(); err != nil {
		return fmt.Errorf("creating archive %s failed: %v\n%s", sess.Opts.Output, err, out.String())
	}
	if err := os.Rename(tmp, sess.Opts.Output); err != nil {
		return err
	}
	if sess.Opts.PrintNativeStaticLibs {
		fmt.Fprintf(os.Stderr, "note: Link against the following native artifacts when linking against this static library. The order and any duplication can be significant on some platforms.\n\nnote: native-static-libs: %s\n", strings.Join(dynamic, " "))
	}
	return nil
}

// UseLinkUnits reports whether the final artifact of sess is linked from
// in-memory units: by the in-process linker, for an executable or cdylib.
func UseLinkUnits(sess *session.Session) bool {
	return sess.Opts.ExternalLinker == "" && (sess.Opts.Kind == session.CrateBin || sess.Opts.Kind == session.CrateCdylib)
}

// externalLinkerReason applies the linker choice: gorustc's in-process
// linker unless `-Z gorustc-linker=cc` (or GORUSTC_LINKER=cc) asks for the
// external program or `-C linker` names one that is not a C compiler
// driver (whose command line the in-process linker interprets). The
// result is session.Options.ExternalLinker.
func (inv *Invocation) externalLinkerReason() string {
	switch inv.Z.Linker {
	case "cc":
		return "-Z gorustc-linker=cc"
	case "env:cc":
		return "GORUSTC_LINKER=cc"
	}
	if inv.CG.Linker != "" && !ccFlavourLinker(inv.CG.Linker) {
		return "-C linker=" + inv.CG.Linker
	}
	return ""
}

// ccFlavourLinker reports whether prog is a C compiler driver: cc, gcc,
// clang, c++, g++, clang++, optionally with a target prefix
// (`x86_64-linux-gnu-gcc`) or a version suffix (`gcc-14`, `clang-18`).
func ccFlavourLinker(prog string) bool {
	b := filepath.Base(prog)
	if i := strings.LastIndexByte(b, '-'); i >= 0 && strings.Trim(b[i+1:], "0123456789.") == "" && i+1 < len(b) {
		b = b[:i]
	}
	if i := strings.LastIndexByte(b, '-'); i >= 0 {
		b = b[i+1:]
	}
	switch b {
	case "cc", "gcc", "clang", "c++", "g++", "clang++":
		return true
	}
	return false
}

// LinkImage links the sysroot image of b from units (codegen's image
// output) and objects (its module assembly) into b.Image: a shared object
// exporting every definition, binding its own references to its own
// definitions (-Bsymbolic), with the native libraries std's crates name.
// Every reference must resolve (-z defs) except the imports the image
// takes from the artifact that loads it (allocator shim, panic runtime:
// `__rust_*`). A *linker.LinkError with Undefined filled names the units
// whose references cannot be resolved; the caller excludes them and links
// again. The image is always linked in-process (cc cannot take units).
func LinkImage(b *SysrootBuild, objects []string, units []*backend.Unit, nativeLibs []session.NativeLib) error {
	sess := b.Sess
	l := &gccArgs{path: "cc"}
	l.cc("-m64", "-shared")
	l.link("-soname=" + filepath.Base(b.Image))
	l.link("-Bsymbolic", "-z", "defs", "--eh-frame-hdr", "-z", "noexecstack", "-z", "relro", "-z", "now")
	l.args = append(l.args, objects...)
	l.link("--as-needed")
	for _, lib := range nativeLibs {
		l.nativeLib(lib)
	}
	l.hintDynamic()
	l.cc("-nodefaultlibs")
	l.cc("-o")
	l.args = append(l.args, b.Image)
	res, err := linker.Link(linker.Config{
		Args:           l.args,
		Dir:            b.Dir,
		Units:          units,
		AllowUndefined: []string{"__rust_*", "*___rust_*"},
	})
	if err != nil {
		return err
	}
	for _, t := range res.Timings {
		sess.Timings.Add("link: "+t.Phase, t.Duration)
	}
	return nil
}

// LinkDelta links the final artifact of sess from the change of its unit
// set since the previous link (Incr's delta path): the command line of
// [Link] with the in-process linker's incremental mode forced on. When the
// previous output cannot be patched, the linker falls back to a full link
// from allUnits. Errors, including allUnits' own (no full unit set
// available), are returned unchanged so that the caller can fall back to
// the full pipeline; it is an error to call it for a staticlib or with an
// external linker selected.
func LinkDelta(sess *session.Session, objects []string, delta *linker.Delta, allUnits func() ([]*backend.Unit, error)) (patched bool, err error) {
	defer sess.Timings.Start("link")()
	if sess.Opts.Kind != session.CrateBin && sess.Opts.Kind != session.CrateCdylib {
		return false, fmt.Errorf("gorustc: delta link of crate type %d", sess.Opts.Kind)
	}
	if sess.Opts.ExternalLinker != "" {
		return false, fmt.Errorf("gorustc: delta link with the external linker (%s)", sess.Opts.ExternalLinker)
	}
	cmd, err := linkCommand(sess, objects)
	if err != nil {
		return false, err
	}
	if sess.Opts.PrintLinkArgs {
		fmt.Println(formatCommand(cmd))
	}
	res, err := linker.Link(linker.Config{
		Args:        cmd.Args,
		Dir:         sess.Graph.Crates[sess.Graph.Root].WorkDir,
		Incremental: true,
		Delta:       delta,
		AllUnits:    allUnits,
		TempDir:     sess.Opts.TempDir,
	})
	if err != nil {
		return false, err
	}
	for _, t := range res.Timings {
		sess.Timings.Add("link: "+t.Phase, t.Duration)
	}
	if sess.Opts.Cache.Stats {
		if res.Patched {
			fmt.Fprintln(os.Stderr, "gorustc linker: in-process delta (patched in place)")
		} else {
			fmt.Fprintf(os.Stderr, "gorustc linker: in-process delta (full link: %s)\n", res.FullReason)
		}
	}
	return res.Patched, nil
}
