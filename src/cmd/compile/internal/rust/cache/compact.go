package cache

import (
	"cmp"
	"encoding/binary"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// ErrClosed is returned by Compact on a closed store.
var ErrClosed = errors.New("cache: store is closed")

// Compact rewrites the current generation into a new one holding the most
// recently used entries that fit the budget (all of them if the store is
// within its budget, else half the budget's worth), with an index sized for
// them, and deletes the old generations no process uses any more.
// Concurrent readers and writers in other processes keep working: readers
// keep reading the old generation's files (which are deleted only after
// every process has left them), writers move to the new generation at their
// next Put. Puts made to the old generation while the compaction runs are
// lost. If another process is compacting, Compact returns nil at once.
//
// # Errors
//
// Compact returns ErrClosed after Close, or an [*Error] if the new
// generation cannot be written; the old one then stays current.
func (s *Store) Compact() error {
	g := s.gen.Load()
	if g == nil {
		return ErrClosed
	}
	return s.compact(g)
}

type liveEntry struct {
	key   Key
	val   []byte
	stamp uint32
}

func (s *Store) compact(g *gen) error {
	lfd, err := lockDir(s.dir, false)
	if err != nil {
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil
		}
		return err
	}
	defer syscall.Close(lfd)
	if name, err := os.Readlink(filepath.Join(s.dir, currentLink)); err != nil || name != g.name {
		return nil
	}

	ents := make([]liveEntry, 0, min(g.countP.Load(), g.mask+1))
	var total int64
	for i := range g.words {
		w := g.words[i].Load()
		if w == 0 {
			continue
		}
		k, ok := g.headerKey(w)
		if !ok {
			continue
		}
		v, st := g.fetch(w, &k, true)
		if st != fetchOK {
			continue
		}
		ents = append(ents, liveEntry{key: k, val: v, stamp: g.stamps[i].Load()})
		total += entryHeaderSize + int64(len(v))
	}
	slices.SortFunc(ents, func(a, b liveEntry) int { return cmp.Compare(b.stamp, a.stamp) })
	target := s.opts.MaxBytes
	if total > target {
		target /= 2
	}
	var kept int64
	for i, e := range ents {
		sz := entryHeaderSize + int64(len(e.val))
		if kept+sz > target {
			ents = ents[:i]
			break
		}
		kept += sz
	}

	log2 := uint32(minSlotsLog2)
	for log2 < maxSlotsLog2 && uint64(1)<<log2 < 2*uint64(len(ents)) {
		log2++
	}
	ng, err := createGen(s.dir, maxGenNum(s.dir)+1, log2, g.epochP.Load())
	if err != nil {
		return err
	}
	if err := fill(ng, ents); err != nil {
		ng.release()
		os.RemoveAll(ng.dir)
		return err
	}
	if err := publishGen(s.dir, ng); err != nil {
		ng.release()
		os.RemoveAll(ng.dir)
		return err
	}
	ng.epoch = uint32(ng.epochP.Add(1))
	g.sealedP.Store(1)

	s.mu.Lock()
	s.gens = append(s.gens, ng)
	s.gen.Store(ng)
	if g.fd >= 0 {
		// Drop the shared lock explicitly: the mapping, which stays for lookups
		// in flight, keeps the open file and with it the flock alive.
		flock(g.fd, syscall.LOCK_UN)
		syscall.Close(g.fd)
		g.fd = -1
	}
	s.mu.Unlock()
	s.full.Store(false)
	sweep(s.dir, ng.name)
	return nil
}

// fill writes ents (newest first) into fresh segments of the unpublished
// generation ng and indexes them; for duplicate keys the first one wins.
func fill(ng *gen, ents []liveEntry) error {
	var (
		seg   uint64
		fd    = -1
		off   int64
		buf   = make([]byte, 0, 4<<20)
		bytes uint64
		count uint64
	)
	flush := func() error {
		if len(buf) == 0 {
			return nil
		}
		err := writeFull(fd, buf, off-int64(len(buf)))
		buf = buf[:0]
		return err
	}
	open := func() error {
		if fd >= 0 {
			if err := flush(); err != nil {
				return err
			}
			syscall.Close(fd)
		}
		seg++
		path := filepath.Join(ng.dir, segName(seg))
		var err error
		if fd, err = syscall.Open(path, syscall.O_RDWR|syscall.O_CREAT|syscall.O_EXCL|syscall.O_CLOEXEC, 0o644); err != nil {
			fd = -1
			return &Error{Op: "create", Path: path, Err: err}
		}
		buf = append(buf, segMagic...)
		buf = binary.LittleEndian.AppendUint64(buf, ng.num)
		off = segHeaderSize
		bytes += segHeaderSize
		return nil
	}
	defer func() {
		if fd >= 0 {
			syscall.Close(fd)
		}
	}()
	seen := make(map[Key]struct{}, len(ents))
	for i := range ents {
		e := &ents[i]
		if _, dup := seen[e.key]; dup {
			continue
		}
		seen[e.key] = struct{}{}
		sz := entryHeaderSize + int64(len(e.val))
		if fd < 0 || off+sz > segCap {
			if err := open(); err != nil {
				return err
			}
		}
		if len(buf)+int(sz) > cap(buf) {
			if err := flush(); err != nil {
				return err
			}
		}
		at := off
		var hdr [entryHeaderSize]byte
		binary.LittleEndian.PutUint32(hdr[4:], uint32(len(e.val)))
		copy(hdr[8:], e.key[:])
		binary.LittleEndian.PutUint32(hdr[0:], entrySum(hdr[4:], e.val))
		if int(sz) > cap(buf) {
			if err := writeFull(fd, hdr[:], at); err != nil {
				return &Error{Op: "write", Path: ng.dir, Err: err}
			}
			if err := writeFull(fd, e.val, at+entryHeaderSize); err != nil {
				return &Error{Op: "write", Path: ng.dir, Err: err}
			}
		} else {
			buf = append(append(buf, hdr[:]...), e.val...)
		}
		off += sz
		bytes += uint64(sz)

		h := binary.LittleEndian.Uint64(e.key[:8])
		word := (h>>tagShift)<<tagShift | seg<<offBits | uint64(at)
		j := h & ng.mask
		for ng.words[j].Load() != 0 {
			j = (j + 1) & ng.mask
		}
		ng.words[j].Store(word)
		ng.stamps[j].Store(e.stamp)
		count++
	}
	if fd >= 0 {
		if err := flush(); err != nil {
			return &Error{Op: "write", Path: ng.dir, Err: err}
		}
	}
	ng.nextSegP.Store(seg + 1)
	ng.countP.Store(count)
	ng.bytesP.Store(bytes)
	return nil
}

// CompactArg is the hidden first argument with which [Store.Close] starts
// the running executable as a compaction helper. The executable's main must
// check for it before any other work and then call [RunCompactHelper] with
// the remaining arguments.
const CompactArg = "--gorustc-cache-compact"

// spawnCompactor starts the detached compaction helper for generation g
// unless another process is compacting already.
func (s *Store) spawnCompactor(g *gen) error {
	lfd, err := lockDir(s.dir, false)
	if err != nil {
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil
		}
		return err
	}
	syscall.Close(lfd)
	exe, err := os.Executable()
	if err != nil {
		return &Error{Op: "executable", Path: s.dir, Err: err}
	}
	cmd := exec.Command(exe, CompactArg, s.dir, g.name, strconv.FormatInt(s.opts.MaxBytes, 10))
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return &Error{Op: "start compaction helper", Path: exe, Err: err}
	}
	return cmd.Process.Release()
}

// RunCompactHelper is the body of the compaction helper process; args are
// the arguments after [CompactArg]: store directory, generation to compact
// and size budget. It lowers its priority, compacts the generation if it is
// still current, and then keeps sweeping for a few seconds so that the old
// generation is deleted as soon as the processes still using it (its
// spawner among them) have exited.
//
// # Errors
//
// RunCompactHelper fails with an [*Error] on malformed arguments or a
// failed compaction.
func RunCompactHelper(args []string) error {
	if len(args) != 3 {
		return &Error{Op: "compact helper", Path: strings.Join(args, " "), Err: syscall.EINVAL}
	}
	dir, name := args[0], args[1]
	maxBytes, err := strconv.ParseInt(args[2], 10, 64)
	if err != nil {
		return &Error{Op: "compact helper", Path: dir, Err: err}
	}
	syscall.Setpriority(syscall.PRIO_PROCESS, 0, 10)
	s, err := OpenWith(dir, Options{MaxBytes: maxBytes, Compaction: CompactNever})
	if err != nil {
		return err
	}
	defer s.Close()
	g := s.gen.Load()
	if g.name != name {
		return nil
	}
	if err := s.compact(g); err != nil {
		return err
	}
	for range 50 {
		time.Sleep(100 * time.Millisecond)
		lfd, err := lockDir(dir, false)
		if err != nil {
			continue
		}
		cur, err := os.Readlink(filepath.Join(dir, currentLink))
		left := 1
		if err == nil {
			left = sweep(dir, cur)
		}
		syscall.Close(lfd)
		if left == 0 {
			break
		}
	}
	return nil
}
