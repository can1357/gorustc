package procmacro

import (
	"encoding/gob"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/syntax"
)

// Replay of recorded real invocations (see record.go). PROCMACRO_REPLAY
// names a directory of session-*.gob files written by a gorustc run with
// GORUSTC_PROCMACRO_RECORD; the tests and benchmarks are skipped without
// it. The dylibs the recordings name must still exist.

type replaySession struct {
	name string
	rec  recording
	sm   *base.SourceMap
	invs []replayInv
}

type replayInv struct {
	*recInvocation
	input, attr, output syntax.TokenStream
}

var (
	replayOnce sync.Once
	replays    []*replaySession
	replayErr  error
)

func loadReplays(tb testing.TB) []*replaySession {
	tb.Helper()
	dir := os.Getenv("PROCMACRO_REPLAY")
	if dir == "" {
		tb.Skip("PROCMACRO_REPLAY not set")
	}
	testDylib(tb)
	replayOnce.Do(func() {
		names, _ := filepath.Glob(filepath.Join(dir, "session-*.gob"))
		sort.Strings(names)
		for _, n := range names {
			f, err := os.Open(n)
			if err != nil {
				replayErr = err
				return
			}
			rs := &replaySession{name: filepath.Base(n)}
			err = gob.NewDecoder(f).Decode(&rs.rec)
			f.Close()
			if err != nil {
				replayErr = fmt.Errorf("%s: %v", n, err)
				return
			}
			missing := false
			for i := range rs.rec.Invocations {
				inv := &rs.rec.Invocations[i]
				if _, err := os.Stat(inv.Lib); err != nil {
					missing = true
					break
				}
				rs.invs = append(rs.invs, replayInv{recInvocation: inv, input: fromRec(inv.Input), attr: fromRec(inv.Attr), output: fromRec(inv.Output)})
			}
			if missing {
				continue
			}
			rs.sm = replaySourceMap(rs.rec.Files)
			replays = append(replays, rs)
		}
	})
	if replayErr != nil {
		tb.Fatal(replayErr)
	}
	if len(replays) == 0 {
		tb.Skip("no usable recordings")
	}
	return replays
}

// replaySourceMap registers the recorded files (without text unless it can
// be read back) at their recorded positions, padding the gaps.
func replaySourceMap(files []recFile) *base.SourceMap {
	sort.Slice(files, func(i, j int) bool { return files[i].Start < files[j].Start })
	sm := base.NewSourceMap()
	next := base.Pos(1)
	for i, f := range files {
		if f.Start < next {
			continue // duplicate
		}
		if f.Start > next {
			pad := sm.AddImportedFile(base.ImportedFile{Path: fmt.Sprintf("<pad %d>", i), Len: uint32(f.Start - next - 1), LineStarts: []uint32{0}, Krate: ^base.CrateNum(0)})
			next = pad.End() + 1
		}
		g := sm.AddImportedFile(base.ImportedFile{Name: f.Name, Path: f.Path, Len: f.Len, LineStarts: f.LineStarts,
			MultiByteChars: f.MultiByteChars, ContentHash: f.ContentHash, Edition: f.Edition, Krate: f.Krate})
		if g.Start != f.Start {
			panic(fmt.Sprintf("replay source map: %s at %d, want %d", f.Path, g.Start, f.Start))
		}
		next = g.End() + 1
	}
	return sm
}

type replayResolver struct{ rec *recording }

func (r replayResolver) ParentCallsite(sp base.Span) (base.Span, bool) {
	p := r.rec.Parents[sp]
	return p.Span, p.OK
}

func (r replayResolver) SourceCallsite(sp base.Span) base.Span {
	if s, ok := r.rec.Sources[sp]; ok {
		return s
	}
	return sp
}

func (rs *replaySession) request(i int) ExpandRequest {
	inv := &rs.invs[i]
	return ExpandRequest{
		Macro: inv.Macro, Kind: inv.Kind, Input: inv.input, Attr: inv.attr, Env: inv.Env, Cwd: inv.Cwd,
		DefSite: inv.Def, CallSite: inv.Call, MixedSite: inv.Mixed, Sources: rs.sm, Resolver: replayResolver{&rs.rec},
	}
}

// replaySession runs every invocation of rs in a fresh session and
// compares the outputs with the recorded ones.
func (rs *replaySession) replay(p *Pool, check func(i int, res ExpandResult, err error)) error {
	s := p.NewSession()
	defer s.Close()
	libs := map[string]*Library{}
	for i := range rs.invs {
		inv := &rs.invs[i]
		lib := libs[inv.Lib]
		if lib == nil {
			var err error
			if lib, err = p.Load(inv.Lib); err != nil {
				return err
			}
			if os.Getenv("PROCMACRO_REPLAY_IDENTITY") != "" {
				name, ver := lockIdentity(inv.Lib)
				lib.SetIdentity(name, ver)
			}
			libs[inv.Lib] = lib
		}
		res, err := lib.ExpandIn(s, rs.request(i))
		check(i, res, err)
	}
	return nil
}

func TestReplayOutputs(t *testing.T) {
	sessions := loadReplays(t)
	p := NewPoolWithOptions(serverPath(), 1, PoolOptions{Env: testEnv(), MaxProcesses: 16})
	defer p.Close()
	var mu sync.Mutex
	mismatch := map[string]int{}
	total := 0
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)
	for _, rs := range sessions {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			err := rs.replay(p, func(i int, res ExpandResult, err error) {
				inv := &rs.invs[i]
				mu.Lock()
				defer mu.Unlock()
				total++
				lib := filepath.Base(inv.Lib)
				if (err != nil) != (inv.Err != "") {
					mismatch[lib]++
					if mismatch[lib] <= 2 {
						t.Errorf("%s #%d %s: err %v, recorded %q", rs.name, i, inv.Macro, err, inv.Err)
					}
					return
				}
				if d := diffStreams("", res.Output, inv.output); d != "" {
					mismatch[lib]++
					if mismatch[lib] <= 2 {
						t.Errorf("%s #%d %s (%s): %s", rs.name, i, inv.Macro, lib, d)
					}
				}
			})
			if err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	t.Logf("%d invocations replayed in %d sessions; mismatches %v", total, len(sessions), mismatch)
}

// captured is one invocation with the server's response frame, for
// offline decode benchmarks.
type captured struct {
	rs    *replaySession
	i     int
	lib   *Library
	frame []byte
}

var (
	captureOnce sync.Once
	captures    []captured
)

func captureResponses(tb testing.TB) []captured {
	sessions := loadReplays(tb)
	captureOnce.Do(func() {
		p := NewPoolWithOptions(serverPath(), 1, PoolOptions{Env: testEnv(), MaxProcesses: 16})
		defer p.Close()
		var mu sync.Mutex
		var wg sync.WaitGroup
		sem := make(chan struct{}, 8)
		for _, rs := range sessions {
			wg.Add(1)
			sem <- struct{}{}
			go func() {
				defer wg.Done()
				defer func() { <-sem }()
				s := p.NewSession()
				defer s.Close()
				for i := range rs.invs {
					lib, err := p.Load(rs.invs[i].Lib)
					if err != nil {
						continue
					}
					req := rs.request(i)
					s.reqMu.Lock()
					srv, err := s.server(&req)
					if err != nil {
						s.reqMu.Unlock()
						return
					}
					var frame []byte
					srv.capture = func(f []byte) { frame = append([]byte(nil), f...) }
					_, err = lib.run(srv, &req, nil)
					srv.capture = nil
					s.reqMu.Unlock()
					if err == nil && frame != nil {
						mu.Lock()
						captures = append(captures, captured{rs: rs, i: i, lib: lib, frame: frame})
						mu.Unlock()
					}
				}
			}()
		}
		wg.Wait()
		sort.Slice(captures, func(i, j int) bool {
			if captures[i].rs.name != captures[j].rs.name {
				return captures[i].rs.name < captures[j].rs.name
			}
			return captures[i].i < captures[j].i
		})
	})
	if len(captures) == 0 {
		tb.Skip("no captured responses")
	}
	return captures
}

// sessionServers returns one process-less server per recorded session,
// with the environment and directory a session process would have been
// started with.
func sessionServers(caps []captured) map[*replaySession]*server {
	srvs := map[*replaySession]*server{}
	for _, c := range caps {
		if srvs[c.rs] != nil {
			continue
		}
		inv := c.rs.invs[0]
		srv := &server{proto: ProtocolPostcard, stderr: &tailWriter{}, envVals: map[string]string{}, dir: inv.Cwd, intern: map[string]string{}}
		for _, kv := range inv.Env {
			srv.envVals[kv.Name] = kv.Value
		}
		srvs[c.rs] = srv
	}
	return srvs
}

// BenchmarkReplayEncode measures turning a recorded request into wire
// bytes, without a server. One op is one invocation (cycling through all
// recorded ones).
func BenchmarkReplayEncode(b *testing.B) {
	caps := captureResponses(b)
	srvs := sessionServers(caps)
	var bytes int64
	b.ReportAllocs()
	b.ResetTimer()
	for n := range b.N {
		c := &caps[n%len(caps)]
		req := c.rs.request(c.i)
		bytes += int64(benchEncode(srvs[c.rs], c.lib, &req))
	}
	b.ReportMetric(float64(bytes)/float64(b.N), "wireB/op")
}

// BenchmarkReplayDecode measures turning a recorded response frame into
// the output token stream.
func BenchmarkReplayDecode(b *testing.B) {
	caps := captureResponses(b)
	srvs := sessionServers(caps)
	// Requests are encoded outside the timed region: decoding needs the
	// request's span table.
	var frame []byte
	b.ReportAllocs()
	b.ResetTimer()
	for n := range b.N {
		c := &caps[n%len(caps)]
		b.StopTimer()
		req := c.rs.request(c.i)
		srv := srvs[c.rs]
		benchEncode(srv, c.lib, &req)
		frame = append(frame[:0], c.frame...)
		b.StartTimer()
		if _, err := benchDecode(srv, frame); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkReplaySessions replays every recorded session end to end, par
// sessions at a time. One op is the whole recording; µs/inv is per
// invocation.
func BenchmarkReplaySessions(b *testing.B) {
	sessions := loadReplays(b)
	ninv := 0
	for _, rs := range sessions {
		ninv += len(rs.invs)
	}
	for _, par := range []int{1, 8} {
		b.Run(fmt.Sprintf("par%d", par), func(b *testing.B) {
			p := NewPoolWithOptions(serverPath(), par, PoolOptions{Env: testEnv(), MaxProcesses: 2 * par})
			defer p.Close()
			for _, rs := range sessions {
				for i := range rs.invs {
					p.Load(rs.invs[i].Lib)
				}
			}
			b.ResetTimer()
			for range b.N {
				var wg sync.WaitGroup
				sem := make(chan struct{}, par)
				for _, rs := range sessions {
					wg.Add(1)
					sem <- struct{}{}
					go func() {
						defer wg.Done()
						defer func() { <-sem }()
						rs.replay(p, func(int, ExpandResult, error) {})
					}()
				}
				wg.Wait()
			}
			el := b.Elapsed()
			b.ReportMetric(float64(el.Microseconds())/float64(b.N*ninv)*float64(par), "µs/inv")
			b.ReportMetric(float64(ninv), "invs")
		})
	}
}

// TestReplaySummary prints the size of the recordings.
func TestReplaySummary(t *testing.T) {
	sessions := loadReplays(t)
	perLib := map[string]int{}
	n := 0
	for _, rs := range sessions {
		for _, inv := range rs.invs {
			perLib[strings.TrimSuffix(filepath.Base(inv.Lib), ".so")]++
			n++
		}
	}
	t.Logf("%d sessions, %d invocations: %v", len(sessions), n, perLib)
	_ = time.Now
}

// TestReplayOne replays the sessions named by PROCMACRO_REPLAY_ONLY
// (comma-separated file names) sequentially, for profiling the server.
func TestReplayOne(t *testing.T) {
	only := os.Getenv("PROCMACRO_REPLAY_ONLY")
	if only == "" {
		t.Skip("PROCMACRO_REPLAY_ONLY not set")
	}
	if os.Getenv("PROCMACRO_FULLENV") != "" {
		sendFullEnv = true
		defer func() { sendFullEnv = false }()
	}
	sessions := loadReplays(t)
	p := NewPoolWithOptions(serverPath(), 1, PoolOptions{Env: testEnv()})
	defer p.Close()
	n := 0
	start := time.Now()
	for _, rs := range sessions {
		if !strings.Contains(","+only+",", ","+rs.name+",") {
			continue
		}
		if err := rs.replay(p, func(int, ExpandResult, error) { n++ }); err != nil {
			t.Fatal(err)
		}
	}
	t.Logf("%d invocations in %v", n, time.Since(start))
}

var (
	lockOnce     sync.Once
	lockVersions map[string]string
)

// lockIdentity returns the crate name of a cargo-built proc-macro dylib
// (lib<name>-<hash>.so) and a version of that crate from the pi
// workspace's Cargo.lock.
func lockIdentity(path string) (string, string) {
	lockOnce.Do(func() {
		lockVersions = map[string]string{}
		b, err := os.ReadFile("/work/pi/Cargo.lock")
		if err != nil {
			return
		}
		var name string
		for _, line := range strings.Split(string(b), "\n") {
			if v, ok := strings.CutPrefix(line, "name = "); ok {
				name = strings.ReplaceAll(strings.Trim(v, `"`), "-", "_")
			} else if v, ok := strings.CutPrefix(line, "version = "); ok && name != "" {
				lockVersions[name] = strings.Trim(v, `"`)
				name = ""
			}
		}
	})
	base := strings.TrimPrefix(filepath.Base(path), "lib")
	if i := strings.LastIndexByte(base, '-'); i >= 0 {
		base = base[:i]
	}
	return base, lockVersions[base]
}
