package linker

import (
	"errors"
	"os"
	"strings"
	"testing"

	"cmd/compile/internal/rust/backend"
)

// TestUnitsInput links code handed over as backend units (no object
// file): a main function with call-frame information that prints a string
// datum through puts and calls a C function that unwinds through it.
func TestUnitsInput(t *testing.T) {
	e := newEnv(t)
	helper := e.compile("helper.c", `
#include <stdio.h>
#include <unwind.h>
static _Unwind_Reason_Code count(struct _Unwind_Context *c, void *n) { (*(int *)n)++; return _URC_NO_REASON; }
int unwind_through_caller(void) {
	int n = 0;
	_Unwind_Reason_Code r = _Unwind_Backtrace(count, &n);
	printf("unwound to the end: %s, frames > 2: %s\n", r == _URC_END_OF_STACK ? "yes" : "no", n > 2 ? "yes" : "no");
	return 0;
}
`, "-fPIE")
	code := []byte{
		0x48, 0x83, 0xec, 0x08, // sub $8,%rsp
		0x48, 0x8d, 0x3d, 0, 0, 0, 0, // lea greeting(%rip),%rdi
		0xe8, 0, 0, 0, 0, // call puts@PLT
		0xe8, 0, 0, 0, 0, // call unwind_through_caller@PLT
		0x48, 0x83, 0xc4, 0x08, // add $8,%rsp
		0xb8, 5, 0, 0, 0, // mov $5,%eax
		0xc3, // ret
	}
	cfi := []byte{
		0x44, 0x0e, 0x10, // advance 4; def_cfa_offset 16
		0x54, 0x0e, 0x08, // advance 20; def_cfa_offset 8
	}
	units := []*backend.Unit{
		{Name: "main", Kind: backend.UnitFunc, Linkage: backend.Global, Align: 16, Bytes: code, Size: uint64(len(code)), CFI: cfi,
			Relocs: []backend.Reloc{
				{Off: 7, Type: backend.RelocPC32, Target: "greeting", Addend: -4},
				{Off: 12, Type: backend.RelocPLT32, Target: "puts", Addend: -4},
				{Off: 17, Type: backend.RelocPLT32, Target: "unwind_through_caller", Addend: -4},
			}},
		{Name: "greeting", Kind: backend.UnitData, Linkage: backend.Local, Align: 1, Bytes: []byte("hello from units\x00"), Size: 17},
	}
	out := e.path("prog")
	if _, err := Link(Config{Args: []string{helper, "-o", out}, Dir: e.dir, Units: units}); err != nil {
		t.Fatal(err)
	}
	got, code2 := e.run(out)
	if want := "hello from units\nunwound to the end: yes, frames > 2: yes\n"; got != want || code2 != 5 {
		t.Fatalf("exit %d, output:\n%s\nwant:\n%s", code2, got, want)
	}
	// An incremental relink with one unit changed patches the output.
	if _, err := Link(Config{Args: []string{helper, "-o", out}, Dir: e.dir, Units: units, Incremental: true}); err != nil {
		t.Fatal(err)
	}
	units[1] = &backend.Unit{Name: "greeting", Kind: backend.UnitData, Linkage: backend.Local, Align: 1, Bytes: []byte("hello again, from patched units\x00"), Size: 32}
	res, err := Link(Config{Args: []string{helper, "-o", out}, Dir: e.dir, Units: units, Incremental: true})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Patched {
		t.Fatalf("not patched: %s", res.FullReason)
	}
	if err := verifyPatchedUnits([]string{helper, "-o", out}, e.dir, units); err != nil {
		t.Fatal(err)
	}
	if got, _ := e.run(out); got != "hello again, from patched units\nunwound to the end: yes, frames > 2: yes\n" {
		t.Fatalf("patched output:\n%s", got)
	}
	// A delta names only the changed unit.
	units[1] = &backend.Unit{Name: "greeting", Kind: backend.UnitData, Linkage: backend.Local, Align: 1, Bytes: []byte("delta\x00"), Size: 6}
	all := func() ([]*backend.Unit, error) { return units, nil }
	res, err = Link(Config{Args: []string{helper, "-o", out}, Dir: e.dir, Incremental: true,
		Delta: &Delta{Upsert: []*backend.Unit{units[1]}}, AllUnits: all})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Patched {
		t.Fatalf("delta not patched: %s", res.FullReason)
	}
	if err := verifyPatchedUnits([]string{helper, "-o", out}, e.dir, units); err != nil {
		t.Fatal(err)
	}
	if got, _ := e.run(out); got != "delta\nunwound to the end: yes, frames > 2: yes\n" {
		t.Fatalf("delta output:\n%s", got)
	}
	// A changed command line falls back to a full link with all units.
	res, err = Link(Config{Args: []string{helper, "-Wl,-z,now", "-o", out}, Dir: e.dir, Incremental: true,
		Delta: &Delta{Upsert: []*backend.Unit{units[1]}}, AllUnits: all})
	if err != nil {
		t.Fatal(err)
	}
	if res.Patched {
		t.Fatal("patched across a command-line change")
	}
	if got, _ := e.run(out); got != "delta\nunwound to the end: yes, frames > 2: yes\n" {
		t.Fatalf("full-link output:\n%s", got)
	}
}

// TestUndefinedPerUnit reports every undefined reference of an image link
// with `-z defs` by unit, except the allowed imports.
func TestUndefinedPerUnit(t *testing.T) {
	e := newEnv(t)
	call := func(name, target string) *backend.Unit {
		code := []byte{0xe8, 0, 0, 0, 0, 0xc3}
		return &backend.Unit{Name: name, Kind: backend.UnitFunc, Linkage: backend.Global, Align: 16, Bytes: code, Size: 6,
			Relocs: []backend.Reloc{{Off: 1, Type: backend.RelocPLT32, Target: target, Addend: -4}}}
	}
	units := []*backend.Unit{call("a", "excluded_one"), call("b", "excluded_two"), call("c", "__rust_alloc"), call("d", "puts")}
	_, err := Link(Config{Args: []string{"-shared", "-Wl,-z,defs", "-o", e.path("libimage.so")}, Dir: e.dir, Units: units,
		AllowUndefined: []string{"__rust_*"}})
	var le *LinkError
	if !errors.As(err, &le) {
		t.Fatalf("got %v, want a LinkError", err)
	}
	want := []UndefinedRef{{Symbol: "excluded_one", Unit: "a", Input: unitsObjectName}, {Symbol: "excluded_two", Unit: "b", Input: unitsObjectName}}
	if len(le.Undefined) != len(want) || le.Undefined[0] != want[0] || le.Undefined[1] != want[1] {
		t.Fatalf("undefined = %+v, want %+v", le.Undefined, want)
	}
}

// TestSharedLibraryUndefined rejects an executable whose project library
// needs a symbol nothing provides (as --no-allow-shlib-undefined), and
// CheckLoadable agrees with the loader.
func TestSharedLibraryUndefined(t *testing.T) {
	e := newEnv(t)
	so := e.compile("so.c", `int provided_by_exe(void); int nobody_defines(void);
int lib_fn(int x) { return x ? provided_by_exe() : nobody_defines(); }`, "-fPIC")
	e.link(e.path("libproj.so"), "-shared", so)
	main := e.compile("main.c", `int lib_fn(int); int provided_by_exe(void) { return 3; } int main(void) { return lib_fn(1); }`, "-fPIE")
	_, err := Link(Config{Args: []string{main, e.path("libproj.so"), "-Wl,-rpath," + e.dir, "-o", e.path("prog")}, Dir: e.dir})
	var le *LinkError
	if !errors.As(err, &le) || len(le.Undefined) != 1 || le.Undefined[0].Symbol != "nobody_defines" {
		t.Fatalf("got %v, want undefined nobody_defines", err)
	}
	// The library completed: links, loads and runs.
	so2 := e.compile("so2.c", `int provided_by_exe(void);
int lib_fn(int x) { return x ? provided_by_exe() : 0; }`, "-fPIC")
	e.link(e.path("libproj.so"), "-shared", so2)
	if _, err := Link(Config{Args: []string{main, e.path("libproj.so"), "-Wl,-rpath," + e.dir, "-o", e.path("prog")}, Dir: e.dir}); err != nil {
		t.Fatal(err)
	}
	if err := CheckLoadable(e.path("prog")); err != nil {
		t.Fatal(err)
	}
	if _, code := e.run(e.path("prog")); code != 3 {
		t.Fatalf("exit %d", code)
	}
	// The original library swapped in behind its back: not loadable.
	e.link(e.path("libproj.so"), "-shared", so)
	if err := CheckLoadable(e.path("prog")); err == nil || !strings.Contains(err.Error(), "nobody_defines") {
		t.Fatalf("CheckLoadable = %v, want undefined nobody_defines", err)
	}
	os.Remove(e.path("libproj.so"))
	if err := CheckLoadable(e.path("prog")); err == nil || !strings.Contains(err.Error(), "libproj.so") {
		t.Fatalf("CheckLoadable = %v, want missing libproj.so", err)
	}
}
