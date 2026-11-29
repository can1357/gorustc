// Package metadata writes and reads gorustc crate metadata: the per-crate
// file a library compile produces (`lib<name>-<hash>.rmeta`, also embedded
// as the only member of the `.rlib`) and every downstream compile maps
// instead of re-running the crate's eager phase (design §8.1,
// perf-design §2.2).
//
// [Encode] serializes a crate whose eager phase ran in this process (its
// definitions, module children, item lists, lang and diagnostic items,
// source files and hygiene). [Load] maps the bytes back as a [*Crate] that
// serves the crate's definition table to middle and its tables to the
// queries. Loading is lazy: it validates the container and installs the
// definition table in O(1); every table is read in place or decoded only
// when a query asks for it.
//
// # File format
//
// All integers are little-endian. Fixed-size tables are read in place;
// variable-size data are codec varint streams. Sections are 8-byte aligned.
//
//	prefix      magic[16] "\x7fGORUSTC-META\x00\x00\x00"
//	            formatVersion u32, numSections u32, schemaHash u64
//	            buildID [32]u8                     compiler build id
//	            stableCrateID u64
//	directory   n × {id u32, 0 u32, off u64, len u64}, ids ascending: the
//	            built-in sections (ids < 64) and the opaque sections of
//	            other packages that are present (ids 64..127, sections.go)
//	HEADER      varint stream: name, crate types, edition, cfg stamp,
//	            option flags, native libs, link search, remap, features,
//	            interface/content hash slots (see [Header])
//	DEPS        n × 48: {stableCrateID u64, name StrRef u32, flags u32,
//	            interfaceHash [32]u8}; DefRef dep i>0 is DEPS[i-1]
//	STR         strings, each uvarint length + bytes; a StrRef is the offset
//	DEFS        n × 44, one per DefIndex: {defPathHash u64, parent u32,
//	            name StrRef, disambiguator u32, visModule u32, kind u8,
//	            pathKind u8, flags u16, defSpan {file, lo, hi, ctxt u32}}
//	LANG, DIAG  n × {name StrRef u32, def DefIndex u32}, definition order
//	MODCHILD    nmods u32, nmods × {mod u32, n u32, entries u32, index u32}
//	            sorted by mod; per module n entries in original order
//	            (varint streams) and an index of n × {name StrRef u32,
//	            ns<<30 | entry u32} sorted by (ns, name, original order)
//	MODITEMS    crateItems u32, nmods u32, nmods × {mod u32, off u32}
//	            sorted by mod, then varint-encoded item lists
//	SOURCES     source-file table (byte format owned by base)
//	HYGIENE     expansion and syntax-context tables (owned by base)
//	SIGS (64)   item signature tables (opaque, owned by collect)
//	MIR (65)    polymorphic MIR of sysroot bodies (opaque, owned by mir)
//
// A reference to a definition is a DefRef {dep, index}: dep 0 is the
// encoded crate, dep i the crate DEPS[i-1], identified across sessions by
// its stable crate id and mapped to the session's CrateNum on first use.
//
// Two encodes of the same crate state produce identical bytes: the encoder
// is single-threaded and visits definitions, modules and items in their
// deterministic orders, and numbers strings, files and hygiene records by
// first reference.
package metadata
