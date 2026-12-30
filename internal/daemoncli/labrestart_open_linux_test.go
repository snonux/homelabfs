//go:build linux

package daemoncli

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/replication/origin"
)

// cutJournals ends node C at one append to its journal: right before the frame of the
// armed kind is on the disk, or right after, before anybody hears of it.
type cutJournals struct {
	normalnode.Journals
	mu     sync.Mutex
	kind   uint16
	behind bool
	hit    chan struct{}
	dead   chan struct{}
}

type cutJournal struct {
	*normalnode.SharedJournal
	c *cutJournals
}

func (c *cutJournals) Open(ctx context.Context, stream record.OriginStream) (origin.Source, uint64, error) {
	src, next, err := c.Journals.Open(ctx, stream)
	if err != nil {
		return nil, 0, err
	}
	return &cutJournal{src.(*normalnode.SharedJournal), c}, next, nil
}

func (c *cutJournals) arm(kind uint16, behind bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.kind, c.behind = kind, behind
}

func (j *cutJournal) Append(ctx context.Context, frame []byte) (record.NormalRef, error) {
	ref, err := record.NormalReference(frame)
	if err != nil {
		return ref, err
	}
	j.c.mu.Lock()
	cut, behind := j.c.kind != 0 && ref.Kind == j.c.kind, j.c.behind
	if cut {
		j.c.kind = 0
	}
	j.c.mu.Unlock()
	if cut && !behind {
		return ref, j.c.end()
	}
	ref, err = j.SharedJournal.Append(ctx, frame)
	if cut && err == nil {
		err = j.c.end()
	}
	return ref, err
}

func (c *cutJournals) end() error {
	close(c.hit)
	<-c.dead
	return errors.New("the test ended this node")
}

// cutLab is restartLab with the journal of C's first launch in the test's hand.
func cutLab(t *testing.T) (*labMounts, *coord.Memory, serveOptions, *cutJournals) {
	t.Helper()
	c := &cutJournals{hit: make(chan struct{}), dead: make(chan struct{})}
	testOrderedOptions = func(m int, o *serveOptions) {
		if m == 2 {
			o.wrapJournals = func(j normalnode.Journals) normalnode.Journals { c.Journals = j; return c }
		}
	}
	t.Cleanup(func() { testOrderedOptions = nil })
	x, m, o := restartLab(t)
	return x, m, o, c
}

// endAt sends one call to daemon m and stops C where the journal cuts it.
func (x *labMounts) endAt(c *cutJournals, m int, proc uint32, args []byte) {
	x.t.Helper()
	x.send(m, proc, args)
	select {
	case <-c.hit:
	case <-time.After(20 * time.Second):
		x.t.Fatal("C never came to the cut")
	}
	timer := time.AfterFunc(300*time.Millisecond, func() { close(c.dead) }) // C is stopping by then
	defer timer.Stop()
	x.stopOne(2)
	x.await("A's word", func() bool { return strings.Contains(x.logs[0].String(), "node C is gone") })
}

// Node C stops at each step of a write, sent by either client. The write is there
// afterwards if C had decided for it, else it is not, and both ends go on.
func TestLabRestartEndsAnOpenWrite(t *testing.T) {
	for name, tc := range map[string]struct {
		kind   uint16
		behind bool
		want   string
	}{
		"saved":            {record.NormalFragmentKind, true, "before"},
		"saved, A knows":   {record.NormalChoiceKind, false, "before"},
		"decided":          {record.NormalChoiceKind, true, "during"},
		"decided, A knows": {record.NormalResultKind, false, "during"},
		"finished":         {record.NormalResultKind, true, "during"},
	} {
		for _, from := range []int{0, 2} {
			t.Run(name+" from "+itoa(from), func(t *testing.T) {
				x, m, o, c := cutLab(t)
				file := x.create(0, "file")
				if st := x.write(0, file, "before"); st != 0 {
					t.Fatalf("WRITE: %d", st)
				}
				c.arm(tc.kind, tc.behind)
				x.endAt(c, from, 7, x.writeArgs(file, "during"))
				x.back(m, o, 8)
				x.goesOn(file, tc.want)
			})
		}
	}
}

// goesOn checks that both ends serve want, and then take writes and syncs again.
func (x *labMounts) goesOn(file []byte, want string) {
	x.t.Helper()
	x.await("C's return", x.allReady)
	x.again("A's client", func() bool { got, ok := x.tryRead(0, file); return ok && x.same(got, want) })
	x.dial(2)
	if st, got := x.read(2, file); st != 0 || got != want {
		x.t.Fatalf("READ at C: %d %q, want %q", st, got, want)
	}
	for _, m := range []int{0, 2} {
		data := "after" + itoa(m)
		if st := x.write(m, file, data); st != 0 {
			x.t.Fatalf("WRITE at daemon %d: %d\nA: %s\nC: %s", m, st, x.logs[0].String(), x.logs[2].String())
		}
		for _, r := range []int{0, 2} {
			if st, got := x.read(r, file); st != 0 || got != data {
				x.t.Fatalf("READ at daemon %d: %d %q", r, st, got)
			}
		}
	}
}

func (x *labMounts) same(got, want string) bool {
	if got != want {
		x.t.Fatalf("A reads %q, want %q", got, want)
	}
	return true
}

// Node C stops at each step of a sync, here the one that every WRITE ends with.
func TestLabRestartEndsAnOpenSync(t *testing.T) {
	for name, behind := range map[string]bool{"not saved": false, "saved": true} {
		for _, from := range []int{0, 2} {
			t.Run(name+" from "+itoa(from), func(t *testing.T) {
				x, m, o, c := cutLab(t)
				file := x.create(0, "file")
				if st := x.write(0, file, "before"); st != 0 {
					t.Fatalf("WRITE: %d", st)
				}
				c.arm(record.NormalBarrierKind, behind)
				x.endAt(c, from, 7, x.writeArgs(file, "during"))
				x.back(m, o, 8)
				x.goesOn(file, "during")
			})
		}
	}
}

// A write that A granted and that never came to C's disk: C saves A's grant and declines it,
// so the write is not there. Its frames fit too when it is as large as the mount takes.
func TestLabRestartEndsAnUnsavedWrite(t *testing.T) {
	for name, data := range map[string]string{"small": "during", "large": strings.Repeat("0123456789abcdef", labIOBytes/16)} {
		for _, from := range []int{0, 2} {
			t.Run(name+" from "+itoa(from), func(t *testing.T) {
				x, m, o, c := cutLab(t)
				file := x.create(0, "file")
				if st := x.write(0, file, "before"); st != 0 {
					t.Fatalf("WRITE: %d", st)
				}
				c.arm(record.NormalFragmentKind, false)
				x.endAt(c, from, 7, x.writeArgs(file, data))
				x.back(m, o, 8)
				x.goesOn(file, "before")
			})
		}
	}
}

// The frames of a write with the most data that the mount takes at once fit too.
func TestLabRestartEndsALargeWrite(t *testing.T) {
	x, m, o, c := cutLab(t)
	file := x.create(0, "file")
	data := strings.Repeat("0123456789abcdef", labIOBytes/16)
	c.arm(record.NormalChoiceKind, true)
	x.endAt(c, 0, 7, x.writeArgs(file, data))
	x.back(m, o, 8)
	x.await("C's return", x.allReady)
	x.again("A's client", func() bool { got, ok := x.tryRead(0, file); return ok && x.same(got, data[:4096]) })
}
