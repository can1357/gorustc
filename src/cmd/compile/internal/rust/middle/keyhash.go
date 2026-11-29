package middle

import (
	"math/bits"
	"reflect"
	"unsafe"
)

// Sparse query tables hash keys that are plain memory (no padding,
// strings, interfaces or floats: integers, DefIds, interned pointers and
// structs and arrays of them) word by word, which is several times cheaper
// than maphash's generic hasher. Interned values are compared by pointer,
// so hashing pointer bits is exactly consistent with ==.

// plainMemory reports whether values of t are compared by == exactly as
// their memory bytes.
func plainMemory(t reflect.Type) bool {
	switch t.Kind() {
	case reflect.Bool, reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr,
		reflect.Pointer, reflect.UnsafePointer, reflect.Chan:
		return true
	case reflect.Array:
		return plainMemory(t.Elem())
	case reflect.Struct:
		var off uintptr
		for i := range t.NumField() {
			f := t.Field(i)
			if f.Name == "_" || f.Offset != off || !plainMemory(f.Type) {
				return false
			}
			off += f.Type.Size()
		}
		return off == t.Size()
	}
	return false
}

// memWords returns the number of 4-byte words of K when K is plain memory
// whose size is a multiple of 4 bytes (every structural query key), 0
// otherwise.
func memWords[K comparable]() int {
	t := reflect.TypeFor[K]()
	n := t.Size()
	if n == 0 || n%4 != 0 || !plainMemory(t) {
		return 0
	}
	return int(n / 4)
}

// memHash hashes words 4-byte words at p. Keys usually live in registers
// and are spilled with stores of their fields' sizes (as small as 4 bytes
// for DefId halves); 4-byte loads are forwarded from any such store, where
// 8-byte loads spanning two stores stall. Pairs of words are multiplied
// independently and rotated by position; the caller finalizes.
func memHash(p unsafe.Pointer, words int) uint64 {
	h := uint64(words)
	i := 0
	for ; i+1 < words; i += 2 {
		w := uint64(*(*uint32)(unsafe.Add(p, i*4))) | uint64(*(*uint32)(unsafe.Add(p, i*4+4)))<<32
		h ^= bits.RotateLeft64(w*0x9E3779B97F4A7C15, 9*i)
	}
	if i < words {
		h ^= uint64(*(*uint32)(unsafe.Add(p, i*4))) * 0xC2B2AE3D27D4EB4F
	}
	return h
}
