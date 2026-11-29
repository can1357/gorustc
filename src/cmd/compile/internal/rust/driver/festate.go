package driver

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"syscall"

	"cmd/compile/internal/rust/session"
)

// Front-end state (frontend-design §2.C, §3.1; work package F2c): the
// driver's part. The state file of a root crate lives beside its output,
// one per (crate, option set); its header and per-file records decide
// which front-end path the next compile takes:
//   - (iii) skeleton path: options or a dependency's interface changed, a
//     file was removed, or a changed file's skeleton hash differs;
//   - (ii) body-only path: only bodies changed;
//   - no change: the state is reused as is.
//
// The state's encoding and loading belong to metadata (F2b); the types
// below mirror metadata.FileRecord until that lands.

// feFileRecord is one source file of the state (metadata.FileRecord).
type feFileRecord struct {
	Path                string // absolute, not remapped
	Name                string // display name (remapped)
	Size, MtimeNs       int64
	Inode               uint64
	ContentHash         [32]byte // sha256
	SkeletonHash        [16]byte
	FirstStub, NumStubs uint32
}

// FileChange is a file of the state whose contents changed (or which is
// gone) since the state was written.
type FileChange struct {
	// Index is the file's position in the state's file list.
	Index int
	Path  string
	// Removed is set when the file no longer exists: always a skeleton
	// change (the module tree changed).
	Removed bool
	// ContentHash is the new content hash (zero when Removed).
	ContentHash [32]byte
}

// ChangeSet is what changed in a root crate since its front-end state
// was written.
type ChangeSet struct {
	Files []FileChange
	// SkeletonChanged forces the skeleton path; Reason says why.
	SkeletonChanged bool
	Reason          string
}

// frontEndStatePath returns the state file of root for the option set
// optsHash: <outDir>/<crate>-<stable id>-<options hash>.gfe.
func frontEndStatePath(outDir string, root *session.Crate, optsHash [32]byte) string {
	return filepath.Join(outDir, fmt.Sprintf("%s-%016x-%s.gfe", root.Name, root.StableID, hex.EncodeToString(optsHash[:6])))
}

// frontEndOptionsHash hashes everything outside the crate's files and its
// dependencies' interfaces that the front end's result depends on: the
// compiler build, the crate's identity, edition, crate types and --test,
// its cfg set (target, features, `-C` switches that set cfgs), path
// remapping (spans' file names), and every `-Z` flag but those known not
// to reach the front end.
func frontEndOptionsHash(sess *session.Session) [32]byte {
	root := sess.Graph.Crates[sess.Graph.Root]
	h := sha256.New()
	var b [8]byte
	num := func(v uint64) {
		binary.LittleEndian.PutUint64(b[:], v)
		h.Write(b[:])
	}
	str := func(s string) {
		num(uint64(len(s)))
		io.WriteString(h, s)
	}
	str("gorustc-fe-options-v1")
	h.Write(sess.BuildID[:])
	str(root.Name)
	num(root.StableID)
	num(uint64(root.Edition))
	num(uint64(len(root.Types)))
	for _, t := range root.Types {
		num(uint64(t))
	}
	if root.Test {
		num(1)
	} else {
		num(0)
	}
	cfgs := root.Cfg.Atoms()
	sort.Slice(cfgs, func(i, j int) bool {
		if cfgs[i].Name != cfgs[j].Name {
			return cfgs[i].Name < cfgs[j].Name
		}
		return cfgs[i].Value < cfgs[j].Value
	})
	num(uint64(len(cfgs)))
	for _, c := range cfgs {
		str(c.Name)
		if c.HasValue {
			num(1)
			str(c.Value)
		} else {
			num(0)
		}
	}
	num(uint64(len(root.RemapPathPrefix)))
	for _, r := range root.RemapPathPrefix {
		str(r.From)
		str(r.To)
	}
	str(root.RemapPathScope)
	names := make([]string, 0, len(sess.Opts.ZFlags))
	for n := range sess.Opts.ZFlags {
		if !zFlagOutsideFrontEnd(n) {
			names = append(names, n)
		}
	}
	sort.Strings(names)
	for _, n := range names {
		str(n)
		str(sess.Opts.ZFlags[n])
	}
	var out [32]byte
	h.Sum(out[:0])
	return out
}

// zFlagOutsideFrontEnd reports whether `-Z name` cannot change the front
// end's result. Unknown flags count (a needless skeleton re-run, never a
// wrong reuse).
func zFlagOutsideFrontEnd(name string) bool {
	if zFlagOutsideCacheKey(name) {
		return true
	}
	switch name {
	case "gorustc-fe-state", "gorustc-link", "gorustc-ssa-opt", "share-generics",
		"mir-opt-level", "mir-enable-passes", "inline-mir", "inline-mir-threshold",
		"inline-mir-hint-threshold", "cross-crate-inline-threshold", "panic-abort-tests":
		return true
	}
	return false
}

// feStateDep is a dependency recorded in the state header.
type feStateDep struct {
	StableCrateID uint64
	InterfaceHash [32]byte
}

// checkFrontEndHeader compares the state header's option hash and
// dependency interface hashes with the current compile's; any difference
// means the skeleton path, with the reason.
func checkFrontEndHeader(stateOpts, opts [32]byte, stateDeps []feStateDep, g *session.Graph) (ok bool, reason string) {
	if stateOpts != opts {
		return false, "compile options changed"
	}
	cur := map[uint64]*session.Crate{}
	root := g.Crates[g.Root]
	for _, x := range root.Externs {
		c := g.Crates[x.Crate]
		cur[c.StableID] = c
	}
	if len(cur) != len(stateDeps) {
		return false, "the set of dependencies changed"
	}
	for _, d := range stateDeps {
		c := cur[d.StableCrateID]
		if c == nil {
			return false, fmt.Sprintf("dependency %x is gone", d.StableCrateID)
		}
		if c.InterfaceHash != d.InterfaceHash || c.InterfaceHash == ([32]byte{}) {
			return false, fmt.Sprintf("the interface of dependency `%s` changed", c.Name)
		}
	}
	return true, ""
}

// detectFileChanges stats every file of the state and hashes those whose
// (size, mtime, inode) differ from the record; a file whose contents are
// unchanged is not reported. A removed file sets SkeletonChanged.
func detectFileChanges(files []feFileRecord) (ChangeSet, error) {
	var cs ChangeSet
	for i := range files {
		f := &files[i]
		var st syscall.Stat_t
		if err := syscall.Stat(f.Path, &st); err != nil {
			if os.IsNotExist(err) {
				cs.Files = append(cs.Files, FileChange{Index: i, Path: f.Path, Removed: true})
				if !cs.SkeletonChanged {
					cs.SkeletonChanged, cs.Reason = true, "file "+f.Name+" was removed"
				}
				continue
			}
			return cs, fmt.Errorf("front-end state: %v", err)
		}
		if st.Size == f.Size && st.Mtim.Nano() == f.MtimeNs && st.Ino == f.Inode {
			continue
		}
		data, err := os.ReadFile(f.Path)
		if err != nil {
			return cs, fmt.Errorf("front-end state: %v", err)
		}
		sum := sha256.Sum256(data)
		if sum == f.ContentHash {
			continue // touched, not changed
		}
		cs.Files = append(cs.Files, FileChange{Index: i, Path: f.Path, ContentHash: sum})
	}
	return cs, nil
}

// frontEndPath is the front-end path of a compile with state.
type frontEndPath uint8

const (
	feUnchanged frontEndPath = iota // nothing changed: reuse the state
	feBodyOnly                      // (ii) only bodies changed
	feSkeleton                      // (iii) re-run the skeleton
)

func (p frontEndPath) String() string {
	return [...]string{"unchanged", "body-only", "skeleton"}[p]
}

// chooseFrontEndPath decides between the paths for cs: skeletonHash
// returns the new skeleton hash of a changed file (F2d computes it from
// the re-lexed file); a file whose skeleton hash differs from the record
// is a skeleton edit.
func chooseFrontEndPath(cs *ChangeSet, files []feFileRecord, skeletonHash func(FileChange) ([16]byte, error)) (frontEndPath, error) {
	if cs.SkeletonChanged {
		return feSkeleton, nil
	}
	if len(cs.Files) == 0 {
		return feUnchanged, nil
	}
	for _, fc := range cs.Files {
		h, err := skeletonHash(fc)
		if err != nil {
			return 0, err
		}
		if h != files[fc.Index].SkeletonHash {
			cs.SkeletonChanged, cs.Reason = true, "item-level change in "+files[fc.Index].Name
			return feSkeleton, nil
		}
	}
	return feBodyOnly, nil
}

// maxStateSegments bounds the appended segments of a state file; at the
// bound, or when the changed owners are a large part of the crate, the
// state is rewritten in full (a full write also drops tombstones).
const maxStateSegments = 16

// appendStateSegment decides between appending a segment with the changed
// owners and rewriting the state: segments are cheap while few, small and
// after a body-only path (a skeleton path renumbers definitions).
func appendStateSegment(path frontEndPath, segments, changedOwners, totalOwners int) bool {
	return path == feBodyOnly && segments < maxStateSegments && changedOwners*8 <= totalOwners
}

// frontEndVerifyMismatch formats a GORUSTC_FE_VERIFY mismatch: the first
// differing line of the from-scratch and the reused renderings.
func frontEndVerifyMismatch(what string, scratch, reused []byte) error {
	if bytes.Equal(scratch, reused) {
		return nil
	}
	a, b := bytes.Split(scratch, []byte("\n")), bytes.Split(reused, []byte("\n"))
	i := 0
	for i < len(a) && i < len(b) && bytes.Equal(a[i], b[i]) {
		i++
	}
	line := func(ls [][]byte) string {
		if i < len(ls) {
			return strconv.Quote(string(ls[i]))
		}
		return "<end>"
	}
	return fmt.Errorf("GORUSTC_FE_VERIFY: %s differs at line %d: from scratch %s, reused %s", what, i+1, line(a), line(b))
}
