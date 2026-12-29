package normalnode

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"go/ast"
	"go/constant"
	"go/parser"
	"go/token"
	"go/types"
	"io/fs"
	"math/rand/v2"
	"path"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/transport"
	"git.buetow.org/homelabfs/internal/vfs"
)

// daemonLimits reads the connection limits that the daemon really uses from its
// source, so that a change there is tested here and not a copy of the old value.
func daemonLimits(t *testing.T) transport.Limits {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), "../daemoncli/replserve.go", nil, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	var found []*ast.CompositeLit
	ast.Inspect(file, func(n ast.Node) bool {
		if lit, ok := n.(*ast.CompositeLit); ok && types.ExprString(lit.Type) == "transport.Limits" {
			found = append(found, lit)
		}
		return true
	})
	if len(found) != 1 {
		t.Fatalf("the daemon has %d transport.Limits, want 1", len(found))
	}
	values := map[string]uint64{}
	for _, e := range found[0].Elts {
		kv := e.(*ast.KeyValueExpr)
		v, err := types.Eval(token.NewFileSet(), nil, token.NoPos, types.ExprString(kv.Value))
		if err != nil {
			t.Fatal(err)
		}
		n, exact := constant.Uint64Val(constant.ToInt(v.Value))
		if !exact {
			t.Fatalf("%s is no constant number", types.ExprString(kv))
		}
		values[types.ExprString(kv.Key)] = n
	}
	return transport.Limits{Message: uint32(values["Message"]), Queue: uint32(values["Queue"]), Bytes: values["Bytes"], Operations: uint32(values["Operations"])}
}

// bigHolderNet has a session and a bulk connection from B to A with the daemon's
// limits. A holds a published checkpoint with a baseline of baselineBytes.
type bigHolderNet struct {
	*catchUpNet
	h        *bulkHolder
	d        record.Hash
	ref      record.ArtifactRef
	baseline []byte
}

const (
	bigSeed       = 4540
	baselineBytes = 9<<20 + 12345 // three chunks
)

func newBigHolderNet(t *testing.T) *bigHolderNet {
	t.Helper()
	limits := daemonLimits(t)
	n := catchUpOver(t, newSocketNetWith(t, bigSeed, true, func(_ int, c *transport.Config) { c.Limits = limits }))
	n.open(roleB, roleA)
	attachCatchUp(n, roleA, true)
	attachCatchUp(n, roleB, true)
	b := &bigHolderNet{catchUpNet: n, baseline: make([]byte, baselineBytes)}
	_, _ = rand.NewChaCha8([32]byte{45}).Read(b.baseline)
	disk := newStoreDisk(t, vfs.Config{})
	b.publish(t, disk)
	a := n.tr[roleA].catchUp
	a.journals = NewSharedJournals(disk, trimLimits)
	_, hash, _, ok := a.repl.installedAt()
	if !ok {
		t.Fatal("A has no authority")
	}
	a.roles.runs.capacity = replicaCapacity{authority: hash, digest: record.Hash{1}}
	b.h = &bulkHolder{c: n.tr[roleB].catchUp, peer: n.w.nodes[roleA].launch}
	return b
}

// publish writes the checkpoint of a covered world of the same seed, but with the
// large baseline, as the current one of a new store.
func (b *bigHolderNet) publish(t *testing.T, disk *gcDisk) {
	t.Helper()
	w := newCoveredWorld(t, bigSeed)
	_, m, err := storeHolder(t.Context(), w.disk, w.authority)
	if err != nil {
		t.Fatal(err)
	}
	s, err := closurestore.Open(t.Context(), unlocked{disk.Simulator}, m.Cluster, m.Closure)
	if err != nil {
		t.Fatal(err)
	}
	if b.ref, err = s.Put(t.Context(), b.baseline); err != nil {
		t.Fatal(err)
	}
	m.Baseline, m.Archive, m.Predecessor = b.ref, nil, nil
	c, err := s.Publish(t.Context(), m, nil)
	if err != nil {
		t.Fatal(err)
	}
	b.d = c.Digest
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
}

func (b *bigHolderNet) fetch(t *testing.T, part receiver.StagePart, index uint64, count uint32) []receiver.StageChunk {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	req := receiver.StageRequest{Checkpoint: b.d, Part: part, Artifact: b.ref.Name, Index: index, Count: count}
	if part == receiver.PartManifest {
		req.Artifact = ""
	}
	got, err := b.h.Fetch(ctx, req)
	if err != nil {
		t.Fatalf("part %d from %d, %d chunks: %v", part, index, count, err)
	}
	if len(got) != int(count) {
		t.Fatalf("%d chunks, want %d", len(got), count)
	}
	return got
}

// Chunks of 4 MiB arrive whole over connections with the daemon's limits, and
// delivery goes on over the same connection.
func TestStageChunksCrossTheDaemonLimits(t *testing.T) {
	b := newBigHolderNet(t)
	p := dialRole(t, b.catchUpNet, roleB, roleA)
	var data []byte
	for i, c := range b.fetch(t, receiver.PartChunk, 0, 3) {
		if c.Code != receiver.StageOK || c.Index != uint64(i) || c.Length != baselineBytes {
			t.Fatalf("chunk %d: code %d, index %d, length %d", i, c.Code, c.Index, c.Length)
		}
		data = append(data, c.Data...)
	}
	if !bytes.Equal(data, b.baseline) {
		t.Fatal("the chunks are not the baseline")
	}
	last := b.fetch(t, receiver.PartChunk, 2, 2)
	if !bytes.Equal(last[0].Data, b.baseline[8<<20:]) || last[1].Code != receiver.StageNotHeld {
		t.Fatalf("last chunk of %d bytes, then code %d", len(last[0].Data), last[1].Code)
	}
	if table := b.fetch(t, receiver.PartTable, 0, 1)[0]; len(table.Data) != 3*32 {
		t.Fatalf("hash table of %d bytes", len(table.Data))
	}
	if m := b.fetch(t, receiver.PartManifest, 0, 1)[0]; m.Code != receiver.StageOK || uint64(len(m.Data)) != m.Length {
		t.Fatalf("manifest: code %d, %d of %d bytes", m.Code, len(m.Data), m.Length)
	}
	b.deliver(p, b.frame(b.stream(roleB, "b"), roleB, 1))
	b.await("B's frame at A after the chunks", func() bool { return b.ingested() == 1 })
}

// heldDisk holds up every read of an artifact until gate is closed.
type heldDisk struct {
	segment.Backend
	reading, gate chan struct{}
}

func (d *heldDisk) Open(ctx context.Context, name string, flags int, mode fs.FileMode) (vfs.File, error) {
	if strings.HasPrefix(path.Base(name), "artifact") {
		select {
		case d.reading <- struct{}{}:
		default:
		}
		select {
		case <-d.gate:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return d.Backend.Open(ctx, name, flags, mode)
}

// A holder that is slow to reply still takes the frames of the same connection.
// A request replaces the one before, which its fetcher gave up.
func TestSlowStageReplyHoldsUpNoDelivery(t *testing.T) {
	b := newBigHolderNet(t)
	a := b.tr[roleA].catchUp
	d := &heldDisk{Backend: a.journals.backend, reading: make(chan struct{}, 1), gate: make(chan struct{})}
	a.journals = NewSharedJournals(d, trimLimits)
	p := dialRole(t, b.catchUpNet, roleB, roleA)
	ctx, cancel := context.WithCancel(t.Context())
	first := make(chan error, 1)
	go func() {
		_, err := b.h.Fetch(ctx, receiver.StageRequest{Checkpoint: b.d, Part: receiver.PartChunk, Artifact: b.ref.Name, Count: 3})
		first <- err
	}()
	<-d.reading
	b.deliver(p, b.frame(b.stream(roleB, "b"), roleB, 1))
	b.await("B's frame at A during the reply", func() bool { return b.ingested() == 1 })
	cancel()
	if err := <-first; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	time.AfterFunc(50*time.Millisecond, func() { close(d.gate) })
	if got := b.fetch(t, receiver.PartChunk, 1, 1)[0]; !bytes.Equal(got.Data, b.baseline[4<<20:8<<20]) {
		t.Fatal("the second fetch got something else")
	}
}

// A fetch that is cancelled in the middle of a chunk leaves nothing behind for the
// next one on the same connection.
func TestFetchAfterACancelledFetch(t *testing.T) {
	b := newBigHolderNet(t)
	p := dialRole(t, b.catchUpNet, roleB, roleA).(*bulkPeer)
	for range 3 {
		ctx, cancel := context.WithCancel(t.Context())
		ended := make(chan struct{})
		go func() {
			defer close(ended)
			_, _ = b.h.Fetch(ctx, receiver.StageRequest{Checkpoint: b.d, Part: receiver.PartChunk, Artifact: b.ref.Name, Count: 3})
		}()
		b.await("the first piece", func() bool {
			p.stageMu.Lock()
			defer p.stageMu.Unlock()
			return p.stage != nil && p.stage.started
		})
		cancel()
		<-ended
		if got := b.fetch(t, receiver.PartChunk, 1, 1)[0]; !bytes.Equal(got.Data, b.baseline[4<<20:8<<20]) {
			t.Fatal("the next fetch got something else")
		}
	}
}

// A reply that a new request replaced stops between two pieces.
func TestReplacedStageReplyStops(t *testing.T) {
	conn, header, p := confirmBulkReplyPath(t, false)
	a := newStageAssembly(record.UUID{9}, receiver.StageRequest{Checkpoint: record.Hash{7}, Part: receiver.PartChunk, Artifact: "base", Count: 1})
	p.setStage(a)
	c := piece(0, 0, int(record.ClosureChunkSize))
	size, err := stagePieceBytes(conn.Info().Limits.Message, header, c)
	if err != nil {
		t.Fatal(err)
	}
	asked := 0
	replaced := func() bool { asked++; return asked > 2 }
	if err := sendStagePieces(t.Context(), conn, header, a.correlation, c, replaced); err != nil || asked != 3 {
		t.Fatal(asked, err)
	}
	// A marker behind them shows that nothing else came.
	if err := sendStageFrame(t.Context(), conn, header, a.correlation, piece(1, 0, 1)); err != nil {
		t.Fatal(err)
	}
	select {
	case <-a.done:
	case <-time.After(10 * time.Second):
		t.Fatal("the marker did not arrive")
	}
	if want := "another chunk than 0"; size >= int(record.ClosureChunkSize)/2 || !strings.Contains(a.err.Error(), want) {
		t.Fatalf("pieces of %d bytes, then %v", size, a.err)
	}
}

// A piece fills the message limit exactly, and is never larger than a chunk.
func TestStagePieceFillsTheMessage(t *testing.T) {
	launch := func(b byte) record.Launch { return record.Launch{Node: record.UUID{b}, Incarnation: record.UUID{b, 1}} }
	header := record.ControlHeader{Authority: record.Hash{1}, Closure: record.UUID{1}, Sender: launch(2), Receiver: launch(3), Session: record.UUID{4}}
	c := record.StageChunk{Checkpoint: record.Hash{7}, Part: 3, Artifact: strings.Repeat("a", 64), Length: 8 << 20, Data: make([]byte, record.ClosureChunkSize)}
	limit := daemonLimits(t).Message
	n, err := stagePieceBytes(limit, header, c)
	if err != nil {
		t.Fatal(err)
	}
	c.Data = c.Data[:n]
	raw, err := record.EncodeControl(record.NormalControl{Header: header, Payload: c})
	if err != nil || transport.HeaderSize+len(raw) != int(limit) {
		t.Fatalf("a message of %d bytes, limit %d: %v", transport.HeaderSize+len(raw), limit, err)
	}
	if n, err := stagePieceBytes(transport.MaxMessage, header, c); err != nil || n != int(record.ClosureChunkSize) {
		t.Fatal(n, err)
	}
	for _, limit := range []uint32{transport.HeaderSize + 200, minStagePiece} {
		if n, err := stagePieceBytes(limit, header, c); err == nil {
			t.Fatalf("%d bytes in a message of %d", n, limit)
		}
	}
}

// piece is an OK piece of n bytes of the test part, which is 5 MiB long.
func piece(index uint64, offset uint32, n int) record.StageChunk {
	return record.StageChunk{Checkpoint: record.Hash{7}, Part: 3, Artifact: "base", Index: index, Offset: offset, Length: 5 << 20, Data: make([]byte, n)}
}

func changed(c record.StageChunk, change func(*record.StageChunk)) record.StageChunk {
	change(&c)
	return c
}

// Each sequence is refused at its last piece, not earlier and not later, and what
// comes behind it changes nothing.
func TestBrokenStagePiecesAreRefused(t *testing.T) {
	const mib = 1 << 20
	half := piece(0, 0, 2*mib)
	for name, pieces := range map[string][]record.StageChunk{
		"starts behind the start":  {piece(0, 1, mib)},
		"gap":                      {half, piece(0, 2*mib+1, mib)},
		"overlap":                  {half, piece(0, 2*mib-1, mib)},
		"twice":                    {half, half},
		"empty":                    {half, piece(0, 2*mib, 0)},
		"empty first":              {piece(0, 0, 0)},
		"over the chunk":           {half, piece(0, 2*mib, 2*mib+1)},
		"over the length":          {piece(0, 0, 4*mib), piece(1, 0, mib+1)},
		"behind the length":        {piece(0, 0, 4*mib), piece(1, 0, mib), piece(2, 0, 1)},
		"next chunk too early":     {half, piece(1, 0, mib)},
		"chunk left out":           {piece(1, 0, mib)},
		"length changes":           {half, changed(piece(0, 2*mib, mib), func(c *record.StageChunk) { c.Length++ })},
		"length changes later":     {piece(0, 0, 4*mib), changed(piece(1, 0, mib), func(c *record.StageChunk) { c.Length++ })},
		"code changes":             {half, changed(piece(0, 2*mib, 0), func(c *record.StageChunk) { c.Code = 1 })},
		"code changes, no offset":  {half, changed(piece(0, 0, 0), func(c *record.StageChunk) { c.Code = 1 })},
		"not held with data":       {changed(half, func(c *record.StageChunk) { c.Code = 1 })},
		"another checkpoint":       {half, changed(piece(0, 2*mib, mib), func(c *record.StageChunk) { c.Checkpoint[0]++ })},
		"another part":             {half, changed(piece(0, 2*mib, mib), func(c *record.StageChunk) { c.Part = 2 })},
		"another artifact":         {half, changed(piece(0, 2*mib, mib), func(c *record.StageChunk) { c.Artifact = "other" })},
		"length zero but has data": {changed(half, func(c *record.StageChunk) { c.Length = 0 })},
	} {
		t.Run(name, func(t *testing.T) {
			p := new(bulkPeer)
			a := newStageAssembly(record.UUID{1}, receiver.StageRequest{Checkpoint: record.Hash{7}, Part: receiver.PartChunk, Artifact: "base", Count: 3})
			p.setStage(a)
			for i, c := range pieces {
				if a.over {
					t.Fatalf("ended before piece %d: %v", i, a.err)
				}
				p.routeChunk(a.correlation, c)
			}
			if !a.over || !errors.Is(a.err, receiver.ErrNoHolder) || a.whole != nil || a.data != nil {
				t.Fatalf("over %v, %d chunks, %d bytes: %v", a.over, len(a.whole), len(a.data), a.err)
			}
			p.routeChunk(a.correlation, half)
			if a.whole != nil || a.data != nil {
				t.Fatal("took a piece after the end")
			}
		})
	}
}

// A length that the peer only claims takes no more memory than one chunk, and the
// pieces of a fetch with another correlation or of none are not taken.
func TestStageAssemblyIsBounded(t *testing.T) {
	p := new(bulkPeer)
	p.routeChunk(record.UUID{}, piece(0, 0, 1)) // no fetch runs
	a := newStageAssembly(record.UUID{1}, receiver.StageRequest{Checkpoint: record.Hash{7}, Part: receiver.PartChunk, Artifact: "base", Count: 16})
	p.setStage(a)
	p.routeChunk(record.UUID{2}, piece(0, 0, 1))
	if a.started {
		t.Fatal("took a piece of another fetch")
	}
	p.routeChunk(a.correlation, changed(piece(0, 0, 1), func(c *record.StageChunk) { c.Length = 1 << 63 }))
	if a.over || len(a.data) != 1 || cap(a.data) > int(record.ClosureChunkSize)*5/4 {
		t.Fatalf("over %v, %d bytes, room for %d", a.over, len(a.data), cap(a.data))
	}
}

// An empty part is one empty chunk, and a chunk that is not held is answered
// without data beside those that are.
func TestStageAssemblyWithoutData(t *testing.T) {
	req := receiver.StageRequest{Checkpoint: record.Hash{7}, Part: receiver.PartChunk, Artifact: "base", Count: 1}
	empty := newStageAssembly(record.UUID{1}, req)
	empty.take(changed(piece(0, 0, 0), func(c *record.StageChunk) { c.Length = 0 }))
	if !empty.over || empty.err != nil || empty.whole[0].Code != receiver.StageOK {
		t.Fatal(empty.over, empty.err)
	}
	req.Index, req.Count = 1, 3
	mixed := newStageAssembly(record.UUID{1}, req)
	mixed.take(piece(1, 0, 1<<20))
	for i := range uint64(2) {
		mixed.take(changed(piece(2+i, 0, 0), func(c *record.StageChunk) { c.Code = 1 }))
	}
	if mixed.err != nil || len(mixed.whole) != 3 || len(mixed.whole[0].Data) != 1<<20 || mixed.whole[2].Code != receiver.StageNotHeld {
		t.Fatal(len(mixed.whole), mixed.err)
	}
}

func hexOf(h record.Hash) string { return hex.EncodeToString(h[:]) }
