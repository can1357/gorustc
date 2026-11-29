package procmacro

import (
	"encoding/json"
	"os"
	"sort"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// Instrumentation for measuring proc-macro cost: with
// GORUSTC_PROCMACRO_STATS=<file> a pool writes per-phase counters as JSON
// to <file> when it is closed. The counters are only maintained when the
// variable is set; otherwise every hook is a nil check.

// poolStats accumulates counters for one pool. All fields are updated
// atomically or under mu.
type poolStats struct {
	path string

	procs       atomic.Int64 // processes spawned
	spawnNs     atomic.Int64 // spawn + handshake
	invocations atomic.Int64
	encodeNs    atomic.Int64 // request construction (tokens -> wire bytes)
	wireNs      atomic.Int64 // first byte written -> response decoded, minus sub-request handling
	decodeNs    atomic.Int64 // response bytes -> token stream
	subRequests atomic.Int64
	subNs       atomic.Int64 // time spent answering sub-requests
	bytesOut    atomic.Int64
	bytesIn     atomic.Int64
	srvUserNs   atomic.Int64 // CPU of exited server processes
	srvSysNs    atomic.Int64

	mu     sync.Mutex
	perLib map[string]*libStats
}

type libStats struct {
	Invocations int64
	WireNs      int64
	EncodeNs    int64
	DecodeNs    int64
	BytesOut    int64
	BytesIn     int64
	SubRequests int64
}

func newPoolStats() *poolStats {
	p := os.Getenv("GORUSTC_PROCMACRO_STATS")
	if p == "" {
		return nil
	}
	return &poolStats{path: p, perLib: make(map[string]*libStats)}
}

// invocation is the timing of one expansion, filled in as it proceeds.
type invocation struct {
	start       time.Time
	encode      time.Duration
	wire        time.Duration
	decode      time.Duration
	sub         time.Duration
	subRequests int64
	bytesOut    int64
	bytesIn     int64
}

func (st *poolStats) add(lib string, inv *invocation) {
	if st == nil {
		return
	}
	st.invocations.Add(1)
	st.encodeNs.Add(int64(inv.encode))
	st.wireNs.Add(int64(inv.wire))
	st.decodeNs.Add(int64(inv.decode))
	st.subRequests.Add(inv.subRequests)
	st.subNs.Add(int64(inv.sub))
	st.bytesOut.Add(inv.bytesOut)
	st.bytesIn.Add(inv.bytesIn)
	st.mu.Lock()
	l := st.perLib[lib]
	if l == nil {
		l = &libStats{}
		st.perLib[lib] = l
	}
	l.Invocations++
	l.WireNs += int64(inv.wire)
	l.EncodeNs += int64(inv.encode)
	l.DecodeNs += int64(inv.decode)
	l.BytesOut += inv.bytesOut
	l.BytesIn += inv.bytesIn
	l.SubRequests += inv.subRequests
	st.mu.Unlock()
}

func (st *poolStats) addSpawn(d time.Duration) {
	if st == nil {
		return
	}
	st.procs.Add(1)
	st.spawnNs.Add(int64(d))
}

func (st *poolStats) addExit(ps *os.ProcessState) {
	if st == nil || ps == nil {
		return
	}
	if ru, ok := ps.SysUsage().(*syscall.Rusage); ok {
		st.srvUserNs.Add(ru.Utime.Nano())
		st.srvSysNs.Add(ru.Stime.Nano())
	}
}

// write dumps the counters to the configured file.
func (st *poolStats) write() {
	if st == nil {
		return
	}
	type libOut struct {
		Lib string
		libStats
	}
	out := struct {
		Procs, SpawnNs, Invocations, EncodeNs, WireNs, DecodeNs, SubRequests, SubNs int64
		BytesOut, BytesIn, ServerUserNs, ServerSysNs                                int64
		Libs                                                                        []libOut
	}{
		st.procs.Load(), st.spawnNs.Load(), st.invocations.Load(), st.encodeNs.Load(), st.wireNs.Load(),
		st.decodeNs.Load(), st.subRequests.Load(), st.subNs.Load(), st.bytesOut.Load(), st.bytesIn.Load(),
		st.srvUserNs.Load(), st.srvSysNs.Load(), nil,
	}
	st.mu.Lock()
	for k, v := range st.perLib {
		out.Libs = append(out.Libs, libOut{k, *v})
	}
	st.mu.Unlock()
	sort.Slice(out.Libs, func(i, j int) bool { return out.Libs[i].WireNs > out.Libs[j].WireNs })
	b, err := json.MarshalIndent(out, "", "  ")
	if err == nil {
		os.WriteFile(st.path, b, 0o644)
	}
}
