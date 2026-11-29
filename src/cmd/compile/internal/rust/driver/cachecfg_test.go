package driver

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"cmd/compile/internal/rust/session"
)

func TestLinkStdRule(t *testing.T) {
	cases := []struct {
		args []string
		kind session.CrateType
		want session.LinkStdMode
	}{
		{nil, session.CrateBin, session.LinkStdDynamic},
		{[]string{"-O"}, session.CrateBin, session.LinkStdStatic},
		{[]string{"-C", "opt-level=1"}, session.CrateCdylib, session.LinkStdStatic},
		{nil, session.CrateStaticlib, session.LinkStdStatic},
		{[]string{"-Z", "gorustc-link=dynamic"}, session.CrateStaticlib, session.LinkStdStatic},
		{[]string{"-O", "-C", "prefer-dynamic"}, session.CrateBin, session.LinkStdDynamic},
		{[]string{"-C", "prefer-dynamic=no"}, session.CrateBin, session.LinkStdStatic},
		{[]string{"-O", "-Z", "gorustc-link=dynamic", "-C", "prefer-dynamic=no"}, session.CrateBin, session.LinkStdDynamic},
		{[]string{"-Z", "gorustc-link=static"}, session.CrateBin, session.LinkStdStatic},
	}
	for _, c := range cases {
		inv, err := ParseArgs(append(append([]string{}, c.args...), "x.rs"))
		if err != nil {
			t.Fatal(err)
		}
		opt, _ := inv.optLevel()
		if got := inv.linkStd(c.kind, opt); got != c.want {
			t.Errorf("%v kind %d: %v, want %v", c.args, c.kind, got, c.want)
		}
	}
	if _, err := ParseArgs([]string{"-Z", "gorustc-link=maybe", "x.rs"}); err == nil {
		t.Errorf("bad -Z gorustc-link accepted")
	}
}

func TestCacheOptions(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	out := filepath.Join(target, "debug", "deps")
	os.MkdirAll(out, 0o777)
	os.WriteFile(filepath.Join(target, "CACHEDIR.TAG"), []byte("Signature: 8a477f597d28d172789f06886806bc55\n"), 0o666)
	env := func(kv ...string) func(string) (string, bool) {
		m := map[string]string{"XDG_CACHE_HOME": filepath.Join(dir, "xdg")}
		for i := 0; i < len(kv); i += 2 {
			m[kv[i]] = kv[i+1]
		}
		return func(k string) (string, bool) { v, ok := m[k]; return v, ok }
	}
	if o, _ := cacheOptions(env(), out, false); o.Mode != defaultCacheMode {
		t.Errorf("default mode %v", o.Mode)
	}
	o, err := cacheOptions(env("GORUSTC_CACHE", "on"), out, false)
	if err != nil || o.Mode != session.CacheOn || o.Dir != filepath.Join(target, "gorustc-cache") || o.Stats {
		t.Errorf("cargo target dir: %+v %v", o, err)
	}
	o, _ = cacheOptions(env("GORUSTC_CACHE", "on", "GORUSTC_CACHE_DIR", "/elsewhere", "GORUSTC_CACHE_STATS", "1"), out, false)
	if o.Dir != "/elsewhere" || !o.Stats {
		t.Errorf("override: %+v", o)
	}
	o, _ = cacheOptions(env("GORUSTC_CACHE", "off"), out, true)
	if o.Mode != session.CacheOff || o.Dir != "" || !o.Stats {
		t.Errorf("off: %+v", o)
	}
	o, _ = cacheOptions(env("GORUSTC_CACHE", "verify=0.25"), out, false)
	if o.Mode != session.CacheVerify || o.VerifyRate != 0.25 {
		t.Errorf("verify: %+v", o)
	}
	o, _ = cacheOptions(env("GORUSTC_CACHE", "verify"), out, false)
	if o.Mode != session.CacheVerify || o.VerifyRate != 1 {
		t.Errorf("verify: %+v", o)
	}
	for _, bad := range []string{"verify=0", "verify=2", "verify=x", "maybe"} {
		if _, err := cacheOptions(env("GORUSTC_CACHE", bad), out, false); err == nil {
			t.Errorf("GORUSTC_CACHE=%s accepted", bad)
		}
	}
	// Outside a cargo target dir: the per-user store.
	os.Setenv("XDG_CACHE_HOME", filepath.Join(dir, "xdg"))
	defer os.Unsetenv("XDG_CACHE_HOME")
	o, err = cacheOptions(env("GORUSTC_CACHE", "on"), dir, false)
	if err != nil || o.Dir != filepath.Join(dir, "xdg", "gorustc", "cache") {
		t.Errorf("per-user store: %+v %v", o, err)
	}
}

func TestIncrMode(t *testing.T) {
	for v, want := range map[string]session.IncrMode{"": session.IncrOff, "off": session.IncrOff, "on": session.IncrOn, "verify": session.IncrVerify} {
		m, err := incrMode(func(string) (string, bool) { return v, v != "" })
		if err != nil || m != want {
			t.Errorf("GORUSTC_INCR=%q: %v %v", v, m, err)
		}
	}
	if _, err := incrMode(func(string) (string, bool) { return "maybe", true }); err == nil {
		t.Errorf("bad GORUSTC_INCR accepted")
	}
}

func TestCacheKeySensitivity(t *testing.T) {
	mk := func(edit func(s *session.Session)) [32]byte {
		root := &session.Crate{Name: "app"}
		s := &session.Session{
			Graph: &session.Graph{Crates: []*session.Crate{root}},
			Opts:  session.Options{Kind: session.CrateBin, MirOptions: session.DefaultMirOptions(), ZFlags: map[string]string{}},
		}
		if edit != nil {
			edit(s)
		}
		return cacheKey(s, 7)
	}
	base := mk(nil)
	same := []func(s *session.Session){
		func(s *session.Session) { s.Opts.Output = "elsewhere" },
		func(s *session.Session) { s.Opts.LinkArgs = []string{"-fuse-ld=lld"} },
		func(s *session.Session) { s.Opts.Strip = "symbols" },
		func(s *session.Session) { s.Opts.ZFlags["threads"] = "8" },
		func(s *session.Session) { s.Opts.ZFlags["gorustc-time-passes"] = "" },
	}
	for i, e := range same {
		if mk(e) != base {
			t.Errorf("irrelevant change %d altered the key", i)
		}
	}
	diff := []func(s *session.Session){
		func(s *session.Session) { s.BuildID[0] = 1 },
		func(s *session.Session) { s.Opts.OptLevel = 1 },
		func(s *session.Session) { s.Opts.Panic = session.PanicUnwind },
		func(s *session.Session) { s.Opts.DebugInfo = 2 },
		func(s *session.Session) { s.Opts.LinkStd = session.LinkStdDynamic },
		func(s *session.Session) { s.Graph.Crates[0].OverflowChecks = true },
		func(s *session.Session) { s.Opts.MirOptLevel = 2 },
		func(s *session.Session) { s.Opts.ZFlags["share-generics"] = "yes" },
	}
	for i, e := range diff {
		if mk(e) == base {
			t.Errorf("codegen change %d left the key unchanged", i)
		}
	}
	s := &session.Session{Graph: &session.Graph{Crates: []*session.Crate{{}}}, Opts: session.Options{ZFlags: map[string]string{}}}
	if cacheKey(s, 1) == cacheKey(s, 2) {
		t.Errorf("cfg stamp not in the key")
	}
}

func TestLinkerChoice(t *testing.T) {
	for _, c := range []struct {
		prog string
		want bool
	}{{"cc", true}, {"/usr/bin/gcc-14", true}, {"clang-18", true}, {"x86_64-linux-gnu-gcc", true}, {"clang++", true},
		{"ld.lld", false}, {"rust-lld", false}, {"/opt/wrap.sh", false}, {"mold", false}} {
		if got := ccFlavourLinker(c.prog); got != c.want {
			t.Errorf("ccFlavourLinker(%q) = %v", c.prog, got)
		}
	}
	reason := func(env map[string]string, args ...string) string {
		inv, err := ParseArgs(append(args, "x.rs"))
		if err != nil {
			t.Fatal(err)
		}
		if err := inv.applyEnvOptions(func(k string) (string, bool) { v, ok := env[k]; return v, ok }); err != nil {
			t.Fatal(err)
		}
		return inv.externalLinkerReason()
	}
	if r := reason(nil); r != "" {
		t.Errorf("default: %q", r)
	}
	if r := reason(nil, "-C", "linker=clang"); r != "" {
		t.Errorf("clang: %q", r)
	}
	if r := reason(nil, "-C", "linker=/opt/wrap.sh"); r != "-C linker=/opt/wrap.sh" {
		t.Errorf("wrapper: %q", r)
	}
	if r := reason(map[string]string{"GORUSTC_LINKER": "cc"}); r != "GORUSTC_LINKER=cc" {
		t.Errorf("env: %q", r)
	}
	if r := reason(map[string]string{"GORUSTC_LINKER": "cc"}, "-Z", "gorustc-linker=internal"); r != "" {
		t.Errorf("flag over env: %q", r)
	}
	if r := reason(nil, "-Z", "gorustc-linker=cc"); r != "-Z gorustc-linker=cc" {
		t.Errorf("flag: %q", r)
	}
}

func TestExternCrateFlags(t *testing.T) {
	dir := t.TempDir()
	aux := filepath.Join(dir, "aux")
	os.MkdirAll(aux, 0o777)
	os.WriteFile(filepath.Join(aux, "libmylib.rlib"), nil, 0o666)
	os.WriteFile(filepath.Join(aux, "libother-1a2b.rmeta"), nil, 0o666)
	os.WriteFile(filepath.Join(aux, "libmylibx.rlib"), nil, 0o666)
	os.WriteFile(filepath.Join(aux, "libdeep.rlib"), nil, 0o666)
	os.WriteFile(filepath.Join(aux, "libpathed.rlib"), nil, 0o666)
	root := filepath.Join(dir, "main.rs")
	os.WriteFile(root, []byte("extern crate mylib;\n#[macro_use] extern crate other as o;\nextern crate core;\nextern crate given;\nextern crate missing;\nmod sub;\n#[path = \"elsewhere/p.rs\"] mod p;\nfn main() {}\n"), 0o666)
	os.MkdirAll(filepath.Join(dir, "sub"), 0o777)
	os.MkdirAll(filepath.Join(dir, "elsewhere"), 0o777)
	os.WriteFile(filepath.Join(dir, "sub.rs"), []byte("pub mod inner;\n"), 0o666)
	os.WriteFile(filepath.Join(dir, "sub", "inner.rs"), []byte("fn f() { extern crate deep; }\n"), 0o666)
	os.WriteFile(filepath.Join(dir, "elsewhere", "p.rs"), []byte("extern crate pathed;\n"), 0o666)
	got := externCrateFlags(root, []ExternFlag{{Name: "given", Path: "/x"}}, []SearchPath{{PathAll, aux}})
	var names []string
	for _, g := range got {
		names = append(names, g.Name)
	}
	if fmt.Sprint(names) != "[mylib other pathed deep]" || !got[0].NoPrelude || got[0].Path != "" {
		t.Errorf("extern crate flags: %+v", got)
	}
	if got := externCrateFlags(root, nil, []SearchPath{{PathNative, aux}}); got != nil {
		t.Errorf("native-only search path: %+v", got)
	}
}

func TestCrateAttrs(t *testing.T) {
	dir := t.TempDir()
	write := func(src string) string {
		p := filepath.Join(dir, "anon-1.rs")
		os.WriteFile(p, []byte(src), 0o666)
		return p
	}
	parse := func(args ...string) *Invocation {
		inv, err := ParseArgs(args)
		if err != nil {
			t.Fatal(err)
		}
		return inv
	}
	src := "\uFEFF#!/usr/bin/env run\n// c\n/* a /* nested */ b */\n//! doc\n#![allow(unused)]\n#![crate_name = \"anonexternmod\"]\n#! [ crate_type = \"lib\" ]\n#![crate_type=\"cdylib\"]\nfn f() {}\n#![crate_name = \"late\"]\n"
	p := write(src)
	inv := parse(p)
	if err := inv.applyCrateAttrs(dir); err != nil {
		t.Fatal(err)
	}
	if inv.crateName() != "anonexternmod" || len(inv.CrateTypes) != 2 || inv.CrateTypes[0] != session.CrateRlib || inv.CrateTypes[1] != session.CrateCdylib {
		t.Errorf("name %q types %v", inv.crateName(), inv.CrateTypes)
	}
	inv = parse("--crate-type", "bin", "--crate-name", "anonexternmod", p)
	if err := inv.applyCrateAttrs(dir); err != nil || len(inv.CrateTypes) != 1 || inv.CrateTypes[0] != session.CrateBin {
		t.Errorf("explicit crate type: %v %v", inv.CrateTypes, err)
	}
	inv = parse("--crate-name", "other", p)
	if err := inv.applyCrateAttrs(dir); err == nil || !strings.Contains(err.Error(), "`other` != `anonexternmod`") {
		t.Errorf("mismatch: %v", err)
	}
	p = write("#![crate_type = \"nope\"]\n")
	if err := parse(p).applyCrateAttrs(dir); err == nil {
		t.Errorf("invalid crate_type accepted")
	}
	p = write("fn main() {}\n")
	inv = parse(p)
	if err := inv.applyCrateAttrs(dir); err != nil || inv.crateName() != "anon_1" || inv.CrateTypes[0] != session.CrateBin {
		t.Errorf("plain file: %q %v %v", inv.crateName(), inv.CrateTypes, err)
	}
}
