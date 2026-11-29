//go:build !linux

package cache

import "syscall"

// allocate sizes the file to size bytes.
func allocate(fd int, size int64) error {
	return syscall.Ftruncate(fd, size)
}
