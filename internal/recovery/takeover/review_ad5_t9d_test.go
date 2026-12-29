package takeover

// Attacks of the review of T9c and T9d (docs/reviews/REVIEW-ad5-t3.md, "T9c and T9d"). A test with Shows in its
// name passes while the finding is there; the cure turns it round.

import (
	"context"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"slices"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/participant"
)

// A disk that hangs under the certificate files holds the command also after its caller left, and each later
// command is told that one runs, until the daemon is started again.
func TestReviewT9dShowsAnOpeningThatHangsHoldsEveryCommand(t *testing.T) {
	in, free := make(chan struct{}), make(chan struct{})
	r := NewRights(func(context.Context) (RightsClient, error) { close(in); <-free; return nil, errors.New("late") })
	ctx, cancel := context.WithCancel(t.Context())
	back := make(chan error, 1)
	go func() { _, err := r.Begin(ctx, id(volume)); back <- err }()
	<-in
	cancel()
	select {
	case err := <-back:
		t.Fatalf("it returns: %v", err)
	case <-time.After(200 * time.Millisecond):
	}
	if _, err := r.Begin(t.Context(), id(volume)); !errors.Is(err, ErrRuns) {
		t.Fatal(err)
	}
	close(free)
	if err := <-back; err == nil {
		t.Fatal("it has a client")
	}
}

// The caller leaves while a look hangs, at each look of an attempt that stopped nodes: that ends nothing, takes
// no client out, and the next Run comes to D5.
func TestReviewT9cdACallerLeavesBesideALookThatHangs(t *testing.T) {
	for _, node := range []byte{nodeB, nodeC, 0} { // 0: the emergency look
		w := newWorld(t)
		l := w.withRights()
		s := w.atC()
		end := l.begin(t)
		a := s.start(w.command())
		h := &hanging{free: make(chan struct{})}
		w.nodes[id(nodeB)].onAsk = func(r participant.Request) {
			if r.Key.Code != participant.StepPreserve {
				return
			}
			if node == 0 {
				s.hangs = h.look
				return
			}
			w.mu.Lock()
			defer w.mu.Unlock()
			w.nodes[id(node)].look = h.look
		}
		ctx, cancel := context.WithCancel(t.Context())
		type ran struct {
			s   Stand
			err error
		}
		back := make(chan ran, 1)
		go func() { s, err := a.Run(ctx); back <- ran{s, err} }()
		for h.begun.Load() == 0 {
			time.Sleep(time.Millisecond)
		}
		if err := end(); !errors.Is(err, ErrRuns) {
			t.Fatalf("node %d: the client is out: %v", node, err)
		}
		cancel()
		if got := <-back; got.s.Over || !errors.Is(got.err, context.Canceled) {
			t.Fatalf("node %d: %+v %v", node, got.s, got.err)
		}
		close(h.free)
		if got := s.run(a); got != atD5 {
			t.Fatalf("node %d: %s", node, got)
		}
		if err := end(); err != nil {
			t.Fatal(err)
		}
	}
}

// Every byte of the facts changed, and every length cut: each is refused, or is facts that are written the same
// way again and pass the limits; none ends the process.
func TestReviewT9cBentFacts(t *testing.T) {
	w := newWorld(t)
	f := w.nodes[id(nodeC)].facts
	f.Answered, f.Blocks = []record.UUID{id(8), id(7)}, []Line{{Name: BlockLoss, Reason: "retired"}}
	raw, err := record.EncodeControl(controlOf(f.Message(id(70))))
	if err != nil {
		t.Fatal(err)
	}
	taken := 0
	try := func(b []byte) {
		m, err := record.DecodeControl(b)
		if err != nil {
			return
		}
		again, err := record.EncodeControl(m)
		if err != nil || string(again) != string(b) {
			t.Fatalf("two forms of one message: %v", err)
		}
		if x, ok := m.Payload.(record.TakeoverFacts); ok {
			taken++
			if got, err := factsOf(x); err == nil && (len(got.Blocks) == 0 || len(got.Answered) > record.MaxFactsAnswered) {
				t.Fatalf("the block is lost: %+v", got)
			}
		}
	}
	seal := func(body []byte) []byte { // with the lengths and the checksum right again
		b := append(slices.Clone(raw[:24]), body...)
		binary.BigEndian.PutUint32(b[16:], uint32(len(b)+4))
		binary.BigEndian.PutUint32(b[20:], uint32(len(body)))
		return binary.BigEndian.AppendUint32(b, crc32.Checksum(b, crc32.MakeTable(crc32.Castagnoli)))
	}
	body := raw[24 : len(raw)-4]
	if try(seal(body)); taken != 1 {
		t.Fatal("the message itself is refused")
	}
	for i := range body {
		try(seal(body[:i]))
		try(seal(slices.Insert(slices.Clone(body), i, 0)))
		for _, x := range []byte{1, 2, 3, 4, 8, 16, 32, 64, 128, 255} {
			b := slices.Clone(body)
			b[i] ^= x
			try(seal(b))
		}
	}
	t.Logf("%d of %d bent messages are taken", taken-1, 12*len(body))
}

// The merge with T19: the look asks also for the last selected slot, from the disk of this node, and this one
// read has neither the minute of a look nor a name. Beside a disk that hangs the command never returns.
func TestReviewT9cdShowsTheSelectedSlotHasNoTimeOfALook(t *testing.T) {
	w := closing(t)
	s := w.atC()
	s.clock.round = 20 * time.Millisecond
	in, free := make(chan struct{}), make(chan struct{})
	was := s.cfg.Close.Selected
	s.cfg.Close.Selected = func(ctx context.Context, a record.NormalAuthority, v record.UUID) (record.NormalRef, bool, error) {
		close(in)
		<-free
		return was(ctx, a, v)
	}
	back := make(chan error, 1)
	go func() { _, err := s.Start(t.Context(), w.command()); back <- err }()
	<-in
	select {
	case err := <-back:
		t.Fatalf("it returns: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	if _, _, err := s.Last(t.Context(), id(volume)); !errors.Is(err, ErrRuns) {
		t.Fatalf("the stand can be read: %v", err)
	}
	close(free)
	if err := <-back; err != nil {
		t.Fatal(err)
	}
}
