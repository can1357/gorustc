package syntax

import (
	"hash/maphash"
	"strings"
	"sync"
	"sync/atomic"

	"cmd/compile/internal/rust/base"
)

// Symbol is an interned string: identifier names, literal text, doc
// comment text. Symbols are process-wide (one compile is one process), so
// tokens of every crate share one table and compare names by integer.
// The zero Symbol is "".
type Symbol uint32

// The symbol table is append-only: a fixed directory of chunks, each
// published once with an atomic store, so String is two loads without a
// lock. Interning goes through sharded maps.
const (
	symChunkBits = 12
	symChunkLen  = 1 << symChunkBits
	symMaxChunks = 1 << 15 // 2^27 symbols
	symShards    = 64
)

type symChunk [symChunkLen]string

var symtab struct {
	n      atomic.Uint32
	grow   sync.Mutex
	chunks [symMaxChunks]atomic.Pointer[symChunk]
	seed   maphash.Seed
	once   sync.Once
	shards [symShards]symShard
}

type symShard struct {
	mu sync.Mutex
	m  map[string]Symbol
	_  [40]byte // keep shards on separate cache lines
}

func symInit() {
	symtab.seed = maphash.MakeSeed()
	for i := range symtab.shards {
		symtab.shards[i].m = make(map[string]Symbol)
	}
	// Symbol 0 is "".
	symtab.n.Store(1)
	symtab.chunks[0].Store(new(symChunk))
}

// Intern returns the symbol of s. The table keeps its own copy of s.
func Intern(s string) Symbol { return intern(s, true) }

// intern returns the symbol of s; clone is false when s points into
// memory that lives as long as the process (source files).
func intern(s string, clone bool) Symbol {
	if s == "" {
		return 0
	}
	symtab.once.Do(symInit)
	sh := &symtab.shards[maphash.String(symtab.seed, s)%symShards]
	sh.mu.Lock()
	if sym, ok := sh.m[s]; ok {
		sh.mu.Unlock()
		return sym
	}
	if clone {
		s = strings.Clone(s)
	}
	sym := Symbol(symtab.n.Add(1) - 1)
	ci := int(sym >> symChunkBits)
	if ci >= symMaxChunks {
		sh.mu.Unlock()
		base.Bugf("symbol table full")
	}
	c := symtab.chunks[ci].Load()
	if c == nil {
		symtab.grow.Lock()
		if c = symtab.chunks[ci].Load(); c == nil {
			c = new(symChunk)
			symtab.chunks[ci].Store(c)
		}
		symtab.grow.Unlock()
	}
	c[sym&(symChunkLen-1)] = s
	sh.m[s] = sym
	sh.mu.Unlock()
	return sym
}

// String returns the interned string.
func (s Symbol) String() string {
	if s == 0 {
		return ""
	}
	return symtab.chunks[s>>symChunkBits].Load()[s&(symChunkLen-1)]
}

// symCache is a lexer's private cache in front of the shared table.
type symCache map[string]Symbol

func (c *symCache) intern(s string, clone bool) Symbol {
	if s == "" {
		return 0
	}
	if *c == nil {
		*c = make(symCache, 256)
	}
	if sym, ok := (*c)[s]; ok {
		return sym
	}
	sym := intern(s, clone)
	(*c)[sym.String()] = sym
	return sym
}

// Interpolated identifiers and lifetimes (NtIdent/NtLifetime) carry a
// second span, the identifier's own. It lives in an append-only table,
// and the token's sym field holds the entry's index; the entry holds the
// name. Entries are never freed (one per metavariable substitution).
type ntEntry struct {
	name Symbol
	span base.Span
}

const (
	ntChunkBits = 12
	ntChunkLen  = 1 << ntChunkBits
	ntMaxChunks = 1 << 16 // 2^28 entries
)

type ntChunk [ntChunkLen]ntEntry

var nttab struct {
	n      atomic.Uint32
	grow   sync.Mutex
	chunks [ntMaxChunks]atomic.Pointer[ntChunk]
}

func newNt(name Symbol, span base.Span) uint32 {
	i := nttab.n.Add(1) - 1
	ci := int(i >> ntChunkBits)
	if ci >= ntMaxChunks {
		base.Bugf("interpolated identifier table full")
	}
	c := nttab.chunks[ci].Load()
	if c == nil {
		nttab.grow.Lock()
		if c = nttab.chunks[ci].Load(); c == nil {
			c = new(ntChunk)
			nttab.chunks[ci].Store(c)
		}
		nttab.grow.Unlock()
	}
	c[i&(ntChunkLen-1)] = ntEntry{name, span}
	return i
}

func ntGet(i Symbol) *ntEntry {
	return &nttab.chunks[i>>ntChunkBits].Load()[i&(ntChunkLen-1)]
}
