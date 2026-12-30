package normalnode

import (
	"context"
	"errors"
	"fmt"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/transport"
)

// Staging on a bulk connection (task 4m5). A chunk of 4 MiB does not fit the
// daemon's message limit of 1 MiB, so it travels as several StageChunks, the
// pieces, each as large as the connection takes: stage_reply.go cuts them and
// stage_assembly.go puts them together. Requests and replies share the one bulk
// connection from the replica to the holder with delivery (bulk_dial.go).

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

// Fetch opens a connection if none runs. One that ends during the request ends the
// request: the next one opens another.
func (h *bulkHolder) Fetch(ctx context.Context, req receiver.StageRequest) ([]receiver.StageChunk, error) {
	p, err := h.c.transport.connect(ctx, h.peer, false)
	if err != nil {
		h.c.follow.away.Store(true)
		return nil, fmt.Errorf("normalnode: no bulk connection to the holder: %w", err)
	}
	got, err := p.fetch(ctx, h.c, req)
	h.c.follow.away.Store(errors.Is(err, errHolderClosed) || errors.Is(err, errStageRole))
	return got, err
}

// reachHolder connects to A as Fetch does, if A is the only holder.
func (c *CatchUp) reachHolder(ctx context.Context, a record.NormalAuthority) error {
	h, ok := c.transportHolder(a).(*bulkHolder)
	if !ok || len(c.holders) > 0 {
		return nil
	}
	_, err := c.transport.connect(ctx, h.peer, false)
	c.follow.away.Store(err != nil)
	if err != nil {
		return fmt.Errorf("%w: no bulk connection to it: %w", receiver.ErrNoHolder, err)
	}
	return nil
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

// setStage makes a the fetch that takes pieces from now on; nil takes none.
func (p *bulkPeer) setStage(a *stageAssembly) {
	p.stageMu.Lock()
	defer p.stageMu.Unlock()
	p.stage = a
}

// Late pieces of a cancelled fetch must never fill the delivery reader
// or be mistaken for pieces of a later request.
func (p *bulkPeer) routeChunk(id record.UUID, c record.StageChunk) {
	p.stageMu.Lock()
	defer p.stageMu.Unlock()
	if p.stage != nil && p.stage.correlation == id {
		p.stage.take(c)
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
