// Package codec is the byte-level encoding shared by everything gorustc
// writes to disk: crate metadata (tokens, attributes, HIR owners, tables)
// and the per-function caches.
//
// A [Writer] appends to a byte slice; a [Reader] decodes from a byte slice,
// normally a view of a memory-mapped file, without copying. Integers are
// either fixed-width little-endian (tables that are read in place) or
// LEB128 varints (streams). There is no framing or type information: reader
// and writer must agree on the sequence of calls, which the format version
// and compiler build id in the file header guarantee.
//
// Decoding trusts its input only as far as memory safety: a read past the
// end of the buffer panics with an [*Error], which the top-level loader
// recovers and reports as a corrupt file.
//
// # Example
//
//	var w codec.Writer
//	w.Uvarint(uint64(len(items)))
//	for _, it := range items {
//		w.String(it.Name)
//		w.Varint(it.Delta)
//	}
//	r := codec.NewReader(w.Bytes())
//	n := r.Uvarint()
package codec

import (
	"encoding/binary"
	"fmt"
	"unsafe"
)

// Error is the panic value of a [Reader] that ran off the end of its buffer
// or met a malformed varint.
type Error struct {
	// Off is the offset in the reader's buffer at which decoding failed.
	Off int
	// Msg describes the failure.
	Msg string
}

func (e *Error) Error() string {
	return fmt.Sprintf("corrupt encoding at offset %d: %s", e.Off, e.Msg)
}

// Writer accumulates an encoding. The zero value is ready to use.
type Writer struct {
	buf []byte
}

// Bytes returns the encoding written so far. The slice aliases the writer's
// buffer and is invalidated by further writes.
func (w *Writer) Bytes() []byte { return w.buf }

// Len returns the number of bytes written so far; it is the offset the next
// write goes to.
func (w *Writer) Len() int { return len(w.buf) }

// Reset empties the writer, keeping its buffer for reuse.
func (w *Writer) Reset() { w.buf = w.buf[:0] }

// Grow makes room for n more bytes without further allocation.
func (w *Writer) Grow(n int) {
	if cap(w.buf)-len(w.buf) < n {
		nb := make([]byte, len(w.buf), 2*cap(w.buf)+n)
		copy(nb, w.buf)
		w.buf = nb
	}
}

// Byte writes one byte.
func (w *Writer) Byte(b byte) { w.buf = append(w.buf, b) }

// Bool writes b as one byte, 0 or 1.
func (w *Writer) Bool(b bool) {
	if b {
		w.buf = append(w.buf, 1)
	} else {
		w.buf = append(w.buf, 0)
	}
}

// Uvarint writes x as an unsigned LEB128 varint (1 to 10 bytes).
func (w *Writer) Uvarint(x uint64) { w.buf = binary.AppendUvarint(w.buf, x) }

// Varint writes x as a zig-zag LEB128 varint.
func (w *Writer) Varint(x int64) { w.buf = binary.AppendVarint(w.buf, x) }

// Int writes a non-negative length or index as a uvarint.
func (w *Writer) Int(x int) { w.buf = binary.AppendUvarint(w.buf, uint64(x)) }

// U16 writes x as 2 little-endian bytes.
func (w *Writer) U16(x uint16) { w.buf = binary.LittleEndian.AppendUint16(w.buf, x) }

// U32 writes x as 4 little-endian bytes.
func (w *Writer) U32(x uint32) { w.buf = binary.LittleEndian.AppendUint32(w.buf, x) }

// U64 writes x as 8 little-endian bytes.
func (w *Writer) U64(x uint64) { w.buf = binary.LittleEndian.AppendUint64(w.buf, x) }

// Raw writes b with no length prefix.
func (w *Writer) Raw(b []byte) { w.buf = append(w.buf, b...) }

// Blob writes b prefixed by its length as a uvarint.
func (w *Writer) Blob(b []byte) {
	w.Int(len(b))
	w.buf = append(w.buf, b...)
}

// String writes s prefixed by its length as a uvarint.
func (w *Writer) String(s string) {
	w.Int(len(s))
	w.buf = append(w.buf, s...)
}

// PatchU32 overwrites the 4 bytes at off, previously written with [Writer.U32],
// with x. It is how offsets and lengths that are only known later are filled in.
func (w *Writer) PatchU32(off int, x uint32) { binary.LittleEndian.PutUint32(w.buf[off:], x) }

// PatchU64 overwrites the 8 bytes at off, previously written with [Writer.U64].
func (w *Writer) PatchU64(off int, x uint64) { binary.LittleEndian.PutUint64(w.buf[off:], x) }

// Align pads with zero bytes to a multiple of n, which must be a power of two.
func (w *Writer) Align(n int) {
	for len(w.buf)&(n-1) != 0 {
		w.buf = append(w.buf, 0)
	}
}

// Reader decodes an encoding produced by a [Writer]. It never copies or
// modifies its buffer, so many readers may decode disjoint or overlapping
// parts of one mapped file concurrently.
type Reader struct {
	buf []byte
	off int
}

// NewReader returns a reader positioned at the start of b.
func NewReader(b []byte) *Reader { return &Reader{buf: b} }

// At returns a reader over the same buffer positioned at off.
func (r *Reader) At(off int) *Reader { return &Reader{buf: r.buf, off: off} }

// Pos returns the offset of the next byte to be read.
func (r *Reader) Pos() int { return r.off }

// Seek moves the reader to offset off.
func (r *Reader) Seek(off int) { r.off = off }

// Done reports whether the whole buffer has been consumed.
func (r *Reader) Done() bool { return r.off >= len(r.buf) }

func (r *Reader) fail(msg string) {
	panic(&Error{Off: r.off, Msg: msg})
}

// Byte reads one byte.
func (r *Reader) Byte() byte {
	if r.off >= len(r.buf) {
		r.fail("unexpected end of data")
	}
	b := r.buf[r.off]
	r.off++
	return b
}

// Bool reads a byte written by [Writer.Bool].
func (r *Reader) Bool() bool { return r.Byte() != 0 }

// Uvarint reads an unsigned LEB128 varint.
func (r *Reader) Uvarint() uint64 {
	// Single-byte values dominate; decode them without a call.
	if r.off < len(r.buf) {
		if b := r.buf[r.off]; b < 0x80 {
			r.off++
			return uint64(b)
		}
	}
	x, n := binary.Uvarint(r.buf[min(r.off, len(r.buf)):])
	if n <= 0 {
		r.fail("malformed varint")
	}
	r.off += n
	return x
}

// Varint reads a zig-zag LEB128 varint.
func (r *Reader) Varint() int64 {
	ux := r.Uvarint()
	x := int64(ux >> 1)
	if ux&1 != 0 {
		x = ^x
	}
	return x
}

// Int reads a length or index written by [Writer.Int].
func (r *Reader) Int() int {
	x := r.Uvarint()
	if x > uint64(len(r.buf)) && x > 1<<40 {
		r.fail("implausible length")
	}
	return int(x)
}

// U16 reads 2 little-endian bytes.
func (r *Reader) U16() uint16 { return binary.LittleEndian.Uint16(r.take(2)) }

// U32 reads 4 little-endian bytes.
func (r *Reader) U32() uint32 { return binary.LittleEndian.Uint32(r.take(4)) }

// U64 reads 8 little-endian bytes.
func (r *Reader) U64() uint64 { return binary.LittleEndian.Uint64(r.take(8)) }

// Raw returns the next n bytes as a view of the reader's buffer.
func (r *Reader) Raw(n int) []byte { return r.take(n) }

// Blob reads a length-prefixed byte string as a view of the reader's buffer.
func (r *Reader) Blob() []byte { return r.take(r.Int()) }

// String reads a length-prefixed string, copying it out of the buffer.
func (r *Reader) String() string { return string(r.take(r.Int())) }

// StringView reads a length-prefixed string as a view of the reader's
// buffer. The result is valid only while the buffer is: use it for buffers
// that live as long as the process (mapped metadata files), and [Reader.String]
// otherwise.
func (r *Reader) StringView() string {
	b := r.take(r.Int())
	if len(b) == 0 {
		return ""
	}
	return unsafe.String(&b[0], len(b))
}

// Skip advances over n bytes.
func (r *Reader) Skip(n int) { r.take(n) }

// Align skips padding written by [Writer.Align].
func (r *Reader) Align(n int) {
	for r.off&(n-1) != 0 {
		r.off++
	}
}

func (r *Reader) take(n int) []byte {
	if n < 0 || n > len(r.buf)-r.off {
		r.fail("unexpected end of data")
	}
	b := r.buf[r.off : r.off+n : r.off+n]
	r.off += n
	return b
}
