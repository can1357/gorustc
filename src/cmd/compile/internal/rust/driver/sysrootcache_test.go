package driver

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"cmd/compile/internal/rust/session"
)

var fakeSysroot = []string{"core", "alloc", "std"}

var fakeFiles = []string{"libcore.rmeta", "liballoc.rmeta", "libstd.rmeta"}

// fakeBuild writes metadata naming the builder process, after a delay
// that keeps concurrent builders overlapping.
func fakeBuild(builds string) func(dir string) error {
	return func(dir string) error {
		f, err := os.OpenFile(builds, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o666)
		if err != nil {
			return err
		}
		fmt.Fprintf(f, "%d\n", os.Getpid())
		f.Close()
		time.Sleep(300 * time.Millisecond)
		for _, n := range fakeSysroot {
			if err := os.WriteFile(sysrootMetadataFile(dir, n), []byte(fmt.Sprintf("%s built by %d", n, os.Getpid())), 0o666); err != nil {
				return err
			}
		}
		return nil
	}
}

// TestSysrootCacheHelper is the body of a builder process started by
// TestSysrootCacheConcurrentFirstUse; it does nothing in a normal run.
func TestSysrootCacheHelper(t *testing.T) {
	root := os.Getenv("GORUSTC_TEST_SYSROOT_ROOT")
	if root == "" {
		t.Skip("helper process only")
	}
	dir, err := ensureSysrootCache(root, "k", fakeFiles, fakeBuild(filepath.Join(root, "builds")))
	if err != nil {
		t.Fatal(err)
	}
	fmt.Println("DIR", dir)
}

// TestSysrootCacheConcurrentFirstUse starts several processes on an empty
// cache at once: exactly one builds, all see the same complete directory.
func TestSysrootCacheConcurrentFirstUse(t *testing.T) {
	root := t.TempDir()
	const n = 6
	cmds := make([]*exec.Cmd, n)
	outs := make([]strings.Builder, n)
	for i := range cmds {
		c := exec.Command(os.Args[0], "-test.run=^TestSysrootCacheHelper$", "-test.count=1")
		c.Env = append(os.Environ(), "GORUSTC_TEST_SYSROOT_ROOT="+root)
		c.Stdout, c.Stderr = &outs[i], &outs[i]
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		cmds[i] = c
	}
	for i, c := range cmds {
		if err := c.Wait(); err != nil {
			t.Fatalf("helper %d: %v\n%s", i, err, outs[i].String())
		}
		if !strings.Contains(outs[i].String(), "DIR "+filepath.Join(root, "k")+"\n") {
			t.Errorf("helper %d output:\n%s", i, outs[i].String())
		}
	}
	builds, _ := os.ReadFile(filepath.Join(root, "builds"))
	if lines := strings.Fields(string(builds)); len(lines) != 1 {
		t.Fatalf("%d builds, want exactly 1: %q", len(lines), builds)
	}
	builder := strings.TrimSpace(string(builds))
	for _, name := range fakeSysroot {
		b, err := os.ReadFile(sysrootMetadataFile(filepath.Join(root, "k"), name))
		if err != nil || string(b) != name+" built by "+builder {
			t.Errorf("%s: %q %v", name, b, err)
		}
	}
	if left, _ := filepath.Glob(filepath.Join(root, "k.tmp-*")); left != nil {
		t.Errorf("temporary directories left behind: %v", left)
	}
}

func TestSysrootCacheRecovery(t *testing.T) {
	root := t.TempDir()
	builds := filepath.Join(root, "builds")
	// Leftovers of a crashed builder: a temp dir and a partial published dir.
	os.MkdirAll(filepath.Join(root, "k.tmp-99999"), 0o777)
	os.MkdirAll(filepath.Join(root, "k"), 0o777)
	os.WriteFile(sysrootMetadataFile(filepath.Join(root, "k"), "core"), []byte("stale"), 0o666)
	dir, err := ensureSysrootCache(root, "k", fakeFiles, fakeBuild(builds))
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(sysrootMetadataFile(dir, "core")); !strings.HasPrefix(string(b), "core built by") {
		t.Errorf("partial cache not rebuilt: %q", b)
	}
	if _, err := os.Stat(filepath.Join(root, "k.tmp-99999")); !os.IsNotExist(err) {
		t.Errorf("crashed builder's temp dir not removed")
	}
	// Abandoned builds of other keys go too, unless their lock is held.
	os.MkdirAll(filepath.Join(root, "old.tmp-5"), 0o777)
	os.MkdirAll(filepath.Join(root, "busy.tmp-6"), 0o777)
	busy, _ := os.OpenFile(filepath.Join(root, "busy.lock"), os.O_CREATE|os.O_RDWR, 0o666)
	defer busy.Close()
	if err := syscall.Flock(int(busy.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	if _, err := ensureSysrootCache(root, "k3", fakeFiles, fakeBuild(builds)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "old.tmp-5")); !os.IsNotExist(err) {
		t.Errorf("abandoned build of another key not removed")
	}
	if _, err := os.Stat(filepath.Join(root, "busy.tmp-6")); err != nil {
		t.Errorf("build in progress removed: %v", err)
	}
	// A published cache is used without building or locking again.
	if _, err := ensureSysrootCache(root, "k", fakeFiles, func(string) error {
		t.Fatal("rebuilt a complete cache")
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// A builder failure publishes nothing.
	if _, err := ensureSysrootCache(root, "k2", fakeFiles, func(dir string) error {
		return os.WriteFile(sysrootMetadataFile(dir, "core"), []byte{1}, 0o666)
	}); err == nil || !strings.Contains(err.Error(), "did not produce liballoc.rmeta") {
		t.Errorf("incomplete builder result: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "k2")); !os.IsNotExist(err) {
		t.Errorf("failed build published a directory")
	}
}

func TestSysrootKey(t *testing.T) {
	lib := t.TempDir()
	os.MkdirAll(filepath.Join(lib, "core", "src"), 0o777)
	f := filepath.Join(lib, "core", "src", "lib.rs")
	os.WriteFile(f, []byte("x"), 0o666)
	in := sysrootKeyInputs{libDir: lib, cfgStamp: 1}
	k1, err := sysrootKey(in)
	if err != nil {
		t.Fatal(err)
	}
	if k, _ := sysrootKey(in); k != k1 {
		t.Errorf("key not deterministic")
	}
	for name, mod := range map[string]func(*sysrootKeyInputs){
		"build id":  func(i *sysrootKeyInputs) { i.buildID[0] = 1 },
		"cfg stamp": func(i *sysrootKeyInputs) { i.cfgStamp = 2 },
		"opt class": func(i *sysrootKeyInputs) { i.optimized = true },
	} {
		in2 := in
		mod(&in2)
		if k, _ := sysrootKey(in2); k == k1 {
			t.Errorf("key ignores %s", name)
		}
	}
	later := time.Now().Add(time.Hour)
	os.Chtimes(f, later, later)
	k2, _ := sysrootKey(in)
	if k2 == k1 {
		t.Errorf("key ignores library source changes")
	}
	// With rustup's rust-src manifest present, only it is consulted.
	sysroot := t.TempDir()
	lib2 := filepath.Join(sysroot, "lib", "rustlib", "src", "rust", "library")
	os.MkdirAll(filepath.Join(lib2, "core"), 0o777)
	src := filepath.Join(lib2, "core", "lib.rs")
	os.WriteFile(src, []byte("x"), 0o666)
	man := filepath.Join(sysroot, "lib", "rustlib", "manifest-rust-src")
	os.WriteFile(man, []byte("file:lib/rustlib/src/rust/library/core/lib.rs\n"), 0o666)
	in2 := sysrootKeyInputs{libDir: lib2}
	m1, _ := sysrootKey(in2)
	os.Chtimes(src, later, later)
	if m, _ := sysrootKey(in2); m != m1 {
		t.Errorf("manifest-based key reads library files")
	}
	os.Chtimes(man, later, later)
	if m, _ := sysrootKey(in2); m == m1 {
		t.Errorf("manifest-based key ignores a reinstalled rust-src")
	}
}

func TestImageExports(t *testing.T) {
	p := filepath.Join(t.TempDir(), "x.exports")
	syms := []string{"memcpy_impl", "_RNvCs1_4core3fmt5write", "a", "_ZN3std2io5stdio6_print17h0E", "a", "zz"}
	if err := WriteImageExports(p, syms); err != nil {
		t.Fatal(err)
	}
	e, err := OpenImageExports(p)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range syms {
		if !e.Defines(s) {
			t.Errorf("%q not found", s)
		}
	}
	for _, s := range []string{"", "b", "_RNvCs1_4core3fmt5writ", "_RNvCs1_4core3fmt5write_", "zzz", "0"} {
		if e.Defines(s) {
			t.Errorf("%q found", s)
		}
	}
	empty := filepath.Join(t.TempDir(), "e.exports")
	WriteImageExports(empty, nil)
	if e, err := OpenImageExports(empty); err != nil || e.Defines("a") {
		t.Errorf("empty list: %v", err)
	}
}

func TestSysrootImageSession(t *testing.T) {
	lib := libraryDir(toolchainDir())
	if _, err := os.Stat(filepath.Join(lib, "std", "src", "lib.rs")); err != nil {
		t.Skip("rust-src not installed")
	}
	cx := &compileContext{inv: &Invocation{}}
	so := sysrootOptions{libDir: lib, panic: session.PanicUnwind, threadLocal: true, backtrace: true}
	dir := t.TempDir()
	sess, err := cx.sysrootImageSession(so, dir)
	if err != nil {
		t.Fatal(err)
	}
	g := sess.Graph
	root := g.Crates[g.Root]
	if root.Name != sysrootImageRoot || sess.Opts.TempDir != filepath.Join(dir, "obj") || filepath.Dir(root.RootFile) != sess.Opts.TempDir {
		t.Fatalf("root %+v, temp dir %s", root, sess.Opts.TempDir)
	}
	src, _ := os.ReadFile(root.RootFile)
	n := 0
	for _, c := range g.Crates {
		if !c.IsSysroot {
			continue
		}
		n++
		if !strings.Contains(string(src), "extern crate "+c.Name+";\n") {
			t.Errorf("root does not load %s", c.Name)
		}
		if c.TargetCfgStamp != targetCfgStamp(true, true) {
			t.Errorf("%s: cfg stamp %x", c.Name, c.TargetCfgStamp)
		}
	}
	for _, name := range []string{"panic_unwind", "panic_abort", "std", "proc_macro", "test"} {
		if !strings.Contains(string(src), "extern crate "+name+";") {
			t.Errorf("image root misses %s", name)
		}
	}
	if n != len(g.Crates)-1 || sess.Opts.Panic != session.PanicUnwind {
		t.Errorf("%d sysroot crates of %d; panic %v", n, len(g.Crates), sess.Opts.Panic)
	}
}
