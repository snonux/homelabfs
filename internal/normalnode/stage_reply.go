package normalnode

import (
	"context"
	"errors"
	"fmt"
	"net"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/transport"
)

// The holder's side of a StageRequest. A reply may be 64 MiB and is read from the
// disk first, so it has a goroutine of its own beside the connection's reader:
// frames that the reader leaves waiting for too long end the connection.
//
// Only this goroutine sends on an accepted bulk connection, and it waits for each
// piece to be written before it sends the next. So one piece at most is in the
// connection's queue, whatever the size of the reply.

type stageAsk struct {
	correlation record.UUID
	req         record.StageRequest
}

// stageReplies answers the requests of one accepted bulk connection in turn. Only
// the connection's reader calls ask and end.
type stageReplies struct {
	t    *catchUpTransport
	conn *transport.Conn
	from record.UUID
	asks chan stageAsk // the latest request that waits
	stop context.CancelFunc
}

// ask hands over a request and never waits. A fetcher has one request at a time,
// so a new one means that it gave up the one before: that one is dropped, also
// in the middle of its reply.
func (s *stageReplies) ask(a stageAsk) {
	if s.asks == nil {
		var ctx context.Context
		ctx, s.stop = context.WithCancel(s.t.ctx)
		s.asks = make(chan stageAsk, 1)
		s.t.reads.Add(1) // the reader, which is counted too, still runs
		go s.run(ctx, s.asks)
	}
	select {
	case <-s.asks:
	default:
	}
	s.asks <- a // has room: only the reader sends here
}

// end stops the reply, its reads of the disk too, and drops a request that waits:
// the connection is gone.
func (s *stageReplies) end() {
	if s.asks != nil {
		s.stop()
		close(s.asks)
	}
}

func (s *stageReplies) run(ctx context.Context, asks <-chan stageAsk) {
	defer s.t.reads.Done()
	for a := range asks {
		if ctx.Err() != nil {
			return
		}
		err := s.t.replyStage(ctx, s.conn, s.from, a, func() bool { return len(asks) > 0 })
		if err == nil {
			continue
		}
		_ = s.conn.Close() // the fetcher must not wait for the rest
		if ctx.Err() == nil && !errors.Is(err, net.ErrClosed) {
			s.t.report("bulk frames", s.from, fmt.Errorf("stage reply: %w", err))
		}
		return
	}
}

// replyStage sends the reply to a, or a part of it once replaced says that the
// fetcher asked again.
func (t *catchUpTransport) replyStage(ctx context.Context, conn *transport.Conn, from record.UUID, a stageAsk, replaced func() bool) error {
	chunks, err := t.readStage(ctx, a.req)
	if err != nil {
		return err
	}
	l, err := t.carrier.link(record.Launch{Node: from, Incarnation: conn.Info().Incarnation})
	if err != nil {
		return err
	}
	for _, c := range chunks {
		if err := sendStagePieces(ctx, conn, l.header, a.correlation, toRecordChunk(c), replaced); err != nil {
			return err
		}
	}
	return nil
}

// sendStagePieces sends the chunk c in pieces that fit conn's message limit.
func sendStagePieces(ctx context.Context, conn *transport.Conn, header record.ControlHeader, corr record.UUID, c record.StageChunk, replaced func() bool) error {
	size, err := stagePieceBytes(conn.Info().Limits.Message, header, c)
	if err != nil {
		return err
	}
	for rest := c.Data; !replaced(); {
		n := min(size, len(rest))
		c.Data, rest = rest[:n], rest[n:]
		if err := sendStageFrame(ctx, conn, header, corr, c); err != nil {
			return err
		}
		if len(rest) == 0 {
			return nil
		}
		c.Offset += uint32(n)
	}
	return nil
}

// minStagePiece bounds how many messages a chunk becomes. A peer may negotiate a
// smaller message limit, and then gets no stage data.
const minStagePiece = 64 << 10

// stagePieceBytes is how much of c's data fits a message of at most limit bytes
// beside the envelope, the header and c's other fields, whose size does not
// depend on the data. A larger limit than a chunk needs changes nothing.
func stagePieceBytes(limit uint32, header record.ControlHeader, c record.StageChunk) (int, error) {
	c.Data = nil
	raw, err := record.EncodeControl(record.NormalControl{Header: header, Payload: c})
	if err != nil {
		return 0, err
	}
	room := int64(limit) - transport.HeaderSize - int64(len(raw))
	if room < minStagePiece {
		return 0, fmt.Errorf("normalnode: a message of %d bytes has no room for stage data", limit)
	}
	return int(min(room, int64(record.ClosureChunkSize))), nil
}

// readStage is holdStage for one request at a time of all connections: each reads
// a whole checkpoint into memory, and a peer may dial again and again.
func (t *catchUpTransport) readStage(ctx context.Context, req record.StageRequest) ([]receiver.StageChunk, error) {
	select {
	case t.staging <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	defer func() { <-t.staging }()
	return t.holdStage(ctx, req), nil
}

func (t *catchUpTransport) holdStage(ctx context.Context, req record.StageRequest) []receiver.StageChunk {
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
	h, _, err := localHolder(ctx, c.journals.backend, a)
	if err != nil || h == nil {
		return none
	}
	got, err := h.Fetch(ctx, held)
	if err != nil {
		return none
	}
	return got
}
