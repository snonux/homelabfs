package normalnode

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/promise"
	"git.buetow.org/homelabfs/internal/vfs"
)

// The end of a node beside a takeover step at a disk that hangs (C68, T6 slice 6i-2b, task ad5;
// docs/spec/Takeover/16-the-steps-at-a-serving-node.md, "An ask and its time"). If the disk returns in
// time everything is closed, and the next launch has the answer. If not, nothing at all is closed.
func TestANodeEndsBesideAStepAtTheDisk(t *testing.T) {
	for _, returns := range []bool{true, false} {
		h := newHeldNode(t, &TakeoverOptions{Pause: time.Nanosecond})
		h.grants.say(errAway)
		h.cfg.Transport.Timeout = 1500 * time.Millisecond
		if returns {
			h.cfg.Transport.Timeout = 30 * time.Second
		}
		n := h.start()
		if n.askTime != h.cfg.Transport.Timeout*2/3 {
			t.Fatal(n.askTime)
		}
		root := h.answersOn(n)
		n.services = append(n.services, n.takeover.answers) // that of answersOn
		closed := false
		if err := n.Attach(closer(func() error { closed = true; return nil })); err != nil {
			t.Fatal(err)
		}
		root.mu.Lock()
		root.hang = true
		root.mu.Unlock()
		door, told := h.steps(n), make(chan error, 1)
		go func() { _, err := askDoor(t.Context(), door, h.ask(n, participant.StepGate)); told <- err }()
		<-root.hangs
		began, ended := time.Now(), make(chan error, 1)
		go func() { ended <- n.Close() }()
		if err := <-told; !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal(err)
		}
		if returns {
			select {
			case err := <-ended:
				t.Fatalf("the end does not wait for the step: %v", err)
			case <-time.After(50 * time.Millisecond):
			}
			close(root.let)
		}
		err := <-ended
		if returns {
			if err != nil || !closed || n.takeover.answers.Held(record.Hash{}) == nil || h.answersStored(n) != 1 {
				t.Fatalf("%v, closed %v, %d answers", err, closed, h.answersStored(n))
			}
			continue
		}
		if !errors.Is(err, participant.ErrHangs) || closed || time.Since(began) < n.askTime {
			t.Fatalf("after %v: %v, closed %v", time.Since(began), err, closed)
		}
		if _, err := Start(t.Context(), h.cfg); err == nil {
			t.Fatal("another launch beside a step that still runs")
		}
		if err := n.Attach(closer(func() error { return nil })); err != nil {
			t.Fatalf("it closes: %v", err)
		}
		if err := n.Close(); !errors.Is(err, participant.ErrHangs) {
			t.Fatalf("a second end: %v", err)
		}
		close(root.let)
		for end := time.Now().Add(gcWait); h.answersStored(n) != 1; time.Sleep(time.Millisecond) {
			if time.Now().After(end) {
				t.Fatal("the store was closed under the step")
			}
		}
	}
}

// The ledger of a node waits for none of its locks longer than the ask (C54): the one of all journals
// while another one opens, that of the open journal while somebody writes, also one who came after the
// first look, and that of B's roles.
func TestTheLedgerGivesUpEachLock(t *testing.T) {
	s := newServingWorld(t)
	s.begin("first", 1000)
	r := s.nodes[roleA].r
	stream := originStream(s.authority, r.local.Node, r.roles.cfg.Journal)
	own := s.shared[roleA].opened(stream)
	kept := &KeptPartners{kept: map[record.Hash]*KeptPartner{r.hash: {}}}
	partner := kept.kept[r.hash]
	ledger := partnerLedger{streamLedger{s.shared[roleA], s.authority, r.local.Node, r.roles.cfg.Journal}, kept}
	preserve := func(ctx context.Context) error { _, _, err := ledger.Preserve(ctx); return err }
	last := func(ctx context.Context) error { _, _, err := ledger.Last(ctx); return err }
	for name, c := range map[string]struct {
		lock interface {
			Lock()
			Unlock()
		}
		ask func(context.Context) error
	}{
		"D4, another journal opens": {&s.shared[roleA].mu, preserve},
		"C2, another journal opens": {&s.shared[roleA].mu, last},
		"D4, a writer":              {&own.lock, preserve},
		"C2, a writer":              {&own.lock, last},
		"D4, a step of B":           {&partner.lock, preserve},
	} {
		c.lock.Lock()
		ctx, end := context.WithTimeout(t.Context(), 20*time.Millisecond)
		told := make(chan error, 1)
		go func() { told <- c.ask(ctx) }()
		select {
		case err := <-told:
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("%s: %v", name, err)
			}
		case <-time.After(gcWait):
			t.Errorf("%s: waits for the lock", name)
		}
		end()
		c.lock.Unlock()
	}
	if t.Failed() {
		return
	}
	if err := last(t.Context()); err != nil {
		t.Fatal(err)
	}
}

// The journals' own lock is not kept by one who waits for an append that hangs: an open journal that is
// asked for beside it gives up with its context, and others go on.
func TestAJournalIsAskedForBesideAnAppendThatHangs(t *testing.T) {
	disk := &hookedDisk{Simulator: newSyncDisk(t).Simulator}
	journals := NewSharedJournals(disk, sharedLimits)
	auth := record.NormalAuthority{Cluster: id(1), RecoveryGeneration: id(11), Volumes: []record.NormalVolume{{Volume: id(20), Generation: id(21), Configuration: id(22), Epoch: 1}}}
	node, stream, other := id(2), originStream(auth, id(2), id(30)), originStream(auth, id(2), id(31))
	j, err := journals.Journal(t.Context(), stream)
	if err != nil {
		t.Fatal(err)
	}
	stuck, free, wrote := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	var syncs atomic.Int64
	hang := func() {
		if syncs.Add(1) == 1 {
			close(stuck)
			<-free
		}
	}
	disk.before.Store(&hang)
	go func() {
		_, err := j.Append(context.Background(), ownFrameOf(t, stream, 1, record.Launch{Node: node, Incarnation: id(9)}))
		wrote <- err
	}()
	<-stuck
	ctx, end := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer end()
	if _, err := journals.Journal(ctx, stream); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	if _, err := journals.Earlier(ctx, auth, node, id(99)); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	if _, err := journals.Journal(t.Context(), other); err != nil {
		t.Fatal(err)
	}
	close(free)
	if err := <-wrote; err != nil {
		t.Fatal(err)
	}
	if again, err := journals.Journal(t.Context(), stream); err != nil || again != j {
		t.Fatal(err)
	}

}

// C78. The startup floor or an install of this node hangs, and no step runs. The end waits for it no longer than
// for a step, counted from the same moment, and names it. What ends in time is waited for, and without
// takeover all is.
func TestTheEndNamesItsOwnWriteThatHangs(t *testing.T) {
	for _, at := range []string{"the startup floor", "the install"} {
		h := newHeldNode(t, &TakeoverOptions{Pause: time.Nanosecond})
		h.cfg.Transport.Timeout = 300 * time.Millisecond
		h.grants.say(errAway)
		n := h.start()
		h.grants.say(nil)
		hangs, let := make(chan struct{}), make(chan struct{})
		if at == "the install" {
			before := n.repl.before
			n.repl.before = func(ctx context.Context, a record.NormalAuthority) (func(bool), error) {
				close(hangs)
				<-let
				return before(ctx, a)
			}
		} else {
			root := &hungRoot{hangs: hangs, let: let}
			var err error
			if root.Root, err = vfs.NewOS(t.Context(), t.TempDir()); err != nil {
				t.Fatal(err)
			}
			if n.promises, err = promise.Open(t.Context(), root, promise.Config{Cluster: h.auth.Cluster, Generation: h.auth.RecoveryGeneration}); err != nil {
				t.Fatal(err)
			}
			n.grants = &epochGrants{epoch: map[fsapi.UUID]uint64{id(13): 4}} // which is written down
			root.mu.Lock()
			root.hang = true
			root.mu.Unlock()
		}
		over := make(chan struct{})
		go func() { defer close(over); _, _ = n.InstallAuthority() }()
		<-hangs
		since := time.Now()
		if err := n.EndSteps(); err != nil {
			t.Fatal(err)
		}
		err := n.EndInstalls(over, since)
		if took := time.Since(since); !errors.Is(err, ErrOwnWork) || !strings.Contains(err.Error(), at) || took < n.askTime || took > n.askTime+gcWait {
			t.Fatalf("%s, after %v: %v", at, took, err)
		}
		ask, began := n.askTime, time.Now()
		n.askTime = gcWait
		if err := n.EndInstalls(over, began.Add(-gcWait)); !errors.Is(err, ErrOwnWork) || time.Since(began) >= gcWait {
			t.Fatalf("from the same moment: %v", err)
		}
		n.askTime = ask
		time.AfterFunc(20*time.Millisecond, func() { close(let) })
		if err := n.EndInstalls(over, time.Now().Add(gcWait)); err != nil {
			t.Fatal(err)
		}
		for range 1000 { // both are over
			if err := n.EndInstalls(over, since); err != nil {
				t.Fatalf("it has ended: %v", err)
			}
		}
		if n.takeover.at != "" {
			t.Fatal(n.takeover.at)
		}
	}
	n, over := &Node{askTime: time.Nanosecond}, make(chan struct{})
	time.AfterFunc(20*time.Millisecond, func() { close(over) })
	if err := n.EndInstalls(over, time.Time{}); err != nil {
		t.Fatalf("without the key: %v", err)
	}
}
