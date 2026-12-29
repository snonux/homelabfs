//go:build linux

package daemoncli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/replication/origin"
)

// reviewJournals calls act once, right behind the append of a frame of kind. C lives on.
type reviewJournals struct {
	normalnode.Journals
	mu   sync.Mutex
	kind uint16
	act  func()
	done chan struct{}
}

type reviewJournal struct {
	*normalnode.SharedJournal
	c *reviewJournals
}

func (c *reviewJournals) Open(ctx context.Context, stream record.OriginStream) (origin.Source, uint64, error) {
	src, next, err := c.Journals.Open(ctx, stream)
	if err != nil {
		return nil, 0, err
	}
	return &reviewJournal{src.(*normalnode.SharedJournal), c}, next, nil
}

func (j *reviewJournal) Append(ctx context.Context, frame []byte) (record.NormalRef, error) {
	ref, err := j.SharedJournal.Append(ctx, frame)
	j.c.mu.Lock()
	defer j.c.mu.Unlock()
	if err == nil && j.c.kind != 0 && ref.Kind == j.c.kind {
		j.c.kind = 0
		j.c.act()
		close(j.c.done)
	}
	return ref, err
}

func reviewLab(t *testing.T) (*labMounts, *coord.Memory, serveOptions, *reviewJournals) {
	t.Helper()
	c := &reviewJournals{done: make(chan struct{})}
	testOrderedOptions = func(m int, o *serveOptions) {
		if m == 2 {
			o.wrapJournals = func(j normalnode.Journals) normalnode.Journals { c.Journals = j; return c }
		}
	}
	t.Cleanup(func() { testOrderedOptions = nil })
	x, m, o := restartLab(t)
	return x, m, o, c
}

// The session between A and C is lost at one step of a WRITE, and C's daemon lives on
// without another session. Its log tells the operator that the run can go on. Then C is
// rebooted.
func TestReviewOpenWriteSessionLostBeforeTheReboot(t *testing.T) {
	for name, kind := range map[string]uint16{"fragment": record.NormalFragmentKind, "choice": record.NormalChoiceKind,
		"result": record.NormalResultKind, "sync": record.NormalBarrierKind} {
		t.Run(name, func(t *testing.T) {
			x, m, o, c := reviewLab(t)
			file := x.create(0, "file")
			if st := x.write(0, file, "before"); st != 0 {
				t.Fatal(st)
			}
			r := x.serves[0].node.Replication()
			node := x.serves[2].node.Identity().Node
			old, ok := r.SessionWith(node)
			if !ok {
				t.Fatal("no session")
			}
			c.mu.Lock()
			c.kind, c.act = kind, func() { r.CloseSession(old) }
			c.mu.Unlock()
			x.send(2, 7, x.writeArgs(file, "during"))
			<-c.done
			x.await("C's word", func() bool { return strings.Contains(x.logs[2].String(), "The run can go on") })
			time.Sleep(time.Second)
			if now, ok := r.SessionWith(node); ok { // authz gives a launch of a lab mount one session
				t.Fatalf("C has another session with A: %v", now)
			}
			x.stopOne(2)
			x.await("A's word", func() bool { return strings.Contains(x.logs[0].String(), "node C is gone") })
			x.back(m, o, 8)
			time.Sleep(2 * time.Second)
			if strings.Contains(x.logs[2].String(), "restart driver failed") {
				t.Fatalf("C stays out: %s", x.logs[2].String())
			}
			x.await("C's return", x.allReady)
			var got string
			x.again("A's client", func() bool { g, ok := x.tryRead(0, file); got = g; return ok })
			t.Logf("%s: A reads %q", name, got)
			x.goesOn(file, got)
		})
	}
}

// reviewTear cuts n bytes from the end of the last frame of C's journal, which has a
// file for each frame here. n 0 leaves an empty file.
func reviewTear(t *testing.T, x *labMounts, n int64) {
	t.Helper()
	last := ""
	err := filepath.WalkDir(filepath.Join(x.configs[2].ControlDir, "normal-journal"), func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(p, ".hfsn") && filepath.Base(p) > filepath.Base(last) {
			last = p
		}
		return err
	})
	if err != nil || last == "" {
		t.Fatal(last, err)
	}
	if err := os.Remove(filepath.Join(x.configs[2].ControlDir, endsFile)); err != nil {
		t.Fatal(err) // a power cut leaves no note of a clean stop
	}
	st, err := os.Stat(last)
	if err == nil {
		if n == 0 {
			n = st.Size()
		}
		err = os.Truncate(last, st.Size()-n)
	}
	if err != nil {
		t.Fatal(err)
	}
}

// Power is cut while C writes a frame: only a part of it is on the disk, or an empty file.
// It counts as never written.
func TestReviewOpenWriteTornFrame(t *testing.T) {
	for name, tc := range map[string]struct {
		kind  uint16
		empty bool
		want  string // "": C stays out
	}{
		"fragment":     {record.NormalFragmentKind, false, ""},
		"choice":       {record.NormalChoiceKind, false, "before"},
		"empty choice": {record.NormalChoiceKind, true, "before"},
		"result":       {record.NormalResultKind, false, "during"},
		"empty result": {record.NormalResultKind, true, "during"},
		"sync":         {record.NormalBarrierKind, false, "during"},
		"empty sync":   {record.NormalBarrierKind, true, "during"},
	} {
		t.Run(name, func(t *testing.T) {
			x, m, o, c := cutLab(t)
			file := x.create(0, "file")
			if st := x.write(0, file, "before"); st != 0 {
				t.Fatal(st)
			}
			c.arm(tc.kind, true)
			x.endAt(c, 0, 7, x.writeArgs(file, "during"))
			reviewTear(t, x, map[bool]int64{false: 9}[tc.empty])
			x.back(m, o, 8)
			if tc.want == "" {
				x.staysOut(file)
				return
			}
			x.goesOn(file, tc.want)
			aside, err := filepath.Glob(filepath.Join(x.configs[2].ControlDir, "normal-journal", "origin-v3", "torn-evidence", "*", "*", "*", "*", "*", "*", "*", "*.partial"))
			if err != nil || len(aside) != 1 {
				t.Fatalf("set aside: %q %v", aside, err)
			}
		})
	}
}

func (x *labMounts) staysOut(file []byte) {
	x.t.Helper()
	x.await("C's word", func() bool {
		return strings.Contains(x.logs[2].String(), "restart driver failed") || strings.Contains(x.logs[2].String(), "restart driver stopped")
	})
	if waits, st := x.reviewWaits(file, time.Second); !waits {
		x.t.Fatalf("A answered %d", st)
	}
}

// A frame that C once said was durable is damaged now. That is no torn write: C stays out.
func TestReviewTornFrameThatWasDurable(t *testing.T) {
	x, m, o := restartLab(t)
	file := x.create(0, "file")
	if st := x.write(0, file, "kept"); st != 0 {
		t.Fatal(st)
	}
	x.stopOne(2)
	x.await("A's word", func() bool { return strings.Contains(x.logs[0].String(), "node C is gone") })
	reviewTear(t, x, 9)
	x.back(m, o, 8)
	x.staysOut(file)
}

// Both clients have calls under way at each step of C.
func TestReviewOpenWriteUnderLoad(t *testing.T) {
	for _, kind := range []uint16{record.NormalFragmentKind, record.NormalChoiceKind, record.NormalResultKind, record.NormalBarrierKind} {
		t.Run(itoa(int(kind)), func(t *testing.T) {
			x, m, o, c := cutLab(t)
			a, b := x.create(0, "a"), x.create(2, "b")
			for i := range 3 {
				if x.write(0, a, "a"+itoa(i)) != 0 || x.write(2, b, "b"+itoa(i)) != 0 {
					t.Fatal("WRITE")
				}
			}
			y := x.caller(2)
			c.arm(kind, true)
			y.send(2, 7, x.writeArgs(b, "yy"))
			x.send(2, 7, x.writeArgs(a, "zz"))
			x.endAt(c, 0, 7, x.writeArgs(b, "xx"))
			x.back(m, o, 8)
			x.await("C's return", x.allReady)
			var ga, gb string
			x.again("a", func() bool { g, ok := x.tryRead(0, a); ga = g; return ok })
			_, gb = x.read(0, b)
			t.Logf("a %q b %q", ga, gb)
			if ga != "a2" && ga != "zz" || gb != "b2" && gb != "xx" && gb != "yy" {
				t.Errorf("a %q b %q", ga, gb)
			}
			x.goesOn(b, gb)
		})
	}
}

// The last change that the volume has room for is open when C stops.
// With the mode of the root and the CREATE it is the 63rd slot.
func TestReviewOpenWriteWhenFull(t *testing.T) {
	x, m, o, c := cutLab(t)
	file := x.create(0, "file")
	for i := range 60 {
		if st := x.write(0, file, "n"+itoa(100+i)); st != 0 {
			t.Fatalf("WRITE %d: %d: %s", i, st, x.logs[2].String())
		}
	}
	c.arm(record.NormalResultKind, false)
	x.endAt(c, 0, 7, x.writeArgs(file, "last"))
	x.back(m, o, 8)
	x.await("C's return", x.allReady)
	x.again("A's client", func() bool { got, ok := x.tryRead(0, file); return ok && x.same(got, "last") })
	if st := x.write(0, file, "more"); st != 28 {
		t.Fatalf("WRITE when full: %d", st)
	}
	x.rpc[0].commit(t, file)
}
