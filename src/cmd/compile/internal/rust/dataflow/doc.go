// Package dataflow is a port of rustc_mir_dataflow: a generic dataflow
// framework over MIR (lattices, forward and backward analyses solved to a
// fixpoint, results cursors and visitors), move paths and drop-flag
// effects for drop elaboration, and the standard analyses (maybe
// initialized / uninitialized / ever initialized places, liveness, storage
// liveness, borrowed locals, requires-storage). It also holds the bit sets
// of rustc_index::bit_set that the analyses use.
//
// Analyses run on one body on one goroutine; their results are plain
// values owned by the caller.
package dataflow
