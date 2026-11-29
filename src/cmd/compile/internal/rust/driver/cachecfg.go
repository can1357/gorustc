package driver

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"cmd/compile/internal/rust/cache"
	"cmd/compile/internal/rust/session"
)

// linkStd applies the link-mode rule (perf-design §3.2): an explicit
// `-Z gorustc-link` wins, then an explicit `-C prefer-dynamic[=yes|no]`;
// otherwise executables, cdylibs and test harnesses link std dynamically
// at opt-level 0 (cargo's dev and test profiles, a bare `gorustc foo.rs`)
// and statically at opt-level ≥ 1. Staticlibs are always static.
func (inv *Invocation) linkStd(kind session.CrateType, optLevel int) session.LinkStdMode {
	if kind == session.CrateStaticlib {
		return session.LinkStdStatic
	}
	switch {
	case inv.Z.Link == "dynamic":
		return session.LinkStdDynamic
	case inv.Z.Link == "static":
		return session.LinkStdStatic
	case inv.CG.PreferDynamicSet:
		if inv.CG.PreferDynamic {
			return session.LinkStdDynamic
		}
		return session.LinkStdStatic
	case optLevel == 0:
		return session.LinkStdDynamic
	}
	return session.LinkStdStatic
}

// defaultCacheMode applies when GORUSTC_CACHE is unset. The caches are
// off by default while no stage stores entries: dependency recording
// (needed for cacheable misses) costs the hello compile ≈1.2 s and 2 GB
// of allocation for no hits. It becomes CacheOn when code generation
// stores instances (perf-design §3.10 C8).
const defaultCacheMode = session.CacheOff

// cacheOptions reads GORUSTC_CACHE (off, on, verify, verify=<fraction>),
// GORUSTC_CACHE_DIR and GORUSTC_CACHE_STATS. outDir is the absolute
// output directory, from which the cargo target dir is found.
func cacheOptions(getenv func(string) (string, bool), outDir string, timePasses bool) (session.CacheOptions, error) {
	var o session.CacheOptions
	mode, _ := getenv("GORUSTC_CACHE")
	switch {
	case mode == "":
		o.Mode = defaultCacheMode
	case mode == "on" || mode == "1":
	case mode == "off" || mode == "0":
		o.Mode = session.CacheOff
	case mode == "verify":
		o.Mode, o.VerifyRate = session.CacheVerify, 1
	case strings.HasPrefix(mode, "verify="):
		p, err := strconv.ParseFloat(mode[len("verify="):], 64)
		if err != nil || !(p > 0 && p <= 1) {
			return o, usagef("GORUSTC_CACHE=%s: the verify fraction must be a number in (0, 1]", mode)
		}
		o.Mode, o.VerifyRate = session.CacheVerify, p
	default:
		return o, usagef("GORUSTC_CACHE=%s: expected off, on, verify or verify=<fraction>", mode)
	}
	o.Stats = statsRequested(getenv) || timePasses
	if o.Mode == session.CacheOff {
		return o, nil
	}
	if d, _ := getenv("GORUSTC_CACHE_DIR"); d != "" {
		o.Dir = d
	} else if t := cargoTargetDir(outDir); t != "" {
		o.Dir = filepath.Join(t, "gorustc-cache")
	} else {
		d, err := CacheDir("cache")
		if err != nil {
			return o, fmt.Errorf("gorustc cache: %v (set GORUSTC_CACHE_DIR or GORUSTC_CACHE=off)", err)
		}
		o.Dir = d
	}
	return o, nil
}

// incrMode reads GORUSTC_INCR (off, on, verify; default off).
func incrMode(getenv func(string) (string, bool)) (session.IncrMode, error) {
	switch v, _ := getenv("GORUSTC_INCR"); v {
	case "", "off", "0":
		return session.IncrOff, nil
	case "on", "1":
		return session.IncrOn, nil
	case "verify":
		return session.IncrVerify, nil
	default:
		return 0, usagef("GORUSTC_INCR=%s: expected off, on or verify", v)
	}
}

// cargoTargetDir returns the nearest ancestor of dir (inclusive) holding
// cargo's CACHEDIR.TAG, which every target dir has, or "". Keeping the
// store there makes `cargo clean` remove it.
func cargoTargetDir(dir string) string {
	for d := dir; ; {
		if _, err := os.Lstat(filepath.Join(d, "CACHEDIR.TAG")); err == nil {
			return d
		}
		p := filepath.Dir(d)
		if p == d {
			return ""
		}
		d = p
	}
}

// cacheKey hashes everything outside an item's own inputs that can change
// the code generated for it: the compiler build, the target cfg stamp and
// the final artifact's codegen options. Path-only, lint, diagnostic and
// linker options are left out: they do not change object code.
func cacheKey(sess *session.Session, cfgStamp uint64) [32]byte {
	o := &sess.Opts
	h := sha256.New()
	var b [8]byte
	num := func(v uint64) {
		binary.LittleEndian.PutUint64(b[:], v)
		h.Write(b[:])
	}
	str := func(s string) {
		num(uint64(len(s)))
		h.Write([]byte(s))
	}
	flag := func(v bool) {
		if v {
			num(1)
		} else {
			num(0)
		}
	}
	str("gorustc-cache-key-v1")
	h.Write(sess.BuildID[:])
	num(cfgStamp)
	num(uint64(o.Kind))
	num(uint64(o.Panic))
	num(uint64(o.OptLevel))
	flag(o.OptSize)
	flag(o.OptimizeSSA)
	num(uint64(o.DebugInfo))
	num(uint64(o.LinkStd))
	flag(o.Test)
	flag(o.PanicAbortTests)
	root := sess.Graph.Crates[sess.Graph.Root]
	num(uint64(root.OptSize))
	flag(root.DebugAssertions)
	flag(root.OverflowChecks)
	flag(root.UbChecks)
	flag(root.ContractChecks)
	// MirOptions holds only scalars, strings and a slice of
	// {string, bool}: its %+v rendering is canonical.
	str(fmt.Sprintf("%+v", o.MirOptions))
	names := make([]string, 0, len(o.ZFlags))
	for n := range o.ZFlags {
		if !zFlagOutsideCacheKey(n) {
			names = append(names, n)
		}
	}
	sort.Strings(names)
	for _, n := range names {
		str(n)
		str(o.ZFlags[n])
	}
	var k [32]byte
	h.Sum(k[:0])
	return k
}

// zFlagOutsideCacheKey reports whether `-Z name` cannot change generated
// code. Every other -Z flag is part of the key: an unknown flag costs
// cache misses, never a wrong hit.
func zFlagOutsideCacheKey(name string) bool {
	switch name {
	case "unstable-options", "threads", "time-passes", "gorustc-time-passes",
		"gorustc-dump-graph", "unpretty", "checksum-hash-algorithm",
		"binary-dep-depinfo", "gorustc-linker", "macro-backtrace", "track-diagnostics",
		"terminal-urls", "ui-testing", "deduplicate-diagnostics":
		return true
	}
	return false
}

// openStore opens the cross-build cache store of sess (nothing when the
// caches are off). Opening is O(1); the store is closed by closeStore.
func openStore(sess *session.Session) error {
	if sess.Opts.Cache.Mode == session.CacheOff {
		return nil
	}
	// Under verify every hit is checksummed, not just the first per entry.
	s, err := cache.OpenWith(sess.Opts.Cache.Dir, cache.Options{Paranoid: sess.Opts.Cache.Mode == session.CacheVerify})
	if err != nil {
		return fmt.Errorf("%v (GORUSTC_CACHE=off disables the cache)", err)
	}
	sess.Store = s
	return nil
}

// closeStore closes the store of sess (which may compact it) and, when
// asked for, writes the stats line:
//
//	gorustc cache: instance 12/30 hit, 18 stored; mir 3/4 hit, 1 stored, 3 verified
func closeStore(sess *session.Session, w io.Writer) error {
	var err error
	var st cache.Stats
	if sess.Store != nil {
		st = sess.Store.Stats()
		err = sess.Store.Close()
		sess.Store = nil
	}
	if !sess.Opts.Cache.Stats {
		return err
	}
	if sess.Opts.Cache.Mode == session.CacheOff {
		fmt.Fprintln(w, "gorustc cache: off")
		return err
	}
	verified := sess.CacheVerified.Counts()
	var parts []string
	for k := range cache.Kind(cache.MaxKinds) {
		ks := st.Kinds[k]
		name := cacheKindName(k)
		if ks.Hits+ks.Misses+ks.Puts+ks.Dropped == 0 && verified[name] == 0 {
			continue
		}
		p := fmt.Sprintf("%s %d/%d hit, %d stored", name, ks.Hits, ks.Hits+ks.Misses, ks.Puts)
		if ks.Dropped > 0 {
			p += fmt.Sprintf(", %d dropped", ks.Dropped)
		}
		if n := verified[name]; n > 0 {
			p += fmt.Sprintf(", %d verified", n)
		}
		parts = append(parts, p)
	}
	if st.Corrupt > 0 {
		parts = append(parts, fmt.Sprintf("%d corrupt entries", st.Corrupt))
	}
	if len(parts) == 0 {
		parts = append(parts, "no lookups")
	}
	fmt.Fprintf(w, "gorustc cache: %s\n", strings.Join(parts, "; "))
	return err
}

// cacheKindName is the family name of a cache kind in the stats line and
// in session.CacheVerified.
func cacheKindName(k cache.Kind) string {
	switch k {
	case cache.KindInstance:
		return "instance"
	case cache.KindMIR:
		return "mir"
	case cache.KindTypeckFacts:
		return "typeck-facts"
	case cache.KindTypeckResults:
		return "typeck"
	case cache.KindMetadata:
		return "metadata"
	}
	return "kind" + strconv.Itoa(int(k))
}

// statsRequested reports GORUSTC_CACHE_STATS=1 (any value but "" and "0").
func statsRequested(getenv func(string) (string, bool)) bool {
	v, _ := getenv("GORUSTC_CACHE_STATS")
	return v != "" && v != "0"
}

// cacheStatsRequested reports whether the stats lines are wanted.
func (cx *compileContext) cacheStatsRequested() bool {
	return statsRequested(cx.getenv) || cx.inv.Z.TimePasses
}
