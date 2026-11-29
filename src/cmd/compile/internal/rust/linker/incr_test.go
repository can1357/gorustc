package linker

import (
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// incrProgram is a generated C program whose functions and data each live
// in their own section, edited at random between links.
type incrProgram struct {
	funcs map[int]int // id → body variant
	data  map[int]int // id → contents variant
	next  int
}

func (p *incrProgram) source() string {
	var b strings.Builder
	b.WriteString("#include <stdio.h>\n#include <stdlib.h>\n#include <string.h>\n")
	ids := sortedInts(p.funcs)
	dids := sortedInts(p.data)
	for _, id := range ids {
		fmt.Fprintf(&b, "long f%d(long);\n", id)
	}
	for _, id := range dids {
		v := p.data[id]
		fmt.Fprintf(&b, "long d%d[%d] = {", id, 1+v%5)
		for i := 0; i < 1+v%5; i++ {
			fmt.Fprintf(&b, "%d,", v*7+i)
		}
		b.WriteString("};\n")
		fmt.Fprintf(&b, "const char *s%d = \"data %d variant %d\";\n", id, id, v)
		if len(ids) > 0 {
			fmt.Fprintf(&b, "long (*ft%d)(long) = f%d;\n", id, ids[(id+v)%len(ids)])
		}
	}
	for k, id := range ids {
		v := p.funcs[id]
		fmt.Fprintf(&b, "__attribute__((noinline)) long f%d(long x) {\n", id)
		fmt.Fprintf(&b, "  long r = x * %d + %d;\n", v%13+1, v)
		for i := 0; i < v%4; i++ {
			fmt.Fprintf(&b, "  r ^= (r << %d) + %d; if (r %% %d == 3) puts(\"branch %d.%d\");\n", i+1, v+i, i+5, id, i)
		}
		if len(dids) > 0 {
			d := dids[(id+v)%len(dids)]
			fmt.Fprintf(&b, "  r += d%d[0] + (long)strlen(s%d);\n", d, d)
		}
		if k+1 < len(ids) && v%3 == 0 {
			fmt.Fprintf(&b, "  if (x > 0) r += f%d(x - 1);\n", ids[k+1])
		}
		b.WriteString("  return r & 0xffffff;\n}\n")
	}
	b.WriteString("int main(void) {\n  long t = 0;\n")
	for _, id := range ids {
		fmt.Fprintf(&b, "  t += f%d(%d); printf(\"f%d %%ld\\n\", t);\n", id, id%5, id)
	}
	for _, id := range dids {
		if len(ids) > 0 {
			fmt.Fprintf(&b, "  t += ft%d(3); printf(\"ft%d %%ld\\n\", t);\n", id, id)
		}
	}
	b.WriteString("  return (int)(t & 63);\n}\n")
	return b.String()
}

func sortedInts(m map[int]int) []int {
	var out []int
	for k := range m {
		out = append(out, k)
	}
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j] < out[j-1]; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}

// edit applies one random change: a function or datum changes, appears or
// disappears.
func (p *incrProgram) edit(r *rand.Rand) string {
	switch k := r.IntN(10); {
	case k < 5 && len(p.funcs) > 0:
		ids := sortedInts(p.funcs)
		id := ids[r.IntN(len(ids))]
		p.funcs[id] = r.IntN(40)
		return fmt.Sprintf("change f%d", id)
	case k < 6:
		id := p.next
		p.next++
		p.funcs[id] = r.IntN(40)
		return fmt.Sprintf("add f%d", id)
	case k < 7 && len(p.funcs) > 1:
		ids := sortedInts(p.funcs)
		id := ids[r.IntN(len(ids))]
		delete(p.funcs, id)
		return fmt.Sprintf("remove f%d", id)
	case k < 9 && len(p.data) > 0:
		ids := sortedInts(p.data)
		id := ids[r.IntN(len(ids))]
		p.data[id] = r.IntN(40)
		return fmt.Sprintf("change d%d", id)
	default:
		id := p.next
		p.next++
		p.data[id] = r.IntN(40)
		return fmt.Sprintf("add d%d", id)
	}
}

// TestIncrementalRandomEdits applies random edit sequences to a program
// and checks after every edit that the patched output behaves exactly like
// a full link of the same objects and that every relocated byte of it is
// what a full relocation computes.
func TestIncrementalRandomEdits(t *testing.T) {
	e := newEnv(t)
	seeds := 6
	steps := 12
	if testing.Short() {
		seeds, steps = 2, 6
	}
	for seed := range seeds {
		r := rand.New(rand.NewPCG(uint64(seed), 1))
		p := &incrProgram{funcs: map[int]int{}, data: map[int]int{}}
		for range 6 + r.IntN(6) {
			p.funcs[p.next] = r.IntN(40)
			p.next++
		}
		for range 3 {
			p.data[p.next] = r.IntN(40)
			p.next++
		}
		mode := []string{"-pie", "-no-pie"}[seed%2]
		flag := map[string]string{"-pie": "-fPIE", "-no-pie": "-fno-pie"}[mode]
		incr := e.path(fmt.Sprintf("incr%d", seed))
		patched := 0
		for step := range steps {
			what := "initial"
			if step > 0 {
				what = p.edit(r)
			}
			obj := e.compile(fmt.Sprintf("p%d.c", seed), p.source(), flag, "-ffunction-sections", "-fdata-sections")
			// A copy with a fresh name, as gorustc writes objects into a
			// new temporary directory on every build.
			objCopy := e.path(fmt.Sprintf("p%d-%d.o", seed, step))
			data, err := os.ReadFile(obj)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(objCopy, data, 0o644); err != nil {
				t.Fatal(err)
			}
			args := []string{mode, objCopy, "-Wl,--gc-sections", "-o", incr}
			res, err := Link(Config{Args: args, Dir: e.dir, Incremental: true})
			if err != nil {
				t.Fatalf("seed %d step %d (%s): incremental link: %v", seed, step, what, err)
			}
			if res.Patched {
				patched++
				if err := verifyPatched(args, e.dir); err != nil {
					t.Fatalf("seed %d step %d (%s): %v", seed, step, what, err)
				}
			} else if step > 0 {
				t.Logf("seed %d step %d (%s): full link: %s", seed, step, what, res.FullReason)
			}
			full := e.path(fmt.Sprintf("full%d", seed))
			if _, err := Link(Config{Args: []string{mode, objCopy, "-Wl,--gc-sections", "-o", full}, Dir: e.dir}); err != nil {
				t.Fatal(err)
			}
			got, code := e.run(incr)
			want, wantCode := e.run(full)
			if got != want || code != wantCode {
				t.Fatalf("seed %d step %d (%s): patched=%v\npatched output (exit %d):\n%s\nfull link (exit %d):\n%s",
					seed, step, what, res.Patched, code, got, wantCode, want)
			}
		}
		if patched == 0 {
			t.Errorf("seed %d: no link was patched", seed)
		}
	}
}

// TestIncrementalNoChange relinks identical objects: the output is kept.
func TestIncrementalNoChange(t *testing.T) {
	e := newEnv(t)
	obj := e.compile("m.c", `int main(void) { return 7; }`, "-fPIE", "-ffunction-sections")
	args := []string{obj, "-o", e.path("prog")}
	for i := range 2 {
		res, err := Link(Config{Args: args, Dir: e.dir, Incremental: true})
		if err != nil {
			t.Fatal(err)
		}
		if res.Patched != (i == 1) {
			t.Fatalf("link %d: patched=%v (%s)", i, res.Patched, res.FullReason)
		}
	}
	if _, code := e.run(e.path("prog")); code != 7 {
		t.Fatalf("exit %d", code)
	}
	_ = exec.Command
}

// TestIncrementalTempDir patches across compiler processes whose
// temporary directories differ.
func TestIncrementalTempDir(t *testing.T) {
	e := newEnv(t)
	out := e.path("prog")
	for i, ret := range []int{3, 4} {
		tmp := e.path(fmt.Sprintf("tmp%d", i))
		os.MkdirAll(tmp+"/raw-dylibs", 0o755)
		obj := e.compile(fmt.Sprintf("tmp%d/main.c", i), fmt.Sprintf("int main(void) { return %d; }", ret), "-fPIE")
		res, err := Link(Config{Args: []string{obj, "-L", tmp + "/raw-dylibs", "-o", out}, Dir: e.dir, Incremental: true, TempDir: tmp})
		if err != nil {
			t.Fatal(err)
		}
		if i == 1 && !res.Patched {
			t.Fatalf("not patched: %s", res.FullReason)
		}
		if _, code := e.run(out); code != ret {
			t.Fatalf("exit %d, want %d", code, ret)
		}
	}
}
