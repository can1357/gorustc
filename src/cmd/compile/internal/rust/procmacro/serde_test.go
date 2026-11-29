package procmacro

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/syntax"
)

// Real-world check: serde_derive built by the same toolchain for the pi
// workspace. PROCMACRO_SERDE_DERIVE names the dylib explicitly; otherwise
// /work/pi/target/*/deps is searched for one the server can load (dylibs
// built by other toolchains are rejected by the server).

func serdeDerive(t testing.TB, p *Pool) *Library {
	t.Helper()
	cands := filepath.SplitList(os.Getenv("PROCMACRO_SERDE_DERIVE"))
	if len(cands) == 0 {
		cands, _ = filepath.Glob("/work/pi/target/*/deps/libserde_derive-*.so")
	}
	var errs []string
	for _, c := range cands {
		lib, err := p.Load(c)
		if err == nil {
			return lib
		}
		errs = append(errs, err.Error())
	}
	t.Skipf("no loadable serde_derive dylib (%d candidates): %s", len(cands), strings.Join(errs, "; "))
	return nil
}

const serdeInput = `/// A configuration entry.
#[serde(rename_all = "camelCase", deny_unknown_fields)]
pub struct Config<'a, T: Clone> where T: Default {
    #[serde(default)]
    pub name: &'a str,
    #[serde(skip_serializing_if = "Option::is_none", rename = "val")]
    pub value: Option<T>,
    /// Items, in order.
    pub items: Vec<u32>,
    #[serde(flatten)]
    extra: std::collections::HashMap<String, u8>,
}
`

func serdeRequest(sm *base.SourceMap, in syntax.TokenStream, mac string) ExpandRequest {
	cs := in.Span()
	return ExpandRequest{Macro: mac, Kind: MacroDerive, Input: in, CallSite: cs, DefSite: cs, MixedSite: cs, Sources: sm}
}

func TestSerdeDerive(t *testing.T) {
	testDylib(t) // toolchain present
	p := NewPoolWithOptions(serverPath(), 2, PoolOptions{Env: testEnv()})
	defer p.Close()
	lib := serdeDerive(t, p)
	t.Logf("serde_derive: %s, macros %v", lib.Path(), lib.Macros())
	sm := base.NewSourceMap()
	_, in := newTestFile(t, sm, "/proj/src/config.rs", serdeInput)
	for mac, impl := range map[string]string{
		"Serialize":   "impl < 'a, T : Clone > _serde :: Serialize for Config < 'a, T > where T : Default, T : _serde :: Serialize",
		"Deserialize": "impl < 'de : 'a, 'a, T : Clone > _serde :: Deserialize < 'de > for Config < 'a, T > where T : Default",
	} {
		out := mustExpand(t, lib, serdeRequest(sm, in, mac))
		s := text(out)
		if !strings.Contains(strings.Join(strings.Fields(s), " "), impl) {
			t.Errorf("%s output lacks %q:\n%s", mac, impl, s)
		}
		if os.Getenv("PROCMACRO_SHOW") != "" {
			t.Logf("#[derive(%s)] output:\n%s", mac, s)
		} else {
			t.Logf("#[derive(%s)]: %d top-level trees, %d bytes of text", mac, out.Len(), len(s))
		}
	}
}

func BenchmarkSerdeDerive(b *testing.B) {
	testDylib(b)
	for _, n := range []int{1, 8} {
		b.Run(map[int]string{1: "single", 8: "pool8"}[n], func(b *testing.B) {
			p := NewPoolWithOptions(serverPath(), n, PoolOptions{Env: testEnv()})
			defer p.Close()
			lib := serdeDerive(b, p)
			sm := base.NewSourceMap()
			_, in := newTestFile(b, sm, "/proj/src/config.rs", serdeInput)
			req := serdeRequest(sm, in, "Serialize")
			// Start all servers before timing.
			var wg sync.WaitGroup
			for range n {
				wg.Add(1)
				go func() { defer wg.Done(); lib.Expand(req) }()
			}
			wg.Wait()
			var next atomic.Int64
			b.ResetTimer()
			for range n {
				wg.Add(1)
				go func() {
					defer wg.Done()
					for next.Add(1) <= int64(b.N) {
						if _, err := lib.Expand(req); err != nil {
							b.Error(err)
						}
					}
				}()
			}
			wg.Wait()
			b.ReportMetric(float64(b.N)/b.Elapsed().Seconds(), "expansions/s")
		})
	}
}

// BenchmarkSessionStartup measures a fresh session's first expansion:
// process spawn, handshake, dylib load in the new process, expansion and
// Close. The library's macro list is cached pool-wide, so sessions never
// list macros.
func BenchmarkSessionStartup(b *testing.B) {
	testDylib(b)
	// run starts b.N sessions, par at a time; ms/session is the latency of
	// one session's start + first expansion + close.
	run := func(b *testing.B, lib *Library, req ExpandRequest, par int) {
		var next atomic.Int64
		var wg sync.WaitGroup
		b.ResetTimer()
		for range par {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for next.Add(1) <= int64(b.N) {
					s := lib.pool.NewSession()
					if _, err := lib.ExpandIn(s, req); err != nil {
						b.Error(err)
					}
					s.Close()
				}
			}()
		}
		wg.Wait()
		b.ReportMetric(float64(b.Elapsed().Microseconds())/1000/float64(b.N)*float64(par), "ms/session")
		b.ReportMetric(float64(b.N)/b.Elapsed().Seconds(), "sessions/s")
	}
	for _, par := range []int{1, 8} {
		b.Run(fmt.Sprintf("testmacros-identity-par%d", par), func(b *testing.B) {
			_, lib := newTestPool(b, 1, PoolOptions{MaxProcesses: 64})
			run(b, lib, ExpandRequest{Macro: "identity", Kind: MacroBang}, par)
		})
		b.Run(fmt.Sprintf("serde-Serialize-par%d", par), func(b *testing.B) {
			p := NewPoolWithOptions(serverPath(), 1, PoolOptions{Env: testEnv(), MaxProcesses: 64})
			defer p.Close()
			lib := serdeDerive(b, p)
			sm := base.NewSourceMap()
			_, in := newTestFile(b, sm, "/proj/src/config.rs", serdeInput)
			run(b, lib, serdeRequest(sm, in, "Serialize"), par)
		})
	}
}
