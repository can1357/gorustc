package metadata

import (
	"encoding/binary"
	"unsafe"
)

// strtab builds the STR section: each distinct string once, as a uvarint
// length followed by its bytes, referenced by offset. Offset 0 is "".
type strtab struct {
	buf []byte
	off map[string]uint32
}

func newStrtab() *strtab {
	return &strtab{buf: []byte{0}, off: map[string]uint32{"": 0}}
}

// ref returns the offset of s, adding it on first use.
func (t *strtab) ref(s string) uint32 {
	if o, ok := t.off[s]; ok {
		return o
	}
	o := uint32(len(t.buf))
	t.buf = binary.AppendUvarint(t.buf, uint64(len(s)))
	t.buf = append(t.buf, s...)
	t.off[s] = o
	return o
}

// strAt returns the string at offset off of a STR section as a view of the
// section (no copy: metadata buffers live as long as the process or as the
// strings referring to them), and false if off or the length is out of
// bounds.
func strAt(tab []byte, off uint32) (string, bool) {
	if uint64(off) >= uint64(len(tab)) {
		return "", false
	}
	b := tab[off:]
	if b[0] < 0x80 {
		n := int(b[0])
		if n == 0 {
			return "", true
		}
		if n >= len(b) {
			return "", false
		}
		return unsafe.String(&b[1], n), true
	}
	n, k := binary.Uvarint(b)
	if k <= 0 || n > uint64(len(b)-k) {
		return "", false
	}
	if n == 0 {
		return "", true
	}
	return unsafe.String(&b[k], int(n)), true
}
