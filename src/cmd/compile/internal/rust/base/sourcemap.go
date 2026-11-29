package base

import (
	"crypto/sha256"
	"fmt"
	"os"
	"sort"
	"sync"
	"unicode/utf8"
)

// SourceFile is one file (or synthetic buffer) registered in a [SourceMap].
type SourceFile struct {
	// Path is the absolute path, or a pseudo-name such as "<macro expansion>".
	Path string
	// Name is the file name as rustc would print it (`file!()`, panic
	// locations, span strings in dumps): the crate root as given on the
	// command line, module files joined onto it, path remapping applied.
	// It equals Path when no separate name was given.
	Name string
	// Src is the file content. It must not be modified after registration.
	// It is nil for a file imported from metadata (see [SourceFile.Source]).
	Src []byte
	// Start is the global position of the file's first byte; the file covers
	// [Start, Start+Len()].
	Start Pos
	// Krate is the crate the file belongs to.
	Krate CrateNum
	// Edition is the edition the file's tokens are interpreted under.
	Edition Edition

	// imported files have no Src; size, lines, mbc and hash come from
	// metadata.
	imported bool
	size     uint32

	lineOnce sync.Once
	lines    []Pos // global position of the start of each line

	mbcOnce sync.Once
	mbc     []MultiByteChar

	nncOnce sync.Once
	nnc     []NonNarrowChar

	hashOnce sync.Once
	hash     [32]byte

	srcOnce sync.Once
	src     []byte // text of an imported file, if it could be read back
}

// MultiByteChar is a character encoded in more than one byte in UTF-8, at
// file-relative byte offset Pos. Imported files use the list to turn byte
// columns into character columns without their text.
type MultiByteChar struct {
	Pos   uint32
	Bytes uint8
}

// NonNarrowChar is a character whose display width ([CharWidth]) is not 1
// (tab, wide, zero-width), at file-relative byte offset Pos. Imported files
// use the list to compute display columns without their text.
type NonNarrowChar struct {
	Pos   uint32
	Width uint8
}

// Len returns the length of the file in bytes.
func (f *SourceFile) Len() int {
	if f.imported {
		return int(f.size)
	}
	return len(f.Src)
}

// End is the position one past the last byte of the file.
func (f *SourceFile) End() Pos { return f.Start + Pos(f.Len()) }

// IsImported reports whether f was registered from metadata by
// [SourceMap.AddImportedFile] rather than read as source.
func (f *SourceFile) IsImported() bool { return f.imported }

// Source returns the text of f. For an imported file it is read back from
// f.Path on first use and returned only if its length and content hash
// match the metadata; otherwise (file moved or edited) it is nil and
// consumers of source text must degrade.
func (f *SourceFile) Source() []byte {
	if !f.imported {
		return f.Src
	}
	f.srcOnce.Do(func() {
		b, err := os.ReadFile(f.Path)
		if err == nil && len(b) == int(f.size) && sha256.Sum256(b) == f.hash {
			f.src = b
		}
	})
	return f.src
}

// Text returns the source text covered by sp, which must lie inside f, or
// "" if the text of an imported file is unavailable.
func (f *SourceFile) Text(sp Span) string {
	src := f.Source()
	if src == nil {
		return ""
	}
	return string(src[sp.Lo-f.Start : sp.Hi-f.Start])
}

// ContentHash returns the SHA-256 of the file content.
func (f *SourceFile) ContentHash() [32]byte {
	f.hashOnce.Do(func() { f.hash = sha256.Sum256(f.Src) })
	return f.hash
}

func (f *SourceFile) lineStarts() []Pos {
	f.lineOnce.Do(func() {
		f.lines = append(f.lines, f.Start)
		for i, b := range f.Src {
			if b == '\n' {
				f.lines = append(f.lines, f.Start+Pos(i)+1)
			}
		}
	})
	return f.lines
}

// LineStarts returns the file-relative byte offset of the start of every
// line; the first is 0.
func (f *SourceFile) LineStarts() []uint32 {
	ls := f.lineStarts()
	out := make([]uint32, len(ls))
	for i, p := range ls {
		out[i] = uint32(p - f.Start)
	}
	return out
}

// MultiByteChars returns the multi-byte UTF-8 characters of the file in
// position order.
func (f *SourceFile) MultiByteChars() []MultiByteChar {
	f.mbcOnce.Do(func() {
		src := f.Src
		for i := 0; i < len(src); {
			if src[i] < utf8.RuneSelf {
				i++
				continue
			}
			_, n := utf8.DecodeRune(src[i:])
			if n > 1 {
				f.mbc = append(f.mbc, MultiByteChar{Pos: uint32(i), Bytes: uint8(n)})
			}
			i += n
		}
	})
	return f.mbc
}

// NonNarrowChars returns the characters of the file whose display width is
// not 1, in position order.
func (f *SourceFile) NonNarrowChars() []NonNarrowChar {
	f.nncOnce.Do(func() {
		src := f.Src
		for i := 0; i < len(src); {
			r, n := rune(src[i]), 1
			if r >= utf8.RuneSelf {
				r, n = utf8.DecodeRune(src[i:])
			}
			if w := CharWidth(r); w != 1 {
				f.nnc = append(f.nnc, NonNarrowChar{Pos: uint32(i), Width: uint8(w)})
			}
			i += n
		}
	})
	return f.nnc
}

// DisplayCol returns the 1-based line and display column of p inside f:
// the sum of the [CharWidth] of the characters before p on its line, plus
// one (rustc's Loc.col_display + 1, used by `#[track_caller]` locations).
// It works for imported files without their text.
func (f *SourceFile) DisplayCol(p Pos) (line, col int) {
	line, ccol := f.CharLineCol(p)
	_, bcol := f.LineCol(p)
	start := uint32(p-f.Start) - uint32(bcol-1)
	end := uint32(p - f.Start)
	nnc := f.NonNarrowChars()
	i := sort.Search(len(nnc), func(i int) bool { return nnc[i].Pos >= start })
	col = ccol
	for ; i < len(nnc) && nnc[i].Pos < end; i++ {
		col += int(nnc[i].Width) - 1
	}
	return line, col
}

// LineCol returns the 1-based line and column (in bytes) of p inside f.
func (f *SourceFile) LineCol(p Pos) (line, col int) {
	ls := f.lineStarts()
	i := sort.Search(len(ls), func(i int) bool { return ls[i] > p }) - 1
	if i < 0 {
		i = 0
	}
	return i + 1, int(p-ls[i]) + 1
}

// CharLineCol returns the 1-based line and column (in characters, as
// rustc's `column!()`, panic locations and diagnostics count them) of p
// inside f. It works for imported files without their text.
func (f *SourceFile) CharLineCol(p Pos) (line, col int) {
	line, bcol := f.LineCol(p)
	start := uint32(p-f.Start) - uint32(bcol-1)
	end := uint32(p - f.Start)
	if !f.imported {
		return line, utf8.RuneCount(f.Src[start:end]) + 1
	}
	mbc := f.mbc
	i := sort.Search(len(mbc), func(i int) bool { return mbc[i].Pos >= start })
	col = bcol
	for ; i < len(mbc) && mbc[i].Pos+uint32(mbc[i].Bytes) <= end; i++ {
		col -= int(mbc[i].Bytes) - 1
	}
	return line, col
}

// ImportedFile describes a source file recorded in crate metadata.
type ImportedFile struct {
	// Name is the display name (path remapping applied), Path the absolute
	// path the text can be read back from.
	Name, Path string
	// Len is the file length in bytes.
	Len uint32
	// LineStarts are the file-relative offsets of the line starts (first 0).
	LineStarts []uint32
	// MultiByteChars are the multi-byte characters in position order.
	MultiByteChars []MultiByteChar
	// NonNarrowChars are the characters of display width other than 1.
	NonNarrowChars []NonNarrowChar
	// ContentHash is the SHA-256 of the file content.
	ContentHash [32]byte
	Edition     Edition
	Krate       CrateNum
}

// fileKey identifies a file for deduplicating imports.
type fileKey struct {
	krate CrateNum
	path  string
}

// SourceMap assigns every loaded file a disjoint range of global positions so
// that a [Span] needs no file id. It is safe for concurrent use.
//
// Position 0 is reserved for the dummy span; the first file starts at 1.
type SourceMap struct {
	mu    sync.RWMutex
	files []*SourceFile // sorted by Start
	next  Pos
	byKey map[fileKey]*SourceFile // first file registered per (crate, path)
}

// NewSourceMap returns an empty source map.
func NewSourceMap() *SourceMap { return &SourceMap{next: 1, byKey: map[fileKey]*SourceFile{}} }

// register appends f at the next free position; m.mu is held.
func (m *SourceMap) register(f *SourceFile) {
	f.Start = m.next
	// One spare position after each file keeps an end-of-file span of one
	// file distinct from the start of the next.
	m.next += Pos(f.Len()) + 1
	m.files = append(m.files, f)
	if m.byKey == nil {
		m.byKey = map[fileKey]*SourceFile{}
	}
	k := fileKey{f.Krate, f.Path}
	if m.byKey[k] == nil {
		m.byKey[k] = f
	}
}

// AddImportedFile registers a file known from crate metadata: it reserves
// its position range without text. A file of the same crate and path with
// the same length and content hash that is already registered (read as
// source, or imported through another crate's metadata) is returned
// instead, so every span into it decodes to the same positions.
func (m *SourceMap) AddImportedFile(imp ImportedFile) *SourceFile {
	if len(imp.LineStarts) == 0 || imp.LineStarts[0] != 0 {
		Bugf("AddImportedFile %s: line starts must begin with 0", imp.Path)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if f := m.byKey[fileKey{imp.Krate, imp.Path}]; f != nil && f.Len() == int(imp.Len) && f.ContentHash() == imp.ContentHash {
		return f
	}
	f := &SourceFile{Path: imp.Path, Name: imp.Name, Krate: imp.Krate, Edition: imp.Edition,
		imported: true, size: imp.Len, hash: imp.ContentHash, mbc: imp.MultiByteChars, nnc: imp.NonNarrowChars}
	m.register(f)
	lines := make([]Pos, len(imp.LineStarts))
	for i, l := range imp.LineStarts {
		lines[i] = f.Start + Pos(l)
	}
	f.lineOnce.Do(func() { f.lines = lines })
	f.hashOnce.Do(func() {})
	f.mbcOnce.Do(func() {})
	f.nncOnce.Do(func() {})
	return f
}

// AddFile registers src under path and returns its SourceFile.
func (m *SourceMap) AddFile(path string, src []byte, krate CrateNum, ed Edition) *SourceFile {
	return m.AddNamedFile(path, path, src, krate, ed)
}

// AddNamedFile is AddFile with a display name different from the path
// (see [SourceFile.Name]).
func (m *SourceMap) AddNamedFile(name, path string, src []byte, krate CrateNum, ed Edition) *SourceFile {
	m.mu.Lock()
	defer m.mu.Unlock()
	f := &SourceFile{Path: path, Name: name, Src: src, Krate: krate, Edition: ed}
	m.register(f)
	return f
}

// LoadFile reads path from disk and registers it.
//
// # Errors
//
// Returns the os.ReadFile error unchanged.
func (m *SourceMap) LoadFile(path string, krate CrateNum, ed Edition) (*SourceFile, error) {
	return m.LoadNamedFile(path, path, krate, ed)
}

// LoadNamedFile is LoadFile with a display name different from the path
// (see [SourceFile.Name]).
//
// # Errors
//
// Returns the os.ReadFile error unchanged.
func (m *SourceMap) LoadNamedFile(name, path string, krate CrateNum, ed Edition) (*SourceFile, error) {
	src, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return m.AddNamedFile(name, path, src, krate, ed), nil
}

// FileByPath returns the first registered file whose path is path, or nil.
// It scans all files: meant for debug output, not for hot paths.
func (m *SourceMap) FileByPath(path string) *SourceFile {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, f := range m.files {
		if f.Path == path {
			return f
		}
	}
	return nil
}

// File returns the file containing p, or nil for the dummy position.
func (m *SourceMap) File(p Pos) *SourceFile {
	m.mu.RLock()
	defer m.mu.RUnlock()
	i := sort.Search(len(m.files), func(i int) bool { return m.files[i].Start > p }) - 1
	if i < 0 || p > m.files[i].End() {
		return nil
	}
	return m.files[i]
}

// Text returns the source text covered by sp, or "" if sp is dummy or spans
// files.
func (m *SourceMap) Text(sp Span) string {
	f := m.File(sp.Lo)
	if f == nil || sp.Hi > f.End() || sp.Hi < sp.Lo {
		return ""
	}
	return f.Text(sp)
}

// Loc formats the start of sp as "path:line:col" for diagnostics.
func (m *SourceMap) Loc(sp Span) string {
	f := m.File(sp.Lo)
	if f == nil {
		return "<unknown>"
	}
	line, col := f.LineCol(sp.Lo)
	return fmt.Sprintf("%s:%d:%d", f.Name, line, col)
}
