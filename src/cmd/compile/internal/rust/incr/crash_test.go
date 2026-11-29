package incr

import (
	"bytes"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"testing"
)

// snapshot is a canonical dump of a state's observable contents, for
// comparing states read from different files.
func snapshot(st *State) string {
	var b bytes.Buffer
	fmt.Fprintf(&b, "root %d\n", st.RootCrate())
	for _, sid := range st.CrateIDs() {
		c, _ := st.Crate(sid)
		fmt.Fprintf(&b, "crate %d %x %v\n", sid, c[:4], st.Owners(sid))
	}
	for _, r := range st.Roots() {
		k := st.Key(r)
		fmt.Fprintf(&b, "rootitem %x\n", k[:2])
	}
	var keys []ItemKey
	for id := range ItemID(st.NumItems()) {
		if st.Live(id) {
			keys = append(keys, st.Key(id))
		}
	}
	sortKeys(keys)
	for _, k := range keys {
		id, _ := st.Lookup(k)
		fmt.Fprintf(&b, "item %x %d %q %q %d %d %d", k[:2], st.Kind(id), st.Symbol(id), st.Payload(id), st.Size(id), st.Unit(id), st.Refs(id))
		for _, u := range st.Uses(id) {
			uk := st.Key(u)
			fmt.Fprintf(&b, " u%x", uk[:2])
		}
		for i := range st.NumForeign(id) {
			fmt.Fprintf(&b, " f%v", st.Foreign(id, i))
		}
		st.Deps(id, func(d Dep) { fmt.Fprintf(&b, " d%v", d) })
		b.WriteByte('\n')
	}
	return b.String()
}

func sortKeys(ks []ItemKey) {
	for i := 1; i < len(ks); i++ {
		for j := i; j > 0 && string(ks[j][:]) < string(ks[j-1][:]); j-- {
			ks[j], ks[j-1] = ks[j-1], ks[j]
		}
	}
}

// openSnapshot opens path and returns its snapshot, or "" with the error
// reason.
func openSnapshot(t *testing.T, path string) (string, Reason) {
	t.Helper()
	st, err := Open(path, testKey)
	if err != nil {
		var ie *Error
		if !errors.As(err, &ie) {
			t.Fatalf("Open: non-typed error %v", err)
		}
		return "", ie.Reason
	}
	defer st.Close()
	return snapshot(st), 0
}

// TestCrashInjection commits random sessions; for each commit it replays
// every byte prefix of the commit's write stream (in write order, and
// with the superblock landing before the segment, as after a power loss)
// and truncates the committed file at every byte of the commit. Every
// resulting file must open as the previous or the new state, or be
// reported as corrupt — never as anything else.
func TestCrashInjection(t *testing.T) {
	defer func(v uint64) { minCompact = v }(minCompact)
	defer func() { commitHook = nil }()
	minCompact = 1 << 30
	dir := t.TempDir()
	path := filepath.Join(dir, "a.gorustc-state")
	st, _ := Create(path, testKey)
	e := &editor{r: rand.New(rand.NewPCG(3, 4)), st: st, m: newModel(), nKeys: 40, nDeps: 30}
	scratch := filepath.Join(dir, "scratch")
	for round := range 6 {
		prevFile, _ := os.ReadFile(path)
		prev := snapshot(e.st) // as opened (the file is locked by e.st)
		e.session(t)
		var writes []pwrite
		commitHook = func(_ string, ws []pwrite) error { writes = ws; return nil }
		if err := e.st.Commit(); err != nil {
			t.Fatal(err)
		}
		commitHook = nil
		if len(writes) == 0 {
			e.st = open(t, path) // nothing changed
			continue
		}
		// The committed file.
		var next []byte
		if len(writes) == 1 && writes[0].off < 0 {
			next = writes[0].data // compaction: a whole new file, renamed into place
		} else {
			next = apply(prevFile, writes, -1)
		}
		os.WriteFile(scratch, next, 0o644)
		cur, reason := openSnapshot(t, scratch)
		if reason != 0 {
			t.Fatalf("round %d: committed state does not open: %v", round, reason)
		}
		accept := func(what string, data []byte) {
			t.Helper()
			os.WriteFile(scratch, data, 0o644)
			got, reason := openSnapshot(t, scratch)
			switch {
			case reason == Corrupt:
			case reason != 0:
				t.Fatalf("round %d %s: %v", round, what, reason)
			case got != prev && got != cur:
				t.Fatalf("round %d %s: opened as neither the previous nor the new state:\n%s", round, what, got)
			}
		}
		if len(writes) == 1 && writes[0].off < 0 {
			// A torn compacted file (rename of an incompletely flushed
			// file after a power loss).
			for n := 0; n < len(next); n += 1 + n/64 {
				accept(fmt.Sprintf("compacted prefix %d", n), next[:n])
			}
		} else {
			total := 0
			for _, w := range writes {
				total += len(w.data)
			}
			for n := 0; n <= total; n++ {
				accept(fmt.Sprintf("write prefix %d/%d", n, total), apply(prevFile, writes, n))
				// Superblock first, then a prefix of the segment.
				rev := []pwrite{writes[1], writes[0]}
				accept(fmt.Sprintf("reordered prefix %d/%d", n, total), apply(prevFile, rev, n))
			}
			for n := len(prevFile); n < len(next); n++ {
				accept(fmt.Sprintf("truncated at %d", n), next[:n])
			}
		}
		os.WriteFile(path, next, 0o644)
		e.st = open(t, path)
		check(t, e.st, e.m)
		for k, mi := range e.m.items {
			if _, ok := e.st.Lookup(k); !ok {
				mi.stale, mi.deps = true, nil
			}
		}
	}
	e.st.Close()
}

// apply returns base with the first n bytes of ws written (all if n < 0).
func apply(base []byte, ws []pwrite, n int) []byte {
	out := bytes.Clone(base)
	for _, w := range ws {
		d := w.data
		if n >= 0 {
			if n < len(d) {
				d = d[:n]
			}
			n -= len(d)
		}
		if end := int(w.off) + len(d); end > len(out) {
			out = append(out, make([]byte, end-len(out))...)
		}
		copy(out[w.off:], d)
	}
	return out
}

// TestCorruptionNeverGarbage flips single bytes of a committed state:
// the result opens as the current state (the byte was unused), as the
// previous one (the current slot was hit) or as corrupt.
func TestCorruptionNeverGarbage(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a")
	st, _ := Create(path, testKey)
	e := &editor{r: rand.New(rand.NewPCG(5, 6)), st: st, m: newModel(), nKeys: 30, nDeps: 20}
	e.session(t)
	if err := e.st.Commit(); err != nil {
		t.Fatal(err)
	}
	e.st = open(t, path)
	prev := snapshot(e.st)
	e.session(t)
	if err := e.st.Commit(); err != nil {
		t.Fatal(err)
	}
	good, _ := os.ReadFile(path)
	want, _ := openSnapshot(t, path)
	scratch := filepath.Join(dir, "s")
	for i := range good {
		bad := bytes.Clone(good)
		bad[i] ^= 0x5a
		os.WriteFile(scratch, bad, 0o644)
		got, reason := openSnapshot(t, scratch)
		switch {
		case reason == Corrupt:
		case reason != 0:
			t.Fatalf("byte %d: %v", i, reason)
		case got != want && got != prev:
			t.Fatalf("byte %d: opened as garbage:\n%s", i, got)
		}
	}
}
