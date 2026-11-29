package resolve

import (
	"cmp"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"sync/atomic"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/expand"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/procmacro"
	"cmd/compile/internal/rust/session"
	"cmd/compile/internal/rust/syntax"
)

// EagerStats are measurements of one eager phase.
type EagerStats struct {
	// Crates holds per-crate figures, indexed by CrateNum.
	Crates []CrateStats
	// Loaded is the number of loaded crates (design §5.1.1).
	Loaded int
}

// CrateStats are the figures of one crate's eager phase.
type CrateStats struct {
	Name string
	// Ran is set when the crate's eager phase ran (it was loaded or
	// expanded speculatively); Loaded when the crate is part of the
	// program.
	Ran, Loaded bool
	// Expansions is the number of macro invocations expanded.
	Expansions int
	// Defs is the number of DefIds created.
	Defs int
	// Nanos is the wall time of the crate's eager phase, time blocked on
	// other crates excluded.
	Nanos int64
}

// crateTask is the once-task of one crate's eager phase.
type crateTask struct {
	started atomic.Bool
	done    chan struct{}
	// err is the task's failure, errSpan its location (if any); both are
	// set before done is closed.
	err     error
	errSpan base.Span
	// errMsg is the message of a located error (reported with errSpan).
	errMsg string
	// errs are the crate's buffered errors (reported if it is loaded).
	errs []pendingError
}

// publish makes a frozen crate visible to the rest of the compilation:
// the root crate's resolver to the local providers, every crate's facts
// through its header and its in-memory crate store.
func (p *Program) publish(tcx *middle.Ctxt, r *Resolver) {
	p.headers[r.Krate].Store(r.header())
	tcx.SetCrateStore(r.Krate, newFrozenStore(r))
	if r.Krate == p.root {
		p.root_.Store(r)
	}
}

// pendingError is an error of a crate's eager phase, reported only if the
// crate ends up loaded.
type pendingError struct {
	span base.Span
	msg  string
}

// errorf records an error of r's crate: buffered during the eager phase
// (dropped if the crate ends up unloaded), reported directly afterwards.
func (r *Resolver) errorf(sp base.Span, format string, args ...any) {
	if r.frozen {
		r.prog.sess.Diag.Errorf(sp, format, args...)
		return
	}
	r.errs = append(r.errs, pendingError{sp, fmt.Sprintf(format, args...)})
}

// depFailure aborts a crate whose resolution needs a crate whose eager
// phase failed.
type depFailure struct {
	dep string
	err error
}

// RunEager runs the eager phase of the session's program (design §5.1,
// §5.1.1): the root crate's, and, on demand, that of every crate a running
// crate loads (rustc CrateLoader: `extern crate` items including the
// injected ones, paths through the extern prelude, compiler_builtins and
// panic runtime injection). Each crate's phase — parse the root file,
// expand macros with the crate's resolver, finish import resolution,
// freeze — is a once-task; a crate needing another blocks on its task (or
// runs it inline if it has not started). The dependencies a crate is
// likely to need (its explicit `--extern`s, core/std unless
// `#![no_core]`/`#![no_std]`, compiler_builtins) are expanded
// speculatively in parallel, at most Options.Jobs tasks running at once;
// a speculatively expanded crate nothing loads stays unloaded and its
// errors are dropped. RunEager registers the providers of the queries
// owned by name resolution for this compilation; unloaded crates are
// empty for all of them. The first error of a loaded crate is returned
// (all errors of loaded crates are reported to the session's handler).
func RunEager(tcx *middle.Ctxt) (*EagerStats, error) {
	sess := tcx.Sess()
	g := sess.Graph
	n := len(g.Crates)
	prog := &Program{sess: sess, tcx: tcx, root: g.Root, headers: make([]atomic.Pointer[crateHeader], n), tasks: make([]crateTask, n)}
	if _, loaded := programs.LoadOrStore(sess, prog); loaded {
		return nil, errors.New("resolve: RunEager called twice for one session")
	}
	for i := range prog.tasks {
		prog.tasks[i].done = make(chan struct{})
	}
	registerProviders(tcx, prog)
	jobs := sess.Opts.Jobs
	if jobs <= 0 {
		jobs = runtime.GOMAXPROCS(0)
	}
	needPool := false
	for _, c := range g.Crates {
		if c.ProcMacroDylib != "" {
			needPool = true
		}
	}
	if needPool {
		if sess.Opts.ProcMacroServer == "" {
			return nil, errors.New("proc-macro dependencies need the rust-analyzer proc-macro server, which was not found")
		}
		prog.pool = procmacro.NewPool(sess.Opts.ProcMacroServer, jobs)
		defer prog.pool.Close()
	}
	prog.macros = expand.NewMacroCache(prog.pool)
	prog.macros.SetCrates(g)
	stats := &EagerStats{Crates: make([]CrateStats, n)}
	prog.stats = stats
	prog.sem = make(chan struct{}, jobs)
	if n == 0 {
		prog.loaded = []bool{}
		prog.loadedDone.Store(true)
		return stats, nil
	}

	root := g.Root
	prog.sem <- struct{}{}
	prog.tasks[root].started.Store(true)
	prog.wg.Add(1)
	prog.execute(root)
	prog.wg.Done()
	<-prog.sem
	// Speculative tasks still running write the definition table: wait.
	prog.wg.Wait()

	loaded := prog.computeLoaded(root)
	for c := range n {
		if tcx.NumDefs(base.CrateNum(c)) == 0 {
			// Never expanded: an empty crate.
			tcx.CreateCrateRoot(base.CrateNum(c), base.Span{})
		}
	}
	prog.loaded = loaded
	prog.loadedDone.Store(true)

	var firstErr error
	for c := range n {
		st := &stats.Crates[c]
		st.Name = g.Crates[c].Name
		st.Ran = prog.tasks[c].started.Load()
		st.Loaded = loaded[c]
		if !loaded[c] {
			continue
		}
		stats.Loaded++
		t := &prog.tasks[c]
		for _, e := range t.errs {
			sess.Diag.Errorf(e.span, "%s", e.msg)
		}
		t.errs = nil
		if t.err != nil {
			if t.errMsg != "" {
				sess.Diag.Errorf(t.errSpan, "%s", t.errMsg)
			}
			if firstErr == nil {
				firstErr = t.err
			}
		}
	}
	if firstErr != nil {
		return stats, firstErr
	}
	if sess.Diag.ErrorCount() > 0 {
		return stats, fmt.Errorf("aborting due to %d previous errors", sess.Diag.ErrorCount())
	}
	return stats, nil
}

// depError is the failure of a crate aborted by a dependency's failure.
type depError struct{ msg string }

func (e *depError) Error() string { return e.msg }

// computeLoaded returns the loaded set: the closure of root over the
// crates each crate loaded.
func (p *Program) computeLoaded(root base.CrateNum) []bool {
	loaded := make([]bool, len(p.tasks))
	stack := []base.CrateNum{root}
	loaded[root] = true
	for len(stack) > 0 {
		c := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		h := p.headers[c].Load()
		if h == nil {
			continue
		}
		for _, d := range h.refs {
			if !loaded[d] {
				loaded[d] = true
				stack = append(stack, d)
			}
		}
	}
	return loaded
}

// spawn starts crate c's task in the background unless it has started.
func (p *Program) spawn(c base.CrateNum) {
	t := &p.tasks[c]
	if !t.started.CompareAndSwap(false, true) {
		return
	}
	p.wg.Add(1)
	go func() {
		defer p.wg.Done()
		p.sem <- struct{}{}
		defer func() { <-p.sem }()
		p.execute(c)
	}()
}

// ensure makes crate c's task complete: it runs it inline if it has not
// started, waits for it otherwise. The caller holds a task slot, released
// while waiting so that the awaited tasks can run.
func (p *Program) ensure(c base.CrateNum) error {
	t := &p.tasks[c]
	if t.started.CompareAndSwap(false, true) {
		p.wg.Add(1)
		p.execute(c)
		p.wg.Done()
		return t.err
	}
	p.waitFor([]base.CrateNum{c})
	return t.err
}

// waitFor blocks until the (started) tasks of cs are done, releasing the
// caller's task slot meanwhile.
func (p *Program) waitFor(cs []base.CrateNum) {
	pending := false
	for _, c := range cs {
		select {
		case <-p.tasks[c].done:
		default:
			pending = true
		}
	}
	if !pending {
		return
	}
	<-p.sem
	for _, c := range cs {
		<-p.tasks[c].done
	}
	p.sem <- struct{}{}
}

// execute runs crate c's task; the caller holds a task slot.
func (p *Program) execute(c base.CrateNum) {
	t := &p.tasks[c]
	defer close(t.done)
	t.err = p.runCrate(p.tcx.Fork(), p.sess.Graph.Crate(c), &p.stats.Crates[c], t)
}

// loadCrate loads crate c on behalf of r's crate (rustc CrateLoader
// resolve_crate) as a direct dependency: records the dependency and
// completes c's eager phase.
func (r *Resolver) loadCrate(c base.CrateNum) {
	r.loadCrateAs(c, true)
}

// loadCrateAs is loadCrate for a direct dependency or an injected one.
func (r *Resolver) loadCrateAs(c base.CrateNum, direct bool) {
	if c == r.Krate {
		return
	}
	if direct && !r.frozen {
		if r.direct == nil {
			r.direct = map[base.CrateNum]bool{}
		}
		r.direct[c] = true
	}
	p := r.prog
	if r.frozen {
		if p.loadedDone.Load() && !p.loaded[c] {
			base.Bugf("resolve: crate `%s` used by `%s` after the eager phase was not loaded", p.sess.Graph.Crate(c).Name, r.Crate.Name)
		}
		return
	}
	if r.refSet == nil {
		r.refSet = map[base.CrateNum]bool{}
	}
	if !r.refSet[c] {
		r.refSet[c] = true
		r.refs = append(r.refs, c)
	}
	t0 := nanotime()
	err := p.ensure(c)
	r.waitNanos += nanotime() - t0
	if err != nil {
		panic(&depFailure{dep: p.sess.Graph.Crate(c).Name, err: err})
	}
}

// noteGlobUse records that name resolved to d; if d goes through a glob
// import of the root crate, name enters its glob_map. Lookups are recorded
// whether or not they end up final (rustc records finalized uses only), an
// over-approximation that only shortens trimming.
func (r *Resolver) noteGlobUse(name string, d *Decl) {
	if !r.recordGlobs || d == nil {
		return
	}
	for ; d.Kind == DeclImport; d = d.SourceDecl {
		if d.Import.Kind == ImportGlob && d.Import.DefId.Krate == r.Krate {
			r.globNames.LoadOrStore(name, struct{}{})
			return
		}
	}
}

// flagDecl returns the declaration of an extern prelude flag entry,
// loading its crate (rustc extern_prelude_get_flag).
func (r *Resolver) flagDecl(e *ExternPreludeEntry) *Decl {
	r.loadCrate(e.FlagCrate)
	return e.FlagDecl
}

// speculativeDeps are the crates c's eager phase is expected to load:
// explicit `--extern`s, core and std unless `#![no_core]`/`#![no_std]`,
// and compiler_builtins.
func (p *Program) speculativeDeps(c *session.Crate, ca crateAttrs) []base.CrateNum {
	var out []base.CrateNum
	seen := map[base.CrateNum]bool{}
	add := func(d base.CrateNum) {
		if !seen[d] && d != c.Num {
			seen[d] = true
			out = append(out, d)
		}
	}
	for _, e := range c.Externs {
		if e.Implicit {
			switch {
			case e.Name == "core" && !ca.noCore:
			case e.Name == "std" && !ca.noCore && !ca.noStd:
			default:
				continue
			}
		}
		add(e.Crate)
	}
	if cb, ok := p.compilerBuiltinsFor(c, ca); ok {
		add(cb)
	}
	return out
}

// crateByName finds the crate a by-name load from c resolves to: one of
// c's externs, else the sysroot crate of that name (rustc locates
// injected crates in the sysroot).
func (p *Program) crateByName(c *session.Crate, name string) (base.CrateNum, bool) {
	for _, e := range c.Externs {
		if e.Name == name {
			return e.Crate, true
		}
	}
	for _, sc := range p.sess.Graph.Crates {
		if sc.IsSysroot && sc.Name == name {
			return sc.Num, true
		}
	}
	return 0, false
}

// compilerBuiltinsFor is the compiler_builtins crate rustc's
// inject_compiler_builtins loads for c, if any.
func (p *Program) compilerBuiltinsFor(c *session.Crate, ca crateAttrs) (base.CrateNum, bool) {
	if ca.noCore || ca.compilerBuiltins {
		return 0, false
	}
	return p.crateByName(c, "compiler_builtins")
}

// postprocessLoads performs the loads of rustc's CrateLoader that do not
// come from expansion: crates late resolution will load through the
// extern prelude (the first segment of a path in the expanded crate
// naming an extern prelude flag entry, recorded by the def collector),
// compiler_builtins (inject_compiler_builtins) and the panic runtime
// (inject_panic_runtime).
func (r *Resolver) postprocessLoads() {
	for _, c := range r.pathHeadCrates {
		r.loadCrate(c)
	}
	if cb, ok := r.prog.compilerBuiltinsFor(r.Crate, r.crateAttrs); ok {
		r.loadCrateAs(cb, false)
	}
	r.injectPanicRuntime()
}

// notePathHead records that a path of the expanded crate starts with name:
// if it names an extern prelude flag entry, late resolution will load
// that crate (rustc maybe_process_path_extern), so postprocessLoads loads
// it at the end of the eager phase.
func (r *Resolver) notePathHead(name string) {
	e, ok := r.externPrelude[base.IdentKey{Name: name}]
	if !ok || !e.HasFlag || e.FlagDecl == nil {
		return
	}
	if r.pathHeadSeen == nil {
		r.pathHeadSeen = map[base.CrateNum]bool{}
	}
	if !r.pathHeadSeen[e.FlagCrate] {
		r.pathHeadSeen[e.FlagCrate] = true
		r.pathHeadCrates = append(r.pathHeadCrates, e.FlagCrate)
	}
}

// codegenAttrNames are the attributes that can make a non-generic item a
// mono root by themselves.
var codegenAttrNames = [...]string{"no_mangle", "export_name", "rustc_std_internal_symbol", "linkage", "used", "panic_handler"}

// noteCodegenAttrs records def (a fn, impl fn or static, not foreign) in
// codegenAttrItems if it carries a codegen-relevant attribute.
func (r *Resolver) noteCodegenAttrs(def base.DefId, attrs []*syntax.Attribute) {
	for _, a := range attrs {
		for _, n := range codegenAttrNames {
			if a.HasName(n) {
				r.codegenAttrItems = append(r.codegenAttrItems, def)
				return
			}
		}
	}
}

// noteItemAttrs records the lang item and (for owners) diagnostic item
// attributes of def while the def collector creates it. Their values are
// read once the crate is expanded (resolveAttrItems): an attribute value
// may still be an unexpanded macro call here (`#[lang =
// stringify!($lang)]`).
func (r *Resolver) noteItemAttrs(def base.DefId, attrs []*syntax.Attribute, owner bool) {
	lang, diag := false, !owner
	for _, a := range attrs {
		switch {
		case !lang && (a.HasName("lang") || a.HasName("panic_handler")):
			r.langAttrs = append(r.langAttrs, attrItem{a, def})
			lang = true
		case !diag && a.HasName("rustc_diagnostic_item"):
			r.diagAttrs = append(r.diagAttrs, attrItem{a, def})
			diag = true
		}
	}
}

// attrItem is an attribute of a definition whose value is read after
// expansion.
type attrItem struct {
	attr *syntax.Attribute
	def  base.DefId
}

// resolveAttrItems computes langCands and diagCands from the recorded
// attributes once their values are expanded.
func (r *Resolver) resolveAttrItems() {
	for _, x := range r.langAttrs {
		if x.attr.HasName("panic_handler") {
			r.langCands = append(r.langCands, langCandidate{"panic_impl", x.def})
		} else if v, ok := x.attr.ValueStr(); ok {
			r.langCands = append(r.langCands, langCandidate{v, x.def})
		}
	}
	for _, x := range r.diagAttrs {
		if v, ok := x.attr.ValueStr(); ok {
			r.diagCands = append(r.diagCands, langCandidate{v, x.def})
		}
	}
	r.langAttrs, r.diagAttrs = nil, nil
	// Weak lang item definitions are codegen roots like `#[no_mangle]`
	// ones (fns, impl fns and statics, not foreign items).
	added := false
	for _, c := range r.langCands {
		if !weakLangItems[c.name] || slices.Contains(r.codegenAttrItems, c.def) {
			continue
		}
		info := r.Owner(c.def)
		switch {
		case info == nil:
		case info.Item != nil:
			switch info.Item.Kind.(type) {
			case *syntax.Fn, *syntax.StaticItem:
				r.codegenAttrItems = append(r.codegenAttrItems, c.def)
				added = true
			}
		case info.Assoc != nil && info.AssocCtxt != syntax.AssocTrait:
			if _, ok := info.Assoc.Kind.(*syntax.Fn); ok {
				r.codegenAttrItems = append(r.codegenAttrItems, c.def)
				added = true
			}
		}
	}
	if added {
		slices.SortFunc(r.codegenAttrItems, func(a, b base.DefId) int { return cmp.Compare(a.Index, b.Index) })
	}
}

// injectPanicRuntime is rustc's CrateLoader::inject_panic_runtime.
func (r *Resolver) injectPanicRuntime() {
	onlyRlib := true
	for _, t := range r.Crate.Types {
		if t != session.CrateRlib {
			onlyRlib = false
		}
	}
	if onlyRlib && !r.crateAttrs.needsPanicRuntime {
		return
	}
	name := "panic_abort"
	if r.prog.sess.Opts.Panic == session.PanicUnwind {
		name = "panic_unwind"
	}
	needs, found := r.crateAttrs.needsPanicRuntime, false
	seen := map[base.CrateNum]bool{}
	stack := append([]base.CrateNum(nil), r.refs...)
	for len(stack) > 0 {
		c := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if seen[c] {
			continue
		}
		seen[c] = true
		d := r.prog.headers[c].Load()
		if d == nil {
			continue
		}
		needs = needs || d.needsPanicRuntime
		found = found || d.panicRuntime && d.name == name
		stack = append(stack, d.refs...)
	}
	if !needs || found {
		return
	}
	if c, ok := r.prog.crateByName(r.Crate, name); ok {
		r.loadCrateAs(c, false)
	}
}

// runCrate runs the eager phase of one crate, converting internal
// compiler errors into errors. The caller holds a task slot.
func (p *Program) runCrate(tcx *middle.Ctxt, c *session.Crate, st *CrateStats, t *crateTask) (err error) {
	defer func() {
		if x := recover(); x != nil {
			switch x := x.(type) {
			case *base.ICE:
				loc := ""
				if !x.Span.IsDummy() {
					loc = " at " + p.sess.Sources.Loc(x.Span)
				}
				err = fmt.Errorf("crate `%s`: %v%s", c.Name, x, loc)
			case *depFailure:
				err = &depError{fmt.Sprintf("crate `%s`: dependency `%s` failed: %v", c.Name, x.dep, x.err)}
			default:
				panic(x)
			}
		}
	}()
	st.Name = c.Name
	t0 := nanotime()
	var waited int64
	var r *Resolver
	defer func() {
		st.Nanos = nanotime() - t0 - waited
		if r != nil {
			st.Nanos -= r.waitNanos
		}
	}()
	if ok, err := p.loadFromLoader(tcx, c); err != nil {
		return fmt.Errorf("crate `%s`: %v", c.Name, err)
	} else if ok {
		st.Defs = tcx.NumDefs(c.Num)
		return nil
	}
	if c.ProcMacroDylib != "" {
		r, err := p.newProcMacroResolver(tcx, c)
		if err != nil {
			return fmt.Errorf("crate `%s`: %v", c.Name, err)
		}
		p.publish(tcx, r)
		st.Defs = tcx.NumDefs(c.Num)
		return nil
	}
	f, err := p.sess.Sources.LoadNamedFile(expand.RootDisplayName(c), c.RootFile, c.Num, c.Edition)
	if err != nil {
		return fmt.Errorf("crate `%s`: %v", c.Name, err)
	}
	ps := syntax.NewParseSess(p.sess.Sources)
	ps.DefaultEdition = c.Edition
	lazy := p.lazyBodiesOn()
	var krate *syntax.Crate
	if lazy {
		krate, err = syntax.ParseFileSkeleton(ps, f)
	} else {
		krate, err = syntax.ParseFile(ps, f)
	}
	if err != nil {
		return p.locate(c, t, err)
	}
	preAttrs, err := expand.PreConfigureAttrs(ps, c, krate.Attrs)
	if err != nil {
		return p.locate(c, t, err)
	}
	deps := p.speculativeDeps(c, parseCrateAttrs(preAttrs))
	for _, d := range deps {
		p.spawn(d)
	}
	tw := nanotime()
	p.waitFor(deps)
	waited = nanotime() - tw
	r = newResolver(p, tcx, c, preAttrs, base.Span{Lo: f.Start, Hi: f.End()})
	r.parseSess, r.lazyBodies = ps, lazy
	cfg := expand.Config{
		Sess:       ps,
		Crate:      c,
		Resolver:   r,
		LazyBodies: lazy,
		// `--test` builds the harness into the root crate only.
		ShouldTest: c.Test && c.Num == p.sess.Graph.Root,
		// rustc test_harness::inject: tests run with the unwinding
		// runner unless panic=abort with -Zpanic-abort-tests.
		PanicUnwinds: p.sess.Opts.Panic == session.PanicUnwind || !p.sess.Opts.PanicAbortTests,
	}
	if p.pool != nil {
		// One server process per crate, as rustc expands a crate in one
		// process: proc macros may keep state between invocations.
		cfg.ProcMacroSession = p.pool.NewSession()
	}
	res, err := expand.ConfigureAndExpand(cfg, krate, preAttrs)
	if err != nil {
		if cfg.ProcMacroSession != nil {
			cfg.ProcMacroSession.Close()
		}
		t.errs = r.errs
		return p.locate(c, t, err)
	}
	// The session stays open while finish forces the bodies invoking
	// item-capable (proc) macros.
	r.finish(res)
	if cfg.ProcMacroSession != nil {
		cfg.ProcMacroSession.Close()
	}
	t.errs = r.errs
	p.publish(tcx, r)
	st.Expansions = r.expansionCount
	st.Defs = tcx.NumDefs(c.Num)
	if len(r.errs) > 0 {
		return fmt.Errorf("crate `%s`: aborting due to previous errors", c.Name)
	}
	return nil
}

// locate records err's span in t and renders it as file:line:col.
func (p *Program) locate(c *session.Crate, t *crateTask, err error) error {
	switch e := err.(type) {
	case *expand.Error:
		t.errSpan = e.Span
	case *syntax.ParseError:
		t.errSpan = e.Span
	}
	t.errMsg = err.Error()
	if t.errSpan.IsDummy() {
		return fmt.Errorf("crate `%s`: %w", c.Name, err)
	}
	return fmt.Errorf("crate `%s`: %w\n  --> %s", c.Name, err, p.sess.Sources.Loc(t.errSpan))
}

// finish completes a crate's resolution after expansion and freezes it.
func (r *Resolver) finish(res *expand.Result) {
	r.AST = res.Crate
	r.ResolveImports()
	if r.lazyBodies {
		r.bodies = res.Bodies
		r.forceEagerUnits()
	}
	if r.Krate == r.prog.root {
		// The files and environment variables the root crate's expansion
		// (and its eagerly forced bodies') read: the driver's dep-info.
		di := res.DepInfo
		if r.bodies != nil {
			di = r.bodies.DepInfo()
		}
		r.prog.sess.DepInfo = &di
	}
	r.finalizeImports()
	r.reportDelayedVisErrors()
	r.createPendingSyntheticConsts()
	root := middle.CrateRoot(r.Krate)
	r.tcx.DefData(root).Node = r.AST
	r.rootOwner = &OwnerInfo{Def: root, NodeId: syntax.CrateNodeId, Kind: OwnerCrate, Crate: r.AST, Container: base.NoDef, Unit: base.NoDef,
		ParentScope: ParentScope{Module: r.GraphRoot, Expansion: base.RootExpn, MacroRules: &MacroRulesScopeRef{}}}
	r.features = middle.NewFeatures(res.Features.List())
	r.crateAttrs.recursionLimit = res.RecursionLimit
	for _, a := range r.AST.Attrs {
		if a.HasName("rustc_diagnostic_item") {
			r.diagAttrs = append([]attrItem{{a, root}}, r.diagAttrs...)
			break
		}
	}
	r.resolveAttrItems()
	for _, u := range r.units {
		if !u.done.Load() {
			r.notePathHeadsOf(u.lazy.Tokens)
		}
	}
	r.postprocessLoads()
	r.dropNodeTokens()
	r.releaseEagerTables()
	r.frozen = true
}
