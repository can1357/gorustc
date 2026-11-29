package driver

import (
	"bytes"
	"fmt"
	"os"
	"slices"
	"strings"
	"syscall"

	"cmd/compile/internal/rust/session"
)

// WriteImageExports writes the export list of a library image: the
// sorted, distinct symbol names, one per line.
func WriteImageExports(path string, symbols []string) error {
	s := slices.Clone(symbols)
	slices.Sort(s)
	s = slices.Compact(s)
	var b bytes.Buffer
	for _, sym := range s {
		if sym == "" || strings.ContainsAny(sym, "\n") {
			return fmt.Errorf("image export list: invalid symbol name %q", sym)
		}
		b.WriteString(sym)
		b.WriteByte('\n')
	}
	return os.WriteFile(path, b.Bytes(), 0o666)
}

// ImageExports is a mapped export list (middle.ImageExports). Lookups
// binary-search the mapped bytes: opening costs one mmap, not a pass over
// the ≈10⁵ names.
type ImageExports struct {
	data []byte
}

// OpenImageExports maps the export list at path. The mapping lives as
// long as the process (the image directory is immutable).
func OpenImageExports(path string) (*ImageExports, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if st.Size() == 0 {
		return &ImageExports{}, nil
	}
	data, err := syscall.Mmap(int(f.Fd()), 0, int(st.Size()), syscall.PROT_READ, syscall.MAP_SHARED)
	if err != nil {
		return nil, fmt.Errorf("mapping %s: %v", path, err)
	}
	if data[len(data)-1] != '\n' {
		return nil, fmt.Errorf("%s: truncated export list", path)
	}
	return &ImageExports{data: data}, nil
}

// Defines reports whether the image exports symbol.
func (e *ImageExports) Defines(symbol string) bool {
	d := e.data
	lo, hi := 0, len(d) // invariant: lo and hi are line starts (or len)
	for lo < hi {
		mid := lo + (hi-lo)/2
		// Move mid to the start of its line.
		for mid > lo && d[mid-1] != '\n' {
			mid--
		}
		end := mid + bytes.IndexByte(d[mid:], '\n')
		switch c := compareBytesString(d[mid:end], symbol); {
		case c == 0:
			return true
		case c < 0:
			lo = end + 1
		default:
			hi = mid
		}
	}
	return false
}

func compareBytesString(b []byte, s string) int {
	n := min(len(b), len(s))
	for i := 0; i < n; i++ {
		if b[i] != s[i] {
			if b[i] < s[i] {
				return -1
			}
			return 1
		}
	}
	switch {
	case len(b) < len(s):
		return -1
	case len(b) > len(s):
		return 1
	}
	return 0
}

// imageLinkArgs are the extra link arguments of an artifact linked against
// the std image: the shared object itself (DT_NEEDED) and its directory as
// an absolute RUNPATH (test binaries run from any cwd find it). The
// in-process linker exports the artifact's definitions the image imports
// (allocator shim, panic runtime) by itself.
func imageLinkArgs(o *session.Options) []string {
	if o.LinkStd != session.LinkStdDynamic || o.StdImage == "" {
		return nil
	}
	dir := o.StdImage[:strings.LastIndexByte(o.StdImage, '/')]
	return []string{o.StdImage, "-Wl,-rpath," + dir, "-Wl,--enable-new-dtags"}
}
