package traits

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"cmd/compile/internal/rust/ty"
)

// A scenario is a world of declarations plus checks against the solver.
// Every check carries Rust code (rs) that real rustc must accept (or
// reject, if bad) for the expectation to hold; TestWriteRustValidation
// writes them to testdata/rs and testdata/check_rustc.sh compiles them.
type scenario struct {
	name   string
	decls  string
	checks []ck
	// setup declares extra named types (closures, opaque types) that
	// the decls language cannot express.
	setup func(w *world)
	// declsBad: the declarations themselves must be rejected by rustc
	// (overlapping impls); checks then need no Rust code.
	declsBad bool
}

type ck struct {
	op   string // sel eval norm nerase ful
	post bool   // PostAnalysis typing mode
	fn   string // fn item whose param env is used
	q    []string
	want string
	// view is the crate view the check runs in ("" whole program,
	// "local", "down"; see world.viewNamed).
	view string
	rs   string // Rust items validating the expectation
	bad  bool   // rs must be rejected by rustc
}

func sel(fn, goal, want, rs string) ck {
	return ck{op: "sel", fn: fn, q: []string{goal}, want: want, rs: rs}
}
func ev(fn, goal, want, rs string) ck {
	return ck{op: "eval", fn: fn, q: []string{goal}, want: want, rs: rs}
}
func nm(fn, t, want, rs string) ck { return ck{op: "norm", fn: fn, q: []string{t}, want: want, rs: rs} }
func nmPost(fn, t, want, rs string) ck {
	return ck{op: "norm", post: true, fn: fn, q: []string{t}, want: want, rs: rs}
}
func nerase(fn, t, want, rs string) ck {
	return ck{op: "nerase", post: true, fn: fn, q: []string{t}, want: want, rs: rs}
}
func ful(fn, want, rs string, goals ...string) ck {
	return ck{op: "ful", fn: fn, q: goals, want: want, rs: rs}
}

// ovl checks OverlappingImpls on two impls (by index) in mode
// OverlapWithNegative.
func ovl(impl1, impl2, want, rs string) ck {
	return ck{op: "overlap", q: []string{impl1, impl2}, want: want, rs: rs}
}

// in runs the check in a crate view; its Rust validation then sees only
// the declarations visible in that view.
func (c ck) in(view string) ck { c.view = view; return c }

// bad marks the check's Rust code as expected to fail to compile.
func (c ck) bad_() ck { c.bad = true; return c }

func runScenario(t *testing.T, s scenario) {
	t.Helper()
	decls, _ := splitInnerAttrs(s.decls)
	w := newWorld(t, decls)
	if s.setup != nil {
		s.setup(w)
	}
	for i, c := range s.checks {
		mode := typeckMode
		if c.post {
			mode = ty.PostAnalysis
		}
		mode = mode.WithView(w.viewNamed(c.view))
		var got string
		// gotTy is the result type of norm/nerase checks, compared by
		// identity with want parsed in the same scope.
		var gotTy *ty.Ty
		isTy := false
		// matched is set by checks that compare types by identity.
		matched := false
		func() {
			defer func() {
				if r := recover(); r != nil {
					got = fmt.Sprintf("panic: %v", r)
				}
			}()
			switch c.op {
			case "sel":
				got, _, _ = w.selectIn(mode, c.fn, c.q[0])
				matched = w.sameImplSource(c.fn, got, c.want)
			case "eval":
				got = w.evaluate(mode, c.fn, c.q[0])
			case "norm", "nerase":
				if c.op == "norm" {
					gotTy = w.normalize(mode, c.fn, c.q[0])
				} else {
					gotTy = w.normalizeErasing(mode, c.fn, c.q[0])
				}
				isTy = true
				got = "error"
				if gotTy != nil {
					got = w.show(gotTy)
				}
			case "ful":
				r, infcx, vars := w.fulfill(mode, c.fn, c.q...)
				got = r
				matched = w.sameFulfillment(c.fn, r, infcx, vars, c.want)
				for k := 0; k < len(vars); k++ {
					if v, ok := vars[k]; ok {
						got += fmt.Sprintf(" ?%d=%s", k, w.show(resolve(infcx, v)))
					}
				}
			case "overlap":
				var a, b int
				fmt.Sscan(c.q[0], &a)
				fmt.Sscan(c.q[1], &b)
				r, ok := OverlappingImpls(w.tcx, w.implOrder[a], w.implOrder[b], OverlapWithNegative)
				if !ok {
					got = "none"
				} else {
					got = "overlap " + w.show(r.Impl.SelfTy)
				}
			default:
				t.Fatalf("unknown op %s", c.op)
			}
		}()
		if strings.HasPrefix(c.want, "panic: ") && strings.HasPrefix(got, c.want) {
			continue
		}
		if matched {
			continue
		}
		if isTy || c.op == "sel" || c.op == "ful" {
			if isTy && !strings.HasPrefix(got, "panic: ") && w.sameTy(c.fn, gotTy, c.want) {
				continue
			}
			t.Errorf("%s check %d (%s %v in %q): got %q, want %q", s.name, i, c.op, c.q, c.fn, got, c.want)
			continue
		}
		if got != c.want {
			t.Errorf("%s check %d (%s %v in %q): got %q, want %q", s.name, i, c.op, c.q, c.fn, got, c.want)
		}
	}
}

// ---- rustc validation files ----

const rsHeader = `#![feature(unsize, coerce_unsized, discriminant_kind, ptr_metadata, tuple_trait, auto_traits,
    negative_impls, marker_trait_attr, unboxed_closures, fn_traits,
    coroutines, coroutine_trait, rustc_attrs, fn_static)]
#![allow(incomplete_features, dead_code, unused, internal_features, non_camel_case_types)]
use std::marker::{PhantomData, Unsize, DiscriminantKind, Tuple};
use std::ops::{CoerceUnsized, Coroutine, FnPtr};
use std::ptr::{Pointee, DynMetadata};
use std::future::Future;
use std::mem::ManuallyDrop;
`

var fnDeclRe = regexp.MustCompile(`(?m)^(\s*(?:pub\s+)?fn\s[^;{]*);`)

// rustDecls turns DSL declarations into Rust: free fn declarations get a
// diverging body.
func rustDecls(decls string) string {
	out := []string{}
	depth := 0
	for _, line := range strings.Split(decls, "\n") {
		if depth == 0 && fnDeclRe.MatchString(line) {
			line = fnDeclRe.ReplaceAllString(line, "$1 { loop {} }")
		}
		depth += strings.Count(line, "{") - strings.Count(line, "}")
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}

// splitInnerAttrs moves `#![...]` lines of decls to a separate header.
func splitInnerAttrs(decls string) (rest, inner string) {
	var r []string
	for _, l := range strings.Split(decls, "\n") {
		if strings.HasPrefix(strings.TrimSpace(l), "#![") {
			inner += strings.TrimSpace(l) + "\n"
			continue
		}
		r = append(r, l)
	}
	return strings.Join(r, "\n"), inner
}

func writeRust(t *testing.T, dir string, idx int, s scenario) {
	base := fmt.Sprintf("%03d_%s", idx, s.name)
	rsHeader := rsHeader
	if strings.Contains(s.decls, "default ") {
		rsHeader = "#![feature(specialization)]\n" + rsHeader
	}
	decls, inner := splitInnerAttrs(s.decls)
	rsHeader = inner + rsHeader
	s.decls = decls
	if s.declsBad {
		f := rsHeader + rustDecls(s.decls) + "\n"
		if err := os.WriteFile(filepath.Join(dir, base+"_bad0.rs"), []byte(f), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	// Checks in the "local" view see the declarations without the
	// downstream crate's items; the other views see a single crate holding
	// everything (rustc's view of the downstream crate).
	declsIn := func(view string) string {
		var out []string
		for _, l := range strings.Split(s.decls, "\n") {
			if strings.Contains(l, downAttr) {
				if view == "local" {
					continue
				}
				l = strings.ReplaceAll(l, downAttr, "")
			}
			out = append(out, l)
		}
		return rustDecls(strings.Join(out, "\n"))
	}
	good := map[string]*strings.Builder{}
	nbad := 0
	for i, c := range s.checks {
		if c.rs == "" {
			t.Errorf("%s check %d has no Rust validation", s.name, i)
			continue
		}
		suffix := ""
		if c.view == "local" {
			suffix = "_local"
		}
		if c.bad {
			f := rsHeader + declsIn(c.view) + "\nmod check {\n    use super::*;\n    " + c.rs + "\n}\n"
			if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("%s%s_bad%d.rs", base, suffix, nbad)), []byte(f), 0o644); err != nil {
				t.Fatal(err)
			}
			nbad++
			continue
		}
		g := good[suffix]
		if g == nil {
			g = &strings.Builder{}
			g.WriteString(rsHeader)
			g.WriteString(declsIn(c.view))
			g.WriteString("\n")
			good[suffix] = g
		}
		fmt.Fprintf(g, "mod check_%d {\n    use super::*;\n    %s\n}\n", i, c.rs)
	}
	if len(good) == 0 {
		good[""] = &strings.Builder{}
		good[""].WriteString(rsHeader + declsIn("") + "\n")
	}
	for suffix, g := range good {
		if err := os.WriteFile(filepath.Join(dir, base+suffix+"_ok.rs"), []byte(g.String()), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// downAttr marks a declaration of the downstream crate.
const downAttr = `#[crate = "down"]`

// TestWriteRustValidation regenerates testdata/rs (run with
// TRAITS_WRITE_RS=1; then run testdata/check_rustc.sh).
func TestWriteRustValidation(t *testing.T) {
	if os.Getenv("TRAITS_WRITE_RS") == "" {
		t.Skip("set TRAITS_WRITE_RS=1 to regenerate testdata/rs")
	}
	dir := filepath.Join("testdata", "rs")
	os.RemoveAll(dir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for i, s := range allScenarios() {
		writeRust(t, dir, i, s)
	}
}

func TestScenarios(t *testing.T) {
	for _, s := range allScenarios() {
		s := s
		t.Run(s.name, func(t *testing.T) {
			t.Parallel()
			runScenario(t, s)
		})
	}
}

func TestScenarioCount(t *testing.T) {
	n := 0
	for _, s := range allScenarios() {
		n += len(s.checks)
	}
	if n < 120 {
		t.Errorf("only %d scenario checks", n)
	}
	t.Logf("%d scenario checks", n)
}
