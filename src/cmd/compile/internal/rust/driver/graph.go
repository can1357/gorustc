package driver

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/metadata"
	"cmd/compile/internal/rust/session"
)

// graphLoader builds the whole-program crate graph of a final compile from
// the root invocation, the manifests its `--extern` flags name (and,
// transitively, the manifests those name) and the sysroot crates.
type graphLoader struct {
	sysroot []*session.Crate
	// sysrootByName indexes sysroot crates for implicit externs and for
	// `--extern name` without a path.
	sysrootByName map[string]*session.Crate
	libDir        string
	threadLocal   bool
	backtrace     bool
	// cfgStamp is the target cfg stamp every manifest must carry.
	cfgStamp uint64

	// byPath memoizes artifacts by absolute path; byIdentity unifies the
	// .rlib and .rmeta of one crate (and any copies) by name and stable id.
	byPath     map[string]*loadedCrate
	byIdentity map[string]*loadedCrate
	// order is the post-order of the dependency DFS: dependencies first.
	order []*loadedCrate
	// rootSearch are the root invocation's search paths, where the
	// dependencies of metadata crates (whose headers carry no paths) are
	// looked up.
	rootSearch []SearchPath
	// indexed memoizes, per crate name, the metadata files found in the
	// dependency search paths (see lookupDep).
	indexed map[string][]*loadedCrate
}

type loadedCrate struct {
	crate *session.Crate
	// header is set for crates loaded from metadata; their dependencies
	// are resolved by finishMetadata once every --extern is loaded.
	header *metadata.Header
	deps   []loadedDep
	// state: 0 new, 1 on the DFS stack, 2 done.
	state int
}

type loadedDep struct {
	name      string
	target    *loadedCrate
	noPrelude bool
	private   bool
}

// procMacroNameFromFile splits a proc-macro file name `lib<name>-<hash>.so`.
func procMacroNameFromFile(path string) (name, hash string) {
	b := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(path), "lib"), ".so")
	if i := strings.LastIndexByte(b, '-'); i > 0 {
		return b[:i], b[i+1:]
	}
	return b, ""
}

var elfMagic = []byte{0x7f, 'E', 'L', 'F'}

// loadArtifact loads the crate stored at path: a gorustc manifest, or a
// host proc-macro shared object compiled by the real rustc.
func (g *graphLoader) loadArtifact(path string, searchPaths []SearchPath) (*loadedCrate, error) {
	if lc := g.byPath[path]; lc != nil {
		return lc, nil
	}
	data, err := metadata.Map(path)
	if err != nil {
		return nil, fmt.Errorf("extern location for crate does not exist: %s", path)
	}
	var lc *loadedCrate
	switch {
	case isMetadata(data):
		lc, err = g.fromMetadata(path, data)
		if err != nil {
			return nil, err
		}
	case IsManifest(data):
		m, err := DecodeManifest(data)
		if err != nil {
			return nil, fmt.Errorf("%s: %v", path, err)
		}
		lc, err = g.fromManifest(path, m)
		if err != nil {
			return nil, err
		}
	case bytes.HasPrefix(data, elfMagic):
		lc, err = g.fromProcMacroDylib(path)
		if err != nil {
			return nil, err
		}
	default:
		return nil, fmt.Errorf("%s is neither gorustc metadata, a gorustc manifest nor a proc-macro shared object (was it compiled by the real rustc for the target?)", path)
	}
	g.byPath[path] = lc
	return lc, nil
}

func (g *graphLoader) fromManifest(path string, m *Manifest) (*loadedCrate, error) {
	key := m.Name + "#" + strconv.FormatUint(m.StableID, 16)
	if lc := g.byIdentity[key]; lc != nil {
		if lc.crate.RootFile != m.RootFile {
			return nil, fmt.Errorf("two different crates named `%s` share the same -C metadata: %s and %s", m.Name, lc.crate.RootFile, m.RootFile)
		}
		return lc, nil
	}
	if g.libDir != "" && strings.HasPrefix(m.RootFile, g.libDir+string(filepath.Separator)) {
		return nil, fmt.Errorf("%s: crate `%s` is a standard library crate built through cargo (-Zbuild-std); gorustc injects the sysroot crates itself and does not support -Zbuild-std", path, m.Name)
	}
	if m.TargetCfgStamp != g.cfgStamp {
		return nil, fmt.Errorf("%s: stale manifest: crate `%s` was compiled for a different configuration than this compile uses (now target_thread_local=%v, std backtrace=%v; another -Z gorustc-target-thread-local / GORUSTC_TARGET_THREAD_LOCAL or -Z gorustc-std-backtrace / GORUSTC_STD_BACKTRACE setting, or an older gorustc); clean the target dir (cargo clean) and rebuild", path, m.Name, g.threadLocal, g.backtrace)
	}
	isProcMacro := false
	for _, t := range m.Types {
		if t == session.CrateProcMacro {
			isProcMacro = true
		}
	}
	atoms := targetCfg(cfgOptions{
		debugAssertions: m.DebugAssertions,
		overflowChecks:  m.OverflowChecks,
		ubChecks:        m.UBChecks,
		contractChecks:  m.ContractChecks,
		panic:           m.Panic,
		procMacro:       isProcMacro,
		threadLocal:     g.threadLocal,
	})
	atoms = append(atoms, m.Cfgs...)
	env := make(map[string]string, len(m.Env))
	for _, kv := range m.Env {
		k, v, _ := strings.Cut(kv, "=")
		env[k] = v
	}
	c := &session.Crate{
		Name:            m.Name,
		RootFile:        m.RootFile,
		RootFileName:    m.RootFileName,
		Edition:         m.Edition,
		Cfg:             session.NewCfgSet(atoms...),
		Env:             env,
		WorkDir:         m.WorkDir,
		Types:           m.Types,
		StableID:        m.StableID,
		OptLevel:        m.OptLevel,
		OptSize:         m.OptSize,
		DebugAssertions: m.DebugAssertions,
		OverflowChecks:  m.OverflowChecks,
		UbChecks:        m.UBChecks,
		ContractChecks:  m.ContractChecks,
		Artifact:        path,
		NativeLibs:      m.NativeLibs,
		RemapPathPrefix: m.Remap,
		RemapPathScope:  m.RemapScope,
	}
	for _, sp := range m.SearchPaths {
		if sp.Kind == PathNative || sp.Kind == PathAll || sp.Kind == PathFramework {
			c.LinkSearch = append(c.LinkSearch, sp.Dir)
		}
	}
	lc := &loadedCrate{crate: c}
	g.byIdentity[key] = lc
	lc.state = 1
	for _, x := range m.Externs {
		t, err := g.resolveExtern(x.Name, x.Path, m.SearchPaths)
		if err != nil {
			return nil, fmt.Errorf("crate `%s` (%s): %v", m.Name, path, err)
		}
		if t.state == 1 {
			return nil, fmt.Errorf("cycle in the crate graph through `%s` and `%s`", m.Name, t.crate.Name)
		}
		if err := g.finishMetadata(t); err != nil {
			return nil, err
		}
		lc.deps = append(lc.deps, loadedDep{name: x.Name, target: t, noPrelude: x.NoPrelude, private: x.Private})
	}
	lc.state = 2
	g.order = append(g.order, lc)
	return lc, nil
}

// fromProcMacroDylib describes a proc-macro crate compiled by the real
// rustc for the host. Its name and stable id come from the sidecar manifest
// written when gorustc delegated its compile, or else from the file name.
func (g *graphLoader) fromProcMacroDylib(path string) (*loadedCrate, error) {
	name, hash := procMacroNameFromFile(path)
	c := &session.Crate{
		Name:           name,
		Types:          []session.CrateType{session.CrateProcMacro},
		ProcMacroDylib: path,
		Artifact:       path,
		Cfg:            session.NewCfgSet(),
		Env:            map[string]string{},
		StableID:       stableCrateID(name, false, []string{hash}),
	}
	if m, err := ReadManifest(procMacroSidecarPath(path)); err == nil {
		c.Name = m.Name
		c.RootFile = m.RootFile
		c.RootFileName = m.RootFileName
		c.Edition = m.Edition
		c.WorkDir = m.WorkDir
		c.StableID = m.StableID
		atoms := targetCfg(cfgOptions{debugAssertions: m.DebugAssertions, overflowChecks: m.OverflowChecks,
			ubChecks: m.UBChecks, panic: m.Panic, procMacro: true, threadLocal: g.threadLocal})
		c.Cfg = session.NewCfgSet(append(atoms, m.Cfgs...)...)
		for _, kv := range m.Env {
			k, v, _ := strings.Cut(kv, "=")
			c.Env[k] = v
		}
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	key := c.Name + "#" + strconv.FormatUint(c.StableID, 16)
	if lc := g.byIdentity[key]; lc != nil {
		return lc, nil
	}
	lc := &loadedCrate{crate: c, state: 2}
	g.byIdentity[key] = lc
	g.order = append(g.order, lc)
	return lc, nil
}

// resolveExtern finds the crate an extern names: the given path (falling
// back to a file of the same name in the dependency search paths when the
// path no longer exists), or, without a path, a `lib<name>*.{rlib,rmeta,so}`
// in the search paths and then the sysroot, as rustc's crate locator does.
func (g *graphLoader) resolveExtern(name, path string, searchPaths []SearchPath) (*loadedCrate, error) {
	if path != "" {
		if _, err := os.Stat(path); err != nil {
			base := filepath.Base(path)
			for _, sp := range searchPaths {
				if sp.Kind == PathDependency || sp.Kind == PathCrate || sp.Kind == PathAll {
					if _, err := os.Stat(filepath.Join(sp.Dir, base)); err == nil {
						path = filepath.Join(sp.Dir, base)
						break
					}
				}
			}
		}
		return g.loadArtifact(path, searchPaths)
	}
	var found []string
	for _, sp := range searchPaths {
		if sp.Kind != PathDependency && sp.Kind != PathCrate && sp.Kind != PathAll {
			continue
		}
		ents, err := os.ReadDir(sp.Dir)
		if err != nil {
			continue
		}
		for _, e := range ents {
			n := e.Name()
			stem, ok := strings.CutPrefix(n, "lib"+name)
			if !ok {
				continue
			}
			for _, ext := range []string{".rlib", ".rmeta", ".so"} {
				if s, ok := strings.CutSuffix(stem, ext); ok && (s == "" || s[0] == '-') {
					found = append(found, filepath.Join(sp.Dir, n))
				}
			}
		}
	}
	// Identify candidates without loading them, so that crates of the
	// same name that are not chosen do not enter the graph.
	var cands []string
	seen := map[string]bool{}
	for _, f := range found {
		n, key, err := artifactIdentity(f)
		if err != nil {
			return nil, err
		}
		if n != name || seen[key] {
			continue
		}
		seen[key] = true
		cands = append(cands, f)
	}
	switch len(cands) {
	case 1:
		return g.loadArtifact(cands[0], searchPaths)
	case 0:
		if sc := g.sysrootByName[name]; sc != nil {
			return &loadedCrate{crate: sc, state: 2}, nil
		}
		return nil, fmt.Errorf("can't find crate for `%s`", name)
	}
	return nil, fmt.Errorf("multiple candidates for crate `%s` found in the search paths: %s", name, strings.Join(cands, ", "))
}

// artifactIdentity returns the crate name and identity key (name and
// stable id) of a manifest or proc-macro shared object without loading its
// dependencies.
func artifactIdentity(path string) (name, key string, err error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", "", err
	}
	if IsManifest(data) {
		m, err := DecodeManifest(data)
		if err != nil {
			return "", "", fmt.Errorf("%s: %v", path, err)
		}
		return m.Name, m.Name + "#" + strconv.FormatUint(m.StableID, 16), nil
	}
	if bytes.HasPrefix(data, elfMagic) {
		if m, err := ReadManifest(procMacroSidecarPath(path)); err == nil {
			return m.Name, m.Name + "#" + strconv.FormatUint(m.StableID, 16), nil
		}
		n, hash := procMacroNameFromFile(path)
		return n, n + "#" + strconv.FormatUint(stableCrateID(n, false, []string{hash}), 16), nil
	}
	return "", "", fmt.Errorf("%s is neither a gorustc manifest nor a proc-macro shared object", path)
}

// LoadGraph builds the session graph for the final artifact described by
// root (which must have Name, RootFile, Edition, Cfg, Env, WorkDir, Types
// and option fields set) and the root invocation's externs and search
// paths.
//
// CrateNums: the sysroot crates first in table order, then the other crates
// in dependency post-order, the root last, so Graph.Crates is
// topologically sorted. Every non-sysroot crate gets implicit externs for
// core, std, alloc, proc_macro and test unless it names them itself.
func LoadGraph(root *session.Crate, externs []ExternFlag, searchPaths []SearchPath, so sysrootOptions) (*session.Graph, error) {
	g := &graphLoader{
		sysrootByName: map[string]*session.Crate{},
		byPath:        map[string]*loadedCrate{},
		byIdentity:    map[string]*loadedCrate{},
		libDir:        so.libDir,
		rootSearch:    searchPaths,
		indexed:       map[string][]*loadedCrate{},
		threadLocal:   so.threadLocal,
		backtrace:     so.backtrace,
		cfgStamp:      targetCfgStamp(so.threadLocal, so.backtrace),
	}
	g.sysroot = buildSysroot(so)
	for _, c := range g.sysroot {
		g.sysrootByName[c.Name] = c
	}
	rootLC := &loadedCrate{crate: root, state: 1}
	// rustc merges repeated --extern flags of one name (e.g. the .rlib and
	// the .rmeta of the same crate); every path must denote the same crate.
	type mergedExtern struct {
		ExternFlag
		target *loadedCrate
	}
	var merged []*mergedExtern
	byName := map[string]*mergedExtern{}
	for _, e := range externs {
		t, err := g.resolveExtern(e.Name, e.Path, searchPaths)
		if err != nil {
			return nil, err
		}
		if me := byName[e.Name]; me != nil {
			if me.target.crate != t.crate {
				return nil, fmt.Errorf("--extern %s names two different crates: %s and %s", e.Name, me.target.crate.Artifact, t.crate.Artifact)
			}
			// rustc ORs the flags of repeated entries; add_prelude is set
			// by any entry without noprelude.
			me.NoPrelude = me.NoPrelude && e.NoPrelude
			me.Private = me.Private || e.Private
			continue
		}
		me := &mergedExtern{ExternFlag: e, target: t}
		byName[e.Name] = me
		merged = append(merged, me)
	}
	// Every --extern is loaded before the dependencies of metadata crates
	// are resolved: cargo names all direct dependencies, so most
	// transitive ones are found among them without scanning directories.
	for _, me := range merged {
		if err := g.finishMetadata(me.target); err != nil {
			return nil, err
		}
	}
	for _, me := range merged {
		rootLC.deps = append(rootLC.deps, loadedDep{name: me.Name, target: me.target, noPrelude: me.NoPrelude, private: me.Private})
	}
	rootLC.state = 2
	g.order = append(g.order, rootLC)

	crates := append([]*session.Crate(nil), g.sysroot...)
	for _, lc := range g.order {
		if lc.crate.IsSysroot {
			continue
		}
		lc.crate.Num = base.CrateNum(len(crates))
		crates = append(crates, lc.crate)
	}
	for _, lc := range g.order {
		c := lc.crate
		if c.IsSysroot {
			continue
		}
		named := map[string]bool{}
		for _, d := range lc.deps {
			c.Externs = append(c.Externs, session.Extern{Name: d.name, Crate: d.target.crate.Num, NoPrelude: d.noPrelude, Private: d.private})
			named[d.name] = true
		}
		if c.ProcMacroDylib != "" {
			// A host proc macro is executed, not compiled: it has no
			// dependencies in the target graph.
			continue
		}
		// Every sysroot crate is reachable through `extern crate` without
		// `--extern`, as rustc finds any rlib of its sysroot (core and std
		// for the injected preludes, alloc/proc_macro/test, and the
		// rustc_private ones such as libc).
		for _, sc := range g.sysroot {
			if !named[sc.Name] {
				c.Externs = append(c.Externs, session.Extern{Name: sc.Name, Crate: sc.Num, NoPrelude: true, Implicit: true})
			}
		}
	}
	for _, c := range crates {
		c.TargetCfgStamp = g.cfgStamp
	}
	for i, c := range crates {
		if int(c.Num) != i {
			base.Bugf("crate %s numbered %d at index %d", c.Name, c.Num, i)
		}
		for _, x := range c.Externs {
			if int(x.Crate) >= i {
				base.Bugf("crate graph not topologically sorted: %s (%d) depends on %s (%d)", c.Name, i, crates[x.Crate].Name, x.Crate)
			}
		}
	}
	return &session.Graph{Crates: crates, Root: root.Num}, nil
}
