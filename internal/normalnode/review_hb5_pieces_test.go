package normalnode

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"math/rand/v2"
	"path"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/transport"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Review of the stage pieces (hb5): attacks on the holder's reply goroutine and
// on the fetcher's assembly. Two of them fail on the reviewed commit 4045472e and
// show a finding: NoReadForAnEndedConnection and ReadsOfOnePeerAreBounded. The
// latter also fails before that commit.

// gatedReads counts the reads of artifacts that began and that run, and holds
// each one up until gate is closed. It heeds ctx, so a holder that cancels its
// read is not held.
type gatedReads struct {
	segment.Backend
	began, running atomic.Int32
	gate           chan struct{}
}

func (d *gatedReads) Open(ctx context.Context, name string, flags int, mode fs.FileMode) (vfs.File, error) {
	if strings.HasPrefix(path.Base(name), "artifact") {
		d.began.Add(1)
		d.running.Add(1)
		defer d.running.Add(-1)
		select {
		case <-d.gate:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return d.Backend.Open(ctx, name, flags, mode)
}

func (b *bigHolderNet) count() *gatedReads {
	a := b.tr[roleA].catchUp
	d := &gatedReads{Backend: a.journals.backend, gate: make(chan struct{})}
	a.journals = NewSharedJournals(d, trimLimits)
	return d
}

// rawBulk is a bulk connection from B to A that no bulkPeer reads.
func (b *bigHolderNet) rawBulk(t *testing.T) *transport.Conn {
	t.Helper()
	conn, err := b.bulk(t.Context(), roleB, b.w.nodes[roleA].launch.Node)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func (b *bigHolderNet) request(t *testing.T, conn *transport.Conn, count uint32) record.UUID {
	t.Helper()
	l, err := b.carriers[roleB].link(b.w.nodes[roleA].launch)
	if err != nil {
		t.Fatal(err)
	}
	corr, err := newCorrelation()
	if err != nil {
		t.Fatal(err)
	}
	req := record.StageRequest{Checkpoint: b.d, Part: 3, Artifact: b.ref.Name, Count: count}
	if err := sendStageFrame(t.Context(), conn, l.header, corr, req); err != nil {
		t.Fatal(err)
	}
	return corr
}

func (b *bigHolderNet) servedConn() *transport.Conn {
	a := b.tr[roleA]
	a.mu.Lock()
	defer a.mu.Unlock()
	if r := a.served[b.w.nodes[roleB].launch.Node]; r != nil {
		return r.conn
	}
	return nil
}

// A request that waits behind a reply must not be served once its connection has
// ended: nobody can take the reply, and it costs a read of the whole checkpoint.
func TestReviewHB5PiecesNoReadForAnEndedConnection(t *testing.T) {
	b := newBigHolderNet(t)
	d := b.count()
	conn := b.rawBulk(t)
	b.request(t, conn, 1)
	b.await("the first read", func() bool { return d.began.Load() == 1 })
	b.request(t, conn, 1) // waits
	b.deliverRaw(t, conn, 1)
	b.await("the frame behind the second request", func() bool { return b.ingested() == 1 })
	_ = conn.Close()
	b.await("the end of the connection at A", func() bool { return b.servedConn() == nil })
	close(d.gate)
	done := make(chan struct{})
	go func() { b.tr[roleA].reads.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("the reply goroutine did not end")
	}
	if n := d.began.Load(); n != 1 {
		t.Fatalf("the holder read the checkpoint %d times, the last time for a connection that had ended", n)
	}
}

func (b *bigHolderNet) deliverRaw(t *testing.T, conn *transport.Conn, seq uint64) {
	t.Helper()
	corr, err := newCorrelation()
	if err != nil {
		t.Fatal(err)
	}
	l, err := b.carriers[roleB].link(b.w.nodes[roleA].launch)
	if err != nil {
		t.Fatal(err)
	}
	if err := conn.Send(t.Context(), transport.Data, l.header.Closure, corr, b.frame(b.stream(roleB, "b"), roleB, seq)); err != nil {
		t.Fatal(err)
	}
}

// One peer that asks, closes and dials again must not make the holder read the
// checkpoint, whole and into memory, once for each connection at the same time.
func TestReviewHB5PiecesReadsOfOnePeerAreBounded(t *testing.T) {
	b := newBigHolderNet(t)
	d := b.count()
	const dials = 12
	for i := range int32(dials) {
		conn := b.rawBulk(t)
		b.request(t, conn, 1)
		deadline := time.Now().Add(300 * time.Millisecond)
		for d.began.Load() <= i && time.Now().Before(deadline) {
			time.Sleep(time.Millisecond)
		}
		_ = conn.Close()
	}
	b.await("the end of the last connection at A", func() bool { return b.servedConn() == nil })
	time.Sleep(50 * time.Millisecond)
	n := d.running.Load()
	close(d.gate)
	if n > 2 {
		t.Fatalf("the holder reads the checkpoint %d times at once for one peer that has no connection any more", n)
	}
}

// A fetcher that takes nothing blocks the reply, but neither the frames that it
// sends on the same connection nor the end of the service.
func TestReviewHB5PiecesBlockedSendHoldsUpNothing(t *testing.T) {
	b := newBigHolderNet(t)
	conn := b.rawBulk(t)
	b.stuckReply(t, conn)
	for seq := uint64(1); seq <= 5; seq++ {
		b.deliverRaw(t, conn, seq)
	}
	b.await("the frames beside a reply that is stuck", func() bool { return b.ingested() == 5 })
	start := time.Now()
	b.tr[roleA].close()
	if took := time.Since(start); took > 3*time.Second {
		t.Fatalf("close took %v", took)
	}
}

// Requests without end, cancelled fetches, frames and the end of the connection and
// of the service at once: for the race detector, and every goroutine ends.
func TestReviewHB5PiecesRequestsFramesAndEndAtOnce(t *testing.T) {
	for range 4 {
		b := newBigHolderNet(t)
		p := dialRole(t, b.catchUpNet, roleB, roleA).(*bulkPeer)
		stop := make(chan struct{})
		ended := make(chan struct{}, 2)
		go func() {
			defer func() { ended <- struct{}{} }()
			for i := 0; ; i++ {
				select {
				case <-stop:
					return
				default:
				}
				ctx, cancel := context.WithTimeout(context.Background(), time.Duration(1+i%60)*time.Millisecond)
				got, err := b.h.Fetch(ctx, receiver.StageRequest{Checkpoint: b.d, Part: receiver.PartChunk, Artifact: b.ref.Name, Index: uint64(i % 3), Count: 1})
				cancel()
				if err == nil && !bytes.Equal(got[0].Data, b.baseline[(i%3)<<22:min(len(b.baseline), (i%3+1)<<22)]) {
					t.Error("a fetch got the data of another one")
				}
			}
		}()
		go func() {
			defer func() { ended <- struct{}{} }()
			for seq := uint64(1); ; seq++ {
				select {
				case <-stop:
					return
				default:
				}
				if _, err := p.Deliver(context.Background(), b.frame(b.stream(roleB, "b"), roleB, seq)); err != nil {
					return
				}
			}
		}()
		time.Sleep(700 * time.Millisecond)
		closed := make(chan struct{})
		go func() { b.tr[roleA].close(); close(closed) }()
		_ = p.Close()
		close(stop)
		<-ended
		<-ended
		p.stageMu.Lock()
		if p.stage != nil { // it may hold 64 MiB
			t.Error("a fetch that ended is still kept")
		}
		p.stageMu.Unlock()
		select {
		case <-closed:
		case <-time.After(20 * time.Second):
			t.Fatal("the service did not end")
		}
	}
}

// newBigHolderNetWith is newBigHolderNet with changed transport settings.
func newBigHolderNetWith(t *testing.T, edit func(*transport.Config)) *bigHolderNet {
	t.Helper()
	limits := daemonLimits(t)
	n := catchUpOver(t, newSocketNetWith(t, bigSeed, true, func(_ int, c *transport.Config) { c.Limits = limits; edit(c) }))
	n.open(roleB, roleA)
	attachCatchUp(n, roleA, true)
	attachCatchUp(n, roleB, true)
	b := &bigHolderNet{catchUpNet: n, baseline: make([]byte, baselineBytes)}
	_, _ = rand.NewChaCha8([32]byte{45}).Read(b.baseline)
	disk := newStoreDisk(t, vfs.Config{})
	b.publish(t, disk)
	a := n.tr[roleA].catchUp
	a.journals = NewSharedJournals(disk, trimLimits)
	_, hash, _, _ := a.repl.installedAt()
	a.roles.runs.capacity = replicaCapacity{authority: hash, digest: record.Hash{1}}
	b.h = &bulkHolder{c: n.tr[roleB].catchUp, peer: n.w.nodes[roleA].launch}
	return b
}

// A holder whose disk needs longer for one read of 4 MiB than the connection's idle
// limit does not answer in time: the fetcher's reader has nothing to read, and the
// connection ends, delivery and all. The next request starts this one read again. Many
// reads that take longer together are answered with StageBusy meanwhile
// (TestStageTransferOutlastsTheIdleLimit).
func TestReviewHB5PiecesHolderSlowerThanTheIdleLimit(t *testing.T) {
	const idle = 5 * time.Second // with 1 s the session could end before the request on a slow machine
	b := newBigHolderNetWith(t, func(c *transport.Config) { c.Timeout = idle })
	d := b.count()
	dialRole(t, b.catchUpNet, roleB, roleA)
	time.AfterFunc(2*idle, func() { close(d.gate) })
	ctx, cancel := context.WithTimeout(t.Context(), 6*idle)
	defer cancel()
	_, err := b.h.Fetch(ctx, receiver.StageRequest{Checkpoint: b.d, Part: receiver.PartChunk, Artifact: b.ref.Name, Count: 1})
	if !errors.Is(err, ErrNotReady) {
		t.Fatalf("known limit: want the end of the connection, got %v", err)
	}
}

// The assembly against a plain model: it accepts exactly the one sequence whose
// bytes, laid end to end, are the requested chunks of a part of one length.
func TestReviewHB5PiecesAssemblyAgainstAModel(t *testing.T) {
	const chunk = uint64(record.ClosureChunkSize)
	random := rand.New(rand.NewPCG(45, 40))
	source := make([]byte, 3*chunk+77)
	_, _ = rand.NewChaCha8([32]byte{4}).Read(source)
	accepted, refused := 0, 0
	for range 400 {
		length := []uint64{0, 1, chunk - 1, chunk, chunk + 1, 2 * chunk, 3*chunk + 77}[random.IntN(7)]
		index, count := uint64(random.IntN(3)), uint32(1+random.IntN(3))
		var good []record.StageChunk
		for i := index; i < index+uint64(count); i++ {
			c := record.StageChunk{Checkpoint: record.Hash{7}, Part: 3, Artifact: "base", Index: i, Length: length}
			if i != 0 && i*chunk >= length {
				c.Code = 1
				good = append(good, c)
				continue
			}
			rest := source[i*chunk : min(length, (i+1)*chunk)]
			for first := true; first || len(rest) > 0; first = false {
				n := min(len(rest), 1+random.IntN(int(chunk)))
				c.Data, rest = rest[:n], rest[n:]
				good = append(good, c)
				c.Offset += uint32(n)
			}
		}
		sent, broken := good, random.IntN(2) == 0
		if broken {
			sent = breakPieces(random, good)
		}
		p := new(bulkPeer)
		a := newStageAssembly(record.UUID{1}, receiver.StageRequest{Checkpoint: record.Hash{7}, Part: receiver.PartChunk, Artifact: "base", Index: index, Count: count})
		p.setStage(a)
		for _, c := range sent {
			p.routeChunk(a.correlation, c)
		}
		if a.over && a.err == nil {
			accepted++
			for i, c := range a.whole {
				at := (index + uint64(i)) * chunk
				if c.Code == receiver.StageOK && !bytes.Equal(c.Data, source[at:min(c.Length, at+chunk)]) {
					t.Fatalf("chunk %d of length %d is wrong", c.Index, c.Length)
				}
			}
		} else {
			refused++
			if !broken {
				t.Fatalf("a good sequence was not taken: over %v, %v", a.over, a.err)
			}
		}
	}
	if accepted < 100 || refused < 100 {
		t.Fatal(accepted, refused)
	}
}

// breakPieces drops, repeats or swaps pieces or changes one number of one.
func breakPieces(random *rand.Rand, good []record.StageChunk) []record.StageChunk {
	out := append([]record.StageChunk(nil), good...)
	i := random.IntN(len(out))
	edges := []uint64{0, 1, 1 << 22, 1<<22 - 1, 1 << 31, 1<<32 - 1, 1 << 63, ^uint64(0), ^uint64(0) - 1<<22}
	switch random.IntN(6) {
	case 0:
		return append(out[:i], out[i+1:]...)
	case 1:
		return append(out[:i+1], good[i:]...)
	case 2:
		j := random.IntN(len(out))
		out[i], out[j] = out[j], out[i]
	case 3:
		out[i].Length = edges[random.IntN(len(edges))]
	case 4:
		out[i].Offset = uint32(edges[random.IntN(len(edges))])
	case 5:
		out[i].Index = edges[random.IntN(len(edges))]
	}
	return out
}

// The largest index of a request does not wrap in the assembly.
func TestReviewHB5PiecesAtTheLastIndex(t *testing.T) {
	last := ^uint64(0)
	a := newStageAssembly(record.UUID{1}, receiver.StageRequest{Checkpoint: record.Hash{7}, Part: receiver.PartChunk, Artifact: "base", Index: last, Count: 1})
	a.take(record.StageChunk{Checkpoint: record.Hash{7}, Part: 3, Artifact: "base", Index: last, Length: last, Data: []byte{1}})
	if !a.over || a.err == nil {
		t.Fatal("took data of a chunk that no part can have")
	}
}

// Only an empty part has an empty chunk that is OK. One right behind the end of a
// part whose length is a multiple of 4 MiB is refused.
func TestReviewHB5PiecesEmptyChunkBehindAFullPart(t *testing.T) {
	a := newStageAssembly(record.UUID{1}, receiver.StageRequest{Checkpoint: record.Hash{7}, Part: receiver.PartChunk, Artifact: "base", Index: 2, Count: 1})
	a.take(record.StageChunk{Checkpoint: record.Hash{7}, Part: 3, Artifact: "base", Index: 2, Length: 8 << 20})
	if !a.over || !errors.Is(a.err, receiver.ErrNoHolder) {
		t.Fatalf("over %v: %v", a.over, a.err)
	}
}

// stuckReply asks for the whole baseline until the sockets are full and the reply
// waits for the peer. It returns the correlation of that reply.
func (b *bigHolderNet) stuckReply(t *testing.T, conn *transport.Conn) record.UUID {
	t.Helper()
	stack := make([]byte, 4<<20)
	for try := range 10 {
		corr := b.request(t, conn, 3)
		// A request ends the reply before it, so each one gets more time to read the
		// baseline: a loaded machine needs longer than any fixed time.
		begins := time.Now().Add(time.Duration(try+1) * 300 * time.Millisecond)
		for sample := 0; sample > 0 || time.Now().Before(begins); time.Sleep(100 * time.Millisecond) {
			if !strings.Contains(string(stack[:runtime.Stack(stack, true)]), "normalnode.sendStagePieces") {
				if sample > 0 {
					break // it went through
				}
				continue
			}
			if sample++; sample == 20 { // 2 s: a slow machine is still sending after half a second
				return corr
			}
		}
	}
	t.Fatal("the reply is never stuck")
	return record.UUID{}
}

// Requests behind a slow reply replace each other, however many: the reader does
// not wait for room.
func TestReviewHB5PiecesManyRequestsHoldUpNoFrame(t *testing.T) {
	b := newBigHolderNet(t)
	d := b.count()
	conn := b.rawBulk(t)
	for range 20 {
		b.request(t, conn, 1)
	}
	b.deliverRaw(t, conn, 1)
	b.await("the frame behind 20 requests", func() bool { return b.ingested() == 1 })
	if n := d.began.Load(); n > 1 {
		t.Fatalf("%d reads at once", n)
	}
	close(d.gate)
}

// A second request on the wire cuts the reply to the first, through the reader and
// not only through a function that a test hands in.
func TestReviewHB5PiecesASecondRequestCutsTheReply(t *testing.T) {
	b := newBigHolderNet(t)
	conn := b.rawBulk(t)
	first := b.stuckReply(t, conn)
	second := b.request(t, conn, 1)
	b.deliverRaw(t, conn, 1)
	b.await("the frame behind the second request", func() bool { return b.ingested() == 1 })
	got := map[record.UUID]int{}
	for got[second] < int(record.ClosureChunkSize) {
		f, err := conn.Receive(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		c, ok := stageChunkOf(f)
		if !ok || got[second] != 0 && f.Correlation != second { // nothing of an old reply behind the new one
			t.Fatal("something else in the reply")
		}
		got[f.Correlation] += len(c.Data)
	}
	if got[first] >= baselineBytes {
		t.Fatalf("the first reply has %d of %d bytes", got[first], baselineBytes)
	}
}

// A reply that fails while the connection is sound ends the connection and is
// reported. Otherwise the fetcher waits for its own limit.
func TestReviewHB5PiecesFailedReplyEndsTheConnection(t *testing.T) {
	b := newBigHolderNet(t)
	p := dialRole(t, b.catchUpNet, roleB, roleA).(*bulkPeer)
	s := &stageReplies{t: b.tr[roleA], conn: b.servedConn(), from: record.UUID{99}} // no session with this node
	defer s.end()
	s.ask(stageAsk{record.UUID{9}, record.StageRequest{Checkpoint: b.d, Part: 1, Count: 1}})
	select {
	case <-p.ended:
	case <-time.After(5 * time.Second):
		t.Fatal("the fetcher still waits for a reply that failed")
	}
	b.await("the report", func() bool { return b.reported("stage reply") })
}
