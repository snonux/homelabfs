package normalnode

import (
	"context"
	"fmt"
	"maps"
	"math"
	"path"
	"slices"
	"strings"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/replication/receiver"
)

// A copy whose last frame a power cut left half written (docs/spec/Transactions/12-a-checkpoint-while-a-runs.md, item 17).
// A node confirms a frame only once it is synced, so nobody was told of this one. The receiver sets such an end aside
// when it opens the copy. But a recovery reads the copies of an authority that is over, and nobody opens those any
// more. So it leaves the end out itself, by the same rules, and changes nothing.
//
// The end says one thing all the same: its origin had that frame, durably, or it would not have sent it. If the
// origin's own journal does not have it, its disk is in an older state, and the recovery waits.

// replicaAside is where the receiver put such ends, for the inspection of an operator.
const replicaAside = "replica-v3/torn-evidence/"

// brokenFrame is a file of a copy that is not a whole frame.
type brokenFrame struct {
	name string
	err  error
}

// cutEnd is the beginning of frame at of stream, a stream of the authority hash, that a copy at node ended in.
type cutEnd struct {
	node   record.UUID
	stream record.OriginStream
	hash   record.Hash
	at     uint64
	begins []byte
}

// setAside takes an end that the receiver put aside.
func (l *diskLook) setAside(ctx context.Context, scan *earlierScan, name string, size int64, hashes []record.Hash) error {
	at, ok := segment.AsidePlace(path.Base(name))
	if !ok || at == math.MaxUint64 || !strings.HasSuffix(name, ".partial") {
		return nil // a cut seal (sealedCopies), or a note
	}
	stream, hash, ok := l.copyIn("replica-v3/"+strings.TrimPrefix(path.Dir(name), replicaAside), hashes)
	if !ok {
		return nil // of no authority that this recovery reads, as its copies
	}
	if size > record.MaxFrame {
		l.doubt(name, segment.ErrLimit)
		return nil
	}
	raw, err := scan.read(ctx, name, size)
	if err != nil {
		l.doubt(name, err)
		return ctx.Err()
	}
	l.ends = append(l.ends, cutEnd{l.node, stream, hash, at, raw})
	return nil
}

// beganAs reports whether end can be what a cut write of frame left: its beginning, with zeros where a part was not
// written back yet.
func beganAs(end, frame []byte) bool {
	if len(end) > len(frame) {
		return false
	}
	for i, b := range end {
		if b != frame[i] && b != 0 {
			return false
		}
	}
	return true
}

// atOrigin wants the frame of each end in the origin's own journal, as it was handed in. It may be missing there if the
// copy has it by now, or if the start has it: then the origin may have trimmed it. passed are the authorities whose journals
// say nothing here: those before the start, and the successor.
func atOrigin(ends []cutEnd, own []origintxn.Journal, copies diskCopies, start *origintxn.Start, passed func(record.Hash) bool) error {
	for _, e := range ends {
		last := start.At(e.stream)
		if passed(e.hash) || last != nil && last.Sequence >= e.at {
			continue
		}
		found, err := false, error(nil)
		look := func(raw []byte) bool {
			ref, rerr := record.NormalReference(raw)
			if err = rerr; err == nil && ref.Stream == e.stream && ref.Sequence == e.at {
				found = beganAs(e.begins, raw)
			}
			return err != nil || found
		}
		if !slices.ContainsFunc(copies[e.node][e.stream], look) && err == nil {
			for _, j := range own {
				if j.Node == e.stream.Origin && slices.ContainsFunc(j.Frames, look) {
					break
				}
			}
		}
		if err != nil {
			return err
		}
		if !found {
			return fmt.Errorf("WAITING(disk): node %x has the beginning of frame %d of journal %s, and the disk of its origin %x does not have that frame: that disk is in an older state, or was not handed in: %w",
				e.node[:4], e.at, e.stream.Journal, e.stream.Origin[:4], origintxn.ErrWaiting)
		}
	}
	return nil
}

// cutCopies looks at each broken frame of a copy. One that is surely the cut end of its copy, and that this node confirmed
// to nobody, counts as a frame that never came. Each other one is damage, and the disk is in doubt.
func (l *diskLook) cutCopies(ctx context.Context, limits segment.OriginLimits) error {
	hashes, err := l.hashes()
	if err != nil {
		return err
	}
	for _, b := range l.broken {
		err := l.neverConfirmed(ctx, limits, hashes, b.name)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			l.doubt(b.name, fmt.Errorf("%w; it is not left out as a cut end: %w", b.err, err))
		}
	}
	return nil
}

func (l *diskLook) neverConfirmed(ctx context.Context, limits segment.OriginLimits, hashes []record.Hash, name string) error {
	stream, hash, ok := l.copyIn(path.Dir(name), hashes)
	if !ok {
		return fmt.Errorf("no authority of the control root has a journal there: %w", fsapi.Stale)
	}
	end, err := receiver.FindCopyCutEnd(ctx, l.root, stream, limits)
	if err != nil {
		return err
	}
	if end == nil || end.Seal || end.Name != path.Base(name) {
		return segment.ErrCorrupt
	}
	if last := l.start.At(stream); last != nil && last.Sequence >= end.Sequence {
		return fmt.Errorf("the start %x has it", l.start.Digest[:4])
	}
	// The latest checkpoint for a copy stays in the own journal through every trim.
	defer func(read int64) { l.bytes = read }(l.bytes) // they are read again as history
	for _, own := range l.streams[hash] {
		frames, _, err := l.frames(ctx, own, limits)
		if err != nil {
			return fmt.Errorf("what this node confirmed is not known: %w", err)
		}
		for _, raw := range frames {
			ref, err := record.NormalReference(raw)
			if err != nil {
				return err
			}
			if ref.Kind != record.NormalFrontierKind {
				continue
			}
			n, err := record.DecodeNormal(raw)
			if err != nil {
				return err
			}
			c, err := receiver.ValidateCheckpoint(n)
			if err != nil {
				return err
			}
			if c.Stream == stream && c.Durable >= end.Sequence {
				return fmt.Errorf("this node confirmed it, or a later one, in frame %d of its journal: %w", ref.Sequence, segment.ErrCutConfirmed)
			}
		}
	}
	l.ends = append(l.ends, cutEnd{l.node, stream, hash, end.Sequence, end.Bytes})
	return nil
}

// sealedCopies takes the copies that end in a seal, or in the beginning of one, also one that an open set aside. The receiver seals only with the
// next frame in its hand (segment.SealedFor). So the origin had that frame, as if its empty beginning were here.
func (l *diskLook) sealedCopies(ctx context.Context, limits segment.OriginLimits) error {
	hashes, err := l.hashes()
	if err != nil {
		return err
	}
	copied := map[record.OriginStream]*segment.OriginSource{}
	for _, dir := range slices.Sorted(maps.Keys(l.copyIns)) {
		stream, hash, ok := l.copyIn(dir, hashes)
		if !ok {
			continue // walk says what is not known
		}
		src, end, err := receiver.LookAtCopy(ctx, l.root, stream, limits)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			l.doubt(dir, fmt.Errorf("whether it ends in a seal is not known: %w", err))
			continue
		}
		copied[stream] = src
		next, sealed, err := src.SealedFor(ctx)
		if err != nil {
			return err
		}
		if sealed || end != nil && end.Seal {
			l.ends = append(l.ends, cutEnd{l.node, stream, hash, next, nil})
		}
	}
	for i, a := range l.authorities {
		if l.skips(hashes[i]) {
			continue
		}
		begun, err := receiver.BegunAside(ctx, l.root, a, l.node, func(s record.OriginStream) *segment.OriginSource { return copied[s] })
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			l.doubt(replicaAside, err)
		}
		for _, f := range begun { // the beginnings of frames are here once more, which asks for no more than setAside
			l.ends = append(l.ends, cutEnd{l.node, f.Stream, hashes[i], f.Sequence, nil})
		}
	}
	return nil
}

// copyIn is the stream whose copy the directory dir has, and its authority.
func (l *diskLook) copyIn(dir string, hashes []record.Hash) (stream record.OriginStream, hash record.Hash, ok bool) {
	origin, err := fsapi.ParseUUID(path.Base(path.Dir(dir)))
	if err != nil || origin == l.node {
		return stream, hash, false
	}
	of := *l
	of.node = origin
	return of.own(strings.TrimPrefix(dir, "replica-v3/"), hashes)
}
