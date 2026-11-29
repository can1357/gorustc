// Package incr is the persistent per-artifact state of incremental final
// compiles (perf-design §3.4): the inputs the previous build saw, its mono
// graph and the inverted dependency index that turns a set of changed base
// inputs into the set of items to recompute, so that a rebuild costs time
// proportional to the edit rather than to the program.
//
// A [State] lives next to the artifact in `<artifact>.gorustc-state`. It
// holds
//
//   - per crate (stable crate id): its content hash and a copy of its
//     owner fingerprint table (def-path hash → signature, body and base
//     position fingerprints); the root crate is a crate like the others,
//     whose owner entries are updated one by one;
//   - the mono graph: per item its session-independent key, kind, symbol,
//     size estimate, link unit, `uses` edges as [ItemID]s, foreign
//     references and the base inputs its computation recorded; a reference
//     count (incoming edges) and the root set decide liveness;
//   - the inverted dependency index: every recorded base input ([DepKey])
//     with its fingerprint and the sorted posting list of the items that
//     recorded it.
//
// Invariant between commits: every live item is valid with respect to the
// fingerprints of the index, i.e. recomputing it would record exactly its
// stored dependencies and fingerprints. A rebuild establishes it again by
// computing the changed inputs (Δ), invalidating their posting lists
// ([State.Invalidate]) and recomputing every live invalidated item
// ([State.Pending], [State.SetItem]) before [State.Commit].
//
// # File format
//
// All integers little-endian.
//
//	0     superblock slot 0 (128 bytes)
//	512   superblock slot 1 (128 bytes)
//	4096  base snapshot: section directory + sections (fixed-size sorted
//	      records, mapped and read in place)
//	…     journal: contiguous segments, each {magic "JSEG", len u32,
//	      index u32, crc u32, payload, padding to 8}
//
//	slot: magic "GRSSTAT1" | version u32 | pad u32 | seq u64 |
//	      build id [32] | options [32] | baseOff u64 | baseLen u64 |
//	      journalEnd u64 | baseCRC u32 | nseg u32 | pad u32 | crc u32
//
// A commit appends one segment (the session's operations) at journalEnd
// and then writes the slot that is not current with seq+1 and the new
// journal end; when the journal grows past a fraction of the base, it
// instead writes a fresh compacted file and renames it over the old one.
// Opening picks the valid slot with the highest seq whose base checksum
// and every journal segment verify, and replays the segments; a torn
// commit therefore opens as the previous state, and a state with no valid
// slot is reported as corrupt (the caller then builds from scratch). No
// write is ever made inside the data a valid slot describes.
package incr
