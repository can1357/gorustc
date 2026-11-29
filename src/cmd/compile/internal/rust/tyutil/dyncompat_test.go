package tyutil

import (
	"strings"
	"testing"
)

// TestDynCompatibleAgainstRustc compares IsDynCompatible with the traits
// the real rustc rejects as `dyn T` (testdata/dyncompat.out).
func TestDynCompatibleAgainstRustc(t *testing.T) {
	w := newWorld(t, crateSrc{"app", readTestdata(t, "dyncompat.rs")})
	lines := strings.Split(strings.TrimSpace(readTestdata(t, "dyncompat.out")), "\n")
	if len(lines) < 40 {
		t.Fatalf("only %d traits", len(lines))
	}
	for _, l := range lines {
		name, want, _ := strings.Cut(l, " ")
		if got := w.tcx.IsDynCompatible(w.def(name)); got != (want == "true") {
			t.Errorf("IsDynCompatible(%s) = %v, rustc says %s", name, got, want)
		}
	}
}

func TestVtableSafeMethods(t *testing.T) {
	w := newWorld(t, crateSrc{"app", readTestdata(t, "dyncompat.rs")})
	tcx := w.tcx
	for _, c := range []struct {
		trait, method string
		want          bool
	}{
		{"T2", "f", true},
		{"T4", "new", false},
		{"T4", "f", true},
		{"T6", "f", false},
		{"T21", "f", true},
		{"T23", "f", true},
		{"T24", "f", false},
		{"T25", "f", true},
		{"T32", "f", false},
		{"T32", "g", false},
	} {
		m := w.item(w.def(c.trait), c.method)
		if got := tcx.IsVtableSafeMethod(m); got != c.want {
			t.Errorf("IsVtableSafeMethod(%s::%s) = %v, want %v", c.trait, c.method, got, c.want)
		}
	}
	if !tcx.GenericsRequireSizedSelf(w.def("T14")) || tcx.GenericsRequireSizedSelf(w.def("T2")) {
		t.Error("GenericsRequireSizedSelf")
	}
}
