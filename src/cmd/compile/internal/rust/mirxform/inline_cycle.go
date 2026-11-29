package mirxform

// Port of rustc_mir_transform/src/inline/cycle.rs: the call-graph queries
// the inliner uses to avoid query cycles (optimized_mir of f inlining g
// while optimized_mir of g inlines f).
//
// "Local" in rustc means "in the crate being compiled"; in the
// whole-program model every crate's optimized MIR is computed in one
// session, so a definition is local to a query when it is in the root
// definition's crate.

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/mirutil"
	"cmd/compile/internal/rust/syntax"
	"cmd/compile/internal/rust/ty"
)

// shouldRecurse reports whether the cycle walk looks into callee's
// callees (rustc should_recurse).
func shouldRecurse(tcx *middle.Ctxt, callee ty.Instance) bool {
	switch callee.Def.Tag {
	case ty.InstItem:
		// Without MIR the inliner cannot cause cycles through callee.
		if !tcx.IsMirAvailable(callee.DefId()) {
			return false
		}
	case ty.InstIntrinsic, ty.InstLlvmIntrinsic, ty.InstVirtual:
		return false
	case ty.InstVTableShim, ty.InstReifyShim, ty.InstFnPtrShim, ty.InstClosureOnceShim,
		ty.InstConstructCoroutineInClosureShim, ty.InstThreadLocalShim, ty.InstCloneShim:
		// Inlining these shims and inlining again can reach a function.
	case ty.InstFnPtrAsPtrShim, ty.InstFnPtrFromPtrShim:
		// These shims call nothing.
		return false
	case ty.InstDropGlue, ty.InstFutureDropPollShim, ty.InstAsyncDropGlue, ty.InstAsyncDropGlueCtorShim:
		if callee.Flags()&ty.HasParam != 0 {
			return false
		}
	}
	return newPassCtx(tcx, callee.DefId()).shouldRun(passInline) || forceInlineForCallee(tcx, callee.Def.DefId())
}

// cycleWalk is the state of one mir_callgraph_cyclic computation.
type cycleWalk struct {
	tcx    *middle.Ctxt
	env    ty.TypingEnv
	target base.DefId
	seen   map[ty.Instance]bool
	// involved are the root-crate functions on a path back to target.
	involved map[base.DefId]struct{}
	limiter  map[base.DefId]int
	limit    int
}

// process reports whether target is reachable from caller, false in ok
// when the recursion limit was hit (rustc process).
func (w *cycleWalk) process(caller ty.Instance) (reaches, ok bool) {
	tcx := w.tcx
	var callees []ty.Instance
	if caller.Def.Tag == ty.InstItem && caller.DefId().Krate != w.target.Krate {
		// rustc reads non-local items' callees from their optimized MIR
		// (instance_mir), which cannot depend on the root's crate.
		callees = inlinerCalleesOfBody(tcx, tcx.InstanceMir(caller.Def))
	} else {
		callees = tcx.MirInlinerCallees(caller.Def)
	}
	for _, c := range callees {
		args, ok := middle.TryInstantiateMirAndNormalizeErasingRegions(tcx, caller, w.env, c.Args)
		if !ok {
			continue
		}
		callee, ok := tcx.TryResolveInstance(w.env, c.DefId(), args)
		if !ok {
			continue
		}
		// Found a path.
		if callee.DefId() == w.target {
			reaches = true
			w.seen[callee] = true
			continue
		}
		// Constructors cannot cause a query cycle.
		if tcx.IsCtor(callee.DefId()) {
			continue
		}
		if !shouldRecurse(tcx, callee) {
			continue
		}
		calleeReaches, seen := w.seen[callee]
		if !seen {
			w.seen[callee] = false
			n := w.limiter[callee.DefId()]
			if n > w.limit {
				return false, false
			}
			w.limiter[callee.DefId()] = n + 1
			r, ok := w.process(callee)
			if !ok {
				return false, false
			}
			calleeReaches = r
			w.seen[callee] = r
		}
		if calleeReaches {
			if callee.DefId().Krate == w.target.Krate {
				// optimized_mir of a non-local definition cannot cycle.
				w.involved[callee.DefId()] = struct{}{}
			}
			reaches = true
		}
	}
	return reaches, true
}

// mirCallgraphCyclicProvider computes the functions of root's crate that
// lie on a call-graph cycle through root, nil if the walk gave up at the
// recursion limit (rustc mir_callgraph_cyclic).
func mirCallgraphCyclicProvider(tcx *middle.Ctxt, root base.DefId) *middle.CallgraphCyclic {
	if tcx.IsCtor(root) {
		base.Bugf("mirxform: mir_callgraph_cyclic on constructor %s", tcx.DefPathStr(root))
	}
	// A reduced limit: the trait solver must not hit its own limit first,
	// and inlining 64 levels deep is not useful anyway.
	w := &cycleWalk{
		tcx: tcx, env: tcx.TypingEnvPostAnalysis(root), target: root,
		seen: map[ty.Instance]bool{}, involved: map[base.DefId]struct{}{}, limiter: map[base.DefId]int{},
		limit: crateRecursionLimit(tcx, root.Krate) / 8,
	}
	rootInstance := ty.NewInstance(root, tcx.IdentityArgs(root))
	if !shouldRecurse(tcx, rootInstance) {
		return &middle.CallgraphCyclic{Defs: w.involved}
	}
	if _, ok := w.process(rootInstance); !ok {
		return nil
	}
	return &middle.CallgraphCyclic{Defs: w.involved}
}

// crateRecursionLimit is crate c's `#![recursion_limit]` (rustc
// tcx.recursion_limit(), default 128).
func crateRecursionLimit(tcx *middle.Ctxt, c base.CrateNum) int {
	s, ok := syntax.FirstAttrValueStrByName(tcx.HirKrateAttrs(c), "recursion_limit")
	if !ok {
		return 128
	}
	n := 0
	for _, ch := range s {
		if ch < '0' || ch > '9' {
			base.Bugf("mirxform: invalid `#![recursion_limit = %q]`", s)
		}
		n = min(n*10+int(ch-'0'), 1<<30)
	}
	return n
}

// mirInlinerCalleesProvider lists the distinct (def, args) pairs called
// by the body of instance k, looking through const_eval_select to its
// runtime function (rustc mir_inliner_callees). The query serves the
// cycle walk on items of the root's crate, whose pre-optimization
// (mir_promoted) body it reads; the walk reads other crates' items from
// their optimized MIR directly, as rustc does for non-local items.
func mirInlinerCalleesProvider(tcx *middle.Ctxt, k ty.InstanceKind) []ty.Instance {
	if k.Tag == ty.InstItem {
		return inlinerCalleesOfBody(tcx, tcx.MirPromoted(k.Def).Body.Borrow())
	}
	return inlinerCalleesOfBody(tcx, tcx.InstanceMir(k))
}

// inlinerCalleesOfBody lists the distinct callees of body's calls.
func inlinerCalleesOfBody(tcx *middle.Ctxt, body *mir.Body) []ty.Instance {
	var calls []ty.Instance
	seen := map[ty.Instance]struct{}{}
	for i := range body.BasicBlocks.All() {
		call, ok := body.Block(mir.BasicBlock(i)).Term().Kind.(*mir.Call)
		if !ok {
			continue
		}
		t := mirutil.OperandTy(tcx, body.LocalDecls, &call.Func)
		if t.Kind() != ty.FnDef {
			continue
		}
		def, args := t.DefId(), t.Args()
		if tcx.IsIntrinsic(def, "const_eval_select") {
			t = mirutil.OperandTy(tcx, body.LocalDecls, &call.Args[2].Node)
			if t.Kind() != ty.FnDef {
				continue
			}
			def, args = t.DefId(), t.Args()
		}
		in := ty.NewInstance(def, args)
		if _, dup := seen[in]; dup {
			continue
		}
		seen[in] = struct{}{}
		calls = append(calls, in)
	}
	return calls
}
