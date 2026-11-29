package driver

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/session"
)

// Invocation is one parsed rustc command line. Its option table is a port of
// rustc_session::config::rustc_optgroups plus the `-C` table of
// rustc_session::options; everything rustc accepts is accepted, and the
// options that matter to gorustc are interpreted.
type Invocation struct {
	// RawArgs is the command line as given, passed verbatim to the real
	// rustc when the invocation is delegated; Args is the same after
	// `@argsfile` expansion.
	RawArgs []string
	Args    []string

	// Input is the crate root as given ("-" for stdin, "" for none).
	Input      string
	CrateName  string
	CrateTypes []session.CrateType
	// crateTypeNames keeps the spelling of each type for `--print
	// file-names` (lib and rlib differ only in name).
	crateTypeNames []string
	// crateTypesDefaulted is set when no --crate-type was given (the
	// root's #![crate_type] attributes then apply; applyCrateAttrs).
	crateTypesDefaulted bool
	Edition             base.Edition
	Emit                []EmitRequest
	Output              string // -o
	OutDir              string // --out-dir
	Target              string
	Sysroot             string
	Cfgs                []session.Cfg
	SearchPaths         []SearchPath
	NativeLibs          []session.NativeLib
	Externs             []ExternFlag
	Prints              []PrintRequest
	RemapPrefixes       []session.RemapPrefix
	RemapScope          string

	Version, Verbose, Help, Test bool

	ErrorFormat string // human, json, short, ...
	// JSONArtifacts is `--json=artifacts`: emit artifact notifications.
	JSONArtifacts bool

	CG CodegenOptions
	Z  UnstableOptions
}

// EmitRequest is one `--emit` kind with its optional explicit path.
type EmitRequest struct {
	Kind string // dep-info, metadata, link, obj, asm, llvm-ir, llvm-bc, mir, thin-link-bitcode
	Path string
}

// PathKind is the kind prefix of a `-L` flag.
type PathKind uint8

const (
	PathAll PathKind = iota
	PathNative
	PathCrate
	PathDependency
	PathFramework
)

var pathKindNames = [...]string{"all", "native", "crate", "dependency", "framework"}

func (k PathKind) String() string { return pathKindNames[k] }

// SearchPath is one `-L [KIND=]PATH` flag.
type SearchPath struct {
	Kind PathKind
	Dir  string
}

// ExternFlag is one `--extern [OPTS:]NAME[=PATH]` flag.
type ExternFlag struct {
	Name      string
	Path      string // empty: look the crate up in the search paths
	NoPrelude bool
	Private   bool
	NoUnused  bool
	Force     bool
}

// PrintRequest is one `--print KIND[=PATH]`.
type PrintRequest struct {
	Kind string
	Path string
}

// CodegenOptions are the `-C` options gorustc interprets; the rest of
// rustc's table is accepted and ignored (see codegenOption).
type CodegenOptions struct {
	OptLevel               string // "0".."3", "s", "z"
	DebugInfo              int
	DebugAssertions        *bool
	OverflowChecks         *bool
	Panic                  string // "", "abort", "unwind", "immediate-abort"
	Metadata               []string
	ExtraFilename          string
	CodegenUnits           int
	LinkArgs               []string // -C link-arg and -C link-args, in order
	Linker                 string
	Strip                  string
	LTO                    string
	SplitDebuginfo         string
	TargetCPU              string
	TargetFeatures         []string
	RelocationModel        string
	PreferDynamic          bool
	PreferDynamicSet       bool // -C prefer-dynamic was given (either value)
	Rpath                  bool
	DefaultLinkerLibraries bool
	Incremental            string
}

// UnstableOptions are the `-Z` options gorustc interprets. Every other `-Z`
// option is accepted and ignored: they only tune rustc internals.
type UnstableOptions struct {
	UnstableOptions bool
	// ChecksumHashAlgorithm requests `# checksum:` lines in dep-info
	// (cargo's checksum-freshness).
	ChecksumHashAlgorithm string
	UBChecks              *bool
	ContractChecks        bool
	Threads               int
	// DumpGraph is `-Z gorustc-dump-graph`: print the loaded session as JSON
	// and exit instead of compiling.
	DumpGraph bool
	// Flags records every `-Z` option (see session.Options.ZFlags).
	Flags map[string]string
	// Unpretty is `-Z unpretty=MODE`: print a registered debug rendering of
	// the program instead of compiling (see RegisterUnpretty).
	Unpretty string
	// ThreadLocal is `-Z gorustc-target-thread-local[=yes|no]` (or the
	// GORUSTC_TARGET_THREAD_LOCAL environment variable); nil means
	// DefaultTargetThreadLocal.
	ThreadLocal *bool
	// TimePasses is `-Z gorustc-time-passes` (or GORUSTC_TIME_PASSES=1):
	// report per-phase timings on stderr at exit.
	TimePasses bool
	// Linker is `-Z gorustc-linker=cc|internal` (or GORUSTC_LINKER): "cc"
	// runs the external linker program, "internal" (the default) gorustc's
	// in-process linker when the linker is cc-like.
	Linker string
	// SSAOpt is `-Z gorustc-ssa-opt[=yes|no]` (or GORUSTC_SSA_OPT=1);
	// nil means off.
	SSAOpt *bool
	// FEState is `-Z gorustc-fe-state[=yes|no]` (session.Options.FrontEndState).
	FEState bool
	// Link is `-Z gorustc-link=static|dynamic` ("" when not given): how
	// the final artifact links std (see Invocation.linkStd).
	Link string
	// Mir holds the MIR optimisation options (session.MirOptions).
	Mir session.MirOptions
	// PanicAbortTests is `-Z panic-abort-tests`: allow `--test` with
	// -C panic=abort, using the subprocess test runner.
	PanicAbortTests bool
	// StdBacktrace is `-Z gorustc-std-backtrace[=yes|no]` (or the
	// GORUSTC_STD_BACKTRACE environment variable); nil means
	// DefaultStdBacktrace.
	StdBacktrace *bool
}

// codegenOption reports whether name (normalised to underscores) is a `-C`
// option of rustc_session::options and whether rustc rejects it as removed.
// A switch rather than a map keeps it free of initialization work.
func codegenOption(name string) (known, removed bool) {
	switch name {
	case "ar", "inline_threshold", "no_stack_check", "soft_float":
		return true, true
	case "code_model", "codegen_units", "collapse_macro_debuginfo", "control_flow_guard", "debug_assertions", "debuginfo", "default_linker_libraries", "dlltool", "dwarf_version", "embed_bitcode", "embed_metadata", "extra_filename", "force_frame_pointers", "force_unwind_tables", "help", "incremental", "instrument_coverage", "jump_tables", "link_arg", "link_args", "link_dead_code", "link_self_contained", "linker", "linker_features", "linker_flavor", "linker_plugin_lto", "llvm_args", "lto", "metadata", "no_prepopulate_passes", "no_redzone", "no_vectorize_loops", "no_vectorize_slp", "opt_level", "overflow_checks", "panic", "passes", "prefer_dynamic", "profile_generate", "profile_sample_use", "profile_use", "relocation_model", "relro_level", "remark", "rpath", "save_temps", "split_debuginfo", "strip", "symbol_mangling_version", "target_cpu", "target_feature", "unsafe_allow_abi_mismatch":
		return true, false
	}
	return false, false
}

// optKind describes how an option of rustc_optgroups takes its value.
type optKind uint8

const (
	optFlag  optKind = iota // no value
	optValue                // exactly one value
)

// longOption returns the kind of a long option of rustc_optgroups.
func longOption(name string) (optKind, bool) {
	switch name {
	case "help", "test", "version", "verbose":
		return optFlag, true
	case "cfg", "check-cfg", "crate-type", "crate-name", "edition", "emit", "print", "out-dir", "explain", "target", "allow", "warn", "force-warn", "deny", "forbid", "cap-lints", "codegen", "extern", "sysroot", "error-format", "json", "color", "diagnostic-width", "remap-path-prefix", "remap-path-scope", "jobs", "jobs-frontend", "jobs-backend", "jobs-linker":
		return optValue, true
	}
	return 0, false
}

// shortOption returns the long spelling ("" when there is none) and kind of
// a short option of rustc_optgroups.
func shortOption(c byte) (long string, kind optKind, ok bool) {
	switch c {
	case 'h':
		return "help", optFlag, true
	case 'g':
		return "", optFlag, true
	case 'O':
		return "", optFlag, true
	case 'V':
		return "version", optFlag, true
	case 'v':
		return "verbose", optFlag, true
	case 'o':
		return "", optValue, true
	case 'L':
		return "", optValue, true
	case 'l':
		return "", optValue, true
	case 'A':
		return "allow", optValue, true
	case 'W':
		return "warn", optValue, true
	case 'D':
		return "deny", optValue, true
	case 'F':
		return "forbid", optValue, true
	case 'C':
		return "codegen", optValue, true
	case 'Z':
		return "", optValue, true
	case 'j':
		return "jobs", optValue, true
	}
	return "", 0, false
}

// UsageError is a malformed command line. Its message names the offending
// flag or value.
type UsageError struct{ Msg string }

func (e *UsageError) Error() string { return e.Msg }

func usagef(format string, args ...any) error { return &UsageError{fmt.Sprintf(format, args...)} }

// ExpandArgFiles expands `@path` (one argument per line) and, after
// `-Z shell-argfiles`, `@shell:path` (shell-quoted) arguments as
// rustc_driver_impl::args does. Expansion is not recursive.
func ExpandArgFiles(args []string) ([]string, error) {
	out := make([]string, 0, len(args))
	shell := false
	nextIsZ := false
	push := func(a string) {
		if nextIsZ {
			if a == "shell-argfiles" {
				shell = true
			}
			nextIsZ = false
		} else if z, ok := strings.CutPrefix(a, "-Z"); ok {
			if z == "" {
				nextIsZ = true
			} else if z == "shell-argfiles" {
				shell = true
			}
		}
		out = append(out, a)
	}
	for _, a := range args {
		file, ok := strings.CutPrefix(a, "@")
		if !ok {
			push(a)
			continue
		}
		if p, isShell := strings.CutPrefix(file, "shell:"); isShell && shell {
			data, err := os.ReadFile(p)
			if err != nil {
				return nil, usagef("failed to load argument file: IO error: %s: %v", p, err)
			}
			words, err := shellSplit(string(data))
			if err != nil {
				return nil, usagef("failed to load argument file: invalid shell-style arguments in %s", p)
			}
			for _, w := range words {
				push(w)
			}
			continue
		}
		data, err := os.ReadFile(file)
		if err != nil {
			return nil, usagef("failed to load argument file: IO error: %s: %v", file, err)
		}
		if !isValidUTF8(data) {
			return nil, usagef("failed to load argument file: Utf8 error in %s", file)
		}
		if len(data) == 0 {
			continue
		}
		// str::lines: no empty final line, "\r\n" endings accepted.
		for _, line := range strings.Split(strings.TrimSuffix(string(data), "\n"), "\n") {
			push(strings.TrimSuffix(line, "\r"))
		}
	}
	return out, nil
}

func isValidUTF8(b []byte) bool { return strings.ToValidUTF8(string(b), "\uFFFD") == string(b) }

// shellSplit splits s like POSIX sh word splitting with single quotes,
// double quotes and backslash escapes (the shlex crate's semantics).
func shellSplit(s string) ([]string, error) {
	var words []string
	var cur strings.Builder
	inWord := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			if inWord {
				words = append(words, cur.String())
				cur.Reset()
				inWord = false
			}
		case c == '\'':
			inWord = true
			j := strings.IndexByte(s[i+1:], '\'')
			if j < 0 {
				return nil, fmt.Errorf("unterminated quote")
			}
			cur.WriteString(s[i+1 : i+1+j])
			i += j + 1
		case c == '"':
			inWord = true
			i++
			for ; i < len(s) && s[i] != '"'; i++ {
				if s[i] == '\\' && i+1 < len(s) && strings.IndexByte("$`\"\\\n", s[i+1]) >= 0 {
					i++
					if s[i] == '\n' {
						continue
					}
				}
				cur.WriteByte(s[i])
			}
			if i >= len(s) {
				return nil, fmt.Errorf("unterminated quote")
			}
		case c == '\\':
			inWord = true
			if i+1 >= len(s) {
				return nil, fmt.Errorf("trailing backslash")
			}
			i++
			if s[i] != '\n' {
				cur.WriteByte(s[i])
			}
		case c == '#' && !inWord:
			for i < len(s) && s[i] != '\n' {
				i++
			}
		default:
			inWord = true
			cur.WriteByte(c)
		}
	}
	if inWord {
		words = append(words, cur.String())
	}
	return words, nil
}

// ParseArgs parses a rustc command line (without the program name).
func ParseArgs(rawArgs []string) (*Invocation, error) {
	args, err := ExpandArgFiles(rawArgs)
	if err != nil {
		return nil, err
	}
	inv := &Invocation{RawArgs: rawArgs, Args: args, ErrorFormat: "human"}
	inv.CG.OptLevel = "0"
	inv.Z.Mir = session.DefaultMirOptions()
	var free []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			free = append(free, args[i+1:]...)
			break
		}
		if strings.HasPrefix(a, "--") {
			name, val, hasVal := strings.Cut(a[2:], "=")
			kind, ok := longOption(name)
			if !ok {
				return nil, usagef("Unrecognized option: '%s'", name)
			}
			if kind == optFlag {
				if hasVal {
					return nil, usagef("Option '%s' does not take an argument", name)
				}
				if err := inv.apply(name, ""); err != nil {
					return nil, err
				}
				continue
			}
			if !hasVal {
				if i+1 >= len(args) {
					return nil, usagef("Argument to option '%s' missing", name)
				}
				i++
				val = args[i]
			}
			if err := inv.apply(name, val); err != nil {
				return nil, err
			}
			continue
		}
		if len(a) > 1 && a[0] == '-' {
			// A group of short options; a value-taking option consumes the
			// rest of the group or the next argument (getopts semantics).
			for j := 1; j < len(a); j++ {
				long, kind, ok := shortOption(a[j])
				if !ok {
					return nil, usagef("Unrecognized option: '%c'", a[j])
				}
				key := long
				if key == "" {
					key = string(a[j])
				}
				if kind == optFlag {
					if err := inv.apply(key, ""); err != nil {
						return nil, err
					}
					continue
				}
				val := a[j+1:]
				if val == "" {
					if i+1 >= len(args) {
						return nil, usagef("Argument to option '%c' missing", a[j])
					}
					i++
					val = args[i]
				}
				if err := inv.apply(key, val); err != nil {
					return nil, err
				}
				break
			}
			continue
		}
		free = append(free, a)
	}
	switch len(free) {
	case 0:
	case 1:
		inv.Input = free[0]
	default:
		return nil, usagef("multiple input filenames provided (first two filenames are `%s` and `%s`)", free[0], free[1])
	}
	if len(inv.CrateTypes) == 0 {
		inv.CrateTypes = []session.CrateType{session.CrateBin}
		inv.crateTypeNames = []string{"bin"}
		inv.crateTypesDefaulted = true
	}
	if len(inv.Emit) == 0 {
		inv.Emit = []EmitRequest{{Kind: "link"}}
	}
	if inv.JSONArtifacts && inv.ErrorFormat != "json" {
		return nil, usagef("using `--json` requires also using `--error-format=json`")
	}
	return inv, nil
}

// apply records one option. key is the long name, or the short letter for
// options without one.
func (inv *Invocation) apply(key, val string) error {
	switch key {
	case "help":
		inv.Help = true
	case "version":
		inv.Version = true
	case "verbose":
		inv.Verbose = true
	case "test":
		inv.Test = true
	case "g":
		inv.CG.DebugInfo = 2
	case "O":
		inv.CG.OptLevel = "3"
	case "o":
		inv.Output = val
	case "out-dir":
		inv.OutDir = val
	case "crate-name":
		inv.CrateName = val
	case "edition":
		ed, ok := base.ParseEdition(val)
		if !ok {
			if val == "future" {
				return usagef("edition `future` is unstable and not supported by gorustc")
			}
			return usagef("argument for `--edition` must be one of: 2015|2018|2021|2024. (instead was `%s`)", val)
		}
		inv.Edition = ed
	case "crate-type":
		for _, t := range strings.Split(val, ",") {
			ct, ok := parseCrateType(t)
			if !ok {
				return usagef("unknown crate type: `%s`, expected one of: `lib`, `rlib`, `staticlib`, `dylib`, `cdylib`, `bin`, `proc-macro`", t)
			}
			dup := false
			for _, n := range inv.crateTypeNames {
				if n == t || (ct == session.CrateRlib && (n == "lib" || n == "rlib") && (t == "lib" || t == "rlib")) {
					dup = true
				}
			}
			if !dup {
				inv.CrateTypes = append(inv.CrateTypes, ct)
				inv.crateTypeNames = append(inv.crateTypeNames, t)
			}
		}
	case "emit":
		for _, e := range strings.Split(val, ",") {
			kind, path, _ := strings.Cut(e, "=")
			switch kind {
			case "asm", "llvm-bc", "llvm-ir", "mir", "obj", "metadata", "link", "dep-info", "thin-link-bitcode":
			default:
				return usagef("unknown emission type: `%s` - expected one of: `llvm-bc`, `asm`, `llvm-ir`, `mir`, `obj`, `metadata`, `link`, `dep-info`, `thin-link-bitcode`", kind)
			}
			replaced := false
			for i := range inv.Emit {
				if inv.Emit[i].Kind == kind {
					inv.Emit[i].Path = path
					replaced = true
				}
			}
			if !replaced {
				inv.Emit = append(inv.Emit, EmitRequest{Kind: kind, Path: path})
			}
		}
	case "print":
		kind, path, _ := strings.Cut(val, "=")
		if !isPrintKind(kind) {
			return usagef("unknown print request: `%s`", kind)
		}
		inv.Prints = append(inv.Prints, PrintRequest{Kind: kind, Path: path})
	case "target":
		inv.Target = val
	case "sysroot":
		inv.Sysroot = val
	case "cfg":
		c, err := parseCfgSpec(val)
		if err != nil {
			return err
		}
		inv.Cfgs = append(inv.Cfgs, c)
	case "check-cfg", "allow", "warn", "force-warn", "deny", "forbid", "W", "A", "D", "F",
		"color", "diagnostic-width", "jobs", "jobs-frontend", "jobs-backend", "jobs-linker":
		// Lints and diagnostics rendering do not exist in gorustc;
		// parallelism comes from -Z threads.
	case "cap-lints":
		switch val {
		case "allow", "warn", "deny", "forbid", "force-warn":
		default:
			return usagef("unknown lint level: `%s`", val)
		}
	case "explain":
		return usagef("--explain is not supported by gorustc")
	case "error-format":
		switch val {
		case "human", "json", "short", "pretty-json", "human-annotate-rs", "human-unicode":
		default:
			return usagef("argument for `--error-format` must be `human`, `human-annotate-rs`, `human-unicode`, `json`, `pretty-json` or `short` (instead was `%s`)", val)
		}
		inv.ErrorFormat = val
		if val == "pretty-json" {
			inv.ErrorFormat = "json"
		}
	case "json":
		for _, j := range strings.Split(val, ",") {
			switch j {
			case "artifacts":
				inv.JSONArtifacts = true
			case "diagnostic-short", "diagnostic-rendered-ansi", "diagnostic-unicode",
				"future-incompat", "unused-externs", "unused-externs-silent", "timings":
			default:
				return usagef("unknown `--json` option `%s`", j)
			}
		}
	case "remap-path-prefix":
		i := strings.LastIndexByte(val, '=')
		if i < 0 {
			return usagef("--remap-path-prefix must contain '=' between FROM and TO")
		}
		inv.RemapPrefixes = append(inv.RemapPrefixes, session.RemapPrefix{From: val[:i], To: val[i+1:]})
	case "remap-path-scope":
		for _, s := range strings.Split(val, ",") {
			switch s {
			case "macro", "diagnostics", "debuginfo", "coverage", "object", "all":
			default:
				return usagef("argument for `--remap-path-scope` must be a comma separated list of scopes: `macro`, `diagnostics`, `debuginfo`, `coverage`, `object`, `all`")
			}
		}
		inv.RemapScope = val
	case "L":
		sp, err := parseSearchPath(val)
		if err != nil {
			return err
		}
		inv.SearchPaths = append(inv.SearchPaths, sp)
	case "l":
		lib, err := parseNativeLib(val)
		if err != nil {
			return err
		}
		inv.NativeLibs = append(inv.NativeLibs, lib)
	case "extern":
		e, err := parseExtern(val)
		if err != nil {
			return err
		}
		inv.Externs = append(inv.Externs, e)
	case "codegen":
		return inv.applyCodegen(val)
	case "Z":
		return inv.applyUnstable(val)
	default:
		base.Bugf("driver: option %q has no handler", key)
	}
	return nil
}

func parseCrateType(t string) (session.CrateType, bool) {
	switch t {
	case "bin":
		return session.CrateBin, true
	case "lib", "rlib":
		return session.CrateRlib, true
	case "dylib":
		return session.CrateDylib, true
	case "cdylib":
		return session.CrateCdylib, true
	case "staticlib":
		return session.CrateStaticlib, true
	case "proc-macro":
		return session.CrateProcMacro, true
	}
	return 0, false
}

// parseCfgSpec parses a `--cfg` value: `name` or `name="value"`.
func parseCfgSpec(spec string) (session.Cfg, error) {
	spec = strings.TrimSpace(spec)
	name, rest, hasVal := strings.Cut(spec, "=")
	name = strings.TrimSpace(name)
	if !isIdent(name) {
		return session.Cfg{}, usagef("invalid `--cfg` argument: `%s` (expected `key` or `key=\"value\"`)", spec)
	}
	if !hasVal {
		return session.Cfg{Name: name}, nil
	}
	rest = strings.TrimSpace(rest)
	v, err := strconv.Unquote(rest)
	if err != nil || len(rest) < 2 || rest[0] != '"' {
		return session.Cfg{}, usagef("invalid `--cfg` argument: `%s` (expected `key` or `key=\"value\"`)", spec)
	}
	return session.Cfg{Name: name, Value: v, HasValue: true}, nil
}

func isIdent(s string) bool {
	s = strings.TrimPrefix(s, "r#")
	if s == "" {
		return false
	}
	for i, r := range s {
		if r == '_' || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (i > 0 && r >= '0' && r <= '9') || r > 0x7f {
			continue
		}
		return false
	}
	return true
}

func isASCIIIdent(s string) bool {
	if s == "" {
		return false
	}
	for i := range len(s) {
		c := s[i]
		if c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (i > 0 && c >= '0' && c <= '9') {
			continue
		}
		return false
	}
	return true
}

// parseSearchPath ports SearchPath::from_cli_opt.
func parseSearchPath(v string) (SearchPath, error) {
	kind := PathAll
	for k, n := range pathKindNames {
		if rest, ok := strings.CutPrefix(v, n+"="); ok {
			kind, v = PathKind(k), rest
			break
		}
	}
	if strings.HasPrefix(v, "@RUSTC_BUILTIN") {
		return SearchPath{}, usagef("-L @RUSTC_BUILTIN is not supported by gorustc")
	}
	if v == "" {
		return SearchPath{}, usagef("empty search path given via `-L`")
	}
	return SearchPath{Kind: kind, Dir: v}, nil
}

// parseNativeLib ports rustc_session::config::native_libs::parse_native_lib:
// `[KIND[:MODIFIERS]=]NAME[:RENAME]`.
func parseNativeLib(v string) (session.NativeLib, error) {
	var lib session.NativeLib
	name := v
	var kind, mods string
	if k, n, ok := strings.Cut(v, "="); ok {
		kind, name = k, n
		if k2, m, ok := strings.Cut(kind, ":"); ok {
			kind, mods = k2, m
		}
		switch kind {
		case "static", "dylib", "framework":
		case "link-arg":
			return lib, usagef("-l link-arg=... is not supported by gorustc")
		default:
			return lib, usagef("unknown library kind `%s`, expected one of: static, dylib, framework, link-arg", kind)
		}
	}
	lib.Kind = kind
	if n, rename, ok := strings.Cut(name, ":"); ok {
		return lib, usagef("-l %s: renaming a #[link] library (`%s` to `%s`) is not supported by gorustc", v, n, rename)
	}
	lib.Name = name
	if mods != "" {
		seen := map[string]bool{}
		for _, m := range strings.Split(mods, ",") {
			if len(m) < 2 || (m[0] != '+' && m[0] != '-') {
				return lib, usagef("invalid linking modifier syntax, expected '+' or '-' prefix before one of: bundle, verbatim, whole-archive, as-needed, export-symbols")
			}
			on, mod := m[0] == '+', m[1:]
			if seen[mod] {
				return lib, usagef("multiple `%s` modifiers in a single `-l` option", mod)
			}
			seen[mod] = true
			switch mod {
			case "bundle":
				if kind != "static" {
					return lib, usagef("linking modifier `bundle` is only compatible with `static` linking kind")
				}
				lib.NoBundle = !on
			case "whole-archive":
				if kind != "static" {
					return lib, usagef("linking modifier `whole-archive` is only compatible with `static` linking kind")
				}
				lib.WholeArchive = on
			case "verbatim":
				lib.Verbatim = on
			case "as-needed":
				if kind != "dylib" && kind != "framework" {
					return lib, usagef("linking modifier `as-needed` is only compatible with `dylib` and `framework` linking kinds")
				}
				lib.NoAsNeeded = !on
			case "export-symbols":
				if kind != "static" {
					return lib, usagef("linking modifier `export-symbols` is only compatible with `static` linking kind")
				}
				if on {
					return lib, usagef("-l %s: the `+export-symbols` modifier is not supported by gorustc", v)
				}
			default:
				return lib, usagef("unknown linking modifier `%s`, expected one of: bundle, verbatim, whole-archive, as-needed, export-symbols", mod)
			}
		}
	}
	if lib.Name == "" {
		return lib, usagef("library name must not be empty")
	}
	return lib, nil
}

// parseExtern ports split_extern_opt and parse_externs.
func parseExtern(v string) (ExternFlag, error) {
	var e ExternFlag
	name, path, hasPath := strings.Cut(v, "=")
	if hasPath {
		e.Path = path
	}
	if opts, n, ok := strings.Cut(name, ":"); ok {
		name = n
		for _, o := range strings.Split(opts, ",") {
			switch o {
			case "priv":
				e.Private = true
			case "noprelude":
				if !hasPath {
					return e, usagef("the `noprelude` --extern option requires a file path")
				}
				e.NoPrelude = true
			case "nounused":
				e.NoUnused = true
			case "force":
				e.Force = true
			default:
				return e, usagef("unknown --extern option `%s`", o)
			}
		}
	}
	if !isASCIIIdent(name) {
		return e, usagef("crate name `%s` passed to `--extern` is not a valid ASCII identifier", name)
	}
	e.Name = name
	return e, nil
}

func parseBoolValue(v string, has bool) (bool, bool) {
	if !has {
		return true, true
	}
	switch v {
	case "y", "yes", "on", "true":
		return true, true
	case "n", "no", "off", "false":
		return false, true
	}
	return false, false
}

// applyCodegen handles one `-C key[=value]`.
func (inv *Invocation) applyCodegen(opt string) error {
	key, val, has := strings.Cut(opt, "=")
	norm := strings.ReplaceAll(key, "-", "_")
	known, removed := codegenOption(norm)
	if !known {
		return usagef("unknown codegen option: `%s`", key)
	}
	if removed {
		return usagef("`-C %s`: this option has been removed", key)
	}
	cg := &inv.CG
	badValue := func(expect string) error {
		if !has {
			return usagef("codegen option `%s` requires %s (C %s=<value>)", key, expect, key)
		}
		return usagef("incorrect value `%s` for codegen option `%s` - %s was expected", val, key, expect)
	}
	boolOpt := func(dst *bool) error {
		b, ok := parseBoolValue(val, has)
		if !ok {
			return badValue("one of: `y`, `yes`, `on`, `true`, `n`, `no`, `off` or `false`")
		}
		*dst = b
		return nil
	}
	optBool := func(dst **bool) error {
		b, ok := parseBoolValue(val, has)
		if !ok {
			return badValue("one of: `y`, `yes`, `on`, `true`, `n`, `no`, `off` or `false`")
		}
		*dst = &b
		return nil
	}
	switch norm {
	case "opt_level":
		switch val {
		case "0", "1", "2", "3", "s", "z":
			cg.OptLevel = val
		default:
			return badValue("optimization level needs to be between 0-3, s or z (instead was `" + val + "`)")
		}
	case "debuginfo":
		switch val {
		case "0", "none", "false", "n", "no", "off":
			cg.DebugInfo = 0
		case "1", "limited", "line-tables-only", "line-directives-only":
			cg.DebugInfo = 1
		case "2", "full", "true", "y", "yes", "on":
			cg.DebugInfo = 2
		default:
			return badValue("either an integer (0, 1, 2), `none`, `line-directives-only`, `line-tables-only`, `limited`, or `full`")
		}
	case "debug_assertions":
		return optBool(&cg.DebugAssertions)
	case "overflow_checks":
		return optBool(&cg.OverflowChecks)
	case "panic":
		switch val {
		case "abort", "unwind", "immediate-abort":
			cg.Panic = val
		default:
			return badValue("either `unwind`, `abort`, or `immediate-abort`")
		}
	case "metadata":
		cg.Metadata = append(cg.Metadata, strings.Fields(val)...)
	case "extra_filename":
		cg.ExtraFilename = val
	case "codegen_units":
		n, err := strconv.Atoi(val)
		if err != nil {
			return badValue("a number")
		}
		cg.CodegenUnits = n
	case "link_arg":
		if !has {
			return badValue("a string")
		}
		cg.LinkArgs = append(cg.LinkArgs, val)
	case "link_args":
		cg.LinkArgs = append(cg.LinkArgs, strings.Fields(val)...)
	case "linker":
		cg.Linker = val
	case "strip":
		switch val {
		case "none", "debuginfo", "symbols":
			cg.Strip = val
		default:
			return badValue("either `none`, `debuginfo`, or `symbols`")
		}
	case "lto":
		switch val {
		case "", "y", "yes", "on", "true", "fat", "thin", "n", "no", "off", "false":
			cg.LTO = val
		default:
			return badValue("either a boolean (`yes`, `no`, `on`, `off`, etc), `thin`, `fat`, or omitted")
		}
	case "split_debuginfo":
		switch val {
		case "off", "packed", "unpacked":
			cg.SplitDebuginfo = val
		default:
			return badValue("one of supported split-debuginfo modes (`off`, `packed`, or `unpacked`)")
		}
	case "target_cpu":
		cg.TargetCPU = val
	case "target_feature":
		for _, f := range strings.Split(val, ",") {
			if f != "" {
				cg.TargetFeatures = append(cg.TargetFeatures, f)
			}
		}
	case "relocation_model":
		switch val {
		case "pic", "pie", "default", "static", "dynamic-no-pic", "ropi", "rwpi", "ropi-rwpi":
			cg.RelocationModel = val
		default:
			return badValue("a valid relocation model (`rustc --print relocation-models` for details)")
		}
	case "prefer_dynamic":
		cg.PreferDynamicSet = true
		return boolOpt(&cg.PreferDynamic)
	case "rpath":
		return boolOpt(&cg.Rpath)
	case "default_linker_libraries":
		return boolOpt(&cg.DefaultLinkerLibraries)
	case "incremental":
		cg.Incremental = val
	}
	return nil
}

// applyUnstable handles one `-Z key[=value]`.
func (inv *Invocation) applyUnstable(opt string) error {
	key, val, has := strings.Cut(opt, "=")
	norm := strings.ReplaceAll(key, "_", "-")
	z := &inv.Z
	if z.Flags == nil {
		z.Flags = map[string]string{}
	}
	z.Flags[norm] = val
	if handled, err := applyMirOption(&z.Mir, norm, val, has); handled {
		return err
	}
	switch norm {
	case "unstable-options":
		z.UnstableOptions = true
	case "checksum-hash-algorithm":
		switch val {
		case "md5", "sha1", "sha256", "blake3":
			z.ChecksumHashAlgorithm = val
		default:
			return usagef("incorrect value `%s` for unstable option `checksum-hash-algorithm` - one of: `md5`, `sha1`, `sha256` or `blake3` was expected", val)
		}
	case "ub-checks":
		b, ok := parseBoolValue(val, has)
		if !ok {
			return usagef("incorrect value `%s` for unstable option `ub-checks`", val)
		}
		z.UBChecks = &b
	case "contract-checks":
		b, ok := parseBoolValue(val, has)
		if !ok {
			return usagef("incorrect value `%s` for unstable option `contract-checks`", val)
		}
		z.ContractChecks = b
	case "threads":
		n, err := strconv.Atoi(val)
		if err != nil {
			return usagef("incorrect value `%s` for unstable option `threads` - a number was expected", val)
		}
		z.Threads = n
	case "unpretty":
		if val == "" {
			return usagef("unstable option `unpretty` requires a value (Z unpretty=<mode>)")
		}
		z.Unpretty = val
	case "gorustc-dump-graph":
		z.DumpGraph = true
	case "gorustc-ssa-opt":
		b, ok := parseBoolValue(val, has)
		if !ok {
			return usagef("incorrect value `%s` for unstable option `gorustc-ssa-opt` - a boolean was expected", val)
		}
		z.SSAOpt = &b
	case "gorustc-fe-state":
		b, ok := parseBoolValue(val, has)
		if !ok {
			return usagef("incorrect value `%s` for unstable option `gorustc-fe-state` - a boolean was expected", val)
		}
		z.FEState = b
	case "gorustc-linker":
		switch val {
		case "cc", "internal":
			z.Linker = val
		default:
			return usagef("incorrect value `%s` for unstable option `gorustc-linker` - `cc` or `internal` was expected", val)
		}
	case "gorustc-link":
		switch val {
		case "static", "dynamic":
			z.Link = val
		default:
			return usagef("incorrect value `%s` for unstable option `gorustc-link` - `static` or `dynamic` was expected", val)
		}
	case "gorustc-target-thread-local":
		b, ok := parseBoolValue(val, has)
		if !ok {
			return usagef("incorrect value `%s` for unstable option `gorustc-target-thread-local` - a boolean was expected", val)
		}
		z.ThreadLocal = &b
	case "gorustc-time-passes":
		b, ok := parseBoolValue(val, has)
		if !ok {
			return usagef("incorrect value `%s` for unstable option `gorustc-time-passes` - a boolean was expected", val)
		}
		z.TimePasses = b
	case "panic-abort-tests":
		b, ok := parseBoolValue(val, has)
		if !ok {
			return usagef("incorrect value `%s` for unstable option `panic-abort-tests` - a boolean was expected", val)
		}
		z.PanicAbortTests = b
	case "gorustc-std-backtrace":
		b, ok := parseBoolValue(val, has)
		if !ok {
			return usagef("incorrect value `%s` for unstable option `gorustc-std-backtrace` - a boolean was expected", val)
		}
		z.StdBacktrace = &b
	}
	return nil
}

// isPrintKind reports whether k is a print request rustc knows.
func isPrintKind(k string) bool {
	switch k {
	case "all-target-specs-json", "backend-has-zstd", "calling-conventions", "cfg", "check-cfg",
		"code-models", "crate-name", "crate-root-lint-levels", "deployment-target", "file-names",
		"host-tuple", "link-args", "native-static-libs", "relocation-models", "split-debuginfo",
		"stack-protector-strategies", "supported-crate-types", "sysroot", "target-cpus",
		"target-features", "target-libdir", "target-list", "target-spec-json",
		"target-spec-json-schema", "tls-models", "wasm-proc-macro-tuple":
		return true
	}
	return strings.HasPrefix(k, "backend-has-mnemonic")
}

// optSizeKind returns 1 for -C opt-level=s, 2 for z, 0 otherwise.
func (inv *Invocation) optSizeKind() uint8 {
	switch inv.CG.OptLevel {
	case "s":
		return 1
	case "z":
		return 2
	}
	return 0
}

// optLevel returns the numeric opt level and whether it optimises for size.
func (inv *Invocation) optLevel() (int, bool) {
	switch inv.CG.OptLevel {
	case "1":
		return 1, false
	case "2":
		return 2, false
	case "3":
		return 3, false
	case "s", "z":
		return 2, true
	}
	return 0, false
}

// debugAssertions ports Options::debug_assertions: on unless optimising.
func (inv *Invocation) debugAssertions() bool {
	if inv.CG.DebugAssertions != nil {
		return *inv.CG.DebugAssertions
	}
	return inv.CG.OptLevel == "0"
}

// overflowChecks ports Session::overflow_checks.
func (inv *Invocation) overflowChecks() bool {
	if inv.CG.OverflowChecks != nil {
		return *inv.CG.OverflowChecks
	}
	return inv.debugAssertions()
}

// ubChecks ports Session::ub_checks.
func (inv *Invocation) ubChecks() bool {
	if inv.Z.UBChecks != nil {
		return *inv.Z.UBChecks
	}
	return inv.debugAssertions()
}

// DefaultPanicStrategy is the panic strategy without `-C panic`: unwind,
// rustc's default for x86_64-unknown-linux-gnu. `--print cfg`, the session
// options and manifests derive from it through Invocation.panicStrategy;
// sysroot crates are always compiled with cfg(panic = "unwind") like the
// shipped std (see buildSysroot).
const DefaultPanicStrategy = session.PanicUnwind

// panicStrategy is the effective `-C panic`; immediate-abort behaves as
// abort for cfg purposes.
func (inv *Invocation) panicStrategy() session.PanicStrategy {
	switch inv.CG.Panic {
	case "unwind":
		return session.PanicUnwind
	case "abort", "immediate-abort":
		return session.PanicAbort
	}
	return DefaultPanicStrategy
}

// outputCrateTypes are the artifacts the invocation produces: with
// `--test` a single test-harness executable whatever `--crate-type` says,
// as rustc's collect_crate_types does.
func (inv *Invocation) outputCrateTypes() []session.CrateType {
	if inv.Test {
		return []session.CrateType{session.CrateBin}
	}
	return inv.CrateTypes
}

func (inv *Invocation) hasCrateType(t session.CrateType) bool {
	for _, c := range inv.CrateTypes {
		if c == t {
			return true
		}
	}
	return false
}

// applyEnvOptions folds the environment variables that stand for gorustc
// `-Z` switches into inv; an explicit flag wins over the environment.
func (inv *Invocation) applyEnvOptions(getenv func(string) (string, bool)) error {
	envBool := func(k string) (bool, bool, error) {
		v, ok := getenv(k)
		if !ok || v == "" {
			return false, false, nil
		}
		switch v {
		case "1", "y", "yes", "on", "true":
			return true, true, nil
		case "0", "n", "no", "off", "false":
			return false, true, nil
		}
		return false, false, usagef("%s=%s: expected 1 or 0", k, v)
	}
	if inv.Z.ThreadLocal == nil {
		b, ok, err := envBool("GORUSTC_TARGET_THREAD_LOCAL")
		if err != nil {
			return err
		}
		if ok {
			inv.Z.ThreadLocal = &b
		}
	}
	if inv.Z.StdBacktrace == nil {
		b, ok, err := envBool("GORUSTC_STD_BACKTRACE")
		if err != nil {
			return err
		}
		if ok {
			inv.Z.StdBacktrace = &b
		}
	}
	if inv.Z.SSAOpt == nil {
		b, ok, err := envBool("GORUSTC_SSA_OPT")
		if err != nil {
			return err
		}
		if ok {
			inv.Z.SSAOpt = &b
		}
	}
	if inv.Z.Linker == "" {
		switch v, _ := getenv("GORUSTC_LINKER"); v {
		case "":
		case "cc", "internal":
			inv.Z.Linker = "env:" + v
		default:
			return usagef("GORUSTC_LINKER=%s: expected cc or internal", v)
		}
	}
	if _, set := inv.Z.Flags["gorustc-time-passes"]; !set {
		b, _, err := envBool("GORUSTC_TIME_PASSES")
		if err != nil {
			return err
		}
		inv.Z.TimePasses = b
	}
	return nil
}

// stdBacktrace reports whether std is built with its `backtrace` feature.
func (inv *Invocation) stdBacktrace() bool {
	if inv.Z.StdBacktrace != nil {
		return *inv.Z.StdBacktrace
	}
	return DefaultStdBacktrace
}

// targetThreadLocal reports whether the target cfg has target_thread_local.
func (inv *Invocation) targetThreadLocal() bool {
	if inv.Z.ThreadLocal != nil {
		return *inv.Z.ThreadLocal
	}
	return DefaultTargetThreadLocal
}

// cfgOptions returns the options that feed this crate's non-target cfgs.
func (inv *Invocation) cfgOptions() cfgOptions {
	return cfgOptions{
		debugAssertions: inv.debugAssertions(),
		overflowChecks:  inv.overflowChecks(),
		ubChecks:        inv.ubChecks(),
		contractChecks:  inv.Z.ContractChecks,
		panic:           inv.panicStrategy(),
		procMacro:       inv.hasCrateType(session.CrateProcMacro),
		test:            inv.Test,
		threadLocal:     inv.targetThreadLocal(),
	}
}

// crateName returns `--crate-name`, or the input file stem with `-` mapped
// to `_` as rustc does when neither the flag nor `#![crate_name]` is given.
// gorustc does not read `#![crate_name]` before parsing exists.
func (inv *Invocation) crateName() string {
	if inv.CrateName != "" {
		return inv.CrateName
	}
	return strings.ReplaceAll(inv.inputStem(), "-", "_")
}

func (inv *Invocation) inputStem() string {
	if inv.Input == "" || inv.Input == "-" {
		return "rust_out"
	}
	b := filepath.Base(inv.Input)
	if i := strings.LastIndexByte(b, '.'); i > 0 {
		b = b[:i]
	}
	return b
}

func (inv *Invocation) hasEmit(kind string) bool {
	for _, e := range inv.Emit {
		if e.Kind == kind {
			return true
		}
	}
	return false
}

// applyMirOption parses the MIR optimisation `-Z` options with rustc's
// parsers (parse_opt_number, parse_opt_bool, parse_bool,
// parse_list_with_polarity, parse_inlining_threshold,
// parse_mir_strip_debuginfo). It reports whether name is one of them.
func applyMirOption(m *session.MirOptions, name, val string, has bool) (bool, error) {
	bad := func(expect string) (bool, error) {
		return true, usagef("incorrect value `%s` for unstable option `%s` - %s was expected", val, name, expect)
	}
	optNumber := func(dst *int) (bool, error) {
		n, err := strconv.ParseUint(val, 10, 63)
		if !has || err != nil {
			return bad("a number")
		}
		*dst = int(n)
		return true, nil
	}
	optBool := func(dst *int8) (bool, error) {
		b, ok := parseBoolValue(val, has)
		if !ok {
			return bad("one of: `y`, `yes`, `on`, `true`, `n`, `no`, `off` or `false`")
		}
		*dst = 0
		if b {
			*dst = 1
		}
		return true, nil
	}
	flag := func(dst *bool) (bool, error) {
		b, ok := parseBoolValue(val, has)
		if !ok {
			return bad("one of: `y`, `yes`, `on`, `true`, `n`, `no`, `off` or `false`")
		}
		*dst = b
		return true, nil
	}
	switch name {
	case "mir-opt-level":
		return optNumber(&m.MirOptLevel)
	case "mir-enable-passes":
		if !has {
			return bad("a comma-separated list of strings, with elements beginning with + or -")
		}
		var add []session.PassToggle
		for _, p := range strings.Split(val, ",") {
			if p == "" || (p[0] != '+' && p[0] != '-') {
				return bad("a comma-separated list of strings, with elements beginning with + or -")
			}
			add = append(add, session.PassToggle{Name: p[1:], On: p[0] == '+'})
		}
		m.MirEnablePasses = append(m.MirEnablePasses, add...)
		return true, nil
	case "inline-mir":
		return optBool(&m.InlineMir)
	case "inline-mir-threshold":
		return optNumber(&m.InlineMirThreshold)
	case "inline-mir-hint-threshold":
		return optNumber(&m.InlineMirHintThreshold)
	case "inline-mir-forwarder-threshold":
		return optNumber(&m.InlineMirForwarderThreshold)
	case "inline-mir-preserve-debug":
		return optBool(&m.InlineMirPreserveDebug)
	case "cross-crate-inline-threshold":
		switch {
		case !has:
			return bad("either a boolean (`yes`, `no`, `on`, `off`, etc), or a non-negative number")
		case val == "always" || val == "yes":
			m.CrossCrateInlineMode = session.CrossCrateInlineAlways
		case val == "never":
			m.CrossCrateInlineMode = session.CrossCrateInlineNever
		default:
			n, err := strconv.ParseUint(val, 10, 63)
			if err != nil {
				return bad("either a boolean (`yes`, `no`, `on`, `off`, etc), or a non-negative number")
			}
			m.CrossCrateInlineMode, m.CrossCrateInlineN = session.CrossCrateInlineSometimes, int(n)
		}
		return true, nil
	case "mir-move-elimination":
		return flag(&m.MirMoveElimination)
	case "mir-preserve-ub":
		return flag(&m.MirPreserveUb)
	case "mir-strip-debuginfo":
		switch val {
		case "none":
			m.MirStripDebuginfo = ""
		case "locals-in-tiny-functions", "all-locals":
			m.MirStripDebuginfo = val
		default:
			return bad("one of `none`, `locals-in-tiny-functions`, or `all-locals`")
		}
		return true, nil
	}
	return false, nil
}
