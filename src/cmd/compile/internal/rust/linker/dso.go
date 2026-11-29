package linker

import (
	"debug/elf"
	"fmt"
	"path/filepath"
)

// dsoFile is a shared library input: its dynamic symbol table, versions
// and hash table, used to resolve undefined symbols by name.
type dsoFile struct {
	path     string
	data     []byte
	priority int
	soname   string
	asNeeded bool
	needed   bool // gets a DT_NEEDED entry

	dynsym  []byte
	dynstr  []byte
	versym  []byte   // 2 bytes per dynsym entry; nil: unversioned
	verdefs []string // by version index; "" for none
	gnuHash []byte
	sysHash []byte

	verneedIdx []uint16 // by version index: assigned .gnu.version_r index, 0 none
	undefs     []int32  // indexes of undefined global dynsym entries
}

// vaddrToOff converts a virtual address of the library to a file offset.
func vaddrToOff(data []byte, vaddr uint64) (uint64, bool) {
	phoff := le.Uint64(data[0x20:])
	phnum := int(le.Uint16(data[0x38:]))
	for i := range phnum {
		p := data[phoff+uint64(i)*56:]
		if le.Uint32(p) != uint32(elf.PT_LOAD) {
			continue
		}
		off, va, fsz := le.Uint64(p[8:]), le.Uint64(p[16:]), le.Uint64(p[32:])
		if vaddr >= va && vaddr < va+fsz {
			return vaddr - va + off, true
		}
	}
	return 0, false
}

// parseDSO parses a shared library through its section headers.
func parseDSO(path string, data []byte, priority int) (*dsoFile, error) {
	d := &dsoFile{path: path, data: data, priority: priority}
	if data[4] != 2 || data[5] != 1 || le.Uint16(data[18:]) != uint16(elf.EM_X86_64) {
		return nil, &UnsupportedError{Input: path, Feature: "shared library for another machine"}
	}
	shoff := le.Uint64(data[0x28:])
	shnum := int(le.Uint16(data[0x3c:]))
	if shoff == 0 || shoff+uint64(shnum)*64 > uint64(len(data)) {
		return nil, &UnsupportedError{Input: path, Feature: "shared library without section headers"}
	}
	shdr := func(i int) []byte { return data[shoff+uint64(i)*64:] }
	body := func(h []byte) []byte {
		off, size := le.Uint64(h[24:]), le.Uint64(h[32:])
		if off+size > uint64(len(data)) {
			return nil
		}
		return data[off : off+size]
	}
	var dynamic, verdef []byte
	var verdefStr []byte
	for i := 1; i < shnum; i++ {
		h := shdr(i)
		switch elf.SectionType(le.Uint32(h[4:])) {
		case elf.SHT_DYNSYM:
			d.dynsym = body(h)
			d.dynstr = body(shdr(int(le.Uint32(h[40:]))))
		case elf.SHT_GNU_VERSYM:
			d.versym = body(h)
		case elf.SHT_GNU_VERDEF:
			verdef = body(h)
			verdefStr = body(shdr(int(le.Uint32(h[40:]))))
		case elf.SHT_DYNAMIC:
			dynamic = body(h)
		case elf.SHT_GNU_HASH:
			d.gnuHash = body(h)
		case elf.SHT_HASH:
			d.sysHash = body(h)
		}
	}
	if d.dynsym == nil {
		return nil, fmt.Errorf("%s: shared library has no .dynsym", path)
	}
	for i := 0; i+16 <= len(dynamic); i += 16 {
		tag := elf.DynTag(le.Uint64(dynamic[i:]))
		if tag == elf.DT_NULL {
			break
		}
		if tag == elf.DT_SONAME {
			d.soname = cstring(d.dynstr, uint32(le.Uint64(dynamic[i+8:])))
		}
	}
	if d.soname == "" {
		d.soname = filepath.Base(path)
	}
	for off := 0; verdef != nil && off+20 <= len(verdef); {
		v := verdef[off:]
		ndx := int(le.Uint16(v[4:]))
		aux := le.Uint32(v[12:])
		name := ""
		if off+int(aux)+8 <= len(verdef) {
			name = cstring(verdefStr, le.Uint32(verdef[off+int(aux):]))
		}
		for len(d.verdefs) <= ndx {
			d.verdefs = append(d.verdefs, "")
		}
		d.verdefs[ndx] = name
		next := le.Uint32(v[16:])
		if next == 0 {
			break
		}
		off += int(next)
	}
	d.verneedIdx = make([]uint16, len(d.verdefs))
	if d.gnuHash == nil && d.sysHash == nil {
		return nil, &UnsupportedError{Input: path, Feature: "shared library without a hash table"}
	}
	n := len(d.dynsym) / 24
	for i := 1; i < n; i++ {
		raw := d.dynsym[i*24:]
		if le.Uint16(raw[6:]) == shnUndef && elf.ST_BIND(raw[4]) != elf.STB_LOCAL && le.Uint32(raw) != 0 {
			d.undefs = append(d.undefs, int32(i))
		}
	}
	return d, nil
}

func (d *dsoFile) symName(i int) []byte { return cbytes(d.dynstr, le.Uint32(d.dynsym[i*24:])) }

func (d *dsoFile) ver(i int) uint16 {
	if d.versym == nil {
		return 1
	}
	return le.Uint16(d.versym[i*2:])
}

// usable reports whether dynsym entry i is a definition an unversioned
// reference may bind to: defined, global or weak, and of the default
// (non-hidden) version.
func (d *dsoFile) usable(i int) bool {
	raw := d.dynsym[i*24:]
	if le.Uint16(raw[6:]) == shnUndef {
		return false
	}
	b := elf.ST_BIND(raw[4])
	if b != elf.STB_GLOBAL && b != elf.STB_WEAK && b != elf.SymBind(10) {
		return false
	}
	v := d.ver(i)
	return v&0x8000 == 0 && v != 0
}

func gnuHashOf(name string) uint32 {
	h := uint32(5381)
	for i := 0; i < len(name); i++ {
		h = h*33 + uint32(name[i])
	}
	return h
}

func sysvHashOf(name string) uint32 {
	var h uint32
	for i := 0; i < len(name); i++ {
		h = h<<4 + uint32(name[i])
		g := h & 0xf0000000
		if g != 0 {
			h ^= g >> 24
		}
		h &^= g
	}
	return h
}

// lookup returns the dynsym index of the default-version definition of
// name, or 0.
func (d *dsoFile) lookup(name string) int {
	if d.gnuHash != nil {
		return d.lookupGNU(name)
	}
	return d.lookupSysV(name)
}

// lookupVersioned returns the dynsym index of the definition of name with
// version ver (default or not), or 0: the binding of a `name@ver`
// reference.
func (d *dsoFile) lookupVersioned(name, ver string) int {
	if d.versym == nil {
		return 0
	}
	n := len(d.dynsym) / 24
	for i := 1; i < n; i++ {
		raw := d.dynsym[i*24:]
		if le.Uint16(raw[6:]) == shnUndef {
			continue
		}
		v := int(d.ver(i) & 0x7fff)
		if v < len(d.verdefs) && d.verdefs[v] == ver && string(d.symName(i)) == name {
			return i
		}
	}
	return 0
}

func (d *dsoFile) lookupGNU(name string) int {
	t := d.gnuHash
	if len(t) < 16 {
		return 0
	}
	nbuckets := le.Uint32(t)
	symoffset := le.Uint32(t[4:])
	bloomSize := le.Uint32(t[8:])
	shift := le.Uint32(t[12:])
	h := gnuHashOf(name)
	bloomOff := 16
	bucketsOff := bloomOff + int(bloomSize)*8
	chainOff := bucketsOff + int(nbuckets)*4
	if nbuckets == 0 || chainOff > len(t) {
		return 0
	}
	word := le.Uint64(t[bloomOff+int((h/64)%bloomSize)*8:])
	if mask := uint64(1)<<(h%64) | uint64(1)<<((h>>shift)%64); word&mask != mask {
		return 0
	}
	idx := le.Uint32(t[bucketsOff+int(h%nbuckets)*4:])
	if idx == 0 || idx < symoffset {
		return 0
	}
	for {
		ci := chainOff + int(idx-symoffset)*4
		if ci+4 > len(t) {
			return 0
		}
		ch := le.Uint32(t[ci:])
		if ch|1 == h|1 && string(d.symName(int(idx))) == name && d.usable(int(idx)) {
			return int(idx)
		}
		if ch&1 != 0 {
			return 0
		}
		idx++
	}
}

func (d *dsoFile) lookupSysV(name string) int {
	t := d.sysHash
	nbucket := le.Uint32(t)
	nchain := le.Uint32(t[4:])
	if nbucket == 0 {
		return 0
	}
	h := sysvHashOf(name)
	idx := le.Uint32(t[8+4*(h%nbucket):])
	for idx != 0 && idx < nchain {
		if string(d.symName(int(idx))) == name && d.usable(int(idx)) {
			return int(idx)
		}
		idx = le.Uint32(t[8+4*nbucket+4*idx:])
	}
	return 0
}
