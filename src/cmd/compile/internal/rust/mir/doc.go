// Package mir is the MIR data model of the Rust frontend: bodies, basic
// blocks, statements, terminators, places, operands, rvalues and constants;
// the const-eval data model (scalars, pointers, allocations, the global
// allocation table); mono items; CFG traversals, dominators, visitors,
// patching and the MIR printer. It is a port of rustc_middle::mir (plus
// rustc_middle::mono and rustc_mir_transform's MirPatch) for a compiler
// without borrow checking. It does not import middle; helpers that need
// the query context (typing of places and rvalues, instantiation, constant
// evaluation wrappers, the printer environment) live in package mirutil.
//
// # Borrowck-only constructs are not modelled
//
// The following rustc constructs exist only for borrow checking,
// diagnostics or instrumentation and have no representation here. The MIR
// builder port must simply not emit them:
//
//   - statements FakeRead, PlaceMention, AscribeUserType (and user type
//     annotations / UserTypeProjections in general), Coverage,
//     BackwardIncompatibleDropHint;
//   - terminators FalseEdge and FalseUnwind: emit `Goto{real_target}`
//     instead (rustc's CleanupPostBorrowck does exactly this rewrite);
//   - fake borrows (`&fake`, `&fake shallow`): emit nothing;
//   - two-phase and closure-capture mutable borrows: emit plain BorrowMut;
//   - loop unrolling hints on Goto.
//
// See coverage_test.go for the full variant-by-variant table of
// rustc_middle/src/mir/syntax.rs.
//
// # Representation
//
// Statements are one flat struct ([Statement]) tagged by
// [StatementKind]. Terminator kinds ([TerminatorKind]) and rvalues
// ([Rvalue]) are interfaces implemented by pointer structs, so passes that
// own a body rewrite them in place. Places are interned ([Place] is
// comparable and usable as a map key). Optional indices use sentinels:
// [NoBlock], [NoLocal], [NoField], [NoSourceScope]; optional promoted
// indices use [OptPromoted] whose zero value is "none".
//
// The stages of the MIR pipeline (mir_built, mir_promoted,
// mir_drops_elaborated_and_const_checked) return their bodies in a
// [Steal]: the next stage takes the body over and mutates it in place, so
// one body exists per stage chain. The final bodies (optimized_mir,
// mir_for_ctfe, promoted_mir, mir_shims) are shared and immutable; a pass
// that needs a private copy of one uses [Body.Clone]. [BasicBlocks] caches predecessors, reverse postorder and
// dominators; every change to blocks or terminators must go through
// [BasicBlocks.Mut] (or be followed by [BasicBlocks.Invalidate]).
//
// # Concurrency
//
// Interned projections and the [AllocMap] are safe for concurrent use.
// AllocIds are handed out concurrently, so their numeric values differ
// between runs: nothing observable (symbol names, output order) may depend
// on them.
//
// # Printing and diffing against rustc
//
// [PrintBody] writes rustc's `--emit=mir` / `-Zdump-mir` format for one
// body without extra comments. Statement, terminator, rvalue, operand,
// place and constant syntax is rustc's. Type and path spellings differ
// (gorustc prints defining paths, rustc mixes trimmed visible paths and
// full paths), as do closure spans, allocation numbering and scope
// nesting; [NormalizeForDiff] canonicalizes both sides so that dumps can
// be compared line by line.
package mir
