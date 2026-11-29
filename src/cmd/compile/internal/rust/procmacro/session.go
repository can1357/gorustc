package procmacro

import (
	"errors"
	"fmt"
	"sync"
)

// ErrSessionClosed is returned for requests on a closed [Session].
var ErrSessionClosed = errors.New("proc-macro session is closed")

// Session is a dedicated server process for the proc-macro invocations of
// one crate, as rustc runs them: every dylib is loaded once into the
// process, invocations run one at a time in call order, and macros keep
// process-global state from one invocation to the next (napi-derive's
// `#[napi] impl` needs the `#[napi] struct` seen earlier). Sessions do not
// share state with each other or with the pool's shared servers.
//
// The process starts on the first expansion, so a session that never
// expands costs nothing; it counts against the pool's MaxProcesses until
// the session is closed or its process dies. If the process dies, the
// failing request and every later one return a *[ServerError]: the macros'
// state is gone, so the process is not replaced.
//
// A Session is safe for concurrent use; concurrent calls are serialized.
type Session struct {
	pool *Pool

	// reqMu serializes requests (held across spawn and expansion).
	reqMu sync.Mutex

	// mu guards the fields below; Close takes only mu so that it can kill
	// a process with a request in flight.
	mu  sync.Mutex
	srv *server
	rec *sessionRecorder // GORUSTC_PROCMACRO_RECORD

	// Replay log state (reqMu).
	prevLog     *ReplayLog
	verify      bool
	replays     map[*Library]*libReplay
	replayOrder []*libReplay
	reserved    bool  // holds one of the pool's process slots
	dead        error // the process died: every request fails with this
	closed      bool
}

// NewSession returns a session of p. It does not start a process.
func (p *Pool) NewSession() *Session {
	s := &Session{pool: p, rec: p.rec.newSession()}
	p.mu.Lock()
	if p.closed {
		s.closed = true
	} else {
		p.sessions[s] = struct{}{}
	}
	p.mu.Unlock()
	return s
}

// NewSessionWithLog returns a session that serves stateful expansions from
// prev, the replay log of the previous compile of the same crate, as long
// as their keys match (see [ReplayLog]). With verify set it always runs the
// macros and reports a [ReplayDivergence] where the log would have served a
// different output.
func (p *Pool) NewSessionWithLog(prev *ReplayLog, verify bool) *Session {
	s := p.NewSession()
	s.prevLog, s.verify = prev, verify
	return s
}

// Close terminates the session's process and releases its process slot.
// A request in flight fails. Close is idempotent.
func (s *Session) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	s.rec.flush()
	srv := s.srv
	s.srv = nil
	reserved := s.reserved
	s.reserved = false
	s.mu.Unlock()
	if srv != nil {
		srv.terminate()
	}
	if reserved {
		s.pool.releaseSessionProc()
	}
	s.pool.mu.Lock()
	delete(s.pool.sessions, s)
	s.pool.mu.Unlock()
	return nil
}

// server returns the session's live process, starting it on first use
// with req's environment and working directory (so that requests need not
// carry them). It is called with reqMu held.
func (s *Session) server(req *ExpandRequest) (*server, error) {
	s.mu.Lock()
	switch {
	case s.closed:
		s.mu.Unlock()
		return nil, ErrSessionClosed
	case s.dead != nil:
		s.mu.Unlock()
		return nil, s.dead
	case s.srv != nil:
		srv := s.srv
		s.mu.Unlock()
		return srv, nil
	}
	s.mu.Unlock()

	if err := s.pool.reserveSessionProc(); err != nil {
		return nil, err
	}
	srv, err := s.pool.spawn(s.pool.processEnv(req.Env), processDir(req.Cwd))
	s.mu.Lock()
	defer s.mu.Unlock()
	if err == nil && s.closed {
		srv.terminate()
		err = ErrSessionClosed
	}
	if err != nil {
		s.pool.releaseSessionProc()
		return nil, err
	}
	s.srv, s.reserved = srv, true
	return srv, nil
}

// died records that the process failed while serving a request and
// releases its slot. It returns the error for this and later requests.
func (s *Session) died(srv *server, cause error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrSessionClosed
	}
	if s.dead == nil {
		const prefix = "proc-macro session's server died, its macro state is lost: "
		dead := &ServerError{Msg: prefix + cause.Error()}
		var se *ServerError
		if errors.As(cause, &se) {
			dead.Msg, dead.Stderr = prefix+se.Msg, se.Stderr
		}
		s.dead = dead
		if s.srv == srv {
			s.srv = nil
		}
		srv.terminate()
		if s.reserved {
			s.reserved = false
			s.pool.releaseSessionProc()
		}
	}
	return s.dead
}

// ExpandIn runs one macro invocation in session s. Invocations on one
// session run strictly sequentially in call order, in one process, so
// macros observe the state earlier invocations left behind. A macro panic
// is a *[PanicError] and leaves the session usable; a dead process is a
// *[ServerError] for this and every later request of the session.
//
// A library of class PurityPure ([Library.SetIdentity]) runs on the pool's
// shared servers instead, with only the environment variables its class
// lists. A PurityStateful library's invocations with a Key are logged and,
// in a session opened with a previous log, served from it (see
// [ReplayLog]).
func (l *Library) ExpandIn(s *Session, req ExpandRequest) (ExpandResult, error) {
	if s.pool != l.pool {
		return ExpandResult{}, fmt.Errorf("proc-macro session and library %s belong to different pools", l.path)
	}
	if !l.Has(req.Macro, req.Kind) {
		return ExpandResult{}, l.noMacro(&req)
	}
	class, env := l.Class()
	if class == PurityPure {
		return l.Expand(pureRequest(req, env))
	}
	s.reqMu.Lock()
	defer s.reqMu.Unlock()
	if class == PurityStateful && req.Key != ([32]byte{}) {
		return s.replayExpand(l, &req)
	}
	return s.liveExpand(l, &req)
}

// liveExpand runs req in the session's process. Called with reqMu held.
func (s *Session) liveExpand(l *Library, req *ExpandRequest) (ExpandResult, error) {
	srv, err := s.server(req)
	if err != nil {
		return ExpandResult{}, err
	}
	r := *req
	res, err := l.run(srv, &r, s.rec)
	if err != nil && srv.dead != nil {
		return ExpandResult{}, s.died(srv, err)
	}
	return res, err
}

// pureRequest restricts req to what a pure macro may depend on: the listed
// environment variables, no working directory.
func pureRequest(req ExpandRequest, listed []string) ExpandRequest {
	req.Cwd = ""
	for _, k := range listed {
		if k == EnvAll {
			return req
		}
	}
	var env []EnvVar
	for _, kv := range req.Env {
		for _, k := range listed {
			if kv.Name == k {
				env = append(env, kv)
				break
			}
		}
	}
	req.Env = env
	return req
}

// BatchItem is one invocation of [Session.ExpandBatch].
type BatchItem struct {
	Lib *Library
	Req ExpandRequest
}

// BatchResult is the outcome of one BatchItem.
type BatchResult struct {
	Result ExpandResult
	Err    error
}

// ExpandBatch runs independent invocations (e.g. all those ready in one
// round of the expansion fixpoint) and returns their results in order.
// Invocations of pure libraries run concurrently on the pool's shared
// servers; the others run in the session's process in item order, as
// ExpandIn would. The server protocol has no batch request and cannot
// pipeline (a sub-request from a macro would read the next queued request
// as its answer), so the batch saves wall time, not work.
func (s *Session) ExpandBatch(items []BatchItem) []BatchResult {
	out := make([]BatchResult, len(items))
	var wg sync.WaitGroup
	for i := range items {
		it := &items[i]
		if c, _ := it.Lib.Class(); c != PurityPure {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			out[i].Result, out[i].Err = it.Lib.ExpandIn(s, it.Req)
		}()
	}
	for i := range items {
		it := &items[i]
		if c, _ := it.Lib.Class(); c == PurityPure {
			continue
		}
		out[i].Result, out[i].Err = it.Lib.ExpandIn(s, it.Req)
	}
	wg.Wait()
	return out
}
