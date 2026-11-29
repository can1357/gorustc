// Package linker is gorustc's in-process x86-64 ELF linker: it turns
// gorustc's relocatable objects plus the C runtime, static archives and
// shared libraries of the link line into a dynamically linked PIE
// executable or shared object, so that producing an artifact does not run
// `cc` and a system linker (rustc spends about half of a hello-world build
// in its linker).
//
// The input is the command line the driver would pass to `cc` (see
// [Config]); it is interpreted with the C compiler driver's defaults (start
// files, default libraries, dynamic linker) and GNU ld's semantics for the
// options rustc and build scripts use. Anything outside the supported
// subset is reported as an [*UnsupportedError] so the driver can run the
// external linker instead, visibly.
//
// # Design
//
// The linker is modelled on mold rather than built on the fork's Go linker
// (cmd/link). cmd/link's ELF loader (loadelf) exists to absorb cgo host
// objects into Go's own symbol model: it does not read shared libraries
// (dynamic imports come from cgo pragmas), handles no symbol versioning,
// COMDAT groups, archive semantics as ld implements them, version scripts,
// TLS general/local-dynamic models or input .eh_frame (it drops host unwind
// tables), and its output layout is organized around Go runtime metadata.
// Adapting it would mean replacing most of it while carrying its loader's
// per-symbol overhead. A focused linker is smaller and faster: inputs are
// memory-mapped and sections and relocations are used in place; symbols
// are resolved by name once (shared libraries are queried through their
// own hash tables instead of being loaded into the symbol table);
// sections are kept per input and copied into a memory-mapped output where
// relocations are applied in parallel.
//
// Resolution follows ld with every archive in one implicit group (as
// lld and mold do): a strong undefined reference extracts the archive
// member defining it unless an earlier shared library defines it, an
// object's definition always beats a shared library's, the first COMDAT
// group of a signature wins, and unversioned references bind to the
// default version of a shared library symbol. Section liveness
// (--gc-sections) starts from the entry point, exported symbols and the
// init/fini/note sections, and follows relocations and the unwind and
// LSDA references of live functions.
package linker

import (
	"errors"
	"fmt"
	"os"
	"time"

	"cmd/compile/internal/rust/backend"
)

// Config describes one link.
type Config struct {
	// Args is the C compiler driver command line without the program
	// name: objects, archives, `-l`/`-L`, `-Wl,` linker options, `-o`,
	// `-pie`/`-no-pie`/`-shared`, `-nodefaultlibs`, user link arguments,
	// in the order the driver builds them for `cc`.
	Args []string
	// Dir is the directory relative paths in Args are resolved against;
	// empty means the process's working directory.
	Dir string
	// Incremental keeps link state next to the output
	// (`<output>.gorustc-link`) and reserves slack in the output, so that
	// the next link of the same command line patches the previous output
	// in place, rewriting only what changed. Without valid state (or when
	// the change is not patchable) a full link is performed.
	Incremental bool
	// Units are gorustc's code and data handed over in memory, linked as
	// if they formed the first object of the command line.
	Units []*backend.Unit
	// Delta, for an incremental link, replaces Units by the change since
	// the previous link of the same command line: units that are new or
	// changed, and names of units that are gone. Units not mentioned are
	// trusted to be identical to the previous link's. When the previous
	// output cannot be patched, AllUnits supplies the complete set for a
	// full link.
	Delta    *Delta
	AllUnits func() ([]*backend.Unit, error)
	// AllowUndefined lists symbol name patterns (path.Match syntax) that
	// may stay undefined in a shared object linked with `-z defs`: the
	// imports an image takes from the executable that loads it.
	AllowUndefined []string
	// TempDir is the compiler's per-process temporary directory: an
	// incremental link treats arguments under it as the same across
	// processes (the objects under it are compared by content anyway).
	TempDir string
}

// Delta is the change of the unit set between two links.
type Delta struct {
	Upsert []*backend.Unit
	Remove []string
}

// Result reports what a link did.
type Result struct {
	// Output is the path of the file written.
	Output string
	// Timings are the durations of the link phases, in order.
	Timings []Timing
	// Patched reports that an incremental link patched the previous
	// output instead of linking from scratch.
	Patched bool
	// FullReason says why an incremental link was a full link.
	FullReason string
}

// Timing is the duration of one link phase.
type Timing struct {
	Phase    string
	Duration time.Duration
}

// NeedFullError is returned when an incremental link given a Delta could
// not patch the previous output (Reason says why) and the full unit set
// could not be obtained (Err).
type NeedFullError struct {
	Reason string
	Err    error
}

func (e *NeedFullError) Error() string {
	return fmt.Sprintf("incremental link needs a full link (%s): %v", e.Reason, e.Err)
}

// Unwrap returns the error of AllUnits.
func (e *NeedFullError) Unwrap() error { return e.Err }

// UnsupportedError reports an input or option outside what the in-process
// linker implements; the external linker can perform the link instead.
type UnsupportedError struct {
	// Input names the file or "command line".
	Input string
	// Feature describes what is not supported.
	Feature string
}

func (e *UnsupportedError) Error() string {
	return fmt.Sprintf("%s: unsupported: %s", e.Input, e.Feature)
}

// LinkError is a link that is invalid as given (undefined symbols,
// duplicate definitions, malformed inputs): the external linker would
// fail too.
type LinkError struct {
	Msg string
	// Undefined lists every undefined reference, when that is what
	// failed, so that a caller can exclude the referencing units and link
	// again.
	Undefined []UndefinedRef
}

// UndefinedRef is a reference to a symbol nothing defines.
type UndefinedRef struct {
	Symbol string
	// Unit is the referencing unit (Config.Units), or "" for references
	// from object files and shared libraries.
	Unit string
	// Input names the referencing object file or shared library.
	Input string
}

func (e *LinkError) Error() string { return e.Msg }

func linkErrorf(format string, args ...any) error {
	return &LinkError{Msg: fmt.Sprintf(format, args...)}
}

// Link performs the link described by cfg and writes the output file.
//
// # Errors
//
// [*UnsupportedError] when the command line or an input uses a feature the
// linker does not implement; [*LinkError] for invalid links; I/O errors
// from reading inputs or writing the output.
func Link(cfg Config) (Result, error) {
	l := &linker{}
	defer l.close()
	o, err := parseArgs(cfg.Args, cfg.Dir)
	if err != nil {
		return Result{}, err
	}
	l.o = o
	o.incremental = cfg.Incremental
	l.args, l.dir, l.units, l.allowUndef, l.tempDir = cfg.Args, cfg.Dir, cfg.Units, cfg.AllowUndefined, cfg.TempDir
	if cfg.Delta != nil {
		if !cfg.Incremental || cfg.AllUnits == nil {
			return Result{}, linkErrorf("Config.Delta needs Incremental and AllUnits")
		}
		l.units, l.delta = cfg.Delta.Upsert, cfg.Delta
	}
	res := Result{Output: o.output}
	if path := os.Getenv("GORUSTC_LINK_DUMP_UNITS"); path != "" && cfg.Units != nil {
		if err := dumpUnits(path, cfg); err != nil {
			return Result{}, err
		}
	}
	if o.incremental {
		t := time.Now()
		err := l.tryPatch(cfg.Args, cfg.Dir)
		if err == nil {
			res.Patched = true
			res.Timings = append(l.patchTimings, Timing{"patch", time.Since(t)})
			if os.Getenv("GORUSTC_LINK_VERIFY") != "" && cfg.Delta == nil {
				// Paranoid mode: every patched byte is checked against a
				// relocation from scratch.
				if err := verifyPatchedUnits(cfg.Args, cfg.Dir, cfg.Units); err != nil {
					return Result{}, fmt.Errorf("GORUSTC_LINK_VERIFY: %v", err)
				}
			}
			return res, nil
		}
		var np *errNoPatch
		if !errors.As(err, &np) {
			return Result{}, err
		}
		res.FullReason = np.why
		l.close()
		units := cfg.Units
		if cfg.Delta != nil {
			if units, err = cfg.AllUnits(); err != nil {
				return Result{}, &NeedFullError{Reason: np.why, Err: err}
			}
		}
		*l = linker{o: o, args: cfg.Args, dir: cfg.Dir, units: units, allowUndef: cfg.AllowUndefined, tempDir: cfg.TempDir}
	}
	steps := []struct {
		name string
		fn   func() error
	}{
		{"load", l.load},
		{"resolve", l.resolve},
		{"gc", l.gc},
		{"scan", l.scan},
		{"layout", l.layout},
		{"write", l.write},
	}
	for _, s := range steps {
		t := time.Now()
		if err := s.fn(); err != nil {
			return Result{}, err
		}
		res.Timings = append(res.Timings, Timing{s.name, time.Since(t)})
	}
	if os.Getenv("GORUSTC_LINKER_TIMINGS") != "" {
		for _, t := range res.Timings {
			fmt.Fprintf(os.Stderr, "link %-8s %v\n", t.Phase, t.Duration)
		}
	}
	return res, nil
}

func (l *linker) close() {
	for _, m := range l.mapped {
		m.close()
	}
}
