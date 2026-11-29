// Package infer is the inference context of the Rust frontend: type,
// integer, float and const inference variables, their unification tables
// with snapshots, relating types (equality, subtyping, least upper bound),
// generalization and the occurs check, resolution of variables, the type
// freshener used for selection caches, the opaque type storage, the
// projection cache, and the obligation data types shared with trait
// solving. It is a port of rustc_infer::infer (old trait solver only) plus
// the relation machinery of rustc_type_ir::relate and the ena unification
// tables.
//
// # Contexts
//
// An [*InferCtxt] is created per body or per query with [NewBuilder] and
// [Builder.Build] for a [ty.TypingMode]. It belongs to one goroutine. All
// mutation goes through it; [InferCtxt.StartSnapshot], [InferCtxt.RollbackTo]
// and [InferCtxt.CommitFrom] (and the helpers [InferCtxt.Probe],
// [InferCtxt.CommitIfOk], [FudgeInferenceIfOk]) undo or keep every change to
// every table: type/int/float/const variables (including variables created
// inside the snapshot), the sub-unification table, the projection cache and
// the opaque type storage.
//
// # Crate views
//
// The typing mode an inference context is built with carries a
// [ty.CrateView] (design §5.1.2): the crates whose impls analysis through
// the context may see. [InferCtxt.View] exposes it; [InferCtxt.TypingEnv],
// [InferCtxt.Fork] and [InferCtxt.ForkWithTypingMode] keep it. Every cache
// in this package belongs to one context, so no cache is shared across
// views.
//
// # Regions, universes and binders
//
// Lifetimes are erased in this compiler and `for<'a>` binders do not exist
// in ty, so the region machinery of rustc_infer (region variables, region
// constraints, lexical region resolution, outlives, leak check) and
// universes are absent. rustc calls map as follows:
//
//   - instantiate_binder_with_fresh_vars, enter_forall, Binder::dummy,
//     skip_binder, rebind: the value itself (no binder to open).
//   - next_region_var, sub_regions, equate_regions, region obligations:
//     nothing (regions do not exist).
//   - next_ty_var_in_universe, create_next_universe, universe(): plain
//     next_ty_var; every variable can name everything.
//   - fully_resolve / deeply_resolve_via_region_graph: [FullyResolve].
//   - resolve_vars_if_possible / deeply_resolve_ignoring_regions:
//     [ResolveVarsIfPossible].
//
// # Variance
//
// gorustc computes no variances (there is no variances_of query), so when
// subtyping descends into ADT, fn-def and alias arguments they are related
// invariantly. The builtin type constructors keep rustc's variances (`&T`,
// `*const T`, slices, arrays, tuples covariant; `&mut T`, `*mut T`
// invariant; fn pointer inputs contravariant), so subtyping between two
// unresolved type variables at those positions produces a
// [ty.PredSubtype] obligation exactly as in rustc, which the type checker's
// fallback relies on.
//
// # Canonicalization
//
// Canonical queries are not ported: trait evaluation and normalization run
// in place inside snapshots, and caches are keyed by values freshened with
// [TypeFreshener] (the per-context [InferCtxt.SelectionCache] and
// [InferCtxt.EvaluationCache]) or by inference-free values (global query
// caches).
package infer
