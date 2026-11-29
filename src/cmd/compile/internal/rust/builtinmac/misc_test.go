package builtinmac

import (
	"path/filepath"
	"testing"
)

// goldenFiles lists testdata/<area>/*.rs.
func goldenFiles(t *testing.T, area string) []string {
	t.Helper()
	m, err := filepath.Glob(filepath.Join("testdata", area, "*.rs"))
	if err != nil || len(m) == 0 {
		t.Fatalf("no test files in testdata/%s", area)
	}
	for i := range m {
		m[i], _ = filepath.Rel("testdata", m[i])
	}
	return m
}

func TestGoldenMisc(t *testing.T) {
	for _, f := range goldenFiles(t, "misc") {
		t.Run(f, func(t *testing.T) { runGolden(t, f, nil) })
	}
}

func TestGoldenPrelude(t *testing.T) {
	for _, f := range goldenFiles(t, "prelude") {
		t.Run(f, func(t *testing.T) { runGolden(t, f, nil) })
	}
}

func TestGoldenHarness(t *testing.T) {
	for _, f := range goldenFiles(t, "harness") {
		t.Run(f, func(t *testing.T) { runGolden(t, f, nil) })
	}
}

func TestGoldenAlloc(t *testing.T) {
	for _, f := range goldenFiles(t, "alloc") {
		t.Run(f, func(t *testing.T) { runGolden(t, f, nil) })
	}
}

func TestGoldenProcMacro(t *testing.T) {
	for _, f := range goldenFiles(t, "procmacro") {
		t.Run(f, func(t *testing.T) { runGolden(t, f, nil) })
	}
}

func TestGoldenEii(t *testing.T) {
	for _, f := range goldenFiles(t, "eii") {
		t.Run(f, func(t *testing.T) { runGolden(t, f, nil) })
	}
}
