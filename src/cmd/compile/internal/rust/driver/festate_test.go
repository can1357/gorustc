package driver

import (
	"crypto/sha256"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/session"
)

func recordFile(t *testing.T, path, name string, skel byte) feFileRecord {
	var st syscall.Stat_t
	if err := syscall.Stat(path, &st); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	return feFileRecord{Path: path, Name: name, Size: st.Size, MtimeNs: st.Mtim.Nano(), Inode: st.Ino, ContentHash: sha256.Sum256(data), SkeletonHash: [16]byte{skel}}
}

func TestFrontEndChangeDetection(t *testing.T) {
	dir := t.TempDir()
	a, b, c := filepath.Join(dir, "lib.rs"), filepath.Join(dir, "a.rs"), filepath.Join(dir, "b.rs")
	os.WriteFile(a, []byte("mod a; mod b;\n"), 0o666)
	os.WriteFile(b, []byte("fn f() { 1 }\n"), 0o666)
	os.WriteFile(c, []byte("fn g() {}\n"), 0o666)
	files := []feFileRecord{recordFile(t, a, "lib.rs", 1), recordFile(t, b, "a.rs", 2), recordFile(t, c, "b.rs", 3)}
	skel := func(fc FileChange) ([16]byte, error) {
		if strings.HasSuffix(fc.Path, "a.rs") {
			return [16]byte{2}, nil // body-only edit
		}
		return [16]byte{9}, nil
	}

	cs, err := detectFileChanges(files)
	if err != nil || len(cs.Files) != 0 || cs.SkeletonChanged {
		t.Fatalf("no change: %+v %v", cs, err)
	}
	if p, _ := chooseFrontEndPath(&cs, files, skel); p != feUnchanged {
		t.Errorf("path %v", p)
	}
	// Touched, same contents: not a change.
	later := time.Now().Add(time.Hour)
	os.Chtimes(c, later, later)
	if cs, _ := detectFileChanges(files); len(cs.Files) != 0 {
		t.Errorf("touch reported as change: %+v", cs)
	}
	// Body edit in a.rs.
	os.WriteFile(b, []byte("fn f() { 2 }\n"), 0o666)
	cs, _ = detectFileChanges(files)
	if len(cs.Files) != 1 || cs.Files[0].Index != 1 {
		t.Fatalf("body edit: %+v", cs)
	}
	if p, _ := chooseFrontEndPath(&cs, files, skel); p != feBodyOnly {
		t.Errorf("body edit path %v", p)
	}
	// Item-level edit in b.rs.
	os.WriteFile(c, []byte("fn g() {}\nfn h() {}\n"), 0o666)
	cs, _ = detectFileChanges(files)
	if p, _ := chooseFrontEndPath(&cs, files, skel); p != feSkeleton || !strings.Contains(cs.Reason, "b.rs") {
		t.Errorf("skeleton edit: %v %q", p, cs.Reason)
	}
	// Removed file.
	os.Remove(c)
	cs, _ = detectFileChanges(files)
	if p, _ := chooseFrontEndPath(&cs, files, skel); p != feSkeleton || !strings.Contains(cs.Reason, "removed") {
		t.Errorf("removed file: %v %q", p, cs.Reason)
	}

	if !appendStateSegment(feBodyOnly, 3, 1, 100) || appendStateSegment(feSkeleton, 3, 1, 100) ||
		appendStateSegment(feBodyOnly, maxStateSegments, 1, 100) || appendStateSegment(feBodyOnly, 3, 50, 100) {
		t.Errorf("segment policy")
	}
	if frontEndVerifyMismatch("hir", []byte("a\nb\n"), []byte("a\nb\n")) != nil {
		t.Errorf("equal renderings reported")
	}
	if err := frontEndVerifyMismatch("hir", []byte("a\nb\n"), []byte("a\nc\n")); err == nil || !strings.Contains(err.Error(), "line 2") {
		t.Errorf("mismatch: %v", err)
	}
}

func TestFrontEndHeaderAndOptions(t *testing.T) {
	dep := &session.Crate{Num: 0, Name: "dep", StableID: 7, InterfaceHash: [32]byte{1}}
	root := &session.Crate{Num: 1, Name: "app", StableID: 9, Edition: base.Edition2021, Cfg: session.NewCfgSet(session.Cfg{Name: "unix"}),
		Types: []session.CrateType{session.CrateRlib}, Externs: []session.Extern{{Name: "dep", Crate: 0}}}
	g := &session.Graph{Crates: []*session.Crate{dep, root}, Root: 1}
	sess := &session.Session{Graph: g, Opts: session.Options{ZFlags: map[string]string{}}}
	opts := frontEndOptionsHash(sess)
	deps := []feStateDep{{7, [32]byte{1}}}
	if ok, r := checkFrontEndHeader(opts, opts, deps, g); !ok {
		t.Errorf("valid header rejected: %s", r)
	}
	dep.InterfaceHash = [32]byte{2}
	if ok, r := checkFrontEndHeader(opts, opts, deps, g); ok || !strings.Contains(r, "`dep`") {
		t.Errorf("dependency interface change: %v %q", ok, r)
	}
	dep.InterfaceHash = [32]byte{1}
	for name, mod := range map[string]func(){
		"cfg": func() {
			root.Cfg = session.NewCfgSet(session.Cfg{Name: "unix"}, session.Cfg{Name: "feature", Value: "x", HasValue: true})
		},
		"test":    func() { root.Test = true },
		"edition": func() { root.Edition = base.Edition2024 },
		"build":   func() { sess.BuildID[0] = 1 },
		"zflag":   func() { sess.Opts.ZFlags["crate-attr"] = "x" },
	} {
		saved, savedSess := *root, *sess
		sess.Opts.ZFlags = map[string]string{}
		mod()
		if frontEndOptionsHash(sess) == opts {
			t.Errorf("%s change left the options hash unchanged", name)
		}
		*root, *sess = saved, savedSess
		sess.Opts.ZFlags = map[string]string{}
	}
	sess.Opts.ZFlags["threads"] = "8"
	sess.Opts.ZFlags["mir-opt-level"] = "2"
	if frontEndOptionsHash(sess) != opts {
		t.Errorf("back-end flags changed the front-end options hash")
	}
	p := frontEndStatePath("/out", root, opts)
	if filepath.Dir(p) != "/out" || !strings.HasPrefix(filepath.Base(p), "app-0000000000000009-") || !strings.HasSuffix(p, ".gfe") {
		t.Errorf("state path %s", p)
	}
}
