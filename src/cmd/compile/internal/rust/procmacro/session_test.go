package procmacro

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/syntax"
)

func identTS(name string) syntax.TokenStream {
	return syntax.TokenStreamAlone(syntax.NewIdentToken(name, syntax.IdentNormal, base.Span{}))
}

var itemTS = syntax.NewTokenStream([]syntax.TokenTree{
	syntax.TokenAlone(syntax.NewIdentToken("struct", syntax.IdentNormal, base.Span{})),
	syntax.TokenAlone(syntax.NewIdentToken("S", syntax.IdentNormal, base.Span{})),
	syntax.TokenAlone(syntax.NewToken(syntax.TokSemi, base.Span{})),
})

func record(lib *Library, s *Session, name string) error {
	_, err := lib.ExpandIn(s, ExpandRequest{Macro: "record", Kind: MacroAttr, Attr: identTS(name), Input: itemTS})
	return err
}

func require(lib *Library, s *Session, name string) error {
	_, err := lib.ExpandIn(s, ExpandRequest{Macro: "require", Kind: MacroAttr, Attr: identTS(name), Input: itemTS})
	return err
}

func recorded(t testing.TB, lib *Library, s *Session) string {
	t.Helper()
	res, err := lib.ExpandIn(s, ExpandRequest{Macro: "recorded", Kind: MacroBang})
	if err != nil {
		t.Fatal(err)
	}
	return unescapeLit(t, res.Output.Get(0).Token)
}

// pid returns the session's process id, or 0 without a process.
func (s *Session) pid() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.srv == nil {
		return 0
	}
	return s.srv.cmd.Process.Pid
}

func (p *Pool) live() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.liveLocked()
}

func processExists(pid int) bool { return syscall.Kill(pid, 0) == nil }

func TestSessionState(t *testing.T) {
	p, lib := newTestPool(t, 1, PoolOptions{})
	s1, s2 := p.NewSession(), p.NewSession()
	defer s1.Close()
	defer s2.Close()
	if s1.pid() != 0 {
		t.Fatal("NewSession started a process")
	}
	if err := record(lib, s1, "Foo"); err != nil {
		t.Fatal(err)
	}
	if err := require(lib, s1, "Foo"); err != nil {
		t.Errorf("require after record in one session: %v", err)
	}
	// State is per session.
	var pe *PanicError
	if err := require(lib, s2, "Foo"); !errors.As(err, &pe) || !strings.Contains(pe.Message, "`Foo` was not recorded") {
		t.Errorf("require in another session: %v", err)
	}
	// A panic leaves the session and its state intact.
	if err := require(lib, s1, "Bar"); !errors.As(err, &pe) {
		t.Errorf("require of unrecorded name: %v", err)
	}
	if got := recorded(t, lib, s1); got != "Foo" {
		t.Errorf("s1 recorded %q", got)
	}
	// The shared servers have none of it.
	if res, err := lib.Expand(ExpandRequest{Macro: "recorded", Kind: MacroBang}); err != nil || unescapeLit(t, res.Output.Get(0).Token) != "" {
		t.Errorf("shared server state: %v %v", res.Output, err)
	}
}

func TestSessionOrder(t *testing.T) {
	p, lib := newTestPool(t, 1, PoolOptions{})
	s := p.NewSession()
	defer s.Close()
	// Calls from several goroutines are serialized; each goroutine's calls
	// stay in its call order.
	var wg sync.WaitGroup
	for g := range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 10 {
				name := fmt.Sprintf("g%d_%d", g, i)
				if err := record(lib, s, name); err != nil {
					t.Error(err)
				}
				if err := require(lib, s, name); err != nil {
					t.Error(err)
				}
			}
		}()
	}
	wg.Wait()
	names := strings.Split(recorded(t, lib, s), ",")
	if len(names) != 40 {
		t.Fatalf("recorded %d names", len(names))
	}
	last := map[string]int{}
	for _, n := range names {
		var g, i int
		fmt.Sscanf(n, "g%d_%d", &g, &i)
		if prev, ok := last[fmt.Sprint(g)]; ok && i != prev+1 {
			t.Errorf("goroutine %d: %d after %d", g, i, prev)
		}
		last[fmt.Sprint(g)] = i
	}
}

func TestSessionsParallel(t *testing.T) {
	p, lib := newTestPool(t, 2, PoolOptions{MaxProcesses: 40})
	var wg sync.WaitGroup
	start := time.Now()
	for i := range 32 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s := p.NewSession()
			defer s.Close()
			a, b := fmt.Sprintf("a%d", i), fmt.Sprintf("b%d", i)
			for _, n := range []string{a, b} {
				if err := record(lib, s, n); err != nil {
					t.Error(err)
					return
				}
			}
			if err := require(lib, s, a); err != nil {
				t.Error(err)
			}
			if got := recorded(t, lib, s); got != a+","+b {
				t.Errorf("session %d recorded %q", i, got)
			}
		}()
	}
	wg.Wait()
	t.Logf("32 sessions: %v", time.Since(start))
	if n := p.live(); n > 2 {
		t.Errorf("%d processes alive after closing all sessions", n)
	}
}

func TestSessionCrash(t *testing.T) {
	p, lib := newTestPool(t, 1, PoolOptions{})
	s := p.NewSession()
	defer s.Close()
	if err := record(lib, s, "X"); err != nil {
		t.Fatal(err)
	}
	pid := s.pid()
	_, err := lib.ExpandIn(s, ExpandRequest{Macro: "abort_process", Kind: MacroBang})
	var se *ServerError
	if !errors.As(err, &se) || !strings.Contains(se.Error(), "session's server died") {
		t.Fatalf("abort: %v", err)
	}
	if processExists(pid) {
		t.Errorf("crashed process %d still exists", pid)
	}
	// Later requests fail too instead of running on a fresh process.
	for range 2 {
		if err := require(lib, s, "X"); !errors.As(err, &se) || !strings.Contains(se.Error(), "session's server died") {
			t.Errorf("after crash: %v", err)
		}
	}
	if s.pid() != 0 || p.live() > 1 {
		t.Errorf("dead session still holds a process (pid %d, live %d)", s.pid(), p.live())
	}

	// A process killed from outside mid-request behaves the same.
	s2 := p.NewSession()
	defer s2.Close()
	if err := record(lib, s2, "Y"); err != nil {
		t.Fatal(err)
	}
	go func() {
		time.Sleep(200 * time.Millisecond)
		syscall.Kill(s2.pid(), syscall.SIGKILL)
	}()
	_, err = lib.ExpandIn(s2, ExpandRequest{Macro: "slow", Kind: MacroBang, Input: identTS("2000")})
	if !errors.As(err, &se) || !strings.Contains(se.Error(), "killed") {
		t.Errorf("killed session: %v", err)
	}
	if err := require(lib, s2, "Y"); !errors.As(err, &se) {
		t.Errorf("after kill: %v", err)
	}
}

func TestSessionClose(t *testing.T) {
	p, lib := newTestPool(t, 1, PoolOptions{})
	s := p.NewSession()
	if err := record(lib, s, "X"); err != nil {
		t.Fatal(err)
	}
	pid := s.pid()
	s.Close()
	s.Close()
	if processExists(pid) {
		t.Errorf("process %d not reaped by Close", pid)
	}
	if err := record(lib, s, "X"); !errors.Is(err, ErrSessionClosed) {
		t.Errorf("expand on closed session: %v", err)
	}
	// Close with a request in flight.
	s2 := p.NewSession()
	record(lib, s2, "X")
	done := make(chan error)
	go func() {
		_, err := lib.ExpandIn(s2, ExpandRequest{Macro: "slow", Kind: MacroBang, Input: identTS("5000")})
		done <- err
	}()
	time.Sleep(200 * time.Millisecond)
	pid2 := s2.pid()
	s2.Close()
	if err := <-done; !errors.Is(err, ErrSessionClosed) {
		t.Errorf("in-flight request on closed session: %v", err)
	}
	if processExists(pid2) {
		t.Errorf("process %d not reaped", pid2)
	}
	// Pool.Close closes live sessions.
	s3 := p.NewSession()
	record(lib, s3, "X")
	pid3 := s3.pid()
	p.Close()
	if processExists(pid3) {
		t.Errorf("session process %d survived Pool.Close", pid3)
	}
	if err := record(lib, s3, "X"); !errors.Is(err, ErrSessionClosed) {
		t.Errorf("expand after Pool.Close: %v", err)
	}
	if err := record(lib, p.NewSession(), "X"); err == nil {
		t.Error("new session on a closed pool expanded")
	}
}

func TestProcessLimit(t *testing.T) {
	p, lib := newTestPool(t, 2, PoolOptions{MaxProcesses: 2})
	var maxLive atomic.Int32
	stop := make(chan struct{})
	go func() {
		for {
			select {
			case <-stop:
				return
			default:
			}
			if n := int32(p.live()); n > maxLive.Load() {
				maxLive.Store(n)
			}
			time.Sleep(time.Millisecond)
		}
	}()
	defer close(stop)

	// The shared server that listed the macros is idle; sessions reclaim it.
	s1, s2, s3 := p.NewSession(), p.NewSession(), p.NewSession()
	defer s3.Close()
	if err := record(lib, s1, "one"); err != nil {
		t.Fatal(err)
	}
	if err := record(lib, s2, "two"); err != nil {
		t.Fatal(err)
	}
	if n := len(p.pids()); n != 0 {
		t.Errorf("%d shared servers alive with two sessions at the limit", n)
	}
	// A third session and a shared request block until a slot frees up.
	done3, doneShared := make(chan error, 1), make(chan error, 1)
	go func() { done3 <- record(lib, s3, "three") }()
	time.Sleep(300 * time.Millisecond)
	go func() {
		_, err := lib.Expand(ExpandRequest{Macro: "identity", Kind: MacroBang})
		doneShared <- err
	}()
	time.Sleep(300 * time.Millisecond)
	select {
	case err := <-done3:
		t.Fatalf("third session ran over the limit (%v)", err)
	case err := <-doneShared:
		t.Fatalf("shared request ran over the limit (%v)", err)
	default:
	}
	// Either waiter may take the first freed slot.
	s1.Close()
	s2.Close()
	if err := <-done3; err != nil {
		t.Fatal(err)
	}
	if err := <-doneShared; err != nil {
		t.Fatal(err)
	}
	if got := recorded(t, lib, s3); got != "three" {
		t.Errorf("s3 recorded %q", got)
	}
	if m := maxLive.Load(); m > 2 {
		t.Errorf("%d processes alive at once, limit 2", m)
	}
}

// TestImportedSourceFile runs span queries against files imported from
// metadata (no text in memory): line/column come from the metadata tables,
// source text is read back from disk if it is unchanged and is None
// otherwise.
func TestImportedSourceFile(t *testing.T) {
	_, lib := newTestPool(t, 1, PoolOptions{})
	src := "fn main() {\n    /* é */ env_info!(first second);\n}\n"
	dir := t.TempDir()
	path := filepath.Join(dir, "main.rs")
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	full := base.NewSourceMap().AddFile(path, []byte(src), 0, base.Edition2021)
	imp := base.ImportedFile{Name: "src/main.rs", Path: path, Len: uint32(len(src)), LineStarts: full.LineStarts(),
		MultiByteChars: full.MultiByteChars(), ContentHash: full.ContentHash(), Edition: base.Edition2021, Krate: 1}
	for _, edited := range []bool{false, true} {
		sm := base.NewSourceMap()
		f := sm.AddImportedFile(imp)
		if f.Src != nil {
			t.Fatal("imported file has text")
		}
		if edited {
			os.WriteFile(path, []byte(strings.ToUpper(src)), 0o644)
		}
		off := strings.Index(src, "env_info")
		argOff := strings.Index(src, "first")
		cs := base.Span{Lo: f.Start + base.Pos(off), Hi: f.Start + base.Pos(off+20)}
		first := base.Span{Lo: f.Start + base.Pos(argOff), Hi: f.Start + base.Pos(argOff+5)}
		in := syntax.TokenStreamAlone(syntax.NewIdentToken("first", syntax.IdentNormal, first))
		r := envInfo(t, lib, ExpandRequest{Input: in, CallSite: cs, DefSite: cs, MixedSite: cs, Sources: sm})
		wantSrc := `Some("first")`
		if edited {
			wantSrc = "None"
		}
		want := map[string]string{"file": "src/main.rs", "local": fmt.Sprintf("Some(%q)", path), "line": "2", "col": "13",
			"firstcol": "23", "src": wantSrc, "bytes": fmt.Sprintf("%d..%d", argOff, argOff+5)}
		for k, v := range want {
			if r[k] != v {
				t.Errorf("edited=%v: %s = %q, want %q", edited, k, r[k], v)
			}
		}
	}
}
