//go:build unix

package incr

import (
	"os"
	"syscall"
)

// lockFile takes f's exclusive lock without blocking.
func lockFile(f *os.File) error {
	return syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
}

// mapFile maps the first size bytes of f read-only (nil for an empty
// file).
func mapFile(f *os.File, size int64) ([]byte, error) {
	if size == 0 {
		return nil, nil
	}
	return syscall.Mmap(int(f.Fd()), 0, int(size), syscall.PROT_READ, syscall.MAP_SHARED)
}

func unmapFile(b []byte) {
	if b != nil {
		syscall.Munmap(b)
	}
}
