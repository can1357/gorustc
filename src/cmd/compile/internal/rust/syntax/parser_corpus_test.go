package syntax

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"cmd/compile/internal/rust/base"
)

// The parse corpus test parses every .rs file of large Rust code bases with
// the edition of its crate. It is opt-in:
//
//	RUST_PARSE_CORPUS=1 go test -run TestParseCorpus -v cmd/compile/internal/rust/syntax
//
// RUST_PARSE_CORPUS may also be a list of directories separated by ':'.
// Failures are written to $RUST_PARSE_FAILURES, one
// "edition<TAB>path:line:col<TAB>error" line each.
func TestParseCorpus(t *testing.T) {
	v := os.Getenv("RUST_PARSE_CORPUS")
	if v == "" {
		t.Skip("set RUST_PARSE_CORPUS=1 to parse the corpus")
	}
	t.Setenv("RUST_LEX_CORPUS", v)
	dirs := corpusDirs()
	type job struct {
		path string
		ed   base.Edition
	}
	cache := &editionCache{m: map[string]base.Edition{}}
	var files []job
	for _, d := range dirs {
		filepath.WalkDir(d, func(p string, de fs.DirEntry, err error) error {
			if err != nil || de.Type()&fs.ModeSymlink != 0 {
				return nil
			}
			if !de.IsDir() && strings.HasSuffix(p, ".rs") {
				files = append(files, job{p, cache.edition(filepath.Dir(p))})
			}
			return nil
		})
	}
	if out := os.Getenv("RUST_PARSE_LIST"); out != "" {
		var b strings.Builder
		for i, j := range files {
			if i%17 == 3 {
				fmt.Fprintf(&b, "%s %s\n", j.ed, j.path)
			}
		}
		os.WriteFile(out, []byte(b.String()), 0o644)
	}
	var (
		mu       sync.Mutex
		failures []string
		wg       sync.WaitGroup
		total    int64
	)
	ch := make(chan job)
	for range runtime.GOMAXPROCS(0) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range ch {
				src, err := os.ReadFile(j.path)
				if err != nil {
					continue
				}
				sm := base.NewSourceMap()
				f := sm.AddFile(j.path, src, 0, j.ed)
				msg := parseOneForTest(sm, f)
				mu.Lock()
				total += int64(len(src))
				if msg != "" {
					failures = append(failures, fmt.Sprintf("%s\t%s", j.ed, msg))
				}
				mu.Unlock()
			}
		}()
	}
	for _, j := range files {
		ch <- j
	}
	close(ch)
	wg.Wait()
	sort.Strings(failures)
	t.Logf("parsed %d files (%.1f MB), %d failures", len(files), float64(total)/1e6, len(failures))
	if out := os.Getenv("RUST_PARSE_FAILURES"); out != "" {
		os.WriteFile(out, []byte(strings.Join(failures, "\n")+"\n"), 0o644)
	}
	for i, f := range failures {
		if i >= 50 {
			t.Logf("... and %d more", len(failures)-50)
			break
		}
		t.Log(f)
	}
}

func parseOneForTest(sm *base.SourceMap, f *base.SourceFile) (msg string) {
	defer func() {
		if r := recover(); r != nil {
			msg = fmt.Sprintf("%s\tPANIC: %v", f.Path, r)
		}
	}()
	_, err := ParseFile(NewParseSess(sm), f)
	if err != nil {
		if pe, ok := err.(*ParseError); ok {
			line, col := f.LineCol(pe.Span.Lo)
			return fmt.Sprintf("%s:%d:%d\t%s", f.Path, line, col, pe.Msg)
		}
		return fmt.Sprintf("%s\t%v", f.Path, err)
	}
	return ""
}

// TestParseThroughput measures single-threaded parsing speed (lexing
// included and separately) over a directory (default: rustc's compiler/).
// Opt-in via RUST_PARSE_BENCH=1 or a directory.
func TestParseThroughput(t *testing.T) {
	dir := os.Getenv("RUST_PARSE_BENCH")
	if dir == "" {
		t.Skip("set RUST_PARSE_BENCH=1 to measure parsing throughput")
	}
	if dir == "1" {
		dir = "/work/gorustc/ref/rust/compiler"
	}
	sm := base.NewSourceMap()
	var fs_ []*base.SourceFile
	total := 0
	filepath.WalkDir(dir, func(p string, de fs.DirEntry, err error) error {
		if err == nil && !de.IsDir() && strings.HasSuffix(p, ".rs") {
			if b, err := os.ReadFile(p); err == nil {
				fs_ = append(fs_, sm.AddFile(p, b, 0, base.Edition2024))
				total += len(b)
			}
		}
		return nil
	})
	var streams []TokenStream
	for _, f := range fs_ {
		ts, _ := LexFile(f)
		streams = append(streams, ts)
	}
	best, bestLex := time.Duration(1<<62), time.Duration(1<<62)
	sess := NewParseSess(sm)
	for range 3 {
		runtime.GC()
		t0 := time.Now()
		for _, ts := range streams {
			NewParser(sess, ts).ParseCrate()
		}
		best = min(best, time.Since(t0))
		runtime.GC()
		t0 = time.Now()
		for _, f := range fs_ {
			ts, _ := LexFile(f)
			NewParser(sess, ts).ParseCrate()
		}
		bestLex = min(bestLex, time.Since(t0))
	}
	mb := float64(total) / 1e6
	t.Logf("%d files, %.1f MB: parse only %.1f MB/s, lex+parse %.1f MB/s (single thread)",
		len(fs_), mb, mb/best.Seconds(), mb/bestLex.Seconds())
}
