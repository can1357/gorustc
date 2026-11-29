package codegen

import (
	"encoding/binary"
	"fmt"
	"strings"

	"cmd/compile/internal/rust/backend"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
)

// This file is codegen's half of the instance cache (perf-design §3.5,
// C8): hits are imported into the module instead of being compiled;
// misses are compiled, exported and stored together with the base inputs
// their code generation read.
//
// An entry's Code is the item's own unit followed by the helper units it
// references that no mono item defines and that do not belong to the
// artifact: content-named read-only allocations (anon.*), extern-weak
// cells, TLS accessors and x86 stubs. The entry carries them so that a
// hit is self-contained; importing skips the ones already present.

// importCacheHits imports the units of the hit entries of parts, reporting
// which items are hits.
func (cx *crateCx) importCacheHits(entries []*middle.CachedItem) ([]bool, error) {
	if entries == nil {
		return nil, nil
	}
	hit := make([]bool, len(entries))
	for i, e := range entries {
		if e == nil || e.Code == nil {
			continue
		}
		if err := cx.importEntry(e.Code); err != nil {
			return nil, err
		}
		hit[i] = true
	}
	return hit, nil
}

// importEntry imports the units of an entry's Code (see encodeEntry).
func (cx *crateCx) importEntry(code []byte) error {
	n, k := binary.Uvarint(code)
	if k <= 0 {
		return fmt.Errorf("codegen: corrupt cache entry")
	}
	code = code[k:]
	for range n {
		nl, k := binary.Uvarint(code)
		if k <= 0 || uint64(len(code)-k) < nl {
			return fmt.Errorf("codegen: corrupt cache entry")
		}
		name := string(code[k : k+int(nl)])
		code = code[k+int(nl):]
		bl, k := binary.Uvarint(code)
		if k <= 0 || uint64(len(code)-k) < bl {
			return fmt.Errorf("codegen: corrupt cache entry")
		}
		blob := code[k : k+int(bl)]
		code = code[k+int(bl):]
		cx.defMu.Lock()
		dup := cx.defined[name]
		cx.defined[name] = true
		cx.defMu.Unlock()
		if dup {
			continue
		}
		if _, err := cx.m.ImportItem(blob); err != nil {
			return err
		}
	}
	return nil
}

// isImported reports whether name was defined by an imported unit (or a
// datum defined in this module); the TLS accessor and x86 stub emitters
// consult it so that an imported assembly unit is not emitted again.
func (cx *crateCx) isImported(name string) bool {
	cx.defMu.Lock()
	defer cx.defMu.Unlock()
	return cx.defined[name]
}

// storeCacheMisses exports the compiled miss items of parts with entries
// and stores them in the cache (which drops entries whose dependency set
// is incomplete). deps are the base inputs each item's code
// generation read (indexed like items); perArtifact names the units that
// belong to the artifact rather than to any item (entry wrapper,
// allocator shim).
func (cx *crateCx) storeCacheMisses(tcx *middle.Ctxt, cache middle.ItemCache, items []mir.MonoItem, entries []*middle.CachedItem,
	hit []bool, deps []middle.DepSet, done []bool, perArtifact map[string]bool) error {
	units, err := cx.m.Units()
	if err != nil {
		return err
	}
	byName := make(map[string]*backend.Unit, len(units))
	for _, u := range units {
		byName[u.Name] = u
	}
	itemSyms := make(map[string]bool, len(items))
	names := make([]string, len(items))
	for i, it := range items {
		names[i] = cx.itemUnitName(tcx, it)
		itemSyms[names[i]] = true
	}
	for i, e := range entries {
		if e == nil || hit[i] || !done[i] || items[i].Kind == mir.MonoGlobalAsm {
			continue
		}
		u := byName[names[i]]
		if u == nil {
			continue
		}
		e.Code = encodeEntry(u, byName, itemSyms, perArtifact)
		e.Deps = deps[i]
		cache.Store(tcx, items[i], e)
	}
	return nil
}

// itemUnitName returns the name of the unit defining item.
func (cx *crateCx) itemUnitName(tcx *middle.Ctxt, it mir.MonoItem) string {
	if it.Kind == mir.MonoStatic && tcx.IsThreadLocalStatic(it.Def) {
		return tlsSymbolName(tcx, it.Def)
	}
	return tcx.MonoItemSymbolName(it)
}

// encodeEntry encodes u and the helper units it references, transitively
// (see the file comment): a count, then (name, unit) pairs.
func encodeEntry(u *backend.Unit, byName map[string]*backend.Unit, itemSyms, perArtifact map[string]bool) []byte {
	list := []*backend.Unit{u}
	seen := map[string]bool{u.Name: true}
	var visit func(x *backend.Unit)
	visit = func(x *backend.Unit) {
		refs := func(rs []backend.Reloc) {
			for _, r := range rs {
				if seen[r.Target] || itemSyms[r.Target] || perArtifact[r.Target] {
					continue
				}
				seen[r.Target] = true
				if h := byName[r.Target]; h != nil && isHelperUnit(r.Target) {
					list = append(list, h)
				}
			}
		}
		refs(x.Relocs)
		for i := range x.Locals {
			refs(x.Locals[i].Relocs)
		}
	}
	for i := 0; i < len(list); i++ {
		visit(list[i])
	}
	b := binary.AppendUvarint(nil, uint64(len(list)))
	for _, h := range list {
		b = binary.AppendUvarint(b, uint64(len(h.Name)))
		b = append(b, h.Name...)
		blob := backend.EncodeUnit(nil, h)
		b = binary.AppendUvarint(b, uint64(len(blob)))
		b = append(b, blob...)
	}
	return b
}

// isHelperUnit reports whether a unit not defined by a mono item is one
// of codegen's content- or name-identified helpers, which entries carry.
func isHelperUnit(name string) bool {
	return strings.HasPrefix(name, "anon.") || strings.HasPrefix(name, "_rust_extern_with_linkage_") ||
		strings.HasSuffix(name, ".tls_addr") || strings.HasPrefix(name, "__gorustc_x86_")
}
