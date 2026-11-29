package base

import (
	"fmt"
	"io"
	"os"
	"runtime/debug"
	"sync"
)

// Handler collects user-facing errors. The frontend assumes its input is
// accepted by rustc, so there is no recovery and no warnings: an error means
// either invalid input or a construct the compiler does not support yet.
//
// It is safe for concurrent use.
type Handler struct {
	// Sources resolves spans to file:line:col; may be nil.
	Sources *SourceMap
	// Out receives rendered errors; os.Stderr when nil.
	Out io.Writer

	mu    sync.Mutex
	count int
}

// Errorf reports an error at sp and continues.
func (h *Handler) Errorf(sp Span, format string, args ...any) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.count++
	out := h.Out
	if out == nil {
		out = os.Stderr
	}
	fmt.Fprintf(out, "error: %s\n", fmt.Sprintf(format, args...))
	if h.Sources != nil && !sp.IsDummy() {
		fmt.Fprintf(out, "  --> %s\n", h.Sources.Loc(sp))
	}
}

// ErrorCount returns the number of errors reported so far.
func (h *Handler) ErrorCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.count
}

// ICE is the panic value raised by [Bugf] and [Unsupportedf].
type ICE struct {
	// Unsupported is true when the input is valid Rust the compiler does not
	// handle yet, false for a broken internal invariant.
	Unsupported bool
	Span        Span
	Msg         string
	// Stack is the Go stack at the point of the panic; recorded only when
	// the environment variable GORUSTC_BACKTRACE is set.
	Stack []byte
}

func (e *ICE) Error() string {
	msg := "internal compiler error: " + e.Msg
	if e.Unsupported {
		msg = "unsupported: " + e.Msg
	}
	if len(e.Stack) > 0 {
		msg += "\n" + string(e.Stack)
	}
	return msg
}

// backtrace reports whether ICEs record their Go stack.
var backtrace = sync.OnceValue(func() bool { return os.Getenv("GORUSTC_BACKTRACE") != "" })

// iceStack returns the stack to attach to a new ICE.
func iceStack() []byte {
	if backtrace() {
		return debug.Stack()
	}
	return nil
}

// Bugf panics with an internal compiler error. Use it for broken invariants,
// never for constructs that are merely not implemented.
func Bugf(format string, args ...any) {
	panic(&ICE{Msg: fmt.Sprintf(format, args...), Stack: iceStack()})
}

// Unsupportedf panics reporting valid Rust at sp that the compiler cannot
// compile yet. A stage must call this rather than guess or silently
// miscompile; the driver turns it into a located error.
func Unsupportedf(sp Span, format string, args ...any) {
	panic(&ICE{Unsupported: true, Span: sp, Msg: fmt.Sprintf(format, args...), Stack: iceStack()})
}
