package normalnode

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/checkpoint/startproof"
	"git.buetow.org/homelabfs/internal/fsapi"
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
		return waits > 3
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
	slot := func(n int) error { return fmt.Errorf("slot %d: %w", n, fsapi.Unavailable) }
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
		"a failure":            {{0, on, nil, broken, false, true}, {time.Second, on, nil, broken, false, true}, {patience, on, nil, fsapi.Unavailable, true, true}, {time.Second, on, slot(7), none, false, false}},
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
