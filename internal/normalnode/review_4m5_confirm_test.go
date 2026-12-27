package normalnode

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/transport"
)

// Check the reply direction. A chunk sent from B to A fails the role check
// even if the message would fit.
func TestConfirm4m5FullChunkFromSequencerToReplica(t *testing.T) {
	t.Run("default", func(t *testing.T) { confirmChunkBudget(t, false) })
	t.Run("staging", func(t *testing.T) { confirmChunkBudget(t, true) })
}

func confirmBulkReplyPath(t *testing.T, large bool) (*transport.Conn, record.ControlHeader, *bulkPeer) {
	t.Helper()
	n := catchUpOver(t, newSocketNetWith(t, 4630, true, func(_ int, c *transport.Config) {
		if large {
			c.Limits.Message, c.Limits.Bytes = 8<<20, 16<<20
		}
	}))
	n.open(roleB, roleA)
	dialRole(t, n, roleB, roleA)
	b := n.w.nodes[roleB].launch
	a := n.tr[roleA]
	a.mu.Lock()
	conn := a.served[b.Node].conn
	a.mu.Unlock()
	l, err := n.carriers[roleA].link(b)
	if err != nil {
		t.Fatal(err)
	}
	p := n.tr[roleB].peerTo(n.w.nodes[roleA].launch.Node)
	return conn, l.header, p
}

func confirmChunkBudget(t *testing.T, large bool) {
	t.Helper()
	conn, header, p := confirmBulkReplyPath(t, large)
	corr := record.UUID{9}
	got := newStageAssembly(corr, receiver.StageRequest{Checkpoint: record.Hash{3}, Part: receiver.PartChunk, Artifact: "base", Count: 1})
	p.setStage(got)
	defer p.setStage(nil)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	data := bytes.Repeat([]byte{0x3c}, int(record.ClosureChunkSize))
	payload := record.StageChunk{Checkpoint: record.Hash{3}, Part: 3, Artifact: "base", Length: uint64(len(data)), Data: data}
	err := sendStageFrame(ctx, conn, header, corr, payload)
	if !large {
		if err == nil || !strings.Contains(err.Error(), "message bound") {
			t.Fatalf("expected the message limit, got %v", err)
		}
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-got.done:
		if len(got.whole) != 1 || got.whole[0].Length != uint64(len(data)) || !bytes.Equal(got.whole[0].Data, data) {
			t.Fatal("incomplete chunk", got.err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	case <-p.ended:
		t.Fatal("connection ended before chunk arrived")
	}
}

// An earlier holder can answer with a decodable manifest that does not
// belong to D. Do not select its predecessor or stop trying other holders.
func TestConfirm4m5ManifestFallback(t *testing.T) {
	w := newCoveredWorld(t, 4631)
	h, m, err := storeHolder(t.Context(), w.disk, w.authority)
	if err != nil || h == nil {
		t.Fatal(err, h)
	}
	m.Predecessor = &record.Hash{1}
	wrong, err := record.EncodeClosureCheckpoint(m)
	if err != nil {
		t.Fatal(err)
	}
	bad := manifestHolder{d: h.Checkpoint(), raw: wrong}
	if _, err := fetchPart(t.Context(), bad, h.Checkpoint()); !errors.Is(err, receiver.ErrNoHolder) {
		t.Fatalf("wrong manifest accepted, err=%v", err)
	}
	pred, err := predecessorFor(t.Context(), w.disk, w.authority, h.Checkpoint(), []receiver.StageSource{bad, h})
	if err != nil || pred != nil {
		t.Fatalf("fallback used a wrong predecessor: %v, %v", pred, err)
	}
}

func TestConfirm4m5HolderCapacityBoundToAuthority(t *testing.T) {
	w := newCoveredWorld(t, 4632)
	h, m, err := storeHolder(t.Context(), w.disk, w.authority)
	if err != nil || h == nil {
		t.Fatal(err, h)
	}
	req := record.StageRequest{Checkpoint: h.Checkpoint(), Part: 1, Count: 1}
	c := &CatchUp{repl: w.nodes[roleA].r, journals: NewSharedJournals(w.disk, trimLimits), roles: RoleConfig{runs: &runsConfig{}}}
	tr := &catchUpTransport{ctx: t.Context(), catchUp: c}
	for _, tc := range []struct {
		capacity replicaCapacity
		want     receiver.StageCode
	}{
		{replicaCapacity{authority: m.Authority}, receiver.StageNotHeld},
		{replicaCapacity{authority: record.Hash{1}, digest: record.Hash{3}}, receiver.StageNotHeld},
		{replicaCapacity{authority: m.Authority, digest: record.Hash{3}}, receiver.StageOK},
	} {
		c.roles.runs.capacity = tc.capacity
		got := tr.holdStage(t.Context(), req)
		if len(got) != 1 || got[0].Code != tc.want || (len(got[0].Data) > 0) != (tc.want == receiver.StageOK) {
			t.Fatalf("unexpected result for capacity %+v", tc.capacity)
		}
	}
}

// A length too large for int64 used to evade the signed bound when the
// receiver learned it from piece zero. No second piece is needed to refuse it.
type confirmWideManifest struct{ calls int }

func (h *confirmWideManifest) Fetch(_ context.Context, req receiver.StageRequest) ([]receiver.StageChunk, error) {
	h.calls++
	if h.calls > 1 {
		return nil, receiver.ErrNoHolder
	}
	return []receiver.StageChunk{{Checkpoint: req.Checkpoint, Part: req.Part, Length: 1 << 63, Data: make([]byte, record.ClosureChunkSize)}}, nil
}

func TestConfirm4m5WideManifestStopsAtFirstPiece(t *testing.T) {
	h := new(confirmWideManifest)
	_, err := fetchPart(t.Context(), h, record.Hash{1})
	if !errors.Is(err, receiver.ErrNoHolder) || h.calls != 1 {
		t.Fatalf("calls=%d, err=%v", h.calls, err)
	}
}
