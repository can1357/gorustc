package linker

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"os"
	"strconv"
	"strings"
	"syscall"
)

var le = binary.LittleEndian

// mappedFile is an input file mapped read-only into memory.
type mappedFile struct {
	path string
	data []byte
	mmap bool
}

// openFile maps path into memory.
func openFile(path string) (*mappedFile, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	size := st.Size()
	if size == 0 {
		return &mappedFile{path: path}, nil
	}
	data, err := syscall.Mmap(int(f.Fd()), 0, int(size), syscall.PROT_READ, syscall.MAP_PRIVATE)
	if err != nil {
		buf := make([]byte, size)
		if _, err := f.ReadAt(buf, 0); err != nil {
			return nil, err
		}
		return &mappedFile{path: path, data: buf}, nil
	}
	return &mappedFile{path: path, data: data, mmap: true}, nil
}

func (m *mappedFile) close() {
	if m.mmap {
		syscall.Munmap(m.data)
		m.mmap = false
	}
	m.data = nil
}

// fileKind classifies the contents of an input file.
type fileKind int

const (
	kindUnknown fileKind = iota
	kindObject
	kindDSO
	kindArchive
	kindThinArchive
	kindScript
)

func classify(data []byte) fileKind {
	switch {
	case bytes.HasPrefix(data, []byte("!<arch>\n")):
		return kindArchive
	case bytes.HasPrefix(data, []byte("!<thin>\n")):
		return kindThinArchive
	case len(data) >= 64 && bytes.HasPrefix(data, []byte("\x7fELF")):
		switch le.Uint16(data[16:]) {
		case 1:
			return kindObject
		case 3:
			return kindDSO
		}
		return kindUnknown
	}
	if isText(data) {
		return kindScript
	}
	return kindUnknown
}

func isText(data []byte) bool {
	n := min(len(data), 512)
	for _, c := range data[:n] {
		if c < 0x20 && c != '\n' && c != '\r' && c != '\t' && c != '\f' {
			return false
		}
	}
	return n > 0
}

// archiveMember is one member of an `ar` archive.
type archiveMember struct {
	name string
	data []byte
}

// archive is a parsed `ar` archive: its members and its symbol index.
type archive struct {
	path     string
	members  []archiveMember
	byOffset map[int]int // header offset → member index
	symbols  []archiveSymbol
}

// archiveSymbol is one entry of an archive's symbol index.
type archiveSymbol struct {
	name   string
	member int
}

// parseArchive parses a regular (non-thin) GNU or BSD-less SysV archive.
func parseArchive(path string, data []byte) (*archive, error) {
	a := &archive{path: path, byOffset: map[int]int{}}
	var longNames []byte
	var index []byte
	off := 8
	for off+60 <= len(data) {
		hdr := data[off : off+60]
		if hdr[58] != '`' || hdr[59] != '\n' {
			return nil, fmt.Errorf("%s: malformed archive member header at offset %d", path, off)
		}
		size, err := strconv.Atoi(strings.TrimSpace(string(hdr[48:58])))
		if err != nil || off+60+size > len(data) {
			return nil, fmt.Errorf("%s: malformed archive member size at offset %d", path, off)
		}
		body := data[off+60 : off+60+size]
		name := strings.TrimRight(string(hdr[:16]), " ")
		switch {
		case name == "/" || name == "/SYM64/":
			index = body
			if name == "/SYM64/" {
				index = append([]byte{0}, body...) // marker: 64-bit index
			}
		case name == "//":
			longNames = body
		case strings.HasPrefix(name, "/") && len(name) > 1 && name[1] >= '0' && name[1] <= '9':
			n, err := strconv.Atoi(name[1:])
			if err != nil || n >= len(longNames) {
				return nil, fmt.Errorf("%s: bad long member name %q", path, name)
			}
			end := bytes.IndexByte(longNames[n:], '\n')
			if end < 0 {
				end = len(longNames) - n
			}
			name = strings.TrimSuffix(string(longNames[n:n+end]), "/")
			fallthrough
		default:
			name = strings.TrimSuffix(name, "/")
			a.byOffset[off] = len(a.members)
			a.members = append(a.members, archiveMember{name: name, data: body})
		}
		off += 60 + size
		off += off & 1
	}
	if index != nil {
		if err := a.parseIndex(index); err != nil {
			return nil, err
		}
	} else {
		for i, m := range a.members {
			if classify(m.data) != kindObject {
				continue
			}
			f, err := parseObject(path+"("+m.name+")", m.data, 0)
			if err != nil {
				return nil, err
			}
			for j := max(f.firstGlobal, 1); j < f.nsyms; j++ {
				raw := f.sym(j)
				if x := f.symShndx(j, raw); x != shnUndef {
					a.symbols = append(a.symbols, archiveSymbol{name: f.symName(raw), member: i})
				}
			}
		}
	}
	return a, nil
}

func (a *archive) parseIndex(idx []byte) error {
	wide := len(idx) > 0 && idx[0] == 0 && len(idx)%2 == 1
	if wide {
		idx = idx[1:]
	}
	be := binary.BigEndian
	var n, w int
	if wide {
		if len(idx) < 8 {
			return fmt.Errorf("%s: truncated symbol index", a.path)
		}
		n, w = int(be.Uint64(idx)), 8
	} else {
		if len(idx) < 4 {
			return fmt.Errorf("%s: truncated symbol index", a.path)
		}
		n, w = int(be.Uint32(idx)), 4
	}
	offs := idx[w:]
	if len(offs) < n*w {
		return fmt.Errorf("%s: truncated symbol index", a.path)
	}
	names := offs[n*w:]
	a.symbols = make([]archiveSymbol, 0, n)
	for i := range n {
		var o int
		if wide {
			o = int(be.Uint64(offs[i*8:]))
		} else {
			o = int(be.Uint32(offs[i*4:]))
		}
		end := bytes.IndexByte(names, 0)
		if end < 0 {
			return fmt.Errorf("%s: truncated symbol index names", a.path)
		}
		name := string(names[:end])
		names = names[end+1:]
		m, ok := a.byOffset[o]
		if !ok {
			return fmt.Errorf("%s: symbol index refers to offset %d, not a member", a.path, o)
		}
		a.symbols = append(a.symbols, archiveSymbol{name: name, member: m})
	}
	return nil
}

// scriptItem is an input named by a GNU linker script.
type scriptItem struct {
	path     string // file path, or library name for lib
	lib      bool   // "-lname"
	asNeeded bool
}

// parseScript parses the subset of the GNU ld script language used by
// system library stubs (libc.so, libm.so, libgcc_s.so): OUTPUT_FORMAT,
// GROUP, INPUT, AS_NEEDED, SEARCH_DIR-free file lists, and comments.
func parseScript(path string, data []byte) ([]scriptItem, error) {
	toks, err := scriptTokens(string(data))
	if err != nil {
		return nil, fmt.Errorf("%s: %v", path, err)
	}
	var out []scriptItem
	i := 0
	var list func(asNeeded bool) error
	list = func(asNeeded bool) error {
		if i >= len(toks) || toks[i] != "(" {
			return fmt.Errorf("%s: expected ( in linker script", path)
		}
		i++
		for i < len(toks) && toks[i] != ")" {
			t := toks[i]
			i++
			switch {
			case t == ",":
			case t == "AS_NEEDED":
				if err := list(true); err != nil {
					return err
				}
			case strings.HasPrefix(t, "-l"):
				out = append(out, scriptItem{path: t[2:], lib: true, asNeeded: asNeeded})
			default:
				out = append(out, scriptItem{path: t, asNeeded: asNeeded})
			}
		}
		if i >= len(toks) {
			return fmt.Errorf("%s: unterminated list in linker script", path)
		}
		i++
		return nil
	}
	for i < len(toks) {
		t := toks[i]
		i++
		switch t {
		case "GROUP", "INPUT":
			if err := list(false); err != nil {
				return nil, err
			}
		case "OUTPUT_FORMAT", "OUTPUT_ARCH":
			depth := 0
			for i < len(toks) {
				if toks[i] == "(" {
					depth++
				} else if toks[i] == ")" {
					depth--
					if depth == 0 {
						i++
						break
					}
				}
				i++
			}
		case ";":
		default:
			return nil, &UnsupportedError{Input: path, Feature: "linker script command " + t}
		}
	}
	return out, nil
}

func scriptTokens(s string) ([]string, error) {
	var toks []string
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f':
			i++
		case strings.HasPrefix(s[i:], "/*"):
			end := strings.Index(s[i+2:], "*/")
			if end < 0 {
				return nil, fmt.Errorf("unterminated comment")
			}
			i += end + 4
		case c == '(' || c == ')' || c == ',' || c == ';':
			toks = append(toks, string(c))
			i++
		case c == '"':
			end := strings.IndexByte(s[i+1:], '"')
			if end < 0 {
				return nil, fmt.Errorf("unterminated string")
			}
			toks = append(toks, s[i+1:i+1+end])
			i += end + 2
		default:
			j := i
			for j < len(s) && !strings.ContainsRune(" \t\n\r\f(),;\"", rune(s[j])) && !strings.HasPrefix(s[j:], "/*") {
				j++
			}
			toks = append(toks, s[i:j])
			i = j
		}
	}
	return toks, nil
}
