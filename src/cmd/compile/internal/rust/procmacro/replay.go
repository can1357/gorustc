package procmacro

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"sort"

	"cmd/compile/internal/rust/syntax"
)

// Replay logs: reuse of a stateful proc macro's expansions in a later
// compile of the same crate (design §2.C, C2 "stateful").
//
// A stateful macro's output for invocation k may depend on invocations
// 0..k-1 of the crate, so expansions can only be reused as a prefix. A
// [Session] opened with the previous compile's log serves invocation k of a
// library from it as long as the keys of invocations 0..k of that library
// match the log, without starting a process. At the first mismatch it
// starts the process, re-runs invocations 0..k-1 with their current inputs
// (the macro is assumed deterministic, so it rebuilds the same state and
// must reproduce the outputs already served; a difference is a
// [ReplayDivergence]), and continues live.
//
// Keys are computed by the caller (expand), which alone can make spans
// relative and hash hygiene contexts stably. A body-insensitive invocation
// (see [BodyInsensitive]) can carry a key that ignores its body; such an
// entry is reused through [BodySplicer.Splice], which puts the current body
// into the cached output. An entry is stored with the body-masked key only
// if the live output passed [BodySplicer.Check].

// ReplayLog is the log of one session's stateful expansions: the PMLOG
// payload of the crate's front-end state. Its token streams are encoded by
// the metadata container with the crate's span and hygiene codec.
type ReplayLog struct {
	Libs []LibLog
}

// LibLog is the ordered log of one proc-macro library in a session.
type LibLog struct {
	// Fingerprint is the dylib's content hash ([Library.Fingerprint]).
	Fingerprint [32]byte
	// EnvHash covers the values of the environment variables the
	// library's class lists and the session's working directory. A
	// mismatch on either field disables reuse of the whole log.
	EnvHash [32]byte
	Entries []LogEntry
}

// LogEntry is one expansion.
type LogEntry struct {
	Macro string
	Kind  MacroKind
	// Key identifies the invocation (ExpandRequest.Key), or its body-masked
	// key (ExpandRequest.MaskedKey) when Masked is set.
	Key    [32]byte
	Masked bool
	// PositionDependent marks an output computed with absolute position
	// information (ExpandResult.PositionDependent); it is never served.
	PositionDependent bool
	// Input and Attr are the invocation's tokens, Output the expansion
	// (as served, i.e. with the current body spliced in).
	Input, Attr, Output syntax.TokenStream
}

// BodySplicer is implemented by the caller for invocations of
// body-insensitive attribute macros on `fn` items.
type BodySplicer interface {
	// Check reports whether a live output contains the input's body group
	// verbatim (with its original spans), so that a later body-only edit
	// can be spliced.
	Check(input, output syntax.TokenStream) bool
	// Splice returns cachedOutput with the body group of cachedInput
	// replaced by the current invocation's body group, or false if it
	// cannot be found.
	Splice(cachedInput, cachedOutput syntax.TokenStream) (syntax.TokenStream, bool)
}

// ReplayDivergence reports that re-running a library's invocations 0..k-1
// to rebuild its state produced a different output for invocation Index
// than the one served from the log: the macro is not deterministic in its
// input sequence. The caller must restart the crate's expansion without a
// log.
type ReplayDivergence struct {
	Lib   string
	Macro string
	Index int
}

func (e *ReplayDivergence) Error() string {
	return fmt.Sprintf("proc macro `%s` (%s): re-running invocation %d of the replay log gave a different output", e.Macro, e.Lib, e.Index)
}

// libReplay is a session's replay state for one stateful library.
type libReplay struct {
	lib  *Library
	prev []LogEntry // the previous compile's entries, nil if unusable
	live bool       // the process holds this library's state
	// served are the invocations answered so far, in order, with their
	// current requests and the outputs returned.
	served []servedEntry
	log    LibLog
}

type servedEntry struct {
	req ExpandRequest
	out syntax.TokenStream
}

// envHash hashes the listed environment variables (all of them for
// [EnvAll]) of env and cwd.
func envHash(env []EnvVar, listed []string, cwd string) [32]byte {
	h := sha256.New()
	var all bool
	want := map[string]bool{}
	for _, k := range listed {
		if k == EnvAll {
			all = true
		}
		want[k] = true
	}
	vars := make([]EnvVar, 0, len(listed))
	for _, kv := range env {
		if all || want[kv.Name] {
			vars = append(vars, kv)
		}
	}
	sort.Slice(vars, func(i, j int) bool { return vars[i].Name < vars[j].Name })
	var n [8]byte
	writeStr := func(s string) {
		binary.LittleEndian.PutUint64(n[:], uint64(len(s)))
		h.Write(n[:])
		h.Write([]byte(s))
	}
	for _, kv := range vars {
		writeStr(kv.Name)
		writeStr(kv.Value)
	}
	writeStr("\x00cwd")
	writeStr(cwd)
	var out [32]byte
	copy(out[:], h.Sum(nil))
	return out
}

// replayState returns the session's replay state for l, setting it up on
// first use from the previous log. Called with reqMu held.
func (s *Session) replayState(l *Library, req *ExpandRequest) (*libReplay, error) {
	if r := s.replays[l]; r != nil {
		return r, nil
	}
	fp, err := l.Fingerprint()
	if err != nil {
		return nil, err
	}
	_, env := l.Class()
	r := &libReplay{lib: l, log: LibLog{Fingerprint: fp, EnvHash: envHash(req.Env, env, req.Cwd)}}
	if s.prevLog != nil {
		for i := range s.prevLog.Libs {
			pl := &s.prevLog.Libs[i]
			if pl.Fingerprint == fp && pl.EnvHash == r.log.EnvHash {
				r.prev = pl.Entries
			}
		}
	}
	if s.replays == nil {
		s.replays = make(map[*Library]*libReplay)
	}
	s.replays[l] = r
	s.replayOrder = append(s.replayOrder, r)
	return r, nil
}

// cached returns the output the log holds for the next invocation of r if
// req matches it.
func (r *libReplay) cached(req *ExpandRequest) (out syntax.TokenStream, entry *LogEntry, ok bool) {
	k := len(r.served)
	if r.live || k >= len(r.prev) {
		return syntax.TokenStream{}, nil, false
	}
	e := &r.prev[k]
	if e.PositionDependent || e.Macro != req.Macro || e.Kind != req.Kind {
		return syntax.TokenStream{}, nil, false
	}
	if !e.Masked {
		if e.Key != req.Key {
			return syntax.TokenStream{}, nil, false
		}
		return e.Output, e, true
	}
	if req.Splice == nil || e.Key != req.MaskedKey {
		return syntax.TokenStream{}, nil, false
	}
	out, ok = req.Splice.Splice(e.Input, e.Output)
	return out, e, ok
}

// replayExpand runs req of stateful library l with the replay log. Called
// with reqMu held.
func (s *Session) replayExpand(l *Library, req *ExpandRequest) (ExpandResult, error) {
	r, err := s.replayState(l, req)
	if err != nil {
		return ExpandResult{}, err
	}
	out, e, hit := r.cached(req)
	if hit && !s.verify {
		r.served = append(r.served, servedEntry{req: *req, out: out})
		r.log.Entries = append(r.log.Entries, LogEntry{Macro: req.Macro, Kind: req.Kind, Key: e.Key, Masked: e.Masked,
			Input: req.Input, Attr: req.Attr, Output: out})
		return ExpandResult{Output: out, Replayed: true}, nil
	}
	if !r.live {
		// Rebuild the library's state: re-run what was served, in order,
		// with the current inputs, and check the outputs.
		r.live = true
		for i := range r.served {
			se := &r.served[i]
			res, err := s.liveExpand(l, &se.req)
			if err != nil {
				return ExpandResult{}, err
			}
			if !streamsEqual(res.Output, se.out) {
				return ExpandResult{}, &ReplayDivergence{Lib: l.path, Macro: se.req.Macro, Index: i}
			}
		}
	}
	res, err := s.liveExpand(l, req)
	if err != nil {
		return ExpandResult{}, err
	}
	if hit && s.verify && !streamsEqual(res.Output, out) {
		return ExpandResult{}, &ReplayDivergence{Lib: l.path, Macro: req.Macro, Index: len(r.served)}
	}
	entry := LogEntry{Macro: req.Macro, Kind: req.Kind, Key: req.Key, PositionDependent: res.PositionDependent,
		Input: req.Input, Attr: req.Attr, Output: res.Output}
	if req.Splice != nil && req.MaskedKey != ([32]byte{}) && req.Splice.Check(req.Input, res.Output) {
		entry.Key, entry.Masked = req.MaskedKey, true
	}
	r.served = append(r.served, servedEntry{req: *req, out: res.Output})
	r.log.Entries = append(r.log.Entries, entry)
	return res, nil
}

// Log returns the replay log of the session's stateful expansions so far,
// in first-use order of the libraries. Libraries expanded without keys are
// not logged.
func (s *Session) Log() *ReplayLog {
	s.reqMu.Lock()
	defer s.reqMu.Unlock()
	out := &ReplayLog{}
	for _, r := range s.replayOrder {
		ll := r.log
		ll.Entries = append([]LogEntry(nil), r.log.Entries...)
		out.Libs = append(out.Libs, ll)
	}
	return out
}

// streamsEqual compares token streams exactly: kinds, payloads, spans,
// spacing, delimiters and delimiter spans.
func streamsEqual(a, b syntax.TokenStream) bool {
	x, y := a.Trees(), b.Trees()
	if len(x) != len(y) {
		return false
	}
	for i := range x {
		p, q := &x[i], &y[i]
		if (p.Group == nil) != (q.Group == nil) {
			return false
		}
		if p.Group == nil {
			if p.Token != q.Token || p.Spacing != q.Spacing {
				if !p.Token.SameKind(q.Token) || p.Token.Span != q.Token.Span || p.Spacing != q.Spacing ||
					p.Token.UninterpolatedSpan() != q.Token.UninterpolatedSpan() {
					return false
				}
			}
			continue
		}
		g, h := p.Group, q.Group
		if g.Delim != h.Delim || g.DSpan != h.DSpan || g.Spacing != h.Spacing || !streamsEqual(g.Stream, h.Stream) {
			return false
		}
	}
	return true
}
