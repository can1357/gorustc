package pipeline

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"cmd/compile/internal/rust/backend"
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/codegen"
	"cmd/compile/internal/rust/driver"
	"cmd/compile/internal/rust/incr"
	"cmd/compile/internal/rust/linker"
	"cmd/compile/internal/rust/metadata"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/mono"
	"cmd/compile/internal/rust/resolve"
	"cmd/compile/internal/rust/session"
)

// Incremental final compiles (perf-design §3.4.1, GORUSTC_INCR=on|verify).
//
// The artifact's persistent state (package incr, `<output>.gorustc-state`)
// holds the previous build's inputs, mono graph and inverted dependency
// index; the instance cache holds the code of its items; the linker's
// state (`<output>.gorustc-link`) holds the previous output's layout. A
// rebuild
//
//  1. compares every upstream crate's content hash with the recorded one
//     and revalidates the recorded inputs of the crates that changed (or
//     whose hashes are unknown: crates expanded from source);
//  2. compares fresh fingerprints of the root crate's owners with the
//     recorded ones (today every owner after a full root front end;
//     rootOwnerDelta takes the re-lowered owners only once the front end
//     can say which they are), revalidating the root crate's other
//     inputs when anything changed;
//  3. invalidates the items whose recorded inputs changed;
//  4. re-collects and compiles exactly those items and the items they
//     newly reach (mono.Recollect, codegen.CodegenPartitions of a partial
//     partition); vanished edges release items (incr's reference counts);
//  5. patches the previous output with the changed units
//     (driver.LinkDelta) and commits the state delta.
//
// Anything the delta path cannot handle (no or unusable state, another
// compiler or option set, a changed crate graph or root set of a kind the
// path does not re-derive, an artifact kind other than an executable, an
// output the linker cannot patch, an inconsistency found by incr) falls
// back to the full pipeline, which writes a fresh state.
//
// GORUSTC_INCR=verify additionally checks step 1–2 against a
// revalidation of every recorded input, and after the rebuild compiles
// the program from scratch in a separate front end: mono-item sets, every
// item's recorded inputs and the code of every recomputed item must
// equal the from-scratch result; a difference is an ICE naming the item.

// Owner kinds of incr are middle's (incr does not import middle).
var (
	_ = [1]struct{}{}[incr.DepOwnerSig-uint32(middle.DepOwnerSig)]
	_ = [1]struct{}{}[incr.DepOwnerBody-uint32(middle.DepOwnerBody)]
	_ = [1]struct{}{}[incr.DepOwnerPos-uint32(middle.DepOwnerPos)]
)

// incrReport is the outcome of one incremental compile, printed by
// GORUSTC_INCR_STATS (and with the cache stats).
type incrReport struct {
	full        string // reason of a full build ("" for the delta path)
	delta       int
	invalidated int
	recomputed  int
	added       int
	released    int
	link        string
}

func (r *incrReport) print(sess *session.Session) {
	if !sess.Opts.Cache.Stats && os.Getenv("GORUSTC_INCR_STATS") == "" {
		return
	}
	mode := "incremental"
	if r.full != "" {
		mode = "full: " + r.full
	}
	fmt.Fprintf(os.Stderr, "gorustc incr: %s delta=%d invalidated=%d recomputed=%d added=%d unreferenced=%d link=%s\n",
		mode, r.delta, r.invalidated, r.recomputed, r.added, r.released, r.link)
}

// statePath is the incremental state of sess's artifact.
func statePath(sess *session.Session) string {
	out := sess.Opts.Output
	if !filepath.IsAbs(out) {
		out = filepath.Join(sess.Graph.Crates[sess.Graph.Root].WorkDir, out)
	}
	return out + ".gorustc-state"
}

// stateKey is the compiler build and option set a state is valid for.
func stateKey(sess *session.Session) incr.Key {
	return incr.Key{BuildID: sess.BuildID, Options: sess.Opts.CacheKey}
}

// errNeedFull ends the delta path; the full pipeline runs instead.
type errNeedFull struct{ reason string }

func (e *errNeedFull) Error() string { return e.reason }

func needFull(format string, args ...any) error {
	return &errNeedFull{fmt.Sprintf(format, args...)}
}

// compileIncremental is compile with GORUSTC_INCR set.
func compileIncremental(sess *session.Session) error {
	rep := &incrReport{}
	defer rep.print(sess)
	if sess.Store == nil {
		rep.full = "the instance cache is off"
		return compileScratch(sess, nil, nil)
	}
	sess.Opts.IncrementalLink = true
	path, key := statePath(sess), stateKey(sess)
	st, err := incr.Open(path, key)
	if err != nil {
		var ie *incr.Error
		if errors.As(err, &ie) && ie.Reason == incr.Busy {
			rep.full = "state in use by another compile"
			return compileScratch(sess, nil, nil)
		}
		rep.full = "no usable state (" + incrReason(err) + ")"
		return compileRecording(sess, nil, rep)
	}
	tcx, err := frontend(sess)
	if err != nil {
		st.Close()
		return err
	}
	defer tcx.WriteQueryStats(os.Stderr)
	err = rebuild(tcx, st, rep)
	var nf *errNeedFull
	if errors.As(err, &nf) {
		st.Close()
		reason := nf.reason
		if rep.recomputed > 0 {
			reason += fmt.Sprintf(" (after recomputing %d of %d invalidated items)", rep.recomputed, rep.invalidated)
		}
		*rep = incrReport{full: reason}
		return compileRecording(sess, tcx, rep)
	}
	if err != nil {
		st.Close()
		return err
	}
	return nil
}

func incrReason(err error) string {
	var ie *incr.Error
	if errors.As(err, &ie) {
		if ie.Detail != "" {
			return ie.Reason.String() + ": " + ie.Detail
		}
		return ie.Reason.String()
	}
	return err.Error()
}

// compileScratch is the full pipeline after the front end (run when tcx
// is nil), returning the codegen result.
func compileScratch(sess *session.Session, tcx *middle.Ctxt, out **codegen.CrateResult) error {
	if tcx == nil {
		var err error
		if tcx, err = frontend(sess); err != nil {
			return err
		}
		defer tcx.WriteQueryStats(os.Stderr)
	}
	res, err := compileFrom(tcx)
	if err != nil {
		return err
	}
	if out != nil {
		*out = res
	}
	return writeUnitDump(res.Units)
}

// compileRecording runs the full pipeline and writes a fresh state from
// its collection and code generation.
func compileRecording(sess *session.Session, tcx *middle.Ctxt, rep *incrReport) error {
	path := statePath(sess)
	st, err := incr.Create(path, stateKey(sess))
	if err != nil {
		rep.full += "; no state written (" + incrReason(err) + ")"
		return compileScratch(sess, tcx, nil)
	}
	if tcx == nil {
		if tcx, err = frontend(sess); err != nil {
			st.Close()
			return err
		}
		defer tcx.WriteQueryStats(os.Stderr)
	}
	var res *codegen.CrateResult
	if err := compileScratch(sess, tcx, &res); err != nil {
		st.Close()
		return err
	}
	rep.link = "full"
	if !ownerFingerprintsProvided(tcx) {
		st.Close()
		os.Remove(path)
		rep.full += "; no state written (no owner fingerprint providers)"
		return nil
	}
	if err := mono.RecordGraph(tcx, st); err != nil {
		st.Close()
		return err
	}
	addCodegenDeps(tcx, st, tcx.CollectAndPartitionMonoItems().AllMonoItems, res.ItemDeps)
	recordInputs(tcx, st)
	if err := st.Commit(); err != nil {
		os.Remove(path)
		rep.full += "; state not written (" + incrReason(err) + ")"
	}
	return nil
}

// addCodegenDeps adds what code generation read to the items of st.
func addCodegenDeps(tcx *middle.Ctxt, st *incr.State, items []mir.MonoItem, deps []middle.DepSet) {
	if len(deps) != len(items) {
		return
	}
	var buf []incr.Dep
	for i, it := range items {
		id, ok := st.Lookup(incr.ItemKey(mono.ItemIdentity(tcx, it)))
		if !ok {
			continue
		}
		buf = buf[:0]
		if deps[i].Complete() {
			deps[i].Visit(func(in middle.DepInput) { buf = append(buf, depOf(in)) })
		} else {
			// As mono records incomplete sets: the item is recomputed by
			// every rebuild.
			buf = append(buf, incr.Dep{})
		}
		st.AddDeps(id, buf)
	}
}

func depOf(in middle.DepInput) incr.Dep {
	return incr.Dep{DepKey: incr.DepKey{Kind: uint32(in.Kind), Sub: in.Sub, Crate: in.Crate, Crate2: in.Crate2, Key: in.Key}, FP: incr.Fingerprint(in.FP)}
}

func inputOf(d incr.Dep) middle.DepInput {
	return middle.DepInput{Kind: middle.DepKind(d.Kind), Sub: d.Sub, Crate: d.Crate, Crate2: d.Crate2, Key: d.Key, FP: middle.Fingerprint(d.FP)}
}

// ownerFingerprintsProvided reports whether the owner fingerprint
// queries have providers (without them no recorded set is complete).
func ownerFingerprintsProvided(tcx *middle.Ctxt) bool {
	return middle.OwnerSigFingerprintQuery.ExternProviderFor(tcx) != nil &&
		middle.OwnerBodyFingerprintQuery.ExternProviderFor(tcx) != nil &&
		middle.OwnerPosFingerprintQuery.ExternProviderFor(tcx) != nil
}

// recordInputs records the crates of the graph and the root crate's
// owner fingerprints. Crates without a content hash (expanded from
// source) are recorded with the zero hash: their inputs are revalidated
// on every rebuild.
func recordInputs(tcx *middle.Ctxt, st *incr.State) {
	g := tcx.Sess().Graph
	rootSID := g.Crates[g.Root].StableID
	st.SetRootCrate(rootSID)
	for _, c := range g.Crates {
		if c == nil || c.Num == g.Root {
			continue
		}
		if content, owners, ok := upstreamTable(tcx, c.Num); ok {
			st.SetCrate(c.StableID, content, owners())
		} else {
			st.SetCrateContent(c.StableID, [32]byte{})
		}
	}
	st.ReplaceOwners(rootSID, rootOwners(tcx), nil)
}

// upstreamTable returns the content hash and owner fingerprint table of
// an upstream crate loaded from metadata (the table is read only when
// called); false for a crate expanded from source in this compilation,
// whose recorded inputs are revalidated one by one.
func upstreamTable(tcx *middle.Ctxt, c base.CrateNum) (content [32]byte, owners func() []incr.OwnerFP, ok bool) {
	cr, ok := tcx.CrateStore(c).(*metadata.Crate)
	if !ok {
		return content, nil, false
	}
	return cr.Header().ContentHash, func() []incr.OwnerFP {
		fps := cr.OwnerFingerprints()
		out := make([]incr.OwnerFP, len(fps))
		for i, o := range fps {
			out[i] = incr.OwnerFP{DPH: o.DPH, Sig: incr.Fingerprint(o.Sig), Body: incr.Fingerprint(o.Body), Pos: incr.Fingerprint(o.Pos)}
		}
		return out
	}, true
}

// rootOwners returns the fresh fingerprints of every owner of the root
// crate, sorted by def-path hash.
func rootOwners(tcx *middle.Ctxt) []incr.OwnerFP {
	defs := tcx.HirCrateItems(tcx.Sess().Graph.Root).Owners()
	out := make([]incr.OwnerFP, 0, len(defs))
	for _, d := range defs {
		out = append(out, ownerFP(tcx, d))
	}
	slices.SortFunc(out, func(a, b incr.OwnerFP) int { return cmpU64(a.DPH, b.DPH) })
	return slices.CompactFunc(out, func(a, b incr.OwnerFP) bool { return a.DPH == b.DPH })
}

func ownerFP(tcx *middle.Ctxt, d base.DefId) incr.OwnerFP {
	return incr.OwnerFP{
		DPH:  tcx.DefPathHash(d),
		Sig:  incr.Fingerprint(middle.OwnerSigFingerprintQuery.Get(tcx, d)),
		Body: incr.Fingerprint(middle.OwnerBodyFingerprintQuery.Get(tcx, d)),
		Pos:  incr.Fingerprint(middle.OwnerPosFingerprintQuery.Get(tcx, d)),
	}
}

func cmpU64(a, b uint64) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// rebuild is the delta path (steps 1–5).
func rebuild(tcx *middle.Ctxt, st *incr.State, rep *incrReport) error {
	sess := tcx.Sess()
	if !driver.UseLinkUnits(sess) || sess.Opts.Kind != session.CrateBin {
		return needFull("delta path supports executables linked in process only")
	}
	if !ownerFingerprintsProvided(tcx) {
		return needFull("no owner fingerprint providers")
	}
	if sess.Opts.TempDir == "" {
		return errors.New("no temporary directory for object files")
	}
	if err := useStdImage(tcx); err != nil {
		return err
	}
	delta, rootsChanged, err := detectChanges(tcx, st)
	if err != nil {
		return err
	}
	if sess.Opts.Incr == session.IncrVerify {
		if err := verifyDelta(tcx, st, delta); err != nil {
			return err
		}
	}
	rep.delta = len(delta)
	inval := st.Invalidate(delta)
	rep.invalidated = len(inval)
	before := st.NumItems()
	if rootsChanged {
		st.SetRoots(mono.RootItems(tcx, st, mono.AllRoots(tcx)))
	}
	done := sess.Timings.Start("analysis + mono collection (incremental)")
	col, err := mono.Recollect(tcx, st, inval)
	done()
	if err != nil {
		return needFull("%v", err)
	}
	if rootsChanged {
		st.Sweep()
	}
	rep.added = st.NumItems() - before
	rep.recomputed = len(col.Items)
	parts := mono.PartitionRecollected(tcx, col)
	if len(parts.Errors) > 0 {
		e := parts.Errors[0]
		return fmt.Errorf("%s: %s", sess.Sources.Loc(e.Span), e.Msg)
	}
	done = sess.Timings.Start("codegen (incremental)")
	res, err := codegen.CodegenPartitions(tcx, parts, codegen.Options{
		Object: filepath.Join(sess.Opts.TempDir, sess.Graph.Crates[sess.Graph.Root].Name+".o"),
		Jobs:   sess.Opts.Jobs,
		Units:  true,
	})
	done()
	flushItemCache(tcx)
	if err != nil {
		return err
	}
	if n := sess.Diag.ErrorCount(); n > 0 {
		return fmt.Errorf("aborting due to %d previous error(s)", n)
	}
	addCodegenDeps(tcx, st, parts.AllMonoItems, res.ItemDeps)
	if err := writeUnitDump(res.Units); err != nil {
		return err
	}
	sess.Opts.NativeLibs = append(sess.Opts.NativeLibs, res.NativeLibs...)
	if p := st.Pending(); len(p) > 0 {
		return needFull("%d live items left uncomputed (e.g. %s)", len(p), st.Symbol(p[0]))
	}
	if sess.Opts.Incr == session.IncrVerify {
		if err := verifyRebuild(sess, st, parts, res); err != nil {
			return err
		}
	}
	// Units of released items stay in the output until the next full
	// link (lazy unlinking): nothing references them.
	rep.released = len(st.Unreferenced())
	patched, err := driver.LinkDelta(sess, res.Objects, &linker.Delta{Upsert: res.Units}, func() ([]*backend.Unit, error) {
		return nil, needFull("output not patchable")
	})
	if err != nil {
		var nl *linker.NeedFullError
		if errors.As(err, &nl) {
			return needFull("link not patchable: %s", nl.Reason)
		}
		var nf *errNeedFull
		if errors.As(err, &nf) {
			return err
		}
		return fmt.Errorf("linking failed: %v", err)
	}
	rep.link = "full"
	if patched {
		rep.link = "patched"
	}
	recordInputsAfterRebuild(tcx, st)
	if err := st.Commit(); err != nil {
		// The output is already correct; the next compile starts over.
		os.Remove(statePath(sess))
		rep.full = "state not written (" + incrReason(err) + ")"
	}
	return nil
}

// recordInputsAfterRebuild records the crates' content hashes (the owner
// tables were updated by change detection).
func recordInputsAfterRebuild(tcx *middle.Ctxt, st *incr.State) {
	g := tcx.Sess().Graph
	for _, c := range g.Crates {
		if c == nil || c.Num == g.Root {
			continue
		}
		if content, _, ok := upstreamTable(tcx, c.Num); ok {
			st.SetCrateContent(c.StableID, content)
		}
	}
}

// Dependency kinds as incr keys.
var (
	kindDefEntry  = uint32(middle.DepDefEntry)
	kindImplSet   = uint32(middle.DepImplSet)
	kindTable     = uint32(middle.DepCrateTable)
	kindInterface = uint32(middle.DepCrateInterface)
)

// detectChanges computes Δ, the recorded inputs whose fingerprints may
// have changed (steps 1–2), and whether the root set must be derived
// again (a crate's codegen roots or the root crate's item set changed).
func detectChanges(tcx *middle.Ctxt, st *incr.State) (delta []incr.DepKey, rootsChanged bool, err error) {
	sess := tcx.Sess()
	g := sess.Graph
	rootSID := g.Crates[g.Root].StableID
	if st.RootCrate() != rootSID {
		return nil, false, needFull("root crate changed")
	}
	var cur []uint64
	for _, c := range g.Crates {
		if c != nil {
			cur = append(cur, c.StableID)
		}
	}
	slices.Sort(cur)
	if !slices.Equal(cur, st.CrateIDs()) {
		return nil, false, needFull("crate graph changed")
	}
	// Items whose recorded set was incomplete are recomputed every time.
	delta = append(delta, incr.DepKey{})
	// Crates whose recorded inputs are revalidated one by one: true if
	// their owner fingerprints too (no recorded owner table).
	reval := map[uint64]bool{}
	for _, c := range g.Crates {
		if c == nil || c.Num == g.Root {
			continue
		}
		content, owners, ok := upstreamTable(tcx, c.Num)
		if old, _ := st.Crate(c.StableID); ok && old != ([32]byte{}) {
			var changed bool
			if delta, changed = st.UpdateCrate(c.StableID, content, owners, delta); changed {
				reval[c.StableID] = false
			}
			continue
		}
		reval[c.StableID] = true
		if ok {
			st.SetCrate(c.StableID, content, owners())
		}
	}
	n := len(delta)
	delta, sigChanged := rootOwnerDelta(tcx, st, rootOwners(tcx), nil, true, delta)
	if len(delta) != n {
		reval[rootSID] = false
	}
	delta = (&revalidator{tcx: tcx, st: st}).inputsOf(reval, delta)
	// Roots depend on signatures, item sets and crate tables, never on
	// bodies or positions.
	for _, k := range delta[1:] {
		if k.Kind != incr.DepOwnerBody && k.Kind != incr.DepOwnerPos {
			sigChanged = true
		}
	}
	return delta, sigChanged, nil
}

// rootOwnerDelta is root change detection: owners are fresh fingerprints
// of the re-lowered owners, removed the def-path hashes of owners that no
// longer exist; complete says that owners lists every owner of the crate
// (today's full root front end), so that owners absent from it are
// removed too. It reports whether any owner's signature changed or the
// owner set changed (the root set must then be derived again).
func rootOwnerDelta(tcx *middle.Ctxt, st *incr.State, owners []incr.OwnerFP, removed []uint64, complete bool, delta []incr.DepKey) ([]incr.DepKey, bool) {
	sid := tcx.Sess().Graph.Crates[tcx.Sess().Graph.Root].StableID
	n := len(delta)
	added := false
	for _, o := range owners {
		if _, ok := st.Owner(sid, o.DPH); !ok {
			added = true
			break
		}
	}
	if complete {
		delta = st.ReplaceOwners(sid, owners, delta)
	} else {
		for _, o := range owners {
			delta = st.UpdateOwner(sid, o, delta)
		}
		for _, dph := range removed {
			delta = st.RemoveOwner(sid, dph, delta)
		}
	}
	sig := added
	for _, k := range delta[n:] {
		if k.Kind == incr.DepOwnerSig {
			sig = true
		}
	}
	return delta, sig
}

// revalidator recomputes recorded inputs with the fingerprint providers.
type revalidator struct {
	tcx *middle.Ctxt
	st  *incr.State
	buf [1]middle.DepInput
}

func (v *revalidator) changed(d incr.Dep) bool {
	v.buf[0] = inputOf(d)
	return !v.tcx.DepsValid(v.buf[:])
}

// inputsOf appends the keys of the recorded inputs of the crates in
// reval whose fingerprints changed: their def-table entries, crate tables
// and interfaces, the impl sets of their traits and impls, and, for the
// crates mapped to true, their owner fingerprints. One pass over the
// recorded inputs of each kind involved.
func (v *revalidator) inputsOf(reval map[uint64]bool, delta []incr.DepKey) []incr.DepKey {
	if len(reval) == 0 {
		return delta
	}
	owners := false
	for _, o := range reval {
		owners = owners || o
	}
	scan := func(kind uint32, keep func(incr.Dep) bool) {
		const max64 = ^uint64(0)
		v.st.ForEachDep(incr.DepKey{Kind: kind}, incr.DepKey{Kind: kind, Crate: max64, Key: max64, Crate2: max64, Sub: ^uint32(0)}, func(d incr.Dep) bool {
			if keep(d) && v.changed(d) {
				delta = append(delta, d.DepKey)
			}
			return true
		})
	}
	inSet := func(d incr.Dep) bool { _, ok := reval[d.Crate]; return ok }
	if owners {
		for _, k := range []uint32{incr.DepOwnerSig, incr.DepOwnerBody, incr.DepOwnerPos} {
			scan(k, func(d incr.Dep) bool { return reval[d.Crate] })
		}
	}
	for _, k := range []uint32{kindDefEntry, kindTable, kindInterface} {
		scan(k, inSet)
	}
	scan(kindImplSet, func(d incr.Dep) bool {
		_, ok := reval[d.Crate2]
		return ok || inSet(d)
	})
	return delta
}

// verifyDelta checks change detection against a revalidation of every
// recorded input: an input whose fingerprint changed but that is not in
// delta would leave a stale item valid.
func verifyDelta(tcx *middle.Ctxt, st *incr.State, delta []incr.DepKey) error {
	in := make(map[incr.DepKey]bool, len(delta))
	for _, k := range delta {
		in[k] = true
	}
	v := &revalidator{tcx: tcx, st: st}
	var missed []string
	st.ForEachDep(incr.DepKey{Kind: 1}, incr.DepKey{Kind: ^uint32(0)}, func(d incr.Dep) bool {
		if !in[d.DepKey] && v.changed(d) {
			missed = append(missed, fmt.Sprintf("%+v", d.DepKey))
		}
		return true
	})
	if len(missed) > 0 {
		return &base.ICE{Msg: fmt.Sprintf("GORUSTC_INCR=verify: change detection missed %d changed inputs: %s", len(missed), strings.Join(firstN(missed, 10), ", "))}
	}
	return nil
}

func firstN(s []string, n int) []string { return s[:min(len(s), n)] }

// verifyRebuild compiles the program from scratch in a separate front end
// (no instance cache) and compares it with the state after the rebuild:
// the set of mono items, every item's recorded inputs, and the code of
// every item the rebuild recomputed.
func verifyRebuild(sess *session.Session, st *incr.State, parts *middle.MonoItemPartitions, res *codegen.CrateResult) error {
	s2 := *sess
	s2.Sources = base.NewSourceMap()
	s2.Store = nil
	tcx2, err := frontend(&s2)
	defer resolve.Release(&s2)
	if err != nil {
		return fmt.Errorf("GORUSTC_INCR=verify: from-scratch front end: %v", err)
	}
	parts2 := tcx2.CollectAndPartitionMonoItems()
	res2, err := codegen.CodegenPartitions(tcx2, parts2, codegen.Options{
		Object: filepath.Join(sess.Opts.TempDir, "verify.o"),
		Jobs:   sess.Opts.Jobs,
		Units:  true,
	})
	if err != nil {
		return fmt.Errorf("GORUSTC_INCR=verify: from-scratch codegen: %v", err)
	}
	col2 := mono.CollectionOf(tcx2)
	var diffs []string
	diff := func(format string, args ...any) { diffs = append(diffs, fmt.Sprintf(format, args...)) }
	colIdx := make(map[mir.MonoItem]int, len(col2.Items))
	for j, it := range col2.Items {
		colIdx[it] = j
	}
	// Mono items: live state items vs the scratch collection.
	scratch := map[incr.ItemKey]int{}
	for i, it := range parts2.AllMonoItems {
		scratch[incr.ItemKey(mono.ItemIdentity(tcx2, it))] = i
	}
	for id := range incr.ItemID(st.NumItems()) {
		if !st.Live(id) {
			continue
		}
		if _, ok := scratch[st.Key(id)]; !ok {
			diff("item %s is in the incremental graph only", st.Symbol(id))
		}
	}
	for k, i := range scratch {
		id, ok := st.Lookup(k)
		sym := tcx2.MonoItemSymbolName(parts2.AllMonoItems[i])
		if !ok || !st.Live(id) {
			diff("item %s is missing from the incremental graph", sym)
			continue
		}
		// Recorded inputs: collection's and code generation's.
		want := map[incr.DepKey]incr.Fingerprint{}
		if j, ok := colIdx[parts2.AllMonoItems[i]]; ok && col2.Deps != nil {
			col2.Deps[j].Visit(func(in middle.DepInput) { d := depOf(in); want[d.DepKey] = d.FP })
		}
		if i < len(res2.ItemDeps) {
			res2.ItemDeps[i].Visit(func(in middle.DepInput) { d := depOf(in); want[d.DepKey] = d.FP })
		}
		got := map[incr.DepKey]incr.Fingerprint{}
		st.Deps(id, func(d incr.Dep) { got[d.DepKey] = d.FP })
		if !depsEqual(got, want) {
			diff("item %s: recorded inputs differ from a from-scratch compile (%d vs %d)", sym, len(got), len(want))
		}
	}
	// Code of the recomputed items.
	fresh := map[string]*backend.Unit{}
	for _, u := range res2.Units {
		fresh[u.Name] = u
	}
	for _, u := range res.Units {
		f := fresh[u.Name]
		if f == nil {
			diff("unit %s was compiled by the rebuild but not from scratch", u.Name)
			continue
		}
		if !bytes.Equal(backend.EncodeUnit(nil, u), backend.EncodeUnit(nil, f)) {
			diff("unit %s: code differs from a from-scratch compile", u.Name)
		}
	}
	if len(diffs) > 0 {
		slices.Sort(diffs)
		return &base.ICE{Msg: fmt.Sprintf("GORUSTC_INCR=verify: %d differences: %s", len(diffs), strings.Join(firstN(diffs, 20), "; "))}
	}
	return nil
}

// depsEqual compares two recorded sets; incomplete sets (holding the
// DepIncomplete input) are equal to each other whatever else they hold.
func depsEqual(a, b map[incr.DepKey]incr.Fingerprint) bool {
	_, ia := a[incr.DepKey{}]
	_, ib := b[incr.DepKey{}]
	if ia || ib {
		return ia == ib
	}
	return maps.Equal(a, b)
}

// writeUnitDump writes, with GORUSTC_INCR_DUMP=<file>, one line
// `<unit name> <sha256 of the encoded unit>` per unit this compile
// produced, sorted: every unit of a full build, the recompiled units of an
// incremental one. Comparing an incremental build's dump with a
// from-scratch build's (which must contain each of its lines) checks the
// recompiled code byte for byte.
func writeUnitDump(units []*backend.Unit) error {
	path := os.Getenv("GORUSTC_INCR_DUMP")
	if path == "" {
		return nil
	}
	lines := make([]string, 0, len(units))
	for _, u := range units {
		lines = append(lines, fmt.Sprintf("%s %x\n", u.Name, sha256.Sum256(backend.EncodeUnit(nil, u))))
	}
	slices.Sort(lines)
	if err := os.WriteFile(path, []byte(strings.Join(lines, "")), 0o644); err != nil {
		return fmt.Errorf("GORUSTC_INCR_DUMP: %v", err)
	}
	return nil
}
