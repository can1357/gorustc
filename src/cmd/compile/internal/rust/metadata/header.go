package metadata

import (
	"encoding/binary"
	"fmt"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/codec"
	"cmd/compile/internal/rust/session"
)

// Header is the crate-level part of a metadata file: everything the driver
// needs to place the crate in a session graph (identity, configuration,
// link directives, dependencies) without reading any table.
type Header struct {
	// FormatVersion and SchemaHash identify the byte format; BuildID the
	// compiler that wrote the file. A mismatch with the running compiler
	// means the crate must be rebuilt.
	FormatVersion uint32
	SchemaHash    uint64
	BuildID       [32]byte
	// StableCrateID identifies the crate across sessions
	// (session.Crate.StableID).
	StableCrateID uint64
	Name          string
	// RootFileName is the crate root as written on the command line.
	RootFileName string
	Edition      base.Edition
	Types        []session.CrateType
	// CfgStamp is the target cfg stamp the crate was compiled under
	// (session.Crate.TargetCfgStamp).
	CfgStamp        uint64
	IsSysroot       bool
	OptLevel        int
	OptSize         uint8
	DebugAssertions bool
	OverflowChecks  bool
	UbChecks        bool
	ContractChecks  bool
	// Checked records that the crate was borrow-checked (always false
	// until borrow checking exists).
	Checked bool
	// ProcMacroDylib is the host shared object of a proc-macro crate.
	ProcMacroDylib   string
	VirtualSourceDir string
	NativeLibs       []session.NativeLib
	LinkSearch       []string
	Remap            []session.RemapPrefix
	RemapScope       string
	// Features are the crate's enabled `#![feature]`s in source order.
	Features []string
	// Deps are the crates the crate's metadata may refer to (the crates it
	// loaded, transitively), in DefRef dep order: dep i is Deps[i-1].
	Deps []Dep
	// Loads are the crates the crate loaded itself (rustc's crate loader:
	// `extern crate`, extern prelude, injected runtimes), in load order.
	Loads []LoadedDep
	// DefTableFingerprint is middle's DefTableFingerprint of the crate
	// (the span-free definition table input of dependency records).
	DefTableFingerprint [2]uint64
	// InterfaceHash and ContentHash summarize the crate's metadata for
	// downstream cache keys (perf-design §2.2.3).
	InterfaceHash, ContentHash [32]byte
}

// Dep is one entry of a crate's dependency table.
type Dep struct {
	StableCrateID uint64
	Name          string
	// InterfaceHash is the dependency's interface hash at the time the
	// crate was compiled.
	InterfaceHash [32]byte
	// Direct marks crates the crate loaded itself (rustc
	// ExternCrate.is_direct) rather than through another dependency.
	Direct bool
}

// LoadedDep is one crate a crate loaded: Dep is its 1-based index in
// Header.Deps; Direct is false for injected crates.
type LoadedDep struct {
	Dep    int
	Direct bool
}

const depRecSize = 48

const depDirect = 1

// encodeHeader writes the HEADER section of h (Deps go to DEPS).
func encodeHeader(h *Header) []byte {
	var w codec.Writer
	w.String(h.Name)
	w.String(h.RootFileName)
	w.Byte(byte(h.Edition))
	w.Int(len(h.Types))
	for _, t := range h.Types {
		w.Byte(byte(t))
	}
	w.U64(h.CfgStamp)
	w.Bool(h.IsSysroot)
	w.Int(h.OptLevel)
	w.Byte(h.OptSize)
	w.Bool(h.DebugAssertions)
	w.Bool(h.OverflowChecks)
	w.Bool(h.UbChecks)
	w.Bool(h.ContractChecks)
	w.Bool(h.Checked)
	w.String(h.ProcMacroDylib)
	w.String(h.VirtualSourceDir)
	w.Int(len(h.NativeLibs))
	for _, l := range h.NativeLibs {
		w.String(l.Kind)
		w.String(l.Name)
		w.Bool(l.Verbatim)
		w.Bool(l.WholeArchive)
		w.Bool(l.NoBundle)
		w.Bool(l.NoAsNeeded)
		w.String(l.Path)
	}
	w.Int(len(h.LinkSearch))
	for _, s := range h.LinkSearch {
		w.String(s)
	}
	w.Int(len(h.Remap))
	for _, r := range h.Remap {
		w.String(r.From)
		w.String(r.To)
	}
	w.String(h.RemapScope)
	w.Int(len(h.Features))
	for _, f := range h.Features {
		w.String(f)
	}
	w.Int(len(h.Loads))
	for _, l := range h.Loads {
		w.Int(l.Dep)
		w.Bool(l.Direct)
	}
	w.U64(h.DefTableFingerprint[0])
	w.U64(h.DefTableFingerprint[1])
	w.Raw(h.InterfaceHash[:])
	w.Raw(h.ContentHash[:])
	return w.Bytes()
}

// encodeDeps writes the DEPS section.
func encodeDeps(deps []Dep, str *strtab) []byte {
	out := make([]byte, 0, len(deps)*depRecSize)
	for _, d := range deps {
		out = binary.LittleEndian.AppendUint64(out, d.StableCrateID)
		out = binary.LittleEndian.AppendUint32(out, str.ref(d.Name))
		var fl uint32
		if d.Direct {
			fl |= depDirect
		}
		out = binary.LittleEndian.AppendUint32(out, fl)
		out = append(out, d.InterfaceHash[:]...)
	}
	return out
}

// decodeHeader decodes the header of a parsed container.
func decodeHeader(c *container) (h *Header, err error) {
	defer func() {
		if e := recover(); e != nil {
			ce, ok := e.(*codec.Error)
			if !ok {
				panic(e)
			}
			h, err = nil, fmt.Errorf("corrupt metadata header: %v", ce)
		}
	}()
	h = &Header{FormatVersion: c.version, SchemaHash: c.schema, BuildID: c.buildID, StableCrateID: c.stableID}
	r := codec.NewReader(c.secs[secHeader])
	h.Name = r.String()
	h.RootFileName = r.String()
	h.Edition = base.Edition(r.Byte())
	h.Types = make([]session.CrateType, r.Int())
	for i := range h.Types {
		h.Types[i] = session.CrateType(r.Byte())
	}
	h.CfgStamp = r.U64()
	h.IsSysroot = r.Bool()
	h.OptLevel = r.Int()
	h.OptSize = r.Byte()
	h.DebugAssertions = r.Bool()
	h.OverflowChecks = r.Bool()
	h.UbChecks = r.Bool()
	h.ContractChecks = r.Bool()
	h.Checked = r.Bool()
	h.ProcMacroDylib = r.String()
	h.VirtualSourceDir = r.String()
	if n := r.Int(); n > 0 {
		h.NativeLibs = make([]session.NativeLib, n)
		for i := range h.NativeLibs {
			l := &h.NativeLibs[i]
			l.Kind = r.String()
			l.Name = r.String()
			l.Verbatim = r.Bool()
			l.WholeArchive = r.Bool()
			l.NoBundle = r.Bool()
			l.NoAsNeeded = r.Bool()
			l.Path = r.String()
		}
	}
	h.LinkSearch = readStrings(r)
	if n := r.Int(); n > 0 {
		h.Remap = make([]session.RemapPrefix, n)
		for i := range h.Remap {
			h.Remap[i] = session.RemapPrefix{From: r.String(), To: r.String()}
		}
	}
	h.RemapScope = r.String()
	h.Features = readStrings(r)
	if n := r.Int(); n > 0 {
		h.Loads = make([]LoadedDep, n)
		for i := range h.Loads {
			h.Loads[i] = LoadedDep{Dep: r.Int(), Direct: r.Bool()}
		}
	}
	h.DefTableFingerprint = [2]uint64{r.U64(), r.U64()}
	copy(h.InterfaceHash[:], r.Raw(32))
	copy(h.ContentHash[:], r.Raw(32))
	if !r.Done() {
		return nil, fmt.Errorf("corrupt metadata header: %d trailing bytes", len(c.secs[secHeader])-r.Pos())
	}

	deps, str := c.secs[secDeps], c.secs[secStr]
	for _, l := range h.Loads {
		if l.Dep < 1 || l.Dep > len(deps)/depRecSize {
			return nil, fmt.Errorf("corrupt metadata header: load of dependency %d", l.Dep)
		}
	}
	if len(deps)%depRecSize != 0 {
		return nil, fmt.Errorf("corrupt metadata: DEPS size %d", len(deps))
	}
	if n := len(deps) / depRecSize; n > 0 {
		h.Deps = make([]Dep, n)
		for i := range h.Deps {
			rec := deps[i*depRecSize:]
			name, ok := strAt(str, binary.LittleEndian.Uint32(rec[8:]))
			if !ok {
				return nil, fmt.Errorf("corrupt metadata: bad name of dependency %d", i+1)
			}
			d := &h.Deps[i]
			d.StableCrateID = binary.LittleEndian.Uint64(rec)
			d.Name = name
			d.Direct = binary.LittleEndian.Uint32(rec[12:])&depDirect != 0
			copy(d.InterfaceHash[:], rec[16:48])
		}
	}
	return h, nil
}

func readStrings(r *codec.Reader) []string {
	n := r.Int()
	if n == 0 {
		return nil
	}
	out := make([]string, n)
	for i := range out {
		out[i] = r.String()
	}
	return out
}

// ReadHeader decodes only the header of a metadata file or rlib: no table
// is touched. The driver builds the session graph from headers.
//
// # Errors
//
// Fails if b is not gorustc metadata, was written in another format
// version, or its header is corrupt.
func ReadHeader(b []byte) (*Header, error) {
	m, err := Member(b)
	if err != nil {
		return nil, err
	}
	c, err := parseContainer(m)
	if err != nil {
		return nil, err
	}
	return decodeHeader(c)
}
