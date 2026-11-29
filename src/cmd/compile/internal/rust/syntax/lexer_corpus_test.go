package syntax

import (
	"bufio"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"cmd/compile/internal/rust/base"
)

// The corpus test lexes every .rs file of large Rust code bases. It is
// opt-in because it reads several GB:
//
//	RUST_LEX_CORPUS=1 go test -run TestLexCorpus -v cmd/compile/internal/rust/syntax
//
// RUST_LEX_CORPUS may also be a list of directories separated by ':'.
// Failures are written to $RUST_LEX_FAILURES (default: test log only),
// one "edition<TAB>path<TAB>error" line each.
func corpusDirs() []string {
	v := os.Getenv("RUST_LEX_CORPUS")
	if v == "" {
		return nil
	}
	if v != "1" {
		return strings.Split(v, ":")
	}
	root := "/work/gorustc"
	home, _ := os.UserHomeDir()
	dirs := []string{root + "/ref/rust/library", root + "/ref/rust/compiler", "/work/pi/crates"}
	regs, _ := filepath.Glob(filepath.Join(home, ".cargo/registry/src/*"))
	return append(dirs, regs...)
}

var (
	editionRe          = regexp.MustCompile(`^\s*edition\s*=\s*"(\d{4})"`)
	editionWorkspaceRe = regexp.MustCompile(`^\s*edition(\.workspace\s*=\s*true|\s*=\s*\{\s*workspace\s*=\s*true)`)
	sectionRe          = regexp.MustCompile(`^\s*\[([^\]]*)\]`)
)

// manifestEdition returns the edition declared by a Cargo.toml: (edition,
// declared, inherits-from-workspace).
func manifestEdition(path string) (base.Edition, bool, bool) {
	f, err := os.Open(path)
	if err != nil {
		return 0, false, false
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	section := ""
	for sc.Scan() {
		line := sc.Text()
		if m := sectionRe.FindStringSubmatch(line); m != nil {
			section = strings.TrimSpace(m[1])
			continue
		}
		if section != "package" && section != "workspace.package" {
			continue
		}
		if m := editionRe.FindStringSubmatch(line); m != nil {
			ed, _ := base.ParseEdition(m[1])
			return ed, true, false
		}
		if section == "package" && editionWorkspaceRe.MatchString(line) {
			return 0, false, true
		}
	}
	return 0, false, false
}

type editionCache struct {
	mu sync.Mutex
	m  map[string]base.Edition
}

// edition finds the edition of the crate containing dir: the nearest
// Cargo.toml with a [package] section, following workspace inheritance.
func (c *editionCache) edition(dir string) base.Edition {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.lookup(dir)
}

func (c *editionCache) lookup(dir string) base.Edition {
	if ed, ok := c.m[dir]; ok {
		return ed
	}
	ed := base.Edition2015
	manifest := filepath.Join(dir, "Cargo.toml")
	if _, err := os.Stat(manifest); err == nil {
		e, declared, inherit := manifestEdition(manifest)
		switch {
		case declared:
			ed = e
		case inherit:
			ed = c.workspaceEdition(filepath.Dir(dir))
		default:
			if !hasPackageSection(manifest) {
				ed = c.parentEdition(dir)
			}
		}
	} else {
		ed = c.parentEdition(dir)
	}
	c.m[dir] = ed
	return ed
}

func (c *editionCache) parentEdition(dir string) base.Edition {
	p := filepath.Dir(dir)
	if p == dir {
		return base.Edition2015
	}
	return c.lookup(p)
}

func (c *editionCache) workspaceEdition(dir string) base.Edition {
	for {
		manifest := filepath.Join(dir, "Cargo.toml")
		if e, declared, _ := manifestEdition(manifest); declared {
			return e
		}
		p := filepath.Dir(dir)
		if p == dir {
			return base.Edition2015
		}
		dir = p
	}
}

func hasPackageSection(path string) bool {
	b, err := os.ReadFile(path)
	return err == nil && strings.Contains(string(b), "[package]")
}

// checkTiling verifies that the token spans of ts cover src exactly:
// between consecutive tokens there are only whitespace and non-doc
// comments (plus a leading BOM, shebang and frontmatter), and each token's
// text is the token printed back (modulo NFC and CRLF normalization).
func checkTiling(src string, start base.Pos, ts TokenStream) error {
	var toks []Token
	var walk func(TokenStream)
	walk = func(s TokenStream) {
		for i := range s.trees {
			tt := &s.trees[i]
			if tt.Group == nil {
				toks = append(toks, tt.Token)
				continue
			}
			g := tt.Group
			toks = append(toks, g.Delim.OpenToken(g.DSpan.Open))
			walk(g.Stream)
			toks = append(toks, g.Delim.CloseToken(g.DSpan.Close))
		}
	}
	walk(ts)
	prev := 0
	for i, t := range toks {
		lo, hi := int(t.Span.Lo-start), int(t.Span.Hi-start)
		if lo < prev || hi < lo || hi > len(src) {
			return fmt.Errorf("token %d (%s) span [%d,%d) out of order (prev end %d)", i, TokenKindString(t), lo, hi, prev)
		}
		if err := checkGap(src, prev, lo, i == 0); err != nil {
			return fmt.Errorf("before token %d (%s): %v", i, TokenKindString(t), err)
		}
		text := src[lo:hi]
		if want := TokenKindString(t); text != want && !strings.Contains(text, "\r") && isASCII(text) {
			return fmt.Errorf("token %d at %d: source text %q, printed %q", i, lo, text, want)
		}
		prev = hi
	}
	return checkGap(src, prev, len(src), len(toks) == 0)
}

func isASCII(s string) bool {
	for i := range len(s) {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

func checkGap(src string, lo, hi int, atStart bool) error {
	gap := src[lo:hi]
	if atStart {
		gap = strings.TrimPrefix(gap, "\uFEFF")
		if n, ok := stripShebang(gap); ok && lo == 0 {
			gap = gap[n:]
		}
	}
	c := cursor{src: gap, frontmatterAllowed: atStart}
	for {
		t := c.advanceToken()
		switch {
		case t.kind == rawEOF:
			return nil
		case t.kind == rawWhitespace, t.kind == rawFrontmatter:
		case (t.kind == rawLineComment || t.kind == rawBlockComment) && t.docStyle == docNone:
		default:
			return fmt.Errorf("gap [%d,%d) contains %q", lo, hi, gap[t.start:t.end])
		}
	}
}

func TestLexCorpus(t *testing.T) {
	dirs := corpusDirs()
	if dirs == nil {
		t.Skip("set RUST_LEX_CORPUS=1 to lex the corpus")
	}
	type job struct {
		path string
		ed   base.Edition
	}
	cache := &editionCache{m: map[string]base.Edition{}}
	forced, force := base.ParseEdition(os.Getenv("RUST_LEX_FORCE_EDITION"))
	var files []job
	for _, d := range dirs {
		filepath.WalkDir(d, func(p string, de fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if de.Type()&fs.ModeSymlink != 0 {
				return nil
			}
			if !de.IsDir() && strings.HasSuffix(p, ".rs") {
				ed := cache.edition(filepath.Dir(p))
				if force {
					ed = forced
				}
				files = append(files, job{p, ed})
			}
			return nil
		})
	}
	var (
		mu       sync.Mutex
		failures []string
		bytes    int64
		wg       sync.WaitGroup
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
				f := &base.SourceFile{Path: j.path, Src: src, Start: 1, Edition: j.ed}
				ts, lerr := LexFile(f)
				var msg string
				if lerr != nil {
					le := lerr.(*LexError)
					line, col := f.LineCol(le.Span.Lo)
					msg = fmt.Sprintf("%s\t%s:%d:%d\t%s", j.ed, j.path, line, col, le.Msg)
				} else if terr := checkTiling(string(src), 1, ts); terr != nil {
					msg = fmt.Sprintf("%s\t%s\tTILING: %v", j.ed, j.path, terr)
				}
				mu.Lock()
				bytes += int64(len(src))
				if msg != "" {
					failures = append(failures, msg)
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
	perEdition := map[base.Edition]int{}
	for _, j := range files {
		perEdition[j.ed]++
	}
	t.Logf("files per edition: 2015=%d 2018=%d 2021=%d 2024=%d", perEdition[base.Edition2015],
		perEdition[base.Edition2018], perEdition[base.Edition2021], perEdition[base.Edition2024])
	t.Logf("lexed %d files (%.1f MB), %d failures", len(files), float64(bytes)/1e6, len(failures))
	if out := os.Getenv("RUST_LEX_FAILURES"); out != "" {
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

// TestLexThroughput measures single-threaded lexing speed over a directory
// (default: rustc's compiler/). Opt-in via RUST_LEX_BENCH=1 or a directory.
func TestLexThroughput(t *testing.T) {
	dir := os.Getenv("RUST_LEX_BENCH")
	if dir == "" {
		t.Skip("set RUST_LEX_BENCH=1 to measure lexing throughput")
	}
	if dir == "1" {
		dir = "/work/gorustc/ref/rust/compiler"
	}
	var srcs [][]byte
	total := 0
	filepath.WalkDir(dir, func(p string, de fs.DirEntry, err error) error {
		if err == nil && !de.IsDir() && strings.HasSuffix(p, ".rs") {
			if b, err := os.ReadFile(p); err == nil {
				srcs = append(srcs, b)
				total += len(b)
			}
		}
		return nil
	})
	// Thread CPU time (less load-dependent than wall time), best of 5.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	threadCPU := func() time.Duration {
		var ru syscall.Rusage
		syscall.Getrusage(1 /* RUSAGE_THREAD */, &ru)
		return time.Duration(ru.Utime.Nano() + ru.Stime.Nano())
	}
	best, bestCPU := time.Duration(1<<62), time.Duration(1<<62)
	for range 5 {
		runtime.GC()
		t0, c0 := time.Now(), threadCPU()
		for _, b := range srcs {
			f := &base.SourceFile{Src: b, Start: 1, Edition: base.Edition2024}
			LexFile(f)
		}
		best, bestCPU = min(best, time.Since(t0)), min(bestCPU, threadCPU()-c0)
	}
	t.Logf("lexed %d files, %.1f MB in %v: %.1f MB/s wall, %.1f MB/s thread CPU (single thread)", len(srcs), float64(total)/1e6, best,
		float64(total)/1e6/best.Seconds(), float64(total)/1e6/bestCPU.Seconds())

	// Load-independent costs: bytes and objects allocated while lexing, and
	// bytes retained by the token streams, per 1000 tokens.
	var m0, m1, m2 runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&m0)
	streams := make([]TokenStream, len(srcs))
	for i, b := range srcs {
		f := &base.SourceFile{Src: b, Start: 1, Edition: base.Edition2024}
		streams[i], _ = LexFile(f)
	}
	runtime.ReadMemStats(&m1)
	runtime.GC()
	runtime.ReadMemStats(&m2)
	tokens := 0
	for _, ts := range streams {
		tokens += countTokens(ts)
	}
	k := float64(tokens) / 1000
	t.Logf("%d tokens (%.1f bytes of source each): allocated %.0f B and %.1f objects per 1000 tokens; retained %.0f B per 1000 tokens",
		tokens, float64(total)/float64(tokens), float64(m1.TotalAlloc-m0.TotalAlloc)/k, float64(m1.Mallocs-m0.Mallocs)/k,
		(float64(m2.HeapAlloc)-float64(m0.HeapAlloc))/k)
	runtime.KeepAlive(streams)
}
