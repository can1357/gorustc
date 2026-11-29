package driver

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"syscall"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/session"
)

// A manifest is what gorustc writes as a library crate's .rlib/.rmeta
// (design §4): everything needed to compile the crate later as part of a
// whole program, captured from the rustc invocation cargo made for it. It
// is read for every crate of the graph on every final compile, so it is a
// compact binary record: a magic string, a format version, then fields as
// uvarint-length-prefixed strings and uvarints, in a fixed order.
//
// Bump manifestVersion whenever the field list changes; older manifests
// are then rejected with a request to rebuild.
const (
	manifestMagic   = "GORUSTC-MANIFEST\x00"
	manifestVersion = 4
)

// Manifest is the decoded form of a library manifest, or of the sidecar
// written next to a delegated proc-macro .so.
type Manifest struct {
	Name     string
	RootFile string // absolute
	// RootFileName is the root as written on the command line.
	RootFileName string
	// TargetCfgStamp is targetCfgStamp of the target cfg set the crate
	// was compiled under (and its build script configured for).
	TargetCfgStamp uint64
	Edition        base.Edition
	Types          []session.CrateType
	// Cfgs are the crate's `--cfg` flags only; target and option cfgs are
	// recomputed when the graph is loaded so their definition lives in one
	// place.
	Cfgs        []session.Cfg
	Externs     []ManifestExtern
	SearchPaths []SearchPath // absolute directories
	NativeLibs  []session.NativeLib
	Env         []string // KEY=VALUE, the full environment of the invocation
	WorkDir     string
	StableID    uint64

	OptLevel        int
	OptSize         uint8 // session.Crate.OptSize
	DebugAssertions bool
	OverflowChecks  bool
	UBChecks        bool
	ContractChecks  bool
	Panic           session.PanicStrategy

	Remap      []session.RemapPrefix
	RemapScope string
}

// ManifestExtern is a `--extern` flag of the crate's invocation with its
// path made absolute.
type ManifestExtern struct {
	Name      string
	Path      string // empty: resolved through SearchPaths and the sysroot
	NoPrelude bool
	Private   bool
}

type encoder struct{ buf []byte }

func (e *encoder) uint(v uint64) { e.buf = binary.AppendUvarint(e.buf, v) }
func (e *encoder) bool(b bool) {
	if b {
		e.buf = append(e.buf, 1)
	} else {
		e.buf = append(e.buf, 0)
	}
}
func (e *encoder) str(s string) { e.uint(uint64(len(s))); e.buf = append(e.buf, s...) }

// Encode serialises m.
func (m *Manifest) Encode() []byte {
	e := &encoder{buf: make([]byte, 0, 4096)}
	e.buf = append(e.buf, manifestMagic...)
	e.uint(manifestVersion)
	e.str(m.Name)
	e.str(m.RootFile)
	e.str(m.RootFileName)
	e.uint(m.TargetCfgStamp)
	e.uint(uint64(m.Edition))
	e.uint(uint64(len(m.Types)))
	for _, t := range m.Types {
		e.uint(uint64(t))
	}
	e.uint(uint64(len(m.Cfgs)))
	for _, c := range m.Cfgs {
		e.str(c.Name)
		e.bool(c.HasValue)
		e.str(c.Value)
	}
	e.uint(uint64(len(m.Externs)))
	for _, x := range m.Externs {
		e.str(x.Name)
		e.str(x.Path)
		e.bool(x.NoPrelude)
		e.bool(x.Private)
	}
	e.uint(uint64(len(m.SearchPaths)))
	for _, s := range m.SearchPaths {
		e.uint(uint64(s.Kind))
		e.str(s.Dir)
	}
	e.uint(uint64(len(m.NativeLibs)))
	for _, l := range m.NativeLibs {
		e.str(l.Kind)
		e.str(l.Name)
		e.bool(l.Verbatim)
		e.bool(l.WholeArchive)
		e.bool(l.NoBundle)
		e.bool(l.NoAsNeeded)
		e.str(l.Path)
	}
	e.uint(uint64(len(m.Env)))
	for _, kv := range m.Env {
		e.str(kv)
	}
	e.str(m.WorkDir)
	e.uint(m.StableID)
	e.uint(uint64(m.OptLevel))
	e.uint(uint64(m.OptSize))
	e.bool(m.DebugAssertions)
	e.bool(m.OverflowChecks)
	e.bool(m.UBChecks)
	e.uint(uint64(m.Panic))
	e.uint(uint64(len(m.Remap)))
	for _, r := range m.Remap {
		e.str(r.From)
		e.str(r.To)
	}
	e.str(m.RemapScope)
	e.bool(m.ContractChecks)
	return e.buf
}

type decoder struct {
	buf []byte
	err error
}

var errTruncated = errors.New("truncated manifest")

func (d *decoder) uint() uint64 {
	if d.err != nil {
		return 0
	}
	v, n := binary.Uvarint(d.buf)
	if n <= 0 {
		d.err = errTruncated
		return 0
	}
	d.buf = d.buf[n:]
	return v
}

func (d *decoder) count() int {
	n := d.uint()
	if n > uint64(len(d.buf)) {
		d.err = errTruncated
		return 0
	}
	return int(n)
}

func (d *decoder) bool() bool {
	if d.err != nil {
		return false
	}
	if len(d.buf) == 0 {
		d.err = errTruncated
		return false
	}
	b := d.buf[0]
	d.buf = d.buf[1:]
	return b != 0
}

func (d *decoder) str() string {
	n := d.count()
	if d.err != nil {
		return ""
	}
	s := string(d.buf[:n])
	d.buf = d.buf[n:]
	return s
}

// IsManifest reports whether data starts like a gorustc manifest.
func IsManifest(data []byte) bool { return bytes.HasPrefix(data, []byte(manifestMagic)) }

// DecodeManifest parses a manifest produced by [Manifest.Encode].
func DecodeManifest(data []byte) (*Manifest, error) {
	if !IsManifest(data) {
		return nil, errors.New("not a gorustc manifest")
	}
	d := &decoder{buf: data[len(manifestMagic):]}
	// Older versions are still decoded because cargo does not rebuild
	// crates when only gorustc changed: version 1 lacks RootFileName (the
	// absolute root stands in), versions 1-2 lack TargetCfgStamp (then
	// reported stale), versions 1-3 lack ContractChecks (off).
	v := d.uint()
	if v < 1 || v > manifestVersion {
		if d.err != nil {
			return nil, d.err
		}
		return nil, fmt.Errorf("manifest format version %d, this gorustc reads version %d; rebuild the crate", v, manifestVersion)
	}
	m := &Manifest{}
	m.Name = d.str()
	m.RootFile = d.str()
	if v >= 2 {
		m.RootFileName = d.str()
	} else {
		m.RootFileName = m.RootFile
	}
	if v >= 3 {
		m.TargetCfgStamp = d.uint()
	} else {
		// Older manifests predate the current configuration epoch (see
		// targetCfgStamp) and never match.
		m.TargetCfgStamp = 0
	}
	m.Edition = base.Edition(d.uint())
	m.Types = make([]session.CrateType, d.count())
	for i := range m.Types {
		m.Types[i] = session.CrateType(d.uint())
	}
	m.Cfgs = make([]session.Cfg, d.count())
	for i := range m.Cfgs {
		m.Cfgs[i] = session.Cfg{Name: d.str(), HasValue: d.bool()}
		m.Cfgs[i].Value = d.str()
	}
	m.Externs = make([]ManifestExtern, d.count())
	for i := range m.Externs {
		m.Externs[i] = ManifestExtern{Name: d.str(), Path: d.str(), NoPrelude: d.bool(), Private: d.bool()}
	}
	m.SearchPaths = make([]SearchPath, d.count())
	for i := range m.SearchPaths {
		m.SearchPaths[i] = SearchPath{Kind: PathKind(d.uint()), Dir: d.str()}
	}
	m.NativeLibs = make([]session.NativeLib, d.count())
	for i := range m.NativeLibs {
		m.NativeLibs[i] = session.NativeLib{Kind: d.str(), Name: d.str(), Verbatim: d.bool(),
			WholeArchive: d.bool(), NoBundle: d.bool(), NoAsNeeded: d.bool(), Path: d.str()}
	}
	m.Env = make([]string, d.count())
	for i := range m.Env {
		m.Env[i] = d.str()
	}
	m.WorkDir = d.str()
	m.StableID = d.uint()
	m.OptLevel = int(d.uint())
	m.OptSize = uint8(d.uint())
	m.DebugAssertions = d.bool()
	m.OverflowChecks = d.bool()
	m.UBChecks = d.bool()
	m.Panic = session.PanicStrategy(d.uint())
	m.Remap = make([]session.RemapPrefix, d.count())
	for i := range m.Remap {
		m.Remap[i] = session.RemapPrefix{From: d.str(), To: d.str()}
	}
	m.RemapScope = d.str()
	if v >= 4 {
		m.ContractChecks = d.bool()
	}
	if d.err != nil {
		return nil, d.err
	}
	if len(d.buf) != 0 {
		return nil, errors.New("trailing bytes after manifest")
	}
	if m.Edition > base.Edition2024 || m.Panic > session.PanicUnwind {
		return nil, errors.New("corrupt manifest")
	}
	return m, nil
}

// ReadManifest reads and decodes the manifest at path.
func ReadManifest(path string) (*Manifest, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	m, err := DecodeManifest(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %v", path, err)
	}
	return m, nil
}

// umask returns the process umask, applied to files written through
// temporary files (os.CreateTemp creates them 0600). It is read on first
// use (reading it means setting it, so it is not done at start-up).
var umask = sync.OnceValue(func() os.FileMode {
	m := syscall.Umask(0)
	syscall.Umask(m)
	return os.FileMode(m)
})

// writeFileAtomic writes data to path through a temporary file in the same
// directory and a rename, so that a concurrent reader (cargo starting a
// dependent compile, another gorustc loading the graph) never sees a
// partial file.
func writeFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, ".gorustc-tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	if err := f.Chmod(0o666 &^ umask()); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}
