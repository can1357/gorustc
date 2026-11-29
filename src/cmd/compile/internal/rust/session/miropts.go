package session

// PassToggle is one entry of `-Z mir-enable-passes=+A,-B`.
type PassToggle struct {
	Name string
	On   bool
}

// Cross-crate inlining modes of `-Z cross-crate-inline-threshold`
// (rustc's InliningThreshold).
const (
	// CrossCrateInlineSometimes inlines across crates below
	// MirOptions.CrossCrateInlineN (rustc's default: 100).
	CrossCrateInlineSometimes uint8 = iota
	CrossCrateInlineAlways
	CrossCrateInlineNever
)

// MirOptions are the `-Z` options that gate MIR optimisation passes, parsed
// as rustc_session's options table does. They apply to the whole
// compilation. Integer and tri-state fields use -1 for "not given", where
// rustc's default then applies (stated per field). A zero Options value is
// not "all unset": construct with DefaultMirOptions.
type MirOptions struct {
	// MirOptLevel is `-Z mir-opt-level`; -1 when unset, meaning 1 for a
	// crate compiled with -C opt-level=0 and 2 otherwise
	// (Session::mir_opt_level).
	MirOptLevel int
	// MirEnablePasses accumulates every `-Z mir-enable-passes` occurrence
	// in command-line order; for a pass named several times the last
	// toggle wins.
	MirEnablePasses []PassToggle
	// InlineMir is `-Z inline-mir`: -1 unset, 0 no, 1 yes.
	InlineMir int8
	// InlineMirThreshold, InlineMirHintThreshold and
	// InlineMirForwarderThreshold are `-Z inline-mir-threshold` (rustc
	// default 50), `-Z inline-mir-hint-threshold` (100) and
	// `-Z inline-mir-forwarder-threshold` (30); -1 when unset.
	InlineMirThreshold          int
	InlineMirHintThreshold      int
	InlineMirForwarderThreshold int
	// InlineMirPreserveDebug is `-Z inline-mir-preserve-debug`: -1 unset
	// (preserve when debuginfo is on), 0 no, 1 yes.
	InlineMirPreserveDebug int8
	// CrossCrateInlineMode and CrossCrateInlineN are
	// `-Z cross-crate-inline-threshold=always|yes|never|N`; the default is
	// CrossCrateInlineSometimes with N = 100.
	CrossCrateInlineMode uint8
	CrossCrateInlineN    int
	// MirMoveElimination is `-Z mir-move-elimination`.
	MirMoveElimination bool
	// MirStripDebuginfo is `-Z mir-strip-debuginfo`: "" (none),
	// "locals-in-tiny-functions" or "all-locals".
	MirStripDebuginfo string
	// MirPreserveUb is `-Z mir-preserve-ub` (rustc documents that it implies
	// -Z mir-opt-level=0).
	MirPreserveUb bool
}

// DefaultMirOptions returns the options of a command line without any of
// these flags.
func DefaultMirOptions() MirOptions {
	return MirOptions{
		MirOptLevel:                 -1,
		InlineMir:                   -1,
		InlineMirThreshold:          -1,
		InlineMirHintThreshold:      -1,
		InlineMirForwarderThreshold: -1,
		InlineMirPreserveDebug:      -1,
		CrossCrateInlineMode:        CrossCrateInlineSometimes,
		CrossCrateInlineN:           100,
	}
}
