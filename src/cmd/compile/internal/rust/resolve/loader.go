package resolve

import (
	"sync"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/session"
)

// CrateLoader installs crate c from somewhere other than its sources
// (metadata): it reports whether it did. When it returns true the crate's
// definitions and its middle.CrateStore are installed and every query
// about the crate is served by extern providers; the eager phase does not
// parse or expand it.
type CrateLoader func(tcx *middle.Ctxt, c *session.Crate) (bool, error)

var crateLoaders sync.Map // *session.Session -> CrateLoader

// SetCrateLoader registers the crate loader of the compilation of sess;
// RunEager consults it for every crate but the root before compiling one.
func SetCrateLoader(sess *session.Session, f CrateLoader) { crateLoaders.Store(sess, f) }

// loadFromLoader installs crate c through the session's loader; it reports
// whether the crate was loaded that way.
func (p *Program) loadFromLoader(tcx *middle.Ctxt, c *session.Crate) (bool, error) {
	v, ok := crateLoaders.Load(p.sess)
	if !ok || c.Num == p.root {
		return false, nil
	}
	loaded, err := v.(CrateLoader)(tcx, c)
	if err != nil || !loaded {
		return false, err
	}
	store := tcx.CrateStore(c.Num)
	if store == nil {
		base.Bugf("resolve: crate loader installed crate %s without a crate store", c.Name)
	}
	h := &crateHeader{name: c.Name, direct: map[base.CrateNum]bool{}}
	for _, x := range store.Loads() {
		h.refs = append(h.refs, x.Crate)
		if x.Direct {
			h.direct[x.Crate] = true
		}
	}
	for _, a := range tcx.Attrs(middle.CrateRoot(c.Num)) {
		switch {
		case a.HasName("needs_panic_runtime"):
			h.needsPanicRuntime = true
		case a.HasName("panic_runtime"):
			h.panicRuntime = true
		}
	}
	// The crates it loaded are part of the program too.
	for _, d := range h.refs {
		if err := p.ensure(d); err != nil {
			return true, err
		}
	}
	p.headers[c.Num].Store(h)
	return true, nil
}

// Loads implements middle.CrateLoader: the crates the crate loaded, in
// load order.
func (s *frozenStore) Loads() []middle.CrateLoad {
	out := make([]middle.CrateLoad, len(s.r.refs))
	for i, c := range s.r.refs {
		out[i] = middle.CrateLoad{Crate: c, Direct: s.r.direct[c]}
	}
	return out
}

// Release forgets the resolution state of the compilation of sess (its
// resolvers, ASTs and crate loader), so that a dropped session's memory
// can be collected. Queries of that compilation must not run afterwards.
func Release(sess *session.Session) {
	programs.Delete(sess)
	crateLoaders.Delete(sess)
}
