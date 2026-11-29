package compute

import (
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"cmd/compile/internal/rust/layout"
)

var update = flag.Bool("update", false, "regenerate testdata/*.expected with the real rustc ($TC)")

func rustcPath(t *testing.T) string {
	tc := os.Getenv("TC")
	if tc == "" {
		tc = filepath.Join(os.Getenv("HOME"), ".rustup/toolchains/nightly-2026-11-08-x86_64-unknown-linux-gnu")
	}
	return filepath.Join(tc, "bin/rustc")
}

var locRE = regexp.MustCompile(`^\s*--> layouts\.rs:(\d+):`)

// convertRustcLayoutDump turns rustc's `#[rustc_dump_layout(debug)]`
// diagnostics into "@@ <line> <type>" headers followed by the layout,
// dropping randomization_seed.
func convertRustcLayoutDump(stderr string) string {
	var out strings.Builder
	lines := strings.Split(stderr, "\n")
	for i := 0; i < len(lines); i++ {
		l := lines[i]
		if !strings.HasPrefix(l, "error: layout_of(") {
			continue
		}
		eq := strings.Index(l, ") = ")
		tyName := l[len("error: layout_of("):eq]
		block := []string{l[eq+4:]}
		for i++; lines[i] != "       }"; i++ {
			s := lines[i][7:]
			if strings.Contains(s, "randomization_seed:") {
				continue
			}
			block = append(block, s)
		}
		block = append(block, "}")
		for ; !locRE.MatchString(lines[i]); i++ {
		}
		line := locRE.FindStringSubmatch(lines[i])[1]
		fmt.Fprintf(&out, "@@ %s %s\n%s\n", line, tyName, strings.Join(block, "\n"))
	}
	return out.String()
}

func parseExpected(s string) map[int]string {
	m := map[int]string{}
	parts := strings.Split(s, "@@ ")
	for _, p := range parts[1:] {
		nl := strings.IndexByte(p, '\n')
		hdr := strings.Fields(p[:nl])
		n, _ := strconv.Atoi(hdr[0])
		m[n] = strings.TrimSuffix(p[nl+1:], "\n")
	}
	return m
}

// TestLayoutsAgainstRustc lays out every type marked
// #[rustc_dump_layout(debug)] in testdata/layouts.rs and compares the full
// layout (size, align, backend repr with valid ranges, field offsets and
// memory order, niche, variants, tag encoding, repr flags) with rustc's
// dump in testdata/layouts.expected. Regenerate the expectation with
// `go test -run TestLayoutsAgainstRustc -update`.
func TestLayoutsAgainstRustc(t *testing.T) {
	src := mustRead(t, "testdata/layouts.rs")
	if *update {
		cmd := exec.Command(rustcPath(t), "--edition", "2024", "--crate-type", "lib", "--emit=metadata",
			"-o", filepath.Join(t.TempDir(), "x.rmeta"), "layouts.rs")
		cmd.Dir = "testdata"
		outb, _ := cmd.CombinedOutput()
		if err := os.WriteFile("testdata/layouts.expected", []byte(convertRustcLayoutDump(string(outb))), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want := parseExpected(mustRead(t, "testdata/layouts.expected"))
	e := newTestEnv(t, mustRead(t, "testdata/prelude.rs"))
	items := rsParse(src)
	e.addItems(items)
	n, bad := 0, 0
	for _, it := range items {
		if !it.dump {
			continue
		}
		n++
		w, ok := want[it.line]
		if !ok {
			t.Errorf("line %d (%s): no rustc expectation", it.line, it.name)
			bad++
			continue
		}
		l, err, ice := e.layoutOf(e.itemTy(it))
		var got string
		switch {
		case ice != "":
			got = "ICE: " + ice
		case err != nil:
			got = "Err: " + err.Error()
		default:
			got = layout.DebugString(l.LayoutData)
		}
		if got != w {
			bad++
			t.Errorf("line %d (%s):\n%s", it.line, it.name, firstDiff(w, got))
		}
	}
	if n < 250 || len(want) != n {
		t.Errorf("%d dump items, %d expectations", n, len(want))
	}
	t.Logf("%d layouts compared, %d mismatches", n, bad)
}

func firstDiff(want, got string) string {
	wl, gl := strings.Split(want, "\n"), strings.Split(got, "\n")
	for i := 0; i < len(wl) || i < len(gl); i++ {
		var a, b string
		if i < len(wl) {
			a = wl[i]
		}
		if i < len(gl) {
			b = gl[i]
		}
		if a != b {
			lo := max(0, i-3)
			ctx := strings.Join(wl[lo:min(i, len(wl))], "\n")
			return fmt.Sprintf("context:\n%s\nwant line %d: %q\n got line %d: %q", ctx, i+1, a, i+1, b)
		}
	}
	return ""
}
