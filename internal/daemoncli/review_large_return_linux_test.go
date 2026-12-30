//go:build linux

package daemoncli

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/transport"
)

// reviewSizes measures the journal of node m: frames by kind, the largest of each, and
// for each report in it the size of the RestartOpen that carried it (without the proof).
func (x *labMounts) reviewSizes(m int) (opens int) {
	x.t.Helper()
	var paths []string
	_ = filepath.WalkDir(filepath.Join(x.configs[m].ControlDir, "normal-journal"), func(p string, d fs.DirEntry, err error) error {
		if err == nil && strings.HasSuffix(p, ".hfsn") {
			paths = append(paths, p)
		}
		return err
	})
	slices.Sort(paths)
	count, most := map[uint16]int{}, map[uint16]int{}
	total, reports, tail := 0, 0, 0
	for _, p := range paths {
		raw, err := os.ReadFile(p)
		if err != nil {
			x.t.Fatal(err)
		}
		ref, err := record.NormalReference(raw)
		if err != nil {
			x.t.Logf("%s: %v", filepath.Base(p), err)
			continue
		}
		count[ref.Kind]++
		most[ref.Kind] = max(most[ref.Kind], len(raw))
		total += len(raw)
		switch ref.Kind {
		case record.NormalFragmentKind:
			tail = len(raw)
		case record.NormalLifetimeReportKind:
			reports += len(raw)
			opens = max(opens, reports+tail)
		default:
			tail += len(raw)
		}
	}
	x.t.Logf("node %d: %d frames, %d bytes; count %v, largest %v; largest RestartOpen about %d of %d", m, len(paths), total, count, most, opens, 1<<20-1<<10)
	return opens
}

func (x *labMounts) reviewBackServes(round int, file []byte, want []byte) {
	x.t.Helper()
	begin := time.Now()
	x.await(fmt.Sprintf("return %d", round), func() bool {
		for _, m := range []int{0, 2} {
			if log := x.logs[m].String(); strings.Contains(log, "restart driver failed") || strings.Contains(log, "\"reason\":\"ledger") {
				x.t.Fatalf("return %d: C stays out\nA: %s\nC: %s", round, x.logs[0].String(), x.logs[2].String())
			}
		}
		return x.allReady()
	})
	x.again("A's client", func() bool { x.rpc[0].xid += uint32(1000 * (round + 1)); _, ok := x.tryRead(0, file); return ok })
	x.dial(2)
	x.rpc[2].xid += uint32(1000 * (round + 1))
	if d := time.Since(begin); d > 3*time.Second {
		x.t.Logf("return %d took %v", round, d)
	}
	for _, at := range []int{0, 2} {
		if got := x.readAll(at, file, len(want)); !bytes.Equal(got, want) {
			x.t.Fatalf("daemon %d has other bytes after return %d", at, round)
		}
	}
}

// largeLab is cutLab with the larger volume. A return reads and syncs up to a thousand frames in
// one exchange, which takes long with -race on a busy machine: so the nodes have the time limit
// of the program, not the 4 s of the other tests.
func largeLab(t *testing.T) (*labMounts, *coord.Memory, serveOptions, *cutJournals) {
	t.Helper()
	return fullLab(t, withLabLarge)
}

// fullLab is the same for a test that fills the smaller volume before C returns.
func fullLab(t *testing.T, more ...func(*Config)) (*labMounts, *coord.Memory, serveOptions, *cutJournals) {
	t.Helper()
	x, m, o, c := cutLabWith(t, defaultServeOptions.timeout, more...)
	x.limit = 2 * time.Minute
	return x, m, o, c
}

func be64(b []byte, v uint64) []byte { return binary.BigEndian.AppendUint64(b, v) }

func (x *labMounts) reviewWriteArgs(file []byte, off int, data []byte) []byte {
	return opaque(be32(be32(be64(opaque(nil, file), uint64(off)), uint32(len(data))), 2), data)
}

// Every one of the 255 changes a write of 16 KiB, so C's journal and A's are as long as
// they get; the last one is open. Then returns with nothing new, one more change, and nothing.
func TestReviewLargeReturnMostBytes(t *testing.T) {
	x, m, o, c := largeLab(t)
	file := x.create(0, "file")
	content := []byte{}
	for n := 2; n < 253; n++ {
		at := (n - 2) % 24 * labIOBytes
		data := bytes.Repeat([]byte{byte(n)}, labIOBytes)
		if st := x.writeAt(n%2*2, file, at, data); st != 0 {
			t.Fatalf("WRITE %d: %d", n, st)
		}
		if at == len(content) {
			content = append(content, data...)
		}
		copy(content[at:], data)
	}
	c.arm(record.NormalFragmentKind, false)
	x.endAt(c, 0, 7, x.reviewWriteArgs(file, 0, bytes.Repeat([]byte("n"), labIOBytes)))
	x.back(m, c.of(o), 8)
	x.reviewBackServes(1, file, content)
	x.reviewGone()
	x.back(m, c.of(o), 9)
	x.reviewBackServes(2, file, content)
	c.again(record.NormalChoiceKind, true)
	last := bytes.Repeat([]byte("l"), labIOBytes)
	x.endAt(c, 2, 7, x.reviewWriteArgs(file, labIOBytes, last))
	copy(content[labIOBytes:], last)
	for i := range 2 {
		x.back(m, c.of(o), 10+i)
		x.reviewBackServes(3+i, file, content)
		if i == 0 {
			x.reviewGone()
		}
	}
	x.reviewSizes(0)
	x.reviewSizes(2)
}

func reviewLong(n int) string { return fmt.Sprintf("%03d", n) + strings.Repeat("n", 252) }

// Names of 255 bytes: CREATE, RENAME over a file, LINK and REMOVE, each with its sync, up to the last change,
// and one of them open at each cut.
func TestReviewLargeReturnLongNames(t *testing.T) {
	x, m, o, c := largeLab(t)
	file := x.create(0, "file")
	if st := x.writeAt(0, file, 0, []byte("kept")); st != 0 {
		t.Fatal(st)
	}
	slots, a, b := 3, reviewLong(1), reviewLong(2)
	both := func(from, to string) []byte { return append(x.entry(from), x.entry(to)...) }
	one := func(n int) (uint32, []byte) {
		switch n % 4 {
		case 0:
			return 8, append(x.entry(a), make([]byte, 28)...) // CREATE a
		case 1:
			return 15, append(opaque(nil, file), x.entry(b)...) // LINK file b
		case 2:
			return 14, both(a, b) // RENAME a over b
		}
		return 12, x.entry(b) // REMOVE b
	}
	boot := 8
	for n := 0; slots < 255; n++ {
		proc, args := one(n)
		if n == 61 || n == 122 || n == 183 || slots == 254 {
			c.again(record.NormalChoiceKind, true)
			x.endAt(c, n%2*2, proc, args)
			x.back(m, c.of(o), boot)
			x.reviewBackServes(boot-7, file, []byte("kept"))
			boot++
			slots++
			continue
		}
		if st, _ := x.nfs(n%2*2, proc, args); st != 0 {
			t.Fatalf("change %d (procedure %d): %d", slots, proc, st)
		}
		slots++
	}
	x.reviewGone()
	x.back(m, c.of(o), boot)
	x.reviewBackServes(boot-7, file, []byte("kept"))
	if st := x.writeAt(2, file, 0, []byte("x")); st != 28 {
		t.Errorf("a change too many: %d", st)
	}
	x.reviewSizes(0)
	x.reviewSizes(2)
}

// The names of all links to a file are part of each change of it, and one change has 64 KiB at A
// (docs/design/Core-client-ledger.md, tg5, finding 1). So a file takes a WRITE of 16 KiB with a
// few links only, and with the most links a small one. In both cases the largest WRITE is open
// at the cut and C never had it: C sends its fragment and its DECLINE in the message that has
// 64 KiB. A refused WRITE takes no room, and a REMOVE gives back that of its name.
func TestReviewLargeReturnManyLinks(t *testing.T) {
	x, m, o, c := largeLab(t)
	file, links, size := x.create(0, "file"), 0, labIOBytes
	fill := func(b byte) []byte { return bytes.Repeat([]byte{b}, size) }
	link := func() uint32 {
		st, _ := x.nfs(links%2*2, 15, append(opaque(nil, file), x.entry(reviewLong(links))...))
		if st == 0 {
			links++
		}
		return st
	}
	// open cuts C in a WRITE of size bytes. What a claim takes differs by some bytes from one to
	// the next, so the caller leaves a little room.
	open := func(round int, content []byte) {
		t.Helper()
		t.Logf("%d links and a WRITE of %d bytes", links, size)
		c.again(record.NormalFragmentKind, false)
		x.endAt(c, 0, 7, x.reviewWriteArgs(file, 0, fill('n')))
		x.back(m, c.of(o), 7+round)
		x.reviewBackServes(round, file, content)
	}

	content := fill('k')
	for x.writeAt(0, file, 0, content) == 0 {
		if st := link(); st != 0 || links > 8 {
			t.Fatalf("LINK %d: %d", links, st)
		}
	}
	if links < 2 {
		t.Fatalf("a WRITE of 16 KiB is refused with %d links", links)
	}
	for range 2 { // by the bytes that one claim takes more or less, it could fit yet
		if st := link(); st != 0 {
			t.Fatalf("LINK %d: %d", links, st)
		}
	}
	for range 5 { // a refused one takes nothing
		if st := x.writeAt(0, file, 0, content); st != 28 {
			t.Fatalf("WRITE with %d links: %d", links, st)
		}
	}
	for range 4 { // the two, the one that was too many, and one because it could fit only just
		links--
		if st, _ := x.nfs(2, 12, x.entry(reviewLong(links))); st != 0 {
			t.Fatalf("REMOVE: %d", st)
		}
	}
	if st := x.writeAt(0, file, 0, content); st != 0 {
		t.Fatalf("WRITE after the REMOVE: %d", st)
	}
	size -= 256
	open(1, content)

	for link() == 0 {
		if links > 200 {
			t.Fatal("no end of links")
		}
	}
	if links < 60 {
		t.Fatalf("only %d links", links)
	}
	for size = 4096; ; size -= 256 {
		if size == 0 {
			t.Fatal("no WRITE fits")
		}
		if x.writeAt(0, file, 0, fill('m')) == 0 {
			break
		}
	}
	content = append(fill('m'), content[size:]...)
	size -= 256
	open(2, content)
	x.reviewSizes(0)
	x.reviewSizes(2)
}

// One change in each launch, and so one more launch with a change than A's view once took
// sources (64). The 65th source comes with the write that is open at the last cut.
func TestReviewLargeReturnAChangeInEachLaunch(t *testing.T) {
	x, m, o, c := largeLab(t)
	file := x.create(0, "file")
	for i := range transport.MaxReturns {
		want := fmt.Appendf(nil, "%03d", i)
		if st := x.writeAt(2, file, 0, want); st != 0 {
			t.Fatalf("launch %d: WRITE: %d", i+1, st)
		}
		if i == transport.MaxReturns-1 {
			c.again(record.NormalChoiceKind, true)
			want = []byte("end")
			x.endAt(c, 0, 7, x.reviewWriteArgs(file, 0, want))
		} else {
			_ = x.rpc[2].conn.Close()
			x.reviewGone()
		}
		x.back(m, c.of(o), 8+i)
		x.reviewBackServes(i+1, file, want)
	}
	x.send(2, 7, x.reviewWriteArgs(file, 0, []byte("new")))
	_ = x.rpc[2].conn.SetDeadline(time.Now().Add(15 * time.Second))
	if st := x.receive(2); st != 0 {
		t.Fatalf("the first WRITE after return 64: %d\nA: %s", st, x.logs[0].String())
	}
}
