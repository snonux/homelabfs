package normalnode

import (
	"context"
	"fmt"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/transport"
)

// Staging on a bulk connection (task 4m5). A StageChunk is 4 MiB and does not
// fit the daemon's 1 MiB message limit; until that limit is raised a send
// fails closed and the pin stays. Requests and replies share the delivery
// connection the replica already dialled to the holder.

type bulkHolder struct {
	c    *CatchUp
	peer record.Launch
}

func (c *CatchUp) transportHolder(a record.NormalAuthority) receiver.StageSource {
	if c.transport == nil || c.transport.dialer == nil || c.self.Node == a.Sequencer.Node {
		return nil
	}
	return &bulkHolder{c: c, peer: a.Sequencer}
}

func (h *bulkHolder) Fetch(ctx context.Context, req receiver.StageRequest) ([]receiver.StageChunk, error) {
	p := h.c.transport.peerTo(h.peer.Node)
	if p == nil {
		return nil, fmt.Errorf("%w: no bulk connection to the holder", ErrNotReady)
	}
	return p.fetch(ctx, h.c, req)
}

func sendStage(ctx context.Context, conn *transport.Conn, header record.ControlHeader, payload any) error {
	corr, err := newCorrelation()
	if err != nil {
		return err
	}
	return sendStageFrame(ctx, conn, header, corr, payload)
}

func sendStageFrame(ctx context.Context, conn *transport.Conn, header record.ControlHeader, corr record.UUID, payload any) error {
	raw, err := record.EncodeControl(record.NormalControl{Header: header, Payload: payload})
	if err != nil {
		return err
	}
	return conn.Send(ctx, transport.NormalControl, header.Closure, corr, raw)
}

func toRecordRequest(r receiver.StageRequest) record.StageRequest {
	return record.StageRequest{Checkpoint: r.Checkpoint, Part: uint8(r.Part), Artifact: r.Artifact, Index: r.Index, Count: r.Count}
}

func fromRecordChunk(c record.StageChunk) receiver.StageChunk {
	return receiver.StageChunk{Checkpoint: c.Checkpoint, Part: receiver.StagePart(c.Part), Artifact: c.Artifact, Index: c.Index, Length: c.Length, Code: receiver.StageCode(c.Code), Data: c.Data}
}

func toRecordChunk(c receiver.StageChunk) record.StageChunk {
	return record.StageChunk{Checkpoint: c.Checkpoint, Part: uint8(c.Part), Artifact: c.Artifact, Index: c.Index, Length: c.Length, Code: uint16(c.Code), Data: c.Data}
}

func fromRecordRequest(r record.StageRequest) receiver.StageRequest {
	return receiver.StageRequest{Checkpoint: r.Checkpoint, Part: receiver.StagePart(r.Part), Artifact: r.Artifact, Index: r.Index, Count: r.Count}
}

func (p *bulkPeer) fetch(ctx context.Context, c *CatchUp, req receiver.StageRequest) ([]receiver.StageChunk, error) {
	p.fetchMu.Lock()
	defer p.fetchMu.Unlock()
	l, err := c.transport.carrier.link(p.replica)
	if err != nil {
		return nil, err
	}
	if l.header.Session != p.session || req.Count < 1 || req.Count > 16 || req.Index > ^uint64(0)-uint64(req.Count-1) {
		return nil, fmt.Errorf("%w: invalid stage request or stale session", ErrNotReady)
	}
	corr, err := newCorrelation()
	if err != nil {
		return nil, err
	}
	ch := make(chan record.StageChunk, req.Count)
	p.setStage(corr, ch)
	defer p.setStage(record.UUID{}, nil)
	if err := sendStageFrame(ctx, p.conn, l.header, corr, toRecordRequest(req)); err != nil {
		return nil, err
	}
	out := make([]receiver.StageChunk, 0, req.Count)
	for range req.Count {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-p.ended:
			return nil, fmt.Errorf("%w: the holder closed the bulk connection", ErrNotReady)
		case chunk := <-ch:
			if chunk.Checkpoint != req.Checkpoint || chunk.Artifact != req.Artifact || chunk.Part != uint8(req.Part) || chunk.Index != req.Index+uint64(len(out)) {
				return nil, receiver.ErrNoHolder
			}
			out = append(out, fromRecordChunk(chunk))
		}
	}
	return out, nil
}

func (p *bulkPeer) setStage(id record.UUID, ch chan record.StageChunk) {
	p.stageMu.Lock()
	defer p.stageMu.Unlock()
	p.correlation, p.chunks = id, ch
}

// Late replies from a cancelled fetch must never fill the delivery reader
// or be mistaken for replies to a later request.
func (p *bulkPeer) routeChunk(id record.UUID, c record.StageChunk) {
	p.stageMu.Lock()
	defer p.stageMu.Unlock()
	if p.correlation == id {
		select {
		case p.chunks <- c:
		default:
		}
	}
}

func stageChunkOf(f transport.Frame) (record.StageChunk, bool) {
	if f.Kind != transport.NormalControl {
		return record.StageChunk{}, false
	}
	c, err := record.DecodeControl(f.Body)
	if err != nil {
		return record.StageChunk{}, false
	}
	chunk, ok := c.Payload.(record.StageChunk)
	return chunk, ok
}

func stageRequestOf(f transport.Frame) (record.StageRequest, bool) {
	if f.Kind != transport.NormalControl {
		return record.StageRequest{}, false
	}
	c, err := record.DecodeControl(f.Body)
	if err != nil {
		return record.StageRequest{}, false
	}
	req, ok := c.Payload.(record.StageRequest)
	return req, ok
}

func (t *catchUpTransport) replyStage(conn *transport.Conn, from, corr record.UUID, req record.StageRequest) error {
	chunks := t.holdStage(req)
	l, err := t.carrier.link(record.Launch{Node: from, Incarnation: conn.Info().Incarnation})
	if err != nil {
		return err
	}
	header := l.header
	for _, c := range chunks {
		if err := sendStageFrame(t.ctx, conn, header, corr, toRecordChunk(c)); err != nil {
			return err
		}
	}
	return nil
}

func (t *catchUpTransport) holdStage(req record.StageRequest) []receiver.StageChunk {
	held := fromRecordRequest(req)
	if req.Count < 1 || req.Count > 16 || req.Index > ^uint64(0)-uint64(req.Count-1) {
		return nil
	}
	none := make([]receiver.StageChunk, req.Count)
	for i := range none {
		none[i] = receiver.StageChunk{Checkpoint: req.Checkpoint, Part: held.Part, Artifact: req.Artifact, Index: req.Index + uint64(i), Code: receiver.StageNotHeld}
	}
	c := t.catchUp
	if c == nil || c.roles.runs == nil || c.journals == nil {
		return none
	}
	a, hash, _, ok := c.repl.installedAt()
	if !ok || !c.roles.runs.capacity.permits(hash) {
		return none
	}
	h, _, err := localHolder(t.ctx, c.journals.backend, a)
	if err != nil || h == nil {
		return none
	}
	got, err := h.Fetch(t.ctx, held)
	if err != nil {
		return none
	}
	return got
}
