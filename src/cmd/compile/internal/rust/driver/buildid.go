package driver

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"syscall"

	"cmd/compile/internal/rust/base"
)

// CacheDir returns the per-user gorustc cache directory for sub, creating
// it: ${XDG_CACHE_HOME:-$HOME/.cache}/gorustc/<sub>. Build ids, the sysroot
// metadata and per-function caches live there.
func CacheDir(sub string) (string, error) {
	root := os.Getenv("XDG_CACHE_HOME")
	if root == "" || !filepath.IsAbs(root) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("gorustc: no cache directory: %v", err)
		}
		root = filepath.Join(home, ".cache")
	}
	dir := filepath.Join(root, "gorustc", sub)
	if err := os.MkdirAll(dir, 0o777); err != nil {
		return "", fmt.Errorf("gorustc: creating cache directory: %v", err)
	}
	return dir, nil
}

var buildID struct {
	once sync.Once
	id   [32]byte
}

// BuildID returns the compiler build id: the SHA-256 of the running gorustc
// executable. Metadata and caches record it, and `-vV` prints it so that
// cargo's rustc fingerprint (and with it every unit) changes whenever the
// compiler binary does.
//
// Hashing a ~50 MB executable costs tens of milliseconds and cargo runs
// `-vV` often, so the result is memoized in CacheDir("buildid") under the
// executable's (device, inode, size, mtime); a rebuilt binary has a new
// mtime or inode and is hashed again. Cache failures only cost the rehash.
func BuildID() [32]byte {
	buildID.once.Do(func() {
		exe, err := os.Executable()
		if err != nil {
			base.Bugf("gorustc: locating own executable: %v", err)
		}
		id, err := computeBuildID(exe)
		if err != nil {
			base.Bugf("gorustc: computing build id: %v", err)
		}
		buildID.id = id
	})
	return buildID.id
}

// computeBuildID hashes the file at path, consulting and filling the
// memo in CacheDir("buildid").
func computeBuildID(path string) ([32]byte, error) {
	var id [32]byte
	f, err := os.Open(path)
	if err != nil {
		return id, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return id, err
	}
	memo := ""
	if sys, ok := st.Sys().(*syscall.Stat_t); ok {
		if dir, err := CacheDir("buildid"); err == nil {
			memo = filepath.Join(dir, fmt.Sprintf("%x-%x-%x-%x", sys.Dev, sys.Ino, st.Size(), st.ModTime().UnixNano()))
			if b, err := os.ReadFile(memo); err == nil && len(b) == 2*len(id) {
				if _, err := hex.Decode(id[:], b); err == nil {
					return id, nil
				}
			}
		}
	}
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return id, err
	}
	copy(id[:], h.Sum(nil))
	if memo != "" {
		writeFileAtomic(memo, []byte(hex.EncodeToString(id[:])))
	}
	return id, nil
}
