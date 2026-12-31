package normalnode

import (
	"bytes"
	"context"
	"errors"
	"math/rand/v2"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/transport"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Review of the transfer from files (730e16891), my own attacks. Three tests failed on
// that commit and each showed a finding: ScanSurvivesANewCheckpoint,
// ScanSurvivesASlowReplica and ReadsBelowHalfTheIdleLimit. The others held. Since the fix
// a fetch waits much longer for a holder at work, so the first two run twice: with the
// limits as they are, and with a fetch that ends before the scan as it did then.

// longNet is a bigHolderNet whose baseline has chunks chunks. The idle limit is short, and
// everything that follows from it keeps the daemon's proportions: a turn is a sixth of it,
// a reply may take four, the holder forgets after ten.
func longNet(t *testing.T, idle time.Duration, chunks int) *bigHolderNet {
	t.Helper()
	b := newBigHolderNetWith(t, patient(idle))
	b.baseline = make([]byte, chunks<<22)
	_, _ = rand.NewChaCha8([32]byte{46}).Read(b.baseline)
	disk := newStoreDisk(t, vfs.Config{MaxFileSize: 1 << 30})
	b.publish(t, disk)
	b.tr[roleA].catchUp.journals = NewSharedJournals(disk, trimLimits)
	return b
}

// next publishes a new checkpoint at A that names the same artifacts, as A's producer does
// each minute.
func (b *bigHolderNet) next(t *testing.T) {
	t.Helper()
	disk := b.tr[roleA].catchUp.journals.backend.(*slowReads).Backend.(*gcDisk)
	s, err := closurestore.Open(t.Context(), unlocked{disk.Simulator}, b.w.authority.Cluster, b.w.authority.Closure)
	if err != nil {
		t.Fatal(err)
	}
	c, ok, err := s.Current()
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	m, old := c.Manifest, c.Digest
	m.Predecessor = &old
	if c, err = s.Publish(t.Context(), m, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	b.d = c.Digest
}

// rounds asks for the table as the passes of the resync driver do: a fetch that fails ends
// the pass, between happens, and the next pass asks again. It returns how many it took. busy is how
// long a fetch waits for a holder at work, 0 for the daemon's limit.
func (b *bigHolderNet) rounds(t *testing.T, busy time.Duration, most int, between func()) int {
	t.Helper()
	for n := 1; ; n++ {
		p := dialRole(t, b.catchUpNet, roleB, roleA)
		if busy != 0 {
			p.(*bulkPeer).limits.busy = busy
		}
		start := time.Now()
		got, err := b.h.Fetch(t.Context(), receiver.StageRequest{Checkpoint: b.d, Part: receiver.PartTable, Artifact: b.ref.Name, Count: 1})
		if err == nil && got[0].Code == receiver.StageOK {
			return n
		}
		t.Logf("round %d ended after %v: %v", n, time.Since(start), err)
		if err != nil && !errors.Is(err, errStageSlow) {
			t.Fatalf("round %d: %v", n, err)
		}
		if n == most {
			return 0
		}
		_ = p.Close()
		between()
	}
}

const (
	longIdle   = 300 * time.Millisecond
	longChunks = 18
	longPerMiB = 25 * time.Millisecond // a scan of 1.8 s
	longBusy   = 4 * longIdle          // 1.2 s, so a fetch ends before the scan
)

// The control of the two tests below: a scan longer than one fetch ends in a later one.
func TestReviewTransferScanEndsInALaterFetch(t *testing.T) {
	b := longNet(t, longIdle, longChunks)
	b.slow(longPerMiB)
	if n := b.rounds(t, longBusy, 5, func() {}); n < 2 {
		t.Fatalf("%d rounds", n)
	}
}

// F1. While a scan takes longer than a fetch may, A publishes the next checkpoint and
// writes a policy that names it (appendPolicyIfDue), so the next pass of B asks for that
// one (policyForSelf). It names the same artifact, but the table is kept by checkpoint:
// the scan begins again each time and never ends.
func TestReviewTransferScanSurvivesANewCheckpoint(t *testing.T) {
	for _, busy := range []time.Duration{0, longBusy} {
		b := longNet(t, longIdle, longChunks)
		d := b.slow(longPerMiB)
		n := b.rounds(t, busy, 5, func() { b.next(t) })
		if read, _ := d.read(); n == 0 || (n == 1) != (busy == 0) {
			t.Fatalf("after %d passes, limit %v, B has a table of an artifact of %d bytes, of which A read %d", n, busy, len(b.baseline), read)
		}
	}
}

// F1, second way. Before a pass asks for anything it reads every chunk that B already has
// (Receiver.stage, ensureChunks). If that takes longer than shelfIdle, A has forgotten the
// scan each time, though CURRENT never moved.
func TestReviewTransferScanSurvivesASlowReplica(t *testing.T) {
	for _, busy := range []time.Duration{0, longBusy} {
		b := longNet(t, longIdle, longChunks)
		b.slow(longPerMiB)
		if n := b.rounds(t, busy, 4, func() { time.Sleep((shelfIdle + 1) * longIdle) }); n == 0 || (n == 1) != (busy == 0) {
			t.Fatalf("limit %v: B has the table after %d passes", busy, n)
		}
	}
}

// F2. Transport.md says that a single read which takes longer than half of the idle limit
// can end the connection. The last read of a scan and that of the chunk come in one
// answer, so a read of 0.4 of it does, if the request waited for the disk before.
func TestReviewTransferReadsBelowHalfTheIdleLimit(t *testing.T) {
	const idle = 1500 * time.Millisecond
	b := longNet(t, idle, 3)
	d := b.slow(idle * 4 / 10 / 4)
	dialRole(t, b.catchUpNet, roleB, roleA)
	a := b.tr[roleA]
	go func() {
		for { // the third request reads the last chunk of the table and then its own
			if _, at := d.read(); len(at) == 2 {
				break
			}
			time.Sleep(time.Millisecond)
		}
		a.staging <- struct{}{} // another replica's request
		time.Sleep(idle * 3 / 10)
		<-a.staging
	}()
	_, err := b.h.Fetch(t.Context(), receiver.StageRequest{Checkpoint: b.d, Part: receiver.PartChunk, Artifact: b.ref.Name, Count: 1})
	if err != nil {
		t.Fatalf("reads of 0.4 idle limits each: %v", err)
	}
}

// Known limit of the shelf, as its text says: three checkpoints at once do not fit. The
// other replica goes from one checkpoint to the next while B asks for nothing, and B's
// checkpoint is refused from then on, though every file of it is there.
func TestReviewTransferThirdCheckpointEndsAnOldTransfer(t *testing.T) {
	b := newBigHolderNet(t)
	b.slow(0)
	dialRole(t, b.catchUpNet, roleB, roleA)
	b.chunk(t, 0)
	old := b.d
	for range 2 {
		b.next(t)
		b.fetch(t, receiver.PartManifest, 0, 1)
	}
	b.d = old
	if c := b.fetch(t, receiver.PartChunk, 1, 1)[0]; c.Code != receiver.StageNotHeld {
		t.Fatalf("code %d: the limit is gone, correct the text", c.Code)
	}
}

// What a transfer needs is asked for each chunk and not kept with the checkpoint: the
// capacity policy, and the authority. A wrong one serves nothing, the old one goes on.
func TestReviewTransferStopsWithoutItsPolicyOrAuthority(t *testing.T) {
	b := newBigHolderNet(t)
	b.slow(0)
	dialRole(t, b.catchUpNet, roleB, roleA)
	b.chunk(t, 0)
	a := b.tr[roleA].catchUp
	refused := func(why string) {
		t.Helper()
		for _, part := range []receiver.StagePart{receiver.PartManifest, receiver.PartTable, receiver.PartChunk} {
			if c := b.fetch(t, part, 0, 1)[0]; c.Code != receiver.StageNotHeld || len(c.Data) != 0 || c.Length != 0 {
				t.Fatalf("%s: part %d has code %d, %d bytes", why, part, c.Code, len(c.Data))
			}
		}
	}
	locked := func(do func()) {
		b.tr[roleA].staging <- struct{}{}
		do()
		<-b.tr[roleA].staging
	}
	was := a.roles.runs.capacity
	locked(func() { a.roles.runs.capacity = replicaCapacity{} })
	refused("no capacity policy")
	locked(func() { a.roles.runs.capacity = was })
	b.chunk(t, 1)

	// Another authority with its own policy has this checkpoint only if CURRENT names it.
	current := b.d
	b.next(t)
	b.d = current
	b.chunk(t, 1)
	hash := record.Hash{0xaa}
	locked(func() {
		a.repl.mu.Lock()
		a.repl.hash, hash = hash, a.repl.hash
		a.repl.mu.Unlock()
		a.roles.runs.capacity.authority = record.Hash{0xaa}
	})
	if c := b.fetch(t, receiver.PartChunk, 1, 1)[0]; c.Code != receiver.StageNotHeld {
		t.Fatalf("a superseded checkpoint of an earlier authority: code %d", c.Code)
	}
	locked(func() {
		a.repl.mu.Lock()
		a.repl.hash = hash
		a.repl.mu.Unlock()
		a.roles.runs.capacity = was
	})
}

// B and C take different checkpoints at once over a slow disk. Neither starves, and each
// gets its own bytes.
func TestReviewTransferTwoReplicasAtDifferentCheckpoints(t *testing.T) {
	const idle = 3 * time.Second
	b := newBigHolderNetWith(t, func(c *transport.Config) {
		net := &patientNet{}
		if c.Local.Addr() == loopback(roleA) {
			net.conns = -2 // it has a session with C too
		}
		c.Timeout, c.Network = idle, net
	})
	b.open(roleC, roleA)
	attachCatchUp(b.catchUpNet, roleC, true)
	b.slow(130 * time.Millisecond) // 0.52 s for a chunk, longer than a turn
	dialRole(t, b.catchUpNet, roleB, roleA)
	dialRole(t, b.catchUpNet, roleC, roleA)
	old := b.d
	if c := b.fetch(t, receiver.PartManifest, 0, 1)[0]; c.Code != receiver.StageOK {
		t.Fatal(c.Code)
	}
	b.next(t)
	done := make(chan error, 2)
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	for m, d := range map[int]record.Hash{roleB: old, roleC: b.d} {
		h := &bulkHolder{c: b.tr[m].catchUp, peer: b.w.nodes[roleA].launch}
		go func() {
			for i := range uint64(3) {
				got, err := h.Fetch(ctx, receiver.StageRequest{Checkpoint: d, Part: receiver.PartChunk, Artifact: b.ref.Name, Index: i, Count: 1})
				if err == nil && (got[0].Code != receiver.StageOK || !bytes.Equal(got[0].Data, b.baseline[i<<22:min(baselineBytes, (i+1)<<22)])) {
					err = errors.New("wrong chunk")
				}
				if err != nil {
					done <- err
					return
				}
			}
			done <- nil
		}()
	}
	for range 2 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
}

// Requests of two peers, connections that end, a shelf that is dropped all the time, files
// that change and the end of the service at once. Every byte that is served is right, no
// goroutine stays, and the race detector is quiet.
func TestReviewTransferEverythingAtOnce(t *testing.T) {
	b := newBigHolderNet(t)
	b.open(roleC, roleA)
	attachCatchUp(b.catchUpNet, roleC, true)
	b.slow(time.Millisecond)
	a := b.tr[roleA]
	name := "artifact-" + hexOf(b.ref.SHA256)
	stop := make(chan struct{})
	ended := make(chan struct{}, 4)
	loop := func(do func(i int)) {
		go func() {
			defer func() { ended <- struct{}{} }()
			for i := 0; ; i++ {
				select {
				case <-stop:
					return
				default:
					do(i)
				}
			}
		}()
	}
	served := make(chan int, 1<<16)
	for _, m := range []int{roleB, roleC} {
		h := &bulkHolder{c: b.tr[m].catchUp, peer: b.w.nodes[roleA].launch}
		loop(func(i int) {
			p, err := b.tr[m].dial(context.Background(), b.w.nodes[roleA].launch)
			if err != nil {
				return
			}
			defer func() { _ = p.Close() }()
			for k := range 5 {
				at := uint64((i + k) % 3)
				ctx, cancel := context.WithTimeout(context.Background(), time.Duration(5+(i*70+k*310)%900)*time.Millisecond)
				got, err := h.Fetch(ctx, receiver.StageRequest{Checkpoint: b.d, Part: receiver.PartChunk, Artifact: b.ref.Name, Index: at, Count: 1})
				cancel()
				if err != nil || got[0].Code != receiver.StageOK {
					continue
				}
				served <- 1
				if !bytes.Equal(got[0].Data, b.baseline[at<<22:min(baselineBytes, (at+1)<<22)]) {
					t.Error("wrong bytes of a chunk")
				}
			}
		})
	}
	loop(func(i int) { // the timer runs out at any moment
		a.staging <- struct{}{}
		a.keepShelf(time.Duration(i%40) * time.Millisecond)
		<-a.staging
		time.Sleep(3 * time.Millisecond)
	})
	loop(func(i int) {
		if len(served) == 0 { // a scan that meets damage waits a minute for the next try
			time.Sleep(time.Millisecond)
			return
		}
		at := int64(i*1234567) % baselineBytes
		b.change(t, name, at, b.baseline[at]^1)
		time.Sleep(time.Millisecond)
		b.change(t, name, at, b.baseline[at])
		time.Sleep(20 * time.Millisecond)
	})
	b.await("a chunk", func() bool { return len(served) > 0 })
	time.Sleep(2 * time.Second)
	close(stop)
	for range 4 {
		<-ended
	}
	a.close()
	t.Log(len(served), "chunks served")
	a.staging <- struct{}{}
	defer func() { <-a.staging }()
	if a.shelf.held != nil {
		t.Fatal("the shelf outlives the service")
	}
}

// A peer that sends one request after another and takes no answer makes the holder read
// one chunk at a time and never two at once, and only while it asks.
func TestReviewTransferFloodOfRequests(t *testing.T) {
	b := newBigHolderNet(t)
	d := b.count()
	conn := b.rawBulk(t)
	go func() {
		for {
			if _, err := conn.Receive(context.Background()); err != nil {
				return
			}
		}
	}()
	for i := range 200 {
		b.requestPart(t, conn, record.StageRequest{Checkpoint: b.d, Part: 3, Artifact: b.ref.Name, Index: uint64(i % 3), Count: 16})
	}
	b.deliverRaw(t, conn, 1)
	b.await("the frame behind the requests", func() bool { return b.ingested() == 1 })
	if n := d.running.Load(); n > 1 {
		t.Fatalf("%d reads at once", n)
	}
	close(d.gate)
	time.Sleep(500 * time.Millisecond)
	if n := d.began.Load(); n > 2+3+3 { // the first one, then the table and the chunks of the last
		t.Fatalf("%d reads for 200 requests of which only the last counts", n)
	}
}

// A holder that answers BUSY behind the first chunks, or with another length, does not
// confuse a fetch of several chunks, and one that is always BUSY for the second does not
// hold it for ever.
func TestReviewTransferBusyInTheMiddle(t *testing.T) {
	limits := stageLimits{silence: 300 * time.Millisecond, chunk: 20 * time.Second, busy: 2 * time.Second, remind: 100 * time.Millisecond, pause: 5 * time.Millisecond}
	busy := 3
	h := newOddHolder(t, limits, func(ctx context.Context, h *oddHolder, corr record.UUID, req record.StageRequest) {
		c := record.StageChunk{Checkpoint: req.Checkpoint, Part: 1, Length: stageChunkBytes + 5, Data: make([]byte, 1<<19)}
		for range 8 {
			h.send(ctx, corr, c)
			c.Offset += 1 << 19
		}
		c.Offset, c.Index, c.Data = 0, 1, make([]byte, 5)
		if busy != 0 {
			busy--
			c.Code, c.Data = uint16(receiver.StageBusy), nil
		}
		h.send(ctx, corr, c)
	})
	req := receiver.StageRequest{Checkpoint: record.Hash{7}, Part: receiver.PartManifest, Count: 2}
	got, err := h.peer.fetch(t.Context(), h.b, req)
	if err != nil || len(got) != 2 || len(got[1].Data) != 5 || busy != 0 {
		t.Fatal(len(got), err, busy)
	}
	busy = 1 << 30
	start := time.Now()
	if _, err := h.peer.fetch(t.Context(), h.b, req); !errors.Is(err, errStageSlow) {
		t.Fatal(err)
	}
	if took := time.Since(start); took > 10*time.Second {
		t.Fatal(took)
	}
}

// A node without runs, as every daemon is, answers NOT_HELD and reads nothing.
func TestReviewTransferDefaultNodeServesNothing(t *testing.T) {
	n := newCatchUpNet(t, 4570)
	n.open(roleB, roleA)
	attachCatchUp(n, roleA, false)
	attachCatchUp(n, roleB, false)
	d := &gatedReads{Backend: n.tr[roleA].catchUp.journals.backend, gate: make(chan struct{})}
	n.tr[roleA].catchUp.journals = NewSharedJournals(d, trimLimits)
	p := dialRole(t, n, roleB, roleA).(*bulkPeer)
	for _, part := range []receiver.StagePart{receiver.PartManifest, receiver.PartTable, receiver.PartChunk} {
		req := receiver.StageRequest{Checkpoint: record.Hash{1}, Part: part, Count: 1}
		if part != receiver.PartManifest {
			req.Artifact = "base"
		}
		got, err := p.fetch(t.Context(), n.tr[roleB].catchUp, req)
		if err != nil || got[0].Code != receiver.StageNotHeld || len(got[0].Data) != 0 {
			t.Fatalf("part %d: %+v, %v", part, got, err)
		}
	}
	if d.began.Load() != 0 || n.tr[roleA].shelf.held != nil {
		t.Fatal("a node without runs read a checkpoint")
	}
}

// The predecessor of a checkpoint that is served gives its manifest and nothing else.
func TestReviewTransferPredecessorIsOnlyAManifest(t *testing.T) {
	b := newBigHolderNet(t)
	d := b.slow(0)
	dialRole(t, b.catchUpNet, roleB, roleA)
	old := b.d
	b.next(t)
	b.fetch(t, receiver.PartManifest, 0, 1)
	current := b.d
	b.d = old
	if c := b.fetch(t, receiver.PartManifest, 0, 1)[0]; c.Code != receiver.StageOK {
		t.Fatalf("its manifest: code %d", c.Code)
	}
	for _, part := range []receiver.StagePart{receiver.PartTable, receiver.PartChunk} {
		if c := b.fetch(t, part, 0, 1)[0]; c.Code != receiver.StageNotHeld || len(c.Data) != 0 {
			t.Fatalf("part %d: code %d, %d bytes", part, c.Code, len(c.Data))
		}
	}
	if n, _ := d.read(); n != 0 {
		t.Fatalf("%d bytes read", n)
	}
	// Another whole manifest in its file is not it.
	disk := b.tr[roleA].catchUp.journals.backend
	other, err := readDiskFile(t.Context(), disk, b.storeDir()+"/manifest-"+hexOf(current), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if err := vfs.PublishFile(t.Context(), disk, b.storeDir()+"/tmp-review", b.storeDir()+"/manifest-"+hexOf(old), other, func(string) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if c := b.fetch(t, receiver.PartManifest, 0, 1)[0]; c.Code != receiver.StageNotHeld || len(c.Data) != 0 {
		t.Fatalf("another manifest under its name: code %d, %d bytes", c.Code, len(c.Data))
	}
}

// The disk is taken in the middle of a reply of three chunks. The reply says BUSY from
// there on, with the length of the part, and the fetch gets all three in the end.
func TestReviewTransferHolderBusyBehindTheFirstChunk(t *testing.T) {
	const idle = 1500 * time.Millisecond
	b := newBigHolderNetWith(t, patient(idle))
	d := b.slow(5 * time.Millisecond)
	dialRole(t, b.catchUpNet, roleB, roleA)
	b.fetch(t, receiver.PartTable, 0, 1) // three reads
	a := b.tr[roleA]
	taken := make(chan struct{})
	go func() {
		defer close(taken)
		for { // the fourth is the first chunk
			if _, at := d.read(); len(at) > 3 {
				break
			}
			time.Sleep(time.Millisecond)
		}
		a.staging <- struct{}{}
		time.Sleep(2 * idle)
		<-a.staging
	}()
	got := b.fetch(t, receiver.PartChunk, 0, 3)
	<-taken
	for i, c := range got {
		if c.Code != receiver.StageOK || !bytes.Equal(c.Data, b.baseline[i<<22:min(baselineBytes, (i+1)<<22)]) {
			t.Fatalf("chunk %d: code %d, %d bytes", i, c.Code, len(c.Data))
		}
	}
	if _, at := d.read(); len(at) != 3+1+3 {
		t.Fatalf("%d reads: the disk was not taken in the middle, or a chunk behind a BUSY one was read", len(at))
	}
}

// Each request sets the time of the shelf anew.
func TestReviewTransferShelfStaysWhileItIsUsed(t *testing.T) {
	tr := &catchUpTransport{ctx: t.Context(), staging: make(chan struct{}, 1)}
	tr.shelf.held = []*heldStage{{}}
	for range 12 {
		tr.staging <- struct{}{}
		if len(tr.shelf.held) != 1 {
			t.Fatal("dropped between two requests")
		}
		tr.keepShelf(400 * time.Millisecond)
		<-tr.staging
		time.Sleep(50 * time.Millisecond)
	}
	tr.dropShelf()
	if tr.shelf.held != nil {
		t.Fatal("kept behind the end")
	}
}
