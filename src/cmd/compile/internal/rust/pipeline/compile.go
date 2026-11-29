package pipeline

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/codegen"
	"cmd/compile/internal/rust/consteval"
	"cmd/compile/internal/rust/coroutine"
	"cmd/compile/internal/rust/driver"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/lower"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mirbuild"
	"cmd/compile/internal/rust/mirxform"
	"cmd/compile/internal/rust/mono"
	"cmd/compile/internal/rust/resolve"
	"cmd/compile/internal/rust/session"
	"cmd/compile/internal/rust/thirbuild"
	"cmd/compile/internal/rust/typeck"
)

// installSemanticStages registers the stages behind name resolution and the
// compilation entry point.
func installSemanticStages() {
	lower.Provide(resolve.LoweringResolver)
	typeck.Provide()
	consteval.Provide()
	coroutine.Register()
	codegen.Register()

	driver.RegisterPipeline(compile)
	driver.RegisterSysrootBuilder(buildSysrootImage)
	driver.RegisterUnpretty("hir", unprettyHir)
	driver.RegisterUnpretty("hir,typed", unprettyHirTyped)
	driver.RegisterUnpretty("thir-tree", unprettyThirTree)
	driver.RegisterUnpretty("mir-built", unprettyMirBuilt)
	driver.RegisterUnpretty("mir", unprettyMir)
	driver.RegisterUnpretty("mono-items", unprettyMonoItems)
}

// frontend runs the eager phase (parse, expand, resolve) of every crate of
// the session and returns the query context for the lazy stages. With
// GORUSTC_METADATA set, upstream crates are served from their metadata
// (roundtrip.go).
func frontend(sess *session.Session) (*middle.Ctxt, error) {
	selectCrate, err := roundtripMode()
	if err != nil {
		return nil, err
	}
	if selectCrate != nil {
		blobs, err := roundtripCrates(sess, selectCrate)
		if err != nil {
			return nil, err
		}
		installRoundtrip(sess, blobs)
	} else {
		installMetadataLoader(sess)
	}
	return sourceFrontend(sess)
}

// sourceFrontend is frontend with every crate expanded from source.
func sourceFrontend(sess *session.Session) (*middle.Ctxt, error) {
	tcx := middle.New(sess)
	if sess.Opts.Incr != session.IncrOff {
		tcx.EnableDeps() // the incremental state records every item's inputs
	}
	installItemCache(tcx)
	done := sess.Timings.Start("eager phase (parse, expand, resolve)")
	_, err := resolve.RunEager(tcx)
	done()
	if err != nil {
		return nil, err
	}
	if n := sess.Diag.ErrorCount(); n > 0 {
		return nil, fmt.Errorf("aborting due to %d previous error(s)", n)
	}
	return tcx, nil
}

// compile produces the final artifact of sess: whole-program front end,
// demand-driven analysis from the mono roots, parallel code generation and
// linking (incrementally against the artifact's state with GORUSTC_INCR,
// incremental.go).
func compile(sess *session.Session) error {
	if sess.Opts.Incr != session.IncrOff {
		return compileIncremental(sess)
	}
	tcx, err := frontend(sess)
	if err != nil {
		return err
	}
	defer tcx.WriteQueryStats(os.Stderr)
	res, err := compileFrom(tcx)
	if err != nil {
		return err
	}
	return writeUnitDump(res.Units)
}

// compileFrom is the final compile after the front end; it returns the
// code generation result.
func compileFrom(tcx *middle.Ctxt) (*codegen.CrateResult, error) {
	sess := tcx.Sess()
	root := sess.Graph.Crate(sess.Graph.Root)
	if sess.Opts.TempDir == "" {
		return nil, errors.New("no temporary directory for object files")
	}
	if err := useStdImage(tcx); err != nil {
		return nil, err
	}
	// Mono item collection drives the lazy stages (lowering, type checking,
	// MIR) for everything reachable; the query result is memoized for
	// code generation.
	done := sess.Timings.Start("analysis + mono collection")
	tcx.CollectAndPartitionMonoItems()
	done()
	if err := dumpHirHashes(tcx); err != nil {
		return nil, err
	}
	if err := dumpCrateTables(tcx); err != nil {
		return nil, err
	}
	done = sess.Timings.Start("codegen")
	res, err := codegen.CodegenCrate(tcx, codegen.Options{
		Object: filepath.Join(sess.Opts.TempDir, root.Name+".o"),
		Jobs:   sess.Opts.Jobs,
		Units:  driver.UseLinkUnits(sess),
	})
	done()
	flushItemCache(tcx)
	if err != nil {
		return nil, err
	}
	if n := sess.Diag.ErrorCount(); n > 0 {
		return nil, fmt.Errorf("aborting due to %d previous error(s)", n)
	}
	sess.Opts.ExportedSymbols = res.ExportedSymbols
	sess.Opts.NativeLibs = append(sess.Opts.NativeLibs, res.NativeLibs...)
	return res, driver.Link(sess, res.Objects, res.Units)
}

// unprettyHir prints the root crate's HIR like `rustc -Zunpretty=hir`.
func unprettyHir(sess *session.Session) (string, error) {
	tcx, err := frontend(sess)
	if err != nil {
		return "", err
	}
	defer tcx.WriteQueryStats(os.Stderr)
	root := sess.Graph.Crate(sess.Graph.Root)
	return lower.PrettyPrintCrate(tcx, root.Num, hir.PrettyOptions{
		SourceMap:       sess.Sources,
		File:            sess.Sources.FileByPath(root.RootFile),
		DollarCrateName: resolve.ForCrate(tcx, root.Num).DollarCrateName,
	}), nil
}

// unprettyHirTyped prints the root crate's HIR with the type of every
// expression like `rustc -Zunpretty=hir,typed`.
func unprettyHirTyped(sess *session.Session) (string, error) {
	tcx, err := frontend(sess)
	if err != nil {
		return "", err
	}
	defer tcx.WriteQueryStats(os.Stderr)
	root := sess.Graph.Crate(sess.Graph.Root)
	// rustc runs analysis before printing: type-check every body owner
	// first, so that the types of anon consts are known when printed.
	for _, def := range rootBodyOwners(tcx) {
		if tcx.DefKind(def) != base.DefAnonConst {
			tcx.Typeck(def)
		}
	}
	return lower.PrettyPrintCrate(tcx, root.Num, hir.PrettyOptions{
		SourceMap:       sess.Sources,
		File:            sess.Sources.FileByPath(root.RootFile),
		DollarCrateName: resolve.ForCrate(tcx, root.Num).DollarCrateName,
		ExprAnn:         typeck.TypedExprAnn(tcx),
	}), nil
}

// rootBodyOwners returns the body owners of the root crate in definition
// order (rustc `hir_body_owners`).
func rootBodyOwners(tcx *middle.Ctxt) []base.DefId {
	return tcx.HirCrateItems(tcx.Sess().Graph.Root).BodyOwners
}

// unprettyThirTree prints the THIR of every body of the root crate like
// `rustc -Zunpretty=thir-tree`.
func unprettyThirTree(sess *session.Session) (string, error) {
	tcx, err := frontend(sess)
	if err != nil {
		return "", err
	}
	defer tcx.WriteQueryStats(os.Stderr)
	return thirbuild.UnprettyThirTree(tcx), nil
}

// unprettyMirBuilt prints the freshly built MIR of every body of the root
// crate, in the format and order of rustc's `*.built.after.mir` dump files.
func unprettyMirBuilt(sess *session.Session) (string, error) {
	tcx, err := frontend(sess)
	if err != nil {
		return "", err
	}
	defer tcx.WriteQueryStats(os.Stderr)
	return mirbuild.UnprettyBuilt(tcx), nil
}

// unprettyMir prints the final MIR of every body of the root crate like
// `rustc -Zunpretty=mir`.
func unprettyMir(sess *session.Session) (string, error) {
	tcx, err := frontend(sess)
	if err != nil {
		return "", err
	}
	defer tcx.WriteQueryStats(os.Stderr)
	return mirxform.WriteMirPretty(tcx), nil
}

// unprettyMonoItems prints the mono items of the final artifact like
// `rustc -Zprint-mono-items`.
func unprettyMonoItems(sess *session.Session) (string, error) {
	tcx, err := frontend(sess)
	if err != nil {
		return "", err
	}
	defer tcx.WriteQueryStats(os.Stderr)
	parts := tcx.CollectAndPartitionMonoItems()
	if len(parts.Errors) > 0 {
		e := parts.Errors[0]
		return "", fmt.Errorf("%s: %s", sess.Sources.Loc(e.Span), e.Msg)
	}
	var out strings.Builder
	if err := mono.PrintMonoItems(tcx, &out, parts); err != nil {
		return "", err
	}
	return out.String(), nil
}
