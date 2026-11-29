package driver

import (
	"encoding/binary"
	"math/bits"
)

// blake3Sum256 returns the 32-byte BLAKE3 hash of data (default hash mode).
// rustc writes BLAKE3 source checksums into dep-info under
// `-Z checksum-hash-algorithm=blake3`, which cargo's checksum freshness
// requests; the standard library has no BLAKE3, and source files are small
// enough for this straightforward one-shot implementation of the
// specification.
func blake3Sum256(data []byte) [32]byte {
	out := blake3Subtree(data, 0, true)
	var sum [32]byte
	for i, w := range out {
		binary.LittleEndian.PutUint32(sum[i*4:], w)
	}
	return sum
}

const (
	b3ChunkLen   = 1024
	b3BlockLen   = 64
	b3ChunkStart = 1 << 0
	b3ChunkEnd   = 1 << 1
	b3Parent     = 1 << 2
	b3Root       = 1 << 3
)

var b3IV = [8]uint32{
	0x6A09E667, 0xBB67AE85, 0x3C6EF372, 0xA54FF53A,
	0x510E527F, 0x9B05688C, 0x1F83D9AB, 0x5BE0CD19,
}

var b3Perm = [16]int{2, 6, 3, 10, 7, 0, 4, 13, 1, 11, 12, 5, 9, 14, 15, 8}

func b3G(s *[16]uint32, a, b, c, d int, x, y uint32) {
	s[a] = s[a] + s[b] + x
	s[d] = bits.RotateLeft32(s[d]^s[a], -16)
	s[c] = s[c] + s[d]
	s[b] = bits.RotateLeft32(s[b]^s[c], -12)
	s[a] = s[a] + s[b] + y
	s[d] = bits.RotateLeft32(s[d]^s[a], -8)
	s[c] = s[c] + s[d]
	s[b] = bits.RotateLeft32(s[b]^s[c], -7)
}

// b3Compress returns the first 8 words of the compression output, which is
// both the chaining value and the 32-byte root output.
func b3Compress(cv *[8]uint32, m [16]uint32, counter uint64, blockLen, flags uint32) [8]uint32 {
	s := [16]uint32{
		cv[0], cv[1], cv[2], cv[3], cv[4], cv[5], cv[6], cv[7],
		b3IV[0], b3IV[1], b3IV[2], b3IV[3],
		uint32(counter), uint32(counter >> 32), blockLen, flags,
	}
	for r := range 7 {
		b3G(&s, 0, 4, 8, 12, m[0], m[1])
		b3G(&s, 1, 5, 9, 13, m[2], m[3])
		b3G(&s, 2, 6, 10, 14, m[4], m[5])
		b3G(&s, 3, 7, 11, 15, m[6], m[7])
		b3G(&s, 0, 5, 10, 15, m[8], m[9])
		b3G(&s, 1, 6, 11, 12, m[10], m[11])
		b3G(&s, 2, 7, 8, 13, m[12], m[13])
		b3G(&s, 3, 4, 9, 14, m[14], m[15])
		if r < 6 {
			var p [16]uint32
			for i := range p {
				p[i] = m[b3Perm[i]]
			}
			m = p
		}
	}
	var out [8]uint32
	for i := range out {
		out[i] = s[i] ^ s[i+8]
	}
	return out
}

func b3Words(block []byte) [16]uint32 {
	var buf [b3BlockLen]byte
	copy(buf[:], block)
	var m [16]uint32
	for i := range m {
		m[i] = binary.LittleEndian.Uint32(buf[i*4:])
	}
	return m
}

// blake3Chunk hashes one chunk (at most 1024 bytes) with the given chunk
// counter; root marks the chunk as the whole input.
func blake3Chunk(chunk []byte, counter uint64, root bool) [8]uint32 {
	cv := b3IV
	nblocks := (len(chunk) + b3BlockLen - 1) / b3BlockLen
	if nblocks == 0 {
		nblocks = 1
	}
	for i := range nblocks {
		block := chunk[min(i*b3BlockLen, len(chunk)):min((i+1)*b3BlockLen, len(chunk))]
		var flags uint32
		if i == 0 {
			flags |= b3ChunkStart
		}
		if i == nblocks-1 {
			flags |= b3ChunkEnd
			if root {
				flags |= b3Root
			}
		}
		cv = b3Compress(&cv, b3Words(block), counter, uint32(len(block)), flags)
	}
	return cv
}

// blake3Subtree hashes data, which starts at chunk index counter. A subtree
// larger than one chunk splits so that the left part holds the largest
// power-of-two number of whole chunks that leaves the right part non-empty.
func blake3Subtree(data []byte, counter uint64, root bool) [8]uint32 {
	if len(data) <= b3ChunkLen {
		return blake3Chunk(data, counter, root)
	}
	chunks := uint64(len(data)-1) / b3ChunkLen // whole chunks before the last byte
	leftChunks := uint64(1) << (63 - bits.LeadingZeros64(chunks))
	leftLen := leftChunks * b3ChunkLen
	l := blake3Subtree(data[:leftLen], counter, false)
	r := blake3Subtree(data[leftLen:], counter+leftChunks, false)
	var m [16]uint32
	copy(m[:8], l[:])
	copy(m[8:], r[:])
	flags := uint32(b3Parent)
	if root {
		flags |= b3Root
	}
	return b3Compress(&b3IV, m, 0, b3BlockLen, flags)
}
