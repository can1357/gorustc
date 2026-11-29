package driver

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/linker"
	"cmd/compile/internal/rust/session"
)

// SysrootBuild is one build of the sysroot image (perf-design §3.3): the
// metadata of every sysroot crate plus libstd-<key>.so, the code of the
// crates in ImageCrates. The builder writes exactly the files named here
// into Dir; the driver fsyncs and publishes the directory.
type SysrootBuild struct {
	// Sess is a session whose graph holds the sysroot crates, compiled
	// with panic=unwind, under a synthetic root crate that loads all of
	// them (it gets no metadata and no code). Sess.Opts.TempDir is a
	// scratch directory for objects, removed after the build.
	Sess *session.Session
	// Dir is the private directory the image is built in.
	Dir string
	// ImageCrates are the crates whose code goes into Image: every
	// sysroot crate but the panic runtimes, which each artifact links
	// itself (the strategy is chosen per artifact).
	ImageCrates []base.CrateNum
	// Image is the path of the shared object to write; Exports the path
	// of its export list (write it with WriteImageExports); Excluded the
	// path of the list of items left out of the image (written when any
	// was).
	Image, Exports, Excluded string
	// Strict (GORUSTC_SYSROOT_STRICT=1) makes exclusions caused by
	// internal compiler errors fatal; exclusions of unsupported items
	// stay allowed.
	Strict bool
	// ForceExclude (GORUSTC_IMAGE_EXCLUDE, a test hook) excludes every
	// item whose symbol contains it, as if it had failed to compile.
	ForceExclude string
	// Verbose asks for the exclusion summary even when no exclusion is
	// due to an internal error (stats or time-passes requested).
	Verbose bool
}

// MetadataFile is the path the metadata of sysroot crate name goes to.
func (b *SysrootBuild) MetadataFile(name string) string { return sysrootMetadataFile(b.Dir, name) }

// SysrootBuilder builds the sysroot image. It runs at most once per
// sysroot cache key on the machine: the driver holds the key's lock while
// it runs and publishes the result atomically.
type SysrootBuilder func(b *SysrootBuild) error

var sysrootBuilder SysrootBuilder

// RegisterSysrootBuilder installs the function that builds the sysroot
// image. Until one is registered, final compiles compile the sysroot
// crates from source in-process. Call once at startup, before [Main].
func RegisterSysrootBuilder(b SysrootBuilder) {
	if sysrootBuilder != nil {
		panic("driver: sysroot builder registered twice")
	}
	sysrootBuilder = b
}

// sysrootMetadataFile is the metadata file of crate name in a published
// sysroot cache directory.
func sysrootMetadataFile(dir, name string) string {
	return filepath.Join(dir, "lib"+name+".rmeta")
}

// sysrootImageFiles are the file names of the image of key: the shared
// object and its export list.
func sysrootImageFiles(key string) (image, exports string) {
	return "libstd-" + key + ".so", "libstd-" + key + ".exports"
}

// sysrootKeyInputs are the inputs of the sysroot cache key: everything the
// sysroot crates' metadata depends on.
type sysrootKeyInputs struct {
	buildID [32]byte
	libDir  string
	// cfgStamp covers the target cfg set, std's backtrace feature and the
	// configuration epoch (targetCfgStamp).
	cfgStamp uint64
	// optimized is the opt-level class: compiler_builtins' build script
	// sets cfg(optimizations_enabled) at opt-level ≥ 2.
	optimized bool
	// forceExclude is the GORUSTC_IMAGE_EXCLUDE test hook: an image built
	// with forced exclusions is a different image.
	forceExclude string
}

// sysrootKey hashes the cache key inputs together with the toolchain
// identity and a fingerprint of the library sources.
//
// The fingerprint must not cost time proportional to the sysroot on every
// compile (design §8.0.1, P5). rustup installs rust-src as a unit and
// records it in lib/rustlib/manifest-rust-src, so the stat of that one file
// (inode, size, mtime) identifies the installed sources. Sysroots without
// it (custom layouts) fall back to stating every file under library/.
// Hand edits of an installed rust-src are not detected:
// GORUSTC_SYSROOT_CACHE=off compiles the sysroot from source instead.
func sysrootKey(in sysrootKeyInputs) (string, error) {
	h := sha256.New()
	h.Write(in.buildID[:])
	fmt.Fprintf(h, "toolchain %s %s %s\ncfg %x\noptimized %v\nlib %s\nexclude %q\n", toolchainName, rustcCommit, rustcDate, in.cfgStamp, in.optimized, in.libDir, in.forceExclude)
	manifest := filepath.Join(in.libDir, "..", "..", "..", "manifest-rust-src")
	if st, err := os.Stat(manifest); err == nil {
		ino := uint64(0)
		if sys, ok := st.Sys().(*syscall.Stat_t); ok {
			ino = sys.Ino
		}
		fmt.Fprintf(h, "rust-src manifest %d %d %d\n", ino, st.Size(), st.ModTime().UnixNano())
		return hex.EncodeToString(h.Sum(nil)[:16]), nil
	}
	var files []string
	err := filepath.WalkDir(in.libDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			files = append(files, p)
		}
		return nil
	})
	if err != nil {
		return "", fmt.Errorf("fingerprinting the standard library sources: %v", err)
	}
	sort.Strings(files)
	var buf [16]byte
	for _, f := range files {
		st, err := os.Lstat(f)
		if err != nil {
			return "", fmt.Errorf("fingerprinting the standard library sources: %v", err)
		}
		h.Write([]byte(f))
		binary.LittleEndian.PutUint64(buf[:8], uint64(st.Size()))
		binary.LittleEndian.PutUint64(buf[8:], uint64(st.ModTime().UnixNano()))
		h.Write(buf[:])
	}
	return hex.EncodeToString(h.Sum(nil)[:16]), nil
}

// ensureSysrootCache returns the published cache directory for key under
// root, holding the given files, building it with build (which writes
// them into the directory it is passed) if it does not exist yet.
//
// Protocol (safe for any number of concurrent gorustc processes, which
// cargo starts by the dozen): a published directory <root>/<key> is
// complete and immutable. To publish, a process takes an exclusive flock on
// <root>/<key>.lock, re-checks for the directory (another process may have
// published while it waited), removes leftovers of crashed builders
// (<key>.tmp-*), builds into <key>.tmp-<pid>, fsyncs every file and the
// directory, and renames it to <key>. Readers never take the lock and never
// see a partial directory.
func ensureSysrootCache(root, key string, files []string, build func(dir string) error) (string, error) {
	dir := filepath.Join(root, key)
	if sysrootCacheComplete(dir, files) {
		return dir, nil
	}
	lock, err := os.OpenFile(dir+".lock", os.O_CREATE|os.O_RDWR, 0o666)
	if err != nil {
		return "", fmt.Errorf("sysroot cache: %v", err)
	}
	defer lock.Close()
	for {
		err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX)
		if err != syscall.EINTR {
			break
		}
	}
	if err != nil {
		return "", fmt.Errorf("sysroot cache: locking %s: %v", lock.Name(), err)
	}
	defer syscall.Flock(int(lock.Fd()), syscall.LOCK_UN)
	if sysrootCacheComplete(dir, files) {
		return dir, nil
	}
	// Holding the lock, nobody else is building this key: everything named
	// <key>.tmp-* or an incomplete <key> is a crashed build's leftover.
	if olds, _ := filepath.Glob(dir + ".tmp-*"); olds != nil {
		for _, o := range olds {
			os.RemoveAll(o)
		}
	}
	removeAbandonedBuilds(root, key)
	os.RemoveAll(dir)
	tmp := fmt.Sprintf("%s.tmp-%d", dir, os.Getpid())
	if err := os.Mkdir(tmp, 0o777); err != nil {
		return "", fmt.Errorf("sysroot cache: %v", err)
	}
	if err := build(tmp); err != nil {
		os.RemoveAll(tmp)
		return "", err
	}
	for _, f := range files {
		if err := syncFile(filepath.Join(tmp, f)); err != nil {
			os.RemoveAll(tmp)
			return "", fmt.Errorf("sysroot cache: the builder did not produce %s: %v", f, err)
		}
	}
	if err := syncDir(tmp); err != nil {
		os.RemoveAll(tmp)
		return "", fmt.Errorf("sysroot cache: %v", err)
	}
	if err := os.Rename(tmp, dir); err != nil {
		os.RemoveAll(tmp)
		return "", fmt.Errorf("sysroot cache: publishing %s: %v", dir, err)
	}
	if err := syncDir(root); err != nil {
		return "", fmt.Errorf("sysroot cache: %v", err)
	}
	return dir, nil
}

// removeAbandonedBuilds deletes the temporary directories of crashed
// builds of other keys (images are ≈150 MB): those whose key lock nobody
// holds. Builds in progress hold their lock and are left alone.
func removeAbandonedBuilds(root, key string) {
	tmps, _ := filepath.Glob(filepath.Join(root, "*.tmp-*"))
	for _, t := range tmps {
		k, _, _ := strings.Cut(filepath.Base(t), ".tmp-")
		if k == key {
			continue
		}
		lock, err := os.OpenFile(filepath.Join(root, k+".lock"), os.O_CREATE|os.O_RDWR, 0o666)
		if err != nil {
			continue
		}
		if syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) == nil {
			os.RemoveAll(t)
			syscall.Flock(int(lock.Fd()), syscall.LOCK_UN)
		}
		lock.Close()
	}
}

// sysrootCacheComplete reports whether dir is a published cache holding
// every file in files.
func sysrootCacheComplete(dir string, files []string) bool {
	for _, f := range files {
		if st, err := os.Stat(filepath.Join(dir, f)); err != nil || !st.Mode().IsRegular() {
			return false
		}
	}
	return len(files) > 0
}

// syncFile flushes the regular file at path to disk.
func syncFile(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	if st, err := f.Stat(); err != nil || !st.Mode().IsRegular() {
		f.Close()
		return fmt.Errorf("not a regular file")
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

// sysrootCacheEnabled reports whether final compiles use the on-disk
// sysroot image: a builder must be registered and GORUSTC_SYSROOT_CACHE=on
// must ask for it. It stays opt-in until final compiles load the sysroot
// from its metadata instead of compiling it from source (M10); then the
// default flips to on and GORUSTC_SYSROOT_CACHE=off keeps the in-process
// path.
func sysrootCacheEnabled(getenv func(string) (string, bool)) bool {
	if sysrootBuilder == nil {
		return false
	}
	v, _ := getenv("GORUSTC_SYSROOT_CACHE")
	return strings.EqualFold(v, "on") || v == "1"
}

// sysrootImage is a published sysroot image.
type sysrootImage struct {
	dir, image, exports string
}

// useSysrootCache points every sysroot crate of g at its metadata in the
// on-disk image (Crate.Metadata), building and publishing the image first
// if this is the first use of its key on the machine.
func (cx *compileContext) useSysrootCache(g *session.Graph, so sysrootOptions) (*sysrootImage, error) {
	defer cx.timings.Start("sysroot cache")()
	forceExclude, _ := cx.getenv("GORUSTC_IMAGE_EXCLUDE")
	if dir, _ := cx.getenv(imageSmokeEnv); dir != "" {
		// The smoke test of an image being built (smokeTestImage): use it
		// from its private directory, never build or publish.
		return useUnpublishedImage(g, dir)
	}
	key, err := sysrootKey(sysrootKeyInputs{
		buildID:      BuildID(),
		libDir:       so.libDir,
		cfgStamp:     targetCfgStamp(so.threadLocal, so.backtrace),
		optimized:    so.optLevel >= 2,
		forceExclude: forceExclude,
	})
	if err != nil {
		return nil, err
	}
	root, err := CacheDir("sysroot")
	if err != nil {
		return nil, err
	}
	// The image holds every sysroot crate's metadata, both panic runtimes
	// included: std is compiled with panic=unwind whatever the final
	// strategy.
	build := so
	build.panic = session.PanicUnwind
	crates := buildSysroot(build)
	imageName, exportsName := sysrootImageFiles(key)
	files := []string{imageName, exportsName}
	for _, c := range crates {
		files = append(files, filepath.Base(sysrootMetadataFile("", c.Name)))
	}
	dir, err := ensureSysrootCache(root, key, files, func(tmp string) error {
		defer cx.timings.Start("sysroot build")()
		sess, err := cx.sysrootImageSession(build, tmp)
		if err != nil {
			return err
		}
		var image []base.CrateNum
		for _, c := range sess.Graph.Crates {
			if c.IsSysroot && c.Name != "panic_unwind" && c.Name != "panic_abort" {
				image = append(image, c.Num)
			}
		}
		defer os.RemoveAll(sess.Opts.TempDir)
		strict, _ := cx.getenv("GORUSTC_SYSROOT_STRICT")
		err = runGuarded(sess, func() error {
			return sysrootBuilder(&SysrootBuild{
				Sess:         sess,
				Dir:          tmp,
				ImageCrates:  image,
				Image:        filepath.Join(tmp, imageName),
				Exports:      filepath.Join(tmp, exportsName),
				Excluded:     filepath.Join(tmp, strings.TrimSuffix(imageName, ".so")+".excluded"),
				Strict:       strict != "" && strict != "0",
				ForceExclude: forceExclude,
				Verbose:      cx.cacheStatsRequested(),
			})
		})
		if err != nil {
			return err
		}
		// Publish only an image that programs can load and run.
		return cx.smokeTestImage(tmp, sess.Opts.TempDir)
	})
	if err != nil {
		return nil, err
	}
	for _, c := range g.Crates {
		if c.IsSysroot {
			c.Metadata = sysrootMetadataFile(dir, c.Name)
		}
	}
	return &sysrootImage{dir: dir, image: filepath.Join(dir, imageName), exports: filepath.Join(dir, exportsName)}, nil
}

// sysrootImageRoot is the crate name of the synthetic root of the image
// build; it is not part of the image.
const sysrootImageRoot = "gorustc_sysroot_image"

// sysrootImageSession returns the session of a sysroot image build: the
// sysroot crates (compiled with panic=unwind, every crate's metadata
// produced) under a synthetic `#![no_std]` root that names each of them
// with `extern crate`, so that the eager phase loads all of them. The root
// file lives in the scratch directory dir/obj (Opts.TempDir), removed
// before the image is published.
func (cx *compileContext) sysrootImageSession(so sysrootOptions, dir string) (*session.Session, error) {
	src := "#![no_std]\n#![feature(rustc_private)]\n"
	for _, c := range buildSysroot(so) {
		src += "extern crate " + c.Name + ";\n"
	}
	scratch := filepath.Join(dir, "obj")
	if err := os.MkdirAll(scratch, 0o777); err != nil {
		return nil, fmt.Errorf("sysroot image: %v", err)
	}
	rootFile := filepath.Join(scratch, sysrootImageRoot+".rs")
	if err := os.WriteFile(rootFile, []byte(src), 0o666); err != nil {
		return nil, fmt.Errorf("sysroot image: %v", err)
	}
	cfg := targetCfg(cfgOptions{panic: session.PanicUnwind, threadLocal: so.threadLocal})
	root := &session.Crate{
		Name:         sysrootImageRoot,
		RootFile:     rootFile,
		RootFileName: rootFile,
		Edition:      base.Edition2021,
		Cfg:          session.NewCfgSet(cfg...),
		Env:          map[string]string{},
		WorkDir:      scratch,
		Types:        []session.CrateType{session.CrateRlib},
		StableID:     stableCrateID(sysrootImageRoot, false, nil),
		OptLevel:     so.optLevel,
	}
	g, err := LoadGraph(root, nil, nil, so)
	if err != nil {
		return nil, err
	}
	for _, c := range g.Crates {
		c.TargetCfgStamp = targetCfgStamp(so.threadLocal, so.backtrace)
	}
	sources := base.NewSourceMap()
	return &session.Session{
		Opts: session.Options{
			Kind: session.CrateCdylib, Panic: session.PanicUnwind, Jobs: cx.inv.Z.Threads,
			MirOptions: session.DefaultMirOptions(), Strip: "none", TempDir: scratch,
			OptimizeSSA: cx.inv.Z.SSAOpt != nil && *cx.inv.Z.SSAOpt,
			// The image build uses no cross-build cache; Stats only
			// enables its report lines.
			Cache:          session.CacheOptions{Mode: session.CacheOff, Stats: cx.cacheStatsRequested()},
			ExternalLinker: cx.inv.externalLinkerReason(),
		},
		Graph:   g,
		Sources: sources,
		Diag:    &base.Handler{Sources: sources},
		Timings: cx.timings,
		BuildID: BuildID(),
	}, nil
}

// imageSmokeEnv names, in the smoke test's compile, the private directory
// of the image under test.
const imageSmokeEnv = "GORUSTC_SYSROOT_IMAGE_UNDER_TEST"

// imageSmokeProgram exercises the parts of std every program uses:
// formatting, allocation, collections, iterators, panics caught by
// catch_unwind (the panic runtime in the executable) and thread-locals.
const imageSmokeProgram = `use std::collections::HashMap;
fn main() {
    let v: Vec<u64> = (1..=10).collect();
    let mut m = HashMap::new();
    for x in &v { *m.entry(x % 3).or_insert(0u64) += x; }
    let mut keys: Vec<_> = m.iter().map(|(k, s)| format!("{k}:{s}")).collect();
    keys.sort();
    let caught = std::panic::catch_unwind(|| { let b: Box<str> = "boom".into(); panic!("{b}") }).is_err();
    thread_local!(static T: std::cell::Cell<u32> = const { std::cell::Cell::new(7) });
    println!("gorustc-image-ok {} {} {} {}", v.iter().sum::<u64>(), keys.join(","), caught, T.with(|t| t.get()));
}
`

const imageSmokeOutput = "gorustc-image-ok 55 0:18,1:22,2:15 true 7\n"

// smokeTestImage compiles and runs a small program against the image
// built in dir (scratch is a private work directory), with every symbol
// bound at start-up (LD_BIND_NOW), so that an image with unresolvable
// references or a broken runtime is never published.
func (cx *compileContext) smokeTestImage(dir, scratch string) error {
	defer cx.timings.Start("sysroot image smoke test")()
	if err := os.MkdirAll(scratch, 0o777); err != nil {
		return fmt.Errorf("sysroot image smoke test: %v", err)
	}
	src := filepath.Join(scratch, "smoke.rs")
	if err := os.WriteFile(src, []byte(imageSmokeProgram), 0o666); err != nil {
		return fmt.Errorf("sysroot image smoke test: %v", err)
	}
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("sysroot image smoke test: %v", err)
	}
	bin := filepath.Join(scratch, "smoke")
	// --target keeps the compile in gorustc when the build runs under
	// cargo (hybrid mode delegates target-less compiles to rustc).
	c := exec.Command(exe, "--edition", "2021", "--target", TargetTuple, "-C", "opt-level=0", "-Z", "gorustc-link=dynamic", src, "-o", bin)
	c.Dir = scratch
	c.Env = append(os.Environ(), imageSmokeEnv+"="+dir, "GORUSTC_SYSROOT_CACHE=on", "GORUSTC_CACHE=off", "GORUSTC_LINK_INCREMENTAL=0")
	if out, err := c.CombinedOutput(); err != nil {
		return fmt.Errorf("sysroot image smoke test: compiling a program against the image failed: %v\n%s", err, out)
	}
	// The image's own undefined references (allocator shim, panic
	// runtime) are the executable's to satisfy: check the pair.
	if err := linker.CheckLoadable(bin); err != nil {
		return fmt.Errorf("sysroot image smoke test: a program linked against the image is not loadable: %v", err)
	}
	r := exec.Command(bin)
	r.Env = append(os.Environ(), "LD_BIND_NOW=1")
	var stderr strings.Builder
	r.Stderr = &stderr
	out, err := r.Output()
	if err != nil || string(out) != imageSmokeOutput {
		return fmt.Errorf("sysroot image smoke test: the program linked against the image failed (%v); output:\n%s%s", err, out, stderr.String())
	}
	return nil
}

// useUnpublishedImage points g's sysroot crates at the image in dir (the
// smoke test of an image being built).
func useUnpublishedImage(g *session.Graph, dir string) (*sysrootImage, error) {
	images, _ := filepath.Glob(filepath.Join(dir, "libstd-*.so"))
	if len(images) != 1 {
		return nil, fmt.Errorf("%s=%s: no single image there", imageSmokeEnv, dir)
	}
	for _, c := range g.Crates {
		if c.IsSysroot {
			c.Metadata = sysrootMetadataFile(dir, c.Name)
		}
	}
	return &sysrootImage{dir: dir, image: images[0], exports: strings.TrimSuffix(images[0], ".so") + ".exports"}, nil
}

// touchLastUsed records that an artifact links against the image in dir:
// `gorustc cache gc --sysroot` only removes images unused for 30 days
// (perf-design §3.2). The stamp lives beside the immutable directory.
func touchLastUsed(dir string) {
	now := time.Now()
	stamp := dir + ".last-used"
	if os.Chtimes(stamp, now, now) != nil {
		if f, err := os.OpenFile(stamp, os.O_CREATE|os.O_WRONLY, 0o666); err == nil {
			f.Close()
		}
	}
}
