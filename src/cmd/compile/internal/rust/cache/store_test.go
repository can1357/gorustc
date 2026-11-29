package cache

import (
	"bufio"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// Child processes: the test binary re-executes itself with CACHE_TEST_ROLE
// set; the role runs instead of the tests.

func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == CompactArg {
		if err := RunCompactHelper(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	if role := os.Getenv("CACHE_TEST_ROLE"); role != "" {
		os.Exit(runChild(role))
	}
	os.Exit(m.Run())
}

func childEnvInt(name string) int {
	n, err := strconv.Atoi(os.Getenv(name))
	if err != nil {
		panic(name + ": " + err.Error())
	}
	return n
}

func runChild(role string) int {
	dir := os.Getenv("CACHE_TEST_DIR")
	id := childEnvInt("CACHE_TEST_ID")
	nkeys := childEnvInt("CACHE_TEST_KEYS")
	ops := childEnvInt("CACHE_TEST_OPS")
	maxBytes := int64(childEnvInt("CACHE_TEST_MAXBYTES"))
	r := rand.New(rand.NewPCG(uint64(id), uint64(time.Now().UnixNano())))
	mode := CompactNever
	if role == "writer" {
		mode = CompactInline
	}
	s, err := OpenWith(dir, Options{MaxBytes: maxBytes, Compaction: mode})
	if err != nil {
		fmt.Fprintln(os.Stderr, "open:", err)
		return 2
	}
	fmt.Println("ready")
	hits := 0
	for i := 0; ops < 0 || i < ops; i++ {
		kn := r.IntN(nkeys)
		k := testKey(kn)
		switch {
		case role == "reader" || r.IntN(2) == 0:
			if v, ok := s.Get(k); ok {
				hits++
				if err := verifyValue(k, v); err != nil {
					fmt.Fprintf(os.Stderr, "child %d: key %d: %v\n", id, kn, err)
					return 1
				}
			}
		default:
			s.Put(k, makeValue(k, uint32(id), uint32(i), randSize(r)))
		}
		if role == "compactkill" && i%200 == 199 {
			if err := s.Compact(); err != nil {
				fmt.Fprintln(os.Stderr, "compact:", err)
				return 1
			}
		}
	}
	if err := s.Close(); err != nil {
		fmt.Fprintln(os.Stderr, "close:", err)
		return 1
	}
	fmt.Println("hits", hits)
	return 0
}

type child struct {
	cmd *exec.Cmd
	out *bufio.Reader
	err strings.Builder
}

func startChild(t *testing.T, role, dir string, id, nkeys, ops int, maxBytes int64) *child {
	t.Helper()
	c := &child{cmd: exec.Command(os.Args[0], "-test.run=^$")}
	c.cmd.Env = append(os.Environ(),
		"CACHE_TEST_ROLE="+role, "CACHE_TEST_DIR="+dir, "CACHE_TEST_ID="+strconv.Itoa(id),
		"CACHE_TEST_KEYS="+strconv.Itoa(nkeys), "CACHE_TEST_OPS="+strconv.Itoa(ops),
		"CACHE_TEST_MAXBYTES="+strconv.FormatInt(maxBytes, 10))
	out, err := c.cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	c.out = bufio.NewReader(out)
	c.cmd.Stderr = &c.err
	if err := c.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	return c
}

// waitReady blocks until the child has opened the store.
func (c *child) waitReady(t *testing.T) {
	t.Helper()
	line, err := c.out.ReadString('\n')
	if err != nil || line != "ready\n" {
		t.Fatalf("child did not start: %q %v; stderr: %s", line, err, c.err.String())
	}
}

func (c *child) wait(t *testing.T) string {
	t.Helper()
	rest, _ := io.ReadAll(c.out)
	if err := c.cmd.Wait(); err != nil {
		t.Errorf("child failed: %v; stderr: %s", err, c.err.String())
	}
	return string(rest)
}

func testKey(n int) Key {
	sum := sha256.Sum256(binary.LittleEndian.AppendUint64(nil, uint64(n)))
	return MakeKey(0, sum[:])
}

func randSize(r *rand.Rand) int {
	switch x := r.IntN(100); {
	case x < 70:
		return r.IntN(300)
	case x < 97:
		return 300 + r.IntN(4000)
	default:
		return 4000 + r.IntN(150000)
	}
}

// makeValue returns a self-describing value: the key, writer, iteration
// and size, followed by a payload derived from them.
func makeValue(k Key, writer, iter uint32, n int) []byte {
	v := make([]byte, 28+n)
	copy(v, k[:])
	binary.LittleEndian.PutUint32(v[16:], writer)
	binary.LittleEndian.PutUint32(v[20:], iter)
	binary.LittleEndian.PutUint32(v[24:], uint32(n))
	fillPayload(v[28:], payloadSeed(v[:28]))
	return v
}

// payloadSeed derives a nonzero xorshift seed from the value header.
func payloadSeed(hdr []byte) uint64 {
	sum := sha256.Sum256(hdr)
	return binary.LittleEndian.Uint64(sum[:]) | 1
}

func fillPayload(b []byte, x uint64) {
	for i := range b {
		x ^= x << 13
		x ^= x >> 7
		x ^= x << 17
		b[i] = byte(x)
	}
}

// verifyValue checks that v is exactly a value makeValue produced for k.
func verifyValue(k Key, v []byte) error {
	if len(v) < 28 || Key(v[:16]) != k || int(binary.LittleEndian.Uint32(v[24:])) != len(v)-28 {
		return fmt.Errorf("value of %d bytes does not belong to the key", len(v))
	}
	want := make([]byte, len(v)-28)
	fillPayload(want, payloadSeed(v[:28]))
	if string(want) != string(v[28:]) {
		return fmt.Errorf("payload of %d bytes differs", len(want))
	}
	return nil
}

func mustOpen(t testing.TB, dir string, o Options) *Store {
	t.Helper()
	s, err := OpenWith(dir, o)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestSingleProcess(t *testing.T) {
	dir := t.TempDir()
	s := mustOpen(t, dir, Options{})
	if _, ok := s.Get(testKey(1)); ok {
		t.Fatal("hit in an empty store")
	}
	vals := map[int][]byte{}
	for i := range 2000 {
		v := makeValue(testKey(i), 0, 0, i%700)
		if i == 7 {
			v = makeValue(testKey(i), 0, 0, 3<<20)
		}
		s.Put(testKey(i), v)
		vals[i] = v
	}
	s.Put(testKey(5), makeValue(testKey(5), 0, 1, 10))
	vals[5] = makeValue(testKey(5), 0, 1, 10)
	empty := MakeKey(KindMIR, make([]byte, 16))
	s.Put(empty, nil)
	check := func(s *Store) {
		t.Helper()
		for i, want := range vals {
			got, ok := s.Get(testKey(i))
			if !ok || string(got) != string(want) {
				t.Fatalf("key %d: ok=%v len %d, want len %d", i, ok, len(got), len(want))
			}
		}
		if v, ok := s.Get(empty); !ok || len(v) != 0 {
			t.Fatalf("empty value: %v %d", ok, len(v))
		}
		if _, ok := s.Get(testKey(1 << 20)); ok {
			t.Fatal("hit for a key never put")
		}
	}
	check(s)
	st := s.Stats()
	if st.Kinds[0].Puts != 2001 || st.Kinds[KindMIR].Puts != 1 || st.Kinds[0].Dropped != 0 || st.Entries != 2001 {
		t.Fatalf("stats %+v", st)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.Get(testKey(1)); ok {
		t.Fatal("hit after Close")
	}
	s = mustOpen(t, dir, Options{})
	check(s)
	if st := s.Stats(); st.Kinds[0].Hits != 2000 || st.Corrupt != 0 {
		t.Fatalf("stats after reopen %+v", st.Kinds[0])
	}
	s.Close()
}

func TestGoroutines(t *testing.T) {
	s := mustOpen(t, t.TempDir(), Options{})
	defer s.Close()
	var wg sync.WaitGroup
	for g := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := rand.New(rand.NewPCG(uint64(g), 1))
			for i := range 3000 {
				k := testKey(r.IntN(500))
				if r.IntN(2) == 0 {
					s.Put(k, makeValue(k, uint32(g), uint32(i), randSize(r)))
				} else if v, ok := s.Get(k); ok {
					if err := verifyValue(k, v); err != nil {
						t.Error(err)
						return
					}
				}
			}
		}()
	}
	wg.Wait()
}

func verifyAll(t *testing.T, dir string, nkeys int) (hits int) {
	t.Helper()
	s := mustOpen(t, dir, Options{Compaction: CompactNever})
	defer s.Close()
	for i := range nkeys {
		if v, ok := s.Get(testKey(i)); ok {
			hits++
			if err := verifyValue(testKey(i), v); err != nil {
				t.Fatalf("key %d: %v", i, err)
			}
		}
	}
	return hits
}

func TestProcesses(t *testing.T) {
	dir := t.TempDir()
	const nkeys = 1500
	var cs []*child
	for id := range 8 {
		cs = append(cs, startChild(t, "writer", dir, id, nkeys, 4000, DefaultMaxBytes))
	}
	childHits := 0
	for _, c := range cs {
		out := c.wait(t)
		var h int
		fmt.Sscanf(strings.TrimPrefix(out, "ready\n"), "hits %d", &h)
		childHits += h
	}
	if childHits == 0 {
		t.Error("children never saw each other's puts")
	}
	if hits := verifyAll(t, dir, nkeys); hits < nkeys/2 {
		t.Errorf("only %d of %d keys present after 8×2000 puts", hits, nkeys)
	}
}

func TestKillWriter(t *testing.T) {
	dir := t.TempDir()
	const nkeys = 3000
	r := rand.New(rand.NewPCG(7, 7))
	for round := range 12 {
		role := "killee"
		if round%3 == 2 {
			role = "compactkill"
		}
		var cs []*child
		for id := range 2 {
			c := startChild(t, role, dir, round*10+id, nkeys, -1, 1<<20)
			c.waitReady(t)
			cs = append(cs, c)
		}
		time.Sleep(time.Duration(5+r.IntN(60)) * time.Millisecond)
		for _, c := range cs {
			c.cmd.Process.Signal(syscall.SIGKILL)
			c.cmd.Wait()
			if strings.Contains(c.err.String(), "child") {
				t.Fatalf("child saw a bad value: %s", c.err.String())
			}
		}
		verifyAll(t, dir, nkeys)
		s := mustOpen(t, dir, Options{Compaction: CompactNever})
		k := testKey(nkeys + round)
		v := makeValue(k, 99, uint32(round), 100)
		s.Put(k, v)
		if got, ok := s.Get(k); !ok || string(got) != string(v) {
			t.Fatalf("round %d: put after kill not readable", round)
		}
		s.Close()
	}
	if hits := verifyAll(t, dir, nkeys); hits == 0 {
		t.Error("no entry survived the killed writers")
	}
}

// copyTree copies a store directory, symlinks included.
func copyTree(t *testing.T, src, dst string) {
	t.Helper()
	err := filepath.Walk(src, func(p string, fi os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		to := filepath.Join(dst, rel)
		switch {
		case fi.Mode()&os.ModeSymlink != 0:
			l, err := os.Readlink(p)
			if err != nil {
				return err
			}
			return os.Symlink(l, to)
		case fi.IsDir():
			return os.MkdirAll(to, 0o755)
		default:
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			return os.WriteFile(to, b, 0o644)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestCorruption(t *testing.T) {
	base := filepath.Join(t.TempDir(), "base")
	const nkeys = 400
	s := mustOpen(t, base, Options{Compaction: CompactNever})
	r := rand.New(rand.NewPCG(1, 2))
	for i := range nkeys {
		s.Put(testKey(i), makeValue(testKey(i), 0, 0, randSize(r)))
	}
	s.Close()
	var files []string
	filepath.Walk(base, func(p string, fi os.FileInfo, err error) error {
		if err == nil && fi.Mode().IsRegular() && !strings.HasSuffix(p, lockFile) {
			files = append(files, p)
		}
		return nil
	})
	for trial := range 80 {
		dir := filepath.Join(t.TempDir(), "c")
		copyTree(t, base, dir)
		rel, _ := filepath.Rel(base, files[r.IntN(len(files))])
		victim := filepath.Join(dir, rel)
		b, _ := os.ReadFile(victim)
		what := ""
		switch m := trial % 5; {
		case m <= 1 && len(b) > 0:
			for range 1 + r.IntN(20) {
				b[r.IntN(len(b))] ^= 1 << r.IntN(8)
			}
			if strings.HasSuffix(victim, indexFile) && r.IntN(2) == 0 {
				// Aim at the occupied slots.
				for range 50 {
					i := headerSize + 8*r.IntN((len(b)-headerSize)/12)
					if binary.LittleEndian.Uint64(b[i:]) != 0 {
						b[i+r.IntN(8)] ^= 1 << r.IntN(8)
					}
				}
			}
			os.WriteFile(victim, b, 0o644)
			what = "bit flips"
		case m == 2:
			os.Truncate(victim, int64(r.IntN(len(b)+1)))
			what = "truncation"
		case m == 3:
			os.Remove(victim)
			what = "removal"
		default:
			os.Remove(filepath.Join(dir, currentLink))
			os.Symlink([]string{"g99999999", "../..", "gxx", ""}[r.IntN(4)]+"", filepath.Join(dir, currentLink))
			what = "bad link"
		}
		s, err := OpenWith(dir, Options{Compaction: CompactNever})
		if err != nil {
			t.Fatalf("trial %d (%s of %s): open: %v", trial, what, rel, err)
		}
		for i := range nkeys {
			if v, ok := s.Get(testKey(i)); ok {
				if err := verifyValue(testKey(i), v); err != nil {
					t.Fatalf("trial %d (%s of %s): key %d: %v", trial, what, rel, i, err)
				}
			}
		}
		k := testKey(nkeys + 1)
		s.Put(k, makeValue(k, 1, 1, 50))
		if v, ok := s.Get(k); ok {
			if err := verifyValue(k, v); err != nil {
				t.Fatal(err)
			}
		}
		if err := s.Compact(); err != nil {
			t.Fatalf("trial %d (%s of %s): compact: %v", trial, what, rel, err)
		}
		for i := range nkeys {
			if v, ok := s.Get(testKey(i)); ok {
				if err := verifyValue(testKey(i), v); err != nil {
					t.Fatalf("trial %d after compaction: key %d: %v", trial, i, err)
				}
			}
		}
		s.Close()
	}
}

func TestEviction(t *testing.T) {
	dir := t.TempDir()
	o := Options{MaxBytes: 200000, Compaction: CompactNever}
	put := func(from, to int) {
		s := mustOpen(t, dir, o)
		for i := from; i < to; i++ {
			s.Put(testKey(i), makeValue(testKey(i), 0, 0, 1024-28))
		}
		s.Close()
	}
	put(0, 100)   // A, epoch 1
	put(100, 200) // B, epoch 2
	s := mustOpen(t, dir, o)
	for i := range 50 {
		if _, ok := s.Get(testKey(i)); !ok {
			t.Fatal("miss before compaction")
		}
	}
	if err := s.Compact(); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s = mustOpen(t, dir, o)
	defer s.Close()
	count := func(from, to int) (n int) {
		for i := from; i < to; i++ {
			if _, ok := s.Get(testKey(i)); ok {
				n++
			}
		}
		return n
	}
	// 200 entries of 1048 bytes exceed 200000: keep 100000 bytes = 95
	// entries, the 50 touched in epoch 3 first.
	if a, a2, b := count(0, 50), count(50, 100), count(100, 200); a != 50 || a2 != 0 || b != 45 {
		t.Fatalf("kept %d recent A, %d old A, %d B; want 50, 0, 45", a, a2, b)
	}
	if gens, _ := filepath.Glob(filepath.Join(dir, "g*")); len(gens) != 1 {
		t.Fatalf("generations left: %v", gens)
	}
}

func TestCompactionUnderReaders(t *testing.T) {
	dir := t.TempDir()
	const nkeys = 2000
	s := mustOpen(t, dir, Options{Compaction: CompactNever})
	r := rand.New(rand.NewPCG(3, 4))
	for i := range nkeys {
		s.Put(testKey(i), makeValue(testKey(i), 100, 0, randSize(r)))
	}
	total := int64(s.Stats().Bytes)
	s.Close()
	var cs []*child
	for id := range 4 {
		cs = append(cs, startChild(t, "reader", dir, id, nkeys, 40000, DefaultMaxBytes))
	}
	for id := range 2 {
		cs = append(cs, startChild(t, "killee", dir, 10+id, nkeys, 3000, DefaultMaxBytes))
	}
	for _, c := range cs {
		c.waitReady(t)
	}
	for round := range 6 {
		s := mustOpen(t, dir, Options{MaxBytes: total * int64(8-round) / 8, Compaction: CompactNever})
		if err := s.Compact(); err != nil {
			t.Fatal(err)
		}
		s.Close()
		time.Sleep(20 * time.Millisecond)
	}
	for _, c := range cs {
		c.wait(t)
	}
	verifyAll(t, dir, nkeys)
	s = mustOpen(t, dir, Options{Compaction: CompactNever})
	if err := s.Compact(); err != nil {
		t.Fatal(err)
	}
	s.Close()
	if gens, _ := filepath.Glob(filepath.Join(dir, "g*")); len(gens) != 1 {
		t.Fatalf("old generations not deleted after readers exited: %v", gens)
	}
}

func TestDetachedCompaction(t *testing.T) {
	dir := t.TempDir()
	s := mustOpen(t, dir, Options{MaxBytes: 100000})
	for i := range 300 {
		s.Put(testKey(i), makeValue(testKey(i), 0, 0, 1000))
	}
	old := s.Stats().Generation
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(30 * time.Second)
	for {
		gens, _ := filepath.Glob(filepath.Join(dir, "g*"))
		cur, _ := os.Readlink(filepath.Join(dir, currentLink))
		if n, _ := parseGenName(cur); n > old && len(gens) == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("helper did not compact: current %s, generations %v", cur, gens)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if hits := verifyAll(t, dir, 300); hits == 0 || hits > 50000/1052 {
		t.Fatalf("%d entries kept, want 1..%d", hits, 50000/1052)
	}
}

func TestVerifyOnce(t *testing.T) {
	dir := t.TempDir()
	s := mustOpen(t, dir, Options{Compaction: CompactNever})
	k := testKey(1)
	v := makeValue(k, 0, 0, 4000)
	s.Put(k, v)
	if got, ok := s.Get(k); !ok || string(got) != string(v) {
		t.Fatal("miss")
	}
	g := s.gen.Load()
	i := binary.LittleEndian.Uint64(k[:8]) & g.mask
	if !g.wasVerified(i, g.words[i].Load()) {
		t.Fatal("first hit of a 4 KiB value not recorded as verified")
	}
	// Damage the value on disk: a Store that has not verified the entry
	// (paranoid or not) misses.
	segs, _ := filepath.Glob(filepath.Join(dir, "g*", "s*"))
	f, err := os.OpenFile(segs[0], os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteAt([]byte{^v[2000]}, segHeaderSize+entryHeaderSize+2000)
	f.Close()
	for _, o := range []Options{{Compaction: CompactNever}, {Compaction: CompactNever, Paranoid: true}} {
		s2 := mustOpen(t, dir, o)
		if _, ok := s2.Get(k); ok {
			t.Fatalf("damaged value hit with %+v", o)
		}
		s2.Close()
	}
	s.Close()
}

func benchStore(b *testing.B, n, size int, paranoid bool) (*Store, []Key) {
	s := mustOpen(b, b.TempDir(), Options{Compaction: CompactNever, Paranoid: paranoid})
	keys := make([]Key, n)
	for i := range keys {
		keys[i] = testKey(i)
		s.Put(keys[i], makeValue(keys[i], 0, 0, size-28))
	}
	return s, keys
}

// BenchmarkGetHit looks up values of 100 B to 16 KiB round-robin over 10 000
// keys (values mostly outside the CPU caches, as in a compile) and over 64
// keys (cache-resident: the CPU cost of probe, compare and checksum).
func BenchmarkGetHit(b *testing.B) {
	for _, size := range []int{100, 1024, 16384} {
		for _, n := range []int{10000, 64} {
			b.Run(fmt.Sprintf("%dB/%dkeys", size, n), func(b *testing.B) {
				s, keys := benchStore(b, 10000, size, false)
				defer s.Close()
				keys = keys[:n]
				b.ReportAllocs()
				b.ResetTimer()
				for i := range b.N {
					if _, ok := s.Get(keys[i%len(keys)]); !ok {
						b.Fatal("miss")
					}
				}
			})
		}
	}
}

// BenchmarkGetHitParanoid is the verify-mode hit: every hit checksummed.
func BenchmarkGetHitParanoid(b *testing.B) {
	for _, size := range []int{1024, 16384} {
		b.Run(fmt.Sprintf("%dB/64keys", size), func(b *testing.B) {
			s, keys := benchStore(b, 64, size, true)
			defer s.Close()
			b.ReportAllocs()
			b.ResetTimer()
			for i := range b.N {
				if _, ok := s.Get(keys[i%len(keys)]); !ok {
					b.Fatal("miss")
				}
			}
		})
	}
}

func BenchmarkGetMiss(b *testing.B) {
	s, _ := benchStore(b, 10000, 1024, false)
	defer s.Close()
	keys := make([]Key, 10000)
	for i := range keys {
		keys[i] = testKey(1<<20 + i)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := range b.N {
		if _, ok := s.Get(keys[i%len(keys)]); ok {
			b.Fatal("hit")
		}
	}
}

func BenchmarkPut(b *testing.B) {
	s, keys := benchStore(b, 10000, 0+28, false)
	defer s.Close()
	v := makeValue(keys[0], 0, 0, 1024-28)
	b.ReportAllocs()
	b.ResetTimer()
	for i := range b.N {
		s.Put(keys[i%len(keys)], v)
	}
}

func BenchmarkOpen(b *testing.B) {
	s, _ := benchStore(b, 1000, 1024, false)
	dir := s.dir
	s.Close()
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		s, err := OpenWith(dir, Options{Compaction: CompactNever})
		if err != nil {
			b.Fatal(err)
		}
		s.Close()
	}
}
