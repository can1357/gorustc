package expand

import (
	"errors"
	"sort"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/procmacro"
	"cmd/compile/internal/rust/session"
	"cmd/compile/internal/rust/syntax"
)

// This file ports proc_macro.rs: running a procedural macro (through the
// proc-macro server in hybrid mode) with the spans and environment rustc's
// proc_macro server gives it.

// spanResolver answers proc_macro's `Span::parent` / `Span::source`.
type spanResolver struct{}

func (spanResolver) ParentCallsite(sp base.Span) (base.Span, bool) { return sp.ParentCallsite() }
func (spanResolver) SourceCallsite(sp base.Span) base.Span         { return sp.SourceCallsite() }

// procMacroEnv returns the environment of the crate's proc-macro
// expansions: the environment rustc was invoked with for this crate.
func (cx *ExtCtxt) procMacroEnv() []procmacro.EnvVar {
	if cx.pmEnv == nil {
		env := make([]procmacro.EnvVar, 0, len(cx.krate.Env))
		for k, v := range cx.krate.Env {
			env = append(env, procmacro.EnvVar{Name: k, Value: v})
		}
		sort.Slice(env, func(i, j int) bool { return env[i].Name < env[j].Name })
		cx.pmEnv = env
	}
	return cx.pmEnv
}

// runProcMacro runs proc macro pm on input (and attribute arguments attr
// for attribute macros) in the current expansion (rustc's
// `BangProcMacro::expand` / `AttrProcMacro::expand` /
// `expand_derive_macro` with `proc_macro_server::Rustc::new`). splice
// says which bodies of an attribute macro's input replay logs may splice. Pure libraries' outputs go through the expansion
// cache.
func (cx *ExtCtxt) runProcMacro(pm *ProcMacro, input, attr syntax.TokenStream, span base.Span, splice spliceKind) syntax.TokenStream {
	expn := cx.current.ID
	data := expn.ExpnData()
	req := procmacro.ExpandRequest{
		Macro:     pm.Name,
		Kind:      pm.Kind,
		Input:     input,
		Attr:      attr,
		Env:       cx.procMacroEnv(),
		Cwd:       cx.krate.WorkDir,
		DefSite:   data.DefSite.WithDefSiteCtxt(expn),
		CallSite:  data.CallSite.WithCallSiteCtxt(expn),
		MixedSite: data.CallSite.WithMixedSiteCtxt(expn),
		Sources:   cx.Sess.SourceMap,
		Resolver:  spanResolver{},
	}
	iv := cx.newPMInvocation(pm, &req)
	class, _ := pm.Lib.Class()
	if class == procmacro.PurityStateful || (class == procmacro.PurityPure && cx.pmCache != nil) {
		iv.setKeys(splice)
	}
	cacheable := cx.pmCache != nil && class == procmacro.PurityPure && req.Key != [32]byte{}
	if cacheable {
		if v, ok := cx.pmCache.Get(req.Key); ok {
			if out, ok := iv.decodeOutput(v); ok {
				cx.PMCache.Hits++
				return out
			}
		}
		cx.PMCache.Misses++
	}
	var res procmacro.ExpandResult
	var err error
	if cx.pmSess != nil {
		res, err = pm.Lib.ExpandIn(cx.pmSess, req)
	} else {
		res, err = pm.Lib.Expand(req)
	}
	if err != nil {
		var pe *procmacro.PanicError
		if errors.As(err, &pe) {
			switch pm.Kind {
			case procmacro.MacroDerive:
				abort(errorf(data.CallSite, "proc-macro derive panicked: %s", pe.Message))
			case procmacro.MacroAttr:
				abort(errorf(span, "custom attribute panicked: %s", pe.Message))
			}
			abort(errorf(span, "proc macro panicked: %s", pe.Message))
		}
		var ice *base.ICE
		if errors.As(err, &ice) {
			panic(ice)
		}
		var div *procmacro.ReplayDivergence
		if errors.As(err, &div) {
			// The caller restarts the crate's expansion without the log.
			abort(div)
		}
		abort(errorf(span, "proc macro `%s`: %v", pm.Name, err))
	}
	for _, v := range res.TrackedEnv {
		cx.envDeps[v.Name] = session.EnvDep{Name: v.Name, Value: v.Value, Set: v.Set}
	}
	for _, p := range res.TrackedPaths {
		cx.trackFile(p)
	}
	if cacheable {
		// Outputs that read positions, the environment or files depend
		// on more than the key covers.
		if res.PositionDependent || len(res.TrackedEnv) > 0 || len(res.TrackedPaths) > 0 {
			cx.PMCache.Uncacheable++
		} else if v, ok := iv.encodeOutput(res.Output); ok {
			cx.pmCache.Put(req.Key, v)
		} else {
			cx.PMCache.Unreferenced++
		}
	}
	return res.Output
}

// PMCacheStats counts the expansion cache's use by a crate's pure proc
// macros.
type PMCacheStats struct {
	Hits, Misses int
	// Uncacheable outputs read positions, the environment or files.
	Uncacheable int
	// Unreferenced outputs had a span not expressible by reference to the
	// invocation (frontend-design §2.C; expected to be 0).
	Unreferenced int
}
