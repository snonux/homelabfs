package normalnode

import (
	"bytes"
	"context"
	"io/fs"
	"net"
	"net/netip"
	"os"
	"path"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/transport"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Transfers of many requests: what the holder reads from its disk for them, and what
// becomes of one while the disk is slow, damaged or written.

// slowReads notes what is read of the artifacts and takes perMiB for each MiB.
type slowReads struct {
	segment.Backend
	perMiB time.Duration
	mu     sync.Mutex
	bytes  int
	at     []int64 // the offset of each read
}

type slowFile struct {
	vfs.File
	vfs.Statter
	d *slowReads
}

func (d *slowReads) Open(ctx context.Context, name string, flags int, mode fs.FileMode) (vfs.File, error) {
	f, err := d.Backend.Open(ctx, name, flags, mode)
	if err != nil || !strings.HasPrefix(path.Base(name), "artifact") {
		return f, err
	}
	return slowFile{f, f.(vfs.Statter), d}, nil
}

func (f slowFile) ReadAt(ctx context.Context, b []byte, off int64) (int, error) {
	f.d.mu.Lock()
	f.d.bytes, f.d.at = f.d.bytes+len(b), append(f.d.at, off)
	f.d.mu.Unlock()
	select {
	case <-time.After(f.d.perMiB * time.Duration(len(b)) >> 20):
	case <-ctx.Done():
		return 0, ctx.Err()
	}
	return f.File.ReadAt(ctx, b, off)
}

func (d *slowReads) read() (int, []int64) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.bytes, slices.Clone(d.at)
}

func (b *bigHolderNet) slow(perMiB time.Duration) *slowReads {
	a := b.tr[roleA].catchUp
	d := &slowReads{Backend: a.journals.backend, perMiB: perMiB}
	a.journals = NewSharedJournals(d, trimLimits)
	return d
}

// transfer fetches the checkpoint as a resync does, one chunk for each request.
func (b *bigHolderNet) transfer(t *testing.T) {
	t.Helper()
	if m := b.fetch(t, receiver.PartManifest, 0, 1)[0]; m.Code != receiver.StageOK {
		t.Fatalf("manifest: code %d", m.Code)
	}
	if c := b.fetch(t, receiver.PartTable, 0, 1)[0]; c.Code != receiver.StageOK || len(c.Data) != 3*32 {
		t.Fatalf("table: code %d, %d bytes", c.Code, len(c.Data))
	}
	for i := range uint64(3) {
		b.chunk(t, i)
	}
}

// chunk fetches one chunk of the baseline and compares it.
func (b *bigHolderNet) chunk(t *testing.T, i uint64) {
	t.Helper()
	c := b.fetch(t, receiver.PartChunk, i, 1)[0]
	if c.Code != receiver.StageOK || !bytes.Equal(c.Data, b.baseline[i<<22:min(baselineBytes, (i+1)<<22)]) {
		t.Fatalf("chunk %d: code %d, %d bytes", i, c.Code, len(c.Data))
	}
}

// The disk is read once for the table, which no file has, and once for the chunks,
// however many requests the transfer takes.
func TestStageTransferReadsTheDiskTwiceNotPerRequest(t *testing.T) {
	b := newBigHolderNet(t)
	d := b.slow(0)
	dialRole(t, b.catchUpNet, roleB, roleA)
	b.transfer(t)
	n, at := d.read()
	if n != 2*baselineBytes || len(at) != 6 {
		t.Fatalf("a transfer of %d bytes read %d in %d reads", baselineBytes, n, len(at))
	}
	b.chunk(t, 1)
	if again, _ := d.read(); again != n+4<<20 {
		t.Fatalf("one more chunk read %d bytes", again-n)
	}
}

// patientNet leaves the control and the live connection of an endpoint without a read
// deadline. In a daemon their own traffic keeps them; here only the bulk connection
// is under test.
type patientNet struct {
	transport.TCP
	perMiB time.Duration // what a write of 1 MiB takes on the bulk connection
	mu     sync.Mutex
	conns  int
}

type patientConn struct{ net.Conn }

func (patientConn) SetReadDeadline(time.Time) error { return nil }

type patientListener struct {
	net.Listener
	n *patientNet
}

func (n *patientNet) wrap(c net.Conn, err error) (net.Conn, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	switch n.conns++; {
	case err != nil:
		return c, err
	case n.conns <= 2:
		return patientConn{c}, nil
	}
	return slowConn{c, n.perMiB}, nil
}

type slowConn struct {
	net.Conn
	perMiB time.Duration
}

func (c slowConn) Write(b []byte) (int, error) {
	done := 0
	for part := range slices.Chunk(b, 64<<10) {
		time.Sleep(c.perMiB * time.Duration(len(part)) >> 20)
		n, err := c.Conn.Write(part)
		if done += n; err != nil {
			return done, err
		}
	}
	return done, nil
}

func (n *patientNet) Dial(ctx context.Context, local, remote netip.AddrPort) (net.Conn, error) {
	return n.wrap(n.TCP.Dial(ctx, local, remote))
}

func (n *patientNet) Listen(ctx context.Context, local netip.AddrPort) (net.Listener, error) {
	l, err := n.TCP.Listen(ctx, local)
	return patientListener{l, n}, err
}

func (l patientListener) Accept() (net.Conn, error) { return l.n.wrap(l.Listener.Accept()) }

func patient(idle time.Duration) func(*transport.Config) {
	return func(c *transport.Config) { c.Timeout, c.Network = idle, &patientNet{} }
}

// Reading the whole checkpoint takes longer than the connection may be silent, and the
// transfer ends all the same, on one connection.
func TestStageTransferOutlastsTheIdleLimit(t *testing.T) {
	const idle = 2 * time.Second
	b := newBigHolderNetWith(t, patient(idle))
	d := b.slow(250 * time.Millisecond)
	p := dialRole(t, b.catchUpNet, roleB, roleA)
	start := time.Now()
	if whole := d.perMiB * baselineBytes >> 20; whole <= idle {
		t.Fatalf("a whole read takes only %v", whole)
	}
	b.transfer(t)
	b.deliver(p, b.frame(b.stream(roleB, "b"), roleB, 1))
	b.await("B's frame on the same connection", func() bool { return b.ingested() == 1 })
	t.Log("the transfer took", time.Since(start))
}

// A chunk takes longer on a slow link than the holder's side may hear nothing. Each
// piece is faster than that.
func TestStageChunkOverASlowLink(t *testing.T) {
	const idle = 2 * time.Second
	b := newBigHolderNetWith(t, func(c *transport.Config) {
		c.Timeout, c.Network = idle, &patientNet{perMiB: 700 * time.Millisecond}
	})
	p := dialRole(t, b.catchUpNet, roleB, roleA)
	b.fetch(t, receiver.PartTable, 0, 1)
	start := time.Now()
	b.chunk(t, 0)
	if took := time.Since(start); took < idle*5/4 {
		t.Fatalf("the link is not slow: %v", took)
	}
	b.deliver(p, b.frame(b.stream(roleB, "b"), roleB, 1))
	b.await("B's frame on the same connection", func() bool { return b.ingested() == 1 })
}

// The disk is taken for longer than the connection may be silent. The request is
// answered with StageBusy meanwhile, and in the end with the chunk.
func TestStageRequestWaitsForTheDisk(t *testing.T) {
	const idle = time.Second
	b := newBigHolderNetWith(t, patient(idle))
	dialRole(t, b.catchUpNet, roleB, roleA)
	a := b.tr[roleA]
	a.staging <- struct{}{}
	time.AfterFunc(idle*3/2, func() { <-a.staging })
	start := time.Now()
	b.chunk(t, 2)
	if took := time.Since(start); took < idle*3/2 {
		t.Fatalf("answered after %v without the disk", took)
	}
}

// supersede publishes a second checkpoint at A over the first one.
func (b *bigHolderNet) supersede(t *testing.T) record.Hash {
	t.Helper()
	disk := b.tr[roleA].catchUp.journals.backend.(*slowReads).Backend.(*gcDisk)
	a := b.w.authority
	s, err := closurestore.Open(t.Context(), unlocked{disk.Simulator}, a.Cluster, a.Closure)
	if err != nil {
		t.Fatal(err)
	}
	c, ok, err := s.Current()
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	m, old := c.Manifest, c.Digest
	if m.Baseline, err = s.Put(t.Context(), []byte("the next baseline")); err != nil {
		t.Fatal(err)
	}
	m.Predecessor = &old
	if c, err = s.Publish(t.Context(), m, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	return c.Digest
}

// storeDir is the directory of A's closure store.
func (b *bigHolderNet) storeDir() string {
	return closurestore.Root + "/" + b.w.authority.Cluster.String() + "/" + b.w.authority.Closure.String()
}

// CURRENT names a new checkpoint in the middle of a transfer. The transfer goes on, also
// beside one of the new checkpoint, until the files go.
func TestStageTransferGoesOnWhenThePointerMoves(t *testing.T) {
	b := newBigHolderNet(t)
	b.slow(0)
	dialRole(t, b.catchUpNet, roleB, roleA)
	b.fetch(t, receiver.PartTable, 0, 1)
	b.chunk(t, 0)
	old := b.d
	b.d = b.supersede(t)
	if c := b.fetch(t, receiver.PartManifest, 0, 1)[0]; c.Code != receiver.StageOK {
		t.Fatalf("manifest of the new checkpoint: code %d", c.Code)
	}
	b.d = old
	b.chunk(t, 1)
	name := b.storeDir() + "/artifact-" + hexOf(b.ref.SHA256)
	if err := b.tr[roleA].catchUp.journals.backend.Unlink(t.Context(), name); err != nil {
		t.Fatal(err)
	}
	if c := b.fetch(t, receiver.PartChunk, 2, 1)[0]; c.Code != receiver.StageNotHeld || len(c.Data) != 0 {
		t.Fatalf("a chunk whose file is gone: code %d, %d bytes", c.Code, len(c.Data))
	}
}

// change writes one byte of a file of A's store and returns the old one.
func (b *bigHolderNet) change(t *testing.T, name string, off int64, to byte) byte {
	t.Helper()
	disk := b.tr[roleA].catchUp.journals.backend
	f, err := disk.Open(t.Context(), b.storeDir()+"/"+name, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	was := []byte{0}
	if _, err := f.ReadAt(t.Context(), was, off); err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt(t.Context(), []byte{to}, off); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return was[0]
}

func (b *bigHolderNet) countReports(part string) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := 0
	for _, r := range b.reports {
		if strings.Contains(r, part) {
			n++
		}
	}
	return n
}

// A chunk that is damaged in the middle of a transfer is not held, and the others are.
// The holder says so once. A mended file is served again.
func TestDamagedStageChunkIsNotHeldAlone(t *testing.T) {
	b := newBigHolderNet(t)
	b.slow(0)
	dialRole(t, b.catchUpNet, roleB, roleA)
	b.fetch(t, receiver.PartTable, 0, 1)
	name, at := "artifact-"+hexOf(b.ref.SHA256), int64(5<<20)
	was := b.change(t, name, at, b.baseline[at]^1)
	for range 3 {
		if c := b.fetch(t, receiver.PartChunk, 1, 1)[0]; c.Code != receiver.StageNotHeld || len(c.Data) != 0 {
			t.Fatalf("the damaged chunk: code %d, %d bytes", c.Code, len(c.Data))
		}
		b.chunk(t, 0)
		b.chunk(t, 2)
	}
	if n := b.countReports("stage files"); n != 1 {
		t.Fatalf("%d reports: %q", n, b.reports)
	}
	b.change(t, name, at, was)
	b.chunk(t, 1)
}

// An artifact that is damaged before its table was made is not held at all, since
// nothing says which of its chunks is right. The manifest still is, and B's requests do
// not make A read the file each time.
func TestDamagedStageArtifactHasNoTable(t *testing.T) {
	b := newBigHolderNet(t)
	d := b.slow(0)
	dialRole(t, b.catchUpNet, roleB, roleA)
	b.change(t, "artifact-"+hexOf(b.ref.SHA256), 5<<20, b.baseline[5<<20]^1)
	n, _ := d.read()
	for range 3 {
		for _, part := range []receiver.StagePart{receiver.PartTable, receiver.PartChunk} {
			if c := b.fetch(t, part, 0, 1)[0]; c.Code != receiver.StageNotHeld || len(c.Data) != 0 {
				t.Fatalf("part %d: code %d, %d bytes", part, c.Code, len(c.Data))
			}
		}
	}
	if c := b.fetch(t, receiver.PartManifest, 0, 1)[0]; c.Code != receiver.StageOK {
		t.Fatalf("manifest: code %d", c.Code)
	}
	if after, _ := d.read(); after-n != baselineBytes {
		t.Fatalf("the holder read %d bytes of an artifact of %d", after-n, baselineBytes)
	}
}

// A damaged manifest of the predecessor is not held and reported once. The checkpoint
// itself is served.
func TestDamagedPredecessorIsReportedOnce(t *testing.T) {
	b := newBigHolderNet(t)
	b.slow(0)
	dialRole(t, b.catchUpNet, roleB, roleA)
	old := b.d
	d := b.supersede(t)
	manifest := func(d record.Hash) receiver.StageCode {
		b.d = d
		return b.fetch(t, receiver.PartManifest, 0, 1)[0].Code
	}
	if c := manifest(old); c != receiver.StageOK {
		t.Fatalf("whole predecessor: code %d", c)
	}
	was := b.change(t, "manifest-"+hexOf(old), 40, 0xff)
	for range 3 {
		if c := manifest(old); c != receiver.StageNotHeld {
			t.Fatalf("damaged predecessor: code %d", c)
		}
		if c := manifest(d); c != receiver.StageOK {
			t.Fatalf("checkpoint: code %d", c)
		}
	}
	if n := b.countReports("manifest of the predecessor"); n != 1 {
		t.Fatalf("%d reports: %q", n, b.reports)
	}
	b.change(t, "manifest-"+hexOf(old), 40, was)
	if c := manifest(old); c != receiver.StageOK {
		t.Fatalf("mended predecessor: code %d", c)
	}
}

// A request that was replaced while it waited for the disk is not read.
func TestReplacedStageRequestIsNotRead(t *testing.T) {
	b := newBigHolderNet(t)
	d := b.slow(0)
	conn := b.rawBulk(t)
	a := b.tr[roleA]
	a.staging <- struct{}{} // another connection's request reads
	b.requestPart(t, conn, record.StageRequest{Checkpoint: b.d, Part: 3, Artifact: b.ref.Name, Index: 0, Count: 1})
	b.deliverRaw(t, conn, 1)
	b.await("the frame behind the first request", func() bool { return b.ingested() == 1 })
	time.Sleep(50 * time.Millisecond) // it waits for the disk now
	b.requestPart(t, conn, record.StageRequest{Checkpoint: b.d, Part: 1, Count: 1})
	b.deliverRaw(t, conn, 2)
	b.await("the frame behind the second request", func() bool { return b.ingested() == 2 })
	<-a.staging
	f, err := conn.Receive(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if c, ok := stageChunkOf(f); !ok || c.Part != 1 || c.Code != 0 {
		t.Fatalf("the first answer is for part %d, code %d", c.Part, c.Code)
	}
	if n, _ := d.read(); n != 0 {
		t.Fatalf("%d bytes were read for a request that nobody waits for", n)
	}
}

func (b *bigHolderNet) requestPart(t *testing.T, conn *transport.Conn, req record.StageRequest) record.UUID {
	t.Helper()
	l, err := b.carriers[roleB].link(b.w.nodes[roleA].launch)
	if err != nil {
		t.Fatal(err)
	}
	corr, err := newCorrelation()
	if err != nil {
		t.Fatal(err)
	}
	if err := sendStageFrame(t.Context(), conn, l.header, corr, req); err != nil {
		t.Fatal(err)
	}
	return corr
}

// The connection ends while the holder makes the table. The next one finds what was
// read, so a transfer ends also when every connection is short.
func TestStageScanGoesOnOnTheNextConnection(t *testing.T) {
	b := newBigHolderNet(t)
	d := b.slow(20 * time.Millisecond)
	p := dialRole(t, b.catchUpNet, roleB, roleA)
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		_, _ = b.h.Fetch(context.Background(), receiver.StageRequest{Checkpoint: b.d, Part: receiver.PartTable, Artifact: b.ref.Name, Count: 1})
	}()
	b.await("the second read", func() bool { _, at := d.read(); return len(at) == 2 })
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	<-ended
	dialRole(t, b.catchUpNet, roleB, roleA)
	b.transfer(t)
	if _, at := d.read(); len(at) > 7 || len(at) < 6 { // the second read may have been cut
		t.Fatalf("reads at %d", at)
	}
}
