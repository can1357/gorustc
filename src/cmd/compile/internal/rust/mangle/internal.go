package mangle

import (
	"encoding/binary"
	"math/bits"
)

// rustcCfgVersion is the version string of the emulated rustc (rustc's
// CFG_VERSION, `sess.cfg_version`; the driver reports the same release).
// mangle_internal_symbol hashes it into the disambiguator of the `__rustc`
// pseudo-crate.
const rustcCfgVersion = "1.102.0-nightly (f5cedb83a 2026-11-07)"

// internalSymbolPrefix is `_RNv` followed by the `__rustc` pseudo-crate
// root, computed once: `C`, the disambiguator from rustc's StableHasher
// (SipHash-1-3, 128-bit, zero keys; the first half) of the version string,
// and the identifier `__rustc`.
var internalSymbolPrefix = func() string {
	h, _ := sipHash13x128([]byte(rustcCfgVersion))
	b := []byte("_RNvC")
	b = appendDisambiguatorFixedLen(b, h)
	b = appendIdent(b, "__rustc")
	return string(b)
}()

// MangleInternalSymbol returns the symbol of a `#[rustc_std_internal_symbol]`
// item or weak lang item named name: the v0 path `__rustc::name` in a
// pseudo-crate whose disambiguator depends only on the rustc version, so
// that every crate agrees on it without a dependency (rustc
// mangle_internal_symbol). `rust_eh_personality` and the Apple
// availability symbols stay unmangled.
func MangleInternalSymbol(name string) string {
	switch name {
	case "rust_eh_personality", "__isPlatformVersionAtLeast", "__isOSVersionAtLeast":
		return name
	}
	b := make([]byte, 0, len(internalSymbolPrefix)+len(name)+8)
	b = append(b, internalSymbolPrefix...)
	b = appendIdent(b, name)
	return string(b)
}

// EhPersonalitySymbol returns the symbol of the EH personality function
// (rustc eh_personality_symbol).
func EhPersonalitySymbol() string { return MangleInternalSymbol("rust_eh_personality") }

// sipHash13x128 is rustc's SipHasher128 (SipHash-1-3 with 128-bit output)
// over msg with zero keys, as StableHasher computes it for a single
// `write` of msg.
func sipHash13x128(msg []byte) (uint64, uint64) {
	v0 := uint64(0x736f6d6570736575)
	v1 := uint64(0x646f72616e646f6d) ^ 0xee
	v2 := uint64(0x6c7967656e657261)
	v3 := uint64(0x7465646279746573)
	round := func() {
		v0 += v1
		v1 = bits.RotateLeft64(v1, 13)
		v1 ^= v0
		v0 = bits.RotateLeft64(v0, 32)
		v2 += v3
		v3 = bits.RotateLeft64(v3, 16)
		v3 ^= v2
		v0 += v3
		v3 = bits.RotateLeft64(v3, 21)
		v3 ^= v0
		v2 += v1
		v1 = bits.RotateLeft64(v1, 17)
		v1 ^= v2
		v2 = bits.RotateLeft64(v2, 32)
	}
	n := len(msg)
	i := 0
	for ; i+8 <= n; i += 8 {
		m := binary.LittleEndian.Uint64(msg[i:])
		v3 ^= m
		round()
		v0 ^= m
	}
	var tail uint64
	for j := n - 1; j >= i; j-- {
		tail = tail<<8 | uint64(msg[j])
	}
	b := uint64(n)<<56 | tail
	v3 ^= b
	round()
	v0 ^= b
	v2 ^= 0xee
	round()
	round()
	round()
	h1 := v0 ^ v1 ^ v2 ^ v3
	v1 ^= 0xdd
	round()
	round()
	round()
	h2 := v0 ^ v1 ^ v2 ^ v3
	return h1, h2
}
