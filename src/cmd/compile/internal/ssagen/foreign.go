// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package ssagen

import (
	"fmt"
	"io"
	"sync"

	"cmd/compile/internal/ir"
	"cmd/compile/internal/objw"
	"cmd/compile/internal/ssa"
	"cmd/internal/obj"
	"cmd/internal/src"
)

// This file lets non-Go frontends (cmd/compile/internal/rust/backend) drive
// the SSA backend directly: they construct an ssa.Func themselves instead of
// going through buildssa, and the result runs without the Go runtime.

// NewForeignFrontend returns the ssa.Frontend for fn, a function built
// directly as SSA by a non-Go frontend. Functions compiled with it get no
// liveness analysis, stack maps, argument info or other runtime metadata.
// fn must have its LSym, Dcl and DebugInfo (an *ssa.FuncDebug) set.
func NewForeignFrontend(fn *ir.Func) ssa.Frontend {
	return &ssafn{curfn: fn, foreign: true}
}

// InvokeRange is the machine code of an invoke: the call instruction at
// [Start, End) and its landing pad at Pad, as offsets in the function.
// All are -1 if the optimizer deleted the invoke as dead code.
type InvokeRange struct{ Start, End, Pad int64 }

// CompileForeign runs the SSA passes on f, whose frontend must come from
// NewForeignFrontend, lays out its stack frame, generates machine
// instructions and assembles them into the function's LSym. worker selects
// the Prog cache partition (0 <= worker < base.Flag.LowerC); concurrent calls
// must use distinct workers. If asm is not nil, the assembled instructions
// are listed to it; posString, if not nil, describes instruction positions
// in the listing.
//
// invokes are the AuxCalls of the function's invokes: calls that end a
// BlockDefer whose second successor is the landing pad. Each AuxCall must
// belong to a single call value. The result reports where each invoke and
// its landing pad ended up.
func CompileForeign(f *ssa.Func, worker int, asm io.Writer, posString func(src.XPos) string, invokes []*ssa.AuxCall) ([]InvokeRange, error) {
	e, ok := f.Frontend().(*ssafn)
	if !ok || !e.foreign {
		return nil, fmt.Errorf("CompileForeign: %s was not created with NewForeignFrontend", f.Name)
	}
	if len(invokes) > 0 {
		e.invokes = make(map[*ssa.AuxCall]int, len(invokes))
		for i, ac := range invokes {
			e.invokes[ac] = i
		}
		e.invokeStart = make([]*obj.Prog, len(invokes))
		e.invokeEnd = make([]*obj.Prog, len(invokes))
		e.invokePad = make([]ssa.ID, len(invokes))
		e.invokePadStart = make([]*obj.Prog, len(invokes))
	}
	ssa.Compile(f)
	e.AllocFrame(f)
	if e.stksize >= maxStackSize || f.OwnAux.ArgWidth() >= maxStackSize {
		return nil, fmt.Errorf("%s: stack frame too large (locals %d bytes, args %d bytes)", f.Name, e.stksize, f.OwnAux.ArgWidth())
	}
	cache := getProgCache()
	pp := objw.NewProgsCache(e.curfn, cache.progs)
	defer func() {
		if pp.CacheIndex == len(cache.progs) && len(cache.progs) < maxProgCache {
			// Exhausted: the next function gets a larger cache.
			cache.progs = make([]obj.Prog, 2*len(cache.progs))
		} else {
			pp.Free()
		}
		putProgCache(cache)
	}()
	genssa(f, pp)
	if pp.Text.To.Offset >= maxStackSize {
		return nil, fmt.Errorf("%s: stack frame too large (%d bytes)", f.Name, pp.Text.To.Offset)
	}
	pp.Flush()
	if asm != nil {
		for p := pp.Text; p != nil; p = p.Link {
			loc := ""
			if posString != nil {
				if l := posString(p.Pos); l != "" {
					loc = "\t// " + l
				}
			}
			fmt.Fprintf(asm, "%#06x  %s%s\n", p.Pc, p.InstructionString(), loc)
		}
	}
	size := e.curfn.LSym.Size
	pc := func(p *obj.Prog) int64 {
		if p.As == obj.AEND {
			return size
		}
		return p.Pc
	}
	ranges := make([]InvokeRange, len(invokes))
	for i := range ranges {
		ranges[i] = InvokeRange{-1, -1, -1}
		if e.invokeStart[i] == nil {
			continue
		}
		if e.invokePadStart[i] == nil {
			return nil, fmt.Errorf("%s: landing pad of a live invoke has no code", f.Name)
		}
		ranges[i] = InvokeRange{pc(e.invokeStart[i]), pc(e.invokeEnd[i]), pc(e.invokePadStart[i])}
	}
	return ranges, nil
}

// Prog caches of foreign compilations. Instead of the Go compiler's
// per-worker slices of one shared array (a few dozen Progs each with many
// workers), each compilation takes a cache from a free list; a cache that
// a function exhausted is replaced by one twice its size, up to
// maxProgCache Progs.
type progCache struct{ progs []obj.Prog }

const (
	minProgCache = 256
	maxProgCache = 8192
)

var freeProgCaches struct {
	mu   sync.Mutex
	list []*progCache
}

func getProgCache() *progCache {
	freeProgCaches.mu.Lock()
	defer freeProgCaches.mu.Unlock()
	if n := len(freeProgCaches.list); n > 0 {
		c := freeProgCaches.list[n-1]
		freeProgCaches.list = freeProgCaches.list[:n-1]
		return c
	}
	return &progCache{progs: make([]obj.Prog, minProgCache)}
}

func putProgCache(c *progCache) {
	freeProgCaches.mu.Lock()
	freeProgCaches.list = append(freeProgCaches.list, c)
	freeProgCaches.mu.Unlock()
}
