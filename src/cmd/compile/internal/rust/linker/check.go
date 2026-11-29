package linker

import (
	"debug/elf"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// CheckLoadable verifies that the dynamic loader can start the executable
// or load the shared object at path: every DT_NEEDED library is found
// (through DT_RUNPATH/DT_RPATH, LD_LIBRARY_PATH and the system library
// directories), and every non-weak undefined dynamic symbol of path and of
// the non-system libraries it loads is defined by one of the loaded
// objects. System libraries are trusted to be complete.
//
// # Errors
//
// A *LinkError listing the missing libraries or the undefined symbols
// (Undefined names the object that refers to each), or an I/O error.
func CheckLoadable(path string) error {
	type loaded struct {
		path string
		dso  *dsoFile
		m    *mappedFile
	}
	var objs []*loaded
	defer func() {
		for _, o := range objs {
			o.m.close()
		}
	}()
	seen := map[string]bool{}
	var missing []string
	load := func(p string) (*loaded, []string, []string, error) {
		m, err := openFile(p)
		if err != nil {
			return nil, nil, nil, err
		}
		if classify(m.data) != kindDSO && !(len(m.data) >= 64 && le.Uint16(m.data[16:]) == uint16(elf.ET_EXEC)) {
			m.close()
			return nil, nil, nil, linkErrorf("%s is not a dynamically linked ELF file", p)
		}
		d, err := parseDSO(p, m.data, 0)
		if err != nil {
			m.close()
			return nil, nil, nil, err
		}
		needed, runpath := dynamicNeeds(d)
		o := &loaded{path: p, dso: d, m: m}
		objs = append(objs, o)
		return o, needed, runpath, nil
	}
	_, needed, runpath, err := load(path)
	if err != nil {
		return err
	}
	type want struct {
		name string
		dirs []string
	}
	expand := func(rp []string, origin string) []string {
		var out []string
		for _, d := range rp {
			out = append(out, strings.ReplaceAll(strings.ReplaceAll(d, "${ORIGIN}", origin), "$ORIGIN", origin))
		}
		return out
	}
	var queue []want
	for _, n := range needed {
		queue = append(queue, want{n, expand(runpath, filepath.Dir(path))})
	}
	sys := []string{"/lib64", "/usr/lib64", "/lib/x86_64-linux-gnu", "/usr/lib/x86_64-linux-gnu", "/lib", "/usr/lib"}
	ldPath := filepath.SplitList(os.Getenv("LD_LIBRARY_PATH"))
	for len(queue) > 0 {
		w := queue[0]
		queue = queue[1:]
		if seen[w.name] {
			continue
		}
		seen[w.name] = true
		found := ""
		if strings.Contains(w.name, "/") {
			found = w.name
		} else {
			for _, d := range append(append(append([]string(nil), w.dirs...), ldPath...), sys...) {
				if p := filepath.Join(d, w.name); fileExists(p) {
					found = p
					break
				}
			}
		}
		if found == "" {
			missing = append(missing, w.name)
			continue
		}
		_, n2, rp2, err := load(found)
		if err != nil {
			return err
		}
		for _, n := range n2 {
			queue = append(queue, want{n, expand(rp2, filepath.Dir(found))})
		}
	}
	if len(missing) > 0 {
		return linkErrorf("%s: cannot find needed libraries: %s", path, strings.Join(missing, ", "))
	}
	var undef []UndefinedRef
	for k, o := range objs {
		if k > 0 && systemLib(o.path) {
			continue
		}
		d := o.dso
		for _, i := range d.undefs {
			raw := d.dynsym[int(i)*24:]
			if elf.ST_BIND(raw[4]) == elf.STB_WEAK {
				continue
			}
			name := string(d.symName(int(i)))
			ok := false
			for _, x := range objs {
				if x.dso.lookup(name) != 0 || x.dso.lookupAny(name) {
					ok = true
					break
				}
			}
			if !ok {
				undef = append(undef, UndefinedRef{Symbol: name, Input: o.path})
			}
		}
	}
	if len(undef) > 0 {
		sort.Slice(undef, func(i, j int) bool {
			if undef[i].Symbol != undef[j].Symbol {
				return undef[i].Symbol < undef[j].Symbol
			}
			return undef[i].Input < undef[j].Input
		})
		var b strings.Builder
		for i, r := range undef {
			if i == 20 {
				fmt.Fprintf(&b, "\n>>> and %d more", len(undef)-i)
				break
			}
			if i > 0 {
				b.WriteByte('\n')
			}
			fmt.Fprintf(&b, "%s: undefined symbol %s (needed by %s)", path, r.Symbol, r.Input)
		}
		return &LinkError{Msg: b.String(), Undefined: undef}
	}
	return nil
}

// dynamicNeeds returns the DT_NEEDED names and the run path of d.
func dynamicNeeds(d *dsoFile) (needed, runpath []string) {
	data := d.data
	shoff := le.Uint64(data[0x28:])
	shnum := int(le.Uint16(data[0x3c:]))
	for i := 1; i < shnum; i++ {
		h := data[shoff+uint64(i)*64:]
		if elf.SectionType(le.Uint32(h[4:])) != elf.SHT_DYNAMIC {
			continue
		}
		off, size := le.Uint64(h[24:]), le.Uint64(h[32:])
		dyn := data[off : off+size]
		var rpath, run string
		for j := 0; j+16 <= len(dyn); j += 16 {
			tag := elf.DynTag(le.Uint64(dyn[j:]))
			val := uint32(le.Uint64(dyn[j+8:]))
			switch tag {
			case elf.DT_NULL:
				j = len(dyn)
			case elf.DT_NEEDED:
				needed = append(needed, cstring(d.dynstr, val))
			case elf.DT_RUNPATH:
				run = cstring(d.dynstr, val)
			case elf.DT_RPATH:
				rpath = cstring(d.dynstr, val)
			}
		}
		if run == "" {
			run = rpath
		}
		if run != "" {
			runpath = strings.Split(run, ":")
		}
	}
	return needed, runpath
}

// lookupAny reports whether d defines name in any version (a versioned
// reference may bind to a non-default version).
func (d *dsoFile) lookupAny(name string) bool {
	n := len(d.dynsym) / 24
	for i := 1; i < n; i++ {
		raw := d.dynsym[i*24:]
		if le.Uint16(raw[6:]) != shnUndef && string(d.symName(i)) == name {
			return true
		}
	}
	return false
}
