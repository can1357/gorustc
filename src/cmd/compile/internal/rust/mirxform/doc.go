// Package mirxform transforms built MIR into the bodies const evaluation
// and code generation consume: const promotion, drop elaboration, the
// runtime lowering and cleanup passes, and MIR shims (drop glue, clone,
// fn-pointer, closure-once, vtable, reify, thread-local and constructor
// shims) and the MIR optimizations (inlining, GVN, const propagation,
// jump threading, copy/destination propagation, ...). It is a port of
// rustc_mir_transform; dataflow analyses come from package dataflow. Call [Provide] once at startup to register its
// providers; [DumpPipeline] and [DumpShim] replay the pipeline with a
// [Dumper] at rustc's `-Zdump-mir` points for differential testing.
//
// # Pipeline
//
// The query structure is rustc's: mir_built (package mirbuild, the bare
// built body) → mir_promoted (rustc's mir_built passes, required consts,
// promotion; phase AnalysisInitial) → mir_drops_elaborated_and_const_checked
// (analysis cleanup, runtime lowering, runtime cleanup; RuntimePostCleanup)
// → mir_for_ctfe (consts, statics, const fns) / optimized_mir (runtime
// bodies; RuntimeOptimized); promoted_mir runs the analysis-to-runtime
// passes on each promoted. Constructors get build_adt_ctor's body directly.
// Shims are built by makeShim and run rustc's make_shim pass list.
//
// # Pass gating
//
// Pass lists and their order are rustc's (lib.rs, shim.rs), and every
// pass is gated as in rustc: required passes always run; optional passes
// follow the last -Zmir-enable-passes toggle naming them, else their
// policy (rustc `MirPass::policy`), evaluated per body with the body's
// mir-opt-level (-Zmir-opt-level, else 1, overridden by `#[optimize]`) and
// its crate's codegen settings and MIR
// options (sysroot crates use std's bootstrap flags: -Zinline-mir,
// -Zinline-mir-preserve-debug, -Zmir-strip-debuginfo=
// locals-in-tiny-functions). `withMinOptLevel` is rustc's `o1(..)`.
//
// Unlike rustc, -C opt-level does not raise the default mir-opt-level to
// 2: gorustc optimizes for compile speed, and the level-2 passes (Inline,
// GVN, ScalarReplacementOfAggregates, DataflowConstProp, JumpThreading,
// DestinationPropagation, ...) cost about a quarter of release-build wall
// time while only speeding up the generated code. They stay available
// through -Zmir-opt-level, -Zmir-enable-passes and -Zinline-mir.
// ForceInline is required and always runs.
//
// Passes of rustc's lists not run here, all lints, borrowck-only or
// coverage passes: CheckForceInline, CheckCallRecursion, CheckPackedRef,
// CheckConstItemMutation, CheckMutRestriction, FunctionItemReferences,
// SanityCheck, InstrumentCoverage, the const_precise_live_drops
// CheckLiveDrops lint, Subtyper (lifetimes are erased: subtyping is
// equality), CheckDropRecursion, KnownPanicsLint, RemovePlaceMention (this
// MIR has no PlaceMention). StateTransform calls the coroutine package's
// hook (see SetCoroutineHooks).
//
// -Zdump-mir=FILTERS (and -Zdump-mir-dir) write rustc-style per-pass dump
// files from the providers.
//
// Validation (rustc -Zvalidate-mir) runs after every pass when the
// environment variable GORUSTC_VALIDATE_MIR is set.
package mirxform
