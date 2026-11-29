package syntax

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"cmd/compile/internal/rust/base"
)

type skelResult struct {
	skel    [16]byte
	anchors []uint32
	bodies  []BodyHash
}

func skeletonOf(t *testing.T, src string) skelResult {
	t.Helper()
	sm := base.NewSourceMap()
	sm.AddFile("pad.rs", []byte(strings.Repeat("x", 100)), 0, base.Edition2024)
	f := sm.AddFile("skel.rs", []byte(src), 0, base.Edition2024)
	c, err := ParseFileSkeleton(NewParseSess(sm), f)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	h, anchors := SkeletonHash(c, f)
	return skelResult{h, anchors, BodyHashes(c, f)}
}

const skelBase = `//! docs
#![allow(dead_code)]
use std::fmt;
/// S
pub struct S { a: u8 }
impl S {
    pub fn new() -> S { S { a: 1 } }
    const K: u8 = 1 + 2;
    fn get(&self) -> u8 { self.a }
}
fn helper(x: u8) -> u8 {
    let y = x * 2;
    y + 1
}
static T: [u8; 2] = [1, 2];
fn eager() { impl fmt::Debug for S { fn fmt(&self, f: &mut fmt::Formatter) -> fmt::Result { Ok(()) } } }
mod m { pub fn inner() -> u32 { 7 } }
`

func TestSkeletonHash(t *testing.T) {
	base0 := skeletonOf(t, skelBase)
	names := []string{"new", "K", "get", "helper", "T", "fmt", "inner"}
	_ = names
	if len(base0.bodies) != 6 {
		t.Fatalf("%d lazy bodies, want 6 (new, K, get, helper, T, inner)", len(base0.bodies))
	}
	for i, b := range base0.bodies {
		if b.Ordinal != i || b.Anchor < 0 || b.Lo >= b.Hi || base0.anchors[b.Anchor] > b.Lo {
			t.Errorf("body %d: %+v", i, b)
		}
	}
	// diffBodies returns the ordinals whose hashes differ.
	diffBodies := func(a, b skelResult) []int {
		if len(a.bodies) != len(b.bodies) {
			return []int{-1}
		}
		var d []int
		for i := range a.bodies {
			if a.bodies[i].Hash != b.bodies[i].Hash {
				d = append(d, i)
			}
		}
		return d
	}
	cases := []struct {
		name, old, new string
		skelSame       bool
		bodies         []int // changed bodies when the skeleton is unchanged
	}{
		{"insert statement", "let y = x * 2;", "let y = x * 2; let z = y;", true, []int{3}},
		{"literal edit, same length", "S { a: 1 }", "S { a: 2 }", true, []int{0}},
		{"initializer longer", "1 + 2;", "1 + 2 + 300;", true, []int{1}},
		{"whitespace in a body", "{ self.a }", "{  self.a }", true, []int{2}},
		{"lines added in a body", "y + 1\n}", "\n\n\ny + 1\n}", true, []int{3}},
		{"nested module body", "{ 7 }", "{ 7 + 1 }", true, []int{5}},
		{"signature edit", "fn helper(x: u8)", "fn helper(x: u16)", false, nil},
		{"whitespace in a signature", "fn helper(x: u8)", "fn helper( x: u8)", false, nil},
		{"eager body edit", "Ok(()) }", "Ok(())  }", false, nil},
		{"body becomes eager", "y + 1\n}", "struct Q; impl Q {} y + 1\n}", false, nil},
		{"item added", "static T", "fn added() {}\nstatic T", false, nil},
		{"doc comment edit", "/// S\n", "/// S2\n", false, nil},
	}
	for _, c := range cases {
		if !strings.Contains(skelBase, c.old) {
			t.Fatalf("%s: %q not in source", c.name, c.old)
		}
		got := skeletonOf(t, strings.Replace(skelBase, c.old, c.new, 1))
		if (got.skel == base0.skel) != c.skelSame {
			t.Errorf("%s: skeleton hash unchanged = %v, want %v", c.name, got.skel == base0.skel, c.skelSame)
			continue
		}
		if c.skelSame {
			if d := diffBodies(base0, got); !slicesEqual(d, c.bodies) {
				t.Errorf("%s: changed bodies %v, want %v", c.name, d, c.bodies)
			}
			if len(got.anchors) != len(base0.anchors) {
				t.Errorf("%s: anchor count changed", c.name)
			}
		}
	}
	// Moving the whole file in the source map changes nothing.
	sm := base.NewSourceMap()
	f := sm.AddFile("skel.rs", []byte(skelBase), 0, base.Edition2024)
	c, _ := ParseFileSkeleton(NewParseSess(sm), f)
	if h, _ := SkeletonHash(c, f); h != base0.skel {
		t.Errorf("skeleton hash depends on the file's global position")
	}
}

func slicesEqual(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// TestSkeletonHashCorpus computes skeleton and body hashes of every file
// of a corpus (default: the sysroot's core, alloc, std) and checks that a
// body-only edit (a statement prepended to every lazy fn body) leaves
// every skeleton hash unchanged. Opt-in: RUST_SKELETON_CORPUS=1 or dirs.
func TestSkeletonHashCorpus(t *testing.T) {
	v := os.Getenv("RUST_SKELETON_CORPUS")
	if v == "" {
		t.Skip("set RUST_SKELETON_CORPUS=1 or a ':'-separated directory list")
	}
	dirs := strings.Split(v, ":")
	if v == "1" {
		home, _ := os.UserHomeDir()
		lib := filepath.Join(home, ".rustup/toolchains/nightly-2026-11-08-x86_64-unknown-linux-gnu/lib/rustlib/src/rust/library")
		dirs = []string{lib + "/core", lib + "/alloc", lib + "/std"}
	}
	cache := &editionCache{m: map[string]base.Edition{}}
	files, bodies, failed := 0, 0, 0
	for _, d := range dirs {
		filepath.WalkDir(d, func(p string, de fs.DirEntry, err error) error {
			if err != nil || de.IsDir() || !strings.HasSuffix(p, ".rs") {
				return nil
			}
			src, err := os.ReadFile(p)
			if err != nil {
				return nil
			}
			ed := cache.edition(filepath.Dir(p))
			parse := func(src []byte) (*Crate, *base.SourceFile, bool) {
				sm := base.NewSourceMap()
				f := sm.AddFile(p, src, 0, ed)
				c, err := ParseFileSkeleton(NewParseSess(sm), f)
				return c, f, err == nil
			}
			c, f, ok := parse(src)
			if !ok {
				failed++
				return nil
			}
			h, _ := SkeletonHash(c, f)
			bs := BodyHashes(c, f)
			files++
			bodies += len(bs)
			// Prepend `let _ = 0;` to every lazy fn body.
			var out []byte
			last := 0
			for _, b := range bs {
				if b.Lazy.Group == nil || b.Lazy.Prescan.Class != BodyLazy {
					continue
				}
				open := int(b.Lo) + 1
				out = append(out, src[last:open]...)
				out = append(out, " let _ = 0; "...)
				last = open
			}
			out = append(out, src[last:]...)
			c2, f2, ok := parse(out)
			if !ok {
				t.Errorf("%s: edited file does not parse", p)
				return nil
			}
			if h2, _ := SkeletonHash(c2, f2); h2 != h {
				t.Errorf("%s: body-only edit changed the skeleton hash", p)
			}
			return nil
		})
	}
	t.Logf("%d files (%d unparsed), %d lazy bodies", files, failed, bodies)
}
