package normalnode

import (
	"context"
	"errors"
	"fmt"
	"net"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/transport"
)

// The holder's side of a StageRequest. A reply may be 64 MiB and is read from the
// disk, so it has a goroutine of its own beside the connection's reader:
// frames that the reader leaves waiting for too long end the connection.
//
// Only this goroutine sends on an accepted bulk connection, and it waits for each
// piece to be written before it sends the next. So one piece at most is in the
// connection's queue, and one chunk in memory, whatever the size of the reply.
//
// A holder that said nothing for the connection's idle limit would lose the
// connection. So a request waits two turns for the disk at most, and begins no read after
// one more turn; then it gets StageBusy. The fetcher asks again, and the work goes on
// where it was. That is half of the idle limit. The other half is for the last read, of
// 4 MiB, and the way of the first piece: a disk that needs longer for them can still end
// the connection.

const (
	// stageTurns is how many turns an idle limit has. A turn is 5 s in the daemon.
	stageTurns = 6
	// stageWait is how many turns a request waits for the disk: more than one, so that it
	// comes next after a request that uses up its turn.
	stageWait = 2
)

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
	last record.UUID   // the correlation of the latest request
	stop context.CancelFunc
}

// ask hands over a request and never waits. A fetcher has one request at a time,
// so a new one means that it gave up the one before: that one is dropped, also
// in the middle of its reply. The same one again only says that it still waits,
// so that a slow reply does not leave this side without a frame for too long.
func (s *stageReplies) ask(a stageAsk) {
	if s.asks != nil && a.correlation == s.last {
		return
	}
	s.last = a.correlation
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
	l, err := t.carrier.link(record.Launch{Node: from, Incarnation: conn.Info().Incarnation})
	if err != nil {
		return err
	}
	req := fromRecordRequest(a.req)
	if !validStageRequest(req) {
		return nil
	}
	count, busy, length := req.Count, false, uint64(0)
	for req.Count = 1; count > 0 && !replaced(); count-- {
		c := stageAnswer(req, receiver.StageBusy) // also behind a chunk that got this answer
		if !busy {
			if c, err = t.readStage(ctx, conn.IdleLimit(), req, replaced); err != nil {
				return err
			}
		}
		if busy = c.Code == receiver.StageBusy; busy && length != 0 {
			c.Length = length // one reply gives the part one length
		}
		length = c.Length
		if err := sendStagePieces(ctx, conn, l.header, a.correlation, toRecordChunk(c), replaced); err != nil {
			return err
		}
		req.Index++
	}
	return nil
}

func validStageRequest(req receiver.StageRequest) bool {
	return req.Count >= 1 && req.Count <= 16 && req.Index <= ^uint64(0)-uint64(req.Count-1)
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

// readStage reads the one chunk of req. One request at a time of all connections
// reads: a peer may dial again and again. A request that was replaced while it waited
// reads nothing, and its answer is not sent.
func (t *catchUpTransport) readStage(ctx context.Context, idle time.Duration, req receiver.StageRequest, replaced func() bool) (receiver.StageChunk, error) {
	turn := idle / stageTurns
	wait := time.NewTimer(stageWait * turn)
	defer wait.Stop()
	select {
	case t.staging <- struct{}{}:
	case <-ctx.Done():
		return receiver.StageChunk{}, ctx.Err()
	case <-wait.C:
		return stageAnswer(req, receiver.StageBusy), nil
	}
	defer func() {
		t.keepShelf(shelfIdle * idle)
		<-t.staging
	}()
	if replaced() {
		return stageAnswer(req, receiver.StageBusy), nil
	}
	end := time.Now().Add(turn)
	c := t.holdPiece(ctx, req, func() bool { return !replaced() && time.Now().Before(end) })
	return c, ctx.Err()
}

// holdPiece answers the request for one chunk. The caller has the staging slot.
func (t *catchUpTransport) holdPiece(ctx context.Context, req receiver.StageRequest, more func() bool) receiver.StageChunk {
	none := stageAnswer(req, receiver.StageNotHeld)
	c := t.catchUp
	if c == nil || c.roles.runs == nil && !c.roles.Resync || c.journals == nil {
		return none
	}
	a, hash, generation, ok := c.repl.installedAt()
	if !ok || c.roles.runs != nil && !c.roles.runs.capacity.permits(hash) {
		return none
	}
	named, all := []record.Hash(nil), true
	if c.roles.Resync && c.self == a.Sequencer {
		named, all = c.follow.requested.under(generation)
	}
	h := t.stageFor(ctx, c.journals.backend, a, hash, req.Checkpoint, named)
	if h == nil {
		if !all {
			return stageAnswer(req, receiver.StageBusy)
		}
		return none
	}
	got, err := h.piece(ctx, c.journals.backend, req, more)
	// The manifest of the checkpoint itself is in memory and says nothing about the disk.
	if own := req.Part == receiver.PartManifest && req.Checkpoint == h.files.Checkpoint(); ctx.Err() == nil && !own {
		t.tellDamage(req, got.Code == receiver.StageOK, err)
	}
	return got
}
