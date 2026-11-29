// Package cache is the content-addressed on-disk store behind gorustc's
// persistent caches: the instance cache (machine code and mono edges per
// mono item), the MIR cache and the type-check caches (perf-design §3.5–§3.7).
// It maps a 128-bit [Key] to an opaque byte value, shared by every gorustc
// process that opens the same directory.
//
// Lookups are the hot path: a hello build does tens of them inside a 6 ms
// budget, a cold final compile 10⁵. A hit costs one or two cache-line probes
// of a memory-mapped hash table and a key compare, and returns a view of the
// mapped value without copying or allocating. The value's checksum is
// verified at its first hit in a process; entries are immutable, so later
// hits through the same slot word skip it (Options.Paranoid checks every
// hit, for verify mode).
// Opening a store maps one index file; nothing is scanned.
//
// # Directory layout and file format
//
//	<dir>/
//	  lock                 flock(LOCK_EX) serializes generation changes (create, repair, compact)
//	  current -> g00000007 symlink naming the current generation, replaced by rename
//	  g00000007/           one generation
//	    index              hash table, mmap'd read-write and shared by all processes
//	    s0001 s0002 ...    append-only segment files, one writer process at a time each
//	  g00000006/           older generation, deleted once no process holds its index lock
//
//	index (little-endian):
//	  0     "GRSCIDX1"  version u32  slotsLog2 u32  gen u64  headerSum u64 (CRC-32 of bytes 0..24)
//	  64    epoch u64     opens of this generation; a process's last-use stamp  ┐ mutable, one
//	  128   nextSeg u64   next segment number to create                         │ cache line
//	  192   count u64     occupied slots                                        │ each, updated
//	  256   bytes u64     bytes appended to segments                            │ with atomic
//	  320   sealed u32    1 once a compaction replaced this generation          ┘ instructions
//	  4096  slot[2^slotsLog2]  u64: tag(24) | segment(10) | offset(30); 0 = empty
//	  ...   stamp[2^slotsLog2] u32: epoch of the slot's last get or put
//
//	segment:
//	  0     "GRSCSEG1"  gen u64
//	  16    entry*  (unaligned, back to back)
//	entry:
//	  sum u32 | len u32 | key [16] | value [len]
//	  sum = CRC-32 (IEEE) of len‖key‖value
//
// The slot's position is the key's low 64 bits modulo the table size
// (linear probing, at most 256 probes); the tag, bits 40..63 of the same
// word, filters probes so that only matching slots touch a segment. The
// full key is in the entry: a slot is only a hint, every hit is validated
// against the entry's key and bounds, and its checksum is verified before
// the first hit through each slot word, so a damaged index or segment
// yields misses and never a wrong value. Entry overhead is 24 bytes
// in the segment plus a 12-byte slot (16–24 bytes per entry at the 50–75 %
// load the table runs at).
//
// # Concurrency and crash safety
//
// Readers take no lock. A writer appends an entry with pwrite to a segment
// it holds with an exclusive flock (its own, or an idle one left by an
// exited process: appends start at the file size, so published bytes are
// never rewritten) and then publishes it with one 64-bit compare-and-swap on
// the slot word in the shared mapping: an empty slot is claimed, the slot
// holding the same key is replaced (one slot per key; the last put wins).
// The entry bytes are in the page cache before the slot points at them, and
// every process sees the same page cache, so a reader that sees a slot sees
// the whole entry. A writer killed at any point leaves either no slot
// update or a complete entry; unreferenced tails of segments are dead
// bytes reclaimed by compaction. Power loss can reorder writeback of index
// and segment pages; the checksum turns any entry so torn into a miss.
// Corrupt index headers, missing generations or a dangling "current" link
// make Open create a fresh generation.
//
// A process holds a shared flock on the index of every generation it uses.
// Files are never truncated or rewritten in place, and a mapping is never
// unmapped while a value may point into it: values stay valid for the life
// of the process.
//
// # Compaction and eviction
//
// Every slot carries the epoch (a per-generation counter incremented by each
// Open) of its last hit or put. When the bytes appended to a generation
// exceed the size budget, the index passes 62.5 % load or a put found no
// slot, or the generation has more than 512 segments, Close starts a
// detached, low-priority helper process (the running executable with
// [CompactArg]; compaction never runs in a compiling process unless
// Options.Compaction asks for it). The helper, or an explicit Compact, of
// the process that wins the directory lock non-blockingly writes the most
// recently used entries into a new generation — all of them
// if they fit the budget, else half the budget's worth, newest epochs first
// — with an index sized to 25–50 % load, points "current" at it and seals
// the old one. Processes still reading the old generation keep their
// mappings; readers and writers see the seal at their next miss or put and
// move to the new generation. The old directory is deleted by the first
// sweep that obtains its index lock exclusively, i.e. after every process
// using it has exited or closed the store (flocks vanish with the process,
// also on kill -9).
//
// # Design choice
//
// The alternative considered was an LSM-style store: per-process segments
// with sorted immutable index files published at process exit and merged in
// the background (perf-design §3.7 first draft). It needs no shared mutable
// memory, but Open must map every index file (k mmaps), a lookup is k binary
// searches (≈1–3 µs for k ≤ 16, over the 1 µs budget), and a process's puts
// become visible to the others only when it exits, so the parallel
// compilers of one cargo build cannot share instances. The shared
// open-addressing table gives O(1) open and lookup and immediate sharing,
// at the price of a fixed capacity per generation (grown by compaction) and
// of index pages dirtied by stamp updates (at most once per entry and
// process).
package cache
