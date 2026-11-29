package expand

import (
	"runtime"
	"sync"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/syntax"
)

// This file parses the files of out-of-line modules ahead of expansion,
// in parallel. Expansion itself is sequential per crate, so a large
// crate's `mod foo;` files would otherwise be lexed and parsed one by one
// on the critical path. The module items whose file does not depend on
// expansion (written in source, not inside a function body or macro
// output, no `#[cfg_attr]`, `#[cfg]` true) are found by walking each
// parsed file, and their files are parsed by background goroutines; when
// expansion reaches the `mod` item, parseExternalMod takes the parse from
// here. Anything not prefetched (macro-generated modules, `#[cfg_attr]`
// paths, files reached twice) is parsed inline as before, so expansion
// results do not depend on what was prefetched. Prefetching only reads
// files and registers them in the source map: Pos ranges of a crate's
// module files depend on scheduling, as they already do across crates
// parsed in parallel; nothing orders by Pos.

// modPrefetcher holds the module files being parsed ahead of expansion,
// by local name.
type modPrefetcher struct {
	cx      *ExtCtxt
	sem     chan struct{}
	wg      sync.WaitGroup
	mu      sync.Mutex
	entries map[string]*prefetchEntry
	hits    int // under mu; for tests
}

// prefetchEntry is one prefetched file; done is closed when the parse
// finished. A file is handed out at most once.
type prefetchEntry struct {
	done   chan struct{}
	taken  bool
	f      *base.SourceFile
	attrs  []*syntax.Attribute
	items  []*syntax.Item
	spans  syntax.ModSpans
	failed bool
}

// startPrefetch begins prefetching the module files of the crate root's
// items; it scans them before returning, so expansion may then mutate
// them. dir is the root's directory (local name).
func (cx *ExtCtxt) startPrefetch(items []*syntax.Item, dir string) {
	n := runtime.GOMAXPROCS(0)
	pf := &modPrefetcher{cx: cx, sem: make(chan struct{}, n), entries: make(map[string]*prefetchEntry)}
	cx.prefetch = pf
	pf.scan(items, dir, DirOwnership{Kind: DirOwned})
}

// wait blocks until every prefetch goroutine has finished.
func (pf *modPrefetcher) wait() {
	if pf != nil {
		pf.wg.Wait()
	}
}

// scan looks for out-of-line module items among items, which lie in
// directory dir with ownership own, and prefetches their files.
func (pf *modPrefetcher) scan(items []*syntax.Item, dir string, own DirOwnership) {
	cx := pf.cx
	for _, it := range items {
		m, ok := it.Kind.(*syntax.ItemMod)
		if !ok || !pf.staticallyConfigured(it.Attrs) {
			continue
		}
		if m.Loaded {
			if !m.Inline {
				continue
			}
			sub, subOwn, err := cx.modDirPath(m.Ident, it.Span, it.Attrs, &ModuleData{DirPath: dir}, own, true)
			if err != nil {
				continue
			}
			pf.scan(m.Items, sub, subOwn)
			continue
		}
		mp, err := cx.modFilePath(m.Ident, it.Span, it.Attrs, dir, own)
		if err != nil {
			continue
		}
		pf.fetch(mp)
	}
}

// staticallyConfigured reports whether the configuration of a module item
// with attributes attrs is known before expansion and enabled: no
// `#[cfg_attr]` (which may add `#[path]` or `#[cfg]`) and every `#[cfg]`
// holds.
func (pf *modPrefetcher) staticallyConfigured(attrs []*syntax.Attribute) bool {
	for _, a := range attrs {
		if isCfgAttr(a) {
			return false
		}
		if isCfg(a) {
			ok, _, err := pf.cx.strip.cfgTrue(a)
			if err != nil || !ok {
				return false
			}
		}
	}
	return true
}

// fetch parses the module file mp in the background, once per local name,
// then scans its items.
func (pf *modPrefetcher) fetch(mp modulePathSuccess) {
	pf.mu.Lock()
	if _, dup := pf.entries[mp.filePath]; dup {
		pf.mu.Unlock()
		return
	}
	e := &prefetchEntry{done: make(chan struct{})}
	pf.entries[mp.filePath] = e
	pf.mu.Unlock()
	pf.wg.Add(1)
	go func() {
		defer pf.wg.Done()
		pf.sem <- struct{}{}
		ok := pf.parse(mp.filePath, e)
		<-pf.sem
		// The items are scanned before they are handed to expansion,
		// which mutates them.
		if ok {
			pf.scan(e.items, parentPath(mp.filePath), mp.dirOwnership)
		}
		close(e.done)
	}()
}

// parse reads, registers and parses one module file into e. Any failure
// (unreadable file, syntax error, internal error) leaves the file to the
// inline path, which reports it as before.
func (pf *modPrefetcher) parse(local string, e *prefetchEntry) (ok bool) {
	defer func() {
		if r := recover(); r != nil {
			ok = false
		}
		e.failed = !ok
	}()
	cx := pf.cx
	f, err := cx.Sess.SourceMap.LoadNamedFile(cx.displayName(local), cx.ioPath(local), cx.krate.Num, cx.krate.Edition)
	if err != nil {
		return false
	}
	ts, err := syntax.LexFile(f)
	if err != nil {
		return false
	}
	p := syntax.NewParser(cx.Sess, ts)
	p.SetSkeleton(cx.lazyBodies)
	attrs, items, spans, err := p.ParseModBody()
	if err != nil {
		return false
	}
	e.f, e.attrs, e.items, e.spans = f, attrs, items, spans
	return true
}

// take returns the prefetched parse of module file local, waiting for it
// if it is still running; ok is false when the file was not prefetched,
// failed, or was already taken.
func (pf *modPrefetcher) take(local string) (e *prefetchEntry, ok bool) {
	if pf == nil {
		return nil, false
	}
	pf.mu.Lock()
	e, found := pf.entries[local]
	if found && e.taken {
		found = false
	}
	if found {
		e.taken = true
	}
	pf.mu.Unlock()
	if !found {
		return nil, false
	}
	<-e.done
	if e.failed {
		return nil, false
	}
	pf.mu.Lock()
	pf.hits++
	pf.mu.Unlock()
	return e, true
}
