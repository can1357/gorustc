package metadata

import (
	"encoding/binary"
	"fmt"
	"sync"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/codec"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/session"
	"cmd/compile/internal/rust/syntax"
)

var _ middle.CrateStore = (*Crate)(nil)

// Crate is a loaded metadata file: the decoder of one upstream crate. Its
// tables are read in place or decoded on first use; it is safe for
// concurrent use.
type Crate struct {
	num  base.CrateNum
	sess *session.Session
	// tcx is a handle forked at load time, used only for crate-store
	// lookups (never for queries).
	tcx *middle.Ctxt
	container

	headerOnce sync.Once
	header     *Header
	headerErr  error

	loadsOnce sync.Once
	loads     []middle.CrateLoad

	depsOnce sync.Once
	deps     []base.CrateNum // session crate of DEPS[i]
	direct   []base.CrateNum

	spansOnce sync.Once
	spanDec   *base.SpanDecoder

	children sync.Map // base.DefIndex -> []middle.ModChild
	macros   sync.Map // base.DefIndex -> *middle.MacroDefData
	attrIds  syntax.AttrIdGenerator
}

// CorruptError is the panic value of a lazy table access that met
// malformed metadata (the eager checks of [Load] passed, but a table's
// contents are inconsistent). [Crate.Verify] returns it as an error.
type CorruptError struct {
	Crate string
	Msg   string
}

func (e *CorruptError) Error() string {
	return fmt.Sprintf("corrupt metadata of crate `%s` (rebuild it: cargo clean -p %s): %s", e.Crate, e.Crate, e.Msg)
}

func (cr *Crate) name() string { return cr.sess.Graph.Crates[cr.num].Name }

func (cr *Crate) corrupt(format string, args ...any) {
	panic(&CorruptError{Crate: cr.name(), Msg: fmt.Sprintf(format, args...)})
}

// recoverCorrupt turns a codec decoding failure into a CorruptError naming
// the crate. Deferred by the exported accessors.
func (cr *Crate) recoverCorrupt() {
	if e := recover(); e != nil {
		if ce, ok := e.(*codec.Error); ok {
			panic(&CorruptError{Crate: cr.name(), Msg: ce.Error()})
		}
		panic(e)
	}
}

// Load maps data (a metadata file or an rlib, see [Member]) as the metadata
// of session crate c and installs it as c's closed definition table in tcx.
// It also registers the crate as c's middle.CrateStore. It validates the
// container and the sizes of the fixed tables and allocates O(1); everything else is decoded on first use. data must stay
// valid and unmodified for the rest of the session.
//
// # Errors
//
// Fails if data is not gorustc metadata, was written in another format
// version or by another compiler build, belongs to a different crate
// (stable crate id), or its fixed tables are malformed.
func Load(tcx *middle.Ctxt, c base.CrateNum, data []byte) (*Crate, error) {
	krate := tcx.Crate(c)
	m, err := Member(data)
	if err != nil {
		return nil, fmt.Errorf("crate `%s`: %w", krate.Name, err)
	}
	ct, err := parseContainer(m)
	if err != nil {
		return nil, fmt.Errorf("crate `%s`: %w", krate.Name, err)
	}
	if ct.stableID != krate.StableID {
		return nil, fmt.Errorf("crate `%s`: metadata has stable crate id %016x, expected %016x", krate.Name, ct.stableID, krate.StableID)
	}
	if ct.buildID != tcx.Sess().BuildID {
		return nil, fmt.Errorf("crate `%s` was compiled by a different gorustc (rebuild it: cargo clean -p %s)", krate.Name, krate.Name)
	}
	if err := ct.checkFixed(); err != nil {
		return nil, fmt.Errorf("crate `%s`: corrupt metadata: %w", krate.Name, err)
	}
	cr := &Crate{num: c, sess: tcx.Sess(), tcx: tcx.Fork(), container: *ct}
	tcx.SetExternDefs(c, cr)
	tcx.SetCrateStore(c, cr)
	return cr, nil
}

// checkFixed validates the sizes of the fixed-size tables and the
// directories of the indexed ones, so that in-place reads stay in bounds.
func (ct *container) checkFixed() error {
	fixed := []struct {
		id   sectionID
		size int
	}{{secDefs, defRecSize}, {secDeps, depRecSize}, {secLang, namedRecSize}, {secDiag, namedRecSize}}
	for _, f := range fixed {
		if len(ct.secs[f.id])%f.size != 0 {
			return fmt.Errorf("%v size %d is not a multiple of %d", f.id, len(ct.secs[f.id]), f.size)
		}
	}
	if len(ct.secs[secDefs]) == 0 {
		return fmt.Errorf("no definitions")
	}
	if b := ct.secs[secModChild]; len(b) < 4 || 4+uint64(binary.LittleEndian.Uint32(b))*modChildDirRec > uint64(len(b)) {
		return fmt.Errorf("MODCHILD directory out of bounds")
	}
	for _, id := range []sectionID{secAttrs, secExpn, secAssocHeaders} {
		if err := checkSparse(ct.secs[id]); err != nil {
			return fmt.Errorf("%v: %w", id, err)
		}
	}
	if b := ct.secs[secMacros]; len(b) < 4 || 4+uint64(le.Uint32(b)) > uint64(len(b)) || checkSparse(b[4+le.Uint32(b):]) != nil {
		return fmt.Errorf("MACROS directory out of bounds")
	}
	if len(ct.secs[secDefPathIndex])%dphRecSize != 0 {
		return fmt.Errorf("DPHINDEX size %d", len(ct.secs[secDefPathIndex]))
	}
	if len(ct.secs[secOwners])%ownerRecSize != 0 {
		return fmt.Errorf("OWNERS size %d", len(ct.secs[secOwners]))
	}
	if b := ct.secs[secModItems]; len(b) < 8 || 8+uint64(binary.LittleEndian.Uint32(b[4:]))*modItemsDirRec > uint64(len(b)) {
		return fmt.Errorf("MODITEMS directory out of bounds")
	}
	return nil
}

// str returns the string at offset off of the STR section.
func (cr *Crate) str(off uint64) string {
	s, ok := strAt(cr.secs[secStr], uint32(off))
	if !ok || off > uint64(^uint32(0)) {
		cr.corrupt("bad string reference %d", off)
	}
	return s
}

// Num returns the session crate number the crate was loaded as.
func (cr *Crate) Num() base.CrateNum { return cr.num }

// Header returns the decoded header.
func (cr *Crate) Header() *Header {
	cr.headerOnce.Do(func() { cr.header, cr.headerErr = decodeHeader(&cr.container) })
	if cr.headerErr != nil {
		cr.corrupt("%v", cr.headerErr)
	}
	return cr.header
}

// Features returns the crate's enabled features (crate_features).
func (cr *Crate) Features() *middle.Features { return middle.NewFeatures(cr.Header().Features) }

// resolveDeps maps the DEPS table to session crates by stable crate id.
func (cr *Crate) resolveDeps() {
	cr.depsOnce.Do(func() {
		b := cr.secs[secDeps]
		n := len(b) / depRecSize
		if n == 0 {
			return
		}
		want := make(map[uint64]int, n)
		for i := range n {
			want[binary.LittleEndian.Uint64(b[i*depRecSize:])] = i
		}
		deps := make([]base.CrateNum, n)
		found := 0
		for _, k := range cr.sess.Graph.Crates {
			if i, ok := want[k.StableID]; ok && k.Num != cr.num {
				deps[i] = k.Num
				delete(want, k.StableID)
				found++
			}
		}
		if found != n {
			for id, i := range want {
				name, _ := strAt(cr.secs[secStr], binary.LittleEndian.Uint32(b[i*depRecSize+8:]))
				base.Bugf("metadata: crate %s depends on crate %s (stable id %016x), which is not in the session", cr.name(), name, id)
			}
		}
		for i := range n {
			if binary.LittleEndian.Uint32(b[i*depRecSize+12:])&depDirect != 0 {
				cr.direct = append(cr.direct, deps[i])
			}
		}
		cr.deps = deps
	})
}

// depCrate returns the session crate of DefRef dep number dep.
func (cr *Crate) depCrate(dep uint64) base.CrateNum {
	if dep == 0 {
		return cr.num
	}
	cr.resolveDeps()
	if dep > uint64(len(cr.deps)) {
		cr.corrupt("dependency %d out of range", dep)
	}
	return cr.deps[dep-1]
}

// DepNum returns the DefRef dep number of session crate k (0 for the
// crate itself), and false if the crate's metadata cannot refer to k.
func (cr *Crate) DepNum(k base.CrateNum) (uint32, bool) {
	if k == cr.num {
		return 0, true
	}
	cr.resolveDeps()
	for i, d := range cr.deps {
		if d == k {
			return uint32(i + 1), true
		}
	}
	return 0, false
}

// Loads implements middle.CrateStore: the crates the crate loaded, in
// load order.
func (cr *Crate) Loads() []middle.CrateLoad {
	cr.loadsOnce.Do(func() {
		h := cr.Header()
		if len(h.Loads) == 0 {
			return
		}
		cr.loads = make([]middle.CrateLoad, len(h.Loads))
		for i, l := range h.Loads {
			cr.loads[i] = middle.CrateLoad{Crate: cr.depCrate(uint64(l.Dep)), Direct: l.Direct}
		}
	})
	return cr.loads
}

// DirectDeps returns the crates the crate loaded directly.
func (cr *Crate) DirectDeps() []base.CrateNum {
	cr.resolveDeps()
	return cr.direct
}

// readDefRef decodes a DefRef written by encoder.writeDefRef.
func (cr *Crate) readDefRef(r *codec.Reader) base.DefId {
	k := cr.depCrate(r.Uvarint())
	i := r.Uvarint()
	if i >= uint64(base.InvalidDefIndex) {
		cr.corrupt("definition index %d out of range", i)
	}
	return base.DefId{Krate: k, Index: base.DefIndex(i)}
}

// ReadDefRef decodes a definition reference from a stream of the crate's
// metadata (used by the span and hygiene decoders).
func (cr *Crate) ReadDefRef(r *codec.Reader) base.DefId { return cr.readDefRef(r) }

// Verify decodes every table of the crate and reports the first
// inconsistency. Loading never needs it; it backs tests and a paranoid
// mode.
func (cr *Crate) Verify() (err error) {
	defer func() {
		if e := recover(); e != nil {
			switch e := e.(type) {
			case *CorruptError:
				err = e
			case *codec.Error:
				err = &CorruptError{Crate: cr.name(), Msg: e.Error()}
			case *base.ICE:
				// The span and hygiene decoders report inconsistent
				// records as internal errors.
				err = &CorruptError{Crate: cr.name(), Msg: e.Msg}
			default:
				panic(e)
			}
		}
	}()
	if _, err := decodeHeader(&cr.container); err != nil {
		return &CorruptError{Crate: cr.name(), Msg: err.Error()}
	}
	checks := []func() error{
		cr.verifyDefs,
		func() error { return cr.verifyNamed(secLang) },
		func() error { return cr.verifyNamed(secDiag) },
		cr.verifyModItems,
		cr.verifyModChildren,
	}
	for _, check := range checks {
		if err := check(); err != nil {
			return &CorruptError{Crate: cr.name(), Msg: err.Error()}
		}
	}
	for i := range cr.NumDefs() {
		d := base.DefId{Krate: cr.num, Index: base.DefIndex(i)}
		cr.Def(d.Index)
		cr.Attrs(d)
		cr.ExpnThatDefined(d)
		cr.Macro(d)
		if cr.sparseAt(secAssocHeaders, d.Index) != nil {
			cr.AssocItemHeader(d)
		}
	}
	for _, o := range cr.OwnerDefs() {
		cr.Owner(o)
	}
	cr.ProcMacros()
	cr.ImplHeaders()
	cr.TraitImplsByTrait()
	cr.CrateTraitImpls()
	cr.InherentImpls()
	cr.CodegenRoots()
	cr.NativeLibs()
	cr.CodegenAttrItems()
	cr.LinkForeignMods()
	return nil
}
