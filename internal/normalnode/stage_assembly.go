package normalnode

import (
	"fmt"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/receiver"
)

// The fetcher's side of a StageRequest: the pieces of its chunks put together
// again. The connection's reader hands each piece over and never waits, because
// there is no queue: a piece is appended at once or ends the fetch. The
// receiver checks the hash of a whole chunk; this only checks the order.

const stageChunkBytes = uint64(record.ClosureChunkSize)

// stageAssembly collects the reply to one request. The peer's stageMu guards all
// but done; once done is closed nothing changes any more.
//
// The pieces come from an untrusted peer. They must continue exactly where the
// last one ended, so at most Count chunks of 4 MiB are ever held, and memory for
// a chunk is only taken once the chunk before it is whole.
type stageAssembly struct {
	correlation record.UUID
	req         receiver.StageRequest
	whole       []receiver.StageChunk
	started     bool   // a piece was taken, so length counts
	length      uint64 // of the whole part, the same in every piece
	data        []byte // of the chunk that is not whole yet
	err         error
	over        bool
	done        chan struct{}
	more        chan struct{} // has an item if a piece was taken since the fetch looked
}

func newStageAssembly(correlation record.UUID, req receiver.StageRequest) *stageAssembly {
	return &stageAssembly{correlation: correlation, req: req, done: make(chan struct{}), more: make(chan struct{}, 1)}
}

// take adds one piece. The first bad one ends the assembly and drops what it has.
func (a *stageAssembly) take(c record.StageChunk) {
	if a.over {
		return
	}
	if err := a.add(c); err != nil {
		a.whole, a.data, a.err = nil, nil, fmt.Errorf("%w: %w", receiver.ErrNoHolder, err)
	} else if len(a.whole) < int(a.req.Count) {
		select {
		case a.more <- struct{}{}:
		default:
		}
		return
	}
	a.over = true
	close(a.done)
}

func (a *stageAssembly) add(c record.StageChunk) error {
	index := a.req.Index + uint64(len(a.whole))
	switch {
	case c.Checkpoint != a.req.Checkpoint || c.Part != uint8(a.req.Part) || c.Artifact != a.req.Artifact || c.Index != index:
		return fmt.Errorf("stage piece of another chunk than %d", index)
	case a.started && c.Length != a.length:
		return fmt.Errorf("stage part length changed from %d to %d", a.length, c.Length)
	case uint64(c.Offset) != uint64(len(a.data)):
		return fmt.Errorf("stage piece at %d of chunk %d, want %d", c.Offset, index, len(a.data))
	}
	a.started, a.length = true, c.Length
	if receiver.StageCode(c.Code) != receiver.StageOK {
		if len(a.data) != 0 || len(c.Data) != 0 {
			return fmt.Errorf("stage chunk %d has data and code %d", index, c.Code)
		}
		a.finish(c)
		return nil
	}
	return a.addData(c)
}

// addData appends c's data to the chunk, which is as long as the part's length
// says and not longer.
func (a *stageAssembly) addData(c record.StageChunk) error {
	if c.Index > c.Length/stageChunkBytes {
		return fmt.Errorf("stage chunk %d is behind the part's %d bytes", c.Index, c.Length)
	}
	want := min(stageChunkBytes, c.Length-c.Index*stageChunkBytes)
	have, more := uint64(len(a.data)), uint64(len(c.Data))
	switch {
	case want == 0 && c.Index != 0: // only an empty part has an empty chunk, its first
		return fmt.Errorf("stage chunk %d is behind the part's %d bytes", c.Index, c.Length)
	case more > want-have:
		return fmt.Errorf("stage chunk %d has more than its %d bytes", c.Index, want)
	case more == 0 && want != 0:
		return fmt.Errorf("empty stage piece in chunk %d", c.Index)
	}
	if have == 0 && more < want {
		a.data = make([]byte, 0, want)
	}
	if have+more < want {
		a.data = append(a.data, c.Data...)
		return nil
	}
	if have != 0 {
		c.Data = append(a.data, c.Data...)
	}
	a.finish(c)
	return nil
}

// finish keeps the chunk of c, whose Data is whole now.
func (a *stageAssembly) finish(c record.StageChunk) {
	a.whole, a.data = append(a.whole, fromRecordChunk(c)), nil
}
