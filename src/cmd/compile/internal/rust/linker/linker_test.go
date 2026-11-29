package linker

import (
	"debug/elf"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The tests compile small C (and C++) programs with the system compiler,
// link them both in process and with `cc`, run both and compare their
// behaviour.

func needCC(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("cc"); err != nil {
		t.Skip("no C compiler")
	}
}

type testEnv struct {
	t   *testing.T
	dir string
}

func newEnv(t *testing.T) *testEnv {
	needCC(t)
	return &testEnv{t: t, dir: t.TempDir()}
}

func (e *testEnv) path(name string) string { return filepath.Join(e.dir, name) }

// compile writes src to name and compiles it to name.o with flags.
func (e *testEnv) compile(name, src string, flags ...string) string {
	e.t.Helper()
	srcPath := e.path(name)
	if err := os.WriteFile(srcPath, []byte(src), 0o644); err != nil {
		e.t.Fatal(err)
	}
	obj := srcPath + ".o"
	cc := "cc"
	if strings.HasSuffix(name, ".cc") {
		cc = "c++"
	}
	args := append([]string{"-c", "-O1", "-o", obj, srcPath}, flags...)
	if out, err := exec.Command(cc, args...).CombinedOutput(); err != nil {
		e.t.Fatalf("%s %v: %v\n%s", cc, args, err, out)
	}
	return obj
}

// archive creates a static archive of objs.
func (e *testEnv) archive(name string, objs ...string) string {
	e.t.Helper()
	p := e.path(name)
	if out, err := exec.Command("ar", append([]string{"rcs", p}, objs...)...).CombinedOutput(); err != nil {
		e.t.Fatalf("ar: %v\n%s", err, out)
	}
	return p
}

// link links args into out in process and, for comparison, with cc into
// out+".cc".
func (e *testEnv) link(out string, args ...string) {
	e.t.Helper()
	full := append(append([]string{}, args...), "-o", out)
	if _, err := Link(Config{Args: full, Dir: e.dir}); err != nil {
		e.t.Fatalf("Link(%v): %v", full, err)
	}
	ccArgs := append(append([]string{}, args...), "-o", out+".cc")
	cmd := exec.Command("cc", ccArgs...)
	cmd.Dir = e.dir
	if b, err := cmd.CombinedOutput(); err != nil {
		e.t.Fatalf("cc %v: %v\n%s", ccArgs, err, b)
	}
}

// run runs a program and returns its output and exit status.
func (e *testEnv) run(prog string, env ...string) (string, int) {
	e.t.Helper()
	cmd := exec.Command(prog)
	cmd.Dir = e.dir
	cmd.Env = append(os.Environ(), env...)
	out, err := cmd.CombinedOutput()
	code := 0
	if err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) {
			e.t.Fatal(err)
		}
		code = ee.ExitCode()
	}
	return string(out), code
}

// same runs the in-process and cc links of prog and requires identical
// behaviour and the expected output.
func (e *testEnv) same(prog, want string, env ...string) {
	e.t.Helper()
	got, code := e.run(e.path(prog), env...)
	ref, refCode := e.run(e.path(prog+".cc"), env...)
	if got != ref || code != refCode {
		e.t.Fatalf("in-process link: exit %d, output:\n%s\ncc link: exit %d, output:\n%s", code, got, refCode, ref)
	}
	if want != "" && got != want {
		e.t.Fatalf("output:\n%s\nwant:\n%s", got, want)
	}
}

func TestExecutableBasics(t *testing.T) {
	e := newEnv(t)
	main := e.compile("main.c", `
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
extern char **environ;           /* copy relocation */
extern int counter;              /* defined in lib.c */
int bump(int);
extern void maybe(void) __attribute__((weak));
static int prio_order[4]; static int nprio;
__attribute__((constructor(200))) static void c200(void) { prio_order[nprio++] = 200; }
__attribute__((constructor(101))) static void c101(void) { prio_order[nprio++] = 101; }
__attribute__((constructor)) static void cdef(void) { prio_order[nprio++] = 0; }
int (*fp)(const char *) = puts;  /* function pointer to an imported function */
int main(void) {
	int n = 0;
	for (char **e = environ; *e; e++) if (strncmp(*e, "LINKTEST=", 9) == 0) n++;
	printf("env %d getenv %s\n", n, getenv("LINKTEST"));
	int bumped = bump(2);
	printf("counter %d %d\n", bumped, counter);
	printf("weak %s\n", maybe ? "set" : "null");
	printf("ctors %d %d %d\n", prio_order[0], prio_order[1], prio_order[2]);
	fp("via pointer");
	printf("same %d\n", fp == puts);
	return 3;
}
`, "-fPIE")
	lib := e.compile("lib.c", `
int counter = 40;
int bump(int x) { counter += x; return counter; }
`, "-fPIE")
	e.link(e.path("prog"), main, lib)
	e.same("prog", "env 1 getenv yes\ncounter 42 42\nweak null\nctors 101 200 0\nvia pointer\nsame 1\n", "LINKTEST=yes")
}

func TestNoPIEExecutable(t *testing.T) {
	e := newEnv(t)
	main := e.compile("main.c", `
#include <stdio.h>
extern int table[];
int main(void) { printf("%d %p\n", table[2], (void *)0 != (void *)table); return 0; }
`, "-fno-pie")
	data := e.compile("data.c", `int table[] = {1, 2, 3};`, "-fno-pie")
	e.link(e.path("prog"), "-no-pie", main, data)
	e.same("prog", "")
}

func TestThreadLocals(t *testing.T) {
	e := newEnv(t)
	// General- and initial-exec accesses in an executable, a TLS variable
	// defined in another object, an uninitialized (.tbss) one, threads.
	main := e.compile("main.c", `
#include <pthread.h>
#include <stdio.h>
extern __thread int shared_tls;
__thread int zero_tls;
__thread long init_tls = 7;
__attribute__((tls_model("global-dynamic"))) extern __thread int gd_tls;
static void *worker(void *arg) {
	init_tls += (long)arg; zero_tls += 1; shared_tls += 10; gd_tls += 100;
	printf("t%ld %ld %d %d %d\n", (long)arg, init_tls, zero_tls, shared_tls, gd_tls);
	return 0;
}
int main(void) {
	pthread_t a;
	pthread_create(&a, 0, worker, (void *)1); pthread_join(a, 0);
	pthread_create(&a, 0, worker, (void *)2); pthread_join(a, 0);
	worker((void *)3);
	return 0;
}
`, "-fPIE")
	other := e.compile("other.c", `
__thread int shared_tls = 5;
__thread int gd_tls = 1000;
`, "-fPIC")
	e.link(e.path("prog"), main, other, "-pthread")
	e.same("prog", "t1 8 1 15 1100\nt2 9 1 15 1100\nt3 10 1 15 1100\n")
}

func TestArchivesWeakAndComdat(t *testing.T) {
	e := newEnv(t)
	// a.o is only extracted for `from_a`; b.o is never needed; c.o
	// overrides a weak definition in main.o; both main.o and d.o carry the
	// same COMDAT group, the first one wins.
	main := e.compile("main.c", `
#include <stdio.h>
int from_a(void);
__attribute__((weak)) int over(void) { return 1; }
int dup_impl(void);
asm(".section .text.dup_impl,\"axG\",@progbits,dup_group,comdat\n"
    ".globl dup_impl\n.type dup_impl,@function\ndup_impl:\n movl $11, %eax\n ret\n.previous\n");
int main(void) { printf("%d %d %d\n", from_a(), over(), dup_impl()); return 0; }
`, "-fPIE")
	a := e.compile("a.c", `int from_a(void) { return 5; }`, "-fPIE")
	b := e.compile("b.c", `int from_a_unused(void) { return undefined_symbol_never_needed(); }`, "-fPIE", "-Wno-implicit-function-declaration")
	c := e.compile("c.c", `int over(void) { return 2; }`, "-fPIE")
	d := e.compile("d.c", `
asm(".section .text.dup_impl,\"axG\",@progbits,dup_group,comdat\n"
    ".globl dup_impl\n.type dup_impl,@function\ndup_impl:\n movl $22, %eax\n ret\n.previous\n");
`, "-fPIE")
	e.archive("libab.a", a, b)
	e.link(e.path("prog"), main, c, d, "-L"+e.dir, "-lab", "-Wl,--gc-sections")
	e.same("prog", "5 2 11\n")
}

func TestSharedObjectDlopen(t *testing.T) {
	e := newEnv(t)
	so := e.compile("so.c", `
#include <stdio.h>
#include <string.h>
__thread int so_tls = 3;
static __thread char buf[64];
int exported_value = 9;
int helper(void) { return 4; }
const char *greet(const char *who) {
	so_tls++;
	snprintf(buf, sizeof buf, "hello %s %d %d", who, so_tls, helper());
	return buf;
}
int hidden_by_script(void) { return exported_value; }
`, "-fPIC")
	vs := e.path("list")
	if err := os.WriteFile(vs, []byte("{\n  global:\n    greet;\n    exported_value;\n\n  local:\n    *;\n};\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	e.link(e.path("libgreet.so"), "-shared", so, "-Wl,--version-script="+vs, "-Wl,--no-undefined-version", "-Wl,--gc-sections", "-Wl,-z,relro,-z,now")
	host := e.compile("host.c", `
#include <dlfcn.h>
#include <pthread.h>
#include <stdio.h>
static const char *(*greet)(const char *);
static void *th(void *a) { puts(greet(a)); return 0; }
int main(int argc, char **argv) {
	void *h = dlopen(argv[1], RTLD_NOW);
	if (!h) { printf("dlopen: %s\n", dlerror()); return 1; }
	greet = (const char *(*)(const char *))dlsym(h, "greet");
	int *v = dlsym(h, "exported_value");
	printf("hidden %s\n", dlsym(h, "hidden_by_script") ? "visible" : "absent");
	puts(greet("main")); puts(greet("main"));
	pthread_t t; pthread_create(&t, 0, th, "thread"); pthread_join(t, 0);
	printf("value %d\n", *v);
	return 0;
}
`, "-fPIE")
	hostExe := e.path("host")
	if b, err := exec.Command("cc", "-o", hostExe, host, "-ldl", "-pthread").CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, b)
	}
	run := func(lib string) string {
		out, err := exec.Command(hostExe, lib).CombinedOutput()
		if err != nil {
			t.Fatalf("host %s: %v\n%s", lib, err, out)
		}
		return string(out)
	}
	got, ref := run(e.path("libgreet.so")), run(e.path("libgreet.so.cc"))
	want := "hidden absent\nhello main 4 4\nhello main 5 4\nhello thread 4 4\nvalue 9\n"
	if got != ref || got != want {
		t.Fatalf("in-process:\n%s\ncc:\n%s\nwant:\n%s", got, ref, want)
	}
}

func TestCxxExceptions(t *testing.T) {
	e := newEnv(t)
	if _, err := exec.LookPath("c++"); err != nil {
		t.Skip("no C++ compiler")
	}
	main := e.compile("main.cc", `
#include <cstdio>
#include <stdexcept>
#include <string>
#include <vector>
void thrower(int);
struct Guard { ~Guard() { std::puts("unwound"); } };
template <class T> T twice(T v) { return v + v; }
int main() {
	std::vector<std::string> v{"a", "b"};
	try { Guard g; thrower(twice(21)); } catch (const std::runtime_error &e) { std::printf("caught %s %zu\n", e.what(), v.size()); }
	return 0;
}
`, "-fPIE")
	other := e.compile("other.cc", `
#include <stdexcept>
#include <string>
template <class T> T twice(T v) { return v + v; }
void thrower(int n) { throw std::runtime_error("boom " + std::to_string(twice(n))); }
`, "-fPIE")
	e.link(e.path("prog"), main, other, "-lstdc++")
	e.same("prog", "unwound\ncaught boom 84 2\n")
}

func TestCommonSymbols(t *testing.T) {
	e := newEnv(t)
	a := e.compile("a.c", `
#include <stdio.h>
int shared_common; double big_common[64];
void set(void);
int main(void) { set(); printf("%d %g %d\n", shared_common, big_common[63], (int)((long)big_common % 8)); return 0; }
`, "-fPIE", "-fcommon")
	b := e.compile("b.c", `int shared_common; double big_common[64]; void set(void) { shared_common = 6; big_common[63] = 1.5; }`, "-fPIE", "-fcommon")
	e.link(e.path("prog"), a, b)
	e.same("prog", "6 1.5 0\n")
}

func TestUnsupportedOption(t *testing.T) {
	needCC(t)
	_, err := Link(Config{Args: []string{"-Wl,--wrap=malloc", "-o", filepath.Join(t.TempDir(), "x")}})
	var u *UnsupportedError
	if !errors.As(err, &u) {
		t.Fatalf("got %v, want UnsupportedError", err)
	}
}

func TestUndefinedSymbol(t *testing.T) {
	e := newEnv(t)
	main := e.compile("main.c", `int missing(void); int main(void) { return missing(); }`, "-fPIE")
	_, err := Link(Config{Args: []string{main, "-o", e.path("prog")}, Dir: e.dir})
	var le *LinkError
	if !errors.As(err, &le) || !strings.Contains(err.Error(), "undefined symbol: missing") {
		t.Fatalf("got %v, want undefined symbol error", err)
	}
}

func TestLinkerScriptParsing(t *testing.T) {
	items, err := parseScript("libc.so", []byte(`/* GNU ld script */
OUTPUT_FORMAT(elf64-x86-64)
GROUP ( /lib64/libc.so.6 /usr/lib64/libc_nonshared.a  AS_NEEDED ( /lib64/ld-linux-x86-64.so.2 ) )
INPUT ( AS_NEEDED ( -lgcc_s ) )`))
	if err != nil {
		t.Fatal(err)
	}
	want := []scriptItem{{path: "/lib64/libc.so.6"}, {path: "/usr/lib64/libc_nonshared.a"},
		{path: "/lib64/ld-linux-x86-64.so.2", asNeeded: true}, {path: "gcc_s", lib: true, asNeeded: true}}
	if len(items) != len(want) {
		t.Fatalf("got %v", items)
	}
	for i := range want {
		if items[i] != want[i] {
			t.Fatalf("item %d: got %+v want %+v", i, items[i], want[i])
		}
	}
}

func TestVersionScript(t *testing.T) {
	v, err := parseVersionScript("list", []byte("{\n  global:\n    foo;\n    bar_*;\n\n  local:\n    *;\n};\n"))
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]bool{"foo": true, "bar_x": true, "baz": false} {
		if v.exported(name) != want {
			t.Errorf("exported(%s) = %v", name, !want)
		}
	}
}

func TestExportDynamicSymbol(t *testing.T) {
	e := newEnv(t)
	// The executable exports hook_* to a library that calls back into it,
	// and links against the library directly with a run path.
	so := e.compile("so.c", `
int hook_value(void);
int call_hook(void) { return hook_value() * 2; }
`, "-fPIC")
	e.link(e.path("libhook.so"), "-shared", so)
	main := e.compile("main.c", `
#include <stdio.h>
#include <dlfcn.h>
int hook_value(void) { return 21; }
int other(void) { return 1; }
int call_hook(void);
int main(void) {
	printf("%d %s %s\n", call_hook(), dlsym(RTLD_DEFAULT, "hook_value") ? "exported" : "local",
		dlsym(RTLD_DEFAULT, "other") ? "exported" : "local");
	return 0;
}
`, "-fPIE")
	e.link(e.path("prog"), main, e.path("libhook.so"), "-Wl,-rpath,"+e.dir, "-Wl,--enable-new-dtags",
		"-Wl,--export-dynamic-symbol=hook_*", "-ldl")
	e.same("prog", "42 exported local\n")
}

// TestDynamicFlags checks the DT_FLAGS/DT_FLAGS_1 bits of -z options and
// -Bsymbolic (omp-natives links its cdylib with -z nodelete -Bsymbolic).
func TestDynamicFlags(t *testing.T) {
	e := newEnv(t)
	obj := e.compile("so.c", "int f(void) { return 1; }", "-fPIC")
	out := e.path("libf.so")
	e.link(out, "-shared", "-Wl,-z,nodelete", "-Wl,-Bsymbolic", obj)
	f, err := elf.Open(out)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	flags, _ := f.DynValue(elf.DT_FLAGS)
	flags1, _ := f.DynValue(elf.DT_FLAGS_1)
	if len(flags) != 1 || elf.DynFlag(flags[0])&elf.DF_SYMBOLIC == 0 {
		t.Errorf("DT_FLAGS = %#x, want DF_SYMBOLIC", flags)
	}
	if len(flags1) != 1 || elf.DynFlag1(flags1[0])&elf.DF_1_NODELETE == 0 {
		t.Errorf("DT_FLAGS_1 = %#x, want DF_1_NODELETE", flags1)
	}
}
