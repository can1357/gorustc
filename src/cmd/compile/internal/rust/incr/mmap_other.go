//go:build !unix

package incr

import (
	"io"
	"os"
)

// lockFile is a no-op where flock is unavailable.
func lockFile(*os.File) error { return nil }

// mapFile reads the first size bytes of f.
func mapFile(f *os.File, size int64) ([]byte, error) {
	b := make([]byte, size)
	_, err := io.ReadFull(io.NewSectionReader(f, 0, size), b)
	return b, err
}

func unmapFile([]byte) {}
