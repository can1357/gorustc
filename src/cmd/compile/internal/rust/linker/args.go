package linker

import (
	"debug/elf"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// outputMode is the kind of file produced.
type outputMode int

const (
	modePIE    outputMode = iota // ET_DYN executable
	modeExec                     // ET_EXEC executable (-no-pie)
	modeShared                   // shared object
)

// inputSpec is one input of the link line, in command-line order.
type inputSpec struct {
	path         string // file, or library name when lib
	lib          bool
	verbatim     bool // -l:file
	static       bool // -Bstatic in effect
	asNeeded     bool
	wholeArchive bool
}

// options is the interpreted command line.
type options struct {
	output        string
	mode          outputMode
	entry         string
	gcSections    bool
	exportDynamic bool
	exportSyms    []string // --export-dynamic-symbol patterns
	bsymbolic     bool
	soname        string
	rpaths        []string
	versionScript string
	zNow          bool
	zRelro        bool
	execStack     bool
	zDefs         bool
	zFlags1       elf.DynFlag1 // DT_FLAGS_1 bits requested with -z
	zOrigin       bool
	stripAll      bool
	undefined     []string
	searchDirs    []string
	inputs        []inputSpec
	dynLinker     string

	incremental    bool
	noDefaultLibs  bool
	noStartFiles   bool
	undefVersionOK bool
}

// parseArgs interprets a C-compiler-driver command line (as `cc` would
// receive it for linking) with GNU ld semantics for the `-Wl,` options.
// Anything it does not understand is an UnsupportedError: the caller then
// runs the external linker instead.
func parseArgs(args []string, dir string) (*options, error) {
	o := &options{mode: modePIE, entry: "_start", zRelro: true, dynLinker: "/lib64/ld-linux-x86-64.so.2", undefVersionOK: true}
	var userDirs []string
	asNeeded, static, whole := false, false, false
	type state struct{ asNeeded, static, whole bool }
	var stack []state
	pieSet := false
	abs := func(p string) string {
		if filepath.IsAbs(p) || dir == "" {
			return p
		}
		return filepath.Join(dir, p)
	}
	addLib := func(name string) {
		verbatim := strings.HasPrefix(name, ":")
		if verbatim {
			name = name[1:]
		}
		o.inputs = append(o.inputs, inputSpec{path: name, lib: true, verbatim: verbatim, static: static, asNeeded: asNeeded, wholeArchive: whole})
	}
	addFile := func(p string) {
		o.inputs = append(o.inputs, inputSpec{path: abs(p), static: static, asNeeded: asNeeded, wholeArchive: whole})
	}
	unsupported := func(a string) error {
		return &UnsupportedError{Input: "command line", Feature: "option " + a}
	}
	// linkerArg handles one option passed through -Wl, / -Xlinker; next
	// returns the following linker argument for options taking one.
	linkerArg := func(a string, next func() (string, bool)) error {
		value := func(prefix string) (string, bool) {
			if strings.HasPrefix(a, prefix+"=") {
				return a[len(prefix)+1:], true
			}
			if a == prefix {
				return next()
			}
			return "", false
		}
		switch a {
		case "--as-needed":
			asNeeded = true
			return nil
		case "--no-as-needed":
			asNeeded = false
			return nil
		case "-Bstatic", "-dn", "-non_shared", "-static":
			static = true
			return nil
		case "-Bdynamic", "-dy", "-call_shared":
			static = false
			return nil
		case "--whole-archive":
			whole = true
			return nil
		case "--no-whole-archive":
			whole = false
			return nil
		case "--push-state":
			stack = append(stack, state{asNeeded, static, whole})
			return nil
		case "--pop-state":
			if len(stack) == 0 {
				return unsupported("--pop-state without --push-state")
			}
			s := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			asNeeded, static, whole = s.asNeeded, s.static, s.whole
			return nil
		case "--start-group", "--end-group", "-(", "-)":
			return nil // every archive is searched until no member is added
		case "--gc-sections":
			o.gcSections = true
			return nil
		case "--no-gc-sections":
			o.gcSections = false
			return nil
		case "--eh-frame-hdr", "-O0", "-O1", "-O2", "-O3", "--no-add-needed", "--no-copy-dt-needed-entries",
			"--enable-new-dtags", "--sort-common", "--fatal-warnings", "--no-fatal-warnings", "--color-diagnostics",
			"--no-relax", "--relax", "--allow-shlib-undefined", "--no-allow-shlib-undefined", "--warn-common",
			"--no-undefined-version-is-error", "-nostdlib", "--build-id", "--discard-locals", "-X", "-x", "--discard-all":
			return nil
		case "--no-undefined-version":
			o.undefVersionOK = false
			return nil
		case "--undefined-version":
			o.undefVersionOK = true
			return nil
		case "--strip-debug", "-S":
			return nil // input debug information is never copied
		case "--strip-all", "-s":
			o.stripAll = true
			return nil
		case "--export-dynamic", "-E":
			o.exportDynamic = true
			return nil
		case "-Bsymbolic":
			o.bsymbolic = true
			return nil
		case "--no-undefined":
			o.zDefs = true
			return nil
		case "-pie", "--pie":
			o.mode, pieSet = modePIE, true
			return nil
		case "-no-pie", "--no-pie":
			o.mode, pieSet = modeExec, true
			return nil
		case "-shared", "--shared", "-Bshareable":
			o.mode = modeShared
			return nil
		case "--disable-new-dtags":
			return unsupported(a)
		}
		if strings.HasPrefix(a, "--build-id=") || strings.HasPrefix(a, "--hash-style=") || strings.HasPrefix(a, "--icf=") ||
			strings.HasPrefix(a, "--compress-debug-sections=") || strings.HasPrefix(a, "--threads") ||
			strings.HasPrefix(a, "-plugin") || strings.HasPrefix(a, "--plugin") {
			return nil
		}
		if v, ok := value("-z"); ok {
			return o.zOption(v)
		}
		if strings.HasPrefix(a, "-z") && len(a) > 2 {
			return o.zOption(a[2:])
		}
		if v, ok := value("--export-dynamic-symbol"); ok {
			o.exportSyms = append(o.exportSyms, v)
			return nil
		}
		if v, ok := value("--version-script"); ok {
			o.versionScript = abs(v)
			return nil
		}
		for _, p := range []string{"-rpath", "--rpath", "-R"} {
			if v, ok := value(p); ok {
				o.rpaths = append(o.rpaths, v)
				return nil
			}
		}
		for _, p := range []string{"-soname", "--soname", "-h"} {
			if v, ok := value(p); ok {
				o.soname = v
				return nil
			}
		}
		for _, p := range []string{"--undefined", "-u", "--require-defined"} {
			if v, ok := value(p); ok {
				o.undefined = append(o.undefined, v)
				return nil
			}
		}
		for _, p := range []string{"--entry", "-e"} {
			if v, ok := value(p); ok {
				o.entry = v
				return nil
			}
		}
		for _, p := range []string{"-dynamic-linker", "--dynamic-linker", "-I"} {
			if v, ok := value(p); ok {
				o.dynLinker = v
				return nil
			}
		}
		for _, p := range []string{"-m", "-Map", "--Map", "-plugin-opt"} {
			if _, ok := value(p); ok {
				return nil
			}
		}
		if v, ok := value("-L"); ok {
			userDirs = append(userDirs, abs(v))
			return nil
		}
		if strings.HasPrefix(a, "-L") {
			userDirs = append(userDirs, abs(a[2:]))
			return nil
		}
		if v, ok := value("-l"); ok {
			addLib(v)
			return nil
		}
		if strings.HasPrefix(a, "-l") {
			addLib(a[2:])
			return nil
		}
		if strings.HasPrefix(a, "--trace") || a == "-t" || a == "--verbose" {
			return nil
		}
		if !strings.HasPrefix(a, "-") {
			addFile(a)
			return nil
		}
		return unsupported("-Wl," + a)
	}
	for i := 0; i < len(args); i++ {
		a := args[i]
		next := func() (string, bool) {
			if i+1 < len(args) {
				i++
				return args[i], true
			}
			return "", false
		}
		switch {
		case a == "-o":
			v, ok := next()
			if !ok {
				return nil, unsupported("-o without file")
			}
			o.output = abs(v)
		case strings.HasPrefix(a, "-o"):
			o.output = abs(a[2:])
		case strings.HasPrefix(a, "-Wl,"):
			parts := strings.Split(a[4:], ",")
			for j := 0; j < len(parts); j++ {
				p := parts[j]
				nextPart := func() (string, bool) {
					if j+1 < len(parts) {
						j++
						return parts[j], true
					}
					return "", false
				}
				if err := linkerArg(p, nextPart); err != nil {
					return nil, err
				}
			}
		case a == "-Xlinker":
			v, ok := next()
			if !ok {
				return nil, unsupported(a)
			}
			nextX := func() (string, bool) {
				if i+2 < len(args) && args[i+1] == "-Xlinker" {
					i += 2
					return args[i], true
				}
				return "", false
			}
			if err := linkerArg(v, nextX); err != nil {
				return nil, err
			}
		case a == "-l" || a == "-L" || a == "-u" || a == "-e":
			v, ok := next()
			if !ok {
				return nil, unsupported(a)
			}
			if err := linkerArg(a+v, func() (string, bool) { return "", false }); err != nil {
				return nil, err
			}
		case strings.HasPrefix(a, "-l"), strings.HasPrefix(a, "-L"), strings.HasPrefix(a, "-u"):
			if err := linkerArg(a, func() (string, bool) { return "", false }); err != nil {
				return nil, err
			}
		case a == "-pie", a == "-no-pie", a == "-shared", a == "-rdynamic", a == "-s":
			if a == "-rdynamic" {
				a = "--export-dynamic"
			}
			if err := linkerArg(a, nil); err != nil {
				return nil, err
			}
		case a == "-nodefaultlibs":
			o.noDefaultLibs = true
		case a == "-nostartfiles":
			o.noStartFiles = true
		case a == "-nostdlib":
			o.noDefaultLibs, o.noStartFiles = true, true
		case a == "-pthread":
		case a == "-m64", a == "-g", strings.HasPrefix(a, "-g"), strings.HasPrefix(a, "-fuse-ld="),
			strings.HasPrefix(a, "--ld-path="), a == "-fPIC", a == "-fpic", a == "-fPIE", a == "-fpie",
			a == "-fno-pie", a == "-fno-PIE", a == "-fno-pic", a == "-fno-PIC",
			strings.HasPrefix(a, "-O"), strings.HasPrefix(a, "-W") && !strings.HasPrefix(a, "-Wl,"),
			a == "-pipe", strings.HasPrefix(a, "-march="), strings.HasPrefix(a, "-mtune="),
			a == "--target=x86_64-unknown-linux-gnu", a == "-target" && i+1 < len(args) && args[i+1] == "x86_64-unknown-linux-gnu":
			if a == "-target" {
				i++
			}
		case strings.HasPrefix(a, "-"):
			return nil, unsupported(a)
		default:
			addFile(a)
		}
	}
	_ = pieSet
	if o.output == "" {
		o.output = abs("a.out")
	}
	tc, err := toolchainDirs()
	if err != nil {
		return nil, err
	}
	o.searchDirs = append(userDirs, tc.libDirs...)
	// The C compiler driver's start files and default libraries.
	var pre, post []inputSpec
	if !o.noStartFiles {
		crt := func(dir, name string) inputSpec { return inputSpec{path: filepath.Join(dir, name)} }
		switch o.mode {
		case modePIE:
			pre = append(pre, crt(tc.crtDir, "Scrt1.o"), crt(tc.crtDir, "crti.o"), crt(tc.gccDir, "crtbeginS.o"))
			post = append(post, crt(tc.gccDir, "crtendS.o"), crt(tc.crtDir, "crtn.o"))
		case modeExec:
			pre = append(pre, crt(tc.crtDir, "crt1.o"), crt(tc.crtDir, "crti.o"), crt(tc.gccDir, "crtbegin.o"))
			post = append(post, crt(tc.gccDir, "crtend.o"), crt(tc.crtDir, "crtn.o"))
		case modeShared:
			pre = append(pre, crt(tc.crtDir, "crti.o"), crt(tc.gccDir, "crtbeginS.o"))
			post = append(post, crt(tc.gccDir, "crtendS.o"), crt(tc.crtDir, "crtn.o"))
		}
	}
	if !o.noDefaultLibs {
		lib := func(name string, asNeeded bool) inputSpec {
			return inputSpec{path: name, lib: true, asNeeded: asNeeded}
		}
		def := []inputSpec{lib("gcc", false), lib("gcc_s", true), lib("c", false), lib("gcc", false), lib("gcc_s", true)}
		post = append(def, post...)
	}
	o.inputs = append(append(pre, o.inputs...), post...)
	return o, nil
}

func (o *options) zOption(v string) error {
	switch v {
	case "now":
		o.zNow = true
	case "lazy":
		o.zNow = false
	case "relro":
		o.zRelro = true
	case "norelro":
		o.zRelro = false
	case "noexecstack":
		o.execStack = false
	case "execstack":
		o.execStack = true
	case "defs":
		o.zDefs = true
	case "undefs":
		o.zDefs = false
	case "nodelete":
		o.zFlags1 |= elf.DF_1_NODELETE
	case "nodlopen":
		o.zFlags1 |= elf.DF_1_NOOPEN
	case "initfirst":
		o.zFlags1 |= elf.DF_1_INITFIRST
	case "interpose":
		o.zFlags1 |= elf.DF_1_INTERPOSE
	case "global":
		o.zFlags1 |= elf.DF_1_GLOBAL
	case "origin":
		o.zFlags1 |= elf.DF_1_ORIGIN
		o.zOrigin = true
	case "text", "notext", "separate-code", "noseparate-code", "start-stop-gc", "nostart-stop-gc",
		"ibt", "shstk", "ibtplt", "pack-relative-relocs", "nopack-relative-relocs", "combreloc", "nocombreloc":
	default:
		if strings.HasPrefix(v, "max-page-size=") || strings.HasPrefix(v, "common-page-size=") ||
			strings.HasPrefix(v, "stack-size=") {
			return nil
		}
		return &UnsupportedError{Input: "command line", Feature: "option -z " + v}
	}
	return nil
}

// toolchain holds the C toolchain directories the driver would use.
type toolchain struct {
	gccDir  string // crtbeginS.o, libgcc.a
	crtDir  string // Scrt1.o, crti.o
	libDirs []string
}

var (
	toolchainOnce sync.Once
	toolchainVal  *toolchain
	toolchainErr  error
)

// toolchainDirs locates the GCC runtime directory (crtbegin*.o, libgcc)
// and the C library's start files, as `cc` would.
func toolchainDirs() (*toolchain, error) {
	toolchainOnce.Do(func() { toolchainVal, toolchainErr = findToolchain() })
	return toolchainVal, toolchainErr
}

func findToolchain() (*toolchain, error) {
	tc := &toolchain{}
	type cand struct {
		dir string
		ver []int
	}
	var best *cand
	for _, root := range []string{"/usr/lib/gcc", "/usr/lib64/gcc"} {
		triples, _ := os.ReadDir(root)
		for _, t := range triples {
			if !strings.HasPrefix(t.Name(), "x86_64-") {
				continue
			}
			vers, _ := os.ReadDir(filepath.Join(root, t.Name()))
			for _, v := range vers {
				d := filepath.Join(root, t.Name(), v.Name())
				if _, err := os.Stat(filepath.Join(d, "crtbeginS.o")); err != nil {
					continue
				}
				c := &cand{dir: d}
				for _, p := range strings.Split(v.Name(), ".") {
					n, _ := strconv.Atoi(p)
					c.ver = append(c.ver, n)
				}
				if best == nil || lessVer(best.ver, c.ver) {
					best = c
				}
			}
		}
	}
	if best == nil {
		return nil, &UnsupportedError{Input: "toolchain", Feature: "no GCC runtime directory with crtbeginS.o"}
	}
	tc.gccDir = best.dir
	for _, d := range []string{"/usr/lib64", "/usr/lib/x86_64-linux-gnu", "/lib64", "/usr/lib"} {
		if _, err := os.Stat(filepath.Join(d, "Scrt1.o")); err == nil {
			tc.crtDir = d
			break
		}
	}
	if tc.crtDir == "" {
		return nil, &UnsupportedError{Input: "toolchain", Feature: "no C library start files (Scrt1.o)"}
	}
	tc.libDirs = []string{tc.gccDir}
	for _, d := range []string{tc.crtDir, "/lib/x86_64-linux-gnu", "/usr/lib/x86_64-linux-gnu", "/lib64", "/usr/lib64", "/lib", "/usr/lib"} {
		if st, err := os.Stat(d); err == nil && st.IsDir() && !containsDir(tc.libDirs, d) {
			tc.libDirs = append(tc.libDirs, d)
		}
	}
	return tc, nil
}

func containsDir(ds []string, d string) bool {
	for _, x := range ds {
		if x == d {
			return true
		}
	}
	return false
}

func lessVer(a, b []int) bool {
	for i := 0; i < len(a) && i < len(b); i++ {
		if a[i] != b[i] {
			return a[i] < b[i]
		}
	}
	return len(a) < len(b)
}

// findLib searches the library directories for -l name.
func findLib(dirs []string, name string, verbatim, static bool) (string, bool) {
	for _, d := range dirs {
		if verbatim {
			p := filepath.Join(d, name)
			if fileExists(p) {
				return p, true
			}
			continue
		}
		if !static {
			if p := filepath.Join(d, "lib"+name+".so"); fileExists(p) {
				return p, true
			}
		}
		if p := filepath.Join(d, "lib"+name+".a"); fileExists(p) {
			return p, true
		}
	}
	return "", false
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

// versionScript is the export control of a shared object: the anonymous
// version node `{ global: ...; local: ...; }`.
type versionScript struct {
	global     map[string]bool
	globalWild []string
	localAll   bool
	local      map[string]bool
	localWild  []string
}

func (v *versionScript) exported(name string) bool {
	if v.global[name] {
		return true
	}
	for _, p := range v.globalWild {
		if ok, _ := filepath.Match(p, name); ok {
			return true
		}
	}
	if v.local[name] {
		return false
	}
	for _, p := range v.localWild {
		if ok, _ := filepath.Match(p, name); ok {
			return false
		}
	}
	return !v.localAll
}

// parseVersionScript parses an anonymous version script.
func parseVersionScript(path string, data []byte) (*versionScript, error) {
	toks, err := scriptTokens(string(data))
	if err != nil {
		return nil, err
	}
	unsup := func(what string) error {
		return &UnsupportedError{Input: path, Feature: "version script " + what}
	}
	v := &versionScript{global: map[string]bool{}, local: map[string]bool{}}
	// scriptTokens splits on ( ) , ; only; braces and colons stay glued.
	var flat []string
	for _, t := range toks {
		for t != "" {
			i := strings.IndexAny(t, "{}:")
			if i < 0 {
				flat = append(flat, t)
				break
			}
			if i > 0 {
				flat = append(flat, t[:i])
			}
			flat = append(flat, t[i:i+1])
			t = t[i+1:]
		}
	}
	i := 0
	if i < len(flat) && flat[i] != "{" {
		return nil, unsup("with named version nodes")
	}
	i++
	scope := "global"
	for ; i < len(flat) && flat[i] != "}"; i++ {
		t := flat[i]
		switch {
		case t == ";":
		case (t == "global" || t == "local") && i+1 < len(flat) && flat[i+1] == ":":
			scope = t
			i++
		case t == "extern":
			return nil, unsup("extern blocks")
		default:
			wild := strings.ContainsAny(t, "*?[")
			switch {
			case scope == "local" && t == "*":
				v.localAll = true
			case scope == "local" && wild:
				v.localWild = append(v.localWild, t)
			case scope == "local":
				v.local[t] = true
			case wild:
				v.globalWild = append(v.globalWild, t)
			default:
				v.global[t] = true
			}
		}
	}
	return v, nil
}

// sortedKeys returns the keys of m in order.
func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
