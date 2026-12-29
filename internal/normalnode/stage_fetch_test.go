package normalnode

import (
	"context"
	"errors"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/transport"
)

// A holder that sends what a test wants, and how long a fetch waits for it.

// oddHolder is A's end of a bulk connection from B that no transport serves. reply gets
// each new request on a goroutine of its own, whose ctx ends with the test.
type oddHolder struct {
	*catchUpNet
	conn   *transport.Conn
	header record.ControlHeader
	peer   *bulkPeer
	b      *CatchUp
	asked  chan record.UUID // every request, a repeated one too
}

func newOddHolder(t *testing.T, limits stageLimits, reply func(ctx context.Context, h *oddHolder, corr record.UUID, req record.StageRequest)) *oddHolder {
	t.Helper()
	n := newCatchUpNet(t, 4550)
	n.open(roleB, roleA)
	attachCatchUp(n, roleB, true)
	h := &oddHolder{catchUpNet: n, b: n.tr[roleB].catchUp, asked: make(chan record.UUID, 1024)}
	n.tr[roleB].dialer = func(ctx context.Context, peer fsapi.UUID) (*transport.Conn, error) {
		addr, err := n.endpoints[roleA].Address()
		if err != nil {
			return nil, err
		}
		conn, err := n.endpoints[roleB].Dial(ctx, peer, addr, transport.Bulk)
		if err != nil {
			return nil, err
		}
		h.conn, err = n.endpoints[roleA].Accept(ctx)
		return conn, err
	}
	h.peer = dialRole(t, n, roleB, roleA).(*bulkPeer)
	h.peer.limits = limits
	l, err := n.carriers[roleA].link(n.w.nodes[roleB].launch)
	if err != nil {
		t.Fatal(err)
	}
	h.header = l.header
	go h.serve(t.Context(), reply)
	return h
}

func (h *oddHolder) serve(ctx context.Context, reply func(context.Context, *oddHolder, record.UUID, record.StageRequest)) {
	var last record.UUID
	for {
		f, err := h.conn.Receive(ctx)
		if err != nil {
			return
		}
		if req, ok := stageRequestOf(f); ok {
			h.asked <- f.Correlation
			if f.Correlation != last {
				last = f.Correlation
				go reply(ctx, h, f.Correlation, req)
			}
		}
	}
}

func (h *oddHolder) send(ctx context.Context, corr record.UUID, c record.StageChunk) bool {
	return sendStageFrame(ctx, h.conn, h.header, corr, c) == nil
}

func (h *oddHolder) fetch(ctx context.Context) error {
	got, err := h.peer.fetch(ctx, h.b, receiver.StageRequest{Checkpoint: record.Hash{7}, Part: receiver.PartChunk, Artifact: "base", Count: 1})
	if err == nil && (len(got) != 1 || len(got[0].Data) != oddBytes) {
		return errors.New("a wrong chunk")
	}
	return err
}

// oddBytes is the length of the part that an oddHolder has.
const oddBytes = 300

func oddPiece(at, n int) record.StageChunk {
	return record.StageChunk{Checkpoint: record.Hash{7}, Part: 3, Artifact: "base", Offset: uint32(at), Length: oddBytes, Data: make([]byte, n)}
}

func every(ctx context.Context, d time.Duration, do func(i int) bool) {
	for i := 0; do(i); i++ {
		select {
		case <-time.After(d):
		case <-ctx.Done():
			return
		}
	}
}

// Whatever a holder sends instead of the chunk, the fetch ends in a bounded time. What it
// still sends for it is harmless: the next fetch on the same connection gets its chunk.
func TestFetchEndsWithoutTheChunk(t *testing.T) {
	limits := stageLimits{silence: 300 * time.Millisecond, chunk: 900 * time.Millisecond, busy: 900 * time.Millisecond, remind: 100 * time.Millisecond, pause: 5 * time.Millisecond}
	for name, tc := range map[string]struct {
		want  error
		reply func(ctx context.Context, h *oddHolder, corr record.UUID, i int) bool
	}{
		"nothing": {errStageSilent, func(context.Context, *oddHolder, record.UUID, int) bool { return true }},
		"foreign correlations": {errStageSilent, func(ctx context.Context, h *oddHolder, _ record.UUID, i int) bool {
			return h.send(ctx, record.UUID{1, byte(i)}, oddPiece(0, oddBytes))
		}},
		"half and then nothing": {errStageSilent, func(ctx context.Context, h *oddHolder, corr record.UUID, i int) bool {
			return i > 0 || h.send(ctx, corr, oddPiece(0, oddBytes/2))
		}},
		"a byte now and then": {errStageSlow, func(ctx context.Context, h *oddHolder, corr record.UUID, i int) bool {
			return h.send(ctx, corr, oddPiece(i, 1))
		}},
		"always busy": {errStageSlow, func(ctx context.Context, h *oddHolder, corr record.UUID, i int) bool {
			c := oddPiece(0, 0)
			c.Code = uint16(receiver.StageBusy)
			return i == 0 && h.send(ctx, corr, c)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			honest := make(chan struct{})
			h := newOddHolder(t, limits, func(ctx context.Context, h *oddHolder, corr record.UUID, _ record.StageRequest) {
				select {
				case <-honest:
					h.send(ctx, corr, oddPiece(0, oddBytes))
				default:
					every(ctx, 20*time.Millisecond, func(i int) bool { return tc.reply(ctx, h, corr, i) })
				}
			})
			start := time.Now()
			err := h.fetch(t.Context())
			if took := time.Since(start); !errors.Is(err, tc.want) || !errors.Is(err, ErrNotReady) || took > 3*limits.chunk {
				t.Fatalf("after %v: %v", took, err)
			}
			close(honest)
			if err := h.fetch(t.Context()); err != nil {
				t.Fatalf("the next fetch: %v", err)
			}
		})
	}
}

// A slow holder that goes on sending is waited for, longer than it may be silent. The
// fetch repeats its request meanwhile, so the holder's side hears something too.
func TestFetchWaitsForASlowHolder(t *testing.T) {
	limits := stageLimits{silence: 400 * time.Millisecond, chunk: 20 * time.Second, busy: 20 * time.Second, remind: 50 * time.Millisecond, pause: time.Millisecond}
	busy := 0
	h := newOddHolder(t, limits, func(ctx context.Context, h *oddHolder, corr record.UUID, _ record.StageRequest) {
		if busy++; busy <= 5 {
			time.Sleep(100 * time.Millisecond)
			c := oddPiece(0, 0)
			c.Code = uint16(receiver.StageBusy)
			h.send(ctx, corr, c)
			return
		}
		every(ctx, 100*time.Millisecond, func(i int) bool { return i < 6 && h.send(ctx, corr, oddPiece(i*50, 50)) })
	})
	start := time.Now()
	if err := h.fetch(t.Context()); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(start); took < 2*limits.silence {
		t.Fatalf("a slow reply took %v", took)
	}
	same := 0
	var last record.UUID
	for len(h.asked) > 0 {
		c := <-h.asked
		if c == last {
			same++
		}
		last = c
	}
	if busy != 6 || same < 5 {
		t.Fatalf("%d requests, repeated %d times", busy, same)
	}
}

// A fetch that waits for another one of the same connection heeds its ctx and the end of
// the connection.
func TestFetchWaitsForItsTurnWithCtx(t *testing.T) {
	limits := stageLimitsOf(time.Minute)
	h := newOddHolder(t, limits, func(context.Context, *oddHolder, record.UUID, record.StageRequest) {})
	first := make(chan error, 1)
	go func() { first <- h.fetch(context.Background()) }()
	<-h.asked
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if err := h.fetch(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	second := make(chan error, 1)
	go func() { second <- h.fetch(context.Background()) }()
	time.Sleep(20 * time.Millisecond)
	_ = h.conn.Close()
	for _, c := range []chan error{first, second} {
		select {
		case err := <-c:
			if !errors.Is(err, ErrNotReady) {
				t.Fatal(err)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("a fetch waits on a connection that has ended")
		}
	}
}

// The limits in the daemon leave an honest holder more than it needs: two turns for the
// disk, one turn and a read, and every piece at the pace of the connection itself.
func TestStageLimitsFitTheIdleLimit(t *testing.T) {
	const idle = 30 * time.Second
	l := stageLimitsOf(idle)
	if turn := idle / stageTurns; (stageWait+1)*turn > l.silence/2 || l.remind >= idle/2 || l.pause <= 0 {
		t.Fatalf("%+v", l)
	}
	if pieces := (int64(record.ClosureChunkSize) + int64(daemonLimits(t).Message) - 1) / int64(daemonLimits(t).Message); l.chunk < time.Duration(pieces)*idle {
		t.Fatalf("%v for %d pieces", l.chunk, pieces)
	}
	// A pass outlasts the scan of the largest artifact, whatever the idle limit is, and the
	// shelf outlasts a pass.
	if scan := time.Duration(closurestore.MaxArtifact/slowDisk) * time.Second; l.busy < 2*scan || stageLimitsOf(time.Second).busy != l.busy || shelfIdle*shelfScan*idle <= l.busy {
		t.Fatalf("%v for a scan of %v", l.busy, scan)
	}
}

// A request that comes again with the same correlation does not start the reply again.
func TestRepeatedStageRequestHasOneReply(t *testing.T) {
	b := newBigHolderNet(t)
	conn := b.rawBulk(t)
	l, err := b.carriers[roleB].link(b.w.nodes[roleA].launch)
	if err != nil {
		t.Fatal(err)
	}
	corr, err := newCorrelation()
	if err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if err := sendStageFrame(t.Context(), conn, l.header, corr, record.StageRequest{Checkpoint: b.d, Part: 1, Count: 1}); err != nil {
			t.Fatal(err)
		}
	}
	last := b.requestPart(t, conn, record.StageRequest{Checkpoint: b.d, Part: 1, Count: 1})
	replies := 0
	for {
		f, err := conn.Receive(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if f.Correlation == last {
			break
		}
		replies++
	}
	if replies > 1 { // none if the last request came before the reply began
		t.Fatalf("%d replies to one request", replies)
	}
}
