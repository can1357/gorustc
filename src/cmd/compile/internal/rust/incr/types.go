package incr

import (
	"cmp"
	"fmt"
)

// Fingerprint is a 128-bit content hash of a base input (the layout of
// middle.Fingerprint).
type Fingerprint [2]uint64

// ItemKey is the session-independent identity of a graph item (for mono
// items: mono.ItemIdentity, the stable instance hash).
type ItemKey [16]byte

// ItemID names an item of a [State]. IDs are dense and valid until the
// state is committed or closed; a commit that compacts the file
// renumbers them.
type ItemID uint32

// NoItem is the invalid ItemID.
const NoItem ItemID = ^ItemID(0)

// ItemKind is the caller's classification of an item (mono item kind,
// cached analysis entry kind); the state does not interpret it.
type ItemKind uint8

// Dependency kinds the state interprets for change detection; they are the
// values of middle.DepKind (the pipeline checks the correspondence at
// compile time). Other kinds are opaque.
const (
	DepOwnerSig  uint32 = 1
	DepOwnerBody uint32 = 2
	DepOwnerPos  uint32 = 3
)

// DepKey names one base input independently of its fingerprint: the
// fields of middle.DepInput except FP.
type DepKey struct {
	Kind   uint32
	Sub    uint32
	Crate  uint64
	Crate2 uint64
	Key    uint64
}

// Dep is a recorded base input with its fingerprint.
type Dep struct {
	DepKey
	FP Fingerprint
}

// compareDepKey orders keys like middle's canonical input order: kind,
// crate, key, crate2, sub.
func compareDepKey(a, b DepKey) int {
	if c := cmp.Compare(a.Kind, b.Kind); c != 0 {
		return c
	}
	if c := cmp.Compare(a.Crate, b.Crate); c != 0 {
		return c
	}
	if c := cmp.Compare(a.Key, b.Key); c != 0 {
		return c
	}
	if c := cmp.Compare(a.Crate2, b.Crate2); c != 0 {
		return c
	}
	return cmp.Compare(a.Sub, b.Sub)
}

// OwnerFP is the fingerprint table entry of one HIR owner.
type OwnerFP struct {
	DPH            uint64
	Sig, Body, Pos Fingerprint
}

// Foreign is a reference to a symbol defined outside the program.
type Foreign struct {
	Symbol string
	Flags  uint8 // caller-defined (static, weak)
}

// ItemData is what a computation of an item produced: its edges and the
// base inputs it recorded.
type ItemData struct {
	Size    uint32
	Unit    uint32
	Uses    []ItemID
	Foreign []Foreign
	Deps    []Dep
}

// Key identifies the compiler and options a state belongs to; a state
// written under another key is never used.
type Key struct {
	BuildID [32]byte
	Options [32]byte
}

// Reason classifies an [Error].
type Reason uint8

const (
	// Missing: no state file exists.
	Missing Reason = iota + 1
	// Busy: another process holds the state.
	Busy
	// Mismatch: the state was written by another compiler build or with
	// other options.
	Mismatch
	// Corrupt: no consistent state could be read (torn, truncated or
	// damaged file).
	Corrupt
	// Inconsistent: the session's updates contradict the state (an input
	// changed that change detection did not report, an item left
	// uncomputed); nothing was written.
	Inconsistent
	// IO: a system call failed.
	IO
)

func (r Reason) String() string {
	switch r {
	case Missing:
		return "missing"
	case Busy:
		return "busy"
	case Mismatch:
		return "key mismatch"
	case Corrupt:
		return "corrupt"
	case Inconsistent:
		return "inconsistent"
	case IO:
		return "I/O error"
	}
	return "unknown"
}

// Error is the error of every State operation. Every reason means the
// caller performs a full build (and, except for Busy, writes a fresh
// state with [Create]).
type Error struct {
	Path   string
	Reason Reason
	Detail string
	Err    error // underlying system error, if any
}

func (e *Error) Error() string {
	s := fmt.Sprintf("incremental state %s: %s", e.Path, e.Reason)
	if e.Detail != "" {
		s += ": " + e.Detail
	}
	if e.Err != nil {
		s += ": " + e.Err.Error()
	}
	return s
}

func (e *Error) Unwrap() error { return e.Err }

// corruptf aborts replay or decoding of a damaged state; recovered by
// Open.
type corruptPanic struct{ msg string }

func corruptf(format string, args ...any) {
	panic(corruptPanic{fmt.Sprintf(format, args...)})
}
