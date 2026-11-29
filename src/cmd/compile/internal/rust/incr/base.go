package incr

import (
	"encoding/binary"
	"sort"
	"unsafe"
)

var le = binary.LittleEndian

// Base snapshot layout: "GRSBASE1" | nsec u32 | pad u32 | nsec × {off u64,
// len u64} (relative to the base start) | sections, each 8-aligned.
//
//	secMeta    rootCrate u64
//	secItems   itemRecSize records indexed by ItemID, sorted by key
//	secDeps    depRecSize records sorted by DepKey (index = dep id)
//	secU32     u32 heap: uses lists, dep lists, posting lists, foreign
//	           triples {strOff, strLen, flags}
//	secStr     string heap
//	secCrates  crateRecSize records sorted by stable id
//	secOwners  ownerRecSize records; each crate's run sorted by DPH
//	secRoots   sorted u32 item ids
const (
	secMeta = iota
	secItems
	secDeps
	secU32
	secStr
	secCrates
	secOwners
	secRoots
	numSecs
)

const baseMagic = "GRSBASE1"

// item record: key [16] | kind u8 | pad [3] | size u32 | unit u32 |
// refs u32 | sym {off, len} | uses {off, n} | foreign {off, n} |
// deps {off, n} | payload {off, len} (in the string heap)
const (
	itemRecSize   = 72
	itemOffKind   = 16
	itemOffSize   = 20
	itemOffUnit   = 24
	itemOffRefs   = 28
	itemOffSym    = 32
	itemOffUses   = 40
	itemOffFgn    = 48
	itemOffDeps   = 56
	itemOffPay    = 64
	depRecSize    = 56 // kind u32 | sub u32 | crate u64 | key u64 | crate2 u64 | fp [2]u64 | post {off, n}
	depOffPost    = 48
	crateRecSize  = 56 // sid u64 | content [32] | flags u32 | owners {off, n} | pad u32
	ownerRecSize  = 56 // dph u64 | sig, body, pos [2]u64
	baseDirOffset = 16
)

// base is the mapped snapshot. All views alias the mapping.
type base struct {
	rootCrate uint64
	items     []byte
	deps      []byte
	u32       []uint32
	str       []byte
	crates    []byte
	owners    []byte
	roots     []ItemID
	nItems    uint32
	nDeps     uint32
	nCrates   int
}

// parseBase validates the section directory of b and returns its views.
func parseBase(b []byte) base {
	if len(b) < baseDirOffset+numSecs*16 || string(b[:8]) != baseMagic {
		corruptf("bad base header")
	}
	if le.Uint32(b[8:]) != numSecs {
		corruptf("bad section count")
	}
	var secs [numSecs][]byte
	for i := range numSecs {
		off, n := le.Uint64(b[baseDirOffset+16*i:]), le.Uint64(b[baseDirOffset+16*i+8:])
		if off%8 != 0 || off > uint64(len(b)) || n > uint64(len(b))-off {
			corruptf("section %d out of bounds", i)
		}
		secs[i] = b[off : off+n : off+n]
	}
	var x base
	if len(secs[secMeta]) < 8 {
		corruptf("short meta section")
	}
	x.rootCrate = le.Uint64(secs[secMeta])
	if len(secs[secItems])%itemRecSize != 0 || len(secs[secDeps])%depRecSize != 0 ||
		len(secs[secU32])%4 != 0 || len(secs[secCrates])%crateRecSize != 0 ||
		len(secs[secOwners])%ownerRecSize != 0 || len(secs[secRoots])%4 != 0 {
		corruptf("section sizes")
	}
	x.items, x.deps, x.str, x.crates, x.owners = secs[secItems], secs[secDeps], secs[secStr], secs[secCrates], secs[secOwners]
	x.u32 = u32View(secs[secU32])
	x.roots = idView(secs[secRoots])
	x.nItems = uint32(len(x.items) / itemRecSize)
	x.nDeps = uint32(len(x.deps) / depRecSize)
	x.nCrates = len(x.crates) / crateRecSize
	x.validate()
	return x
}

// validate checks every reference of the snapshot once, so that accessors
// can index without checks: O(size of the base), a sequential pass.
func (x *base) validate() {
	nu, ns := uint64(len(x.u32)), uint64(len(x.str))
	span := func(off, n, unit uint32, lim uint64) {
		if uint64(off)+uint64(n)*uint64(unit) > lim {
			corruptf("reference out of bounds")
		}
	}
	for i := range x.nItems {
		r := x.items[i*itemRecSize:]
		if i > 0 && string(x.items[(i-1)*itemRecSize:][:16]) >= string(r[:16]) {
			corruptf("items not sorted")
		}
		span(le.Uint32(r[itemOffSym:]), le.Uint32(r[itemOffSym+4:]), 1, ns)
		span(le.Uint32(r[itemOffPay:]), le.Uint32(r[itemOffPay+4:]), 1, ns)
		uo, un := le.Uint32(r[itemOffUses:]), le.Uint32(r[itemOffUses+4:])
		span(uo, un, 1, nu)
		for _, u := range x.u32[uo : uo+un] {
			if u >= x.nItems {
				corruptf("edge out of range")
			}
		}
		fo, fn := le.Uint32(r[itemOffFgn:]), le.Uint32(r[itemOffFgn+4:])
		span(fo, fn, 3, nu)
		for k := range fn {
			span(x.u32[fo+3*k], x.u32[fo+3*k+1], 1, ns)
		}
		do, dn := le.Uint32(r[itemOffDeps:]), le.Uint32(r[itemOffDeps+4:])
		span(do, dn, 1, nu)
		for _, d := range x.u32[do : do+dn] {
			if d >= x.nDeps {
				corruptf("dep out of range")
			}
		}
	}
	for i := range x.nDeps {
		r := x.deps[i*depRecSize:]
		if i > 0 && compareDepKey(depRecKey(x.deps[(i-1)*depRecSize:]), depRecKey(r)) >= 0 {
			corruptf("deps not sorted")
		}
		po, pn := le.Uint32(r[depOffPost:]), le.Uint32(r[depOffPost+4:])
		span(po, pn, 1, nu)
		for _, p := range x.u32[po : po+pn] {
			if p >= x.nItems {
				corruptf("posting out of range")
			}
		}
	}
	no := uint32(len(x.owners) / ownerRecSize)
	for i := range x.nCrates {
		r := x.crates[i*crateRecSize:]
		if i > 0 && le.Uint64(x.crates[(i-1)*crateRecSize:]) >= le.Uint64(r) {
			corruptf("crates not sorted")
		}
		span(le.Uint32(r[44:]), le.Uint32(r[48:]), 1, uint64(no))
	}
	for i, r := range x.roots {
		if uint32(r) >= x.nItems || i > 0 && x.roots[i-1] >= r {
			corruptf("bad root set")
		}
	}
}

func u32View(b []byte) []uint32 {
	if len(b) == 0 {
		return nil
	}
	return unsafe.Slice((*uint32)(unsafe.Pointer(&b[0])), len(b)/4)
}

func idView(b []byte) []ItemID {
	if len(b) == 0 {
		return nil
	}
	return unsafe.Slice((*ItemID)(unsafe.Pointer(&b[0])), len(b)/4)
}

func depRecKey(r []byte) DepKey {
	return DepKey{Kind: le.Uint32(r), Sub: le.Uint32(r[4:]), Crate: le.Uint64(r[8:]), Key: le.Uint64(r[16:]), Crate2: le.Uint64(r[24:])}
}

func (x *base) item(id ItemID) []byte { return x.items[uint32(id)*itemRecSize:][:itemRecSize] }

func (x *base) dep(id uint32) []byte { return x.deps[id*depRecSize:][:depRecSize] }

func (x *base) list(r []byte) []uint32 {
	off, n := le.Uint32(r), le.Uint32(r[4:])
	return x.u32[off : off+n : off+n]
}

// foreign returns the triples of an item's foreign references.
func (x *base) foreign(r []byte) []uint32 {
	off, n := le.Uint32(r[itemOffFgn:]), le.Uint32(r[itemOffFgn+4:])
	return x.u32[off : off+3*n : off+3*n]
}

func (x *base) ids(r []byte) []ItemID {
	l := x.list(r)
	if len(l) == 0 {
		return nil
	}
	return unsafe.Slice((*ItemID)(unsafe.Pointer(&l[0])), len(l))
}

func (x *base) string(off, n uint32) string {
	if n == 0 {
		return ""
	}
	return unsafe.String(&x.str[off], int(n))
}

// findItem binary-searches the key-sorted item table.
func (x *base) findItem(k *ItemKey) (ItemID, bool) {
	n := int(x.nItems)
	i := sort.Search(n, func(i int) bool { return string(x.items[i*itemRecSize:][:16]) >= string(k[:]) })
	if i < n && string(x.items[i*itemRecSize:][:16]) == string(k[:]) {
		return ItemID(i), true
	}
	return NoItem, false
}

// findDep binary-searches the dep table; the first index ≥ k otherwise.
func (x *base) findDep(k DepKey) (uint32, bool) {
	n := int(x.nDeps)
	i := sort.Search(n, func(i int) bool { return compareDepKey(depRecKey(x.deps[i*depRecSize:]), k) >= 0 })
	return uint32(i), i < n && depRecKey(x.deps[i*depRecSize:]) == k
}

func depRecFP(r []byte) Fingerprint { return Fingerprint{le.Uint64(r[32:]), le.Uint64(r[40:])} }

func (x *base) findCrate(sid uint64) (int, bool) {
	i := sort.Search(x.nCrates, func(i int) bool { return le.Uint64(x.crates[i*crateRecSize:]) >= sid })
	return i, i < x.nCrates && le.Uint64(x.crates[i*crateRecSize:]) == sid
}

// crateOwners returns the owner records of crate record i.
func (x *base) crateOwners(i int) []byte {
	r := x.crates[i*crateRecSize:]
	off, n := le.Uint32(r[44:]), le.Uint32(r[48:])
	return x.owners[off*ownerRecSize : (off+n)*ownerRecSize]
}

func ownerRec(r []byte) OwnerFP {
	return OwnerFP{DPH: le.Uint64(r),
		Sig:  Fingerprint{le.Uint64(r[8:]), le.Uint64(r[16:])},
		Body: Fingerprint{le.Uint64(r[24:]), le.Uint64(r[32:])},
		Pos:  Fingerprint{le.Uint64(r[40:]), le.Uint64(r[48:])}}
}

func findOwner(recs []byte, dph uint64) (int, bool) {
	n := len(recs) / ownerRecSize
	i := sort.Search(n, func(i int) bool { return le.Uint64(recs[i*ownerRecSize:]) >= dph })
	return i, i < n && le.Uint64(recs[i*ownerRecSize:]) == dph
}
