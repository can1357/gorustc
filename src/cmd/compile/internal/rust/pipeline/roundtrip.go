package pipeline

import (
	"fmt"
	"os"
	"runtime"
	"sync"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/collect"
	"cmd/compile/internal/rust/lower"
	"cmd/compile/internal/rust/metadata"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/resolve"
	"cmd/compile/internal/rust/session"
)

// Metadata roundtrip mode (perf-design §2.6 M10): GORUSTC_METADATA=roundtrip
// keeps today's single-process build but serves every upstream crate from
// its encoded metadata. A first eager phase over a copy of the session
// (with its own source map) expands every crate; each loaded upstream
// crate is then closed, lowered and encoded in dependency order, and that
// whole state is dropped. The real eager phase then runs on the session
// with those crates loaded from the bytes (resolve's crate loader), so name
// resolution, macro expansion, lowering and every query of the root crate
// and of the crates still compiled from source read upstream crates only
// through metadata. GORUSTC_METADATA=roundtrip-sysroot limits it to the
// sysroot crates. Proc-macro crates (host crates) are never encoded.

// roundtripMode returns the crate filter of GORUSTC_METADATA, or nil when
// the variable is unset.
func roundtripMode() (func(c *session.Crate) bool, error) {
	switch m := os.Getenv("GORUSTC_METADATA"); m {
	case "":
		return nil, nil
	case "roundtrip":
		return func(*session.Crate) bool { return true }, nil
	case "roundtrip-sysroot":
		return func(c *session.Crate) bool { return c.IsSysroot }, nil
	default:
		return nil, fmt.Errorf("GORUSTC_METADATA=%q: expected roundtrip or roundtrip-sysroot", m)
	}
}

// roundtripCrates runs the first eager phase over a copy of sess and
// returns the metadata of the loaded upstream crates select accepts.
func roundtripCrates(sess *session.Session, selectCrate func(*session.Crate) bool) (map[base.CrateNum][]byte, error) {
	s1 := *sess
	s1.Sources = base.NewSourceMap()
	done := sess.Timings.Start("metadata roundtrip: source eager phase")
	tcx, err := sourceFrontend(&s1)
	done()
	defer resolve.Release(&s1)
	if err != nil {
		return nil, err
	}
	jobs := sess.Opts.Jobs
	if jobs <= 0 {
		jobs = runtime.GOMAXPROCS(0)
	}
	out := map[base.CrateNum][]byte{}
	done = sess.Timings.Start("metadata roundtrip: lower and encode")
	defer done()
	for _, c := range s1.Graph.Crates {
		if c.Num == s1.Graph.Root || c.ProcMacroDylib != "" || !tcx.CrateLoaded(c.Num) || !selectCrate(c) {
			continue
		}
		resolve.ForCrate(tcx, c.Num).ForceLateResolution(tcx)
		collect.ForceCrateDefs(tcx, c.Num)
		lower.LowerCrate(tcx, c.Num, jobs)
		data, err := metadata.Encode(tcx, c.Num)
		if err != nil {
			return nil, err
		}
		out[c.Num] = data
		if err := dumpInterfaceHash(data); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// dumpInterfaceHash appends `<crate> <interface hash>` to the file named
// by GORUSTC_DUMP_IFACE_HASH, if set (edit-sequence tests compare it
// between incremental and from-scratch builds).
func dumpInterfaceHash(data []byte) error {
	path := os.Getenv("GORUSTC_DUMP_IFACE_HASH")
	if path == "" {
		return nil
	}
	h, err := metadata.ReadHeader(data)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o666)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(f, "%s %x\n", h.Name, h.InterfaceHash)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

// installRoundtrip makes the eager phase of sess load the crates of blobs
// from their metadata.
func installRoundtrip(sess *session.Session, blobs map[base.CrateNum][]byte) {
	var register sync.Once
	resolve.SetCrateLoader(sess, func(tcx *middle.Ctxt, c *session.Crate) (bool, error) {
		data, ok := blobs[c.Num]
		if !ok {
			return false, nil
		}
		if _, err := metadata.Load(tcx, c.Num, data); err != nil {
			return false, err
		}
		register.Do(func() { metadata.Register(tcx) })
		return true, nil
	})
}
