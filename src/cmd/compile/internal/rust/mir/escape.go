package mir

import "sort"

// skipSearchTable is a Unicode property table in rustc's skip_search
// encoding (library/core/src/unicode/unicode_data.rs).
type skipSearchTable struct {
	runs    []uint32
	offsets []uint8
}

// contains reports whether c has the property (rustc skip_search).
func (t *skipSearchTable) contains(c rune) bool {
	needle := uint32(c)
	idx := sort.Search(len(t.runs), func(i int) bool { return t.runs[i]<<11 >= needle<<11 })
	if idx < len(t.runs) && t.runs[idx]<<11 == needle<<11 {
		idx++
	}
	offsetIdx := int(t.runs[idx] >> 21)
	length := len(t.offsets) - offsetIdx
	if idx+1 < len(t.runs) {
		length = int(t.runs[idx+1]>>21) - offsetIdx
	}
	var prev uint32
	if idx > 0 {
		prev = t.runs[idx-1] & (1<<21 - 1)
	}
	total := needle - prev
	var prefixSum uint32
	for range length - 1 {
		prefixSum += uint32(t.offsets[offsetIdx])
		if prefixSum > total {
			break
		}
		offsetIdx++
	}
	return offsetIdx%2 == 1
}

// isWhiteSpace is Unicode White_Space (rustc char::is_whitespace).
func isWhiteSpace(c rune) bool {
	switch {
	case c == ' ' || c >= 0x09 && c <= 0x0d, c == 0x85, c == 0xa0, c == 0x1680,
		c >= 0x2000 && c <= 0x200a, c == 0x2028, c == 0x2029, c == 0x202f, c == 0x205f, c == 0x3000:
		return true
	}
	return false
}

// isAssigned reports a code point assigned in Unicode (rustc
// char::is_assigned).
func isAssigned(c rune) bool {
	switch {
	case c <= 0x377:
		return true
	case c <= 0x3fffd:
		return !unicodeCnPlanes03.contains(c)
	}
	return c == 0xe0001 || c >= 0xe0020 && c <= 0xe007f || c >= 0xe0100 && c <= 0xe01ef ||
		c >= 0xf0000 && c <= 0xffffd || c >= 0x100000 && c <= 0x10fffd
}

// escapedInDebug reports whether `{:?}` of a str or char prints c as
// `\u{..}` (the fallback arm of rustc char::escape_debug_ext; the special
// backslash escapes are handled by the caller).
func escapedInDebug(c rune) bool {
	if c >= 0x20 && c <= 0x7e || c == 0xff9e || c == 0xff9f {
		return false
	}
	return c <= 0x1f || c >= 0x7f && c <= 0x9f || // is_control
		c >= 0xe000 && c <= 0xf8ff || c >= 0xf0000 && c <= 0xffffd || c >= 0x100000 && c <= 0x10fffd || // is_private_use
		isWhiteSpace(c) ||
		c > 0x2ff && unicodeGraphemeExtend.contains(c) ||
		c > 0xac && unicodeDefaultIgnorable.contains(c) ||
		c > 0xac && unicodeCf.contains(c) ||
		!isAssigned(c)
}
