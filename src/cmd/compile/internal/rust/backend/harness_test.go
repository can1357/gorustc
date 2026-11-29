package backend

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
)

// Test harness: build programs through the public API, emit objects, link
// them with cc (and optional C sources) and run them.

var (
	linkerOnce  sync.Once
	linkerFlags []string
)

func ccFlags(t *testing.T) []string {
	linkerOnce.Do(func() {
		if _, err := exec.LookPath("cc"); err != nil {
			return
		}
		for _, ld := range []string{"mold", "lld"} {
			dir := t.TempDir()
			src := filepath.Join(dir, "x.c")
			os.WriteFile(src, []byte("int main(void){return 0;}\n"), 0o644)
			if exec.Command("cc", "-fuse-ld="+ld, "-o", filepath.Join(dir, "x"), src).Run() == nil {
				linkerFlags = []string{"-fuse-ld=" + ld}
				return
			}
		}
		linkerFlags = []string{}
	})
	if linkerFlags == nil {
		t.Skip("no C compiler")
	}
	return linkerFlags
}

// program is a test program: modules plus C sources linked together.
type program struct {
	t       *testing.T
	dir     string
	objs    []string
	csrc    []string
	ldflags []string
}

func newProgram(t *testing.T) *program {
	return &program{t: t, dir: t.TempDir()}
}

// addModule adds m to the program. Every test program is linked from
// m's units after an export/import round trip (ExportItem/ImportItem),
// which must also write the same object as m itself.
func (p *program) addModule(m *Module) {
	p.t.Helper()
	units, err := m.Units()
	if err != nil {
		p.t.Fatalf("Units: %v", err)
	}
	m2, err := m.reimport(units)
	if err != nil {
		p.t.Fatal(err)
	}
	path := filepath.Join(p.dir, "m"+strconv.Itoa(len(p.objs))+".o")
	objs, err := m2.WriteObjectFiles(path)
	if err != nil {
		p.t.Fatalf("WriteObjectFiles: %v", err)
	}
	p.objs = append(p.objs, objs...)
}

func (p *program) addC(src string) {
	path := filepath.Join(p.dir, "c"+strconv.Itoa(len(p.csrc))+".c")
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		p.t.Fatal(err)
	}
	p.csrc = append(p.csrc, path)
}

// link links the program into an executable (or, with "-shared" in
// extra, a shared library) and returns its path.
func (p *program) link(out string, extra ...string) string {
	p.t.Helper()
	exe := filepath.Join(p.dir, out)
	args := append([]string{}, ccFlags(p.t)...)
	args = append(args, "-o", exe)
	args = append(args, extra...)
	args = append(args, p.objs...)
	args = append(args, p.csrc...)
	args = append(args, p.ldflags...)
	args = append(args, "-lm")
	cmd := exec.Command("cc", args...)
	if outb, err := cmd.CombinedOutput(); err != nil {
		p.t.Fatalf("cc %v: %v\n%s", args, err, outb)
	}
	return exe
}

// run links and runs the program, returning stdout and the exit status.
func (p *program) run(args ...string) (string, int) {
	p.t.Helper()
	exe := p.link("prog")
	if keep := os.Getenv("BACKEND_TEST_KEEP"); keep != "" {
		// Debugging aid: keep the linked program.
		if b, err := os.ReadFile(exe); err == nil {
			os.WriteFile(filepath.Join(keep, p.t.Name()), b, 0o755)
		}
	}
	cmd := exec.Command(exe, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	code := 0
	if err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) {
			p.t.Fatalf("running %s: %v", exe, err)
		}
		code = ee.ExitCode()
		if code < 0 {
			p.t.Fatalf("%s: %v\nstdout:\n%s\nstderr:\n%s", exe, err, stdout.String(), stderr.String())
		}
	}
	return stdout.String(), code
}

// expect runs the program and checks its output and exit status.
func (p *program) expect(wantOut string, wantCode int) {
	p.t.Helper()
	out, code := p.run()
	if out != wantOut || code != wantCode {
		p.t.Fatalf("got exit %d, output:\n%s\nwant exit %d, output:\n%s", code, out, wantCode, wantOut)
	}
}

// finish finishes a function builder, failing the test on error.
func finish(t *testing.T, fb *FunctionBuilder) {
	t.Helper()
	if err := fb.Finish(); err != nil {
		t.Fatalf("Finish: %v", err)
	}
}

// cstring defines a NUL-terminated read-only string symbol.
func cstring(t *testing.T, m *Module, name, s string) *Symbol {
	t.Helper()
	sym := m.DeclareData(name, Local, Default)
	if err := m.DefineData(sym, DataDef{Bytes: append([]byte(s), 0)}); err != nil {
		t.Fatal(err)
	}
	return sym
}

var (
	sigMain   = NewSignature(CCall, nil, []Type{I32}, false)
	sigPuts   = NewSignature(CCall, []Param{Scalar(Ptr)}, []Type{I32}, false)
	sigPrintf = NewSignature(CCall, []Param{Scalar(Ptr)}, []Type{I32}, true)
)

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}
