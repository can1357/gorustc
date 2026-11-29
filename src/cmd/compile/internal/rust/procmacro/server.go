package procmacro

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"cmd/compile/internal/rust/base"
)

// server is one running proc-macro server process. The server handles one
// request at a time (it applies the request's environment and current
// directory process-wide while the macro runs), so a server is owned by a
// single goroutine for the duration of a request.
type server struct {
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	stdout  *bufio.Reader
	stderr  *tailWriter
	waitErr chan error // receives cmd.Wait's result once

	proto   Protocol // ProtocolPostcard or ProtocolJSON
	version uint32
	stray   io.Writer // receives bytes the macro printed to stdout

	stats *poolStats  // nil unless instrumentation is enabled
	inv   *invocation // timing of the request in flight (stats only)

	// capture, if set, receives every response frame (replay benchmarks).
	capture func(frame []byte)

	dead error // set once the process is unusable
	enc  pcEncoder
	wbuf []byte
	rbuf []byte

	// Per-request state, reused from one request to the next.
	codec  spanCodec
	fw     flatWriter
	msg    pcMessage
	spans  []base.Span
	dsc    decodeScratch
	intern map[string]string // decoded symbols, shared by successive outputs
	rc     reqCtx

	// The environment and working directory the process was started
	// with; a request sends only what differs from them.
	envVals map[string]string
	envSrc  []EnvVar // the request env last found equal to envVals
	dir     string
	envDiff []EnvVar
}

// spawnServer starts the server and performs the version handshake and span
// mode negotiation.
func spawnServer(path string, env []string, dir string, proto Protocol, strayOut, errOut io.Writer, stats *poolStats) (*server, error) {
	t0 := time.Now()
	cmd := exec.Command(path, "--format", proto.String())
	cmd.Env = append(env[:len(env):len(env)], "RUST_ANALYZER_INTERNALS_DO_NOT_USE=1")
	cmd.Dir = dir
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	tail := &tailWriter{out: errOut}
	cmd.Stderr = tail
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("starting proc-macro server %s: %w", path, err)
	}
	s := &server{
		cmd:     cmd,
		stdin:   stdin,
		stdout:  bufio.NewReaderSize(stdout, 64<<10),
		stderr:  tail,
		waitErr: make(chan error, 1),
		proto:   proto,
		stray:   strayOut,
		stats:   stats,
		envVals: make(map[string]string, len(env)),
		dir:     dir,
		intern:  make(map[string]string),
	}
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		s.envVals[k] = v
	}
	if dir == "" {
		s.dir, _ = os.Getwd()
	}
	go func() {
		err := cmd.Wait()
		stats.addExit(cmd.ProcessState)
		s.waitErr <- err
	}()
	if err := s.handshake(); err != nil {
		s.kill()
		return nil, err
	}
	stats.addSpawn(time.Since(t0))
	return s, nil
}

func (s *server) handshake() error {
	switch s.proto {
	case ProtocolPostcard:
		s.enc.buf = s.enc.buf[:0]
		pcVersionCheck(&s.enc)
		r, err := s.pcRoundtrip(nil)
		if err != nil {
			return err
		}
		if r.kind != respAPIVersionCheck {
			return s.protoErr("unexpected response to ApiVersionCheck")
		}
		s.version = r.num
	case ProtocolJSON:
		req, err := jsonVersionCheck()
		if err != nil {
			return err
		}
		tag, payload, err := s.jsonRoundtrip(req)
		if err != nil {
			return err
		}
		if tag != "ApiVersionCheck" {
			return s.protoErr("unexpected response %q to ApiVersionCheck", tag)
		}
		var v uint32
		if err := json.Unmarshal(payload, &v); err != nil {
			return s.protoErr("%v", err)
		}
		s.version = v
	}
	if s.version < apiExtendedLeafData || s.version > apiHashedAstID {
		return fmt.Errorf("proc-macro server %s speaks API version %d; versions %d..%d are supported",
			s.cmd.Path, s.version, apiExtendedLeafData, apiHashedAstID)
	}
	mode := uint32(0)
	switch s.proto {
	case ProtocolPostcard:
		s.enc.buf = s.enc.buf[:0]
		pcSetConfig(&s.enc)
		r, err := s.pcRoundtrip(nil)
		if err != nil {
			return err
		}
		if r.kind != respSetConfig {
			return s.protoErr("unexpected response to SetConfig")
		}
		mode = r.num
	case ProtocolJSON:
		req, err := jsonSetConfig()
		if err != nil {
			return err
		}
		tag, payload, err := s.jsonRoundtrip(req)
		if err != nil {
			return err
		}
		var cfg struct {
			SpanMode string `json:"span_mode"`
		}
		if tag != "SetConfig" || json.Unmarshal(payload, &cfg) != nil {
			return s.protoErr("unexpected response %q to SetConfig", tag)
		}
		if cfg.SpanMode == "RustAnalyzer" {
			mode = spanModeRustAnalyzer
		}
	}
	if mode != spanModeRustAnalyzer {
		return fmt.Errorf("proc-macro server %s refused rust-analyzer span mode", s.cmd.Path)
	}
	return nil
}

// listMacros asks the server for the macros of a dylib. msg is non-empty
// when the server could not load the library.
func (s *server) listMacros(path string) ([]Macro, string, error) {
	switch s.proto {
	case ProtocolPostcard:
		s.enc.buf = s.enc.buf[:0]
		pcListMacros(&s.enc, path)
		r, err := s.pcRoundtrip(nil)
		if err != nil {
			return nil, "", err
		}
		if r.kind != respListMacros {
			return nil, "", s.protoErr("unexpected response to ListMacros")
		}
		return r.macros, r.msg, nil
	default:
		req, err := jsonListMacros(path)
		if err != nil {
			return nil, "", err
		}
		tag, payload, err := s.jsonRoundtrip(req)
		if err != nil {
			return nil, "", err
		}
		if tag != "ListMacros" {
			return nil, "", s.protoErr("unexpected response %q to ListMacros", tag)
		}
		ms, msg, err := jsonListResult(payload)
		if err != nil {
			return nil, "", s.protoErr("%v", err)
		}
		return ms, msg, nil
	}
}

// requestEnv returns the variables of env that differ from the
// process's environment: only those are sent with a request (the server
// sets each one with setenv and restores it afterwards, which costs more
// than the macro for small expansions).
func (s *server) requestEnv(env []EnvVar) []EnvVar {
	if sendFullEnv {
		return env
	}
	if len(env) == 0 || (len(env) == len(s.envSrc) && &env[0] == &s.envSrc[0]) {
		return nil
	}
	diff := s.envDiff[:0]
	for _, kv := range env {
		if v, ok := s.envVals[kv.Name]; !ok || v != kv.Value {
			diff = append(diff, kv)
		}
	}
	s.envDiff = diff
	if len(diff) == 0 {
		s.envSrc = env
	}
	return diff
}

// sendFullEnv makes every request carry its whole environment, as before
// processes were started with the crate's environment (measurements only).
var sendFullEnv = false

// requestCwd returns the working directory to send: none if it is the
// process's own.
func (s *server) requestCwd(cwd string) (string, bool) {
	if cwd == "" || cwd == s.dir {
		return "", false
	}
	return cwd, true
}

// encodeExpand writes the bidirectional ExpandMacro request for req into
// s.enc.buf, reusing the server's span and string tables. s.codec holds
// the request's span table afterwards.
func (s *server) encodeExpand(lib string, req *ExpandRequest) error {
	c := &s.codec
	c.reset(req.CallSite, req.Sources)
	s.fw.codec = c
	// Same table order as rust-analyzer: def, call, mixed site first.
	def := c.id(req.DefSite)
	call := c.callSiteID()
	mixed := c.id(req.MixedSite)
	e := &s.enc
	e.buf = e.buf[:0]
	e.varint(bmRequest)
	e.varint(reqExpandMacro)
	e.str(lib)
	env := s.requestEnv(req.Env)
	e.varint(uint64(len(env)))
	for _, kv := range env {
		e.str(kv.Name)
		e.str(kv.Value)
	}
	e.optStr(s.requestCwd(req.Cwd))
	if err := s.fw.encode(req.Input); err != nil {
		return err
	}
	e.flat(&s.fw.ft)
	e.str(req.Macro)
	if req.Kind == MacroAttr {
		if err := s.fw.encode(req.Attr); err != nil {
			return err
		}
		e.buf = append(e.buf, 1)
		e.flat(&s.fw.ft)
	} else {
		e.buf = append(e.buf, 0)
	}
	e.u32(def)
	e.u32(call)
	e.u32(mixed)
	e.u32s(c.table)
	return nil
}

// jsonExpand builds the legacy JSON ExpandMacro request for req.
func (s *server) jsonExpand(lib string, req *ExpandRequest) ([]byte, error) {
	c := &s.codec
	c.reset(req.CallSite, req.Sources)
	m := expandMsg{lib: lib, env: s.requestEnv(req.Env), name: req.Macro}
	m.cwd, m.hasCurrent = s.requestCwd(req.Cwd)
	m.def = c.id(req.DefSite)
	m.call = c.callSiteID()
	m.mixed = c.id(req.MixedSite)
	var err error
	if m.body, err = encodeStream(c, req.Input); err != nil {
		return nil, err
	}
	if req.Kind == MacroAttr {
		attrs, err := encodeStream(c, req.Attr)
		if err != nil {
			return nil, err
		}
		m.attrs = &attrs
	}
	m.spanTable = c.table
	return jsonExpandRequest(&m)
}

// expand runs one expansion of req in library lib. sub answers the
// server's sub-requests. A non-empty panicMsg is the macro's panic (or
// cancellation) message. The response aliases server buffers that are
// valid until the next request.
func (s *server) expand(lib string, req *ExpandRequest, sub func(subRequest) subResponse) (resp *expandResp, panicMsg string, failed bool, err error) {
	switch s.proto {
	case ProtocolPostcard:
		var t0 time.Time
		if s.inv != nil {
			t0 = time.Now()
		}
		if err := s.encodeExpand(lib, req); err != nil {
			return nil, "", false, err
		}
		if s.inv != nil {
			t1 := time.Now()
			s.inv.encode += t1.Sub(t0)
			t0 = t1
		}
		r, err := s.pcRoundtrip(sub)
		if s.inv != nil {
			s.inv.wire += time.Since(t0) - s.inv.sub - s.inv.decode
		}
		if err != nil {
			return nil, "", false, err
		}
		if r.kind != respExpandMacro {
			return nil, "", false, s.protoErr("unexpected response to ExpandMacro")
		}
		return &r.expand, r.msg, r.failed, nil
	default:
		body, err := s.jsonExpand(lib, req)
		if err != nil {
			return nil, "", false, err
		}
		tag, payload, err := s.jsonRoundtrip(body)
		if err != nil {
			return nil, "", false, err
		}
		if tag != "ExpandMacroExtended" {
			return nil, "", false, s.protoErr("unexpected response %q to ExpandMacro", tag)
		}
		r, msg, failed, err := jsonExpandResult(payload)
		if err != nil {
			return nil, "", false, s.protoErr("%v", err)
		}
		return &r, msg, failed, nil
	}
}

// pcRoundtrip sends the message in s.enc and reads messages until a
// Response arrives, answering sub-requests with sub.
func (s *server) pcRoundtrip(sub func(subRequest) subResponse) (*pcResponse, error) {
	if err := s.writeFrame(s.enc.buf); err != nil {
		return nil, err
	}
	for {
		frame, err := s.stdout.ReadSlice(0)
		if err == bufio.ErrBufferFull {
			frame, err = s.readLongFrame(frame)
		}
		if err != nil {
			return nil, s.ioErr(err)
		}
		var td time.Time
		if s.inv != nil {
			s.inv.bytesIn += int64(len(frame))
			td = time.Now()
		}
		m, err := s.decodeFrame(frame)
		if s.inv != nil {
			s.inv.decode += time.Since(td)
		}
		if err != nil {
			return nil, err
		}
		if m.kind == bmResponse {
			if s.capture != nil {
				s.capture(frame)
			}
			return &m.resp, nil
		}
		var r subResponse
		var ts time.Time
		if s.inv != nil {
			ts = time.Now()
		}
		if sub == nil {
			r = cancelResponse("the server must not send sub-requests outside macro expansion")
		} else {
			r = sub(m.sub)
		}
		if s.inv != nil {
			s.inv.subRequests++
			s.inv.sub += time.Since(ts)
		}
		s.enc.buf = s.enc.buf[:0]
		pcSubResponse(&s.enc, &r)
		if err := s.writeFrame(s.enc.buf); err != nil {
			return nil, err
		}
	}
}

// decodeFrame decodes one COBS frame holding a Response or SubRequest.
// Output a macro printed to stdout precedes the frame on the same stream;
// if the frame does not decode, the longest suffix that decodes completely
// is taken as the message and the prefix is forwarded to the stray-output
// writer.
func (s *server) decodeFrame(frame []byte) (*pcMessage, error) {
	if m, ok := s.tryDecodeFrame(frame); ok {
		return m, nil
	}
	for i := 1; i < len(frame)-1; i++ {
		if m, ok := s.tryDecodeFrame(frame[i:]); ok {
			if s.stray != nil {
				s.stray.Write(frame[:i])
			}
			return m, nil
		}
	}
	return nil, s.protoErr("undecodable message from server (%d bytes)", len(frame))
}

// tryDecodeFrame decodes a copy of frame (COBS decoding is in place and
// frame may be needed again) and requires every byte to be consumed.
func (s *server) tryDecodeFrame(frame []byte) (*pcMessage, bool) {
	s.rbuf = append(s.rbuf[:0], frame...)
	body, err := cobsDecode(s.rbuf)
	if err != nil {
		return nil, false
	}
	if len(s.intern) > 1<<16 {
		clear(s.intern)
	}
	d := pcDecoder{buf: body, intern: s.intern}
	m := &s.msg
	if !m.decode(&d) || d.err != nil || len(d.buf) != 0 {
		return nil, false
	}
	return m, true
}

func (s *server) readLongFrame(prefix []byte) ([]byte, error) {
	buf := append([]byte(nil), prefix...)
	for {
		chunk, err := s.stdout.ReadSlice(0)
		buf = append(buf, chunk...)
		if err != bufio.ErrBufferFull {
			return buf, err
		}
	}
}

func (s *server) writeFrame(msg []byte) error {
	s.wbuf = cobsEncode(s.wbuf[:0], msg)
	if s.inv != nil {
		s.inv.bytesOut += int64(len(s.wbuf))
	}
	if _, err := s.stdin.Write(s.wbuf); err != nil {
		return s.ioErr(err)
	}
	return nil
}

// jsonRoundtrip sends one JSON line and returns the response's tag and
// payload. Lines not starting with '{' are output the macro printed.
func (s *server) jsonRoundtrip(req []byte) (string, []byte, error) {
	s.wbuf = append(append(s.wbuf[:0], req...), '\n')
	if _, err := s.stdin.Write(s.wbuf); err != nil {
		return "", nil, s.ioErr(err)
	}
	for {
		line, err := s.stdout.ReadBytes('\n')
		if err != nil {
			return "", nil, s.ioErr(err)
		}
		if len(line) == 0 || line[0] != '{' {
			if s.stray != nil {
				s.stray.Write(line)
			}
			continue
		}
		tag, payload, err := jsonResponse(line)
		if err != nil {
			return "", nil, s.protoErr("%v", err)
		}
		return tag, payload, nil
	}
}

// ServerError reports that a proc-macro server process failed: it crashed
// or exited (including a macro aborting the process), or violated the
// protocol. The process is replaced for later requests.
type ServerError struct {
	Msg    string
	Stderr string // the tail of the server's stderr, if any
}

func (e *ServerError) Error() string {
	if e.Stderr == "" {
		return e.Msg
	}
	return e.Msg + ": " + e.Stderr
}

// ioErr marks the server dead after a pipe failure and describes how the
// process ended.
func (s *server) ioErr(err error) error {
	if s.dead != nil {
		return s.dead
	}
	msg := fmt.Sprintf("proc-macro server (pid %d) failed: %v", s.cmd.Process.Pid, err)
	if errors.Is(err, io.EOF) || errors.Is(err, os.ErrClosed) || errors.Is(err, io.ErrClosedPipe) || isEPIPE(err) {
		// The process is gone or going; make sure, then report its status.
		s.cmd.Process.Kill()
		werr := <-s.waitErr
		s.waitErr <- werr
		if werr != nil {
			msg = fmt.Sprintf("proc-macro server (pid %d) exited: %v", s.cmd.Process.Pid, werr)
		} else {
			msg = fmt.Sprintf("proc-macro server (pid %d) exited", s.cmd.Process.Pid)
		}
	}
	s.dead = &ServerError{Msg: msg, Stderr: s.stderr.String()}
	s.kill()
	return s.dead
}

func (s *server) protoErr(format string, args ...any) error {
	if s.dead != nil {
		return s.dead
	}
	s.dead = &ServerError{Msg: "proc-macro protocol error: " + fmt.Sprintf(format, args...), Stderr: s.stderr.String()}
	s.kill()
	return s.dead
}

// terminate kills the process and waits until it has exited.
func (s *server) terminate() {
	s.kill()
	werr := <-s.waitErr
	s.waitErr <- werr
}

// kill terminates the process (idempotent, safe concurrently with I/O).
func (s *server) kill() {
	s.cmd.Process.Kill()
	s.stdin.Close()
}

func isEPIPE(err error) bool {
	var pe *os.PathError
	return errors.As(err, &pe) && pe.Err != nil && pe.Err.Error() == "broken pipe"
}

// tailWriter forwards the server's stderr (what the macros print) and keeps
// the last bytes for error reports.
type tailWriter struct {
	out io.Writer
	mu  sync.Mutex
	buf []byte
}

const tailSize = 4 << 10

func (t *tailWriter) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.out != nil {
		t.out.Write(p)
	}
	t.buf = append(t.buf, p...)
	if len(t.buf) > tailSize {
		t.buf = append(t.buf[:0], t.buf[len(t.buf)-tailSize:]...)
	}
	return len(p), nil
}

func (t *tailWriter) setOut(w io.Writer) {
	t.mu.Lock()
	t.out = w
	t.mu.Unlock()
}

func (t *tailWriter) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(bytes.TrimSpace(t.buf))
}
