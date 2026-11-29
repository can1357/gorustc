// Package codegen translates monomorphic MIR to machine code through the
// backend's function builder: a port of rustc_codegen_ssa (mir/*, base.rs,
// meth.rs, size_of_val.rs, mono_item.rs) together with the backend
// halves of rustc_codegen_llvm (intrinsics, constants and allocations as
// data, ABI application, the allocator shim, inline assembly) targeting
// package backend instead of LLVM. It is the only package that talks to
// backend.
//
// The entry point is [CodegenCrate]: it takes the mono items of the final
// artifact (middle.CollectAndPartitionMonoItems), compiles every function
// in parallel (one query-context fork and one backend function builder per
// function), emits statics, allocations, vtables, global assembly, the C
// `main` wrapper and the allocator shim into one module, and writes its
// object files.
//
// The target configuration is the x86-64 baseline (design §3):
// cfg!(target_feature) holds only the baseline features, functions
// enabling features beyond it compile to trap stubs, and the `cpuid`
// instructions of core::arch report a baseline CPU (sse2 yes, sse3/avx/
// xsave no), so runtime feature detection selects exactly the code paths
// this configuration can run.
package codegen

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"cmd/compile/internal/rust/backend"
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/mangle"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/session"
	"cmd/compile/internal/rust/ty"
)

// Register installs the providers of package codegen: the set of
// intrinsics whose fallback bodies codegen never calls, and the runtime
// routines codegen (or the backend) may call on its own.
func Register() {
	middle.BackendReplacedIntrinsicsQuery.Provide(func(*middle.Ctxt, struct{}) map[string]bool {
		return replacedIntrinsics
	})
	provideLibcallSymbols()
}

// libcallSymbols are the C-ABI routines generated code may call without
// a call in MIR: 128-bit division and float conversions, float remainder
// and math functions of the float intrinsics, memory functions of the
// backend's block operations and of compare_bytes/raw_eq, and the raise
// of breakpoint. Mono roots the compiler_builtins definitions of those
// that compiler_builtins provides; the others come from libc/libm/libgcc.
var libcallSymbols = []string{
	"__udivti3", "__umodti3", "__divti3", "__modti3",
	"__floattidf", "__floattisf", "__floatuntidf", "__floatuntisf",
	"__fixdfti", "__fixsfti", "__fixunsdfti", "__fixunssfti",
	"__powidf2", "__powisf2",
	"fmod", "fmodf",
	"floor", "floorf", "ceil", "ceilf", "trunc", "truncf", "round", "roundf",
	"roundeven", "roundevenf", "fma", "fmaf", "fmin", "fminf", "fmax", "fmaxf",
	"sin", "sinf", "cos", "cosf", "pow", "powf", "exp", "expf", "exp2", "exp2f",
	"log", "logf", "log10", "log10f", "log2", "log2f",
	"memcpy", "memmove", "memset", "memcmp",
	"raise",
}

// Options configures [CodegenCrate].
type Options struct {
	// Object is the path of the module's object file (an `.asm.o` is
	// written next to it when the program has global assembly).
	Object string
	// Jobs bounds the number of functions compiled concurrently; 0 means
	// GOMAXPROCS.
	Jobs int
	// DumpSSA is passed to backend.Options.DumpSSA.
	DumpSSA string
	// Trace selects functions whose codegen is traced (symbol names or
	// instance strings, comma-separated, "*" for all); empty means the
	// GORUSTC_CGTRACE environment variable. TraceWriter receives the
	// trace (default os.Stderr).
	Trace       string
	TraceWriter io.Writer
	// ImageExclude (library images, tests) forces the items whose symbol
	// it accepts out of the image, with their users, as if they had
	// failed (exclusion stage "forced").
	ImageExclude func(symbol string) bool
	// Units returns the compiled items as in-memory units
	// (CrateResult.Units) for the in-process linker instead of writing
	// the module's object; module assembly is still assembled into the
	// `.asm.o`, the only object then.
	Units bool
}

// CrateResult is the output of [CodegenCrate].
type CrateResult struct {
	// Objects are the object files to link.
	Objects []string
	// Units are the compiled items (Options.Units), sorted by name.
	Units []*backend.Unit
	// ItemDeps, parallel to the partition's AllMonoItems when dependency
	// recording is on (middle.Ctxt.DepsEnabled), are the base inputs each
	// item's code generation read; for an instance-cache hit, its entry's.
	ItemDeps []middle.DepSet
	// ExportedSymbols and NativeLibs are forwarded from mono item
	// collection for the linker.
	ExportedSymbols []string
	NativeLibs      []session.NativeLib
	// ImageExcluded (library images) lists the items left out of the
	// image: collection's exclusions followed by codegen's, sorted.
	ImageExcluded []middle.ExcludedItem
	// Functions is the number of functions compiled; Duration the wall
	// time of code generation.
	Functions int
	Duration  time.Duration
}

// CodegenCrate generates code for the final artifact of tcx's session
// (rustc codegen_crate).
func CodegenCrate(tcx *middle.Ctxt, opts Options) (*CrateResult, error) {
	parts := tcx.CollectAndPartitionMonoItems()
	if len(parts.Errors) > 0 {
		e := parts.Errors[0]
		return nil, fmt.Errorf("%s: %s", spanString(tcx, e.Span), e.Msg)
	}
	tcx.Sess().Opts.ExportedSymbols = parts.ExportedSymbols
	return CodegenPartitions(tcx, parts, opts)
}

// CodegenImage generates the library image of crates (perf-design
// §3.2/§3.3: libstd-<key>.so): every mono item of
// middle.CollectLibraryImage, all Global with Default visibility. An
// image has no entry wrapper and no allocator shim: the allocator and
// panic runtime symbols it uses stay undefined and are resolved from the
// artifact that loads it. ExportedSymbols lists every symbol it defines.
func CodegenImage(tcx *middle.Ctxt, crates []base.CrateNum, opts Options) (*CrateResult, error) {
	parts := tcx.CollectLibraryImage(crates)
	if len(parts.Errors) > 0 {
		e := parts.Errors[0]
		return nil, fmt.Errorf("%s: %s", spanString(tcx, e.Span), e.Msg)
	}
	if parts.HasEntry || parts.Allocator.Kind != middle.AllocatorNone {
		base.Bugf("codegen: library image with an entry point or allocator shim")
	}
	// No single item may abort the image (design decision for the
	// sysroot cache): an item failing with Unsupported, an internal error
	// or a runtime panic is left out with its users, and programs that
	// really use it compile it in their own artifact. Under
	// GORUSTC_SYSROOT_STRICT=1 (tests, gates) internal errors stay fatal.
	tol := tolerateUnsupported
	if parts.ImageUsers == nil {
		tol = 0
	} else if os.Getenv("GORUSTC_SYSROOT_STRICT") != "1" {
		tol |= tolerateInternal
	}
	if opts.ImageExclude != nil {
		var forced []*itemError
		for _, it := range parts.AllMonoItems {
			if sym := tcx.MonoItemSymbolName(it); opts.ImageExclude(sym) {
				forced = append(forced, &itemError{item: tcx.MonoItemString(it), msg: "excluded by Options.ImageExclude",
					mono: it, span: tcx.DefSpan(it.DefId()), unsupported: true, stage: "forced"})
			}
		}
		if len(forced) > 0 {
			parts = excludeImageItems(tcx, parts, forced)
		}
	}
	for {
		res, err := codegenPartitions(tcx, parts, opts, tol)
		var u *unsupportedItems
		if !errors.As(err, &u) {
			if res != nil {
				res.ImageExcluded = parts.ImageExcluded
			}
			return res, err
		}
		// Leave the items codegen cannot handle yet, and their users,
		// out of the image (as collection does with its own failures);
		// final artifacts that reach them build them from source.
		parts = excludeImageItems(tcx, parts, u.items)
	}
}

// unsupportedItems reports the items of a library image whose code
// generation failed (see tolerance).
type unsupportedItems struct{ items []*itemError }

// tolerance selects which item failures codegenPartitions collects instead
// of failing the whole run.
type tolerance uint8

const (
	// tolerateUnsupported collects Unsupported failures.
	tolerateUnsupported tolerance = 1 << iota
	// tolerateInternal also collects internal errors and runtime panics.
	tolerateInternal
)

// tolerates reports whether failure e is collected under t.
func (t tolerance) tolerates(e *itemError) bool {
	if e.unsupported {
		return t&tolerateUnsupported != 0
	}
	return t&tolerateInternal != 0
}

func (u *unsupportedItems) Error() string { return u.items[0].Error() }

// excludeImageItems returns parts without the failed items and their
// transitive users (parts.ImageUsers), recording them in ImageExcluded.
func excludeImageItems(tcx *middle.Ctxt, parts *middle.MonoItemPartitions, failed []*itemError) *middle.MonoItemPartitions {
	out := *parts
	gone := map[mir.MonoItem]bool{}
	excl := slices.Clone(parts.ImageExcluded)
	var roots []mir.MonoItem
	for _, f := range failed {
		if gone[f.mono] {
			continue
		}
		gone[f.mono] = true
		roots = append(roots, f.mono)
		reason := f.msg
		if f.stack != "" {
			reason += "\n" + f.stack
		}
		excl = append(excl, middle.ExcludedItem{Symbol: tcx.MonoItemSymbolName(f.mono), Item: f.item, Reason: reason,
			Span: f.span, Stage: f.stage, Internal: !f.unsupported})
	}
	stageOf := make(map[mir.MonoItem]string, len(failed))
	for _, f := range failed {
		stageOf[f.mono] = f.stage
	}
	for _, u := range parts.ImageUsersOf(roots) {
		gone[u.Item] = true
		// A user inherits the stage of the exclusion it depends on
		// (transitively: Uses may itself be a user).
		st := stageOf[u.Uses]
		if st == "" {
			st = "codegen"
		}
		stageOf[u.Item] = st
		excl = append(excl, middle.ExcludedItem{Symbol: tcx.MonoItemSymbolName(u.Item), Item: tcx.MonoItemString(u.Item),
			Reason: "uses " + tcx.MonoItemString(u.Uses), Span: tcx.DefSpan(u.Item.DefId()), Stage: st})
	}
	slices.SortFunc(excl, func(a, b middle.ExcludedItem) int {
		return strings.Compare(a.Symbol+"\x00"+a.Item, b.Symbol+"\x00"+b.Item)
	})
	out.ImageExcluded = excl
	goneSyms := map[string]bool{}
	out.AllMonoItems = nil
	for _, it := range parts.AllMonoItems {
		if gone[it] {
			goneSyms[tcx.MonoItemSymbolName(it)] = true
		} else {
			out.AllMonoItems = append(out.AllMonoItems, it)
		}
	}
	out.CodegenUnits = nil
	for _, cgu := range parts.CodegenUnits {
		n := mir.NewCodegenUnit(cgu.Name)
		n.Primary = cgu.Primary
		for _, it := range cgu.Items {
			if !gone[it] {
				n.Add(it, cgu.Data[it])
			}
		}
		out.CodegenUnits = append(out.CodegenUnits, n)
	}
	out.ExportedSymbols = slices.DeleteFunc(slices.Clone(parts.ExportedSymbols), func(s string) bool { return goneSyms[s] })
	return &out
}

// spanString formats a span for error messages.
func spanString(tcx *middle.Ctxt, sp base.Span) string {
	if sm := tcx.Sess().Sources; sm != nil && !sp.IsDummy() {
		return sm.Loc(sp)
	}
	return "<unknown>"
}

// itemError is the failure of one mono item.
type itemError struct {
	item string
	loc  string
	msg  string
	// mono, span and unsupported describe the failure for library
	// images, which leave such items out (CodegenImage).
	mono        mir.MonoItem
	span        base.Span
	unsupported bool
	// stack is the Go stack of an internal error (library images keep
	// it as the exclusion reason).
	stack string
	// stage is where the item failed: "declare", "codegen", "backend".
	stage string
}

func (e *itemError) Error() string {
	return fmt.Sprintf("%s: error: %s (while generating %s)", e.loc, e.msg, e.item)
}

// CodegenPartitions generates code for the given mono items (the body of
// [CodegenCrate]; tests call it with hand-made partitions).
func CodegenPartitions(tcx *middle.Ctxt, parts *middle.MonoItemPartitions, opts Options) (*CrateResult, error) {
	return codegenPartitions(tcx, parts, opts, 0)
}

// codegenPartitions is CodegenPartitions; items whose failures tol
// tolerates do not stop the others, and the result is then an
// *unsupportedItems error listing them all.
func codegenPartitions(tcx *middle.Ctxt, parts *middle.MonoItemPartitions, opts Options, tol tolerance) (*CrateResult, error) {
	start := time.Now()
	sess := tcx.Sess()
	m := backend.NewModule(backend.Options{Personality: mangle.EhPersonalitySymbol(), DumpSSA: opts.DumpSSA, OptimizeSSA: sess.Opts.OptimizeSSA})
	cx := newCrateCx(m, sess.Opts.Panic == session.PanicUnwind)
	cx.keepStacks = tol&tolerateInternal != 0
	if opts.Trace != "" || opts.TraceWriter != nil {
		spec, w := opts.Trace, opts.TraceWriter
		if spec == "" {
			spec = os.Getenv("GORUSTC_CGTRACE")
		}
		if w == nil {
			w = os.Stderr
		}
		cx.trace = parseTraceSet(spec, w)
	}

	data := make(map[mir.MonoItem]mir.MonoItemData, len(parts.AllMonoItems))
	for _, cgu := range parts.CodegenUnits {
		for _, it := range cgu.Items {
			data[it] = cgu.Data[it]
		}
	}
	jobs := opts.Jobs
	if jobs <= 0 {
		jobs = runtime.GOMAXPROCS(0)
	}

	// Declarations first, in item order, so that definitions decide the
	// linkage and visibility of every symbol and the object is
	// deterministic.
	items := parts.AllMonoItems
	for i, it := range items {
		if it.Kind == mir.MonoGlobalAsm {
			cx.asmSeq[it.Def] = i
		}
	}
	var errs []error
	var unsupported []*itemError
	var errMu sync.Mutex
	fail := func(e error) {
		errMu.Lock()
		errs = append(errs, e)
		errMu.Unlock()
	}
	for _, it := range items {
		err := cx.guardStage(tcx, it, "declare", func() {
			switch it.Kind {
			case mir.MonoFn:
				cx.declareMonoFn(tcx, it.Instance, data[it])
			case mir.MonoStatic:
				cx.declareStatic(tcx, it.Def, data[it])
			}
		})
		if err != nil {
			if ie, ok := err.(*itemError); ok && tol.tolerates(ie) {
				unsupported = append(unsupported, ie)
				continue
			}
			fail(err)
		}
	}
	cx.personality = m.Lookup(mangle.EhPersonalitySymbol())
	var shim []allocShimFn
	if err := cx.guardFn(tcx, "allocator shim", func() { shim = cx.declareAllocatorShim(tcx, parts.Allocator) }); err != nil {
		fail(err)
	}
	if len(errs) > 0 {
		return nil, firstError(errs)
	}
	if len(unsupported) > 0 {
		// Declaring an item (its signature and ABI) failed: leave it and
		// its users out before compiling anything.
		return nil, &unsupportedItems{unsupported}
	}

	var cache middle.ItemCache
	entries := parts.CacheEntries
	if entries != nil {
		if cache = tcx.ItemCache(); cache == nil {
			entries = nil
		}
	}
	hit, err := cx.importCacheHits(entries)
	if err != nil {
		return nil, err
	}
	// deps are the base inputs each item's code generation read (for a
	// cache hit, its entry's), recorded when dependency recording is on
	// or the cache needs them.
	var deps []middle.DepSet
	var done []bool
	record := entries != nil || tcx.DepsEnabled()
	if record {
		deps = make([]middle.DepSet, len(items))
		done = make([]bool, len(items))
		for i, h := range hit {
			if h {
				deps[i] = entries[i].Deps
			}
		}
	}

	rel := newMirReleaser(tcx, items)
	var next atomic.Int64
	var nfn atomic.Int64
	var wg sync.WaitGroup
	for range jobs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			t := tcx.Fork()
			for {
				i := int(next.Add(1) - 1)
				if i >= len(items) {
					return
				}
				it := items[i]
				if hit != nil && hit[i] {
					continue
				}
				gen := func() {
					switch it.Kind {
					case mir.MonoFn:
						if err := cx.compileFn(t, it.Instance); err != nil {
							panic(backendFailure{err})
						}
						rel.done(t, it.Instance)
						nfn.Add(1)
					case mir.MonoStatic:
						cx.defineStatic(t, it.Def, data[it])
					case mir.MonoGlobalAsm:
						cx.codegenGlobalAsm(t, it.Def)
					}
				}
				err := cx.guard(t, it, func() {
					if record {
						var e *middle.CachedItem
						if entries != nil {
							e = entries[i]
						}
						deps[i] = t.Recording(func() {
							if e != nil {
								t.AddDeps(e.Deps)
							}
							gen()
						})
						done[i] = true
						return
					}
					gen()
				})
				if err != nil {
					if ie, ok := err.(*itemError); ok && tol.tolerates(ie) {
						errMu.Lock()
						unsupported = append(unsupported, ie)
						errMu.Unlock()
						continue
					}
					fail(err)
				}
			}
		}()
	}
	wg.Wait()
	if len(errs) == 0 && len(unsupported) > 0 {
		slices.SortFunc(unsupported, func(a, b *itemError) int { return strings.Compare(a.Error(), b.Error()) })
		return nil, &unsupportedItems{unsupported}
	}
	if len(errs) > 0 {
		return nil, firstError(errs)
	}
	if parts.HasEntry {
		var err error
		if gerr := cx.guardFn(tcx, "entry wrapper", func() { err = cx.emitEntryWrapper(tcx, parts.EntryFn, parts.StartInstance) }); gerr != nil {
			return nil, gerr
		}
		if err != nil {
			return nil, err
		}
	}
	if gerr := cx.guardFn(tcx, "allocator shim", func() { err = cx.defineAllocatorShim(shim) }); gerr != nil {
		return nil, gerr
	}
	if err != nil {
		return nil, err
	}
	asmChunks := cx.asm
	cx.flushAsm()
	if entries != nil {
		perArtifact := map[string]bool{"main": true}
		for _, f := range shim {
			perArtifact[f.from.Name()] = true
		}
		if err := cx.storeCacheMisses(tcx, cache, items, entries, hit, deps, done, perArtifact); err != nil {
			return nil, err
		}
	}
	obj := opts.Object
	if obj == "" {
		dir := sess.Opts.TempDir
		if dir == "" {
			dir = os.TempDir()
		}
		obj = filepath.Join(dir, "gorustc-codegen.o")
	}
	res := &CrateResult{ExportedSymbols: parts.ExportedSymbols, NativeLibs: parts.NativeLibs}
	if tcx.DepsEnabled() {
		res.ItemDeps = deps
	}
	if opts.Units {
		if res.Units, err = m.Units(); err != nil {
			return nil, err
		}
		if m.HasAsm() {
			ap := strings.TrimSuffix(obj, ".o") + ".asm.o"
			if err := m.AssembleAsm(ap); err != nil {
				return nil, cx.asmFailure(tcx, tol, items, asmChunks, obj, err)
			}
			res.Objects = []string{ap}
		}
	} else if res.Objects, err = m.WriteObjectFiles(obj); err != nil {
		if m.HasAsm() && strings.HasPrefix(err.Error(), "assembling") {
			return nil, cx.asmFailure(tcx, tol, items, asmChunks, obj, err)
		}
		return nil, err
	}
	res.Functions, res.Duration = int(nfn.Load()), time.Since(start)
	return res, nil
}

// firstError returns the error that sorts first, so that failures are
// reported deterministically.
func firstError(errs []error) error {
	best := errs[0]
	for _, e := range errs[1:] {
		if e.Error() < best.Error() {
			best = e
		}
	}
	return best
}

// guard runs f, converting a compiler panic into an error naming the mono
// item and the source location.
func (cx *crateCx) guard(tcx *middle.Ctxt, it mir.MonoItem, f func()) (err error) {
	return cx.guardStage(tcx, it, "codegen", f)
}

// backendFailure is a panic carrying the error the backend returned for
// one function.
type backendFailure struct{ err error }

// guardStage is guard recording stage ("declare", "codegen") in the error;
// backend failures are stage "backend".
func (cx *crateCx) guardStage(tcx *middle.Ctxt, it mir.MonoItem, stage string, f func()) (err error) {
	defer func() {
		if r := recover(); r != nil {
			ice, ok := r.(*base.ICE)
			if bf, isBF := r.(backendFailure); isBF {
				// Finish reports a panic during the function's compilation
				// as a *base.ICE (Unsupported kept, stack recorded).
				stage = "backend"
				if !errors.As(bf.err, &ice) {
					ice = &base.ICE{Msg: bf.err.Error()}
				}
				ok = true
			}
			if !ok {
				ice = &base.ICE{Msg: fmt.Sprint(r)}
			}
			sp := ice.Span
			if sp.IsDummy() {
				sp = tcx.DefSpan(it.DefId())
			}
			kind := "internal compiler error"
			if ice.Unsupported {
				kind = "unsupported"
			}
			e := &itemError{item: tcx.MonoItemString(it), loc: spanString(tcx, sp), msg: kind + ": " + ice.Msg,
				mono: it, span: sp, unsupported: ice.Unsupported, stage: stage}
			if cx.keepStacks && !ice.Unsupported {
				if len(ice.Stack) > 0 {
					e.stack = string(ice.Stack)
				} else {
					e.stack = string(debug.Stack())
				}
			}
			err = e
		}
	}()
	f()
	return nil
}

// guardFn is guard for synthesized functions that are not mono items.
func (cx *crateCx) guardFn(tcx *middle.Ctxt, what string, f func()) (err error) {
	defer func() {
		if r := recover(); r != nil {
			ice, ok := r.(*base.ICE)
			if !ok {
				ice = &base.ICE{Msg: fmt.Sprint(r)}
			}
			err = &itemError{item: what, loc: spanString(tcx, ice.Span), msg: ice.Msg}
		}
	}()
	f()
	return nil
}

// compileFn generates the function of a mono item (rustc
// MonoItem::define for functions).
func (cx *crateCx) compileFn(tcx *middle.Ctxt, inst ty.Instance) error {
	sym := cx.m.Lookup(tcx.SymbolName(inst))
	if sym == nil {
		base.Bugf("codegen: %v was not declared", inst)
	}
	span := tcx.DefSpan(inst.DefId())
	attrs := tcx.CodegenInstanceAttrs(inst.Def)
	if attrs.LinkSection != "" {
		sym.SetSection(attrs.LinkSection)
	}
	if attrs.Alignment > 0 {
		// #[rustc_align(N)] (rustc set_alignment).
		sym.SetAlign(int64(attrs.Alignment))
	}
	if attrs.Has(middle.AttrNaked) {
		return cx.codegenNakedFn(tcx, inst, sym)
	}
	if isCustomAbi(tcx, inst) {
		base.Bugf("codegen: extern \"custom\" function %v is not naked", inst)
	}
	fa := fnAbiOfInstance(tcx, inst, span)
	if needsTrapStub(attrs) {
		fb := cx.m.NewFunction(sym)
		fb.Trap()
		return fb.Finish()
	}
	body := tcx.InstanceMir(inst.Def)
	if body == nil {
		base.Bugf("codegen: no MIR for %v", inst)
	}
	fb := cx.m.NewFunction(sym)
	if cx.personality != nil {
		fb.SetPersonality(cx.personality)
	}
	cx.codegenMir(tcx, inst, fb, body, fa)
	return fb.Finish()
}

// declareStatic declares the data symbol of a static mono item.
func (cx *crateCx) declareStatic(tcx *middle.Ctxt, def base.DefId, data mir.MonoItemData) {
	if tcx.IsThreadLocalStatic(def) {
		return // defined in module assembly (tls.go)
	}
	name := tcx.MonoItemSymbolName(mir.MonoStaticItem(def))
	link := linkageOf(data.Linkage)
	vis := visibilityOf(data.Visibility)
	if link == backend.Local {
		vis = backend.Default
	}
	cx.m.DeclareData(name, link, vis)
}

// defineStatic emits the initial value of a static (rustc
// codegen_static).
func (cx *crateCx) defineStatic(tcx *middle.Ctxt, def base.DefId, data mir.MonoItemData) {
	if tcx.IsThreadLocalStatic(def) {
		cx.defineThreadLocalStatic(tcx, def, data)
		return
	}
	sym := cx.m.Lookup(tcx.MonoItemSymbolName(mir.MonoStaticItem(def)))
	alloc, err := tcx.EvalStaticInitializer(def)
	if err != nil {
		base.Unsupportedf(tcx.DefSpan(def), "codegen: static initializer failed: %v", err)
	}
	b, relocs := cx.allocData(tcx, alloc, sym.Name(), sym)
	t := tcx.TypeOf(def)
	writable := tcx.IsMutableStatic(def) || !tcx.IsFreeze(codegenEnv, t)
	attrs := tcx.CodegenFnAttrs(def)
	// #[rustc_align_static(N)] raises the alignment (rustc
	// set_global_alignment).
	align := max(alloc.Align, attrs.Alignment, 1)
	d := backend.DataDef{Bytes: b, Size: max(int64(len(b)), 1), Align: int64(align), Writable: writable, Relocs: relocs, Section: attrs.LinkSection}
	if writable && len(relocs) == 0 && allZeroBytes(b) && attrs.LinkSection == "" {
		d.Bytes = nil
		d.ZeroInit = true
	}
	cx.defineOnce(sym, d)
}

// allZeroBytes reports whether b has only zero bytes.
func allZeroBytes(b []byte) bool {
	for _, c := range b {
		if c != 0 {
			return false
		}
	}
	return true
}

// mirReleaser drops the memoized MIR of functions once their code exists
// (perf-design §4 R6), so that the live heap during code generation is
// the bodies in flight rather than every body of the program. A body is
// released after the last mono item using it is compiled; mono item
// collection, which also reads it, has finished before codegen starts.
type mirReleaser struct {
	// byDef counts the unfinished items whose MIR comes from
	// optimized_mir(def); byShim the unfinished items of each shim kind.
	byDef  map[base.DefId]*atomic.Int32
	byShim map[ty.InstanceKind]*atomic.Int32
}

func newMirReleaser(tcx *middle.Ctxt, items []mir.MonoItem) *mirReleaser {
	r := &mirReleaser{byDef: map[base.DefId]*atomic.Int32{}, byShim: map[ty.InstanceKind]*atomic.Int32{}}
	inc := func(c *atomic.Int32) { c.Add(1) }
	for _, it := range items {
		if it.Kind != mir.MonoFn {
			continue
		}
		k := it.Instance.Def
		// Shims of def (reify, vtable, closure-once …) count as users
		// of optimized_mir(def) too: a shim built later may read it.
		if d := k.Def; d.IsValid() && releasableBody(tcx, d) {
			if r.byDef[d] == nil {
				r.byDef[d] = new(atomic.Int32)
			}
			inc(r.byDef[d])
		}
		switch k.Tag {
		case ty.InstItem, ty.InstIntrinsic, ty.InstLlvmIntrinsic, ty.InstVirtual:
		default:
			if r.byShim[k] == nil {
				r.byShim[k] = new(atomic.Int32)
			}
			inc(r.byShim[k])
		}
	}
	return r
}

// releasableBody reports whether optimized_mir(def) may be dropped after
// its instances are compiled: plain function bodies. Coroutine bodies
// stay (coroutine_layout reads them whenever a coroutine type is laid
// out), as do bodies served by mir_for_ctfe (constructors), which const
// evaluation may still read.
func releasableBody(tcx *middle.Ctxt, def base.DefId) bool {
	switch tcx.DefKind(def) {
	case base.DefFn, base.DefAssocFn:
		return true
	case base.DefClosure:
		return !tcx.CoroutineKind(def).IsCoroutine()
	}
	return false
}

// done records that inst is compiled, releasing its MIR when it was the
// last user.
func (r *mirReleaser) done(tcx *middle.Ctxt, inst ty.Instance) {
	k := inst.Def
	if c := r.byDef[k.Def]; c != nil && c.Add(-1) == 0 {
		middle.OptimizedMirQuery.Forget(tcx, k.Def)
	}
	if c := r.byShim[k]; c != nil && c.Add(-1) == 0 {
		middle.MirShimsQuery.Forget(tcx, k)
	}
}

// asmFailure attributes a failure to assemble the module assembly of a
// library image to the items owning the offending blocks, found by
// assembling halves of the blocks (each failing block is reached in
// O(log n) assembler runs). Failures it cannot attribute, and every
// failure outside image mode, are returned as they are.
func (cx *crateCx) asmFailure(tcx *middle.Ctxt, tol tolerance, items []mir.MonoItem, chunks []asmChunk, obj string, err error) error {
	if tol&tolerateInternal == 0 {
		return err
	}
	byUnit := make(map[string]mir.MonoItem, len(items))
	for _, it := range items {
		byUnit[cx.itemUnitName(tcx, it)] = it
		if it.Kind == mir.MonoGlobalAsm {
			byUnit[fmt.Sprintf("global_asm.%016x", tcx.DefPathHash(it.Def))] = it
		}
	}
	tmp := strings.TrimSuffix(obj, ".o") + ".probe.o"
	defer os.Remove(tmp)
	assembles := func(cs []asmChunk) (bool, string) {
		m := backend.NewModule(backend.Options{})
		for _, c := range cs {
			m.AppendAsm(c.unit, c.text, c.att)
		}
		if e := m.AssembleAsm(tmp); e != nil {
			return false, e.Error()
		}
		return true, ""
	}
	var bad []*itemError
	var find func(cs []asmChunk) bool
	find = func(cs []asmChunk) bool {
		ok, msg := assembles(cs)
		if ok {
			return true
		}
		if len(cs) == 1 {
			it, known := byUnit[cs[0].unit]
			if !known {
				return false
			}
			bad = append(bad, &itemError{item: tcx.MonoItemString(it), msg: "internal compiler error: " + msg,
				mono: it, span: tcx.DefSpan(it.DefId()), stage: "backend"})
			return true
		}
		h := len(cs) / 2
		return find(cs[:h]) && find(cs[h:])
	}
	if !find(chunks) || len(bad) == 0 {
		return err
	}
	return &unsupportedItems{bad}
}
