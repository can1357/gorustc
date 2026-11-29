package linker

import (
	"encoding/binary"
	"math/bits"
)

// contentHash is a fast 128-bit non-cryptographic hash of a byte stream
// (two independent multiply-mix lanes in the style of wyhash). It detects
// accidental changes of linker inputs between builds; inputs are not
// adversarial.
type contentHash struct {
	a, b uint64
	n    uint64
	buf  [16]byte
	nbuf int
}

const (
	hk0 = 0xa0761d6478bd642f
	hk1 = 0xe7037ed1a0b428db
	hk2 = 0x8ebc6af09c88c6e3
	hk3 = 0x589965cc75374cc3
)

func mum(x, y uint64) uint64 {
	hi, lo := bits.Mul64(x, y)
	return hi ^ lo
}

func (h *contentHash) reset() { *h = contentHash{a: hk0, b: hk1} }

func (h *contentHash) block(p []byte) {
	w0 := binary.LittleEndian.Uint64(p)
	w1 := binary.LittleEndian.Uint64(p[8:])
	h.a = mum(w0^h.a^hk2, w1^hk3)
	h.b = mum(w1^h.b^hk1, w0^hk0) + bits.RotateLeft64(h.a, 23)
}

func (h *contentHash) write(p []byte) {
	h.n += uint64(len(p))
	if h.nbuf > 0 {
		k := copy(h.buf[h.nbuf:], p)
		h.nbuf += k
		p = p[k:]
		if h.nbuf < 16 {
			return
		}
		h.block(h.buf[:])
		h.nbuf = 0
	}
	for len(p) >= 16 {
		h.block(p)
		p = p[16:]
	}
	h.nbuf = copy(h.buf[:], p)
}

func (h *contentHash) writeString(s string) {
	for len(s) > 0 {
		var tmp [64]byte
		k := copy(tmp[:], s)
		h.write(tmp[:k])
		s = s[k:]
	}
}

func (h *contentHash) sum() (d [16]byte) {
	var tail [16]byte
	copy(tail[:], h.buf[:h.nbuf])
	tail[15] ^= byte(h.nbuf)
	h.block(tail[:])
	a := mum(h.a^h.n, hk3^bits.RotateLeft64(h.b, 17))
	b := mum(h.b^hk2, h.n^hk0^bits.RotateLeft64(h.a, 41))
	binary.LittleEndian.PutUint64(d[:], a)
	binary.LittleEndian.PutUint64(d[8:], b)
	return d
}
