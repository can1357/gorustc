// Package procmacro runs procedural macros. In hybrid mode the macros are
// dylibs compiled by the real rustc and executed by rust-analyzer's
// proc-macro server ($TC/libexec/rust-analyzer-proc-macro-srv); this
// package is the client of that server: process pool, wire protocol
// (bidirectional postcard, falling back to legacy JSON), and the token and
// span conversions rustc's proc_macro server performs
// (rustc_expand::proc_macro_server), so that macros observe the token
// model they would observe under rustc.
package procmacro

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/syntax"
)

// MacroKind is the kind of a procedural macro (ProcMacroKind; the order is
// the protocol's).
type MacroKind uint8

const (
	MacroDerive MacroKind = iota // #[proc_macro_derive(Name)]
	MacroAttr                    // #[proc_macro_attribute]
	MacroBang                    // #[proc_macro]
)

func (k MacroKind) String() string {
	switch k {
	case MacroDerive:
		return "derive"
	case MacroAttr:
		return "attribute"
	case MacroBang:
		return "function-like"
	}
	return fmt.Sprintf("MacroKind(%d)", uint8(k))
}

// Macro is one macro exported by a proc-macro library. For derives Name is
// the derived trait's name. The protocol does not report derive helper
// attributes.
type Macro struct {
	Name string
	Kind MacroKind
}

// EnvVar is one environment variable set for an expansion.
type EnvVar struct {
	Name, Value string
}

// TrackedEnvVar is an environment variable the macro read through
// `proc_macro::tracked::env_var` (Set is false if it was unset).
type TrackedEnvVar struct {
	Name, Value string
	Set         bool
}

// SpanResolver answers the hygiene questions proc_macro's `Span::parent`
// and `Span::source` ask (rustc's `Span::parent_callsite` and
// `Span::source_callsite`).
type SpanResolver interface {
	ParentCallsite(sp base.Span) (base.Span, bool)
	SourceCallsite(sp base.Span) base.Span
}

// ExpandRequest describes one macro invocation.
type ExpandRequest struct {
	// Macro is the macro's name (the trait name for derives) and Kind its
	// kind; the pair must be listed by the library.
	Macro string
	Kind  MacroKind
	// Input is the derive input, the annotated item, or the bang macro's
	// argument tokens; Attr is the attribute's arguments (attribute
	// macros only). Doc comments in them are presented to the macro as
	// `#[doc = "..."]` the way rustc does.
	Input, Attr syntax.TokenStream
	// Env is applied to the server process (on top of its base
	// environment) for the duration of the expansion; Cwd, if non-empty,
	// is its working directory meanwhile.
	Env []EnvVar
	Cwd string
	// DefSite, CallSite and MixedSite are what Span::def_site(),
	// Span::call_site() and Span::mixed_site() return.
	DefSite, CallSite, MixedSite base.Span
	// Sources, if set, answers Span::file/local_file (the call site's
	// file), line, column, byte_range and source_text. Without it those
	// queries fail the expansion.
	Sources *base.SourceMap
	// Resolver, if set, answers Span::parent/source. Without it they are
	// answered only for spans with the root context and fail the
	// expansion otherwise.
	Resolver SpanResolver

	// Key identifies the invocation for replay logs of stateful
	// libraries in a [Session] (zero: not logged, never served from a log).
	// It must cover everything the output depends on apart from earlier
	// invocations: macro, input and attribute tokens with relative spans,
	// hygiene, edition (see design C2). MaskedKey is the same with the
	// body of a body-insensitive invocation left out, and Splice serves it
	// (both optional).
	Key, MaskedKey [32]byte
	Splice         BodySplicer
}

// ExpandResult is the outcome of a successful expansion.
type ExpandResult struct {
	// Replayed is set when the output was served from the session's
	// replay log instead of running the macro.
	Replayed bool
	// PositionDependent is set when the macro asked for absolute position
	// information through the server (Span::file/local_file, line,
	// column, byte_range, source_text): its output may depend on where
	// the invocation is, not only on its tokens and relative spans.
	// (Span::parent/source are hygiene queries and do not set it. The
	// server answers Span's Debug formatting itself, with raw positions,
	// without asking; that cannot be detected.)
	PositionDependent bool
	Output            syntax.TokenStream
	TrackedEnv        []TrackedEnvVar // sorted by name
	TrackedPaths      []string        // proc_macro::tracked::path, sorted
}

// PanicError reports that the macro panicked (or failed to load inside the
// server). Message is the panic message.
type PanicError struct {
	Macro   string
	Kind    MacroKind
	Message string
}

func (e *PanicError) Error() string {
	return fmt.Sprintf("proc macro %s `%s` panicked: %s", e.Kind, e.Macro, e.Message)
}

// ErrPoolClosed is returned for requests on a closed pool.
var ErrPoolClosed = errors.New("proc-macro pool is closed")

func unsupportedf(sp base.Span, format string, args ...any) error {
	return &base.ICE{Unsupported: true, Span: sp, Msg: fmt.Sprintf(format, args...)}
}

// PoolOptions configures a [Pool].
type PoolOptions struct {
	// Env is the base environment of the server processes; nil means the
	// current process's environment (what macros see under rustc).
	Env []string
	// Protocol forces a wire format; the zero value negotiates.
	Protocol Protocol
	// Stdout and Stderr receive what macros print; nil means os.Stdout and
	// os.Stderr.
	Stdout, Stderr io.Writer
	// MaxProcesses bounds the number of live server processes, shared
	// servers and session servers together. Zero means
	// max(2*GOMAXPROCS, n).
	MaxProcesses int
}

// Pool owns proc-macro server processes: up to n shared servers that serve
// stateless requests ([Library.Expand], [Pool.Load]) on whichever is idle,
// plus one dedicated server per live [Session]. At most MaxProcesses
// processes are alive at once; idle shared servers are terminated to make
// room for sessions. A shared server that crashes fails the request it was
// serving and is replaced on next use. A Pool is safe for concurrent use.
type Pool struct {
	path string
	opts PoolOptions
	n    int // shared server limit

	protoMu sync.Mutex
	proto   Protocol // negotiated protocol once known

	mu   sync.Mutex
	cond sync.Cond // signalled when live counts drop or idle servers appear
	// idle holds live shared servers not serving a request.
	idle []*server
	// shared holds every live shared server, idle or busy.
	shared map[*server]struct{}
	// pendingShared counts shared servers being spawned.
	pendingShared int
	// sessionProcs counts session processes alive or being spawned.
	sessionProcs int
	// sessionWaiters counts sessions blocked on the process limit.
	sessionWaiters int
	sessions       map[*Session]struct{}
	closed         bool
	libs           map[string]*libEntry

	// sharedEnv is the environment of shared servers: the base
	// environment without the variables any pure class lists, which
	// requests send with the crate's values when they are set.
	sharedEnv []string

	stats *poolStats    // GORUSTC_PROCMACRO_STATS
	rec   *poolRecorder // GORUSTC_PROCMACRO_RECORD
}

type libEntry struct {
	once sync.Once
	lib  *Library
	err  error
}

// NewPool returns a pool of up to n shared servers at serverPath with
// default options. Processes start lazily.
func NewPool(serverPath string, n int) *Pool {
	return NewPoolWithOptions(serverPath, n, PoolOptions{})
}

// NewPoolWithOptions is [NewPool] with explicit options.
func NewPoolWithOptions(serverPath string, n int, opts PoolOptions) *Pool {
	if n < 1 {
		n = 1
	}
	if opts.Env == nil {
		opts.Env = os.Environ()
	}
	if opts.Stdout == nil {
		opts.Stdout = os.Stdout
	}
	if opts.Stderr == nil {
		opts.Stderr = os.Stderr
	}
	if opts.MaxProcesses <= 0 {
		opts.MaxProcesses = max(2*runtime.GOMAXPROCS(0), n)
	}
	p := &Pool{
		path:     serverPath,
		opts:     opts,
		n:        n,
		shared:   make(map[*server]struct{}),
		sessions: make(map[*Session]struct{}),
		libs:     make(map[string]*libEntry),
		stats:    newPoolStats(),
		rec:      newPoolRecorder(),
	}
	p.cond.L = &p.mu
	p.sharedEnv = withoutListedEnv(opts.Env)
	return p
}

// Close kills all server processes, shared and session ones. Requests in
// flight fail; later requests return [ErrPoolClosed].
func (p *Pool) Close() error {
	p.mu.Lock()
	p.closed = true
	shared := make([]*server, 0, len(p.shared))
	for srv := range p.shared {
		shared = append(shared, srv)
	}
	sessions := make([]*Session, 0, len(p.sessions))
	for s := range p.sessions {
		sessions = append(sessions, s)
	}
	p.cond.Broadcast()
	p.mu.Unlock()
	for _, srv := range shared {
		srv.terminate()
	}
	for _, s := range sessions {
		s.Close()
	}
	p.rec.flushShared()
	p.stats.write()
	return nil
}

func (p *Pool) isClosed() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.closed
}

// liveLocked returns the number of processes alive or being spawned.
func (p *Pool) liveLocked() int { return len(p.shared) + p.pendingShared + p.sessionProcs }

// acquire returns an idle shared server, spawning one if the shared limit
// and the process limit allow, and waiting otherwise.
func (p *Pool) acquire() (*server, error) {
	p.mu.Lock()
	for {
		if p.closed {
			p.mu.Unlock()
			return nil, ErrPoolClosed
		}
		if n := len(p.idle); n > 0 {
			srv := p.idle[n-1]
			p.idle = p.idle[:n-1]
			p.mu.Unlock()
			return srv, nil
		}
		if len(p.shared)+p.pendingShared < p.n && p.liveLocked() < p.opts.MaxProcesses {
			break
		}
		p.cond.Wait()
	}
	p.pendingShared++
	p.mu.Unlock()
	srv, err := p.spawn(p.sharedEnv, "")
	p.mu.Lock()
	defer p.mu.Unlock()
	p.pendingShared--
	if err == nil && p.closed {
		srv.kill()
		err = ErrPoolClosed
	}
	if err != nil {
		p.cond.Broadcast()
		return nil, err
	}
	p.shared[srv] = struct{}{}
	return srv, nil
}

// release returns a shared server after a request. Dead servers are
// dropped; an idle server is terminated instead of parked when a session
// is waiting for a process slot.
func (p *Pool) release(srv *server) {
	p.mu.Lock()
	defer p.mu.Unlock()
	defer p.cond.Broadcast()
	if srv.dead != nil || p.closed || (p.sessionWaiters > 0 && p.liveLocked() >= p.opts.MaxProcesses) {
		srv.kill()
		delete(p.shared, srv)
		return
	}
	p.idle = append(p.idle, srv)
}

// reserveSessionProc blocks until a session may start a process, killing
// idle shared servers to make room.
func (p *Pool) reserveSessionProc() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	for {
		if p.closed {
			return ErrPoolClosed
		}
		if p.liveLocked() < p.opts.MaxProcesses {
			p.sessionProcs++
			return nil
		}
		if n := len(p.idle); n > 0 {
			srv := p.idle[n-1]
			p.idle = p.idle[:n-1]
			delete(p.shared, srv)
			srv.kill()
			continue
		}
		p.sessionWaiters++
		p.cond.Wait()
		p.sessionWaiters--
	}
}

func (p *Pool) releaseSessionProc() {
	p.mu.Lock()
	p.sessionProcs--
	p.cond.Broadcast()
	p.mu.Unlock()
}

// spawn starts a server with the negotiated protocol, negotiating it on
// first use: the bidirectional postcard format is preferred; a server that
// rejects `--format bidirectional-postcard-prototype` gets legacy JSON.
func (p *Pool) spawn(env []string, dir string) (*server, error) {
	p.protoMu.Lock()
	proto := p.proto
	if proto == ProtocolAuto {
		proto = p.opts.Protocol
	}
	p.protoMu.Unlock()
	if proto != ProtocolAuto {
		return spawnServer(p.path, env, dir, proto, p.opts.Stdout, p.opts.Stderr, p.stats)
	}
	srv, err := spawnServer(p.path, env, dir, ProtocolPostcard, p.opts.Stdout, io.Discard, p.stats)
	if err == nil {
		srv.stderr.setOut(p.opts.Stderr)
		proto = ProtocolPostcard
	} else {
		var jerr error
		srv, jerr = spawnServer(p.path, env, dir, ProtocolJSON, p.opts.Stdout, p.opts.Stderr, p.stats)
		if jerr != nil {
			return nil, fmt.Errorf("%v; with json-legacy: %v", err, jerr)
		}
		proto = ProtocolJSON
	}
	p.protoMu.Lock()
	p.proto = proto
	p.protoMu.Unlock()
	return srv, nil
}

// processEnv is the environment of a process serving requests with env:
// the pool's base environment overridden by env (what a request sees
// either way; the server only sets variables, it never unsets them).
func (p *Pool) processEnv(env []EnvVar) []string {
	if len(env) == 0 {
		return p.opts.Env
	}
	over := make(map[string]bool, len(env))
	for _, kv := range env {
		over[kv.Name] = true
	}
	out := make([]string, 0, len(p.opts.Env)+len(env))
	for _, kv := range p.opts.Env {
		k, _, _ := strings.Cut(kv, "=")
		if !over[k] {
			out = append(out, kv)
		}
	}
	for _, kv := range env {
		out = append(out, kv.Name+"="+kv.Value)
	}
	return out
}

// withoutListedEnv returns env without the variables named in the purity
// table.
func withoutListedEnv(env []string) []string {
	listed := map[string]bool{}
	for _, e := range purityTable {
		for _, k := range e.env {
			listed[k] = true
		}
	}
	out := make([]string, 0, len(env))
	for _, kv := range env {
		k, _, _ := strings.Cut(kv, "=")
		if !listed[k] {
			out = append(out, kv)
		}
	}
	return out
}

// processDir is the working directory to start a process in for requests
// with cwd: cwd itself if it exists.
func processDir(cwd string) string {
	if cwd == "" {
		return ""
	}
	if st, err := os.Stat(cwd); err != nil || !st.IsDir() {
		return ""
	}
	return cwd
}

// Protocol returns the wire format in use (ProtocolAuto before the first
// server started).
func (p *Pool) Protocol() Protocol {
	p.protoMu.Lock()
	defer p.protoMu.Unlock()
	return p.proto
}

// Library is a proc-macro dylib whose macros have been listed. Listing
// happens once per path per pool, on a shared server; session servers load
// the dylib themselves on its first expansion.
type Library struct {
	pool   *Pool
	path   string
	macros []Macro

	// Identity (SetIdentity), immutable once set.
	idOnce  sync.Once
	crate   string
	version string
	class   PurityClass
	env     []string

	fpOnce sync.Once
	fp     [32]byte
	fpErr  error
}

// Load lists the macros of the proc-macro dylib at path (cached per path).
// A relative path is made absolute first: the server changes its working
// directory per request.
func (p *Pool) Load(path string) (*Library, error) {
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil, ErrPoolClosed
	}
	e := p.libs[path]
	if e == nil {
		e = &libEntry{}
		p.libs[path] = e
	}
	p.mu.Unlock()
	e.once.Do(func() { e.lib, e.err = p.load(path) })
	return e.lib, e.err
}

// SetIdentity records the proc-macro crate the library was built from
// (crate name and cargo package version, from the crate graph) and so its
// purity class (see [ClassOf]). Only the first call has an effect. Without
// it a library is PurityUncached.
//
// A pure library's expansions run on the pool's shared servers even when
// requested through a [Session], with only the environment variables the
// class lists: they keep no state, so the session process (and its start
// cost) is only needed for stateful and unaudited macros.
func (l *Library) SetIdentity(crate, version string) {
	l.idOnce.Do(func() {
		l.crate, l.version = crate, version
		l.class, l.env = ClassOf(crate, version)
	})
}

// Identity returns the crate name and version set by SetIdentity.
func (l *Library) Identity() (crate, version string) {
	l.idOnce.Do(func() {})
	return l.crate, l.version
}

// Class returns the library's purity class and the environment variables
// its outputs may depend on.
func (l *Library) Class() (PurityClass, []string) {
	l.idOnce.Do(func() {})
	return l.class, l.env
}

// Fingerprint returns the SHA-256 of the dylib's content, computed once:
// the identity of the macro implementation for cache keys and replay logs.
func (l *Library) Fingerprint() ([32]byte, error) {
	l.fpOnce.Do(func() {
		f, err := os.Open(l.path)
		if err != nil {
			l.fpErr = err
			return
		}
		defer f.Close()
		h := sha256.New()
		if _, err := io.Copy(h, f); err != nil {
			l.fpErr = err
			return
		}
		copy(l.fp[:], h.Sum(nil))
	})
	return l.fp, l.fpErr
}

func (p *Pool) load(path string) (*Library, error) {
	srv, err := p.acquire()
	if err != nil {
		return nil, err
	}
	ms, msg, err := srv.listMacros(path)
	p.release(srv)
	if err != nil {
		return nil, err
	}
	if msg != "" {
		return nil, fmt.Errorf("loading proc-macro library %s: %s", path, msg)
	}
	return &Library{pool: p, path: path, macros: ms}, nil
}

// Path returns the dylib's path.
func (l *Library) Path() string { return l.path }

// Macros returns the library's macros in declaration order. The result
// must not be modified.
func (l *Library) Macros() []Macro { return l.macros }

// Has reports whether the library exports a macro of the given name and
// kind.
func (l *Library) Has(name string, kind MacroKind) bool {
	for _, m := range l.macros {
		if m.Name == name && m.Kind == kind {
			return true
		}
	}
	return false
}

// Expand runs one macro invocation on some shared server of the pool. Use
// it only for macros without cross-invocation state; [Library.ExpandIn]
// runs invocations of one crate in one process. A macro panic is a
// *[PanicError]; a server failure is a *[ServerError] (the process is
// replaced for later requests).
func (l *Library) Expand(req ExpandRequest) (ExpandResult, error) {
	srv, err := l.pool.acquire()
	if err != nil {
		return ExpandResult{}, err
	}
	res, err := l.run(srv, &req, l.pool.rec.shared())
	l.pool.release(srv)
	if err != nil && srv.dead != nil && l.pool.isClosed() {
		return ExpandResult{}, ErrPoolClosed
	}
	return res, err
}

// run performs one expansion on srv, which the caller owns for the
// duration. A non-nil error with srv.dead set means the process failed.
func (l *Library) run(srv *server, req *ExpandRequest, rec *sessionRecorder) (ExpandResult, error) {
	if !l.Has(req.Macro, req.Kind) {
		return ExpandResult{}, l.noMacro(req)
	}
	var inv invocation
	st := l.pool.stats
	if st != nil {
		inv.start = time.Now()
		srv.inv = &inv
		defer func() { srv.inv = nil }()
	}
	if rec != nil {
		req.Resolver = rec.wrapResolver(req.Resolver)
	}
	srv.rc = reqCtx{codec: &srv.codec, req: req}
	resp, msg, failed, err := srv.expand(l.path, req, srv.rc.handle)
	if err != nil {
		return ExpandResult{}, err
	}
	var t2 time.Time
	if st != nil {
		t2 = time.Now()
	}
	res, err := srv.finish(resp, msg, failed)
	if st != nil {
		inv.decode += time.Since(t2)
		st.add(l.path, &inv)
	}
	if rec != nil {
		rec.add(l, req, &srv.codec, &res, err)
	}
	return res, err
}

func (l *Library) noMacro(req *ExpandRequest) error {
	return fmt.Errorf("proc-macro library %s has no %s macro `%s`", l.path, req.Kind, req.Macro)
}

// finish turns the server's answer to the request in flight into the
// result.
func (s *server) finish(resp *expandResp, msg string, failed bool) (ExpandResult, error) {
	req := s.rc.req
	if s.rc.cancel != "" {
		return ExpandResult{}, fmt.Errorf("proc macro %s `%s`: %s", req.Kind, req.Macro, s.rc.cancel)
	}
	if failed {
		return ExpandResult{}, &PanicError{Macro: req.Macro, Kind: req.Kind, Message: msg}
	}
	spans, err := s.codec.decodeTableInto(s.spans, resp.spanTable)
	if err != nil {
		return ExpandResult{}, err
	}
	s.spans = spans
	out, err := s.dsc.decodeStream(&resp.tree, spans, func(id uint32) bool { return s.codec.isCallSiteEntry(resp.spanTable, id) })
	if err != nil {
		return ExpandResult{}, err
	}
	return ExpandResult{Output: out, TrackedEnv: resp.trackedEnv, TrackedPaths: resp.trackedPaths, PositionDependent: s.rc.posDep}, nil
}

// reqCtx answers the server's sub-requests for one expansion.
type reqCtx struct {
	codec  *spanCodec
	req    *ExpandRequest
	cancel string // first cancellation reason sent to the server
	// posDep is set once the macro asked for absolute position
	// information (file, line, column, byte range, source text).
	posDep bool
}

func (rc *reqCtx) fail(reason string) subResponse {
	if rc.cancel == "" {
		rc.cancel = reason
	}
	return cancelResponse(reason)
}

func (rc *reqCtx) handle(sr subRequest) subResponse {
	src := rc.req.Sources
	needSources := func(what string) (subResponse, bool) {
		if src == nil {
			return rc.fail(what + " needs a source map, none was provided"), false
		}
		return subResponse{}, true
	}
	switch sr.kind {
	case subFilePath, subLocalFilePath, subSourceText, subLineColumn, subByteRange:
		rc.posDep = true
	}
	switch sr.kind {
	case subFilePath, subLocalFilePath:
		what := "Span::file"
		if sr.kind == subLocalFilePath {
			what = "Span::local_file"
		}
		if r, ok := needSources(what); !ok {
			return r
		}
		f := src.File(rc.req.CallSite.Lo)
		if f == nil {
			return rc.fail(what + ": the call site is not in a source file")
		}
		if sr.kind == subFilePath {
			// rustc: the (remapped) display name.
			name := f.Name
			if name == "" {
				name = f.Path
			}
			return subResponse{kind: subrFilePath, str: name}
		}
		local := f.Path != "" && f.Path[0] != '<'
		return subResponse{kind: subrLocalFilePath, str: f.Path, some: local}
	case subSourceText:
		if r, ok := needSources("Span::source_text"); !ok {
			return r
		}
		sp, err := rc.codec.decode(sr.s1)
		if err != nil {
			return rc.fail(err.Error())
		}
		// None, as rustc's span_to_snippet fails, when the span is not in
		// one file or the text of an imported file is unavailable.
		f := src.File(sp.Lo)
		if f == nil || sp.Hi > f.End() || sp.Hi < sp.Lo {
			return subResponse{kind: subrSourceText}
		}
		text := f.Source()
		if text == nil {
			return subResponse{kind: subrSourceText}
		}
		return subResponse{kind: subrSourceText, str: string(text[sp.Lo-f.Start : sp.Hi-f.Start]), some: true}
	case subLineColumn:
		if r, ok := needSources("Span::line/column"); !ok {
			return r
		}
		pos, err := rc.codec.decodePos(sr.s1.astID, sr.offset)
		if err != nil {
			return rc.fail(err.Error())
		}
		f := src.File(pos)
		if f == nil {
			return rc.fail(fmt.Sprintf("Span::line/column: position %d is not in a source file", pos))
		}
		line, col := f.CharLineCol(pos)
		return subResponse{kind: subrLineColumn, line: uint32(line), col: uint32(col)}
	case subByteRange:
		if r, ok := needSources("Span::byte_range"); !ok {
			return r
		}
		sp, err := rc.codec.decode(sr.s1)
		if err != nil {
			return rc.fail(err.Error())
		}
		f := src.File(sp.Lo)
		if f == nil {
			return rc.fail("Span::byte_range: span is not in a source file")
		}
		hi := sp.Hi
		if g := src.File(hi); g != nil {
			return subResponse{kind: subrByteRange, start: uint64(sp.Lo - f.Start), end: uint64(hi - g.Start)}
		}
		return rc.fail("Span::byte_range: span end is not in a source file")
	case subSpanSource, subSpanParent:
		sp, err := rc.codec.decode(sr.s1)
		if err != nil {
			return rc.fail(err.Error())
		}
		res := rc.req.Resolver
		if res == nil && sp.Ctxt != base.RootCtxt {
			return rc.fail("Span::parent/source on a macro-generated span needs a hygiene resolver, none was provided")
		}
		if sr.kind == subSpanSource {
			if res != nil {
				sp = res.SourceCallsite(sp)
			}
			return subResponse{kind: subrSpanSource, span: rc.codec.raw(sp)}
		}
		if res == nil {
			return subResponse{kind: subrSpanParent}
		}
		parent, ok := res.ParentCallsite(sp)
		if !ok {
			return subResponse{kind: subrSpanParent}
		}
		return subResponse{kind: subrSpanParent, span: rc.codec.raw(parent), some: true}
	case subSpanJoin:
		a, err := rc.codec.decode(sr.s1)
		if err != nil {
			return rc.fail(err.Error())
		}
		b, err := rc.codec.decode(sr.s2)
		if err != nil {
			return rc.fail(err.Error())
		}
		// rustc: None for spans in different files, else first.to(second).
		if src != nil && src.File(a.Lo) != src.File(b.Lo) {
			return subResponse{kind: subrSpanJoin}
		}
		return subResponse{kind: subrSpanJoin, span: rc.codec.raw(a.To(b)), some: true}
	}
	return rc.fail(fmt.Sprintf("unknown sub-request %d", sr.kind))
}
