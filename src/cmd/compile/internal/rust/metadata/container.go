package metadata

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"os"
	"strconv"

	"cmd/internal/bio"
)

// Magic starts every metadata file. It is not a valid rustc rmeta magic,
// so the real rustc rejects the file as "not a Rust library" instead of
// misreading it.
// le is the byte order of every fixed-width field.
var le = binary.LittleEndian

const Magic = "\x7fGORUSTC-META\x00"

// FormatVersion is the version of the container and table layout. Bump it
// on every change to the byte format of any section.
const FormatVersion = 8

// sectionID names a section of the file.
type sectionID uint32

const (
	secHeader sectionID = iota
	secDeps
	secStr
	secDefs
	secLang
	secDiag
	secModChild
	secModItems
	secSources
	secHygiene
	secAttrs
	secMacros
	secExpn
	secOwners
	secOwnerBlobs
	secAssocHeaders
	secImplHeaders
	secTraitImplsByTrait
	secCrateTraitImpls
	secInherentImpls
	secRoots
	secNativeLibs
	secCodegenAttrItems
	secLinkForeignMods
	// secDefPathIndex: n × {defPathHash u64, DefIndex u32} sorted, for
	// def-path-hash lookups without building a map.
	secDefPathIndex
	// secVariances is reserved for the variances of the crate's
	// definitions (borrow checking); empty until regions exist.
	secVariances
	numSections

	// firstOpaque is the first id of the opaque sections other packages
	// register (sections.go); maxSections bounds every id.
	firstOpaque sectionID = 64
	maxSections sectionID = 128
)

var sectionNames = [numSections]string{
	secHeader: "HEADER", secDeps: "DEPS", secStr: "STR", secDefs: "DEFS", secLang: "LANG",
	secDiag: "DIAG", secModChild: "MODCHILD", secModItems: "MODITEMS", secSources: "SOURCES",
	secHygiene: "HYGIENE", secAttrs: "ATTRS", secMacros: "MACROS", secExpn: "EXPN", secOwners: "OWNERS",
	secOwnerBlobs: "OWNERBLOBS", secAssocHeaders: "ASSOCHDRS", secImplHeaders: "IMPLHDRS",
	secTraitImplsByTrait: "TRAITIMPLS", secCrateTraitImpls: "CRATETRAITIMPLS", secInherentImpls: "INHERENT",
	secRoots: "ROOTS", secNativeLibs: "NATIVELIBS", secCodegenAttrItems: "CGATTRITEMS",
	secLinkForeignMods: "LINKMODS", secVariances: "VARIANCES", secDefPathIndex: "DPHINDEX",
}

func (s sectionID) String() string {
	if s < numSections {
		return sectionNames[s]
	}
	if n := opaqueName(SectionID(s)); n != "" {
		return n
	}
	return "section" + strconv.Itoa(int(s))
}

// Offsets of the fixed prefix.
const (
	offVersion   = 16
	offNumSect   = 20
	offSchema    = 24
	offBuildID   = 32
	offStableID  = 64
	prefixSize   = 72
	dirEntrySize = 24
)

// container is the parsed prefix and section directory of a metadata file.
type container struct {
	version  uint32
	schema   uint64
	buildID  [32]byte
	stableID uint64
	secs     [maxSections][]byte
}

// parseContainer validates the prefix and directory of b (a bare rmeta)
// and slices out its sections. It reads O(sections) bytes.
func parseContainer(b []byte) (*container, error) {
	if len(b) < prefixSize || string(b[:len(Magic)]) != Magic {
		return nil, fmt.Errorf("not a gorustc metadata file")
	}
	le := binary.LittleEndian
	c := &container{
		version:  le.Uint32(b[offVersion:]),
		schema:   le.Uint64(b[offSchema:]),
		stableID: le.Uint64(b[offStableID:]),
	}
	copy(c.buildID[:], b[offBuildID:offStableID])
	if c.version != FormatVersion {
		return nil, fmt.Errorf("metadata format version %d, this gorustc reads version %d", c.version, FormatVersion)
	}
	n := le.Uint32(b[offNumSect:])
	if uint64(n) > uint64(maxSections) || prefixSize+uint64(n)*dirEntrySize > uint64(len(b)) {
		return nil, fmt.Errorf("corrupt metadata: bad section directory")
	}
	prev := -1
	for i := range int(n) {
		e := b[prefixSize+i*dirEntrySize:]
		id := le.Uint32(e)
		off, ln := le.Uint64(e[8:]), le.Uint64(e[16:])
		if int64(id) <= int64(prev) || id >= uint32(maxSections) || (id >= uint32(numSections) && id < uint32(firstOpaque)) {
			return nil, fmt.Errorf("corrupt metadata: bad section id %d", id)
		}
		if off > uint64(len(b)) || ln > uint64(len(b))-off {
			return nil, fmt.Errorf("corrupt metadata: section %v out of bounds", sectionID(id))
		}
		prev = int(id)
		c.secs[id] = b[off : off+ln : off+ln]
	}
	return c, nil
}

// buildFile assembles a metadata file from its sections: every built-in
// section, and the opaque sections that are present.
func buildFile(buildID [32]byte, stableID, schema uint64, secs *[maxSections][]byte) []byte {
	var ids []sectionID
	size := prefixSize
	for id, s := range secs {
		if sectionID(id) < numSections || s != nil {
			ids = append(ids, sectionID(id))
			size += dirEntrySize + len(s) + 7
		}
	}
	out := make([]byte, prefixSize+len(ids)*dirEntrySize, size)
	copy(out, Magic)
	le := binary.LittleEndian
	le.PutUint32(out[offVersion:], FormatVersion)
	le.PutUint32(out[offNumSect:], uint32(len(ids)))
	le.PutUint64(out[offSchema:], schema)
	copy(out[offBuildID:], buildID[:])
	le.PutUint64(out[offStableID:], stableID)
	for i, id := range ids {
		s := secs[id]
		for len(out)%8 != 0 {
			out = append(out, 0)
		}
		e := out[prefixSize+i*dirEntrySize:]
		le.PutUint32(e, uint32(id))
		le.PutUint64(e[8:], uint64(len(out)))
		le.PutUint64(e[16:], uint64(len(s)))
		out = append(out, s...)
	}
	return out
}

// ar archive layout of an rlib (rustc's: one member named lib.rmeta, GNU
// name terminator).
const (
	arMagic     = "!<arch>\n"
	arHdrSize   = 60
	rlibMember  = "lib.rmeta/"
	arMemberEnd = "`\n"
)

// Rlib wraps rmeta, a metadata file, into an rlib: an ar archive whose only
// member is `lib.rmeta`. Nothing ever links it; `ar t` lists the member.
func Rlib(rmeta []byte) []byte {
	out := make([]byte, 0, len(arMagic)+arHdrSize+len(rmeta)+1)
	out = append(out, arMagic...)
	out = fmt.Appendf(out, "%-16s%-12s%-6s%-6s%-8s%-10d%s", rlibMember, "0", "0", "0", "644", len(rmeta), arMemberEnd)
	out = append(out, rmeta...)
	if len(rmeta)%2 != 0 {
		out = append(out, '\n')
	}
	return out
}

// Member returns the metadata inside b, which is either a bare metadata
// file (returned unchanged) or an rlib written by [Rlib] (the bytes of its
// `lib.rmeta` member, a view of b).
//
// # Errors
//
// Fails if b is neither, or the archive is malformed.
func Member(b []byte) ([]byte, error) {
	if bytes.HasPrefix(b, []byte(Magic)) {
		return b, nil
	}
	if !bytes.HasPrefix(b, []byte(arMagic)) {
		return nil, fmt.Errorf("not a gorustc metadata file or rlib")
	}
	off := len(arMagic)
	for off+arHdrSize <= len(b) {
		h := b[off : off+arHdrSize]
		if string(h[58:60]) != arMemberEnd {
			return nil, fmt.Errorf("corrupt rlib: bad member header at offset %d", off)
		}
		size, err := strconv.ParseUint(string(bytes.TrimRight(h[48:58], " ")), 10, 63)
		if err != nil || size > uint64(len(b)-off-arHdrSize) {
			return nil, fmt.Errorf("corrupt rlib: bad member size at offset %d", off)
		}
		data := b[off+arHdrSize : off+arHdrSize+int(size)]
		if name := string(bytes.TrimRight(h[:16], " ")); name == rlibMember || name == "lib.rmeta" {
			return data, nil
		}
		off += arHdrSize + int(size) + int(size&1)
	}
	return nil, fmt.Errorf("rlib has no lib.rmeta member")
}

// Map maps the file at path read-only for the rest of the process (it is
// never unmapped, so string views into it stay valid). Small files, or all
// files once the process's mapping budget is exhausted, are read into
// memory instead.
//
// # Errors
//
// Returns the error of opening, stating or reading the file.
func Map(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if data := bio.NewReader(f).SliceRO(uint64(fi.Size())); data != nil {
		return data, nil
	}
	return os.ReadFile(path)
}
