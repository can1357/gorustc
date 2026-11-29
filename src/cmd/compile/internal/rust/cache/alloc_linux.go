package cache

import "syscall"

// allocate sizes the file to size bytes with its blocks reserved, so that
// writes through a shared mapping cannot fault on a full disk.
func allocate(fd int, size int64) error {
	err := syscall.Fallocate(fd, 0, 0, size)
	if err == syscall.EOPNOTSUPP {
		err = syscall.Ftruncate(fd, size)
	}
	return err
}
