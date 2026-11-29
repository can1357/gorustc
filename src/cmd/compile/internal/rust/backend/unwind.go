package backend

import (
	"cmp"
	"encoding/binary"
	"fmt"
	"slices"
)

// Call frame information. Every function gets an .eh_frame FDE derived
// from the assembler's SP-delta table (pcsp), so debuggers, profilers and
// the C++/Rust unwinder can walk through generated frames.

// spRange says that from pc on, the stack pointer is val bytes below its
// value at function entry (excluding the return address).
type spRange struct {
	pc  uint32
	val int32
}

// decodePCSP decodes a Go pc-value table (cmd/internal/obj funcpctab).
func decodePCSP(p []byte) ([]spRange, error) {
	var out []spRange
	val := int64(-1)
	var pc uint64
	vd, n := binary.Varint(p)
	if n <= 0 {
		return nil, nil // empty table: no instructions
	}
	p = p[n:]
	val += vd
	for {
		out = append(out, spRange{pc: uint32(pc), val: int32(val)})
		pcd, n := binary.Uvarint(p)
		if n <= 0 {
			return nil, fmt.Errorf("truncated pcsp table")
		}
		p = p[n:]
		pc += pcd
		vd, n := binary.Varint(p)
		if n <= 0 {
			return nil, fmt.Errorf("truncated pcsp table")
		}
		p = p[n:]
		if vd == 0 {
			return out, nil
		}
		val += vd
	}
}

// DWARF CFA opcodes and x86-64 DWARF register numbers.
const (
	dwCFAAdvanceLoc   = 0x40
	dwCFAOffset       = 0x80
	dwCFARestore      = 0xc0
	dwCFANop          = 0x00
	dwCFAAdvanceLoc1  = 0x02
	dwCFAAdvanceLoc2  = 0x03
	dwCFAAdvanceLoc4  = 0x04
	dwCFADefCFA       = 0x0c
	dwCFADefCFAOffset = 0x0e

	dwRegRBP = 6
	dwRegRSP = 7
	dwRegRA  = 16

	dwEHPEPCRelSData4         = 0x1b
	dwEHPEIndirectPCRelSData4 = 0x9b
	dwEHPEULEB128             = 0x01
	dwEHPEOmit                = 0xff
)

func appendULEB(b []byte, v uint64) []byte {
	for {
		c := byte(v & 0x7f)
		v >>= 7
		if v == 0 {
			return append(b, c)
		}
		b = append(b, c|0x80)
	}
}

func appendSLEB(b []byte, v int64) []byte {
	for {
		c := byte(v & 0x7f)
		v >>= 7
		if v == 0 && c&0x40 == 0 || v == -1 && c&0x40 != 0 {
			return append(b, c)
		}
		b = append(b, c|0x80)
	}
}

// AppendCIE appends the common information entry the FDEs of units assume
// (Unit.CFI) and returns the offset of its personality pointer field, if
// withPersonality (else -1). That field is 4 bytes, encoded
// pcrel|indirect|sdata4: it needs a PC-relative relocation to a data word
// holding the personality routine's address. FDEs of a CIE with
// personality carry an LSDA pointer (pcrel|sdata4); all FDE pointers are
// pcrel|sdata4.
func AppendCIE(dst []byte, withPersonality bool) (b []byte, persOff int) {
	start := len(dst)
	b = append(dst, 0, 0, 0, 0) // length
	b = append(b, 0, 0, 0, 0)   // CIE id
	b = append(b, 1)            // version
	if withPersonality {
		b = append(b, "zPLR\x00"...)
	} else {
		b = append(b, "zR\x00"...)
	}
	b = appendULEB(b, 1)       // code alignment
	b = appendSLEB(b, -8)      // data alignment
	b = appendULEB(b, dwRegRA) // return address register
	persOff = -1
	if withPersonality {
		b = appendULEB(b, 7)
		b = append(b, dwEHPEIndirectPCRelSData4)
		persOff = len(b)
		b = append(b, 0, 0, 0, 0)
		b = append(b, dwEHPEPCRelSData4) // LSDA encoding
		b = append(b, dwEHPEPCRelSData4) // FDE pointer encoding
	} else {
		b = appendULEB(b, 1)
		b = append(b, dwEHPEPCRelSData4) // FDE pointer encoding
	}
	b = append(b, dwCFADefCFA)
	b = appendULEB(b, dwRegRSP)
	b = appendULEB(b, 8)
	b = append(b, dwCFAOffset|dwRegRA)
	b = appendULEB(b, 1) // RA at CFA-8
	return endEntry(b, start), persOff
}

// endEntry pads the CIE or FDE starting at start to 8 bytes and fills in
// its length field.
func endEntry(b []byte, start int) []byte {
	for (len(b)-start)%8 != 0 {
		b = append(b, dwCFANop)
	}
	binary.LittleEndian.PutUint32(b[start:], uint32(len(b)-start-4))
	return b
}

// appendFDE appends the FDE of a function of size bytes with call-frame
// instructions cfi, described by the CIE at cieOff of the same section. It
// returns the offsets of its pc_begin field, which needs a PC-relative
// relocation to the function's start, and, if lsda, of its LSDA pointer
// field.
func appendFDE(b []byte, cieOff int, size int, cfi []byte, lsda bool) (_ []byte, pcBegin, lsdaOff int) {
	start := len(b)
	b = append(b, 0, 0, 0, 0) // length
	b = binary.LittleEndian.AppendUint32(b, uint32(start+4-cieOff))
	pcBegin = len(b)
	b = append(b, 0, 0, 0, 0) // pc_begin (relocated)
	b = binary.LittleEndian.AppendUint32(b, uint32(size))
	if lsda {
		b = appendULEB(b, 4)
		lsdaOff = len(b)
		b = append(b, 0, 0, 0, 0)
	} else {
		b = appendULEB(b, 0)
	}
	b = append(b, cfi...)
	return endEntry(b, start), pcBegin, lsdaOff
}

// appendCFI appends the call-frame instructions of a function with the
// given stack pointer deltas that starts with pushesBP (push %rbp) and
// keeps the callee-saved registers saved.
func appendCFI(b []byte, sp []spRange, pushesBP bool, saved []savedReg) []byte {
	var loc uint32
	cur := int32(0)
	bpSaved := false
	for _, r := range sp {
		if r.val == cur && r.pc != 0 {
			continue
		}
		if d := r.pc - loc; d > 0 {
			switch {
			case d < 0x40:
				b = append(b, dwCFAAdvanceLoc|byte(d))
			case d <= 0xff:
				b = append(b, dwCFAAdvanceLoc1, byte(d))
			case d <= 0xffff:
				b = append(b, dwCFAAdvanceLoc2)
				b = binary.LittleEndian.AppendUint16(b, uint16(d))
			default:
				b = append(b, dwCFAAdvanceLoc4)
				b = binary.LittleEndian.AppendUint32(b, d)
			}
			loc = r.pc
		}
		if r.val != cur {
			b = append(b, dwCFADefCFAOffset)
			b = appendULEB(b, uint64(8+r.val))
			cur = r.val
		}
		if pushesBP && cur >= 8 && !bpSaved {
			b = append(b, dwCFAOffset|dwRegRBP)
			b = appendULEB(b, 2) // saved at CFA-16
			for _, s := range saved {
				b = append(b, dwCFAOffset|s.dw)
				b = appendULEB(b, uint64(-s.cfaOff/8))
			}
			bpSaved = true
		} else if cur == 0 && bpSaved {
			b = append(b, dwCFARestore|dwRegRBP)
			for _, s := range saved {
				b = append(b, dwCFARestore|s.dw)
			}
			bpSaved = false
		}
	}
	return b
}

func ulebLen(v uint64) int {
	n := 1
	for v >= 0x80 {
		v >>= 7
		n++
	}
	return n
}

// appendLSDA appends the language-specific data area (GCC exception table
// format) of a function of the given size with invoke call sites. Calls
// outside the sites may unwind through the function (call-site entries
// without landing pad cover the gaps). Catch sites use a catch-all clause
// (type filter 1, a null type info).
func appendLSDA(b []byte, sites []callSite, size int64) []byte {
	slices.SortFunc(sites, func(a, b callSite) int { return cmp.Compare(a.start, b.start) })
	var cs []byte
	entry := func(start, end, pad int64, action uint64) {
		if end <= start {
			return
		}
		cs = appendULEB(cs, uint64(start))
		cs = appendULEB(cs, uint64(end-start))
		cs = appendULEB(cs, uint64(pad))
		cs = appendULEB(cs, action)
	}
	hasCatch := false
	var pos int64
	for _, s := range sites {
		entry(pos, s.start, 0, 0)
		var action uint64
		if s.catch {
			action = 1 // first action record
			hasCatch = true
		}
		entry(s.start, s.end, s.pad, action)
		pos = s.end
	}
	entry(pos, size, 0, 0)
	b = append(b, dwEHPEOmit) // landing pads are relative to the function start
	if hasCatch {
		b = append(b, dwEHPEIndirectPCRelSData4)
		// Offset from after this field to the end of the type table.
		b = appendULEB(b, uint64(1+ulebLen(uint64(len(cs)))+len(cs)+2+4))
	} else {
		b = append(b, dwEHPEOmit)
	}
	b = append(b, dwEHPEULEB128)
	b = appendULEB(b, uint64(len(cs)))
	b = append(b, cs...)
	if hasCatch {
		b = append(b, 1)          // action 1: type filter 1
		b = append(b, 0)          // no next action
		b = append(b, 0, 0, 0, 0) // type info 1: null (catch all)
	}
	return b
}
