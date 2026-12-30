//go:build linux

package daemoncli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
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

// Shared is for the catch-up, which only reads what is there.
func (c *cutJournals) Shared() *normalnode.SharedJournals {
	return c.Journals.(*normalnode.SharedJournals)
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

// again arms the journal of C's next launch or of the same one, after a cut or none.
func (c *cutJournals) again(kind uint16, behind bool) {
	c.mu.Lock()
	c.hit, c.dead = make(chan struct{}), make(chan struct{})
	c.mu.Unlock()
	c.arm(kind, behind)
}

// of is o for a launch of C with this journal.
func (c *cutJournals) of(o serveOptions) serveOptions {
	o.wrapJournals = func(j normalnode.Journals) normalnode.Journals { c.Journals = j; return c }
	return o
}

func (c *cutJournals) end() error {
	c.mu.Lock()
	hit, dead := c.hit, c.dead
	c.mu.Unlock()
	close(hit)
	<-dead
	return errors.New("the test ended this node")
}

// cutLab is restartLab with the journal of C's first launch in the test's hand.
func cutLab(t *testing.T, more ...func(*Config)) (*labMounts, *coord.Memory, serveOptions, *cutJournals) {
	t.Helper()
	return cutLabWith(t, 0, more...)
}

// cutLabWith is cutLab whose nodes have that time limit; 0 leaves the short one of the tests.
func cutLabWith(t *testing.T, limit time.Duration, more ...func(*Config)) (*labMounts, *coord.Memory, serveOptions, *cutJournals) {
	t.Helper()
	set := func(o *serveOptions) { o.timeout = cmp.Or(limit, o.timeout) }
	x, m, o, c := cutLabFor(t, set, more...)
	set(&o)
	return x, m, o, c
}

// cutLabFor is cutLab with other options of each node's first start.
func cutLabFor(t *testing.T, set func(*serveOptions), more ...func(*Config)) (*labMounts, *coord.Memory, serveOptions, *cutJournals) {
	t.Helper()
	c := &cutJournals{hit: make(chan struct{}), dead: make(chan struct{})}
	testOrderedOptions = func(m int, o *serveOptions) {
		set(o)
		if m == 2 {
			*o = c.of(*o)
		}
	}
	t.Cleanup(func() { testOrderedOptions = nil })
	x, m, o := restartLab(t, more...)
	return x, m, o, c
}

// endAt sends one call to daemon m and stops C where the journal cuts it.
func (x *labMounts) endAt(c *cutJournals, m int, proc uint32, args []byte) {
	x.t.Helper()
	x.send(m, proc, args)
	select {
	case <-c.hit:
	case <-time.After(cmp.Or(x.limit, 20*time.Second)):
		x.t.Fatal("C never came to the cut")
	}
	timer := time.AfterFunc(300*time.Millisecond, func() { close(c.dead) }) // C is stopping by then
	defer timer.Stop()
	x.stopOne(2)
	x.await("A's word", func() bool {
		log := x.logs[0].String()
		return strings.LastIndex(log, "node C is gone") > strings.LastIndex(log, "node C is back")
	})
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

// C comes back many times: after a stop at each step of a write and of a sync, after no
// change at all, and after a plain stop. Each launch ends what the one before it left open.
func TestLabRestartAgainAndAgain(t *testing.T) {
	x, m, o, c := cutLab(t)
	file := x.create(0, "file")
	if st := x.write(0, file, "before"); st != 0 {
		t.Fatalf("WRITE: %d", st)
	}
	has, boot := "before", 7
	for i, tc := range []struct {
		kind    uint16 // 0: nothing is under way
		behind  bool
		happens bool
	}{
		{record.NormalFragmentKind, false, false},
		{0, false, false}, // the launch that ended a write it never had wrote nothing else
		{record.NormalFragmentKind, false, false},
		{record.NormalFragmentKind, true, false},
		{record.NormalResultKind, false, true},
		{record.NormalBarrierKind, false, true},
		{record.NormalChoiceKind, false, false},
		{record.NormalBarrierKind, true, true},
		{record.NormalResultKind, true, true},
		{record.NormalChoiceKind, true, true},
		{0, false, false},
	} {
		data := fmt.Sprintf("new%03d", i)
		if tc.kind == 0 {
			x.stopOne(2)
			x.await("A's word", func() bool {
				log := x.logs[0].String()
				return strings.LastIndex(log, "node C is gone") > strings.LastIndex(log, "node C is back")
			})
		} else {
			c.again(tc.kind, tc.behind)
			x.endAt(c, i%2*2, 7, x.writeArgs(file, data))
		}
		if tc.happens {
			has = data
		}
		boot++
		x.back(m, c.of(o), boot)
		x.await("C's return", x.allReady)
		x.again("A's client", func() bool { got, ok := x.tryRead(0, file); return ok && x.same(got, has) })
		x.dial(2)
		if st, got := x.read(2, file); st != 0 || got != has {
			t.Fatalf("return %d: READ at C: %d %q, want %q", i, st, got, has)
		}
	}
	x.goesOn(file, has)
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
