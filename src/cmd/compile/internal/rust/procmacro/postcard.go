package procmacro

import (
	"errors"
	"fmt"
)

// This file implements the subset of the postcard wire format
// (https://postcard.jamesmunns.com/wire-format) that the proc-macro server's
// bidirectional protocol uses, plus the COBS framing postcard's
// `to_allocvec_cobs`/`from_bytes_cobs` apply: every message is COBS encoded
// and terminated by a single zero byte.
//
// Encoding rules used here (serde data model -> postcard):
//   - u16/u32/u64/usize: unsigned LEB128 varint; u8: one raw byte.
//   - bool: one byte 0/1.
//   - str/String/PathBuf/Box<str>: varint byte length + UTF-8 bytes.
//   - Option<T>: byte 0 (None) or byte 1 followed by T.
//   - seq/Vec/HashSet: varint length + elements; map: varint length + (k, v)*.
//   - struct/tuple: fields in declaration order, no framing.
//   - enum: varint variant index followed by the variant's payload.

// pcEncoder appends postcard-encoded values to buf.
type pcEncoder struct {
	buf []byte
}

func (e *pcEncoder) varint(v uint64) {
	for v >= 0x80 {
		e.buf = append(e.buf, byte(v)|0x80)
		v >>= 7
	}
	e.buf = append(e.buf, byte(v))
}

func (e *pcEncoder) u32(v uint32) { e.varint(uint64(v)) }

func (e *pcEncoder) str(s string) {
	e.varint(uint64(len(s)))
	e.buf = append(e.buf, s...)
}

func (e *pcEncoder) optStr(s string, some bool) {
	if !some {
		e.buf = append(e.buf, 0)
		return
	}
	e.buf = append(e.buf, 1)
	e.str(s)
}

func (e *pcEncoder) u32s(xs []uint32) {
	e.varint(uint64(len(xs)))
	for _, x := range xs {
		e.varint(uint64(x))
	}
}

func (e *pcEncoder) strs(xs []string) {
	e.varint(uint64(len(xs)))
	for _, x := range xs {
		e.str(x)
	}
}

// errShortMessage reports a message that ended before the decoder expected.
var errShortMessage = errors.New("truncated postcard message")

// pcDecoder reads postcard-encoded values from buf. Errors are sticky: after
// the first failure every read returns a zero value and err is set.
type pcDecoder struct {
	buf []byte
	err error
	// intern, if set, deduplicates decoded strings (str, strsInto) across
	// messages.
	intern map[string]string
}

func (d *pcDecoder) fail(err error) {
	if d.err == nil {
		d.err = err
	}
	d.buf = nil
}

func (d *pcDecoder) byte() byte {
	if len(d.buf) == 0 {
		d.fail(errShortMessage)
		return 0
	}
	b := d.buf[0]
	d.buf = d.buf[1:]
	return b
}

func (d *pcDecoder) varint() uint64 {
	var v uint64
	for shift := uint(0); shift < 70; shift += 7 {
		b := d.byte()
		if d.err != nil {
			return 0
		}
		v |= uint64(b&0x7f) << shift
		if b < 0x80 {
			return v
		}
	}
	d.fail(errors.New("postcard varint too long"))
	return 0
}

func (d *pcDecoder) u32() uint32 {
	v := d.varint()
	if v > 0xffffffff {
		d.fail(fmt.Errorf("postcard u32 out of range: %d", v))
		return 0
	}
	return uint32(v)
}

// length reads a sequence/string length and checks it against the
// remaining input (every element takes at least min bytes).
func (d *pcDecoder) length(min int) int {
	n := d.varint()
	if d.err != nil {
		return 0
	}
	if n > uint64(len(d.buf)/min) {
		d.fail(errShortMessage)
		return 0
	}
	return int(n)
}

func (d *pcDecoder) bool() bool {
	switch d.byte() {
	case 0:
		return false
	case 1:
		return true
	}
	d.fail(errors.New("invalid postcard bool"))
	return false
}

func (d *pcDecoder) str() string {
	n := d.length(1)
	if d.err != nil {
		return ""
	}
	b := d.buf[:n]
	d.buf = d.buf[n:]
	if d.intern == nil {
		return string(b)
	}
	if s, ok := d.intern[string(b)]; ok {
		return s
	}
	s := string(b)
	d.intern[s] = s
	return s
}

func (d *pcDecoder) optStr() (string, bool) {
	if !d.bool() {
		return "", false
	}
	return d.str(), d.err == nil
}

// u32sInto decodes a sequence of u32 into dst[:0].
func (d *pcDecoder) u32sInto(dst []uint32) []uint32 {
	n := d.length(1)
	dst = dst[:0]
	if d.err != nil {
		return dst
	}
	if cap(dst) < n {
		dst = make([]uint32, 0, n)
	}
	buf := d.buf
	for range n {
		// Inline single-byte fast path of varint.
		if len(buf) > 0 && buf[0] < 0x80 {
			dst = append(dst, uint32(buf[0]))
			buf = buf[1:]
			continue
		}
		d.buf = buf
		dst = append(dst, d.u32())
		buf = d.buf
	}
	d.buf = buf
	return dst
}

// strsInto decodes a sequence of strings into dst[:0].
func (d *pcDecoder) strsInto(dst []string) []string {
	n := d.length(1)
	dst = dst[:0]
	for range n {
		dst = append(dst, d.str())
	}
	return dst
}

func (d *pcDecoder) u32s() []uint32 {
	n := d.length(1)
	if d.err != nil || n == 0 {
		return nil
	}
	xs := make([]uint32, n)
	for i := range xs {
		xs[i] = d.u32()
	}
	return xs
}

func (d *pcDecoder) strs() []string {
	n := d.length(1)
	if d.err != nil || n == 0 {
		return nil
	}
	xs := make([]string, n)
	for i := range xs {
		xs[i] = d.str()
	}
	return xs
}

// cobsEncode appends the COBS encoding of src followed by the zero frame
// terminator to dst, exactly as the `cobs` crate used by postcard does:
// blocks of up to 254 non-zero bytes, each prefixed by its length + 1; a
// full block (code 0xFF) is not followed by an implicit zero.
func cobsEncode(dst, src []byte) []byte {
	codeIdx := len(dst)
	dst = append(dst, 0)
	code := byte(1)
	for _, b := range src {
		if b == 0 {
			dst[codeIdx] = code
			codeIdx = len(dst)
			dst = append(dst, 0)
			code = 1
			continue
		}
		dst = append(dst, b)
		code++
		if code == 0xff {
			dst[codeIdx] = code
			codeIdx = len(dst)
			dst = append(dst, 0)
			code = 1
		}
	}
	dst[codeIdx] = code
	return append(dst, 0)
}

// cobsDecode decodes one COBS frame in place. frame may include the
// trailing zero terminator. It returns the decoded prefix of frame.
func cobsDecode(frame []byte) ([]byte, error) {
	if n := len(frame); n > 0 && frame[n-1] == 0 {
		frame = frame[:n-1]
	}
	out := 0
	for i := 0; i < len(frame); {
		code := int(frame[i])
		if code == 0 {
			return nil, errors.New("COBS: zero byte inside frame")
		}
		i++
		end := i + code - 1
		if end > len(frame) {
			return nil, errors.New("COBS: block overruns frame")
		}
		out += copy(frame[out:], frame[i:end])
		i = end
		if code != 0xff && i < len(frame) {
			frame[out] = 0
			out++
		}
	}
	return frame[:out], nil
}
