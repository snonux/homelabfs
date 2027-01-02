package normalnode

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/checkpoint/startproof"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
)

// A's tries lack C's last frames again and again, as on a slow machine whose C is only on its way back. Until that stood for the time that a
// start may take, a client is told to wait, and not that there is no room.
func TestAFullViewWaitsForACopyThatIsBehind(t *testing.T) {
	w := newBelowWorld(t, 7921, 10)
	edit := w.edit
	w.edit = func(m int, s *startsConfig) { edit(m, s); s.pause = time.Hour }
	f := &mix6f1{cutWorld: w}
	w.serve()
	w.readyChecked()
	f.writes(4)
	f.open()
	w.agreed(0)
	if _, ok := f.toldC(f.asksOfC("the last of C")); !ok {
		t.Fatal("no answer at C")
	}
	at := f.head()
	w.isCutOff()
	hash := review6bHash(t, w.authority)
	n, waits, lacks := 0, 0, false
	w.until("a full view, and tries that lack the same", func() bool {
		if n++; n%3 == 0 {
			lacks = lacks || w.reported(roleA, "no start for want of frames")
			if d := f.asks(fmt.Sprint("filling ", n)).status().Denied; d != nil {
				if lacks {
					waits++
				}
				if fsapi.Errno(d.Code) != fsapi.Unavailable {
					t.Fatalf("a client is told %v", d)
				}
			}
		}
		return waits > 0
	})
	if !w.nodes[roleA].r.roomBelowStarts(hash) {
		t.Error("A expects no room")
	}
	w.returns()
	f.roomy()
	f.writes(3)
	w.agreed(at)
}

// What A's tries find, and when a full view expects no more room.
func TestWhenTriesExpectNoRoom(t *testing.T) {
	const patience = time.Minute
	none := fmt.Errorf("%w: here", startproof.ErrNoPlace)
	slot := func(n uint64) error { return lacking{n, fmt.Errorf("slot %d: %w", n, fsapi.Unavailable)} }
	broken := errors.New("a disk that fails")
	over, end := context.WithCancel(t.Context())
	end()
	type try struct {
		after      time.Duration
		ctx        context.Context
		short, err error
		stuck      bool
		says       bool
	}
	on := t.Context()
	for what, tries := range map[string][]try{
		"the same frames":      {{0, on, slot(7), none, false, false}, {time.Second, on, slot(7), none, false, true}, {58 * time.Second, on, slot(7), none, false, true}, {time.Second, on, slot(7), none, true, true}, {time.Second, on, nil, nil, false, false}},
		"other frames":         {{0, on, slot(7), none, false, false}, {patience, on, slot(8), none, false, false}, {time.Second, on, slot(8), none, false, true}, {patience, on, slot(8), none, true, true}, {time.Second, on, slot(9), none, false, false}},
		"an open transaction":  {{0, on, slot(7), none, false, false}, {patience, on, nil, none, false, false}, {time.Second, on, slot(7), none, false, false}},
		"a failure":            {{0, on, nil, broken, false, true}, {time.Second, on, nil, broken, false, true}, {patience, on, nil, fsapi.Unavailable, true, true}, {time.Second, on, nil, nil, false, false}},
		"failures and a lack":  {{0, on, slot(7), none, false, false}, {30 * time.Second, on, nil, broken, false, true}, {30 * time.Second, on, slot(7), none, true, true}, {time.Second, on, nil, broken, true, true}, {time.Second, on, slot(8), none, false, false}},
		"back and forth":       {{0, on, slot(7), none, false, false}, {time.Second, on, slot(8), none, false, false}, {30 * time.Second, on, slot(7), none, false, true}, {30 * time.Second, on, slot(8), none, true, true}},
		"the end of the round": {{0, on, nil, broken, false, true}, {patience, over, nil, context.Canceled, false, true}, {time.Second, on, nil, broken, true, true}, {time.Second, over, nil, context.Canceled, true, true}},
	} {
		s, now := &startRound{}, time.Now()
		for i, try := range tries {
			now = now.Add(try.after)
			if err := s.found(try.ctx, try.short, try.err, now, patience); (err != nil) != try.says || s.stuck.Load() != try.stuck {
				t.Errorf("%s, try %d: %v, and no room to expect: %v", what, i, err, s.stuck.Load())
			}
		}
	}
}

type reviewBadTakeovers struct{}

func (reviewBadTakeovers) Load(context.Context, record.Hash) (origintxn.Takeover, bool, error) {
	return origintxn.Takeover{}, false, errors.New("the store of takeovers cannot be read")
}

// heldTakeovers answers only once it may.
type heldTakeovers struct {
	takeoverLoader
	may chan struct{}
}

func (h heldTakeovers) Load(ctx context.Context, hash record.Hash) (origintxn.Takeover, bool, error) {
	select {
	case <-h.may:
		return h.takeoverLoader.Load(ctx, hash)
	case <-ctx.Done():
		return origintxn.Takeover{}, false, ctx.Err()
	}
}

// B works on a start for longer than the pause after which A reports it, as on a busy machine. That is no B that is away: clients wait.
func TestAFullViewWaitsForAPartnerThatIsSlow(t *testing.T) {
	w := newBelowWorld(t, 7922, 6)
	edit, may := w.edit, make(chan struct{})
	w.edit = func(m int, s *startsConfig) {
		edit(m, s)
		if s.pause = 4 * time.Second; m == roleB {
			s.takeovers = heldTakeovers{s.takeovers, may}
		}
	}
	w.serve()
	w.readyChecked()
	n, waits := 0, 0
	w.until("a full view, and a B that says nothing for long", func() bool {
		n++
		d := w.asks(fmt.Sprint("fill ", n)).status().Denied
		if d != nil && fsapi.Errno(d.Code) != fsapi.Unavailable {
			t.Fatalf("a client is told %v", fsapi.Errno(d.Code))
		}
		if d != nil && w.reported(roleA, "WAITING(start)", "has not made the start") {
			waits++
		}
		return waits > 0
	})
	close(may)
	w.room(2)
	w.more()
}

// Each try of A fails for good, before it reads a frame.
func TestAFullViewEndsToWaitForTriesThatFail(t *testing.T) {
	w := newBelowWorld(t, 7931, 6)
	edit := w.edit
	w.edit = func(m int, s *startsConfig) {
		edit(m, s)
		if s.pause = 100 * time.Millisecond; m == roleA {
			s.takeovers = reviewBadTakeovers{}
		}
	}
	w.serve()
	w.readyChecked()
	hash := review6bHash(t, w.authority)
	n, full, code := 0, time.Time{}, fsapi.Errno(0)
	w.until("a long time of a full view", func() bool {
		if s := w.asks(fmt.Sprint("fill ", n)).status(); s.Denied != nil {
			if code = fsapi.Errno(s.Denied.Code); full.IsZero() {
				full = time.Now()
			}
		}
		n++
		return !full.IsZero() && time.Since(full) > 3*time.Second
	})
	if w.nodes[roleA].r.roomBelowStarts(hash) || code != fsapi.NoSpace {
		t.Errorf("3 s of failed tries with a patience of 100 ms, and A still expects room; a client is told %v", code)
	}
}

// Two streams are missing whole. The error names one of them, by the order of a map.
func TestALackIsTheSameWhateverItsText(t *testing.T) {
	w := newBelowWorld(t, 7932, 10)
	w.serveBelow(1)
	for range 4 {
		w.more()
		w.room(5)
	}
	w.until("an agreed start", func() bool { _, ok := w.stores[roleA].Agreed(); return ok })
	w.more()
	c := w.svc[roleA]
	r := c.current()
	p, err := c.startProver(t.Context(), r, w.authority)
	if err != nil {
		t.Fatal(err)
	}
	frames := p.frames
	p.frames = func(ctx context.Context, a record.NormalAuthority, start *origintxn.Start, through uint64) (streamFrames, error) {
		out, err := frames(ctx, a, start, through)
		for i := range out.journals {
			if out.journals[i].Node != w.nodes[roleA].launch.Node {
				out.journals[i].Frames = nil
			}
		}
		return out, err
	}
	base, ok := p.starts.Agreed()
	if !ok {
		t.Fatal("no agreed start")
	}
	texts := map[string]int{}
	s, now, stuck := &startRound{}, time.Now(), 0
	for range 12 {
		_, short, err := p.make(t.Context(), w.authority, base.Digest)
		texts[fmt.Sprint(short, " / ", errors.Is(err, startproof.ErrNoPlace))]++
		now = now.Add(6 * time.Second)
		_ = s.found(t.Context(), short, err, now, time.Minute)
		if s.stuck.Load() {
			stuck++
		}
	}
	if stuck != 2 {
		t.Errorf("of 12 tries, 6 s apart that lack the same, in %d texts, %d expect no room", len(texts), stuck)
	}
}
