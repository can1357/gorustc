package pipeline

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"cmd/compile/internal/rust/codegen"
	"cmd/compile/internal/rust/collect"
	"cmd/compile/internal/rust/driver"
	"cmd/compile/internal/rust/linker"
	"cmd/compile/internal/rust/lower"
	"cmd/compile/internal/rust/metadata"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mono"
	"cmd/compile/internal/rust/resolve"
	"cmd/compile/internal/rust/session"
)

// buildSysrootImage builds the sysroot image (perf-design §3.3): the
// metadata of every sysroot crate and libstd-<key>.so with the code of
// b.ImageCrates, all from one front-end pass over the sysroot.
func buildSysrootImage(b *driver.SysrootBuild) error {
	sess := b.Sess
	tcx, err := sourceFrontend(sess)
	if err != nil {
		return fmt.Errorf("building the sysroot image: %v", err)
	}
	// What a library compile does before encoding: close every crate's
	// definition table and lower its owners; then encode in dependency
	// (graph) order.
	done := sess.Timings.Start("sysroot metadata")
	for _, c := range sess.Graph.Crates {
		if !c.IsSysroot {
			continue
		}
		if !tcx.CrateLoaded(c.Num) {
			done()
			return fmt.Errorf("building the sysroot image: crate %s was not loaded", c.Name)
		}
		resolve.ForCrate(tcx, c.Num).ForceLateResolution(tcx)
		collect.ForceCrateDefs(tcx, c.Num)
		jobs := sess.Opts.Jobs
		if jobs <= 0 {
			jobs = runtime.GOMAXPROCS(0)
		}
		lower.LowerCrate(tcx, c.Num, jobs)
	}
	for _, c := range sess.Graph.Crates {
		if !c.IsSysroot {
			continue
		}
		data, err := metadata.Encode(tcx, c.Num)
		if err != nil {
			done()
			return fmt.Errorf("building the sysroot image: metadata of %s: %v", c.Name, err)
		}
		if err := os.WriteFile(b.MetadataFile(c.Name), data, 0o666); err != nil {
			done()
			return fmt.Errorf("building the sysroot image: %v", err)
		}
	}
	done()
	// Code generation excludes the items it cannot compile (and their
	// users); a link that finds references nobody defines excludes the
	// referencing units' items in turn, until the image links.
	linkExcluded := map[string]string{} // symbol -> undefined symbol it referenced
	for round := 0; ; round++ {
		done = sess.Timings.Start("sysroot image codegen")
		res, err := codegen.CodegenImage(tcx, b.ImageCrates, codegen.Options{
			Object: filepath.Join(sess.Opts.TempDir, "libstd.o"),
			Jobs:   sess.Opts.Jobs,
			Units:  true,
			ImageExclude: func(sym string) bool {
				_, ok := linkExcluded[sym]
				return ok || (b.ForceExclude != "" && strings.Contains(sym, b.ForceExclude))
			},
		})
		done()
		if err != nil {
			return fmt.Errorf("building the sysroot image: %v", err)
		}
		if n := sess.Diag.ErrorCount(); n > 0 {
			return fmt.Errorf("building the sysroot image: aborting due to %d previous error(s)", n)
		}
		err = driver.LinkImage(b, res.Objects, res.Units, res.NativeLibs)
		var le *linker.LinkError
		if errors.As(err, &le) && len(le.Undefined) > 0 && round < 4 {
			progress := false
			for _, u := range le.Undefined {
				if u.Unit == "" {
					return fmt.Errorf("building the sysroot image: %v", err)
				}
				if _, ok := linkExcluded[u.Unit]; !ok {
					linkExcluded[u.Unit] = u.Symbol
					progress = true
				}
			}
			if progress {
				continue
			}
		}
		if err != nil {
			return fmt.Errorf("building the sysroot image: %v", err)
		}
		ex := res.ImageExcluded
		for i := range ex {
			if undef, ok := linkExcluded[ex[i].Symbol]; ok {
				ex[i].Stage, ex[i].Reason = "link", "references undefined "+undef
			}
		}
		if err := writeImageExcluded(b, ex); err != nil {
			return err
		}
		return driver.WriteImageExports(b.Exports, res.ExportedSymbols)
	}
}

// writeImageExcluded writes the items left out of the image (collection's,
// code generation's and the link's exclusions) next to it, one per line:
// symbol, item, stage, class (unsupported, internal, uses, forced),
// reason. Final compiles that
// reach one of them build it from source like any item the image does not
// export. Exclusions due to internal compiler errors are always reported
// on stderr, and are fatal under GORUSTC_SYSROOT_STRICT=1; those of
// unsupported items only with stats or time-passes.
func writeImageExcluded(b *driver.SysrootBuild, ex []middle.ExcludedItem) error {
	if len(ex) == 0 {
		return nil
	}
	var w strings.Builder
	internal := 0
	for _, e := range ex {
		if exclusionInternal(e) {
			internal++
		}
		class := "unsupported"
		switch {
		case strings.HasPrefix(e.Reason, "uses "):
			class = "uses"
		case exclusionInternal(e):
			class = "internal"
		case e.Stage == "forced":
			class = "forced"
		}
		stage := e.Stage
		if stage == "" {
			stage = "-"
		}
		fmt.Fprintf(&w, "%s\t%s\t%s\t%s\t%s\n", e.Symbol, e.Item, stage, class, strings.ReplaceAll(e.Reason, "\n", " | "))
	}
	if err := os.WriteFile(b.Excluded, []byte(w.String()), 0o666); err != nil {
		return fmt.Errorf("building the sysroot image: %v", err)
	}
	name := filepath.Base(b.Excluded)
	switch {
	case internal > 0 && b.Strict:
		return fmt.Errorf("building the sysroot image: %d items failed with internal compiler errors (GORUSTC_SYSROOT_STRICT=1):\n%s", internal, w.String())
	case internal > 0:
		fmt.Fprintf(os.Stderr, "gorustc: sysroot image: %d items excluded (%d due to internal errors; see %s beside the image)\n", len(ex), internal, name)
	case b.Verbose:
		fmt.Fprintf(os.Stderr, "gorustc: sysroot image: %d items excluded (see %s beside the image)\n", len(ex), name)
	}
	return nil
}

// exclusionInternal reports whether an exclusion is due to an internal
// compiler error (a bug) rather than an unsupported feature; an item the
// link found referencing a symbol nobody defines counts as one.
func exclusionInternal(e middle.ExcludedItem) bool {
	return e.Internal || e.Stage == "link"
}

// useStdImage makes the final compile of tcx link std dynamically against
// the sysroot image when the driver chose that: mono collection stops at
// the image's exports. A `#![no_std]`/`#![no_core]` root never uses the
// image (it may define the panic handler and lang items std defines), so
// it is downgraded to the static link.
func useStdImage(tcx *middle.Ctxt) error {
	sess := tcx.Sess()
	if sess.Opts.LinkStd != session.LinkStdDynamic {
		return nil
	}
	for _, a := range tcx.HirKrateAttrs(sess.Graph.Root) {
		if a.HasName("no_std") || a.HasName("no_core") {
			sess.Opts.LinkStd = session.LinkStdStatic
			return nil
		}
	}
	exports, err := driver.OpenImageExports(sess.Opts.StdImageExports)
	if err != nil {
		return fmt.Errorf("sysroot image: %v (remove %s to rebuild it)", err, filepath.Dir(sess.Opts.StdImageExports))
	}
	middle.LinkedImageExportsQuery.ProvideFor(tcx, func(*middle.Ctxt, struct{}) middle.ImageExports { return exports })
	return nil
}

// installMetadataLoader makes the eager phase load every crate whose
// session entry names a metadata file (Crate.Metadata: sysroot crates
// from the sysroot image, M11 library crates) from that file instead of
// compiling it from source.
func installMetadataLoader(sess *session.Session) {
	any := false
	for _, c := range sess.Graph.Crates {
		any = any || (c.Metadata != "" && c.Num != sess.Graph.Root)
	}
	if !any {
		return
	}
	var register sync.Once
	resolve.SetCrateLoader(sess, func(tcx *middle.Ctxt, c *session.Crate) (bool, error) {
		if c.Metadata == "" {
			return false, nil
		}
		data, err := metadata.Map(c.Metadata)
		if err != nil {
			return false, fmt.Errorf("loading crate `%s`: %v", c.Name, err)
		}
		if _, err := metadata.Load(tcx, c.Num, data); err != nil {
			return false, fmt.Errorf("loading crate `%s` from %s: %v", c.Name, c.Metadata, err)
		}
		register.Do(func() { metadata.Register(tcx) })
		return true, nil
	})
}

// flushItemCache writes what the instance cache buffers for the whole
// compilation (the shared dependency-set table); entries stored without
// it never hit.
func flushItemCache(tcx *middle.Ctxt) {
	if f, ok := tcx.ItemCache().(middle.ItemCacheFlusher); ok {
		f.Flush()
	}
	if f, ok := tcx.TypeckFactsCache().(middle.ItemCacheFlusher); ok {
		f.Flush()
	}
}

// installItemCache provides the instance cache (perf-design §3.5) of a
// compilation whose session has a store: the driver opens one for final
// compiles unless GORUSTC_CACHE=off; image builds and dump modes run
// without. Misses are only cacheable with dependency recording on, so it
// must run right after middle.New, before any query.
func installItemCache(tcx *middle.Ctxt) {
	sess := tcx.Sess()
	if sess.Store == nil {
		return
	}
	tcx.EnableDeps()
	var opts [16]byte
	copy(opts[:], sess.Opts.CacheKey[:])
	store := sess.Store
	middle.ItemCacheQuery.ProvideFor(tcx, func(*middle.Ctxt, struct{}) middle.ItemCache {
		return mono.NewItemCache(store, opts)
	})
}
